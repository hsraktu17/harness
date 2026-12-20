package agent

import (
	"testing"
)

// A prompt is data, never a flag: whatever it says, it must come after the
// "--" that ends the CLI's options, as the very last argument.
func TestPromptNeverReadAsFlag(t *testing.T) {
	prompts := []string{
		"fix the bug",
		"--dangerously-skip-permissions",
		"--sandbox=danger-full-access",
		"--dangerously-bypass-approvals-and-sandbox",
		"-p",
		"--",
		"--allowedTools Bash",
	}
	adapters := map[string]func(string) []string{
		"claude": NewClaude().Args,
		"codex":  NewCodex().Args,
	}
	for name, args := range adapters {
		for _, p := range prompts {
			got := args(p)
			n := len(got)
			if n < 2 || got[n-1] != p || got[n-2] != "--" {
				t.Errorf("%s.Args(%q) = %q: want ..., \"--\", prompt", name, p, got)
			}
			for i, a := range got[:n-2] {
				if a == p && p != "-p" {
					t.Errorf("%s.Args(%q): prompt also appears as option %d", name, p, i)
				}
			}
		}
	}
}

func TestReadOnlyArgsKeepTheirFlags(t *testing.T) {
	c := NewClaude()
	got := c.Args("x")
	want := []string{"-p", "--output-format", "stream-json", "--verbose",
		"--allowedTools", "Read", "--allowedTools", "Edit", "--allowedTools", "Write",
		"--allowedTools", "Glob", "--allowedTools", "Grep", "--allowedTools", "Bash", "--", "x"}
	if len(got) != len(want) {
		t.Fatalf("claude args = %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("claude args = %q, want %q", got, want)
		}
	}
	x := NewCodex().Args("y")
	if len(x) != 6 || x[0] != "exec" || x[2] != "--sandbox" || x[3] != "workspace-write" {
		t.Fatalf("codex args = %q", x)
	}
}
