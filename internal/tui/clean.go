package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/hsraktu17/harness/internal/store"
)

// clean makes text from outside sb (agent output, the outcome log, diffs)
// safe to draw: it removes escape sequences, so a log line cannot move the
// cursor or write the clipboard (OSC 52), and other control characters
// except newline and tab.
func clean(s string) string {
	s = ansi.Strip(s)
	if strings.IndexFunc(s, isControl) < 0 {
		return s
	}
	return strings.Map(func(r rune) rune {
		if isControl(r) {
			return -1
		}
		return r
	}, s)
}

func isControl(r rune) bool {
	if r == '\n' || r == '\t' {
		return false
	}
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0)
}

// cleanOutcomes returns outs with every text field cleaned.
func cleanOutcomes(outs []store.Outcome) []store.Outcome {
	cp := make([]store.Outcome, len(outs))
	for i, o := range outs {
		o.ID, o.Prompt, o.Agent = clean(o.ID), clean(o.Prompt), clean(o.Agent)
		o.Reason, o.AgentError = clean(o.Reason), clean(o.AgentError)
		cp[i] = o
	}
	return cp
}
