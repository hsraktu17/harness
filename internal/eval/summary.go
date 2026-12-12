package eval

import (
	"fmt"
	"io"
	"text/tabwriter"
	"time"
)

// AgentStats is one agent's totals across the suite.
type AgentStats struct {
	Agent    string
	Passed   int
	Total    int
	Duration time.Duration
	CostUSD  float64
}

// Summary is what the eval came to.
type Summary struct {
	Agents []AgentStats
	// Solvable counts tasks at least one agent passed.
	Solvable int
	// RouterScored counts solvable tasks whose router pick was one of the agents run.
	RouterScored int
	// RouterHits counts those where the router's pick passed.
	RouterHits int
	Tasks      int
}

// Summarize totals a report.
func (r *Report) Summarize() Summary {
	idx := map[string]int{}
	s := Summary{Tasks: len(r.Results)}
	for _, a := range r.Agents {
		idx[a] = len(s.Agents)
		s.Agents = append(s.Agents, AgentStats{Agent: a})
	}
	for _, t := range r.Results {
		for _, run := range t.Runs {
			a := &s.Agents[idx[run.Agent]]
			a.Total++
			if run.Passed {
				a.Passed++
			}
			a.Duration += time.Duration(run.DurationMS) * time.Millisecond
			a.CostUSD += run.CostUSD
		}
		if t.AnyPassed() {
			s.Solvable++
			if t.PickRan() {
				s.RouterScored++
				if t.PickPassed() {
					s.RouterHits++
				}
			}
		}
	}
	return s
}

func pct(n, d int) string {
	if d == 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f%%", 100*float64(n)/float64(d))
}

// Print writes a readable table of the summary.
func (s Summary) Print(w io.Writer) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "agent\tpassed\tpass rate\ttime\tcost")
	for _, a := range s.Agents {
		fmt.Fprintf(tw, "%s\t%d/%d\t%s\t%s\t$%.4f\n", a.Agent, a.Passed, a.Total, pct(a.Passed, a.Total),
			a.Duration.Round(time.Second), a.CostUSD)
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "\nsolved by at least one agent: %d/%d\n", s.Solvable, s.Tasks)
	if s.RouterScored == 0 {
		fmt.Fprintln(w, "router: not scored (its picks were not among the agents run)")
		return
	}
	fmt.Fprintf(w, "router picked an agent that passed: %d/%d (%s)\n", s.RouterHits, s.RouterScored, pct(s.RouterHits, s.RouterScored))
}
