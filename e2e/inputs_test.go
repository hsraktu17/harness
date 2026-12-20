//go:build e2e

package e2e

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hostile prompts must be stored byte for byte and never reach a shell.
// None contains "fail", so the fake agent succeeds on all of them.
var hostilePrompts = []struct{ name, prompt string }{
	{"quotes", `he said "hi" and 'bye' and ` + "`back`"},
	{"newlines and tabs", "line one\nline two\n\tindented\r\nwindows"},
	{"unicode", "नमस्ते दुनिया 🚀 ünïcødé — \u202eRTL\u202c 中文"},
	{"leading dashes", "-- weird"},
	{"single dash", "-x --agent codex"},
	{"command substitution", "$(touch pwned) and `touch pwned`"},
	{"shell operators", "x; touch pwned && touch pwned || touch pwned | tee pwned > pwned & touch pwned"},
	{"env and globs", "$HOME ${PATH} * ?? [a-z] ~ ~/pwned"},
	{"format verbs", "%s %d %v %!x {{.}} \\n \\x00"},
	{"git-ish", "HEAD~1 --amend -m pwned :(exclude)* refs/heads/main"},
	{"long", strings.Repeat("a very long prompt ", 500)},
}

func TestRun_HostilePromptsAreLiteral(t *testing.T) {
	t.Parallel()
	for _, tc := range hostilePrompts {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			// "--" ends the flags, so a prompt may start with a dash.
			stdout, stderr, code := w.sb("run", "--plain", "--agent", "fake", "--test", "test -f FAKE.md", "--", tc.prompt)
			if code != 0 {
				t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
			}
			s := parseSummary(t, stdout)
			if s.Agent != "fake" || s.Status != "ok" || s.Tests != "passed" {
				t.Errorf("summary = %+v (a flag inside the prompt must not change the run)", s)
			}
			if got := gitRaw(t, w.Env, w.Repo, "show", s.Branch+":FAKE.md"); got != tc.prompt+"\n" {
				t.Errorf("FAKE.md = %q, want %q", got, tc.prompt+"\n")
			}
			out := w.outcomes()
			if len(out) != 1 || out[0].Prompt != tc.prompt {
				t.Errorf("logged prompt = %+v, want %q", out, tc.prompt)
			}
			// route sees the same prompt without executing it either.
			if _, stderr, code := w.sb("route", tc.prompt); code != 0 {
				t.Errorf("route exit %d: %s", code, stderr)
			}
			w.assertPristine()
			assertNoPwned(t, w.Root, w.Home)
		})
	}
}

// Several arguments are joined with single spaces into one prompt.
func TestRun_PromptFromSeveralArgs(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	stdout, stderr, code := w.sb("run", "--plain", "--agent", "fake", "add", "a", "  spaced", "note")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, stderr)
	}
	s := parseSummary(t, stdout)
	if got := gitRaw(t, w.Env, w.Repo, "show", s.Branch+":FAKE.md"); got != "add a   spaced note\n" {
		t.Errorf("FAKE.md = %q", got)
	}
}

// assertNoPwned fails if any file or folder whose name starts with "pwned"
// exists under the given roots or in the process's working directory.
func assertNoPwned(t *testing.T, roots ...string) {
	t.Helper()
	if wd, err := os.Getwd(); err == nil {
		roots = append(roots, wd)
	}
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if strings.HasPrefix(d.Name(), "pwned") {
				t.Errorf("a prompt was executed: %s exists", path)
			}
			return nil
		})
	}
}
