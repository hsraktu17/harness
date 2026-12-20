package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hsraktu17/harness/internal/agent"
	"github.com/hsraktu17/harness/internal/router"
	"github.com/hsraktu17/harness/internal/runner"
	"github.com/hsraktu17/harness/internal/store"
)

// memStore is an in-memory store.Store.
type memStore struct {
	mu    sync.Mutex
	outs  []store.Outcome
	lists int
}

func (s *memStore) Save(o store.Outcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outs = append(s.outs, o)
	return nil
}

func (s *memStore) List() ([]store.Outcome, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lists++
	return append([]store.Outcome(nil), s.outs...), nil
}

func (s *memStore) listCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lists
}

// storingSession is a fakeSession that records its outcome on keep or
// drop, the way runner.Session does.
type storingSession struct {
	*fakeSession
	st     *memStore
	prompt string
}

func (s *storingSession) decide(keep bool) error {
	o := s.res.Outcome
	o.ID, o.Prompt, o.Kept, o.At = "run-1", s.prompt, &keep, time.Now()
	return s.st.Save(o)
}

func (s *storingSession) Keep() error { _ = s.fakeSession.Keep(); return s.decide(true) }
func (s *storingSession) Drop() error { _ = s.fakeSession.Drop(); return s.decide(false) }

// appHarness is an App with a fake StartFunc that records what it receives.
type appHarness struct {
	t        *testing.T
	a        App
	st       *memStore
	fs       *fakeSession
	startErr error

	mu     sync.Mutex
	starts []runner.Options
	ctx    context.Context // the run's context, from the last start
}

func newAppHarness(t *testing.T, withStore bool, defaults runner.Options) *appHarness {
	t.Helper()
	h := &appHarness{t: t, st: &memStore{}}
	h.fs = &fakeSession{ch: make(chan agent.Event), res: &runner.Result{
		Outcome: store.Outcome{Agent: "claude", TestsRan: true, TestsPass: true},
		Diff:    "diff --git a/x b/x\n+++ b/x\n+hello\n",
		Branch:  "sb/test",
	}}
	cfg := Config{
		Start:    h.start,
		Router:   router.DefaultRules(),
		Agents:   []string{"claude", "codex", "fake"},
		Defaults: defaults,
		Version:  "test",
	}
	if withStore {
		cfg.Store = h.st
	}
	h.a = NewApp(cfg)
	h.send(tea.WindowSizeMsg{Width: 120, Height: 40})
	return h
}

func (h *appHarness) start(ctx context.Context, o runner.Options) (Session, router.Decision, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.starts = append(h.starts, o)
	h.ctx = ctx
	if h.startErr != nil {
		return nil, router.Decision{}, h.startErr
	}
	dec := router.DefaultRules().Route(o.Prompt)
	if o.ForceAgent != "" {
		dec = router.Decision{Agent: o.ForceAgent, Reason: o.ForceReason, Confidence: 1}
	}
	var s Session = h.fs
	if h.a.cfg.Store != nil {
		s = &storingSession{fakeSession: h.fs, st: h.st, prompt: o.Prompt}
	}
	return s, dec, nil
}

func (h *appHarness) startCalls() []runner.Options {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]runner.Options(nil), h.starts...)
}

func (h *appHarness) runCtx() context.Context {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ctx
}

// send feeds one message to the App and returns its command.
func (h *appHarness) send(msg tea.Msg) tea.Cmd {
	h.t.Helper()
	m, cmd := h.a.Update(msg)
	h.a = m.(App)
	return cmd
}

func (h *appHarness) key(k tea.KeyType) tea.Cmd { return h.send(tea.KeyMsg{Type: k}) }

func (h *appHarness) runes(s string) tea.Cmd {
	return h.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
}

func (h *appHarness) typeText(s string) {
	for _, r := range s {
		if r == ' ' {
			h.send(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
			continue
		}
		h.runes(string(r))
	}
}

// exec runs cmd and returns every message it produces, expanding batches.
// A command that blocks (a tick, waiting for an agent event) is skipped.
func execCmd(t *testing.T, cmd tea.Cmd) []tea.Msg {
	t.Helper()
	if cmd == nil {
		return nil
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-ch:
	case <-time.After(time.Second):
		return nil
	}
	if b, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, c := range b {
			out = append(out, execCmd(t, c)...)
		}
		return out
	}
	if msg == nil {
		return nil
	}
	return []tea.Msg{msg}
}

// isQuit reports whether cmd (or a batch it returns) quits the program.
func isQuit(t *testing.T, cmd tea.Cmd) bool {
	t.Helper()
	for _, m := range execCmd(t, cmd) {
		if m == (tea.QuitMsg{}) {
			return true
		}
	}
	return false
}

// pick returns the first message of type T in msgs.
func pick[T any](t *testing.T, msgs []tea.Msg) T {
	t.Helper()
	for _, m := range msgs {
		if v, ok := m.(T); ok {
			return v
		}
	}
	var zero T
	t.Fatalf("no %T among %#v", zero, msgs)
	return zero
}

// feedOwn feeds back the App's own messages from cmd (not cursor blinks or ticks).
func (h *appHarness) feedOwn(cmd tea.Cmd) {
	h.t.Helper()
	for _, m := range execCmd(h.t, cmd) {
		switch m.(type) {
		case outcomesMsg, startRunMsg, runStartedMsg, runStartFailedMsg, runClosedMsg,
			showHistoryMsg, backMsg, rerunMsg, finishedMsg, decidedMsg:
			h.feedOwn(h.send(m))
		}
	}
}

// startRun types prompt, presses enter and follows the commands to the run screen.
func (h *appHarness) startRun(prompt string) {
	h.t.Helper()
	h.typeText(prompt)
	cmd := h.key(tea.KeyEnter)
	srm := pick[startRunMsg](h.t, execCmd(h.t, cmd))
	cmd = h.send(srm)
	if !strings.Contains(h.a.View(), "starting") {
		h.t.Fatalf("home should say it is starting:\n%s", h.a.View())
	}
	started := pick[runStartedMsg](h.t, execCmd(h.t, cmd))
	h.send(started) // its command is the run view's Init: ticks and event waits, not followed
	if h.a.screen != runScreen || h.a.run == nil {
		h.t.Fatalf("screen = %v, want the run screen", h.a.screen)
	}
}

// review takes an open run through agentDone and Finish to the review phase.
func (h *appHarness) review() {
	h.t.Helper()
	cmd := h.send(agentDone{})
	h.send(pick[finishedMsg](h.t, execCmd(h.t, cmd)))
	if h.a.run.phase != review {
		h.t.Fatalf("phase = %v, want review", h.a.run.phase)
	}
}

// decide presses key in review and follows the commands back to home.
func (h *appHarness) decide(k string) {
	h.t.Helper()
	cmd := h.runes(k)
	cmd = h.send(pick[decidedMsg](h.t, execCmd(h.t, cmd)))
	closed := pick[runClosedMsg](h.t, execCmd(h.t, cmd))
	h.feedOwn(h.send(closed))
}

func TestAppRunKeepReturnsHome(t *testing.T) {
	h := newAppHarness(t, true, runner.Options{Repo: "/repo"})
	h.feedOwn(h.a.Init())
	if v := h.a.View(); !strings.Contains(v, "Recent runs") || !strings.Contains(v, "No runs yet") {
		t.Fatalf("home should list recent runs:\n%s", v)
	}

	h.startRun("fix the bug in the note")
	h.send(eventMsg(agent.Event{Kind: agent.EventText, Text: "reading the note"}))
	h.send(eventMsg(agent.Event{Kind: agent.EventTool, Text: "Edit NOTE.md"}))
	v := h.a.View()
	for _, want := range []string{"reading the note", "Edit NOTE.md", "fix the bug in the note", "agent working"} {
		if !strings.Contains(v, want) {
			t.Fatalf("run view lacks %q:\n%s", want, v)
		}
	}

	h.review()
	if v := h.a.View(); !strings.Contains(v, "+hello") || !strings.Contains(v, "tests pass") {
		t.Fatalf("review should show the diff and tests:\n%s", v)
	}

	before := h.st.listCalls()
	h.decide("k")
	if !h.fs.kept || h.fs.dropped {
		t.Fatalf("kept=%v dropped=%v", h.fs.kept, h.fs.dropped)
	}
	if h.a.screen != homeScreen || h.a.run != nil || h.a.session != nil {
		t.Fatalf("screen=%v run=%v: want home with no run", h.a.screen, h.a.run)
	}
	if got := h.a.home.prompt.Value(); got != "" {
		t.Fatalf("prompt should be cleared, is %q", got)
	}
	if h.st.listCalls() <= before {
		t.Fatal("closing a run should reload the outcomes")
	}
	v = h.a.View()
	if !strings.Contains(v, "Kept on branch sb/test") {
		t.Fatalf("home lacks the keep notice:\n%s", v)
	}
	if !strings.Contains(v, "fix the bug in the note") || len(h.a.outcomes) != 1 {
		t.Fatalf("recent runs should show the new run (%d outcomes):\n%s", len(h.a.outcomes), v)
	}
	if h.runCtx().Err() == nil {
		t.Fatal("the run's context should be released once the run closes")
	}
}

func TestAppRunDrop(t *testing.T) {
	h := newAppHarness(t, true, runner.Options{})
	h.startRun("add a note")
	h.review()
	h.decide("d")
	if !h.fs.dropped || h.fs.kept {
		t.Fatalf("kept=%v dropped=%v", h.fs.kept, h.fs.dropped)
	}
	if v := h.a.View(); h.a.screen != homeScreen || !strings.Contains(v, "Dropped") {
		t.Fatalf("want home with the Dropped notice:\n%s", v)
	}
}

func TestAppEmptyPromptStartsNothing(t *testing.T) {
	h := newAppHarness(t, true, runner.Options{})
	h.typeText("   ")
	cmd := h.key(tea.KeyEnter)
	for _, m := range execCmd(t, cmd) {
		if _, ok := m.(startRunMsg); ok {
			t.Fatal("an empty prompt must not start a run")
		}
	}
	if !strings.Contains(h.a.View(), "Type a task first.") {
		t.Fatalf("missing the empty prompt notice:\n%s", h.a.View())
	}
	if n := len(h.startCalls()); n != 0 {
		t.Fatalf("StartFunc called %d times", n)
	}
}

func TestAppAgentPicker(t *testing.T) {
	t.Run("picked agent is forced", func(t *testing.T) {
		h := newAppHarness(t, false, runner.Options{})
		h.typeText("fix the bug")
		h.key(tea.KeyTab) // to the agent picker
		h.key(tea.KeyRight)
		h.key(tea.KeyRight) // auto -> claude -> codex
		if got := h.a.home.Agent(); got != "codex" {
			t.Fatalf("picked %q, want codex", got)
		}
		h.startRun("")
		o := h.startCalls()[0]
		if o.ForceAgent != "codex" || o.ForceReason != "picked in the TUI" || o.Prompt != "fix the bug" {
			t.Fatalf("StartFunc got %+v", o)
		}
		if v := h.a.View(); !strings.Contains(v, "picked in the TUI") {
			t.Fatalf("the run view should show why the agent was picked:\n%s", v)
		}
	})
	t.Run("left goes back to auto", func(t *testing.T) {
		h := newAppHarness(t, false, runner.Options{})
		h.typeText("fix the bug")
		h.key(tea.KeyTab)
		h.key(tea.KeyRight)
		h.key(tea.KeyLeft)
		h.startRun("")
		if o := h.startCalls()[0]; o.ForceAgent != "" || o.ForceReason != "" {
			t.Fatalf("auto should leave the agent to the router, got %+v", o)
		}
	})
	t.Run("ctrl+n cycles the agent from the prompt", func(t *testing.T) {
		h := newAppHarness(t, false, runner.Options{})
		h.key(tea.KeyCtrlN)
		if got := h.a.home.Agent(); got != "claude" {
			t.Fatalf("ctrl+n picked %q, want claude", got)
		}
		if h.a.home.focus != promptField {
			t.Fatal("ctrl+n should not move the focus")
		}
	})
}

func TestAppDefaultsReachStart(t *testing.T) {
	h := newAppHarness(t, false, runner.Options{
		Repo: "/repo", TestCommand: "go test ./...", Timeout: 5 * time.Minute, KeepBranch: true,
	})
	if !strings.Contains(h.a.View(), "go test ./...") {
		t.Fatalf("the tests field should show the default:\n%s", h.a.View())
	}
	h.startRun("add a note")
	o := h.startCalls()[0]
	if o.TestCommand != "go test ./..." || o.Repo != "/repo" || o.Timeout != 5*time.Minute || !o.KeepBranch {
		t.Fatalf("StartFunc got %+v", o)
	}
}

func TestAppEditedTestCommandReachesStart(t *testing.T) {
	h := newAppHarness(t, false, runner.Options{TestCommand: "go test ./..."})
	h.typeText("add a note")
	h.key(tea.KeyTab)
	h.key(tea.KeyTab) // to the tests field
	h.key(tea.KeyCtrlU)
	h.typeText("make check")
	h.startRun("")
	if o := h.startCalls()[0]; o.TestCommand != "make check" {
		t.Fatalf("test command = %q, want make check", o.TestCommand)
	}
}

func TestAppNewlineKeys(t *testing.T) {
	h := newAppHarness(t, false, runner.Options{})
	h.typeText("line one")
	cmd := h.key(tea.KeyCtrlJ)
	for _, m := range execCmd(t, cmd) {
		if _, ok := m.(startRunMsg); ok {
			t.Fatal("ctrl+j should add a new line, not start a run")
		}
	}
	h.typeText("line two")
	if got := h.a.home.prompt.Value(); got != "line one\nline two" {
		t.Fatalf("prompt = %q", got)
	}
}

func TestAppRoutePreview(t *testing.T) {
	for _, c := range []struct{ prompt, want string }{
		{"fix the bug", "→ claude"},
		{"review the code", "→ codex"},
	} {
		h := newAppHarness(t, false, runner.Options{})
		if v := h.a.View(); !strings.Contains(v, "The router picks an agent as you type.") {
			t.Fatalf("empty prompt should explain the preview:\n%s", v)
		}
		h.typeText(c.prompt)
		v := h.a.View()
		if !strings.Contains(v, c.want) || strings.Contains(v, "you picked it") {
			t.Fatalf("%q: preview lacks %q:\n%s", c.prompt, c.want, v)
		}
	}

	h := newAppHarness(t, false, runner.Options{})
	h.typeText("fix the bug")
	h.key(tea.KeyCtrlN)
	h.key(tea.KeyCtrlN) // codex
	v := h.a.View()
	if !strings.Contains(v, "→ codex") || !strings.Contains(v, "you picked it") || !strings.Contains(v, "the router would pick claude") {
		t.Fatalf("forced preview:\n%s", v)
	}
}

func TestAppStartError(t *testing.T) {
	h := newAppHarness(t, true, runner.Options{})
	h.startErr = errors.New("not a git repo")
	h.typeText("add a note")
	cmd := h.key(tea.KeyEnter)
	cmd = h.send(pick[startRunMsg](t, execCmd(t, cmd)))
	h.send(pick[runStartFailedMsg](t, execCmd(t, cmd)))
	if h.a.screen != homeScreen || h.a.run != nil {
		t.Fatalf("screen = %v, want home", h.a.screen)
	}
	if v := h.a.View(); !strings.Contains(v, "could not start: not a git repo") {
		t.Fatalf("home lacks the start error:\n%s", v)
	}
	if h.runCtx().Err() == nil {
		t.Fatal("a failed start should release its context")
	}
	// The prompt is kept so the user can fix things and try again.
	if got := h.a.home.prompt.Value(); got != "add a note" {
		t.Fatalf("prompt = %q, want it kept", got)
	}
	h.startErr = nil
	h.startRun("")
}

func TestAppCtrlC(t *testing.T) {
	h := newAppHarness(t, true, runner.Options{})
	if !isQuit(t, h.key(tea.KeyCtrlC)) {
		t.Fatal("ctrl+c on home should quit")
	}

	h.startRun("add a note")
	cmd := h.key(tea.KeyCtrlC)
	if isQuit(t, cmd) {
		t.Fatal("ctrl+c on the run screen must not quit the App")
	}
	if h.runCtx().Err() == nil {
		t.Fatal("ctrl+c on the run screen should cancel the run")
	}
	if h.a.screen != runScreen {
		t.Fatal("the run screen should stay while the agent stops")
	}
	if !strings.Contains(h.a.View(), "stopping the agent") {
		t.Fatalf("run view should say it is stopping:\n%s", h.a.View())
	}
}

func TestAppHistoryScreen(t *testing.T) {
	h := newAppHarness(t, true, runner.Options{})
	_ = h.st.Save(store.Outcome{ID: "a", At: time.Now(), Prompt: "update deps", Agent: "claude", Reason: "default"})
	h.feedOwn(h.a.Init())

	h.feedOwn(h.key(tea.KeyCtrlR))
	if h.a.screen != historyScreen {
		t.Fatalf("ctrl+r: screen = %v, want history", h.a.screen)
	}
	if !strings.Contains(h.a.View(), "update deps") {
		t.Fatalf("history lacks the run:\n%s", h.a.View())
	}
	if !isQuit(t, h.key(tea.KeyCtrlC)) {
		t.Fatal("ctrl+c on history should quit")
	}

	h.feedOwn(h.key(tea.KeyEsc))
	if h.a.screen != homeScreen {
		t.Fatalf("esc: screen = %v, want home", h.a.screen)
	}

	// r in history reruns the selected task on home; the router picked its
	// agent, so the picker goes back to auto.
	h.feedOwn(h.key(tea.KeyCtrlR))
	h.feedOwn(h.runes("r"))
	if h.a.screen != homeScreen || h.a.home.prompt.Value() != "update deps" || h.a.home.Agent() != "" {
		t.Fatalf("rerun from history: screen=%v prompt=%q agent=%q",
			h.a.screen, h.a.home.prompt.Value(), h.a.home.Agent())
	}
}

func TestAppRerunFillsHome(t *testing.T) {
	h := newAppHarness(t, true, runner.Options{})
	h.send(showHistoryMsg{})
	h.send(rerunMsg{Prompt: "write tests for the parser", Agent: "codex"})
	if h.a.screen != homeScreen {
		t.Fatalf("screen = %v, want home", h.a.screen)
	}
	if got := h.a.home.prompt.Value(); got != "write tests for the parser" {
		t.Fatalf("prompt = %q", got)
	}
	if got := h.a.home.Agent(); got != "codex" {
		t.Fatalf("agent = %q, want codex", got)
	}
	if v := h.a.View(); !strings.Contains(v, "Loaded an earlier task") {
		t.Fatalf("home lacks the rerun notice:\n%s", v)
	}
	h.startRun("")
	if o := h.startCalls()[0]; o.ForceAgent != "codex" || o.Prompt != "write tests for the parser" {
		t.Fatalf("StartFunc got %+v", o)
	}
}

func TestAppStopKeepsOpenRun(t *testing.T) {
	h := newAppHarness(t, false, runner.Options{})
	if branch, err := h.a.Stop(); branch != "" || err != nil { // nothing open: a no-op
		t.Fatalf("Stop with no run = %q, %v", branch, err)
	}
	h.startRun("add a note")
	if branch, err := h.a.Stop(); branch != "sb/test" || err != nil {
		t.Fatalf("Stop should name the kept branch: %q, %v", branch, err)
	}
	if h.runCtx().Err() == nil {
		t.Fatal("Stop should cancel the run")
	}
	if !h.fs.kept || h.fs.dropped {
		t.Fatalf("Stop should keep the work: kept=%v dropped=%v", h.fs.kept, h.fs.dropped)
	}
}

func TestAppWithoutStore(t *testing.T) {
	h := newAppHarness(t, false, runner.Options{})
	h.feedOwn(h.a.Init())
	v := h.a.View()
	if strings.Contains(v, "Recent runs") || strings.Contains(v, "ctrl+r") {
		t.Fatalf("no store should hide the history:\n%s", v)
	}
	if cmd := h.key(tea.KeyCtrlR); cmd != nil {
		t.Fatal("ctrl+r without a store should do nothing")
	}
	h.send(showHistoryMsg{})
	if h.a.screen != homeScreen {
		t.Fatalf("screen = %v, want home", h.a.screen)
	}
}

func TestAppQuitWhileStartingStopsTheRun(t *testing.T) {
	h := newAppHarness(t, false, runner.Options{})
	h.typeText("add a note")
	srm := pick[startRunMsg](t, execCmd(t, h.key(tea.KeyEnter)))
	startCmd := h.send(srm)
	if cmd := h.key(tea.KeyCtrlC); isQuit(t, cmd) {
		t.Fatal("ctrl+c while starting should wait for the run, not quit at once")
	}
	if !strings.Contains(h.a.View(), "stopping") {
		t.Fatalf("home should say it is stopping:\n%s", h.a.View())
	}
	started := pick[runStartedMsg](t, execCmd(t, startCmd))
	if cmd := h.send(started); !isQuit(t, cmd) {
		t.Fatal("once the run has started, the App should quit")
	}
	if _, err := h.a.Stop(); err != nil {
		t.Fatal(err)
	}
	if h.runCtx().Err() == nil || !h.fs.kept {
		t.Fatalf("Stop should cancel the run and keep its work: kept=%v", h.fs.kept)
	}
}

func TestAppQuitWhileStartingAndStartFails(t *testing.T) {
	h := newAppHarness(t, false, runner.Options{})
	h.startErr = errors.New("not a git repo")
	h.typeText("add a note")
	startCmd := h.send(pick[startRunMsg](t, execCmd(t, h.key(tea.KeyEnter))))
	h.key(tea.KeyCtrlC)
	failed := pick[runStartFailedMsg](t, execCmd(t, startCmd))
	if cmd := h.send(failed); !isQuit(t, cmd) {
		t.Fatal("a failed start after ctrl+c should quit")
	}
}

func TestAppFinishErrorAborts(t *testing.T) {
	h := newAppHarness(t, false, runner.Options{})
	h.fs.finishErr = errors.New("git diff failed")
	h.startRun("add a note")
	cmd := h.send(agentDone{})
	cmd = h.send(pick[finishedMsg](t, execCmd(t, cmd)))
	h.feedOwn(h.send(pick[runClosedMsg](t, execCmd(t, cmd))))
	if !h.fs.aborted || h.fs.kept || h.fs.dropped {
		t.Fatalf("a failed finish should abort: aborted=%v kept=%v dropped=%v", h.fs.aborted, h.fs.kept, h.fs.dropped)
	}
	if h.a.screen != homeScreen || !strings.Contains(h.a.View(), "git diff failed") {
		t.Fatalf("home should show the error:\n%s", h.a.View())
	}
}

func TestHomeWarnsAboutMissingCLI(t *testing.T) {
	h := newHome(Config{
		Router:  router.DefaultRules(),
		Agents:  []string{"claude", "codex", "fake"},
		Missing: map[string]string{"codex": "the codex CLI is not on your PATH"},
	}).SetSize(120, 40)
	h.prompt.SetValue("review the payments code") // routes to codex
	if !strings.Contains(h.View(), "codex CLI is not on your PATH") {
		t.Fatalf("home should warn that codex is missing:\n%s", h.View())
	}
	h.prompt.SetValue("fix the bug") // routes to claude
	if strings.Contains(h.View(), "not on your PATH") {
		t.Fatalf("no warning for an installed agent:\n%s", h.View())
	}
	h = h.pick("codex")
	if !strings.Contains(h.View(), "codex CLI is not on your PATH") {
		t.Fatalf("a forced missing agent should warn:\n%s", h.View())
	}
}

func TestAppStopAbortsWhenFinishFails(t *testing.T) {
	h := newAppHarness(t, false, runner.Options{})
	h.fs.finishErr = errors.New("git diff failed")
	h.startRun("add a note")
	if branch, err := h.a.Stop(); err == nil || branch != "" {
		t.Fatalf("Stop = %q, %v; want the finish error", branch, err)
	}
	if !h.fs.aborted || h.fs.kept {
		t.Fatalf("a failed finish on exit should abort: aborted=%v kept=%v", h.fs.aborted, h.fs.kept)
	}
}
