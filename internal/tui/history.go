package tui

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/hsraktu17/harness/internal/runner"
	"github.com/hsraktu17/harness/internal/store"
)

var (
	histSel  = lipgloss.NewStyle().Bold(true).Foreground(accent)
	histBold = lipgloss.NewStyle().Bold(true)
)

// historyModel lists every past run from the outcome log: per-agent stats on
// top, a scrollable list that can be filtered by agent and by task text, and
// a detail view of one run.
type historyModel struct {
	outs   []store.Outcome // newest first
	width  int
	height int

	cursor int // index into visible()
	offset int // first visible() row on screen

	agent  string // "" shows every agent
	query  string // text filter on the task
	typing bool   // the text filter is taking keys

	detail bool
	sel    store.Outcome // the run the detail view shows
	scroll int           // first detail line on screen
}

func newHistory(outs []store.Outcome) historyModel {
	h := historyModel{width: 80, height: 24}
	return h.SetOutcomes(outs)
}

func (h historyModel) SetSize(w, ht int) historyModel {
	h.width, h.height = w, ht
	return h.fix()
}

// SetOutcomes replaces the list; outs are newest first.
func (h historyModel) SetOutcomes(outs []store.Outcome) historyModel {
	h.outs = outs
	if h.agent != "" && !hasString(h.agents(), h.agent) {
		h.agent = ""
	}
	if h.detail {
		for _, o := range outs {
			if o.ID == h.sel.ID {
				h.sel = o
				break
			}
		}
	}
	return h.fix()
}

func (h historyModel) Update(msg tea.Msg) (historyModel, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return h, nil
	}
	switch {
	case h.detail:
		return h.detailKey(k)
	case h.typing:
		return h.filterKey(k), nil
	}
	return h.listKey(k)
}

func (h historyModel) listKey(k tea.KeyMsg) (historyModel, tea.Cmd) {
	vis := h.visible()
	switch k.String() {
	case "esc", "q":
		return h, func() tea.Msg { return backMsg{} }
	case "up", "k":
		h.cursor--
	case "down", "j":
		h.cursor++
	case "pgup", "ctrl+b":
		h.cursor -= h.listHeight()
	case "pgdown", "ctrl+f", " ":
		h.cursor += h.listHeight()
	case "g", "home":
		h.cursor = 0
	case "G", "end":
		h.cursor = len(vis) - 1
	case "a":
		h.agent = h.nextAgent()
		h.cursor, h.offset = 0, 0
	case "/":
		h.typing = true
	case "enter":
		if len(vis) > 0 {
			h.detail, h.sel, h.scroll = true, vis[h.cursor], 0
		}
		return h, nil
	case "r":
		if len(vis) > 0 {
			return h, rerun(vis[h.cursor])
		}
		return h, nil
	}
	return h.fix(), nil
}

// filterKey handles keys while the task filter is being typed.
func (h historyModel) filterKey(k tea.KeyMsg) historyModel {
	switch k.Type {
	case tea.KeyEsc:
		h.typing, h.query = false, ""
	case tea.KeyEnter:
		h.typing = false
		return h.fix()
	case tea.KeyBackspace:
		if r := []rune(h.query); len(r) > 0 {
			h.query = string(r[:len(r)-1])
		}
	case tea.KeyCtrlU:
		h.query = ""
	case tea.KeySpace:
		h.query += " "
	case tea.KeyRunes:
		h.query += string(k.Runes)
	case tea.KeyUp:
		h.cursor--
		return h.fix()
	case tea.KeyDown:
		h.cursor++
		return h.fix()
	default:
		return h
	}
	h.cursor, h.offset = 0, 0
	return h.fix()
}

func (h historyModel) detailKey(k tea.KeyMsg) (historyModel, tea.Cmd) {
	switch k.String() {
	case "esc", "q":
		h.detail = false
		return h.fix(), nil
	case "r":
		return h, rerun(h.sel)
	case "up", "k":
		h.scroll--
	case "down", "j":
		h.scroll++
	case "pgup":
		h.scroll -= h.detailHeight()
	case "pgdown", " ":
		h.scroll += h.detailHeight()
	case "g", "home":
		h.scroll = 0
	case "G", "end":
		h.scroll = math.MaxInt32
	}
	h.scroll = clampInt(h.scroll, 0, max(len(h.detailLines())-h.detailHeight(), 0))
	return h, nil
}

// rerun loads o's task on home. The agent comes back only if someone picked
// it by hand; a run the router sent goes back to the router.
func rerun(o store.Outcome) tea.Cmd {
	msg := rerunMsg{Prompt: o.Prompt}
	if o.Reason == runner.ForcedReason || o.Reason == pickedReason {
		msg.Agent = o.Agent
	}
	return func() tea.Msg { return msg }
}

// visible is the runs that pass the agent and text filters, newest first.
func (h historyModel) visible() []store.Outcome {
	if h.agent == "" && h.query == "" {
		return h.outs
	}
	q := strings.ToLower(h.query)
	var out []store.Outcome
	for _, o := range h.outs {
		if h.agent != "" && o.Agent != h.agent {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(o.Prompt), q) {
			continue
		}
		out = append(out, o)
	}
	return out
}

// agents is every agent that has a run, sorted.
func (h historyModel) agents() []string {
	seen := map[string]bool{}
	var names []string
	for _, o := range h.outs {
		if !seen[o.Agent] {
			seen[o.Agent] = true
			names = append(names, o.Agent)
		}
	}
	sort.Strings(names)
	return names
}

// nextAgent cycles all -> each agent -> all.
func (h historyModel) nextAgent() string {
	names := h.agents()
	if h.agent == "" {
		if len(names) == 0 {
			return ""
		}
		return names[0]
	}
	for i, n := range names {
		if n == h.agent && i+1 < len(names) {
			return names[i+1]
		}
	}
	return ""
}

// fix keeps the cursor in range and on screen.
func (h historyModel) fix() historyModel {
	n := len(h.visible())
	lh := h.listHeight()
	h.cursor = clampInt(h.cursor, 0, max(n-1, 0))
	if h.cursor < h.offset {
		h.offset = h.cursor
	}
	if h.cursor >= h.offset+lh {
		h.offset = h.cursor - lh + 1
	}
	h.offset = clampInt(h.offset, 0, max(n-lh, 0))
	return h
}

func (h historyModel) w() int { return max(h.width, 40) }

// listHeight is how many run rows fit: the window less the header, the stats,
// two rules and the help line.
func (h historyModel) listHeight() int {
	return max(h.height-4-len(h.statsLines()), 1)
}

// detailHeight is how many detail lines fit: the window less the header, two
// rules and the help line.
func (h historyModel) detailHeight() int { return max(h.height-4, 1) }

// ---- stats ----

type agentStats struct {
	Agent  string
	Runs   int
	OK     int
	AvgDur time.Duration // over the runs that report a duration
	Cost   float64
}

// Rate is the share of runs that succeeded, in whole percent.
func (s agentStats) Rate() int {
	if s.Runs == 0 {
		return 0
	}
	return int(math.Round(float64(s.OK) * 100 / float64(s.Runs)))
}

func (s agentStats) String() string {
	parts := []string{
		fmt.Sprintf("%d run%s", s.Runs, plural(s.Runs)),
		fmt.Sprintf("%d%% ok", s.Rate()),
		"avg " + fmtDuration(s.AvgDur),
	}
	if s.Cost > 0 {
		parts = append(parts, fmt.Sprintf("$%.4f", s.Cost))
	}
	return strings.Join(parts, " · ")
}

// succeeded: the agent did not fail, and the tests passed or none ran.
func succeeded(o store.Outcome) bool {
	return o.AgentError == "" && (!o.TestsRan || o.TestsPass)
}

// computeStats sums the runs per agent, sorted by agent name.
func computeStats(outs []store.Outcome) []agentStats {
	by := map[string]*agentStats{}
	type sum struct{ ms, n int64 }
	durs := map[string]sum{}
	var names []string
	for _, o := range outs {
		s, ok := by[o.Agent]
		if !ok {
			s = &agentStats{Agent: o.Agent}
			by[o.Agent] = s
			names = append(names, o.Agent)
		}
		s.Runs++
		if succeeded(o) {
			s.OK++
		}
		s.Cost += o.CostUSD
		if o.DurationMS > 0 {
			d := durs[o.Agent]
			durs[o.Agent] = sum{d.ms + o.DurationMS, d.n + 1}
		}
	}
	sort.Strings(names)
	out := make([]agentStats, 0, len(names))
	for _, n := range names {
		s := *by[n]
		if d := durs[n]; d.n > 0 {
			s.AvgDur = time.Duration(d.ms/d.n) * time.Millisecond
		}
		out = append(out, s)
	}
	return out
}

// statsLines lays the per-agent stats of the shown runs out on at most two
// lines that fit the width.
func (h historyModel) statsLines() []string {
	st := computeStats(h.visible())
	if len(st) == 0 {
		return nil
	}
	w := h.w()
	const gap = "   "
	var lines []string
	var cur string
	curW := 0
	for i, s := range st {
		plain := s.Agent + " " + s.String()
		seg := histBold.Render(s.Agent) + " " + mutedStyle.Render(s.String())
		pw := lipgloss.Width(plain)
		if curW > 0 && curW+len(gap)+pw <= w {
			cur += gap + seg
			curW += len(gap) + pw
			continue
		}
		if curW > 0 {
			lines = append(lines, cur)
			if len(lines) == 2 {
				// No room for the rest: say how many agents are left out.
				more := fmt.Sprintf("+%d more", len(st)-i)
				if curW+len(gap)+len(more) <= w {
					lines[1] += gap + mutedStyle.Render(more)
				}
				return lines
			}
		}
		if pw > w {
			seg, pw = mutedStyle.Render(truncate(plain, w)), w
		}
		cur, curW = seg, pw
	}
	return append(lines, cur)
}

// ---- view ----

func (h historyModel) View() string {
	if h.detail {
		return h.detailView()
	}
	w := h.w()
	vis := h.visible()
	var b strings.Builder

	b.WriteString(h.headLine(len(vis)) + "\n")
	for _, l := range h.statsLines() {
		b.WriteString(l + "\n")
	}
	b.WriteString(ruleStyle.Render(strings.Repeat("─", w)) + "\n")

	lh := h.listHeight()
	switch {
	case len(h.outs) == 0:
		b.WriteString(mutedStyle.Render("No runs yet. Run a task from home and it shows here.") + "\n")
		lh--
	case len(vis) == 0:
		b.WriteString(mutedStyle.Render("No runs match "+h.filterDesc()+".") + "\n")
		lh--
	default:
		withCost := false
		for _, o := range vis {
			withCost = withCost || o.CostUSD > 0
		}
		end := min(h.offset+lh, len(vis))
		for i := h.offset; i < end; i++ {
			b.WriteString(h.row(vis[i], i == h.cursor, withCost, w) + "\n")
		}
		lh -= end - h.offset
	}
	if lh > 0 {
		b.WriteString(strings.Repeat("\n", lh))
	}
	b.WriteString(ruleStyle.Render(strings.Repeat("─", w)) + "\n")
	b.WriteString(mutedStyle.Render(truncate(h.help(), w)))
	return b.String()
}

func (h historyModel) headLine(shown int) string {
	head := sectionHead.Render("History")
	total := len(h.outs)
	count := fmt.Sprintf("%d run%s", total, plural(total))
	if shown != total {
		count = fmt.Sprintf("%d of %d runs", shown, total)
	}
	agent := h.agent
	if agent == "" {
		agent = "all"
	}
	head += mutedStyle.Render("  "+count+" · agent: ") + histBold.Render(agent)
	switch {
	case h.typing:
		head += mutedStyle.Render(" · filter: ") + histSel.Render(h.query+"█")
	case h.query != "":
		head += mutedStyle.Render(" · filter: ") + histBold.Render(h.query)
	}
	if shown > h.listHeight() {
		head += mutedStyle.Render(fmt.Sprintf(" · %d/%d", h.cursor+1, shown))
	}
	return head
}

func (h historyModel) filterDesc() string {
	var parts []string
	if h.agent != "" {
		parts = append(parts, "agent "+h.agent)
	}
	if h.query != "" {
		parts = append(parts, fmt.Sprintf("%q", h.query))
	}
	if len(parts) == 0 {
		return "the filter"
	}
	return strings.Join(parts, " and ")
}

// row is one run: cursor, mark, agent, task, tests, kept, duration, cost, age.
func (h historyModel) row(o store.Outcome, selected, withCost bool, w int) string {
	mark, _ := outcomeStatus(o)
	agent := padRight(truncate(o.Agent, 8), 8)
	tests := padRight(testsWord(o), 5)
	kept := padRight(keptWord(o), 7)
	meta := padLeft(fmtDuration(time.Duration(o.DurationMS)*time.Millisecond), 6)
	if withCost {
		c := ""
		if o.CostUSD > 0 {
			c = fmt.Sprintf("$%.4f", o.CostUSD)
		}
		meta += " " + padLeft(c, 7)
	}
	age := ""
	if !o.At.IsZero() {
		age = ago(o.At, nowFn())
	}
	meta += " " + padLeft(age, 8)

	// "› " mark " " agent " " task "  " tests " " kept " " meta
	fixed := 2 + 1 + 1 + 8 + 1 + 2 + 5 + 1 + 7 + 1 + lipgloss.Width(meta)
	room := max(w-fixed, 8)
	task := padRight(truncate(o.Prompt, room), room)

	if selected {
		return histSel.Render("› ") + mark + " " +
			histSel.Render(agent+" "+task+"  "+tests+" "+kept) + " " + meta
	}
	return "  " + mark + " " + agent + " " + task + "  " +
		testsStyle(o).Render(tests) + " " + mutedStyle.Render(kept+" "+meta)
}

// testsWord is a short word for the tests result.
func testsWord(o store.Outcome) string {
	switch {
	case o.AgentError != "":
		return "error"
	case !o.TestsRan:
		return "none"
	case o.TestsPass:
		return "pass"
	default:
		return "fail"
	}
}

func testsStyle(o store.Outcome) lipgloss.Style {
	switch testsWord(o) {
	case "pass":
		return addStyle
	case "fail", "error":
		return errStyle
	default:
		return mutedStyle
	}
}

func keptWord(o store.Outcome) string {
	switch {
	case o.Kept == nil:
		return "-"
	case *o.Kept:
		return "kept"
	default:
		return "dropped"
	}
}

func (h historyModel) help() string {
	switch {
	case h.detail:
		return "r run again · ↑↓ scroll · esc back to the list"
	case h.typing:
		return "type to filter the task · enter done · esc clear · ↑↓ move"
	}
	return "↑↓ move · enter open · r run again · a agent · / filter · g/G top/end · esc back"
}

// ---- detail ----

func (h historyModel) detailView() string {
	w := h.w()
	var b strings.Builder
	mark, _ := outcomeStatus(h.sel)
	b.WriteString(sectionHead.Render("History") + mutedStyle.Render(" › ") + mark + " " +
		histBold.Render(truncate("run "+h.sel.ID, w-14)) + "\n")
	b.WriteString(ruleStyle.Render(strings.Repeat("─", w)) + "\n")

	lines := h.detailLines()
	dh := h.detailHeight()
	start := clampInt(h.scroll, 0, max(len(lines)-dh, 0))
	end := min(start+dh, len(lines))
	for _, l := range lines[start:end] {
		b.WriteString(l + "\n")
	}
	if pad := dh - (end - start); pad > 0 {
		b.WriteString(strings.Repeat("\n", pad))
	}
	b.WriteString(ruleStyle.Render(strings.Repeat("─", w)) + "\n")
	help := h.help()
	if len(lines) > dh {
		help += fmt.Sprintf(" · lines %d-%d of %d", start+1, end, len(lines))
	}
	b.WriteString(mutedStyle.Render(truncate(help, w)))
	return b.String()
}

// detailLines is everything about the selected run, wrapped to the width.
func (h historyModel) detailLines() []string {
	o := h.sel
	w := h.w()
	const labelW = 10
	var lines []string
	field := func(label, value string, style lipgloss.Style) {
		for i, l := range wrapText(value, w-labelW) {
			lab := strings.Repeat(" ", labelW)
			if i == 0 {
				lab = histBold.Render(padRight(label, labelW))
			}
			lines = append(lines, lab+style.Render(l))
		}
	}
	plain := lipgloss.NewStyle()

	agent := o.Agent
	if o.Reason != "" {
		agent += " · " + o.Reason
	}
	field("Agent", agent, plain)
	field("ID", o.ID, plain)
	when := "-"
	if !o.At.IsZero() {
		when = o.At.Local().Format("2006-01-02 15:04:05") + " (" + ago(o.At, nowFn()) + ")"
	}
	field("When", when, plain)
	field("Duration", fmtDuration(time.Duration(o.DurationMS)*time.Millisecond), plain)
	cost := "not reported"
	if o.CostUSD > 0 {
		cost = fmt.Sprintf("$%.4f", o.CostUSD)
	}
	field("Cost", cost, plain)

	tests, ts := "did not run", mutedStyle
	switch {
	case o.TestsRan && o.TestsPass:
		tests, ts = "passed", addStyle
	case o.TestsRan:
		tests, ts = "failed", errStyle
	}
	field("Tests", tests, ts)

	result, rs := "not decided", mutedStyle
	switch {
	case o.Kept != nil && *o.Kept:
		result, rs = "kept on branch sb/"+o.ID, addStyle
	case o.Kept != nil:
		result = "dropped"
	}
	field("Result", result, rs)
	if o.AgentError != "" {
		field("Error", o.AgentError, errStyle)
	}

	lines = append(lines, "", histBold.Render("Task"))
	return append(lines, wrapText(o.Prompt, w)...)
}

// ---- helpers ----

// wrapText breaks s into lines of at most w columns, on spaces where it can.
// Newlines in s are kept.
func wrapText(s string, w int) []string {
	w = max(w, 10)
	var out []string
	for _, para := range strings.Split(s, "\n") {
		if strings.TrimSpace(para) == "" {
			out = append(out, "")
			continue
		}
		var line string
		for _, word := range strings.Fields(para) {
			for lipgloss.Width(word) > w {
				if line != "" {
					out = append(out, line)
					line = ""
				}
				head := ansi.Truncate(word, w, "") // by display width, not runes
				out = append(out, head)
				word = word[len(head):]
			}
			switch {
			case word == "":
			case line == "":
				line = word
			case lipgloss.Width(line)+1+lipgloss.Width(word) <= w:
				line += " " + word
			default:
				out = append(out, line)
				line = word
			}
		}
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func padRight(s string, n int) string {
	if d := n - lipgloss.Width(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return s
}

func padLeft(s string, n int) string {
	if d := n - lipgloss.Width(s); d > 0 {
		return strings.Repeat(" ", d) + s
	}
	return s
}

func clampInt(v, lo, hi int) int { return min(max(v, lo), hi) }

func hasString(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
