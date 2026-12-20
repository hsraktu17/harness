package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hsraktu17/harness/internal/review"
)

func cmdReview(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("review", flag.ExitOnError)
	repo := fs.String("repo", ".", "path to the git repo to review")
	base := fs.String("base", "", "review the change since this ref (e.g. origin/main); empty reviews everything")
	checks := fs.String("checks", "all", "comma list of checks and profiles (fast, security, ci, all)")
	skip := fs.String("skip", "", "comma list of checks to leave out")
	llm := fs.String("llm", "none", "add a strict LLM reviewer, read-only: none, claude, codex or fake")
	llmTimeout := fs.Duration("llm-timeout", 15*time.Minute, "stop the LLM reviewer after this long")
	failOn := fs.String("fail-on", "high", "exit 1 when a new finding is at this severity or worse")
	strict := fs.Bool("strict", false, "treat a check that could not run (missing tool, no network) as a high finding")
	minCov := fs.Float64("min-coverage", 60, "coverage floor for the tests check, in percent (0 turns it off)")
	fuzzTime := fs.Duration("fuzztime", 10*time.Second, "how long each fuzz target runs")
	baselinePath := fs.String("baseline", review.DefaultBaselinePath, "file of known findings that do not fail the review")
	updateBaseline := fs.Bool("update-baseline", false, "write every current finding at --fail-on or worse into the baseline file")
	out := fs.String("out", "", "write the Markdown report here")
	jsonOut := fs.String("json", "", "write the JSON report here")
	list := fs.Bool("list", false, "list the checks and exit")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), "Usage: sb review [flags]\n\nRuns a strict review of a Go repo and writes a findings report.\n\n")
		fs.PrintDefaults()
	}
	_ = fs.Parse(args) // ExitOnError: Parse exits on a bad flag
	if fs.NArg() != 0 {
		return fmt.Errorf("review takes no arguments; got %q", strings.Join(fs.Args(), " "))
	}

	sev, err := review.ParseSeverity(*failOn)
	if err != nil {
		return err
	}
	all := review.Registry(*minCov)
	if *llm != "none" && *llm != "" {
		a, err := review.ReadOnly(*llm)
		if err != nil {
			return err
		}
		all = append(all, review.LLMReviewer(a, *llmTimeout))
	}
	if *list {
		for _, c := range all {
			fmt.Printf("%-12s %s\n", c.Name(), c.Describe())
		}
		return nil
	}
	want := *checks
	if *llm != "none" && *llm != "" && want != "all" && !strings.Contains(want, "llm-review") {
		want += ",llm-review" // asking for a reviewer means running it
	}
	selected, err := review.Select(all, want, *skip)
	if err != nil {
		return err
	}

	root, err := filepath.Abs(*repo)
	if err != nil {
		return err
	}
	bpath := *baselinePath
	if !filepath.IsAbs(bpath) {
		bpath = filepath.Join(root, bpath)
	}
	baseline, err := review.LoadBaseline(bpath)
	if err != nil {
		return err
	}

	p := &review.Pipeline{
		Checks: selected, Baseline: baseline, FailOn: sev, Strict: *strict,
		Progress: func(r review.Result) {
			note := ""
			if r.Note != "" {
				note = "  (" + firstLineOf(r.Note) + ")"
			}
			fmt.Fprintf(os.Stderr, "  %-12s %-5s %2d findings  %s%s\n", r.Check, r.Status, len(r.Findings), r.Duration.Round(100*time.Millisecond), note)
		},
	}
	fmt.Fprintf(os.Stderr, "sb review: %d checks\n", len(selected))
	rep, err := p.Run(ctx, &review.Env{Repo: root, Base: *base, FuzzTime: *fuzzTime})
	if err != nil {
		return err
	}

	if *out != "" {
		if err := writeFile(*out, rep.WriteMarkdown); err != nil {
			return err
		}
	}
	if *jsonOut != "" {
		if err := writeFile(*jsonOut, func(w io.Writer) { _ = rep.WriteJSON(w) }); err != nil {
			return err
		}
	}
	if *out == "" {
		rep.WriteMarkdown(os.Stdout)
	}
	rep.WriteSummary(os.Stderr)
	for _, e := range baseline.Stale() {
		fmt.Fprintf(os.Stderr, "baseline entry no longer found (fixed? drop it): %s\n", e.Fingerprint)
	}

	if *updateBaseline {
		nb := review.NewBaseline(rep, baseline, sev, "known before the review gate was turned on; fix and remove")
		if err := nb.Write(bpath); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "baseline: wrote %d entries to %s\n", len(nb.Entries), bpath)
		return nil
	}
	if n := len(rep.Blocking()); n > 0 {
		return fmt.Errorf("review failed: %d new finding(s) at %s or worse", n, sev)
	}
	return nil
}

func writeFile(path string, write func(io.Writer)) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.Create(path) // #nosec G304 -- the user names the report path
	if err != nil {
		return err
	}
	write(f)
	return f.Close()
}

func firstLineOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
