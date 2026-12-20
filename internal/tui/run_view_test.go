package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hsraktu17/harness/internal/agent"
	"github.com/hsraktu17/harness/internal/store"
)

func TestFormatEvent(t *testing.T) {
	for _, c := range []struct {
		ev   agent.Event
		want string // "" means the event is not shown
	}{
		{agent.Event{Kind: agent.EventText, Text: "  thinking  "}, "thinking"},
		{agent.Event{Kind: agent.EventTool, Text: "Edit"}, "▸ Edit"},
		{agent.Event{Kind: agent.EventError, Text: "boom"}, "✗ boom"},
		{agent.Event{Kind: agent.EventDone}, "agent finished"},
		{agent.Event{Kind: agent.EventDone, CostUSD: 0.0123}, "agent finished ($0.0123)"},
		{agent.Event{Kind: agent.EventRaw, Raw: "{}"}, ""},
	} {
		got := formatEvent(c.ev)
		if c.want == "" {
			if got != "" {
				t.Errorf("%+v should not be shown, got %q", c.ev, got)
			}
			continue
		}
		if !strings.Contains(got, c.want) {
			t.Errorf("%+v: got %q, want it to contain %q", c.ev, got, c.want)
		}
	}
	if got := formatEvent(agent.Event{Kind: agent.EventText, Text: "\x1b[31mred\x1b[0m"}); strings.Contains(got, "\x1b") {
		t.Errorf("escape codes from the agent must be cleaned: %q", got)
	}
}

func TestRawEventsAddNoLine(t *testing.T) {
	m, _ := newModel(t)
	m, cmd := step(t, m, eventMsg(agent.Event{Kind: agent.EventRaw, Raw: "noise"}))
	if len(m.lines) != 0 {
		t.Fatalf("a raw event added %q", m.lines)
	}
	if cmd == nil {
		t.Fatal("the view should keep waiting for events after a raw one")
	}
}

func TestWaitEvent(t *testing.T) {
	ch := make(chan agent.Event, 1)
	ch <- agent.Event{Kind: agent.EventText, Text: "hi"}
	if msg, ok := waitEvent(ch)().(eventMsg); !ok || msg.Text != "hi" {
		t.Fatalf("got %#v", msg)
	}
	close(ch)
	if _, ok := waitEvent(ch)().(agentDone); !ok {
		t.Fatal("a closed channel means the agent is done")
	}
}

func TestInitStartsSpinnerEventsAndClock(t *testing.T) {
	m, _ := newModel(t)
	if m.Init() == nil {
		t.Fatal("Init should start work")
	}
}

func TestTickUpdatesElapsedOnlyWhileWorking(t *testing.T) {
	m, _ := newModel(t)
	m.start = time.Now().Add(-3 * time.Second)
	m, cmd := step(t, m, tickMsg(time.Now()))
	if m.elapsed < 3*time.Second || cmd == nil {
		t.Fatalf("while running the clock should move and keep ticking: elapsed=%s cmd=%v", m.elapsed, cmd != nil)
	}
	m, cmd = step(t, m, agentDone{})
	m, _ = step(t, m, cmd())
	before := m.elapsed
	m, cmd = step(t, m, tickMsg(time.Now()))
	if cmd != nil || m.elapsed != before {
		t.Fatal("in review the clock should stop")
	}
}

func TestFinishErrorEndsTheRun(t *testing.T) {
	m, fs := newModel(t)
	fs.finishErr = errors.New("git diff failed")
	m, cmd := step(t, m, agentDone{})
	m, cmd = step(t, m, cmd())
	if m.phase != done || m.Err() == nil || m.Result() != nil || m.Kept() != nil {
		t.Fatalf("phase=%v err=%v res=%v kept=%v", m.phase, m.Err(), m.Result(), m.Kept())
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("a standalone run view should quit on a finish error")
	}
	if !strings.Contains(m.View(), "sb: git diff failed") {
		t.Fatalf("the error should be shown: %q", m.View())
	}
}

func TestAccessorsAfterKeep(t *testing.T) {
	m, fs := newModel(t)
	m, cmd := step(t, m, agentDone{})
	m, _ = step(t, m, cmd())
	m, cmd = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	m, _ = step(t, m, cmd())
	if k := m.Kept(); k == nil || !*k || !fs.kept {
		t.Fatalf("y should keep: %v", k)
	}
	if m.Result() == nil || m.Err() != nil {
		t.Fatalf("result=%v err=%v", m.Result(), m.Err())
	}
}

func TestQuitKeysKeepTheChange(t *testing.T) {
	for _, key := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune("q")},
		{Type: tea.KeyEsc},
	} {
		m, fs := newModel(t)
		m, cmd := step(t, m, agentDone{})
		m, _ = step(t, m, cmd())
		_, cmd = step(t, m, key)
		if _, ok := cmd().(decidedMsg); !ok || !fs.kept {
			t.Errorf("%s in review should keep, nothing lost", key)
		}
	}
}

func TestNKeyDrops(t *testing.T) {
	m, fs := newModel(t)
	m, cmd := step(t, m, agentDone{})
	m, _ = step(t, m, cmd())
	_, cmd = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	cmd()
	if !fs.dropped {
		t.Fatal("n should drop")
	}
}

func TestCtrlCInReviewQuitsWithoutDeciding(t *testing.T) {
	m, fs := newModel(t)
	m, cmd := step(t, m, agentDone{})
	m, _ = step(t, m, cmd())
	_, cmd = step(t, m, tea.KeyMsg{Type: tea.KeyCtrlC})
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("ctrl+c in a standalone review should quit")
	}
	if fs.kept || fs.dropped {
		t.Fatal("ctrl+c should not decide for the user")
	}
}

func TestEmbeddedCtrlC(t *testing.T) {
	m, _ := newModel(t)
	m.embedded = true
	m.phase = done
	if _, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyCtrlC}); cmd != nil {
		t.Fatal("an embedded, finished run ignores ctrl+c; the App handles quitting")
	}

	m, _ = newModel(t)
	m.embedded = true
	m, cmd := step(t, m, agentDone{})
	m, _ = step(t, m, cmd())
	_, cmd = step(t, m, tea.KeyMsg{Type: tea.KeyCtrlC})
	if _, ok := cmd().(decidedMsg); !ok {
		t.Fatal("an embedded review keeps the change on ctrl+c")
	}
}

func TestEmbeddedFinishHandsBackToApp(t *testing.T) {
	m, fs := newModel(t)
	m.embedded = true
	fs.finishErr = errors.New("boom")
	m, cmd := step(t, m, agentDone{})
	_, cmd = step(t, m, cmd())
	msg, ok := cmd().(runClosedMsg)
	if !ok || msg.err == nil || msg.branch != "sb/test" {
		t.Fatalf("got %#v", msg)
	}
}

func TestStatusBadges(t *testing.T) {
	for _, c := range []struct {
		o    store.Outcome
		want []string
	}{
		{store.Outcome{}, []string{"no tests"}},
		{store.Outcome{TestsRan: true}, []string{"tests fail"}},
		{store.Outcome{TestsRan: true, TestsPass: true, CostUSD: 0.5}, []string{"tests pass", "$0.5000"}},
		{store.Outcome{AgentError: "quota exceeded"}, []string{"agent failed", "quota exceeded"}},
	} {
		m, fs := newModel(t)
		fs.res.Outcome = c.o
		m, cmd := step(t, m, agentDone{})
		if !strings.Contains(m.status(), "running tests") {
			t.Errorf("after the agent stops the status should say tests are running: %q", m.status())
		}
		m, _ = step(t, m, cmd())
		s := m.status()
		for _, w := range c.want {
			if !strings.Contains(s, w) {
				t.Errorf("%+v: status %q is missing %q", c.o, s, w)
			}
		}
	}
}

func TestNoChangesToKeep(t *testing.T) {
	m, fs := newModel(t)
	fs.res.Diff = ""
	m, cmd := step(t, m, agentDone{})
	m, _ = step(t, m, cmd())
	if m.tab != logTab {
		t.Fatal("with no diff the review should stay on the log")
	}
	m.tab = diffTab
	m.refresh()
	if !strings.Contains(m.vp.View(), "no changes") {
		t.Fatalf("the diff tab should say there are no changes: %q", m.vp.View())
	}
	m, cmd = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")})
	m, _ = step(t, m, cmd())
	if !strings.Contains(m.View(), "No changes to keep") {
		t.Fatalf("summary: %q", m.View())
	}
}

func TestDiffTabCountsFiles(t *testing.T) {
	m, fs := newModel(t)
	fs.res.Diff = "diff --git a/x b/x\n+a\ndiff --git a/y b/y\n+b\n"
	m, cmd := step(t, m, agentDone{})
	m, _ = step(t, m, cmd())
	if !strings.Contains(m.tabs(), "2 files") {
		t.Fatalf("tabs: %q", m.tabs())
	}
}
