package router

import (
	"strings"
	"testing"
)

// FuzzRoute checks the router never panics and always gives a usable
// decision, whatever the prompt.
func FuzzRoute(f *testing.F) {
	for _, s := range []string{"", "fix the bug", "REVIEW the code", "write tests", "\x00\xff", strings.Repeat("refactor ", 100)} {
		f.Add(s)
	}
	r := DefaultRules()
	f.Fuzz(func(t *testing.T, prompt string) {
		d := r.Route(prompt)
		if d.Agent == "" || d.Reason == "" {
			t.Fatalf("empty decision for %q: %+v", prompt, d)
		}
		if d.Confidence <= 0 || d.Confidence > 1 {
			t.Fatalf("confidence %v out of range", d.Confidence)
		}
		if d.Agent != "claude" && d.Agent != "codex" {
			t.Fatalf("unknown agent %q", d.Agent)
		}
		if again := r.Route(prompt); again != d {
			t.Fatalf("routing is not deterministic: %+v then %+v", d, again)
		}
	})
}
