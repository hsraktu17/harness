package runner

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
	"github.com/hsraktu17/harness/internal/store"
)

// scripted is an agent that sends fixed events and optionally writes a file.
type scripted struct {
	evs   []agent.Event
	write string // file to create in the worktree, if set
}

func (s scripted) Name() string { return "scripted" }
func (s scripted) Run(_ context.Context, _ agent.Task, dir string) (<-chan agent.Event, error) {
	if s.write != "" {
		if err := os.WriteFile(filepath.Join(dir, s.write), []byte("x\n"), 0o644); err != nil {
			return nil, err
		}
	}
	ch := make(chan agent.Event, len(s.evs))
	for _, e := range s.evs {
		ch <- e
	}
	close(ch)
	return ch, nil
}

type startFails struct{}

func (startFails) Name() string { return "broken" }
func (startFails) Run(context.Context, agent.Task, string) (<-chan agent.Event, error) {
	return nil, errors.New("cli not installed")
}

type failingStore struct{}

func (failingStore) Save(store.Outcome) error       { return errors.New("disk full") }
func (failingStore) List() ([]store.Outcome, error) { return nil, nil }

func git(t *testing.T, repo string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func worktreeCount(t *testing.T, repo string) int {
	return len(strings.Split(git(t, repo, "worktree", "list"), "\n"))
}

func branchExists(t *testing.T, repo, branch string) bool {
	return exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

func TestStartUnknownAgent(t *testing.T) {
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules()}
	_, err := r.Start(context.Background(), Options{Repo: initRepo(t), Prompt: "p", ForceAgent: "gpt-9"})
	if err == nil || !strings.Contains(err.Error(), "gpt-9") {
		t.Fatalf("want an unknown agent error, got %v", err)
	}
}

func TestStartOutsideARepo(t *testing.T) {
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules()}
	if _, err := r.Start(context.Background(), Options{Repo: t.TempDir(), Prompt: "p", ForceAgent: "fake"}); err == nil {
		t.Fatal("want an error when the folder is not a git repo")
	}
}

func TestStartFailureRemovesTheWorktree(t *testing.T) {
	repo := initRepo(t)
	r := &Runner{Agents: map[string]agent.Agent{"broken": startFails{}}, Router: router.DefaultRules()}
	_, err := r.Start(context.Background(), Options{Repo: repo, Prompt: "p", ForceAgent: "broken"})
	if err == nil || err.Error() != "cli not installed" {
		t.Fatalf("want the agent's start error, got %v", err)
	}
	if n := worktreeCount(t, repo); n != 1 {
		t.Fatalf("a failed start left %d worktrees", n-1)
	}
	if b := git(t, repo, "branch", "--list", "sb/*"); b != "" {
		t.Fatalf("a failed start left branches: %s", b)
	}
}

func TestAbortRemovesWorktreeAndBranchWithoutRecording(t *testing.T) {
	repo := initRepo(t)
	st := &store.JSONL{Path: filepath.Join(t.TempDir(), "o.jsonl")}
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules(), Store: st}
	s, err := r.Start(context.Background(), Options{Repo: repo, Prompt: "add a note", ForceAgent: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	branch := s.Branch()
	if !strings.HasPrefix(branch, "sb/") || !branchExists(t, repo, branch) {
		t.Fatalf("Branch() = %q should name an existing sb/ branch", branch)
	}
	for range s.Events() {
	}
	if err := s.Abort(); err != nil {
		t.Fatal(err)
	}
	if err := s.Abort(); err != nil {
		t.Fatalf("a second Abort should do nothing, got %v", err)
	}
	if branchExists(t, repo, branch) || worktreeCount(t, repo) != 1 {
		t.Fatal("Abort should remove the worktree and its branch")
	}
	if saved, _ := st.List(); len(saved) != 0 {
		t.Fatalf("Abort should record nothing, got %+v", saved)
	}
	// Deciding after an abort is a no-op, not an error.
	if err := s.Keep(); err != nil {
		t.Fatalf("Keep after Abort: %v", err)
	}
}

func TestDecideBeforeFinishIsAnError(t *testing.T) {
	repo := initRepo(t)
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules()}
	s, err := r.Start(context.Background(), Options{Repo: repo, Prompt: "add a note", ForceAgent: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Abort() }()
	if err := s.Keep(); err == nil || !strings.Contains(err.Error(), "Finish") {
		t.Fatalf("Keep before Finish: got %v", err)
	}
	if err := s.Drop(); err == nil {
		t.Fatal("Drop before Finish should be an error too")
	}
}

func TestDecideOnlyOnce(t *testing.T) {
	repo := initRepo(t)
	st := &store.JSONL{Path: filepath.Join(t.TempDir(), "o.jsonl")}
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules(), Store: st}
	s, err := r.Start(context.Background(), Options{Repo: repo, Prompt: "add a note", ForceAgent: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Keep(); err != nil {
		t.Fatal(err)
	}
	if err := s.Drop(); err != nil {
		t.Fatalf("Drop after Keep should do nothing, got %v", err)
	}
	if !branchExists(t, repo, res.Branch) {
		t.Fatal("a later Drop must not delete a kept branch")
	}
	saved, _ := st.List()
	if len(saved) != 1 || saved[0].Kept == nil || !*saved[0].Kept {
		t.Fatalf("want one kept outcome, got %+v", saved)
	}
	if res.Outcome.Kept == nil || !*res.Outcome.Kept {
		t.Fatal("the result's outcome should say it was kept")
	}
}

func TestKeepWithNoChangeMakesNoCommit(t *testing.T) {
	repo := initRepo(t)
	head := git(t, repo, "rev-parse", "HEAD")
	r := &Runner{Agents: map[string]agent.Agent{"idle": scripted{evs: []agent.Event{{Kind: agent.EventDone}}}}, Router: router.DefaultRules()}
	s, err := r.Start(context.Background(), Options{Repo: repo, Prompt: "p", ForceAgent: "idle"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Diff != "" {
		t.Fatalf("diff %q, want none", res.Diff)
	}
	if err := s.Keep(); err != nil {
		t.Fatal(err)
	}
	if got := git(t, repo, "rev-parse", res.Branch); got != head {
		t.Fatalf("keeping an empty change should leave the branch at HEAD, got %s", got)
	}
}

func TestDropDeletesTheBranch(t *testing.T) {
	repo := initRepo(t)
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules()}
	s, err := r.Start(context.Background(), Options{Repo: repo, Prompt: "add a note", ForceAgent: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Drop(); err != nil {
		t.Fatal(err)
	}
	if branchExists(t, repo, res.Branch) || worktreeCount(t, repo) != 1 {
		t.Fatal("Drop should remove the worktree and the branch")
	}
	if _, err := os.Stat(filepath.Join(repo, "FAKE.md")); !os.IsNotExist(err) {
		t.Fatal("the agent's file must never reach the main checkout")
	}
}

func TestStoreErrorIsReturned(t *testing.T) {
	repo := initRepo(t)
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules(), Store: failingStore{}}
	s, err := r.Start(context.Background(), Options{Repo: repo, Prompt: "add a note", ForceAgent: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Finish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.Drop(); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("want the store's error, got %v", err)
	}
}

func TestNoStoreIsFine(t *testing.T) {
	repo := initRepo(t)
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules(), Out: &bytes.Buffer{}}
	if _, err := r.Run(context.Background(), Options{Repo: repo, Prompt: "add a note", ForceAgent: "fake"}); err != nil {
		t.Fatal(err)
	}
}

func TestRunPrintsEventsAndSumsCost(t *testing.T) {
	repo := initRepo(t)
	ag := scripted{write: "NOTE.md", evs: []agent.Event{
		{Kind: agent.EventText, Text: "reading the code"},
		{Kind: agent.EventTool, Text: "Edit"},
		{Kind: agent.EventRaw, Raw: "noise"},
		{Kind: agent.EventDone, CostUSD: 0.5},
		{Kind: agent.EventDone, CostUSD: 0.25},
	}}
	var out bytes.Buffer
	r := &Runner{Agents: map[string]agent.Agent{"s": ag}, Router: router.DefaultRules(), Out: &out}
	res, err := r.Run(context.Background(), Options{Repo: repo, Prompt: "p", ForceAgent: "s", TestCommand: "test -f NOTE.md"})
	if err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"-> s (forced with --agent)", "   reading the code", "   [tool] Edit"} {
		if !strings.Contains(got, want) {
			t.Errorf("output is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "noise") {
		t.Errorf("raw lines should not be printed:\n%s", got)
	}
	o := res.Outcome
	if o.CostUSD != 0.75 || !o.TestsRan || !o.TestsPass || o.Kept == nil || *o.Kept {
		t.Fatalf("outcome %+v; want cost 0.75, tests passed, dropped", o)
	}
	if res.Failure() != "" {
		t.Fatalf("Failure() = %q", res.Failure())
	}
}

func TestRunPrintsAgentErrorAndTestFailure(t *testing.T) {
	repo := initRepo(t)
	var out bytes.Buffer
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules(), Out: &out}
	res, err := r.Run(context.Background(), Options{Repo: repo, Prompt: "please fail", ForceAgent: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "[error] fake failed on request") {
		t.Fatalf("the agent's error should be printed:\n%s", out.String())
	}
	if !res.Test.Skipped {
		t.Fatal("tests must be skipped after an agent error")
	}

	res, err = r.Run(context.Background(), Options{Repo: initRepo(t), Prompt: "add a note", ForceAgent: "fake", TestCommand: "false"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Failure() != "the tests failed" {
		t.Fatalf("Failure() = %q", res.Failure())
	}
}

func TestRunWithoutTestCommandSkipsTests(t *testing.T) {
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules(), Out: &bytes.Buffer{}}
	res, err := r.Run(context.Background(), Options{Repo: initRepo(t), Prompt: "add a note", ForceAgent: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome.TestsRan || res.Failure() != "" {
		t.Fatalf("with no test command nothing runs and nothing fails: %+v", res.Outcome)
	}
}

func TestRunStartErrorIsReturned(t *testing.T) {
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules(), Out: &bytes.Buffer{}}
	if _, err := r.Run(context.Background(), Options{Repo: t.TempDir(), Prompt: "p", ForceAgent: "fake"}); err == nil {
		t.Fatal("want an error outside a git repo")
	}
}

func TestRouterPicksTheAgentWhenNotForced(t *testing.T) {
	repo := initRepo(t)
	rules := router.DefaultRules()
	want := rules.Route("fix the bug").Agent
	reg := map[string]agent.Agent{}
	for name := range agent.Registry() {
		reg[name] = agent.NewFake()
	}
	r := &Runner{Agents: reg, Router: rules}
	s, err := r.Start(context.Background(), Options{Repo: repo, Prompt: "fix the bug"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Abort() }()
	for range s.Events() {
	}
	if s.Decision.Agent != want || s.Decision.Reason == ForcedReason {
		t.Fatalf("decision %+v, want the router's %q", s.Decision, want)
	}
}

// breaksWorktree deletes its worktree's .git file, so git no longer sees a
// worktree there.
type breaksWorktree struct{}

func (breaksWorktree) Name() string { return "vandal" }
func (breaksWorktree) Run(_ context.Context, _ agent.Task, dir string) (<-chan agent.Event, error) {
	ch := make(chan agent.Event, 1)
	if err := os.Remove(filepath.Join(dir, ".git")); err != nil {
		ch <- agent.Event{Kind: agent.EventError, Text: err.Error()}
	} else {
		ch <- agent.Event{Kind: agent.EventDone}
	}
	close(ch)
	return ch, nil
}

func TestRunFailsWhenTheDiffCannotBeRead(t *testing.T) {
	repo := initRepo(t)
	st := &store.JSONL{Path: filepath.Join(t.TempDir(), "o.jsonl")}
	r := &Runner{Agents: map[string]agent.Agent{"vandal": breaksWorktree{}}, Router: router.DefaultRules(), Store: st, Out: &bytes.Buffer{}}
	res, err := r.Run(context.Background(), Options{Repo: repo, Prompt: "p", ForceAgent: "vandal"})
	if err == nil {
		t.Fatalf("want an error when git cannot read the worktree, got %+v", res)
	}
	if saved, _ := st.List(); len(saved) != 0 {
		t.Fatalf("a run with no result should record nothing, got %+v", saved)
	}
}
