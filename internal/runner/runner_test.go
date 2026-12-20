package runner

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hsraktu17/harness/internal/agent"
	"github.com/hsraktu17/harness/internal/router"
	"github.com/hsraktu17/harness/internal/store"
)

func initRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-q", "-m", "init")
	return dir
}

func TestRunWithFakeAgent(t *testing.T) {
	repo := initRepo(t)
	st := &store.JSONL{Path: filepath.Join(t.TempDir(), "o.jsonl")}
	var buf bytes.Buffer
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules(), Store: st, Out: &buf}

	res, err := r.Run(context.Background(), Options{
		Repo: repo, Prompt: "add a note", ForceAgent: "fake", TestCommand: "test -f FAKE.md", KeepBranch: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Outcome.TestsPass || !strings.Contains(res.Diff, "FAKE.md") {
		t.Fatalf("unexpected result: %+v\n%s", res.Outcome, buf.String())
	}
	cmd := exec.Command("git", "show", "--stat", res.Branch)
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "FAKE.md") {
		t.Fatalf("branch %s should hold the change: %v %s", res.Branch, err, out)
	}
	saved, _ := st.List()
	if len(saved) != 1 {
		t.Fatalf("want 1 saved outcome, got %d", len(saved))
	}
}

func TestFailedAgentIsAFailureEvenIfTestsWouldPass(t *testing.T) {
	repo := initRepo(t)
	st := &store.JSONL{Path: filepath.Join(t.TempDir(), "o.jsonl")}
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules(), Store: st, Out: &bytes.Buffer{}}

	// The fake agent fails on "fail"; "true" would pass on the untouched repo.
	res, err := r.Run(context.Background(), Options{
		Repo: repo, Prompt: "please fail", ForceAgent: "fake", TestCommand: "true", KeepBranch: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	o := res.Outcome
	if o.AgentError == "" || o.TestsRan || o.TestsPass {
		t.Fatalf("a failed agent must skip the tests: %+v", o)
	}
	if f := res.Failure(); !strings.HasPrefix(f, "the agent failed") {
		t.Fatalf("Failure() = %q", f)
	}
	saved, _ := st.List()
	if len(saved) != 1 || saved[0].AgentError == "" {
		t.Fatalf("the failed run should still be recorded: %+v", saved)
	}
}

func TestFailure(t *testing.T) {
	for _, c := range []struct {
		o    store.Outcome
		want string
	}{
		{store.Outcome{}, ""},
		{store.Outcome{TestsRan: true, TestsPass: true}, ""},
		{store.Outcome{TestsRan: true}, "the tests failed"},
		{store.Outcome{AgentError: "boom"}, "the agent failed: boom"},
	} {
		if got := (&Result{Outcome: c.o}).Failure(); got != c.want {
			t.Errorf("%+v: got %q, want %q", c.o, got, c.want)
		}
	}
}

func TestForceReason(t *testing.T) {
	for _, c := range []struct {
		name, reason, want string
	}{
		{"custom reason", "picked in the TUI", "picked in the TUI"},
		{"empty keeps the flag reason", "", "forced with --agent"},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo := initRepo(t)
			st := &store.JSONL{Path: filepath.Join(t.TempDir(), "o.jsonl")}
			r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules(), Store: st, Out: &bytes.Buffer{}}

			// "fix the bug" would route to claude; the forced agent wins.
			s, err := r.Start(context.Background(), Options{
				Repo: repo, Prompt: "fix the bug", ForceAgent: "fake", ForceReason: c.reason,
			})
			if err != nil {
				t.Fatal(err)
			}
			if d := s.Decision; d.Agent != "fake" || d.Reason != c.want || d.Confidence != 1 {
				t.Fatalf("decision = %+v, want fake / %q / 1", d, c.want)
			}
			for range s.Events() {
			}
			res, err := s.Finish(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if res.Outcome.Reason != c.want {
				t.Fatalf("result reason = %q, want %q", res.Outcome.Reason, c.want)
			}
			if err := s.Drop(); err != nil {
				t.Fatal(err)
			}
			saved, err := st.List()
			if err != nil {
				t.Fatal(err)
			}
			if len(saved) != 1 || saved[0].Agent != "fake" || saved[0].Reason != c.want {
				t.Fatalf("saved outcome = %+v, want reason %q", saved, c.want)
			}
		})
	}
}

func TestForceReasonIgnoredWithoutForceAgent(t *testing.T) {
	repo := initRepo(t)
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules(), Out: &bytes.Buffer{}}
	r.Router.Default = "fake" // route to the fake agent without forcing it
	s, err := r.Start(context.Background(), Options{Repo: repo, Prompt: "add a note", ForceReason: "picked in the TUI"})
	if err != nil {
		t.Fatal(err)
	}
	for range s.Events() {
	}
	if _, err := s.Finish(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Drop() }()
	if s.Decision.Reason == "picked in the TUI" || s.Decision.Confidence == 1 {
		t.Fatalf("a reason without a forced agent should not change the routing: %+v", s.Decision)
	}
}

// App.Stop (internal/tui/app.go) calls Finish when sb exits with a run open,
// and the run view may have its own Finish in flight at that moment (an
// interrupt while the tests run). Finish should then be safe to call twice,
// at once, and run the tests only once.
func TestFinishTwiceConcurrently(t *testing.T) {
	repo := initRepo(t)
	r := &Runner{Agents: agent.Registry(), Router: router.DefaultRules(), Out: &bytes.Buffer{}}
	count := filepath.Join(t.TempDir(), "count")
	s, err := r.Start(context.Background(), Options{
		Repo: repo, Prompt: "add a note", ForceAgent: "fake", TestCommand: "echo x >> " + count,
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan *Result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			res, err := s.Finish(context.Background())
			if err != nil {
				t.Error(err)
			}
			done <- res
		}()
	}
	a, b := <-done, <-done
	if a != b {
		t.Fatal("both calls should return the same result")
	}
	if n, _ := os.ReadFile(count); strings.Count(string(n), "x") != 1 {
		t.Fatalf("the tests ran %d times, want 1", strings.Count(string(n), "x"))
	}
	_ = s.Drop()
}
