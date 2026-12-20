package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hsraktu17/harness/internal/agent"
	"github.com/hsraktu17/harness/internal/runner"
	"github.com/hsraktu17/harness/internal/store"
)

type fakeSession struct {
	ch            chan agent.Event
	res           *runner.Result
	kept, dropped bool
	aborted       bool
	finishErr     error
}

func (f *fakeSession) Events() <-chan agent.Event { return f.ch }
func (f *fakeSession) Finish(context.Context) (*runner.Result, error) {
	if f.finishErr != nil {
		return nil, f.finishErr
	}
	return f.res, nil
}
func (f *fakeSession) Keep() error    { f.kept = true; return nil }
func (f *fakeSession) Drop() error    { f.dropped = true; return nil }
func (f *fakeSession) Abort() error   { f.aborted = true; return nil }
func (f *fakeSession) Branch() string { return "sb/test" }

func newModel(t *testing.T) (Model, *fakeSession) {
	t.Helper()
	fs := &fakeSession{ch: make(chan agent.Event), res: &runner.Result{
		Outcome: store.Outcome{Agent: "fake", TestsRan: true, TestsPass: true},
		Diff:    "diff --git a/x b/x\n+++ b/x\n+hello\n",
		Branch:  "sb/test",
	}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m := New(ctx, cancel, fs, "add a note", "fake", "forced with --agent")
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	return mm.(Model), fs
}

func step(t *testing.T, m Model, msg tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	mm, cmd := m.Update(msg)
	return mm.(Model), cmd
}

func TestRunReviewKeep(t *testing.T) {
	m, fs := newModel(t)

	m, _ = step(t, m, eventMsg(agent.Event{Kind: agent.EventText, Text: "writing the note"}))
	m, _ = step(t, m, eventMsg(agent.Event{Kind: agent.EventTool, Text: "Write FAKE.md"}))
	if v := m.View(); !strings.Contains(v, "writing the note") || !strings.Contains(v, "Write FAKE.md") {
		t.Fatalf("log not shown:\n%s", v)
	}
	if !strings.Contains(m.View(), "agent working") {
		t.Fatal("running status missing")
	}

	m, cmd := step(t, m, agentDone{})
	if m.phase != verifying {
		t.Fatalf("phase = %v, want verifying", m.phase)
	}
	m, _ = step(t, m, cmd()) // finishedMsg
	if m.phase != review || m.tab != diffTab {
		t.Fatalf("phase=%v tab=%v, want review on diff", m.phase, m.tab)
	}
	v := m.View()
	for _, want := range []string{"tests pass", "+hello", "k keep"} {
		if !strings.Contains(v, want) {
			t.Fatalf("review view missing %q:\n%s", want, v)
		}
	}

	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyTab})
	if m.tab != logTab {
		t.Fatal("tab did not switch to the log")
	}

	m, cmd = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")})
	m, _ = step(t, m, cmd())
	if !fs.kept || fs.dropped || m.phase != done {
		t.Fatalf("kept=%v dropped=%v phase=%v", fs.kept, fs.dropped, m.phase)
	}
	if !strings.Contains(m.View(), "sb/test") {
		t.Fatalf("summary should name the branch: %q", m.View())
	}
}

func TestDrop(t *testing.T) {
	m, fs := newModel(t)
	m, cmd := step(t, m, agentDone{})
	m, _ = step(t, m, cmd())
	m, cmd = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	m, _ = step(t, m, cmd())
	if !fs.dropped || fs.kept {
		t.Fatalf("kept=%v dropped=%v", fs.kept, fs.dropped)
	}
	if !strings.Contains(m.View(), "Dropped") {
		t.Fatalf("summary: %q", m.View())
	}
}

func TestCtrlCWhileRunningCancels(t *testing.T) {
	m, _ := newModel(t)
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyCtrlC})
	if m.ctx.Err() == nil {
		t.Fatal("ctrl+c should cancel the agent's context")
	}
	if m.phase != running {
		t.Fatal("the view should wait for the agent to stop")
	}
}

func TestKeysIgnoredWhileRunning(t *testing.T) {
	m, fs := newModel(t)
	_, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if cmd != nil {
		if _, ok := cmd().(decidedMsg); ok {
			t.Fatal("drop should not work before the agent finishes")
		}
	}
	if fs.dropped {
		t.Fatal("dropped while running")
	}
}

func TestReviewShowsAgentFailure(t *testing.T) {
	m, fs := newModel(t)
	fs.res.Outcome = store.Outcome{Agent: "fake", AgentError: "not signed in"}
	fs.res.Diff = ""
	m, cmd := step(t, m, agentDone{})
	m, _ = step(t, m, cmd())
	v := m.View()
	if !strings.Contains(v, "agent failed") || !strings.Contains(v, "not signed in") {
		t.Fatalf("review should show the agent failure:\n%s", v)
	}
	if strings.Contains(v, "tests pass") {
		t.Fatalf("a failed agent must not show tests pass:\n%s", v)
	}
}

func TestColorDiffKeepsText(t *testing.T) {
	in := "diff --git a/x b/x\n@@ -1 +1 @@\n-old\n+new\n same"
	out := colorDiff(in)
	for _, w := range []string{"-old", "+new", " same", "@@ -1 +1 @@"} {
		if !strings.Contains(out, w) {
			t.Fatalf("missing %q in %q", w, out)
		}
	}
}
