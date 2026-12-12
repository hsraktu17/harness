// Package router decides which agent should handle a task.
//
// Level 1 (this file) is plain keyword rules. Level 2 adds a cheap classifier
// model and level 3 a router learned from the outcome log; each keeps the
// level below as its fallback.
package router

import (
	"fmt"
	"strings"
)

// Decision is the router's pick and why.
type Decision struct {
	Agent      string
	Reason     string
	Confidence float64
}

// Rule sends a task to Agent when the prompt contains any keyword.
type Rule struct {
	Name     string
	Keywords []string
	Agent    string
}

// Rules is an ordered list of rules plus a default agent.
type Rules struct {
	Rules   []Rule
	Default string
}

// DefaultRules are starting guesses; the outcome log will show which are wrong.
func DefaultRules() Rules {
	return Rules{
		Default: "claude",
		Rules: []Rule{
			{Name: "review", Keywords: []string{"review", "audit", "explain"}, Agent: "codex"},
			{Name: "tests", Keywords: []string{"write tests", "add tests", "unit test"}, Agent: "codex"},
			{Name: "refactor", Keywords: []string{"refactor", "rename", "migrate"}, Agent: "claude"},
			{Name: "debug", Keywords: []string{"fix", "bug", "flaky", "debug"}, Agent: "claude"},
		},
	}
}

// Route picks an agent for prompt. The first matching rule wins.
func (r Rules) Route(prompt string) Decision {
	p := strings.ToLower(prompt)
	for _, rule := range r.Rules {
		for _, kw := range rule.Keywords {
			if strings.Contains(p, kw) {
				return Decision{
					Agent:      rule.Agent,
					Reason:     fmt.Sprintf("rule %q matched %q", rule.Name, kw),
					Confidence: 0.6,
				}
			}
		}
	}
	return Decision{Agent: r.Default, Reason: "no rule matched; using default", Confidence: 0.3}
}
