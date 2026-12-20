package review

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// simple runs a command and turns a non-zero exit into one finding.
type simple struct {
	name, desc string
	sev        Severity
	title      string
	argv       []string
}

func (c simple) Name() string     { return c.name }
func (c simple) Describe() string { return c.desc }

func (c simple) Run(ctx context.Context, env *Env) Result {
	r := Result{Check: c.name}
	out := run(ctx, env, c.argv[0], c.argv[1:]...)
	if out.Err != nil {
		return broke(c.name, out.Err)
	}
	if out.Code != 0 {
		r.Findings = append(r.Findings, Finding{
			ID: c.name, Severity: c.sev, Title: c.title,
			Detail: "$ " + strings.Join(c.argv, " ") + "\n" + tail(out.Combined(), 60),
		})
	}
	return finish(r)
}

// Build compiles every package, test files and tagged suites included.
func Build() Check {
	return simple{
		name: "build", desc: "the module compiles, including tests and tagged suites",
		sev: Critical, title: "the code does not build",
		argv: []string{"go", "build", "-tags", "slt e2e pentest", "./..."},
	}
}

// Vet runs go vet with every build tag.
func Vet() Check {
	return simple{
		name: "vet", desc: "go vet finds no suspicious constructs",
		sev: High, title: "go vet reports problems",
		argv: []string{"go", "vet", "-tags", "slt e2e pentest", "./..."},
	}
}

// ModTidy fails when go.mod or go.sum would change under go mod tidy.
func ModTidy() Check { return modTidy{} }

type modTidy struct{}

func (modTidy) Name() string     { return "mod-tidy" }
func (modTidy) Describe() string { return "go.mod and go.sum are tidy and verified" }
func (modTidy) Run(ctx context.Context, env *Env) Result {
	r := Result{Check: "mod-tidy"}
	if out := run(ctx, env, "go", "mod", "verify"); out.Err != nil {
		return broke(r.Check, out.Err)
	} else if out.Code != 0 {
		r.Findings = append(r.Findings, Finding{ID: "mod-verify", Severity: High,
			Title: "go mod verify failed: a downloaded module does not match go.sum", Detail: tail(out.Combined(), 30)})
	}
	if out := run(ctx, env, "go", "mod", "tidy", "-diff"); out.Err != nil {
		return broke(r.Check, out.Err)
	} else if out.Code != 0 {
		r.Findings = append(r.Findings, Finding{ID: "mod-tidy", Severity: Medium, File: "go.mod",
			Title: "go.mod or go.sum is not tidy", Detail: tail(out.Combined(), 40)})
	}
	return finish(r)
}

// Gofmt lists files gofmt would change.
func Gofmt() Check { return gofmtCheck{} }

type gofmtCheck struct{}

func (gofmtCheck) Name() string     { return "gofmt" }
func (gofmtCheck) Describe() string { return "every Go file is gofmt-formatted" }
func (gofmtCheck) Run(ctx context.Context, env *Env) Result {
	r := Result{Check: "gofmt"}
	out := run(ctx, env, "gofmt", "-l", ".")
	if out.Err != nil {
		return broke(r.Check, out.Err)
	}
	for _, f := range strings.Fields(out.Stdout) {
		r.Findings = append(r.Findings, Finding{ID: "gofmt", Severity: Low, File: filepath.ToSlash(f),
			Title: "file is not gofmt-formatted", Detail: "run: gofmt -w " + f})
	}
	if out.Code != 0 && len(r.Findings) == 0 {
		r.Findings = append(r.Findings, Finding{ID: "gofmt-error", Severity: High,
			Title: "gofmt could not parse the code", Detail: tail(out.Stderr, 30)})
	}
	return finish(r)
}

// Lint runs golangci-lint with the repo's own config.
func Lint() Check {
	return simple{
		name: "lint", desc: "golangci-lint (the repo's .golangci.yml) is clean",
		sev: Medium, title: "golangci-lint reports issues",
		argv: []string{"golangci-lint", "run", "--build-tags", "slt,e2e,pentest", "./..."},
	}
}

// Tests runs the unit tests with the race detector and checks coverage.
func Tests(minCoverage float64) Check { return testsCheck{min: minCoverage} }

type testsCheck struct{ min float64 }

func (testsCheck) Name() string { return "tests" }
func (t testsCheck) Describe() string {
	return fmt.Sprintf("unit tests pass under the race detector, total coverage at least %.0f%%", t.min)
}

func (t testsCheck) Run(ctx context.Context, env *Env) Result {
	r := Result{Check: "tests"}
	prof := filepath.Join(os.TempDir(), fmt.Sprintf("sb-review-cover-%d.out", time.Now().UnixNano()))
	defer func() { _ = os.Remove(prof) }()
	out := run(ctx, env, "go", "test", "-race", "-count=1", "-json", "-covermode=atomic", "-coverprofile="+prof, "./...")
	if out.Err != nil {
		return broke(r.Check, out.Err)
	}
	tr := parseTestJSON(out.Stdout + "\n" + out.Stderr)
	r.Findings = append(r.Findings, testFailureFindings(tr, High, "unit test")...)
	if out.Code != 0 && len(tr.Failed) == 0 {
		r.Findings = append(r.Findings, Finding{ID: "tests-error", Severity: High,
			Title: "go test failed outside any test", Detail: tail(out.Combined(), 40)})
	}
	if races := strings.Count(out.Stdout, "WARNING: DATA RACE"); races > 0 {
		r.Findings = append(r.Findings, Finding{ID: "data-race", Severity: High,
			Title: fmt.Sprintf("the race detector found %d data race(s)", races)})
	}
	if out.Code == 0 && t.min > 0 {
		cov := run(ctx, env, "go", "tool", "cover", "-func="+prof)
		if total, ok := parseTotalCoverage(cov.Stdout); ok && total < t.min {
			r.Findings = append(r.Findings, Finding{ID: "coverage", Severity: Medium,
				Title:  fmt.Sprintf("total test coverage is %.1f%%, below the %.0f%% floor", total, t.min),
				Detail: lowestCovered(cov.Stdout, 10)})
		}
	}
	return finish(r)
}

// parseTotalCoverage reads the "total:" line of go tool cover -func.
func parseTotalCoverage(s string) (float64, bool) {
	for _, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(line, "total:") {
			f := strings.Fields(line)
			v, err := strconv.ParseFloat(strings.TrimSuffix(f[len(f)-1], "%"), 64)
			return v, err == nil
		}
	}
	return 0, false
}

// lowestCovered lists the n functions with the least coverage.
func lowestCovered(s string, n int) string {
	type fn struct {
		line string
		pct  float64
	}
	var fns []fn
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || strings.HasPrefix(line, "total:") {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSuffix(f[len(f)-1], "%"), 64)
		if err == nil {
			fns = append(fns, fn{line, v})
		}
	}
	for i := 1; i < len(fns); i++ { // insertion sort: lists are short
		for j := i; j > 0 && fns[j].pct < fns[j-1].pct; j-- {
			fns[j], fns[j-1] = fns[j-1], fns[j]
		}
	}
	var b strings.Builder
	b.WriteString("least covered functions:\n")
	for i := 0; i < len(fns) && i < n; i++ {
		b.WriteString(strings.Join(strings.Fields(fns[i].line), " ") + "\n")
	}
	return strings.TrimSpace(b.String())
}

// TaggedSuite runs `go test -tags tag` on pkgs and reports each failed test.
func TaggedSuite(name, desc, tag, kind string, sev Severity, pkgs ...string) Check {
	return taggedSuite{name: name, desc: desc, tag: tag, kind: kind, sev: sev, pkgs: pkgs}
}

type taggedSuite struct {
	name, desc, tag, kind string
	sev                   Severity
	pkgs                  []string
}

func (s taggedSuite) Name() string     { return s.name }
func (s taggedSuite) Describe() string { return s.desc }
func (s taggedSuite) Run(ctx context.Context, env *Env) Result {
	r := Result{Check: s.name}
	for _, p := range s.pkgs {
		dir := strings.TrimSuffix(strings.TrimPrefix(p, "./"), "/...")
		if _, err := os.Stat(filepath.Join(env.Repo, dir)); err != nil {
			return skipped(s.name, "no "+dir+" folder in this repo")
		}
	}
	args := append([]string{"test", "-tags", s.tag, "-race", "-count=1", "-json"}, s.pkgs...)
	out := run(ctx, env, "go", args...)
	if out.Err != nil {
		return broke(s.name, out.Err)
	}
	tr := parseTestJSON(out.Stdout + "\n" + out.Stderr)
	r.Findings = append(r.Findings, testFailureFindings(tr, s.sev, s.kind)...)
	if out.Code != 0 && len(tr.Failed) == 0 {
		r.Findings = append(r.Findings, Finding{ID: s.name + "-error", Severity: s.sev,
			Title: s.kind + " run failed outside any test", Detail: tail(out.Combined(), 40)})
	}
	return finish(r)
}

// Probes runs the security probes in pentest/. A probe that finds a weakness
// prints a FINDING line; a probe that fails any other way is reported too.
func Probes() Check { return probes{} }

type probes struct{}

func (probes) Name() string { return "probes" }
func (probes) Describe() string {
	return "security probes (pentest/) attack the code's own surfaces: sandbox escape, argument injection, hangs"
}

func (probes) Run(ctx context.Context, env *Env) Result {
	r := Result{Check: "probes"}
	if _, err := os.Stat(filepath.Join(env.Repo, "pentest")); err != nil {
		return skipped(r.Check, "no pentest folder in this repo")
	}
	out := run(ctx, env, "go", "test", "-tags", "pentest", "-count=1", "-json", "./pentest/...")
	if out.Err != nil {
		return broke(r.Check, out.Err)
	}
	tr := parseTestJSON(out.Stdout + "\n" + out.Stderr)
	r.Findings = append(r.Findings, tr.Findings...)
	// A failed probe without a FINDING line means the probe itself broke.
	for _, f := range tr.Failed {
		if f.Test == "" || strings.Contains(f.Output, findingPrefix+"{") {
			continue
		}
		if isParentOfReported(f, tr.Failed) {
			continue
		}
		r.Findings = append(r.Findings, Finding{ID: "probe-broken:" + f.Test, Severity: Medium,
			Title: "security probe failed without a finding: " + f.Test, Detail: tail(f.Output, 30)})
	}
	if out.Code != 0 && len(tr.Failed) == 0 {
		r.Findings = append(r.Findings, Finding{ID: "probes-error", Severity: High,
			Title: "the security probes did not build or run", Detail: tail(out.Combined(), 40)})
	}
	return finish(r)
}

// isParentOfReported says whether f is a parent test whose failure only
// comes from a subtest that already reported a finding.
func isParentOfReported(f failedTest, all []failedTest) bool {
	for _, g := range all {
		if g.Package == f.Package && strings.HasPrefix(g.Test, f.Test+"/") {
			return true
		}
	}
	return false
}

// Fuzz runs every Fuzz target for env.FuzzTime.
func Fuzz() Check { return fuzzCheck{} }

type fuzzCheck struct{}

func (fuzzCheck) Name() string     { return "fuzz" }
func (fuzzCheck) Describe() string { return "every Fuzz target runs for a while without crashing" }

var fuzzFunc = regexp.MustCompile(`(?m)^func (Fuzz\w+)\(\w+ \*testing\.F\)`)

func (fuzzCheck) Run(ctx context.Context, env *Env) Result {
	r := Result{Check: "fuzz"}
	targets, err := findFuzzTargets(env.Repo)
	if err != nil {
		return broke(r.Check, err)
	}
	if len(targets) == 0 {
		r.Note = "the repo has no fuzz targets"
		return finish(r)
	}
	ft := env.FuzzTime
	if ft <= 0 {
		ft = 10 * time.Second
	}
	for _, t := range targets {
		out := run(ctx, env, "go", "test", "-run=^$", "-fuzz=^"+t.name+"$", "-fuzztime="+ft.String(), "./"+t.dir)
		if out.Err != nil {
			return broke(r.Check, out.Err)
		}
		if out.Code != 0 {
			r.Findings = append(r.Findings, Finding{ID: "fuzz:" + t.name, Severity: High, File: t.file,
				Title:  "fuzzing " + t.name + " found a crashing input",
				Detail: "the failing input is saved under " + t.dir + "/testdata/fuzz/" + t.name + "\n" + tail(out.Combined(), 40)})
		}
	}
	return finish(r)
}

type fuzzTarget struct{ name, dir, file string }

func findFuzzTargets(root string) ([]fuzzTarget, error) {
	var ts []fuzzTarget
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == ".git" || n == "vendor" || n == "testdata" || (strings.HasPrefix(n, ".") && p != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, "_test.go") || !d.Type().IsRegular() {
			return nil // symlinks are not followed out of the repo
		}
		b, err := os.ReadFile(p) // #nosec G304 G122 -- a regular file inside the repo under review
		if err != nil {
			return err
		}
		if hasBuildTag(b) {
			return nil // tagged suites are not fuzzed by default
		}
		rel, _ := filepath.Rel(root, p)
		for _, m := range fuzzFunc.FindAllSubmatch(b, -1) {
			ts = append(ts, fuzzTarget{name: string(m[1]), dir: filepath.ToSlash(filepath.Dir(rel)), file: filepath.ToSlash(rel)})
		}
		return nil
	})
	return ts, err
}

func hasBuildTag(src []byte) bool {
	sc := bufio.NewScanner(strings.NewReader(string(src)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "//go:build") {
			return true
		}
		if strings.HasPrefix(line, "package ") {
			return false
		}
	}
	return false
}
