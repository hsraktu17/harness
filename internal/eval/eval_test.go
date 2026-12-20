package eval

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
)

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

func TestEvalScoresAgentsAndRouter(t *testing.T) {
	repo := initRepo(t)
	suitePath := filepath.Join(t.TempDir(), "suite.json")
	suite := `{"name":"t","tasks":[
	  {"id":"fix","repo":"` + repo + `","prompt":"fix the bug","test":"test -f FAKE.md","type":"bugfix"},
	  {"id":"review","repo":"` + repo + `","prompt":"review this code","test":"test -f FAKE.md","type":"review"},
	  {"id":"impossible","repo":"` + repo + `","prompt":"add a note","test":"false"}
	]}`
	if err := os.WriteFile(suitePath, []byte(suite), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Load(suitePath)
	if err != nil {
		t.Fatal(err)
	}

	// "claude" solves everything; "codex" fails anything mentioning review.
	reg := map[string]agent.Agent{
		"claude": &agent.Fake{ID: "claude"},
		"codex":  &agent.Fake{ID: "codex", FailWords: []string{"review"}},
	}
	e := &Runner{Registry: reg, Router: router.DefaultRules()}
	rep, err := e.Run(context.Background(), s, Options{Agents: []string{"claude", "codex"}})
	if err != nil {
		t.Fatal(err)
	}

	sum := rep.Summarize()
	if sum.Agents[0].Passed != 2 || sum.Agents[1].Passed != 1 {
		t.Fatalf("pass counts: %+v", sum.Agents)
	}
	// Default rules send "fix" to claude (passes) and "review" to codex (fails).
	if sum.Solvable != 2 || sum.RouterHits != 1 {
		t.Fatalf("router: solvable=%d hits=%d", sum.Solvable, sum.RouterHits)
	}

	var buf bytes.Buffer
	sum.Print(&buf)
	if !strings.Contains(buf.String(), "1/2 (50%)") {
		t.Fatalf("summary:\n%s", buf.String())
	}
}

func TestLoadValidates(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(p, []byte(`{"tasks":[{"id":"x","repo":"."}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Fatal("want error for task without prompt and test")
	}
}

func TestLoadRejectsOptionLikeRepoAndCommit(t *testing.T) {
	for _, task := range []string{
		`{"id":"a","repo":"--upload-pack=touch /tmp/x://y","prompt":"p","test":"true"}`,
		`{"id":"a","repo":"-c core.fsmonitor=x","prompt":"p","test":"true"}`,
		`{"id":"a","repo":".","commit":"--orphan","prompt":"p","test":"true"}`,
	} {
		p := filepath.Join(t.TempDir(), "s.json")
		if err := os.WriteFile(p, []byte(`{"name":"s","tasks":[`+task+`]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil {
			t.Errorf("Load accepted %s", task)
		}
	}
}

func TestResolveRepoNeverPassesAnOption(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "pwned")
	cache := t.TempDir()
	// Reaches resolveRepo directly, past Load's check: the clone itself
	// must still refuse a URL that git would read as an option.
	if _, err := resolveRepo("--upload-pack=touch "+marker+"://x", cache); err == nil {
		t.Error("resolveRepo accepted an option-like URL")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("git ran a command from the repo URL")
	}
}
