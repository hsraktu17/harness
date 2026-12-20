package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/hsraktu17/harness/internal/store"
)

type field int

const (
	promptField field = iota
	agentField
	testField
	fieldCount
)

const autoAgent = "auto"

// pickedReason is logged as the router's reason when the user picks the agent.
const pickedReason = "picked in the TUI"

// recentRows is how many past runs the home screen lists.
const recentRows = 5

// nowFn is the clock for "2h ago"; tests replace it.
var nowFn = time.Now

var (
	brandStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffffff")).Background(accent).Padding(0, 1)
	labelStyle  = lipgloss.NewStyle().Bold(true).Width(8)
	pickOn      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffffff")).Background(accent).Padding(0, 1)
	pickOff     = lipgloss.NewStyle().Padding(0, 1)
	boxStyle    = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.AdaptiveColor{Light: "#bbbbbb", Dark: "#555555"})
	boxFocus    = boxStyle.BorderForeground(accent)
	routeStyle  = lipgloss.NewStyle().Foreground(accent).Bold(true)
	sectionHead = lipgloss.NewStyle().Bold(true).Underline(true)
)

// homeModel is where a task starts: the prompt, the router's pick (which
// the user can override) and the test command, plus the last few runs.
type homeModel struct {
	cfg      Config
	prompt   textarea.Model
	test     textinput.Model
	agents   []string
	agentIdx int
	focus    field
	recent   []store.Outcome
	notice   string
	width    int
	height   int
}

func newHome(cfg Config) homeModel {
	ta := textarea.New()
	ta.Placeholder = "Describe the coding task, e.g. fix the flaky test in payments"
	ta.ShowLineNumbers = false
	ta.Prompt = ""
	ta.CharLimit = 0
	ta.SetHeight(4)
	ta.SetWidth(76)
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("alt+enter", "ctrl+j"))
	ta.FocusedStyle.CursorLine = lipgloss.NewStyle()
	ta.Focus()

	ti := textinput.New()
	ti.Placeholder = "command that checks the result, e.g. go test ./..."
	ti.Prompt = ""
	ti.CharLimit = 0
	ti.SetValue(cfg.Defaults.TestCommand)

	agents := append([]string{autoAgent}, cfg.Agents...)
	h := homeModel{cfg: cfg, prompt: ta, test: ti, agents: agents, width: 80, height: 24}
	if cfg.Defaults.ForceAgent != "" {
		h = h.pick(cfg.Defaults.ForceAgent)
	}
	return h
}

func (h homeModel) Init() tea.Cmd { return textarea.Blink }

// Focus returns the cursor blink for the prompt after a screen change.
func (h homeModel) Focus() tea.Cmd { return textarea.Blink }

func (h homeModel) SetSize(w, ht int) homeModel {
	h.width, h.height = w, ht
	inner := max(w-4, 20)
	h.prompt.SetWidth(inner)
	h.test.Width = max(w-14, 10)
	return h
}

func (h homeModel) SetRecent(outs []store.Outcome) homeModel { h.recent = outs; return h }

func (h homeModel) SetNotice(s string) homeModel { h.notice = s; return h }

// Reset clears the prompt for the next task; the agent pick and test command stay.
func (h homeModel) Reset() homeModel {
	h.prompt.Reset()
	return h.focusOn(promptField)
}

// Fill puts an earlier task back in the form.
func (h homeModel) Fill(prompt, agentName string) homeModel {
	h.prompt.SetValue(prompt)
	h = h.pick(agentName)
	h.notice = mutedStyle.Render("Loaded an earlier task. Edit it or press enter to run it again.")
	return h.focusOn(promptField)
}

// pick selects agentName in the picker, or auto when it is not offered.
func (h homeModel) pick(agentName string) homeModel {
	h.agentIdx = 0
	for i, a := range h.agents {
		if a == agentName {
			h.agentIdx = i
		}
	}
	return h
}

// Agent is the forced agent, or "" to let the router pick.
func (h homeModel) Agent() string {
	if a := h.agents[h.agentIdx]; a != autoAgent {
		return a
	}
	return ""
}

func (h homeModel) focusOn(f field) homeModel {
	h.focus = f
	h.prompt.Blur()
	h.test.Blur()
	switch f {
	case promptField:
		h.prompt.Focus()
	case testField:
		h.test.Focus()
	}
	return h
}

func (h homeModel) Update(msg tea.Msg) (homeModel, tea.Cmd) {
	if k, ok := msg.(tea.KeyMsg); ok {
		switch k.String() {
		case "tab":
			return h.focusOn((h.focus + 1) % fieldCount), nil
		case "shift+tab":
			return h.focusOn((h.focus + fieldCount - 1) % fieldCount), nil
		case "enter":
			return h.submit()
		case "ctrl+r":
			if h.cfg.Store == nil {
				return h, nil
			}
			return h, func() tea.Msg { return showHistoryMsg{} }
		case "ctrl+n":
			h.agentIdx = (h.agentIdx + 1) % len(h.agents)
			return h, nil
		case "esc":
			h.notice = ""
			return h, nil
		}
		if h.focus == agentField {
			switch k.String() {
			case "right", "l", " ", "down", "j":
				h.agentIdx = (h.agentIdx + 1) % len(h.agents)
			case "left", "h", "up", "k":
				h.agentIdx = (h.agentIdx + len(h.agents) - 1) % len(h.agents)
			}
			return h, nil
		}
	}
	var cmd tea.Cmd
	switch h.focus {
	case promptField:
		h.prompt, cmd = h.prompt.Update(msg)
	case testField:
		h.test, cmd = h.test.Update(msg)
	}
	return h, cmd
}

func (h homeModel) submit() (homeModel, tea.Cmd) {
	p := strings.TrimSpace(h.prompt.Value())
	if p == "" {
		h.notice = warnStyle.Render("Type a task first.")
		return h.focusOn(promptField), nil
	}
	o := h.cfg.Defaults
	o.Prompt = p
	o.ForceAgent = h.Agent()
	if o.ForceAgent != "" {
		o.ForceReason = pickedReason
	}
	o.TestCommand = strings.TrimSpace(h.test.Value())
	h.notice = ""
	return h, func() tea.Msg { return startRunMsg{o} }
}

func (h homeModel) View() string {
	w := max(h.width, 40)
	var b strings.Builder

	head := brandStyle.Render("SWITCHBOARD") + " " + mutedStyle.Render("routes coding tasks between Claude Code and Codex")
	if h.cfg.Version != "" {
		head += mutedStyle.Render("  " + h.cfg.Version)
	}
	b.WriteString(head + "\n")
	if repo := h.cfg.Defaults.Repo; repo != "" {
		b.WriteString(mutedStyle.Render(truncate("repo "+repo, w)) + "\n")
	}
	b.WriteString("\n")

	box := boxStyle
	if h.focus == promptField {
		box = boxFocus
	}
	b.WriteString(sectionHead.Render("Task") + "\n")
	b.WriteString(box.Render(h.prompt.View()) + "\n")
	b.WriteString(h.routeLine(w) + "\n")
	if warn := h.missingLine(); warn != "" {
		b.WriteString(warnStyle.Render(truncate(warn, w)) + "\n")
	}
	b.WriteString("\n")

	b.WriteString(h.agentLine() + "\n")
	b.WriteString(h.testLine() + "\n")

	b.WriteString("\n")
	if h.notice != "" {
		b.WriteString(truncate(h.notice, w*2) + "\n\n")
	}
	if h.cfg.Store != nil {
		b.WriteString(h.recentView(w))
	}
	b.WriteString(ruleStyle.Render(strings.Repeat("─", w)) + "\n")
	b.WriteString(mutedStyle.Render(h.help()))
	return b.String()
}

// routeLine previews where the task would go as the user types.
func (h homeModel) routeLine(w int) string {
	p := strings.TrimSpace(h.prompt.Value())
	if forced := h.Agent(); forced != "" {
		line := routeStyle.Render("→ "+forced) + mutedStyle.Render(" · you picked it")
		if p != "" {
			if d := h.cfg.Router.Route(p); d.Agent != forced {
				line += mutedStyle.Render(" (the router would pick " + d.Agent + ")")
			}
		}
		return line
	}
	if p == "" {
		return mutedStyle.Render("The router picks an agent as you type.")
	}
	d := h.cfg.Router.Route(p)
	return routeStyle.Render("→ "+d.Agent) + mutedStyle.Render(truncate(fmt.Sprintf(" · %s · confidence %.1f", d.Reason, d.Confidence), w-len(d.Agent)-3))
}

// target is the agent the task would go to now: the pick, or the router's.
func (h homeModel) target() string {
	if forced := h.Agent(); forced != "" {
		return forced
	}
	if p := strings.TrimSpace(h.prompt.Value()); p != "" {
		return h.cfg.Router.Route(p).Agent
	}
	return ""
}

func (h homeModel) missingLine() string {
	a := h.target()
	if note, ok := h.cfg.Missing[a]; ok && a != "" {
		return "! " + note
	}
	return ""
}

func (h homeModel) agentLine() string {
	label := labelStyle.Render("Agent")
	if h.focus == agentField {
		label = labelStyle.Foreground(accent).Render("Agent")
	}
	opts := make([]string, len(h.agents))
	for i, a := range h.agents {
		_, missing := h.cfg.Missing[a]
		switch {
		case i == h.agentIdx:
			opts[i] = pickOn.Render(a)
		case missing:
			opts[i] = pickOff.Inherit(mutedStyle).Strikethrough(true).Render(a)
		default:
			opts[i] = pickOff.Render(a)
		}
	}
	return label + strings.Join(opts, " ")
}

func (h homeModel) testLine() string {
	label := labelStyle.Render("Tests")
	if h.focus == testField {
		label = labelStyle.Foreground(accent).Render("Tests")
	}
	return label + h.test.View()
}

func (h homeModel) recentView(w int) string {
	var b strings.Builder
	b.WriteString(sectionHead.Render("Recent runs") + mutedStyle.Render("  ctrl+r for all") + "\n")
	if len(h.recent) == 0 {
		b.WriteString(mutedStyle.Render("No runs yet. Your first one will show here.") + "\n")
		return b.String()
	}
	n := min(len(h.recent), recentRows)
	for _, o := range h.recent[:n] {
		b.WriteString(outcomeLine(o, w) + "\n")
	}
	return b.String()
}

func (h homeModel) help() string {
	parts := []string{"enter run", "alt+enter new line", "tab next field", "ctrl+n next agent"}
	if h.focus == agentField {
		parts[3] = "←→ pick agent"
	}
	if h.cfg.Store != nil {
		parts = append(parts, "ctrl+r history")
	}
	return strings.Join(append(parts, "ctrl+c quit"), " · ")
}

// outcomeLine is one past run on a single line: status, agent, task, time, cost, age.
func outcomeLine(o store.Outcome, w int) string {
	mark, label := outcomeStatus(o)
	meta := fmtDuration(time.Duration(o.DurationMS) * time.Millisecond)
	if o.CostUSD > 0 {
		meta += fmt.Sprintf("  $%.4f", o.CostUSD)
	}
	if !o.At.IsZero() {
		meta += "  " + ago(o.At, nowFn())
	}
	agentCol := lipgloss.NewStyle().Width(8).Render(o.Agent)
	room := max(w-lipgloss.Width(mark)-lipgloss.Width(agentCol)-len(meta)-14-6, 10)
	return fmt.Sprintf("%s %s %-12s %s  %s", mark, agentCol, label, truncate(o.Prompt, room), mutedStyle.Render(meta))
}

// outcomeStatus is a coloured mark and a short word for how a run ended.
func outcomeStatus(o store.Outcome) (mark, label string) {
	switch {
	case o.AgentError != "":
		return errStyle.Render("✗"), "agent failed"
	case o.TestsRan && !o.TestsPass:
		return errStyle.Render("✗"), "tests failed"
	case o.TestsRan:
		mark, label = addStyle.Render("✓"), "tests passed"
	default:
		mark, label = mutedStyle.Render("•"), "no tests"
	}
	if o.Kept != nil && !*o.Kept {
		label = "dropped"
	}
	return mark, label
}

func fmtDuration(d time.Duration) string {
	switch {
	case d <= 0:
		return "-"
	case d < time.Second:
		return d.Round(time.Millisecond).String()
	default:
		return d.Round(time.Second).String()
	}
}

func ago(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}
