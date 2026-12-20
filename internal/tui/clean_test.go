package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/hsraktu17/harness/internal/agent"
	"github.com/hsraktu17/harness/internal/store"
)

func TestCleanStripsEscapes(t *testing.T) {
	osc52 := "boom\x1b]52;c;aGVsbG8=\x07 done"
	for in, want := range map[string]string{
		osc52:                        "boom done",
		"\x1b[2J\x1b[Hred \x1b[31mx": "red x",
		"bell\x07 and del\x7f":       "bell and del",
		"keep\ttabs\nand lines":      "keep\ttabs\nand lines",
		"plain 中文":                   "plain 中文",
	} {
		if got := clean(in); got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEscapesNeverReachTheView(t *testing.T) {
	evil := "x\x1b]52;c;aGVsbG8=\x07y"
	outs := cleanOutcomes([]store.Outcome{{ID: "e1", Prompt: evil, Agent: "fake", AgentError: evil, Reason: evil}})
	h := newHistory(outs).SetSize(100, 20)
	h, _ = histPress(t, h, "enter")
	if v := h.View(); strings.Contains(v, "]52;") {
		t.Fatalf("history detail drew an OSC 52 sequence:\n%q", v)
	}
	if line := formatEvent(agent.Event{Kind: agent.EventText, Text: evil}); strings.Contains(line, "\x1b]") {
		t.Fatalf("agent text kept an escape: %q", line)
	}
	if d := colorDiff("+" + evil); strings.Contains(d, "]52;") {
		t.Fatalf("diff kept an escape: %q", d)
	}
}

func TestWideTextDoesNotPanic(t *testing.T) {
	cjk := strings.Repeat("修复登录页面的错误并添加测试", 3) // 42 wide characters, no spaces
	for _, w := range []int{10, 21, 60, 80} {
		for _, line := range wrapText(cjk, w) {
			if lipgloss.Width(line) > w {
				t.Fatalf("width %d: line %q is %d columns", w, line, lipgloss.Width(line))
			}
		}
		if got := truncate(cjk, w); lipgloss.Width(got) > w {
			t.Fatalf("truncate(%d) = %q, %d columns", w, got, lipgloss.Width(got))
		}
	}
	h := newHistory([]store.Outcome{{ID: "z1", Prompt: cjk, Agent: "claude"}}).SetSize(60, 20)
	h, _ = histPress(t, h, "enter")
	if !strings.Contains(h.View(), "修复") {
		t.Fatalf("detail lost the prompt:\n%s", h.View())
	}
}

func TestTruncateKeepsColours(t *testing.T) {
	s := "\x1b[31m" + strings.Repeat("a", 50) + "\x1b[0m"
	got := truncate(s, 10)
	if lipgloss.Width(got) != 10 || !strings.Contains(got, "…") || !strings.Contains(got, "\x1b[") {
		t.Fatalf("truncate = %q", got)
	}
}

func TestSecondDecisionKeyIgnored(t *testing.T) {
	m, fs := newModel(t)
	m.embedded = true
	m, cmd := step(t, m, agentDone{})
	m, _ = step(t, m, cmd())
	m, first := step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")})
	m, second := step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if first == nil || second != nil {
		t.Fatalf("k should start a decision and d should be ignored: first=%v second=%v", first != nil, second != nil)
	}
	m, _ = step(t, m, first())
	if !fs.kept || fs.dropped {
		t.Fatalf("kept=%v dropped=%v, want only kept", fs.kept, fs.dropped)
	}
}

func TestFillUnknownAgentFallsBackToAuto(t *testing.T) {
	h := newHome(Config{Agents: []string{"claude", "codex", "fake"}})
	h = h.pick("codex").Fill("old task", "gemini")
	if h.Agent() != "" {
		t.Fatalf("unknown agent should leave auto, got %q", h.Agent())
	}
}
