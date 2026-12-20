// Package tui is the interactive view for sb run: the agent's live progress,
// then the diff and test result, then keep or drop.
package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/hsraktu17/harness/internal/agent"
	"github.com/hsraktu17/harness/internal/runner"
)

type phase int

const (
	running phase = iota
	verifying
	review
	done
)

type tab int

const (
	logTab tab = iota
	diffTab
)

// Messages.
type (
	eventMsg    agent.Event
	agentDone   struct{}
	finishedMsg struct {
		res *runner.Result
		err error
	}
	decidedMsg struct {
		kept bool
		err  error
	}
	tickMsg time.Time
)

// Session is what the TUI drives; *runner.Session satisfies it.
type Session interface {
	Events() <-chan agent.Event
	Finish(ctx context.Context) (*runner.Result, error)
	Keep() error
	Drop() error
	// Abort cleans up a run whose Finish failed, without recording it.
	Abort() error
	Branch() string
}

// Model is the Bubble Tea model.
type Model struct {
	ctx      context.Context
	cancel   context.CancelFunc
	s        Session
	prompt   string
	agent    string
	reason   string
	phase    phase
	tab      tab
	lines    []string
	res      *runner.Result
	err      error
	kept     *bool
	start    time.Time
	elapsed  time.Duration
	spin     spinner.Model
	vp       viewport.Model
	width    int
	height   int
	followed bool // log view sticks to the bottom while running
	embedded bool // inside the App: report runClosedMsg instead of quitting
	deciding bool // keep or drop is under way; more decision keys are ignored
}

// runClosedMsg tells the App that an embedded run has ended: kept or
// dropped after review, or stopped by an error.
type runClosedMsg struct {
	kept   *bool
	res    *runner.Result
	branch string
	err    error
}

// New builds a model for a started session.
func New(ctx context.Context, cancel context.CancelFunc, s Session, prompt, agentName, reason string) Model {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(accent)
	return Model{
		ctx: ctx, cancel: cancel, s: s, prompt: clean(prompt), agent: clean(agentName), reason: clean(reason),
		spin: sp, vp: viewport.New(80, 20), start: time.Now(), followed: true,
	}
}

func waitEvent(ch <-chan agent.Event) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return agentDone{}
		}
		return eventMsg(ev)
	}
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(m.spin.Tick, waitEvent(m.s.Events()), tick())
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.vp.Width = msg.Width
		m.vp.Height = max(msg.Height-chromeHeight, 3)
		m.refresh()
		return m, nil

	case tea.KeyMsg:
		return m.key(msg)

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case tickMsg:
		if m.phase == running || m.phase == verifying {
			m.elapsed = time.Since(m.start)
			return m, tick()
		}
		return m, nil

	case eventMsg:
		if line := formatEvent(agent.Event(msg)); line != "" {
			m.lines = append(m.lines, line)
			m.refresh()
		}
		return m, waitEvent(m.s.Events())

	case agentDone:
		m.phase = verifying
		s, ctx := m.s, m.ctx
		return m, func() tea.Msg {
			res, err := s.Finish(ctx)
			return finishedMsg{res, err}
		}

	case finishedMsg:
		m.elapsed = time.Since(m.start)
		if msg.err != nil {
			m.err = msg.err
			m.phase = done
			return m, m.quit()
		}
		m.res = msg.res
		m.phase = review
		if m.res.Diff != "" {
			m.tab = diffTab
		}
		m.followed = false
		m.refresh()
		m.vp.GotoTop()
		return m, nil

	case decidedMsg:
		m.kept = &msg.kept
		m.err = msg.err
		m.phase = done
		return m, m.quit()
	}

	var cmd tea.Cmd
	m.vp, cmd = m.vp.Update(msg)
	return m, cmd
}

func (m Model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "ctrl+c":
		if m.phase == running || m.phase == verifying {
			m.lines = append(m.lines, warnStyle.Render("stopping the agent..."))
			m.refresh()
			m.cancel()
			return m, nil
		}
		if m.embedded && m.phase == review {
			return m.startDecide(true) // keep, like q: nothing is lost
		}
		if m.embedded {
			return m, nil
		}
		return m, tea.Quit
	}
	if m.phase == review {
		switch k.String() {
		case "k", "y":
			return m.startDecide(true)
		case "d", "n":
			return m.startDecide(false)
		case "tab":
			m.tab = 1 - m.tab
			m.refresh()
			m.vp.GotoTop()
			return m, nil
		case "q", "esc":
			return m.startDecide(true) // leaving keeps the branch, so nothing is lost
		}
	}
	var cmd tea.Cmd
	m.vp, cmd = m.vp.Update(k)
	if m.phase == running {
		m.followed = m.vp.AtBottom()
	}
	return m, cmd
}

// quit ends the program, or hands control back to the App when embedded.
func (m Model) quit() tea.Cmd {
	if !m.embedded {
		return tea.Quit
	}
	msg := runClosedMsg{kept: m.kept, res: m.res, err: m.err, branch: m.s.Branch()}
	return func() tea.Msg { return msg }
}

// startDecide keeps or drops the change once: keys pressed while the first
// decision is still running are ignored, so k then d cannot do both.
func (m Model) startDecide(keep bool) (tea.Model, tea.Cmd) {
	if m.deciding {
		return m, nil
	}
	m.deciding = true
	return m, m.decide(keep)
}

func (m Model) decide(keep bool) tea.Cmd {
	s := m.s
	return func() tea.Msg {
		var err error
		if keep {
			err = s.Keep()
		} else {
			err = s.Drop()
		}
		return decidedMsg{keep, err}
	}
}

func (m *Model) refresh() {
	var body string
	if m.tab == diffTab && m.res != nil {
		body = colorDiff(m.res.Diff)
		if body == "" {
			body = mutedStyle.Render("The agent made no changes.")
		}
	} else {
		body = strings.Join(m.lines, "\n")
		if body == "" {
			body = mutedStyle.Render("Waiting for the agent...")
		}
	}
	m.vp.SetContent(body)
	if m.followed {
		m.vp.GotoBottom()
	}
}

// Kept reports the user's decision once the program has ended.
func (m Model) Kept() *bool { return m.kept }

// Err is any error that ended the run.
func (m Model) Err() error { return m.err }

// Result is the finished run, if it got that far.
func (m Model) Result() *runner.Result { return m.res }

func formatEvent(ev agent.Event) string {
	text := strings.TrimSpace(clean(ev.Text))
	switch ev.Kind {
	case agent.EventText:
		return text
	case agent.EventTool:
		return toolStyle.Render("▸ " + text)
	case agent.EventError:
		return errStyle.Render("✗ " + text)
	case agent.EventDone:
		if ev.CostUSD > 0 {
			return mutedStyle.Render(fmt.Sprintf("agent finished ($%.4f)", ev.CostUSD))
		}
		return mutedStyle.Render("agent finished")
	}
	return ""
}

func colorDiff(d string) string {
	if d == "" {
		return ""
	}
	lines := strings.Split(clean(d), "\n")
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"), strings.HasPrefix(l, "diff --git"):
			lines[i] = fileStyle.Render(l)
		case strings.HasPrefix(l, "@@"):
			lines[i] = hunkStyle.Render(l)
		case strings.HasPrefix(l, "+"):
			lines[i] = addStyle.Render(l)
		case strings.HasPrefix(l, "-"):
			lines[i] = delStyle.Render(l)
		}
	}
	return strings.Join(lines, "\n")
}
