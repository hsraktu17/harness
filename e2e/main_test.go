//go:build e2e

// Package e2e holds end-to-end tests: they build the real sb binary once and
// drive it from outside, as a user or CI would, with only the in-process fake
// agent. Every invocation gets its own git repo and its own HOME, so
// ~/.switchboard is isolated, and a PATH that starts with tripwire claude and
// codex scripts, so a real agent CLI can never run by mistake.
//
//	go test -tags e2e -race -count=1 ./e2e/...
//	E2E_RACE=1 go test -tags e2e ./e2e/...        # build sb itself with -race
//	E2E_KNOWN_ISSUES=1 go test -tags e2e ./e2e/... # also run known-bug tests
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var (
	sbBin    string // the compiled sb binary
	repoRoot string // the harness checkout these tests live in
	guardBin string // holds tripwire claude and codex scripts
	goEnv    map[string]string
)

func TestMain(m *testing.M) { os.Exit(run(m)) }

func run(m *testing.M) int {
	dir, err := os.MkdirTemp("", "sb-e2e-bin")
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()

	if err := setup(dir); err != nil {
		fmt.Fprintln(os.Stderr, "e2e setup:", err)
		return 1
	}
	return m.Run()
}

func setup(dir string) error {
	out, err := exec.Command("go", "env", "-json", "GOMOD", "GOMODCACHE", "GOCACHE", "GOPATH").Output()
	if err != nil {
		return fmt.Errorf("go env: %w", err)
	}
	if err := json.Unmarshal(out, &goEnv); err != nil {
		return fmt.Errorf("go env: %w", err)
	}
	if goEnv["GOMOD"] == "" || goEnv["GOMOD"] == os.DevNull {
		return errors.New("not inside the harness module")
	}
	repoRoot = filepath.Dir(goEnv["GOMOD"])

	sbBin = filepath.Join(dir, "sb")
	args := []string{"build", "-o", sbBin}
	if os.Getenv("E2E_RACE") == "1" {
		args = append(args, "-race")
	}
	args = append(args, "./cmd/sb")
	build := exec.Command("go", args...)
	build.Dir = repoRoot
	if b, err := build.CombinedOutput(); err != nil {
		return fmt.Errorf("go build: %v\n%s", err, b)
	}

	// Tripwires: if sb ever reaches for a real agent CLI, it finds these
	// first; they log the call and fail. Every test checks the log is empty.
	guardBin = filepath.Join(dir, "guard")
	if err := os.MkdirAll(guardBin, 0o755); err != nil {
		return err
	}
	for _, name := range []string{"claude", "codex", "docker"} {
		script := "#!/bin/sh\necho \"" + name + " $*\" >> \"$SB_E2E_GUARD_LOG\"\nexit 97\n"
		if err := os.WriteFile(filepath.Join(guardBin, name), []byte(script), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// world is one isolated environment: a temp root holding a git repo and a
// HOME, plus the environment sb runs with.
type world struct {
	t     *testing.T
	Root  string
	Repo  string
	Home  string
	Env   []string
	guard string
}

// newWorld makes a fresh world with a repo that has one commit.
func newWorld(t *testing.T) *world {
	t.Helper()
	root := t.TempDir()
	w := &world{t: t, Root: root, Home: filepath.Join(root, "home"), guard: filepath.Join(root, "guard.log")}
	if err := os.MkdirAll(w.Home, 0o755); err != nil {
		t.Fatal(err)
	}
	w.Env = sbEnv(w.Home, w.guard)
	w.Repo = newRepo(t, w.Env, filepath.Join(root, "repo"))
	t.Cleanup(func() {
		if b, err := os.ReadFile(w.guard); err == nil {
			t.Errorf("sb invoked a real agent or docker CLI:\n%s", b)
		}
	})
	return w
}

// sbEnv is a minimal, hermetic environment: temp HOME, fixed git identity,
// no system or global git config, no network for the go tool.
func sbEnv(home, guardLog string) []string {
	env := []string{
		"HOME=" + home,
		"PATH=" + guardBin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"SB_E2E_GUARD_LOG=" + guardLog,
		"GIT_AUTHOR_NAME=E2E Author",
		"GIT_AUTHOR_EMAIL=author@e2e.invalid",
		"GIT_COMMITTER_NAME=E2E Committer",
		"GIT_COMMITTER_EMAIL=committer@e2e.invalid",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		// The smoke suite runs go build in a worktree: reuse the host's
		// caches so a temp HOME does not mean re-downloading, and forbid the
		// network outright.
		"GOMODCACHE=" + goEnv["GOMODCACHE"],
		"GOCACHE=" + goEnv["GOCACHE"],
		"GOPATH=" + goEnv["GOPATH"],
		"GOPROXY=off",
		"GOTOOLCHAIN=local",
		"GOFLAGS=",
	}
	if tmp := os.Getenv("TMPDIR"); tmp != "" {
		env = append(env, "TMPDIR="+tmp)
	}
	return env
}

// newRepo creates a git repo at dir with one commit holding a README.
func newRepo(t *testing.T, env []string, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitOK(t, env, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# e2e fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOK(t, env, dir, "add", "README.md")
	gitOK(t, env, dir, "commit", "-q", "-m", "initial")
	return dir
}

// runSB runs the sb binary in dir and returns stdout, stderr and the exit
// code. Stdin and stdout are pipes, so sb never opens its interactive view.
func runSB(t *testing.T, env []string, dir string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, sbBin, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = strings.NewReader("")
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		code = exit.ExitCode()
	default:
		t.Fatalf("running sb %q: %v", args, err)
	}
	if ctx.Err() != nil {
		t.Fatalf("sb %q timed out\nstdout:\n%s\nstderr:\n%s", args, o.String(), e.String())
	}
	if strings.Contains(e.String(), "panic:") || strings.Contains(e.String(), "goroutine ") {
		t.Fatalf("sb %q panicked:\n%s", args, e.String())
	}
	if strings.Contains(e.String(), "WARNING: DATA RACE") {
		t.Fatalf("sb %q hit a data race:\n%s", args, e.String())
	}
	return o.String(), e.String(), code
}

// sb runs the binary inside this world's repo.
func (w *world) sb(args ...string) (stdout, stderr string, code int) {
	w.t.Helper()
	return runSB(w.t, w.Env, w.Repo, args...)
}

// git runs git in dir and returns trimmed combined output and any error.
func git(env []string, dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func gitOK(t *testing.T, env []string, dir string, args ...string) string {
	t.Helper()
	out, err := git(env, dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return out
}

// gitRaw returns git's stdout untrimmed, for exact file contents.
func gitRaw(t *testing.T, env []string, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return string(out)
}

// outcome mirrors one line of ~/.switchboard/outcomes.jsonl.
type outcome struct {
	ID         string  `json:"id"`
	At         string  `json:"at"`
	Prompt     string  `json:"prompt"`
	Agent      string  `json:"agent"`
	Reason     string  `json:"reason"`
	TestsRan   bool    `json:"tests_ran"`
	TestsPass  bool    `json:"tests_pass"`
	AgentError string  `json:"agent_error"`
	Kept       *bool   `json:"kept"`
	DurationMS int64   `json:"duration_ms"`
	CostUSD    float64 `json:"cost_usd"`
}

func (w *world) outcomesPath() string {
	return filepath.Join(w.Home, ".switchboard", "outcomes.jsonl")
}

// outcomes reads the outcome log strictly: every line must be valid JSON.
func (w *world) outcomes() []outcome {
	w.t.Helper()
	b, err := os.ReadFile(w.outcomesPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		w.t.Fatal(err)
	}
	var out []outcome
	for i, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		var o outcome
		dec := json.NewDecoder(strings.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&o); err != nil {
			w.t.Fatalf("outcomes.jsonl line %d is not JSON: %v\n%s", i+1, err, line)
		}
		out = append(out, o)
	}
	return out
}

// sbBranches lists the sb/* branches in the repo.
func (w *world) sbBranches() []string {
	w.t.Helper()
	out := gitOK(w.t, w.Env, w.Repo, "branch", "--list", "--format=%(refname:short)", "sb/*")
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// assertPristine checks the main checkout is untouched and no worktree is
// left behind.
func (w *world) assertPristine() {
	w.t.Helper()
	if st := gitOK(w.t, w.Env, w.Repo, "status", "--porcelain", "--untracked-files=all"); st != "" {
		w.t.Errorf("main checkout is dirty:\n%s", st)
	}
	if _, err := os.Stat(filepath.Join(w.Repo, "FAKE.md")); err == nil {
		w.t.Error("FAKE.md leaked into the main checkout")
	}
	if b, err := os.ReadFile(filepath.Join(w.Repo, "README.md")); err != nil || string(b) != "# e2e fixture\n" {
		w.t.Errorf("README.md changed: %q %v", b, err)
	}
	if head := gitOK(w.t, w.Env, w.Repo, "rev-parse", "--abbrev-ref", "HEAD"); head != "main" {
		w.t.Errorf("main checkout moved to %q", head)
	}
	wts := gitOK(w.t, w.Env, w.Repo, "worktree", "list", "--porcelain")
	if n := strings.Count(wts, "worktree "); n != 1 {
		w.t.Errorf("want 1 worktree, got %d:\n%s", n, wts)
	}
	ents, _ := os.ReadDir(filepath.Join(w.Repo, ".git", "switchboard"))
	if len(ents) != 0 {
		w.t.Errorf("leftover worktree dirs in .git/switchboard: %v", ents)
	}
}

// summary is the last line sb run prints.
var summaryRE = regexp.MustCompile(`(?m)^agent=(\S+) status=(\S+) tests=(not run|passed|failed) time=\S+ cost=\$(\d+\.\d{4}) branch=(sb/(\d{8}-\d{6}))$`)

type summary struct {
	Agent, Status, Tests, Cost, Branch, ID string
}

func parseSummary(t *testing.T, stdout string) summary {
	t.Helper()
	m := summaryRE.FindAllStringSubmatch(stdout, -1)
	if len(m) != 1 {
		t.Fatalf("want exactly one summary line in stdout, got %d:\n%s", len(m), stdout)
	}
	s := m[0]
	return summary{Agent: s[1], Status: s[2], Tests: s[3], Cost: s[4], Branch: s[5], ID: s[6]}
}

func mustContain(t *testing.T, what, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("%s: want it to contain %q, got:\n%s", what, want, got)
		}
	}
}

func boolp(b *bool) string {
	if b == nil {
		return "<nil>"
	}
	return fmt.Sprint(*b)
}
