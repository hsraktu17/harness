package review

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// WriteJSON writes the report as indented JSON.
func (r *Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

var statusMark = map[Status]string{Pass: "pass", Fail: "FAIL", Skip: "skip", Error: "ERROR"}

// WriteMarkdown writes the report for people: verdict, checks, then each
// finding worst first. Baselined findings are listed apart.
func (r *Report) WriteMarkdown(w io.Writer) {
	open, base := r.Counts()
	blocking := r.Blocking()
	verdict := "PASS"
	if len(blocking) > 0 {
		verdict = "FAIL"
	}
	fmt.Fprintf(w, "# sb review: %s\n\n", verdict)
	scope := "the whole repository"
	if r.Base != "" {
		scope = fmt.Sprintf("changes since `%s` (%d files)", r.Base, len(r.Changed))
	}
	fmt.Fprintf(w, "Reviewed %s at `%s`, %s. Gate: fail on **%s** or worse.\n\n", scope, r.Head, r.At.Format(time.RFC3339), r.FailOn)
	fmt.Fprintf(w, "| | critical | high | medium | low | info |\n|---|---|---|---|---|---|\n")
	fmt.Fprintf(w, "| new | %d | %d | %d | %d | %d |\n", open[Critical], open[High], open[Medium], open[Low], open[Info])
	fmt.Fprintf(w, "| known (baseline) | %d | %d | %d | %d | %d |\n\n", base[Critical], base[High], base[Medium], base[Low], base[Info])
	if len(blocking) > 0 {
		fmt.Fprintf(w, "**%d new finding(s) at or above %s block this change.**\n\n", len(blocking), r.FailOn)
	}

	fmt.Fprintf(w, "## Checks\n\n| check | result | findings | time | note |\n|---|---|---|---|---|\n")
	for _, res := range r.Results {
		fmt.Fprintf(w, "| %s | %s | %d | %s | %s |\n", res.Check, statusMark[res.Status], len(res.Findings),
			res.Duration.Round(100*time.Millisecond), cell(firstLine(res.Note)))
	}

	write := func(title string, keep func(Finding) bool) {
		var fs []Finding
		for _, f := range r.Findings {
			if keep(f) {
				fs = append(fs, f)
			}
		}
		if len(fs) == 0 {
			return
		}
		fmt.Fprintf(w, "\n## %s (%d)\n", title, len(fs))
		for _, f := range fs {
			where := ""
			if s := f.Where(); s != "" {
				where = " `" + s + "`"
				if f.InChange {
					where += " (in this change)"
				}
			}
			fmt.Fprintf(w, "\n### [%s] %s\n\n%s · `%s`%s\n", strings.ToUpper(f.Severity.String()), f.Title, f.Check, f.ID, where)
			if f.Detail != "" {
				fmt.Fprintf(w, "\n```\n%s\n```\n", strings.ReplaceAll(strings.TrimSpace(f.Detail), "```", "'''"))
			}
			if f.Baselined {
				fmt.Fprintf(w, "\nAccepted for now: %s\n", f.Reason)
			}
		}
	}
	write("New findings", func(f Finding) bool { return !f.Baselined })
	write("Known findings (baseline)", func(f Finding) bool { return f.Baselined })
}

// WriteSummary prints a short terminal summary.
func (r *Report) WriteSummary(w io.Writer) {
	open, base := r.Counts()
	fmt.Fprintf(w, "\nnew findings: %d critical, %d high, %d medium, %d low, %d info\n",
		open[Critical], open[High], open[Medium], open[Low], open[Info])
	if n := base[Critical] + base[High] + base[Medium] + base[Low] + base[Info]; n > 0 {
		fmt.Fprintf(w, "known (baseline): %d\n", n)
	}
	for _, f := range r.Blocking() {
		where := f.Where()
		if where != "" {
			where = " " + where
		}
		fmt.Fprintf(w, "  %-8s %s/%s%s: %s\n", f.Severity, f.Check, f.ID, where, f.Title)
	}
	if len(r.Blocking()) == 0 {
		fmt.Fprintf(w, "verdict: PASS (nothing new at %s or worse)\n", r.FailOn)
	} else {
		fmt.Fprintf(w, "verdict: FAIL (%d new at %s or worse)\n", len(r.Blocking()), r.FailOn)
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i] + " ..."
	}
	return s
}

func cell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	if len(s) > 120 {
		s = s[:117] + "..."
	}
	return s
}
