//go:build e2e

package e2e

import (
	"strings"
	"testing"
)

func TestCLI_TopLevel(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	cases := []struct {
		name       string
		args       []string
		wantCode   int
		alsoOK     int    // a second accepted exit code, when not -1
		wantStdout string // exact, when wantUsage is false
		wantUsage  bool
	}{
		{name: "no args", args: nil, wantCode: 2, alsoOK: -1, wantUsage: true},
		{name: "unknown subcommand", args: []string{"frobnicate"}, wantCode: 2, alsoOK: -1, wantUsage: true},
		// Asking for help may succeed (0) or be treated as a usage error (2).
		{name: "help flag", args: []string{"--help"}, wantCode: 2, alsoOK: 0, wantUsage: true},
		{name: "empty subcommand", args: []string{""}, wantCode: 2, alsoOK: -1, wantUsage: true},
		{name: "version", args: []string{"version"}, wantCode: 0, alsoOK: -1, wantStdout: "dev\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := runSB(t, w.Env, w.Repo, tc.args...)
			if code != tc.wantCode && code != tc.alsoOK {
				t.Fatalf("exit code = %d, want %d\nstderr:\n%s", code, tc.wantCode, stderr)
			}
			if tc.wantUsage {
				if stdout != "" {
					t.Errorf("usage should go to stderr only, stdout = %q", stdout)
				}
				mustContain(t, "usage", stderr, "Usage:", `sb run [flags] "<task>"`, `sb route "<task>"`, "sb eval", "sb version")
				return
			}
			if stdout != tc.wantStdout {
				t.Errorf("stdout = %q, want %q", stdout, tc.wantStdout)
			}
			if stderr != "" {
				t.Errorf("stderr = %q, want empty", stderr)
			}
		})
	}
	w.assertPristine()
	if o := w.outcomes(); len(o) != 0 {
		t.Errorf("top-level commands wrote outcomes: %+v", o)
	}
}

func TestRoute(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"debug rule", []string{"fix the flaky test"}, `claude (rule "debug" matched "fix", confidence 0.6)`},
		{"review rule", []string{"review the module"}, `codex (rule "review" matched "review", confidence 0.6)`},
		{"review rule, split args", []string{"review", "the", "module"}, `codex (rule "review" matched "review", confidence 0.6)`},
		{"review rule, upper case", []string{"REVIEW THE MODULE"}, `codex (rule "review" matched "review", confidence 0.6)`},
		{"tests rule", []string{"write tests for x"}, `codex (rule "tests" matched "write tests", confidence 0.6)`},
		{"refactor rule", []string{"rename the package"}, `claude (rule "refactor" matched "rename", confidence 0.6)`},
		{"review beats debug", []string{"review and fix the bug"}, `codex (rule "review" matched "review", confidence 0.6)`},
		{"neutral default", []string{"add a dark mode toggle"}, `claude (no rule matched; using default, confidence 0.3)`},
		{"leading dash is a prompt, not a flag", []string{"-v"}, `claude (no rule matched; using default, confidence 0.3)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := runSB(t, w.Env, w.Repo, append([]string{"route"}, tc.args...)...)
			if code != 0 {
				t.Fatalf("exit %d, stderr:\n%s", code, stderr)
			}
			if got := strings.TrimSuffix(stdout, "\n"); got != tc.want {
				t.Errorf("stdout = %q, want %q", got, tc.want)
			}
			if stderr != "" {
				t.Errorf("stderr = %q", stderr)
			}
		})
	}

	t.Run("no task", func(t *testing.T) {
		stdout, stderr, code := w.sb("route")
		if code != 1 {
			t.Fatalf("exit %d, want 1", code)
		}
		if stderr != "sb: route needs a task\n" {
			t.Errorf("stderr = %q", stderr)
		}
		if stdout != "" {
			t.Errorf("stdout = %q", stdout)
		}
	})

	// route only reads the prompt: no worktree, branch or outcome.
	w.assertPristine()
	if b := w.sbBranches(); len(b) != 0 {
		t.Errorf("route created branches: %v", b)
	}
	if o := w.outcomes(); len(o) != 0 {
		t.Errorf("route wrote outcomes: %+v", o)
	}
}
