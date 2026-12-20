package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	accent     = lipgloss.AdaptiveColor{Light: "#d9480f", Dark: "#ff6b2c"}
	titleStyle = lipgloss.NewStyle().Bold(true)
	agentStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffffff")).Background(accent).Padding(0, 1)
	mutedStyle = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#666666", Dark: "#9a9a9a"})
	toolStyle  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#1c64b4", Dark: "#74b0ff"})
	errStyle   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#c92a2a", Dark: "#ff6b6b"})
	warnStyle  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#b35c00", Dark: "#ffb454"})
	addStyle   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#2b8a3e", Dark: "#69db7c"})
	delStyle   = errStyle
	fileStyle  = lipgloss.NewStyle().Bold(true)
	hunkStyle  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#7048e8", Dark: "#b197fc"})
	passBadge  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffffff")).Background(lipgloss.Color("#2b8a3e")).Padding(0, 1)
	failBadge  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffffff")).Background(lipgloss.Color("#c92a2a")).Padding(0, 1)
	skipBadge  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffffff")).Background(lipgloss.Color("#868e96")).Padding(0, 1)
	tabOn      = lipgloss.NewStyle().Bold(true).Underline(true)
	tabOff     = mutedStyle
	ruleStyle  = mutedStyle
)

// header, status, tabs, two rules and the help line.
const chromeHeight = 7

func (m Model) View() string {
	if m.phase == done {
		return m.summary()
	}
	w := max(m.width, 40)
	var b strings.Builder

	b.WriteString(agentStyle.Render(m.agent) + " " + titleStyle.Render(truncate(m.prompt, w-len(m.agent)-4)) + "\n")
	b.WriteString(mutedStyle.Render(truncate(m.reason, w)) + "\n")
	b.WriteString(m.status() + "\n")
	b.WriteString(m.tabs() + "\n")
	b.WriteString(ruleStyle.Render(strings.Repeat("─", w)) + "\n")
	b.WriteString(m.vp.View() + "\n")
	b.WriteString(ruleStyle.Render(strings.Repeat("─", w)) + "\n")
	b.WriteString(m.help())
	return b.String()
}

func (m Model) status() string {
	el := m.elapsed.Round(time.Second).String()
	switch m.phase {
	case running:
		return m.spin.View() + " agent working · " + el
	case verifying:
		return m.spin.View() + " running tests · " + el
	case review:
		o := m.res.Outcome
		badge := skipBadge.Render("no tests")
		if o.AgentError != "" {
			badge = failBadge.Render("agent failed")
		} else if o.TestsRan && o.TestsPass {
			badge = passBadge.Render("tests pass")
		} else if o.TestsRan {
			badge = failBadge.Render("tests fail")
		}
		parts := []string{badge, el}
		if o.CostUSD > 0 {
			parts = append(parts, fmt.Sprintf("$%.4f", o.CostUSD))
		}
		if o.AgentError != "" {
			parts = append(parts, errStyle.Render(truncate(o.AgentError, 60)))
		}
		return strings.Join(parts, " · ")
	}
	return ""
}

func (m Model) tabs() string {
	log, diff := tabOff.Render("Log"), tabOff.Render("Diff")
	if m.tab == logTab {
		log = tabOn.Render("Log")
	} else {
		diff = tabOn.Render("Diff")
	}
	if m.res == nil {
		diff = mutedStyle.Render("Diff (after the agent stops)")
	} else if n := strings.Count(m.res.Diff, "\ndiff --git") + boolInt(strings.HasPrefix(m.res.Diff, "diff --git")); n > 0 {
		diff += mutedStyle.Render(fmt.Sprintf(" %d file%s", n, plural(n)))
	}
	return log + "   " + diff
}

func (m Model) help() string {
	switch m.phase {
	case review:
		if m.embedded {
			return mutedStyle.Render("k keep · d drop · tab log/diff · ↑↓ scroll · q keep and go back")
		}
		return mutedStyle.Render("k keep · d drop · tab log/diff · ↑↓ scroll · q keep and quit")
	default:
		return mutedStyle.Render("↑↓ scroll · ctrl+c stop the agent")
	}
}

func (m Model) summary() string {
	if m.err != nil {
		return errStyle.Render("sb: "+m.err.Error()) + "\n"
	}
	if m.kept == nil {
		return ""
	}
	if *m.kept {
		if m.res != nil && m.res.Diff != "" {
			return fmt.Sprintf("Kept. The change is on branch %s.\n", m.s.Branch())
		}
		return "No changes to keep.\n"
	}
	return "Dropped. The worktree and branch were removed.\n"
}

// truncate fits s in n terminal columns, ending with … when it is cut. It
// counts display width (a Chinese character takes two columns) and leaves
// colour codes intact.
func truncate(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if n < 4 || ansi.StringWidth(s) <= n {
		return s
	}
	return ansi.Truncate(s, n, "…")
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
