//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRun_HappyPath is the core promise of sb run: the agent works in its own
// worktree, the change lands on sb/<id>, the main checkout is untouched and
// one outcome is logged.
func TestRun_HappyPath(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	head := gitOK(t, w.Env, w.Repo, "rev-parse", "HEAD")

	stdout, stderr, code := w.sb("run", "--plain", "--agent", "fake", "add a note")
	if code != 0 {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	s := parseSummary(t, stdout)
	if s.Agent != "fake" || s.Status != "ok" || s.Tests != "not run" || s.Cost != "0.0000" {
		t.Errorf("summary = %+v", s)
	}
	mustContain(t, "stdout", stdout,
		"-> fake (forced with --agent)\n",
		"   editing FAKE.md\n",
		"+++ b/FAKE.md",
		"+add a note",
	)

	w.assertPristine()
	if got := gitOK(t, w.Env, w.Repo, "rev-parse", "HEAD"); got != head {
		t.Errorf("main HEAD moved: %s -> %s", head, got)
	}

	// The branch holds exactly one new commit with FAKE.md on top of HEAD.
	if b := w.sbBranches(); len(b) != 1 || b[0] != s.Branch {
		t.Fatalf("sb branches = %v, want [%s]", b, s.Branch)
	}
	if got := gitRaw(t, w.Env, w.Repo, "show", s.Branch+":FAKE.md"); got != "add a note\n" {
		t.Errorf("FAKE.md on %s = %q", s.Branch, got)
	}
	if got := gitOK(t, w.Env, w.Repo, "rev-parse", s.Branch+"~1"); got != head {
		t.Errorf("%s~1 = %s, want HEAD %s", s.Branch, got, head)
	}
	if got := gitOK(t, w.Env, w.Repo, "log", "-1", "--format=%s", s.Branch); got != "switchboard: fake: add a note" {
		t.Errorf("commit subject = %q", got)
	}
	if got := gitOK(t, w.Env, w.Repo, "diff", "--name-only", head, s.Branch); got != "FAKE.md" {
		t.Errorf("files changed on branch = %q, want only FAKE.md", got)
	}

	out := w.outcomes()
	if len(out) != 1 {
		t.Fatalf("want 1 outcome, got %d: %+v", len(out), out)
	}
	o := out[0]
	if o.Agent != "fake" || o.Prompt != "add a note" || o.ID != s.ID || o.Reason != "forced with --agent" {
		t.Errorf("outcome = %+v", o)
	}
	if o.Kept == nil || !*o.Kept {
		t.Errorf("kept = %s, want true", boolp(o.Kept))
	}
	if o.TestsRan || o.TestsPass || o.AgentError != "" || o.CostUSD != 0 || o.DurationMS < 0 {
		t.Errorf("outcome = %+v", o)
	}
}

func TestRun_TestCommand(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, test             string
		wantCode               int
		wantStatus, wantTests  string
		wantStderr             string
		wantTestsRan, wantPass bool
	}{
		{name: "passing tests", test: "test -f FAKE.md && grep -qx 'add a note' FAKE.md", wantCode: 0,
			wantStatus: "ok", wantTests: "passed", wantTestsRan: true, wantPass: true},
		{name: "failing tests", test: "false", wantCode: 1,
			wantStatus: "tests-failed", wantTests: "failed", wantStderr: "sb: the tests failed\n", wantTestsRan: true},
		{name: "missing test binary", test: "definitely-not-a-command-e2e", wantCode: 1,
			wantStatus: "tests-failed", wantTests: "failed", wantStderr: "sb: the tests failed\n", wantTestsRan: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			stdout, stderr, code := w.sb("run", "--plain", "--agent", "fake", "--test", tc.test, "add a note")
			if code != tc.wantCode {
				t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tc.wantCode, stdout, stderr)
			}
			if stderr != tc.wantStderr {
				t.Errorf("stderr = %q, want %q", stderr, tc.wantStderr)
			}
			s := parseSummary(t, stdout)
			if s.Status != tc.wantStatus || s.Tests != tc.wantTests {
				t.Errorf("summary = %+v", s)
			}
			w.assertPristine()
			out := w.outcomes()
			if len(out) != 1 {
				t.Fatalf("want 1 outcome, got %+v", out)
			}
			if out[0].TestsRan != tc.wantTestsRan || out[0].TestsPass != tc.wantPass {
				t.Errorf("outcome tests_ran=%v tests_pass=%v", out[0].TestsRan, out[0].TestsPass)
			}
			// The change is kept for inspection even when tests fail.
			if got := gitRaw(t, w.Env, w.Repo, "show", s.Branch+":FAKE.md"); got != "add a note\n" {
				t.Errorf("FAKE.md on branch = %q", got)
			}
		})
	}
}

// The tests run inside the task's worktree, not the main checkout.
func TestRun_TestsRunInWorktree(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	where := filepath.Join(w.Root, "pwd.txt")
	stdout, stderr, code := w.sb("run", "--plain", "--agent", "fake", "--test", "pwd > '"+where+"'", "add a note")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	b, err := os.ReadFile(where)
	if err != nil {
		t.Fatal(err)
	}
	s := parseSummary(t, stdout)
	wantSuffix := filepath.Join(".git", "switchboard", s.ID)
	if got := strings.TrimSpace(string(b)); !strings.HasSuffix(got, wantSuffix) {
		t.Errorf("tests ran in %q, want a path ending in %q", got, wantSuffix)
	}
	w.assertPristine()
}

func TestRun_AgentFailureSkipsTests(t *testing.T) {
	t.Parallel()
	for _, prompt := range []string{"please fail", "PLEASE FAIL LOUDLY"} {
		t.Run(prompt, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			marker := filepath.Join(w.Root, "tests-ran")
			stdout, stderr, code := w.sb("run", "--plain", "--agent", "fake", "--test", "touch '"+marker+"'", prompt)
			if code != 1 {
				t.Fatalf("exit %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
			}
			if stderr != "sb: the agent failed: fake failed on request\n" {
				t.Errorf("stderr = %q", stderr)
			}
			s := parseSummary(t, stdout)
			if s.Status != "agent-failed" || s.Tests != "not run" {
				t.Errorf("summary = %+v", s)
			}
			mustContain(t, "stdout", stdout, "   [error] fake failed on request\n")
			if _, err := os.Stat(marker); err == nil {
				t.Error("the test command ran after the agent failed")
			}
			w.assertPristine()
			out := w.outcomes()
			if len(out) != 1 {
				t.Fatalf("want 1 outcome, got %+v", out)
			}
			if out[0].AgentError != "fake failed on request" || out[0].TestsRan || out[0].Prompt != prompt {
				t.Errorf("outcome = %+v", out[0])
			}
			// Nothing was made, so nothing may be committed on the branch.
			for _, b := range w.sbBranches() {
				if n := gitOK(t, w.Env, w.Repo, "rev-list", "--count", "main.."+b); n != "0" {
					t.Errorf("branch %s has %s commits after a failed run", b, n)
				}
			}
		})
	}
}

func TestRun_KeepFalseDropsBranch(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	stdout, stderr, code := w.sb("run", "--plain", "--agent", "fake", "--keep=false", "--test", "test -f FAKE.md", "add a note")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	s := parseSummary(t, stdout)
	if s.Status != "ok" || s.Tests != "passed" {
		t.Errorf("summary = %+v", s)
	}
	if b := w.sbBranches(); len(b) != 0 {
		t.Errorf("sb branches remain after --keep=false: %v", b)
	}
	if _, err := git(w.Env, w.Repo, "rev-parse", "--verify", "--quiet", s.Branch); err == nil {
		t.Errorf("%s still resolves", s.Branch)
	}
	w.assertPristine()
	out := w.outcomes()
	if len(out) != 1 || out[0].Kept == nil || *out[0].Kept {
		t.Fatalf("want one outcome with kept=false, got %+v", out)
	}
}

// Outcomes append: two runs in two repos sharing one HOME log two lines.
func TestRun_OutcomesAppend(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	other := newRepo(t, w.Env, filepath.Join(w.Root, "other"))
	if _, stderr, code := w.sb("run", "--plain", "--agent", "fake", "first note"); code != 0 {
		t.Fatalf("first run: %s", stderr)
	}
	if _, stderr, code := runSB(t, w.Env, w.Root, "run", "--plain", "--agent", "fake", "--repo", other, "second note"); code != 0 {
		t.Fatalf("second run: %s", stderr)
	}
	out := w.outcomes()
	if len(out) != 2 || out[0].Prompt != "first note" || out[1].Prompt != "second note" {
		t.Fatalf("outcomes = %+v", out)
	}
}

// --repo can point at a subdirectory; sb works from the repo's top level.
func TestRun_RepoFlagSubdir(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	sub := filepath.Join(w.Repo, "pkg", "deep")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runSB(t, w.Env, w.Root, "run", "--plain", "--agent", "fake", "--repo", sub, "add a note")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	s := parseSummary(t, stdout)
	// The fake writes FAKE.md at the worktree root, i.e. the repo's top level.
	if got := gitRaw(t, w.Env, w.Repo, "show", s.Branch+":FAKE.md"); got != "add a note\n" {
		t.Errorf("FAKE.md = %q", got)
	}
}

func TestRun_Errors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		args       []string
		inRoot     bool // run from the temp root rather than the repo
		wantCode   int
		wantStderr []string
	}{
		{name: "no task", args: []string{"--plain", "--agent", "fake"},
			wantCode: 1, wantStderr: []string{"sb: run needs a task\n"}},
		{name: "unknown agent", args: []string{"--plain", "--agent", "nope", "add a note"},
			wantCode: 1, wantStderr: []string{`sb: unknown agent "nope"` + "\n"}},
		{name: "unknown sandbox", args: []string{"--plain", "--agent", "fake", "--sandbox", "bogus", "add a note"},
			wantCode: 1, wantStderr: []string{`sb: unknown sandbox "bogus" (use none or docker)` + "\n"}},
		{name: "repo is not a git repo", args: []string{"--plain", "--agent", "fake", "--repo", "{root}/plain-dir", "add a note"},
			inRoot: true, wantCode: 1, wantStderr: []string{"sb: git rev-parse --show-toplevel", "not a git repository"}},
		{name: "repo does not exist", args: []string{"--plain", "--agent", "fake", "--repo", "{root}/missing", "add a note"},
			inRoot: true, wantCode: 1, wantStderr: []string{"sb: git rev-parse --show-toplevel", "missing"}},
		{name: "cwd is not a git repo", args: []string{"--plain", "--agent", "fake", "add a note"},
			inRoot: true, wantCode: 1, wantStderr: []string{"not a git repository"}},
		{name: "undefined flag", args: []string{"--plain", "--nope", "add a note"},
			wantCode: 2, wantStderr: []string{"flag provided but not defined: -nope"}},
		{name: "bad duration", args: []string{"--plain", "--timeout", "soon", "add a note"},
			wantCode: 2, wantStderr: []string{`invalid value "soon" for flag -timeout`}},
		{name: "prompt with a leading dash needs --", args: []string{"--plain", "--agent", "fake", "-- weird"},
			wantCode: 2, wantStderr: []string{"flag provided but not defined: - weird"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			if err := os.MkdirAll(filepath.Join(w.Root, "plain-dir"), 0o755); err != nil {
				t.Fatal(err)
			}
			args := []string{"run"}
			for _, a := range tc.args {
				args = append(args, strings.ReplaceAll(a, "{root}", w.Root))
			}
			dir := w.Repo
			if tc.inRoot {
				dir = w.Root
			}
			stdout, stderr, code := runSB(t, w.Env, dir, args...)
			if code != tc.wantCode {
				t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tc.wantCode, stdout, stderr)
			}
			mustContain(t, "stderr", stderr, tc.wantStderr...)
			if summaryRE.MatchString(stdout) {
				t.Errorf("a failed start printed a summary:\n%s", stdout)
			}
			// A run that never started leaves nothing behind.
			w.assertPristine()
			if b := w.sbBranches(); len(b) != 0 {
				t.Errorf("branches left: %v", b)
			}
			if o := w.outcomes(); len(o) != 0 {
				t.Errorf("outcomes written: %+v", o)
			}
		})
	}
}
