package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hsraktu17/harness/internal/store"
)

// historyModel lists every past run from the outcome log.
type historyModel struct {
	outs   []store.Outcome
	width  int
	height int
}

func newHistory(outs []store.Outcome) historyModel {
	return historyModel{outs: outs, width: 80, height: 24}
}

func (h historyModel) SetSize(w, ht int) historyModel { h.width, h.height = w, ht; return h }

// SetOutcomes replaces the list; outs are newest first.
func (h historyModel) SetOutcomes(outs []store.Outcome) historyModel { h.outs = outs; return h }

func (h historyModel) Update(msg tea.Msg) (historyModel, tea.Cmd) {
	if k, ok := msg.(tea.KeyMsg); ok && (k.String() == "esc" || k.String() == "q") {
		return h, func() tea.Msg { return backMsg{} }
	}
	return h, nil
}

func (h historyModel) View() string {
	var b strings.Builder
	b.WriteString(sectionHead.Render("History") + "\n")
	for _, o := range h.outs {
		b.WriteString(outcomeLine(o, h.width) + "\n")
	}
	b.WriteString(mutedStyle.Render("esc back"))
	return b.String()
}
