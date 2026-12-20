package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Report is the outcome of a whole review.
type Report struct {
	Repo     string    `json:"repo"`
	Base     string    `json:"base,omitempty"`
	Head     string    `json:"head,omitempty"`
	At       time.Time `json:"at"`
	Changed  []string  `json:"changed,omitempty"`
	FailOn   Severity  `json:"fail_on"`
	Results  []Result  `json:"results"`
	Findings []Finding `json:"findings"` // all checks, worst first
}

// Pipeline runs checks one after another, so heavy steps (race tests,
// fuzzing) never compete for the same CPUs.
type Pipeline struct {
	Checks   []Check
	Baseline *Baseline
	FailOn   Severity
	// Strict turns a skipped check (missing tool, no network) into a
	// finding, so CI cannot pass by not running something.
	Strict   bool
	Progress func(r Result)
}

// Run reviews env.Repo.
func (p *Pipeline) Run(ctx context.Context, env *Env) (*Report, error) {
	root, err := filepath.Abs(env.Repo)
	if err != nil {
		return nil, err
	}
	env.Repo = root
	if top := run(ctx, env, "git", "rev-parse", "--show-toplevel"); top.Err == nil && top.Code == 0 {
		env.Repo = strings.TrimSpace(top.Stdout)
	} else {
		return nil, fmt.Errorf("%s is not a git repository", root)
	}
	rep := &Report{Repo: env.Repo, Base: env.Base, At: time.Now().UTC(), FailOn: p.FailOn}
	if h := run(ctx, env, "git", "rev-parse", "--short", "HEAD"); h.Code == 0 {
		rep.Head = strings.TrimSpace(h.Stdout)
	}
	if env.Base != "" && env.Changed == nil {
		env.Changed, err = changedFiles(ctx, env)
		if err != nil {
			return nil, err
		}
	}
	rep.Changed = env.Changed
	changed := map[string]bool{}
	for _, f := range env.Changed {
		changed[f] = true
	}

	for _, c := range p.Checks {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		start := time.Now()
		res := c.Run(ctx, env)
		res.Check, res.Duration = c.Name(), time.Since(start)
		if res.Status == Skip && p.Strict {
			res.Findings = append(res.Findings, Finding{Check: c.Name(), ID: "check-skipped", Severity: High,
				Title: "the " + c.Name() + " check did not run", Detail: res.Note})
			res.Status = Fail
		}
		if res.Status == Error {
			res.Findings = append(res.Findings, Finding{Check: c.Name(), ID: "check-error", Severity: High,
				Title: "the " + c.Name() + " check broke", Detail: res.Note})
		}
		for i := range res.Findings {
			f := &res.Findings[i]
			f.Check = c.Name()
			f.InChange = f.File != "" && changed[f.File]
			p.Baseline.Apply(f)
		}
		if p.Progress != nil {
			p.Progress(res)
		}
		rep.Results = append(rep.Results, res)
		rep.Findings = append(rep.Findings, res.Findings...)
	}
	SortFindings(rep.Findings)
	return rep, nil
}

// changedFiles lists files changed between env.Base and HEAD.
func changedFiles(ctx context.Context, env *Env) ([]string, error) {
	out := run(ctx, env, "git", "diff", "--name-only", "--no-renames", env.Base+"...HEAD", "--")
	if out.Err == nil && out.Code != 0 {
		out = run(ctx, env, "git", "diff", "--name-only", "--no-renames", env.Base, "HEAD", "--")
	}
	if out.Err != nil {
		return nil, out.Err
	}
	if out.Code != 0 {
		return nil, fmt.Errorf("cannot diff against %s: %s", env.Base, strings.TrimSpace(out.Stderr))
	}
	files := strings.Fields(out.Stdout)
	if files == nil {
		files = []string{}
	}
	return files, nil
}

// Blocking are the findings at or above FailOn that the baseline does not accept.
func (r *Report) Blocking() []Finding {
	var fs []Finding
	for _, f := range r.Findings {
		if f.Severity >= r.FailOn && !f.Baselined {
			fs = append(fs, f)
		}
	}
	return fs
}

// Counts are findings per severity, baselined ones apart.
func (r *Report) Counts() (open, baselined map[Severity]int) {
	open, baselined = map[Severity]int{}, map[Severity]int{}
	for _, f := range r.Findings {
		if f.Baselined {
			baselined[f.Severity]++
		} else {
			open[f.Severity]++
		}
	}
	return open, baselined
}

// Baseline lists findings that are known and accepted for now, each with a
// reason, so a strict gate can be switched on before every old issue is
// fixed. A new finding still fails the review.
type Baseline struct {
	Entries []BaselineEntry `json:"findings"`
	index   map[string]*BaselineEntry
}

// BaselineEntry accepts one finding by fingerprint.
type BaselineEntry struct {
	Fingerprint string   `json:"fingerprint"`
	Severity    Severity `json:"severity"`
	Title       string   `json:"title"`
	Reason      string   `json:"reason"`
	used        bool
}

// DefaultBaselinePath is where sb review looks for the baseline.
const DefaultBaselinePath = ".review/baseline.json"

// LoadBaseline reads a baseline file; a missing file is an empty baseline.
func LoadBaseline(path string) (*Baseline, error) {
	b := &Baseline{}
	data, err := os.ReadFile(path) // #nosec G304 -- the user names this file
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, b); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i, e := range b.Entries {
		if strings.TrimSpace(e.Reason) == "" {
			return nil, fmt.Errorf("%s: entry %d (%s) needs a reason", path, i, e.Fingerprint)
		}
	}
	return b, nil
}

// Apply marks f as baselined when the baseline accepts it. A finding that
// got worse than the baseline recorded is not accepted.
func (b *Baseline) Apply(f *Finding) {
	if b == nil {
		return
	}
	if b.index == nil {
		b.index = map[string]*BaselineEntry{}
		for i := range b.Entries {
			b.index[b.Entries[i].Fingerprint] = &b.Entries[i]
		}
	}
	if e, ok := b.index[f.Fingerprint()]; ok && f.Severity <= e.Severity {
		f.Baselined, f.Reason = true, e.Reason
		e.used = true
	}
}

// Stale lists entries no finding matched: fixed issues to drop from the file.
func (b *Baseline) Stale() []BaselineEntry {
	if b == nil {
		return nil
	}
	var out []BaselineEntry
	for _, e := range b.Entries {
		if !e.used {
			out = append(out, e)
		}
	}
	return out
}

// NewBaseline accepts every finding in rep at or above min, keeping reasons
// already in old.
func NewBaseline(rep *Report, old *Baseline, min Severity, reason string) *Baseline {
	reasons := map[string]string{}
	if old != nil {
		for _, e := range old.Entries {
			reasons[e.Fingerprint] = e.Reason
		}
	}
	seen := map[string]bool{}
	nb := &Baseline{}
	for _, f := range rep.Findings {
		fp := f.Fingerprint()
		if f.Severity < min || seen[fp] || f.ID == "check-skipped" || f.ID == "check-error" {
			continue
		}
		seen[fp] = true
		r := reasons[fp]
		if r == "" {
			r = reason
		}
		nb.Entries = append(nb.Entries, BaselineEntry{Fingerprint: fp, Severity: f.Severity, Title: f.Title, Reason: r})
	}
	sort.Slice(nb.Entries, func(i, j int) bool {
		if nb.Entries[i].Severity != nb.Entries[j].Severity {
			return nb.Entries[i].Severity > nb.Entries[j].Severity
		}
		return nb.Entries[i].Fingerprint < nb.Entries[j].Fingerprint
	})
	return nb
}

// Write saves the baseline as indented JSON.
func (b *Baseline) Write(path string) error {
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}
