// Package review runs a strict review of a Go repository: build, vet, lint,
// race-detected tests, coverage, fuzzing, static security analysis, known
// vulnerabilities, secrets, security probes, end-to-end tests and an
// optional LLM reviewer. Every check turns what it sees into Findings, and
// the pipeline writes one report.
package review

import (
	"fmt"
	"sort"
	"strings"
)

// Severity orders findings from info to critical.
type Severity int

const (
	Info Severity = iota
	Low
	Medium
	High
	Critical
)

var severityNames = []string{"info", "low", "medium", "high", "critical"}

func (s Severity) String() string {
	if s < Info || s > Critical {
		return fmt.Sprintf("severity(%d)", int(s))
	}
	return severityNames[s]
}

// ParseSeverity reads a severity name such as "high". Case is ignored.
func ParseSeverity(name string) (Severity, error) {
	n := strings.ToLower(strings.TrimSpace(name))
	for i, s := range severityNames {
		if s == n {
			return Severity(i), nil
		}
	}
	switch n {
	case "warning", "warn":
		return Medium, nil
	case "error":
		return High, nil
	}
	return Info, fmt.Errorf("unknown severity %q (use info, low, medium, high or critical)", name)
}

// MarshalText writes the severity as its name, so JSON reports read well.
func (s Severity) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// UnmarshalText reads a severity name.
func (s *Severity) UnmarshalText(b []byte) error {
	v, err := ParseSeverity(string(b))
	if err != nil {
		return err
	}
	*s = v
	return nil
}

// Finding is one problem a check found.
type Finding struct {
	Check    string   `json:"check"`
	ID       string   `json:"id"` // stable rule or probe id, e.g. G204 or sandbox-escape-commondir
	Severity Severity `json:"severity"`
	Title    string   `json:"title"`
	Detail   string   `json:"detail,omitempty"`
	File     string   `json:"file,omitempty"` // relative to the repo root
	Line     int      `json:"line,omitempty"`
	// Baselined is set when the baseline file accepts this finding for now.
	Baselined bool   `json:"baselined,omitempty"`
	Reason    string `json:"baseline_reason,omitempty"`
	// InChange is set when File is one of the files the change touches.
	InChange bool `json:"in_change,omitempty"`
}

// Fingerprint identifies a finding across runs. It leaves out the line, so
// an unrelated edit above a known finding does not make it new again.
func (f Finding) Fingerprint() string {
	return f.Check + ":" + f.ID + ":" + f.File
}

// Where is "file:line", "file" or "".
func (f Finding) Where() string {
	switch {
	case f.File != "" && f.Line > 0:
		return fmt.Sprintf("%s:%d", f.File, f.Line)
	default:
		return f.File
	}
}

// SortFindings orders findings by severity (worst first), then place.
func SortFindings(fs []Finding) {
	sort.SliceStable(fs, func(i, j int) bool {
		a, b := fs[i], fs[j]
		if a.Severity != b.Severity {
			return a.Severity > b.Severity
		}
		if a.Check != b.Check {
			return a.Check < b.Check
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.ID < b.ID
	})
}
