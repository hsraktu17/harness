//go:build slt

// Package slt holds service-level tests: they build the real sb binary and
// drive it from outside, as a user would, with mock claude and codex CLIs on
// the PATH. They use Swiggy's Grill (stubs, action, assertions, cleaners).
//
//	go test -tags slt ./slt/...
package slt

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Swiggy/grill"
)

var sbBin string

// hostSecret is read by the mock agents' probe (see testdata/claude).
const hostSecret = "/tmp/sb-slt-host-secret"

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "sb-slt-bin")
	if err != nil {
		panic(err)
	}
	sbBin = filepath.Join(dir, "sb")
	build := exec.Command("go", "build", "-o", sbBin, "../cmd/sb")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "building sb:", err)
		os.Exit(1)
	}
	// A file on the host that a sandboxed agent must not see.
	if err := os.WriteFile(hostSecret, []byte("host only\n"), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "writing the host secret:", err)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	_ = os.Remove(hostSecret)
	os.Exit(code)
}

// env is one isolated world for a test case: a git repo, a HOME for the
// outcome log, and a bin dir holding the mock CLIs.
type env struct {
	t     *testing.T
	root  string
	Repo  string
	Home  string
	Bin   string
	Mocks string // where the mocks record their args
	Vars  []string

	Stdout, Stderr string
	ExitCode       int
}

func newEnv(t *testing.T) *env { return &env{t: t} }

// Setup is a Grill stub: a fresh repo with one commit, plus mock CLIs.
func (e *env) Setup(extraEnv ...string) grill.Stub {
	return grill.StubFunc(func() error {
		root, err := os.MkdirTemp("", "sb-slt")
		if err != nil {
			return err
		}
		e.root = root
		e.Repo, e.Home = filepath.Join(root, "repo"), filepath.Join(root, "home")
		e.Bin, e.Mocks = filepath.Join(root, "bin"), filepath.Join(root, "mocks")
		for _, d := range []string{e.Repo, e.Home, e.Bin, e.Mocks} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return err
			}
		}
		for _, name := range []string{"claude", "codex"} {
			src, err := os.ReadFile(filepath.Join("testdata", name))
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(e.Bin, name), src, 0o755); err != nil {
				return err
			}
		}
		if err := os.WriteFile(filepath.Join(e.Repo, "README.md"), []byte("demo\n"), 0o644); err != nil {
			return err
		}
		for _, args := range [][]string{
			{"init", "-q", "-b", "main"},
			{"add", "-A"},
			{"-c", "user.name=slt", "-c", "user.email=slt@example.com", "commit", "-q", "-m", "init"},
		} {
			if _, err := e.git(args...); err != nil {
				return err
			}
		}
		e.Vars = append([]string{
			"HOME=" + e.Home,
			"PATH=" + e.Bin + string(os.PathListSeparator) + os.Getenv("PATH"),
			"MOCK_DIR=" + e.Mocks,
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=" + os.DevNull,
		}, extraEnv...)
		return nil
	})
}

// Cleanup is a Grill cleaner.
func (e *env) Cleanup() grill.Cleaner {
	return grill.CleanerFunc(func() error { return os.RemoveAll(e.root) })
}

// Sb is a Grill action: run the sb binary in the repo and capture the result.
func (e *env) Sb(args ...string) func() interface{} {
	return func() interface{} {
		cmd := exec.Command(sbBin, args...)
		cmd.Dir = e.Repo
		cmd.Env = append(os.Environ(), e.Vars...)
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		e.Stdout, e.Stderr = out.String(), errb.String()
		var exit *exec.ExitError
		switch {
		case err == nil:
			e.ExitCode = 0
		case errors.As(err, &exit):
			e.ExitCode = exit.ExitCode()
		default:
			e.ExitCode = -1
		}
		return grill.ActionOutput(e.ExitCode)
	}
}

func (e *env) git(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = e.Repo
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

// --- assertions ---

func (e *env) StdoutContains(want ...string) grill.Assertion {
	return grill.AssertionFunc(func() error {
		for _, w := range want {
			if !strings.Contains(e.Stdout, w) {
				return fmt.Errorf("stdout lacks %q:\n%s\nstderr:\n%s", w, e.Stdout, e.Stderr)
			}
		}
		return nil
	})
}

func (e *env) StderrContains(want string) grill.Assertion {
	return grill.AssertionFunc(func() error {
		if !strings.Contains(e.Stderr, want) {
			return fmt.Errorf("stderr lacks %q:\n%s", want, e.Stderr)
		}
		return nil
	})
}

// MockCalledWith checks the args a mock CLI received, in order.
func (e *env) MockCalledWith(name string, want ...string) grill.Assertion {
	return grill.AssertionFunc(func() error {
		b, err := os.ReadFile(filepath.Join(e.Mocks, name+".args"))
		if err != nil {
			return fmt.Errorf("%s was not called: %v", name, err)
		}
		got := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
			return fmt.Errorf("%s args:\n got %q\nwant %q", name, got, want)
		}
		return nil
	})
}

// MockRanInWorktree checks the agent ran in a Switchboard worktree, not the repo.
func (e *env) MockRanInWorktree(name string) grill.Assertion {
	return grill.AssertionFunc(func() error {
		b, err := os.ReadFile(filepath.Join(e.Mocks, name+".cwd"))
		if err != nil {
			return fmt.Errorf("%s was not called: %v", name, err)
		}
		if cwd := strings.TrimSpace(string(b)); !strings.Contains(cwd, filepath.Join(".git", "switchboard")) {
			return fmt.Errorf("%s ran in %s, want a worktree under .git/switchboard", name, cwd)
		}
		return nil
	})
}

func (e *env) MockNotCalled(name string) grill.Assertion {
	return grill.AssertionFunc(func() error {
		if _, err := os.Stat(filepath.Join(e.Mocks, name+".args")); err == nil {
			return fmt.Errorf("%s should not have been called", name)
		}
		return nil
	})
}

// BranchHasFile checks the one sb/* branch holds file.
func (e *env) BranchHasFile(file string) grill.Assertion {
	return grill.AssertionFunc(func() error {
		br, err := e.git("branch", "--list", "sb/*", "--format=%(refname:short)")
		if err != nil {
			return err
		}
		if br == "" {
			return fmt.Errorf("no sb/* branch was kept")
		}
		files, err := e.git("show", "--name-only", "--format=", br)
		if err != nil {
			return err
		}
		if !strings.Contains(files, file) {
			return fmt.Errorf("branch %s has %q, want %s", br, files, file)
		}
		return nil
	})
}

func (e *env) NoSbBranch() grill.Assertion {
	return grill.AssertionFunc(func() error {
		br, err := e.git("branch", "--list", "sb/*")
		if err != nil {
			return err
		}
		if br != "" {
			return fmt.Errorf("want no sb/* branch, have %s", br)
		}
		return nil
	})
}

// RepoUntouched checks the user's checkout is clean: agents only touch worktrees.
func (e *env) RepoUntouched() grill.Assertion {
	return grill.AssertionFunc(func() error {
		st, err := e.git("status", "--porcelain")
		if err != nil {
			return err
		}
		if st != "" {
			return fmt.Errorf("the repo checkout changed:\n%s", st)
		}
		return nil
	})
}

type outcome struct {
	Agent      string  `json:"agent"`
	Reason     string  `json:"reason"`
	TestsRan   bool    `json:"tests_ran"`
	TestsPass  bool    `json:"tests_pass"`
	AgentError string  `json:"agent_error"`
	Kept       *bool   `json:"kept"`
	CostUSD    float64 `json:"cost_usd"`
}

// Outcome checks the one line sb wrote to the outcome log.
func (e *env) Outcome(check func(o outcome) error) grill.Assertion {
	return grill.AssertionFunc(func() error {
		f, err := os.Open(filepath.Join(e.Home, ".switchboard", "outcomes.jsonl"))
		if err != nil {
			return fmt.Errorf("no outcome log: %v", err)
		}
		defer func() { _ = f.Close() }()
		var lines []string
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			lines = append(lines, sc.Text())
		}
		if len(lines) != 1 {
			return fmt.Errorf("want 1 outcome, have %d", len(lines))
		}
		var o outcome
		if err := json.Unmarshal([]byte(lines[0]), &o); err != nil {
			return err
		}
		return check(o)
	})
}

// BranchFileContains checks a file on the one sb/* branch holds each want.
func (e *env) BranchFileContains(file string, want ...string) grill.Assertion {
	return grill.AssertionFunc(func() error {
		br, err := e.git("branch", "--list", "sb/*", "--format=%(refname:short)")
		if err != nil {
			return err
		}
		if br == "" {
			return fmt.Errorf("no sb/* branch was kept")
		}
		body, err := e.git("show", br+":"+file)
		if err != nil {
			return err
		}
		for _, w := range want {
			if !strings.Contains(body, w) {
				return fmt.Errorf("%s on %s lacks %q:\n%s", file, br, w, body)
			}
		}
		return nil
	})
}
