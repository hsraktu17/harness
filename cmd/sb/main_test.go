package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hsraktu17/harness/internal/agent"
	"github.com/hsraktu17/harness/internal/eval"
	"github.com/hsraktu17/harness/internal/store"
)

// capture runs f with os.Stdout sent to a pipe and returns what it printed.
// A pipe is never a terminal, so the commands take their plain paths.
func capture(t *testing.T, f func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	ferr := f()
	os.Stdout = old
	_ = w.Close()
	return <-done, ferr
}

// sandboxHome points HOME at a temp dir, so nothing touches the real
// ~/.switchboard, and returns it.
func sandboxHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func newFlagSet() *flag.FlagSet { return flag.NewFlagSet("test", flag.ContinueOnError) }

func initRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "test"},
		{"commit", "-q", "--allow-empty", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

func TestCmdRoute(t *testing.T) {
	out, err := capture(t, func() error { return cmdRoute([]string{"fix", "the", "bug"}) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "confidence") || !strings.HasSuffix(out, "\n") {
		t.Fatalf("route printed %q", out)
	}
	if err := cmdRoute(nil); err == nil {
		t.Fatal("route with no task should be an error")
	}
}

func TestAgentNamesRealOnesFirst(t *testing.T) {
	reg := map[string]agent.Agent{
		"zeta":   agent.NewFake(),
		"codex":  agent.NewCodex(),
		"alpha":  agent.NewFake(),
		"claude": agent.NewClaude(),
	}
	got := agentNames(reg)
	if want := []string{"claude", "codex", "alpha", "zeta"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := agentNames(map[string]agent.Agent{"fake": agent.NewFake()}); !slices.Equal(got, []string{"fake"}) {
		t.Fatalf("got %v", got)
	}
}

func TestMissingCLIs(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	m := missingCLIs(false)
	if _, ok := m["claude"]; ok {
		t.Errorf("claude is on PATH: %v", m)
	}
	if msg, ok := m["codex"]; !ok || !strings.Contains(msg, "codex CLI is not on your PATH") {
		t.Errorf("codex should be reported missing: %v", m)
	}
	if m := missingCLIs(true); len(m) != 0 {
		t.Errorf("in a sandbox nothing is checked on the host: %v", m)
	}
}

func TestFirstLineOf(t *testing.T) {
	for in, want := range map[string]string{"": "", "one": "one", "one\ntwo": "one", "\nrest": ""} {
		if got := firstLineOf(in); got != want {
			t.Errorf("firstLineOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWriteFileMakesFolders(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a", "b", "report.md")
	if err := writeFile(p, func(w io.Writer) { _, _ = io.WriteString(w, "hello") }); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "hello" {
		t.Fatalf("got %q, %v", b, err)
	}
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(filepath.Join(blocker, "r.md"), func(io.Writer) {}); err == nil {
		t.Fatal("want an error when the folder is a file")
	}
	if err := writeFile(t.TempDir(), func(io.Writer) {}); err == nil {
		t.Fatal("want an error when the path is a folder")
	}
}

func TestCmdRunPlainKeepsTheChange(t *testing.T) {
	home := sandboxHome(t)
	repo := initRepo(t)
	out, err := capture(t, func() error {
		return cmdRun(context.Background(), []string{"--agent", "fake", "--repo", repo, "--test", "test -f FAKE.md", "add", "a", "note"})
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"agent=fake", "status=ok", "tests=passed", "branch=sb/", "FAKE.md"} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
	saved, err := (&store.JSONL{Path: filepath.Join(home, ".switchboard", "outcomes.jsonl")}).List()
	if err != nil || len(saved) != 1 || saved[0].Prompt != "add a note" || saved[0].Kept == nil || !*saved[0].Kept {
		t.Fatalf("outcome log: %+v, %v", saved, err)
	}
}

func TestCmdRunReportsFailures(t *testing.T) {
	sandboxHome(t)
	repo := initRepo(t)
	out, err := capture(t, func() error {
		return cmdRun(context.Background(), []string{"--agent", "fake", "--repo", repo, "--keep=false", "please", "fail"})
	})
	if err == nil || !strings.Contains(err.Error(), "the agent failed") {
		t.Fatalf("want the agent's failure as the error, got %v", err)
	}
	if !strings.Contains(out, "status=agent-failed") || !strings.Contains(out, "tests=not run") {
		t.Fatalf("output:\n%s", out)
	}

	out, err = capture(t, func() error {
		return cmdRun(context.Background(), []string{"--agent", "fake", "--repo", repo, "--test", "false", "add", "a", "note"})
	})
	if err == nil || err.Error() != "the tests failed" {
		t.Fatalf("want the test failure as the error, got %v", err)
	}
	if !strings.Contains(out, "status=tests-failed") || !strings.Contains(out, "tests=failed") {
		t.Fatalf("output:\n%s", out)
	}
}

func TestCmdRunErrors(t *testing.T) {
	sandboxHome(t)
	if err := cmdRun(context.Background(), []string{"--agent", "fake"}); err == nil || !strings.Contains(err.Error(), "needs a task") {
		t.Errorf("no task: got %v", err)
	}
	if err := cmdRun(context.Background(), []string{"--sandbox", "vm", "task"}); err == nil || !strings.Contains(err.Error(), "unknown sandbox") {
		t.Errorf("bad sandbox: got %v", err)
	}
	_, err := capture(t, func() error {
		return cmdRun(context.Background(), []string{"--agent", "nope", "--repo", initRepo(t), "task"})
	})
	if err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("unknown agent: got %v", err)
	}
	t.Setenv("HOME", "")
	if err := cmdRun(context.Background(), []string{"--agent", "fake", "task"}); err == nil {
		t.Error("with no home directory there is nowhere to log; want an error")
	}
}

func TestCmdTUIRefusesWithoutATerminal(t *testing.T) {
	_, err := capture(t, func() error { return cmdTUI(context.Background(), nil) })
	if err == nil || !strings.Contains(err.Error(), "needs a terminal") {
		t.Fatalf("got %v", err)
	}
	if err := cmdTUI(context.Background(), []string{"a task"}); err == nil || !strings.Contains(err.Error(), "takes no task") {
		t.Fatalf("got %v", err)
	}
}

func TestSandboxFlags(t *testing.T) {
	for _, c := range []struct {
		args    []string
		wantErr bool
	}{
		{nil, false},
		{[]string{"--sandbox", "none"}, false},
		{[]string{"--sandbox", "vm"}, true},
	} {
		fs := newFlagSet()
		build := sandboxFlags(fs)
		if err := fs.Parse(c.args); err != nil {
			t.Fatal(err)
		}
		sb, err := build()
		if (err != nil) != c.wantErr {
			t.Errorf("%v: err = %v", c.args, err)
		}
		if sb != nil {
			t.Errorf("%v: no sandbox should be nil so agents run directly, got %#v", c.args, sb)
		}
	}
}

func TestSandboxFlagsDockerMountsCodexLogin(t *testing.T) {
	home := sandboxHome(t)
	if err := os.Mkdir(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	// A docker that is installed, running and has every image.
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	fs := newFlagSet()
	build := sandboxFlags(fs)
	if err := fs.Parse([]string{"--sandbox", "docker", "--sandbox-image", "img:1"}); err != nil {
		t.Fatal(err)
	}
	sb, err := build()
	if err != nil {
		t.Fatal(err)
	}
	_, args := sb.Command("codex", nil, t.TempDir())
	cmd := strings.Join(args, " ")
	if !strings.Contains(cmd, filepath.Join(home, ".codex")+":/home/agent/.codex") || !strings.Contains(cmd, "img:1 codex") {
		t.Fatalf("docker command: %s", cmd)
	}
}

func TestCmdEvalWritesReport(t *testing.T) {
	sandboxHome(t)
	repo := initRepo(t)
	dir := t.TempDir()
	suite := filepath.Join(dir, "suite.json")
	body := `{"name":"mini","tasks":[
	  {"id":"note","repo":"` + repo + `","prompt":"add a note","test":"test -f FAKE.md"},
	  {"id":"boom","repo":"` + repo + `","prompt":"please fail","test":"true"}
	]}`
	if err := os.WriteFile(suite, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(dir, "out", "report.json")
	out, err := capture(t, func() error {
		return cmdEval(context.Background(), []string{"--agents", "fake", "--out", report, suite})
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"suite mini: 2 tasks x 1 agents", "note", "pass", "fail (fake failed on request)", "report: " + report} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
	b, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var rep eval.Report
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Suite != "mini" || len(rep.Results) != 2 || !rep.Results[0].Runs[0].Passed || rep.Results[1].Runs[0].Passed {
		t.Fatalf("report %+v", rep)
	}
}

func TestCmdEvalDefaultReportPath(t *testing.T) {
	home := sandboxHome(t)
	repo := initRepo(t)
	suite := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(suite, []byte(`{"name":"d","tasks":[{"id":"a","repo":"`+repo+`","prompt":"p","test":"true"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := capture(t, func() error { return cmdEval(context.Background(), []string{"--agents", "fake", suite}) }); err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(filepath.Join(home, ".switchboard", "evals", "d-*.json"))
	if len(matches) != 1 {
		t.Fatalf("want one report in ~/.switchboard/evals, got %v", matches)
	}
}

func TestCmdEvalErrors(t *testing.T) {
	sandboxHome(t)
	if err := cmdEval(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "one suite file") {
		t.Errorf("no suite: got %v", err)
	}
	if err := cmdEval(context.Background(), []string{"a.json", "b.json"}); err == nil {
		t.Error("two suites: want an error")
	}
	if err := cmdEval(context.Background(), []string{filepath.Join(t.TempDir(), "missing.json")}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing suite: got %v", err)
	}
	suite := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(suite, []byte(`{"name":"x","tasks":[{"id":"a","repo":".","prompt":"p","test":"true"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := capture(t, func() error { return cmdEval(context.Background(), []string{"--agents", "fake,gpt-9", suite}) })
	if err == nil || !strings.Contains(err.Error(), "gpt-9") {
		t.Errorf("unknown agent: got %v", err)
	}
	_, err = capture(t, func() error { return cmdEval(context.Background(), []string{"--sandbox", "vm", suite}) })
	if err == nil || !strings.Contains(err.Error(), "unknown sandbox") {
		t.Errorf("bad sandbox: got %v", err)
	}
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	repoSuite := filepath.Join(t.TempDir(), "r.json")
	if err := os.WriteFile(repoSuite, []byte(`{"name":"r","tasks":[{"id":"a","repo":"`+initRepo(t)+`","prompt":"p","test":"true"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = capture(t, func() error {
		return cmdEval(context.Background(), []string{"--agents", "fake", "--out", filepath.Join(blocker, "r.json"), repoSuite})
	})
	if err == nil {
		t.Error("an --out under a file should be an error, not a lost report")
	}
}

func TestCmdReviewList(t *testing.T) {
	out, err := capture(t, func() error { return cmdReview(context.Background(), []string{"--list"}) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "unit tests pass under the race detector") {
		t.Fatalf("--list should describe the checks:\n%s", out)
	}
	out, err = capture(t, func() error { return cmdReview(context.Background(), []string{"--list", "--llm", "fake"}) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "llm-review") {
		t.Fatalf("--llm should add the reviewer to the list:\n%s", out)
	}
}

func TestCmdReviewErrors(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"extra"}, "takes no arguments"},
		{[]string{"--fail-on", "catastrophic"}, "catastrophic"},
		{[]string{"--llm", "gpt-9"}, "gpt-9"},
		{[]string{"--checks", "no-such-check"}, "no-such-check"},
	} {
		if err := cmdReview(context.Background(), c.args); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: got %v, want an error with %q", c.args, err, c.want)
		}
	}
	bad := filepath.Join(t.TempDir(), "baseline.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cmdReview(context.Background(), []string{"--repo", t.TempDir(), "--checks", "fast", "--baseline", bad}); err == nil {
		t.Error("a broken baseline file should be an error")
	}
}
