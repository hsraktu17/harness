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
