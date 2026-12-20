package eval

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hsraktu17/harness/internal/agent"
	"github.com/hsraktu17/harness/internal/router"
)

func writeSuite(t *testing.T, dir, body string) string {
	t.Helper()
	p := filepath.Join(dir, "suite.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadDefaultsAndPaths(t *testing.T) {
	dir := t.TempDir()
	p := writeSuite(t, dir, `{"name":"s","tasks":[
	  {"id":"rel","repo":"repos/a","prompt":"p","test":"true"},
	  {"id":"abs","repo":"/abs/repo","commit":"v1","prompt":"p","test":"true"},
	  {"id":"url","repo":"https://example.com/r.git","prompt":"p","test":"true"},
	  {"id":"ssh","repo":"git@example.com:r.git","prompt":"p","test":"true"}
	]}`)
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]string{
		"rel": {filepath.Join(dir, "repos/a"), "HEAD"},
		"abs": {"/abs/repo", "v1"},
		"url": {"https://example.com/r.git", "HEAD"},
		"ssh": {"git@example.com:r.git", "HEAD"},
	}
	if s.Name != "s" || len(s.Tasks) != len(want) {
		t.Fatalf("suite %+v", s)
	}
	for _, task := range s.Tasks {
		w := want[task.ID]
		if task.Repo != w[0] || task.Commit != w[1] {
			t.Errorf("%s: repo=%q commit=%q, want %q %q", task.ID, task.Repo, task.Commit, w[0], w[1])
		}
	}
}

func TestLoadErrors(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing file: got %v", err)
	}
	bad := writeSuite(t, t.TempDir(), `{"tasks": [`)
	if _, err := Load(bad); err == nil || !strings.Contains(err.Error(), bad) {
		t.Errorf("broken JSON should be an error naming the file, got %v", err)
	}
	for _, task := range []string{
		`{"repo":".","prompt":"p","test":"t"}`, // no id
		`{"id":"x","prompt":"p","test":"t"}`,   // no repo
		`{"id":"x","repo":".","test":"t"}`,     // no prompt
		`{"id":"x","repo":".","prompt":"p"}`,   // no test
	} {
		p := writeSuite(t, t.TempDir(), `{"tasks":[`+task+`]}`)
		if _, err := Load(p); err == nil {
			t.Errorf("%s: want an error", task)
		}
	}
}

func TestPickHelpers(t *testing.T) {
	tr := TaskResult{RouterPick: "claude", Runs: []Run{{Agent: "codex", Passed: true}}}
	if tr.PickRan() || tr.PickPassed() {
		t.Fatal("a pick that was not run cannot have run or passed")
	}
	if !tr.AnyPassed() {
		t.Fatal("codex passed, so the task was solved")
	}
	tr.Runs = append(tr.Runs, Run{Agent: "claude"})
	if !tr.PickRan() || tr.PickPassed() {
		t.Fatal("claude ran and failed")
	}
	if (TaskResult{}).AnyPassed() {
		t.Fatal("no runs, nothing passed")
	}
}

func TestPrintWhenRouterNotScored(t *testing.T) {
	rep := &Report{Agents: []string{"fake"}, Results: []TaskResult{
		{Task: "a", RouterPick: "claude", Runs: []Run{{Agent: "fake", Passed: true, DurationMS: 1500, CostUSD: 0.125}}},
	}}
	sum := rep.Summarize()
	if sum.RouterScored != 0 || sum.Solvable != 1 {
		t.Fatalf("summary %+v", sum)
	}
	var buf bytes.Buffer
	sum.Print(&buf)
	out := buf.String()
	for _, want := range []string{"not scored", "1/1", "100%", "$0.1250", "solved by at least one agent: 1/1"} {
		if !strings.Contains(out, want) {
			t.Errorf("summary is missing %q:\n%s", want, out)
		}
	}
}

func TestPrintEmptyAgentShowsDash(t *testing.T) {
	rep := &Report{Agents: []string{"claude"}}
	var buf bytes.Buffer
	rep.Summarize().Print(&buf)
	if !strings.Contains(buf.String(), "0/0") || !strings.Contains(buf.String(), "-") {
		t.Fatalf("an agent with no runs should show 0/0 and no rate:\n%s", buf.String())
	}
}

func TestRunRejectsUnknownAgent(t *testing.T) {
	e := &Runner{Registry: agent.Registry(), Router: router.DefaultRules()}
	_, err := e.Run(context.Background(), &Suite{}, Options{Agents: []string{"fake", "gpt-9"}})
	if err == nil || !strings.Contains(err.Error(), "gpt-9") {
		t.Fatalf("want an unknown agent error naming it, got %v", err)
	}
}

func TestRunStopsWhenCancelled(t *testing.T) {
	repo := initRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e := &Runner{Registry: agent.Registry(), Router: router.DefaultRules()}
	s := &Suite{Tasks: []Task{{ID: "a", Repo: repo, Commit: "HEAD", Prompt: "p", Test: "true"}}}
	rep, err := e.Run(ctx, s, Options{Agents: []string{"fake"}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	if rep == nil || len(rep.Results) != 0 {
		t.Fatalf("a cancelled eval returns what it has so far, got %+v", rep)
	}
}

func TestRunBadCommitIsAnError(t *testing.T) {
	repo := initRepo(t)
	e := &Runner{Registry: agent.Registry(), Router: router.DefaultRules()}
	s := &Suite{Tasks: []Task{{ID: "t1", Repo: repo, Commit: "no-such-ref", Prompt: "p", Test: "true"}}}
	_, err := e.Run(context.Background(), s, Options{Agents: []string{"fake"}})
	if err == nil || !strings.Contains(err.Error(), "t1") || !strings.Contains(err.Error(), "fake") {
		t.Fatalf("want an error naming the task and agent, got %v", err)
	}
}

// startFails is an agent whose CLI cannot start.
type startFails struct{}

func (startFails) Name() string { return "broken" }
func (startFails) Run(context.Context, agent.Task, string) (<-chan agent.Event, error) {
	return nil, errors.New("cli not installed")
}

// scripted sends fixed events and nothing else.
type scripted struct{ evs []agent.Event }

func (s scripted) Name() string { return "scripted" }
func (s scripted) Run(context.Context, agent.Task, string) (<-chan agent.Event, error) {
	ch := make(chan agent.Event, len(s.evs))
	for _, e := range s.evs {
		ch <- e
	}
	close(ch)
	return ch, nil
}

func TestRunRecordsAgentErrorsAndCostAndProgress(t *testing.T) {
	repo := initRepo(t)
	marker := filepath.Join(t.TempDir(), "tests-ran")
	e := &Runner{
		Registry: map[string]agent.Agent{
			"broken": startFails{},
			"paid": scripted{evs: []agent.Event{
				{Kind: agent.EventText, Text: "hi"},
				{Kind: agent.EventDone, CostUSD: 0.25},
				{Kind: agent.EventDone, CostUSD: 0.5},
			}},
		},
		Router: router.DefaultRules(),
	}
	s := &Suite{Name: "x", Tasks: []Task{{ID: "t", Type: "bugfix", Repo: repo, Commit: "HEAD", Prompt: "fix the bug", Test: "touch " + marker}}}
	var progress []string
	rep, err := e.Run(context.Background(), s, Options{
		Agents:   []string{"broken", "paid"},
		Progress: func(task, ag string, r Run) { progress = append(progress, task+"/"+ag) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(progress, ",") != "t/broken,t/paid" {
		t.Fatalf("progress calls: %v", progress)
	}
	tr := rep.Results[0]
	if tr.Type != "bugfix" || tr.RouterPick == "" {
		t.Errorf("task result %+v", tr)
	}
	broken, paid := tr.Runs[0], tr.Runs[1]
	if broken.Passed || broken.AgentError != "cli not installed" {
		t.Errorf("an agent that cannot start fails with its error: %+v", broken)
	}
	if !paid.Passed || paid.CostUSD != 0.75 || paid.AgentError != "" {
		t.Errorf("paid run %+v, want passed with cost 0.75", paid)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the test command should have run for the agent that finished: %v", err)
	}
	if rep.Suite != "x" || rep.At.IsZero() || len(rep.Agents) != 2 {
		t.Errorf("report header %+v", rep)
	}
}

func TestRunRemovesEvalWorktrees(t *testing.T) {
	repo := initRepo(t)
	e := &Runner{Registry: agent.Registry(), Router: router.DefaultRules()}
	s := &Suite{Tasks: []Task{{ID: "a", Repo: repo, Commit: "HEAD", Prompt: "p", Test: "true"}}}
	if _, err := e.Run(context.Background(), s, Options{Agents: []string{"fake"}}); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("git", "-C", repo, "worktree", "list").CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.TrimSpace(string(out)), "\n"); n != 0 {
		t.Fatalf("eval left %d worktrees behind:\n%s", n, out)
	}
}

func TestResolveRepoLocalPathUnchanged(t *testing.T) {
	got, err := resolveRepo("/some/local/repo", t.TempDir())
	if err != nil || got != "/some/local/repo" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestResolveRepoClonesURLOnce(t *testing.T) {
	src := initRepo(t)
	cache := filepath.Join(t.TempDir(), "cache")
	url := "file://" + src
	dir, err := resolveRepo(url, cache)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(dir) != cache {
		t.Fatalf("clone went to %q, want a folder in %q", dir, cache)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Fatalf("no clone at %s: %v", dir, err)
	}
	// The second call must use the cache, so it works with the source gone.
	if err := os.RemoveAll(src); err != nil {
		t.Fatal(err)
	}
	again, err := resolveRepo(url, cache)
	if err != nil || again != dir {
		t.Fatalf("second resolve: %q, %v; want the cached %q", again, err, dir)
	}
}

func TestResolveRepoCloneErrorNamesTheRepo(t *testing.T) {
	url := "file://" + filepath.Join(t.TempDir(), "nothing-here")
	_, err := resolveRepo(url, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), url) {
		t.Fatalf("want a clone error naming %s, got %v", url, err)
	}
}

func TestResolveRepoCacheDirIsAFile(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveRepo("https://example.invalid/r.git", filepath.Join(blocker, "cache")); err == nil {
		t.Fatal("want an error when the cache folder cannot be made")
	}
}

func TestRunWithURLRepo(t *testing.T) {
	src := initRepo(t)
	e := &Runner{Registry: agent.Registry(), Router: router.DefaultRules()}
	s := &Suite{Tasks: []Task{{ID: "u", Repo: "file://" + src, Commit: "HEAD", Prompt: "add a note", Test: "test -f FAKE.md"}}}
	rep, err := e.Run(context.Background(), s, Options{Agents: []string{"fake"}, CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Results[0].Runs[0].Passed {
		t.Fatalf("run %+v", rep.Results[0].Runs[0])
	}
	bad := &Suite{Tasks: []Task{{ID: "gone", Repo: "file://" + filepath.Join(t.TempDir(), "x"), Commit: "HEAD", Prompt: "p", Test: "true"}}}
	if _, err := e.Run(context.Background(), bad, Options{Agents: []string{"fake"}, CacheDir: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Fatalf("want an error naming the task, got %v", err)
	}
}
