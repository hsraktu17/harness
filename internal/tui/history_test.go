package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/hsraktu17/harness/internal/store"
)

var histNow = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

func histFixClock(t *testing.T) {
	t.Helper()
	old := nowFn
	nowFn = func() time.Time { return histNow }
	t.Cleanup(func() { nowFn = old })
}

func histBoolp(b bool) *bool { return &b }

// histOutcomes is five runs, newest first.
func histOutcomes() []store.Outcome {
	return []store.Outcome{
		{ID: "c3", At: histNow.Add(-time.Hour), Prompt: "fix the login bug", Agent: "claude", Reason: "matched rule: bug",
			TestsRan: true, TestsPass: true, Kept: histBoolp(true), DurationMS: 60000, CostUSD: 0.10},
		{ID: "x2", At: histNow.Add(-2 * time.Hour), Prompt: "add a readme section", Agent: "codex", Reason: "docs",
			TestsRan: true, TestsPass: false, Kept: histBoolp(false), DurationMS: 30000},
		{ID: "c2", At: histNow.Add(-3 * time.Hour), Prompt: "refactor the parser", Agent: "claude", Reason: "refactor",
			AgentError: "boom: rate limited by the API, try again later", DurationMS: 20000, CostUSD: 0.05},
		{ID: "x1", At: histNow.Add(-24 * time.Hour), Prompt: "write Parser tests", Agent: "codex", Reason: "tests",
			DurationMS: 10000},
		{ID: "c1", At: histNow.Add(-48 * time.Hour), Prompt: "update deps", Agent: "claude", Reason: "default",
			Kept: histBoolp(true), DurationMS: 40000, CostUSD: 0.15},
	}
}

func histKey(s string) tea.KeyMsg {
	switch s {
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "pgup":
		return tea.KeyMsg{Type: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyMsg{Type: tea.KeyPgDown}
	case "home":
		return tea.KeyMsg{Type: tea.KeyHome}
	case "end":
		return tea.KeyMsg{Type: tea.KeyEnd}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case " ":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// histPress sends keys and returns the model and the last command.
func histPress(t *testing.T, h historyModel, keys ...string) (historyModel, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	for _, k := range keys {
		h, cmd = h.Update(histKey(k))
	}
	return h, cmd
}

func histType(t *testing.T, h historyModel, text string) historyModel {
	t.Helper()
	for _, r := range text {
		h, _ = histPress(t, h, string(r))
	}
	return h
}

func histPrompts(outs []store.Outcome) []string {
	var p []string
	for _, o := range outs {
		p = append(p, o.Prompt)
	}
	return p
}

func TestHistoryStats(t *testing.T) {
	st := computeStats(histOutcomes())
	if len(st) != 2 || st[0].Agent != "claude" || st[1].Agent != "codex" {
		t.Fatalf("stats = %+v", st)
	}
	c, x := st[0], st[1]
	if c.Runs != 3 || c.OK != 2 || c.Rate() != 67 || c.AvgDur != 40*time.Second {
		t.Errorf("claude = %+v rate %d", c, c.Rate())
	}
	if fmt.Sprintf("%.2f", c.Cost) != "0.30" {
		t.Errorf("claude cost = %v", c.Cost)
	}
	if x.Runs != 2 || x.OK != 1 || x.Rate() != 50 || x.AvgDur != 20*time.Second || x.Cost != 0 {
		t.Errorf("codex = %+v", x)
	}
	if got, want := c.String(), "3 runs · 67% ok · avg 40s · $0.3000"; got != want {
		t.Errorf("claude line = %q, want %q", got, want)
	}
	if got, want := x.String(), "2 runs · 50% ok · avg 20s"; got != want {
		t.Errorf("codex line = %q, want %q (no cost for codex)", got, want)
	}

	// A run with no duration does not drag the average down.
	st = computeStats([]store.Outcome{{Agent: "a", DurationMS: 3000}, {Agent: "a"}})
	if st[0].AvgDur != 3*time.Second || st[0].Rate() != 100 {
		t.Errorf("avg = %v rate %d", st[0].AvgDur, st[0].Rate())
	}
}

func TestHistoryStatsInView(t *testing.T) {
	histFixClock(t)
	h := newHistory(histOutcomes()).SetSize(100, 30)
	v := h.View()
	for _, want := range []string{"History", "5 runs", "agent: all", "claude 3 runs · 67% ok · avg 40s · $0.3000", "codex 2 runs · 50% ok · avg 20s"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
	// On a narrow window the two agents go on two lines, each fitting.
	h = h.SetSize(50, 30)
	lines := h.statsLines()
	if len(lines) != 2 {
		t.Fatalf("stats lines = %q", lines)
	}
	for _, l := range lines {
		if lipgloss.Width(l) > 50 {
			t.Errorf("stats line too wide: %q", l)
		}
	}
}

func TestHistoryRows(t *testing.T) {
	histFixClock(t)
	h := newHistory(histOutcomes()).SetSize(90, 30)
	v := h.View()
	for _, want := range []string{"fix the login bug", "kept", "dropped", "pass", "fail", "error", "none", "1m0s", "$0.1000", "1h ago", "2d ago"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
	for _, l := range strings.Split(v, "\n") {
		if lipgloss.Width(l) > 90 {
			t.Errorf("line wider than the window (%d): %q", lipgloss.Width(l), l)
		}
	}
	if !strings.Contains(v, "› ") {
		t.Error("no cursor row")
	}
}

func TestHistoryAgentFilterCycle(t *testing.T) {
	h := newHistory(histOutcomes())
	want := []struct {
		agent string
		n     int
	}{{"claude", 3}, {"codex", 2}, {"", 5}, {"claude", 3}}
	for _, w := range want {
		h, _ = histPress(t, h, "a")
		if h.agent != w.agent || len(h.visible()) != w.n {
			t.Fatalf("after a: agent %q with %d runs, want %q with %d", h.agent, len(h.visible()), w.agent, w.n)
		}
	}
	h, _ = histPress(t, h, "a") // codex
	if v := h.View(); !strings.Contains(v, "agent: codex") || !strings.Contains(v, "2 of 5 runs") {
		t.Errorf("view does not show the filter:\n%s", v)
	}
	for _, o := range h.visible() {
		if o.Agent != "codex" {
			t.Errorf("codex filter shows %+v", o)
		}
	}

	// The filter falls back to all when its agent leaves the data.
	h = h.SetOutcomes(histOutcomes()[:1])
	if h.agent != "" || len(h.visible()) != 1 {
		t.Errorf("agent %q, %d visible", h.agent, len(h.visible()))
	}
}

func TestHistoryTextFilter(t *testing.T) {
	histFixClock(t)
	h := newHistory(histOutcomes())
	h, _ = histPress(t, h, "/")
	if !h.typing {
		t.Fatal("/ did not start the filter")
	}
	h = histType(t, h, "PARSER") // case does not matter; j/k/q/a are text here
	got := histPrompts(h.visible())
	if strings.Join(got, "|") != "refactor the parser|write Parser tests" {
		t.Fatalf("visible = %q", got)
	}
	if v := h.View(); !strings.Contains(v, "filter: PARSER") || !strings.Contains(v, "enter done") {
		t.Errorf("view:\n%s", v)
	}
	h, _ = histPress(t, h, "backspace", "backspace", "backspace", "backspace", "backspace", "backspace")
	if h.query != "" || len(h.visible()) != 5 {
		t.Fatalf("query %q, %d visible", h.query, len(h.visible()))
	}
	h = histType(t, h, "the l")
	h, cmd := histPress(t, h, "enter")
	if h.typing || h.query != "the l" || cmd != nil {
		t.Fatalf("enter: typing %v query %q", h.typing, h.query)
	}
	if got := histPrompts(h.visible()); len(got) != 1 || got[0] != "fix the login bug" {
		t.Fatalf("visible = %q", got)
	}

	// The text filter and the agent filter combine.
	h, _ = histPress(t, h, "a", "a") // codex
	if v := h.View(); !strings.Contains(v, "No runs match") {
		t.Errorf("want No runs match:\n%s", v)
	}

	// esc while typing clears the filter and does not leave the screen.
	h, _ = histPress(t, h, "/")
	h, cmd = histPress(t, h, "esc")
	if cmd != nil || h.typing || h.query != "" {
		t.Fatalf("esc while typing: cmd %v typing %v query %q", cmd != nil, h.typing, h.query)
	}
	if len(h.visible()) != 2 {
		t.Errorf("codex runs = %d", len(h.visible()))
	}
}

func TestHistoryCursorAndScroll(t *testing.T) {
	histFixClock(t)
	var outs []store.Outcome
	for i := 0; i < 20; i++ {
		outs = append(outs, store.Outcome{
			ID: fmt.Sprintf("r%02d", i), Agent: "claude", Prompt: fmt.Sprintf("task number %02d", i),
			At: histNow.Add(-time.Duration(i) * time.Hour), DurationMS: 1000,
		})
	}
	h := newHistory(outs).SetSize(80, 8)
	lh := h.listHeight()
	if lh != 3 { // 8 less header, one stats line, two rules, help
		t.Fatalf("listHeight = %d", lh)
	}
	check := func(step string, cursor int) {
		t.Helper()
		if h.cursor != cursor {
			t.Fatalf("%s: cursor %d, want %d", step, h.cursor, cursor)
		}
		if h.cursor < h.offset || h.cursor >= h.offset+lh {
			t.Fatalf("%s: cursor %d off screen (offset %d)", step, h.cursor, h.offset)
		}
		v := h.View()
		if n := strings.Count(v, "\n") + 1; n != 8 {
			t.Fatalf("%s: view is %d lines, want 8:\n%s", step, n, v)
		}
		if !strings.Contains(v, fmt.Sprintf("task number %02d", cursor)) {
			t.Fatalf("%s: cursor row not shown:\n%s", step, v)
		}
	}
	check("start", 0)
	h, _ = histPress(t, h, "up")
	check("up at top", 0)
	h, _ = histPress(t, h, "j", "j", "down", "down", "down")
	check("down", 5)
	if strings.Contains(h.View(), "task number 00") {
		t.Error("row 0 should have scrolled off")
	}
	h, _ = histPress(t, h, "k")
	check("k", 4)
	h, _ = histPress(t, h, "pgdown")
	check("pgdown", 7)
	h, _ = histPress(t, h, "G")
	check("G", 19)
	h, _ = histPress(t, h, "down", "pgdown")
	check("down at bottom", 19)
	h, _ = histPress(t, h, "pgup")
	check("pgup", 16)
	h, _ = histPress(t, h, "g")
	check("g", 0)
	h, _ = histPress(t, h, "end")
	check("end", 19)
	h, _ = histPress(t, h, "home")
	check("home", 0)

	// A new, shorter list keeps the cursor in range.
	h, _ = histPress(t, h, "G")
	h = h.SetOutcomes(outs[:4])
	check("shrunk", 3)
	h = h.SetOutcomes(nil)
	if h.cursor != 0 || h.offset != 0 {
		t.Errorf("empty: cursor %d offset %d", h.cursor, h.offset)
	}

	// Growing the window shows more rows and keeps the cursor visible.
	h = newHistory(outs).SetSize(80, 8)
	h, _ = histPress(t, h, "G")
	h = h.SetSize(80, 40)
	if h.offset != 0 || h.cursor != 19 {
		t.Errorf("after resize: cursor %d offset %d", h.cursor, h.offset)
	}
}

func TestHistoryDetail(t *testing.T) {
	histFixClock(t)
	long := strings.Repeat("make the parser handle nested quotes properly ", 6) + "and add tests"
	outs := histOutcomes()
	outs[0].Prompt = long
	h := newHistory(outs).SetSize(60, 40)
	h, cmd := histPress(t, h, "enter")
	if !h.detail || cmd != nil {
		t.Fatal("enter did not open the detail")
	}
	v := h.View()
	local := histNow.Add(-time.Hour).Local().Format("2006-01-02 15:04:05")
	for _, want := range []string{"run c3", "claude · matched rule: bug", "c3", local, "1h ago", "1m0s", "$0.1000", "passed", "kept on branch sb/c3", "and add tests", "esc back"} {
		if !strings.Contains(v, want) {
			t.Errorf("detail lacks %q:\n%s", want, v)
		}
	}
	for _, l := range strings.Split(v, "\n") {
		if lipgloss.Width(l) > 60 {
			t.Errorf("detail line wider than 60: %q", l)
		}
	}
	// The whole prompt is there, wrapped.
	if got := strings.Join(strings.Fields(strings.Join(h.detailLines(), " ")), " "); !strings.Contains(got, strings.Join(strings.Fields(long), " ")) {
		t.Errorf("prompt not shown in full:\n%s", got)
	}

	// esc goes back to the list, not home.
	h, cmd = histPress(t, h, "esc")
	if h.detail || cmd != nil {
		t.Fatal("esc in detail should go back to the list")
	}

	// A failed, unkept run: full error, no branch.
	h, _ = histPress(t, h, "j", "j", "enter")
	v = h.View()
	for _, want := range []string{"run c2", "boom: rate limited by the API, try again later", "did not run", "not decided", "$0.0500"} {
		if !strings.Contains(v, want) {
			t.Errorf("detail lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "sb/c2") {
		t.Error("an undecided run has no branch")
	}
	h, _ = histPress(t, h, "q")
	if h.detail {
		t.Fatal("q in detail should go back to the list")
	}

	// A dropped codex run reports no cost.
	h, _ = histPress(t, h, "g", "j", "enter")
	v = h.View()
	if !strings.Contains(v, "dropped") || !strings.Contains(v, "not reported") || !strings.Contains(v, "failed") {
		t.Errorf("dropped detail:\n%s", v)
	}
}

func TestHistoryDetailScroll(t *testing.T) {
	histFixClock(t)
	o := histOutcomes()[0]
	o.Prompt = strings.Repeat("word ", 400)
	h := newHistory([]store.Outcome{o}).SetSize(40, 12)
	h, _ = histPress(t, h, "enter")
	if n := strings.Count(h.View(), "\n") + 1; n != 12 {
		t.Fatalf("detail is %d lines, want 12", n)
	}
	h, _ = histPress(t, h, "down", "down")
	if h.scroll != 2 {
		t.Errorf("scroll = %d", h.scroll)
	}
	h, _ = histPress(t, h, "G")
	if want := len(h.detailLines()) - h.detailHeight(); h.scroll != want {
		t.Errorf("G scroll = %d, want %d", h.scroll, want)
	}
	h, _ = histPress(t, h, "down")
	if want := len(h.detailLines()) - h.detailHeight(); h.scroll != want {
		t.Errorf("scroll past the end = %d", h.scroll)
	}
	h, _ = histPress(t, h, "g", "up")
	if h.scroll != 0 {
		t.Errorf("scroll above the top = %d", h.scroll)
	}
}

func TestHistoryRerun(t *testing.T) {
	outs := histOutcomes()
	outs[2].Reason = pickedReason // c2's agent was picked by hand; x2's by the router
	h := newHistory(outs)
	h, cmd := histPress(t, h, "j", "r")
	if cmd == nil {
		t.Fatal("r gave no command")
	}
	// A router-picked run goes back to the router (auto), not forced.
	if msg, ok := cmd().(rerunMsg); !ok || msg.Prompt != "add a readme section" || msg.Agent != "" {
		t.Fatalf("r in list = %#v", cmd())
	}
	h, _ = histPress(t, h, "j", "enter")
	_, cmd = histPress(t, h, "r")
	if cmd == nil {
		t.Fatal("r in detail gave no command")
	}
	if msg, ok := cmd().(rerunMsg); !ok || msg.Prompt != "refactor the parser" || msg.Agent != "claude" {
		t.Fatalf("r in detail = %#v", cmd())
	}
}

func TestHistoryBack(t *testing.T) {
	for _, k := range []string{"esc", "q"} {
		h := newHistory(histOutcomes())
		_, cmd := histPress(t, h, k)
		if cmd == nil {
			t.Fatalf("%s gave no command", k)
		}
		if _, ok := cmd().(backMsg); !ok {
			t.Fatalf("%s = %#v", k, cmd())
		}
	}
	// q while typing is text, not back.
	h := newHistory(histOutcomes())
	h, cmd := histPress(t, h, "/", "q")
	if cmd != nil || h.query != "q" {
		t.Fatalf("q while typing: cmd %v query %q", cmd != nil, h.query)
	}
	// Not a key: nothing happens.
	if _, cmd := h.Update(tea.WindowSizeMsg{Width: 10, Height: 10}); cmd != nil {
		t.Error("non-key message gave a command")
	}
}

func TestHistoryEmpty(t *testing.T) {
	h := newHistory(nil).SetSize(80, 20)
	v := h.View()
	if !strings.Contains(v, "No runs yet") || !strings.Contains(v, "0 runs") {
		t.Errorf("empty view:\n%s", v)
	}
	if n := strings.Count(v, "\n") + 1; n != 20 {
		t.Errorf("empty view is %d lines, want 20", n)
	}
	h, cmd := histPress(t, h, "enter", "j", "G", "a")
	if h.detail || cmd != nil || h.cursor != 0 || h.agent != "" {
		t.Errorf("keys on an empty list: detail %v cursor %d agent %q", h.detail, h.cursor, h.agent)
	}
	if _, cmd := histPress(t, h, "r"); cmd != nil {
		t.Error("r on an empty list gave a command")
	}

	h = newHistory(histOutcomes())
	h, _ = histPress(t, h, "/")
	h = histType(t, h, "nothing like this")
	if v := h.View(); !strings.Contains(v, "No runs match") || strings.Contains(v, "No runs yet") {
		t.Errorf("no-match view:\n%s", v)
	}
	if h, cmd := histPress(t, h, "enter", "enter"); h.detail || cmd != nil {
		t.Error("enter on no matches opened something")
	}
}

func TestWrapText(t *testing.T) {
	got := wrapText("aaa bbb ccc\n\nddddddddddddddddddddddd", 10)
	want := []string{"aaa bbb", "ccc", "", "dddddddddd", "dddddddddd", "ddd"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("wrapText = %q, want %q", got, want)
	}
}
