package review

import (
	"bufio"
	"encoding/json"
	"sort"
	"strings"
)

// testEvent is one line of `go test -json`.
type testEvent struct {
	Action  string `json:"Action"`
	Package string `json:"Package"`
	Test    string `json:"Test"`
	Output  string `json:"Output"`
}

// testRun is what a `go test -json` run reported.
type testRun struct {
	Failed   []failedTest
	Findings []Finding // FINDING lines printed by probes
	Passed   int
}

type failedTest struct {
	Package, Test, Output string
}

// findingPrefix marks a probe's machine-readable finding in test output.
const findingPrefix = "FINDING "

// probeFinding is the JSON a probe prints after "FINDING ".
type probeFinding struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Probe    string `json:"probe"`
	File     string `json:"file"`
	Line     int    `json:"line"`
}

// parseTestJSON reads `go test -json` output. Lines that are not JSON (a
// build error printed before the stream) are kept as package output.
func parseTestJSON(out string) testRun {
	var tr testRun
	type key struct{ pkg, test string }
	logs := map[key]*strings.Builder{}
	seen := map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 16<<20)
	for sc.Scan() {
		var ev testEvent
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil || ev.Action == "" {
			k := key{}
			if logs[k] == nil {
				logs[k] = &strings.Builder{}
			}
			_, _ = logs[k].WriteString(sc.Text() + "\n")
			continue
		}
		k := key{ev.Package, ev.Test}
		switch ev.Action {
		case "output", "build-output":
			if logs[k] == nil {
				logs[k] = &strings.Builder{}
			}
			_, _ = logs[k].WriteString(ev.Output) // strings.Builder never fails
		case "pass":
			if ev.Test != "" {
				tr.Passed++
			}
		case "fail", "build-fail":
			// A package fails when any test in it fails; report the package
			// only when no test in it did, which means it did not build or
			// failed outside a test.
			if ev.Test == "" && pkgHasFailedTest(tr.Failed, ev.Package) {
				continue
			}
			var log string
			if b := logs[k]; b != nil {
				log = b.String()
			}
			if ev.Test == "" && log == "" {
				if b := logs[key{}]; b != nil {
					log = b.String()
				}
			}
			tr.Failed = append(tr.Failed, failedTest{Package: ev.Package, Test: ev.Test, Output: log})
		}
	}
	// test2json splits long lines into several output events, so FINDING
	// lines are read from each test's whole log, in a stable order.
	var ks []key
	for k := range logs {
		ks = append(ks, k)
	}
	sort.Slice(ks, func(i, j int) bool {
		if ks[i].pkg != ks[j].pkg {
			return ks[i].pkg < ks[j].pkg
		}
		return ks[i].test < ks[j].test
	})
	for _, k := range ks {
		for _, line := range strings.Split(logs[k].String(), "\n") {
			f, ok := parseFindingLine(line)
			if !ok {
				continue
			}
			fp := f.ID + "|" + f.Title
			if !seen[fp] {
				seen[fp] = true
				tr.Findings = append(tr.Findings, f)
			}
		}
	}
	return tr
}

func pkgHasFailedTest(fs []failedTest, pkg string) bool {
	for _, f := range fs {
		if f.Package == pkg && f.Test != "" {
			return true
		}
	}
	return false
}

// parseFindingLine reads a probe's FINDING line, which may sit after the
// file:line prefix that t.Errorf adds.
func parseFindingLine(line string) (Finding, bool) {
	i := strings.Index(line, findingPrefix+"{")
	if i < 0 {
		return Finding{}, false
	}
	raw := strings.TrimSpace(line[i+len(findingPrefix):])
	var p probeFinding
	if err := json.Unmarshal([]byte(raw), &p); err != nil || p.ID == "" {
		return Finding{}, false
	}
	sev, err := ParseSeverity(p.Severity)
	if err != nil {
		sev = High // an unknown severity from a probe is treated as serious
	}
	detail := p.Detail
	if p.Probe != "" {
		detail = strings.TrimSpace(detail + "\n(probe: " + p.Probe + ")")
	}
	return Finding{ID: p.ID, Severity: sev, Title: p.Title, Detail: detail, File: p.File, Line: p.Line}, true
}

// testFailureFindings turns failed tests into findings of sev.
func testFailureFindings(tr testRun, sev Severity, kind string) []Finding {
	var fs []Finding
	for _, f := range tr.Failed {
		name := f.Package
		if f.Test != "" {
			name = f.Package + "." + f.Test
		}
		title := kind + " failed: " + name
		if f.Test == "" {
			title = kind + " package failed (build error or crash): " + f.Package
		}
		fs = append(fs, Finding{
			ID:       "failed:" + name,
			Severity: sev,
			Title:    title,
			Detail:   tail(f.Output, 40),
		})
	}
	return fs
}
