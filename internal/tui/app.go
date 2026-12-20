package tui

import (
	"context"
	"fmt"
	"sort"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hsraktu17/harness/internal/router"
	"github.com/hsraktu17/harness/internal/runner"
	"github.com/hsraktu17/harness/internal/store"
)

// StartFunc starts one run. In sb it wraps runner.Runner.Start; tests pass a fake.
type StartFunc func(ctx context.Context, o runner.Options) (Session, router.Decision, error)

// Config is what the App needs from sb.
type Config struct {
	Ctx    context.Context
	Start  StartFunc
	Router router.Rules
	Store  store.Store // nil hides the history
	Agents []string    // names the agent picker offers after "auto"
	// Missing names agents whose CLI was not found, with a short note; the
	// home screen warns before a run that would fail at once.
	Missing  map[string]string
	Defaults runner.Options
	Version  string
}

type screen int

const (
	homeScreen screen = iota
	runScreen
	historyScreen
)

// Messages the App and its screens exchange.
type (
	runStartedMsg struct {
		s      Session
		dec    router.Decision
		ctx    context.Context
		cancel context.CancelFunc
		prompt string
	}
	runStartFailedMsg struct{ err error }
	outcomesMsg       struct {
		outs []store.Outcome
		err  error
	}
	// startRunMsg asks the App to start a run with these options.
	startRunMsg struct{ opts runner.Options }
	// showHistoryMsg and backMsg move between screens.
	showHistoryMsg struct{}
	backMsg        struct{}
	// rerunMsg fills the home screen with an earlier task.
	rerunMsg struct{ Prompt, Agent string }
)

// App is the full-screen sb TUI: home (type a task, see the route, pick an
// agent), the live run view, and the run history.
type App struct {
	cfg      Config
	screen   screen
	width    int
	height   int
	home     homeModel
	run      *Model
	session  Session
	cancel   context.CancelFunc
	history  historyModel
	outcomes []store.Outcome
	starting bool
	quitting bool // quit was asked for while a run was starting
}

// NewApp builds the App.
func NewApp(cfg Config) App {
	if cfg.Ctx == nil {
		cfg.Ctx = context.Background()
	}
	return App{
		cfg:     cfg,
		home:    newHome(cfg),
		history: newHistory(nil),
	}
}

func (a App) Init() tea.Cmd {
	return tea.Batch(a.home.Init(), a.loadOutcomes())
}

func (a App) loadOutcomes() tea.Cmd {
	st := a.cfg.Store
	if st == nil {
		return nil
	}
	return func() tea.Msg {
		outs, err := st.List()
		return outcomesMsg{outs, err}
	}
}

func (a App) start(o runner.Options) tea.Cmd {
	parent, startFn := a.cfg.Ctx, a.cfg.Start
	return func() tea.Msg {
		ctx, cancel := context.WithCancel(parent)
		s, dec, err := startFn(ctx, o)
		if err != nil {
			cancel()
			return runStartFailedMsg{err}
		}
		return runStartedMsg{s: s, dec: dec, ctx: ctx, cancel: cancel, prompt: o.Prompt}
	}
}

func (a App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
		a.home = a.home.SetSize(msg.Width, msg.Height)
		a.history = a.history.SetSize(msg.Width, msg.Height)
		if a.run != nil {
			mm, cmd := a.run.Update(msg)
			r := mm.(Model)
			a.run = &r
			return a, cmd
		}
		return a, nil

	case outcomesMsg:
		if msg.err != nil {
			a.home = a.home.SetNotice(errStyle.Render("history: " + msg.err.Error()))
			return a, nil
		}
		a.outcomes = newestFirst(cleanOutcomes(msg.outs))
		a.home = a.home.SetRecent(a.outcomes)
		a.history = a.history.SetOutcomes(a.outcomes)
		return a, nil

	case startRunMsg:
		if a.starting || a.run != nil {
			return a, nil
		}
		a.starting = true
		a.home = a.home.SetNotice(mutedStyle.Render("starting " + agentLabel(msg.opts.ForceAgent) + "..."))
		return a, a.start(msg.opts)

	case runStartFailedMsg:
		a.starting = false
		if a.quitting {
			return a, tea.Quit
		}
		a.home = a.home.SetNotice(errStyle.Render("could not start: " + msg.err.Error()))
		return a, nil

	case runStartedMsg:
		a.starting = false
		if a.quitting {
			// Quit came while the run was starting: hand it to Stop, which
			// stops the agent and keeps what it made.
			a.session, a.cancel = msg.s, msg.cancel
			return a, tea.Quit
		}
		m := New(msg.ctx, msg.cancel, msg.s, msg.prompt, msg.dec.Agent, msg.dec.Reason)
		m.embedded = true
		if a.width > 0 {
			mm, _ := m.Update(tea.WindowSizeMsg{Width: a.width, Height: a.height})
			m = mm.(Model)
		}
		a.run, a.session, a.cancel = &m, msg.s, msg.cancel
		a.screen = runScreen
		return a, m.Init()

	case runClosedMsg:
		var cleanup tea.Cmd
		if s := a.session; msg.err != nil && s != nil {
			// Finish failed, so nothing can be kept or dropped: remove the
			// worktree as sb run does, off the UI goroutine.
			cleanup = func() tea.Msg { _ = s.Abort(); return nil }
		}
		if a.cancel != nil {
			a.cancel()
		}
		a.run, a.session, a.cancel = nil, nil, nil
		a.screen = homeScreen
		a.home = a.home.SetNotice(closedNotice(msg)).Reset()
		return a, tea.Batch(a.loadOutcomes(), a.home.Focus(), cleanup)

	case showHistoryMsg:
		if a.cfg.Store == nil {
			return a, nil
		}
		a.screen = historyScreen
		return a, a.loadOutcomes()

	case backMsg:
		a.screen = homeScreen
		return a, a.home.Focus()

	case rerunMsg:
		a.screen = homeScreen
		a.home = a.home.Fill(msg.Prompt, msg.Agent)
		return a, a.home.Focus()

	case tea.KeyMsg:
		if a.screen != runScreen && (msg.String() == "ctrl+c" || msg.String() == "ctrl+q") {
			if a.starting {
				a.quitting = true
				a.home = a.home.SetNotice(warnStyle.Render("stopping the run that is starting..."))
				return a, nil
			}
			return a, tea.Quit
		}
	}

	switch a.screen {
	case runScreen:
		if a.run == nil {
			return a, nil
		}
		mm, cmd := a.run.Update(msg)
		r := mm.(Model)
		a.run = &r
		return a, cmd
	case historyScreen:
		var cmd tea.Cmd
		a.history, cmd = a.history.Update(msg)
		return a, cmd
	default:
		var cmd tea.Cmd
		a.home, cmd = a.home.Update(msg)
		return a, cmd
	}
}

func (a App) View() string {
	switch a.screen {
	case runScreen:
		if a.run != nil {
			return a.run.View()
		}
	case historyScreen:
		return a.history.View()
	}
	return a.home.View()
}

// Stop ends a run that is still open when the program exits early (an
// interrupt, or the view dying): it stops the agent and keeps whatever the
// agent made on its branch, so nothing is lost.
//
// It returns the branch that holds the kept work, or "" when there was no
// open run or nothing could be kept.
func (a App) Stop() (branch string, err error) {
	if a.session == nil {
		return "", nil
	}
	a.cancel()
	if _, err := a.session.Finish(context.Background()); err != nil {
		_ = a.session.Abort()
		return "", err
	}
	if err := a.session.Keep(); err != nil {
		return "", err
	}
	return a.session.Branch(), nil
}

func closedNotice(m runClosedMsg) string {
	switch {
	case m.err != nil:
		return errStyle.Render("run stopped: " + m.err.Error())
	case m.kept == nil:
		return ""
	case !*m.kept:
		return mutedStyle.Render("Dropped. The worktree and branch were removed.")
	case m.res != nil && m.res.Diff != "":
		note := fmt.Sprintf("Kept on branch %s.", m.branch)
		if f := m.res.Failure(); f != "" {
			return warnStyle.Render(note + " Note: " + f + ".")
		}
		return addStyle.Render(note)
	default:
		return mutedStyle.Render("The agent made no changes.")
	}
}

func agentLabel(forced string) string {
	if forced == "" {
		return "the routed agent"
	}
	return forced
}

func newestFirst(outs []store.Outcome) []store.Outcome {
	cp := append([]store.Outcome(nil), outs...)
	sort.SliceStable(cp, func(i, j int) bool { return cp[i].At.After(cp[j].At) })
	return cp
}
