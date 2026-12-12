package router

import "testing"

func TestRoute(t *testing.T) {
	r := DefaultRules()
	cases := map[string]string{
		"Fix the flaky test in payments":    "claude",
		"Review this diff for SQL issues":   "codex",
		"write tests for the order service": "codex",
		"add a dark mode toggle":            "claude", // default
	}
	for prompt, want := range cases {
		if got := r.Route(prompt).Agent; got != want {
			t.Errorf("%q: got %s, want %s", prompt, got, want)
		}
	}
}
