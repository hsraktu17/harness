package review

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseSeverity(t *testing.T) {
	for in, want := range map[string]Severity{
		"info": Info, "LOW": Low, " medium ": Medium, "High": High, "critical": Critical,
		"warning": Medium, "error": High,
	} {
		got, err := ParseSeverity(in)
		if err != nil || got != want {
			t.Errorf("ParseSeverity(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := ParseSeverity("severe"); err == nil {
		t.Error("ParseSeverity accepted an unknown name")
	}
	if s := Severity(42).String(); !strings.Contains(s, "42") {
		t.Errorf("out of range severity printed as %q", s)
	}
}

func TestSeverityJSONRoundTrip(t *testing.T) {
	b, err := json.Marshal(Finding{Severity: High})
	if err != nil || !strings.Contains(string(b), `"severity":"high"`) {
		t.Fatalf("marshal: %s, %v", b, err)
	}
	var f Finding
	if err := json.Unmarshal(b, &f); err != nil || f.Severity != High {
		t.Fatalf("unmarshal: %+v, %v", f, err)
	}
	if err := json.Unmarshal([]byte(`{"severity":"nope"}`), &f); err == nil {
		t.Error("unmarshal accepted an unknown severity")
	}
}

func TestFingerprintIgnoresLine(t *testing.T) {
	a := Finding{Check: "gosec", ID: "G204", File: "x.go", Line: 10}
	b := a
	b.Line = 99
	if a.Fingerprint() != b.Fingerprint() {
		t.Error("a moved finding got a new fingerprint")
	}
	if a.Where() != "x.go:10" || (Finding{File: "y"}).Where() != "y" || (Finding{}).Where() != "" {
		t.Error("Where is wrong")
	}
}

func TestSortFindings(t *testing.T) {
	fs := []Finding{{Severity: Low, File: "b"}, {Severity: Critical}, {Severity: Low, File: "a", Line: 2}, {Severity: Low, File: "a", Line: 1}}
	SortFindings(fs)
	if fs[0].Severity != Critical || fs[1].File != "a" || fs[1].Line != 1 || fs[3].File != "b" {
		t.Errorf("bad order: %+v", fs)
	}
}

func TestCapBuffer(t *testing.T) {
	c := &capBuffer{max: 5}
	n, err := c.Write([]byte("hello world"))
	if n != 11 || err != nil {
		t.Fatalf("Write = %d, %v; must report the whole write as taken", n, err)
	}
	_, _ = c.Write([]byte("more"))
	if s := c.String(); !strings.HasPrefix(s, "hello") || !strings.Contains(s, "10 more bytes") {
		t.Errorf("String = %q", s)
	}
}

func TestRunMissingToolSkips(t *testing.T) {
	out := run(context.Background(), &Env{Repo: t.TempDir()}, "sb-review-no-such-tool")
	if out.Err == nil {
		t.Fatal("no error for a missing tool")
	}
	if r := broke("x", out.Err); r.Status != Skip {
		t.Errorf("missing tool gave status %s, want skip", r.Status)
	}
}

func TestRunExitCodeAndTimeout(t *testing.T) {
	env := &Env{Repo: t.TempDir()}
	if out := run(context.Background(), env, "sh", "-c", "echo hi; echo oops >&2; exit 3"); out.Code != 3 || out.Err != nil || !strings.Contains(out.Combined(), "oops") {
		t.Errorf("got %+v", out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if out := run(ctx, env, "sleep", "5"); out.Err == nil {
		t.Error("a command past its deadline reported no error")
	}
}

func TestTail(t *testing.T) {
	if got := tail("a\nb\nc\nd\n", 2); got != "[... 2 earlier lines]\nc\nd" {
		t.Errorf("tail = %q", got)
	}
	if got := tail("a", 3); got != "a" {
		t.Errorf("tail = %q", got)
	}
}

const sampleTestJSON = `{"Action":"run","Package":"p","Test":"TestOK"}
{"Action":"pass","Package":"p","Test":"TestOK"}
{"Action":"run","Package":"p","Test":"TestProbe"}
{"Action":"output","Package":"p","Test":"TestProbe/sub","Output":"    x_test.go:9: FINDING {\"id\":\"esc\",\"severity\":\"critical\",\"title\":\"escape\",\"detail\":\"d\",\"probe\":\"TestProbe/sub\"}\n"}
{"Action":"output","Package":"p","Test":"TestProbe/sub","Output":"    x_test.go:9: FINDING {\"id\":\"esc\",\"severity\":\"critical\",\"title\":\"escape\",\"detail\":\"d\",\"probe\":\"TestProbe/sub\"}\n"}
{"Action":"fail","Package":"p","Test":"TestProbe/sub"}
{"Action":"fail","Package":"p","Test":"TestProbe"}
{"Action":"output","Package":"p","Test":"TestBroken","Output":"panic: boom\n"}
{"Action":"fail","Package":"p","Test":"TestBroken"}
{"Action":"fail","Package":"p"}
not json: compile error in q
{"Action":"fail","Package":"q"}
`

func TestParseTestJSON(t *testing.T) {
	tr := parseTestJSON(sampleTestJSON)
	if tr.Passed != 1 {
		t.Errorf("passed = %d", tr.Passed)
	}
	if len(tr.Findings) != 1 || tr.Findings[0].ID != "esc" || tr.Findings[0].Severity != Critical {
		t.Fatalf("findings = %+v (duplicates must collapse)", tr.Findings)
	}
	var names []string
	for _, f := range tr.Failed {
		names = append(names, f.Package+"."+f.Test)
	}
	got := strings.Join(names, ",")
	if got != "p.TestProbe/sub,p.TestProbe,p.TestBroken,q." {
		t.Errorf("failed = %s", got)
	}
	if !strings.Contains(tr.Failed[3].Output, "compile error") {
		t.Errorf("package failure lost its output: %q", tr.Failed[3].Output)
	}
	fs := testFailureFindings(tr, High, "unit test")
	if len(fs) != 4 || !strings.Contains(fs[3].Title, "build error") {
		t.Errorf("findings = %+v", fs)
	}
}

func TestParseFindingLine(t *testing.T) {
	if _, ok := parseFindingLine("FINDING {not json"); ok {
		t.Error("accepted bad JSON")
	}
	if _, ok := parseFindingLine("nothing here"); ok {
		t.Error("accepted a plain line")
	}
	f, ok := parseFindingLine(`FINDING {"id":"x","severity":"weird","title":"t"}`)
	if !ok || f.Severity != High {
		t.Errorf("unknown probe severity should count as high: %+v", f)
	}
}

func TestParseStaticcheck(t *testing.T) {
	out := `{"code":"SA4006","severity":"error","location":{"file":"/r/a.go","line":3},"message":"unused value"}
garbage
{"code":"compile","location":{"file":"/r/b.go","line":1},"message":"does not build"}`
	fs := parseStaticcheck(out, "/r")
	if len(fs) != 2 || fs[0].File != "a.go" || fs[0].Severity != Medium || fs[1].Severity != High {
		t.Errorf("findings = %+v", fs)
	}
}

func TestParseGosec(t *testing.T) {
	out := `[gosec] noise
{"Issues":[{"severity":"HIGH","confidence":"LOW","rule_id":"G204","details":"subprocess","file":"/r/x.go","line":"12-14","code":"exec.Command(x)","cwe":{"id":"78"}},
{"severity":"MEDIUM","confidence":"HIGH","rule_id":"G304","details":"file inclusion","file":"/r/y.go","line":"3"}]}`
	fs, err := parseGosec(out, "/r")
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 2 || fs[0].Severity != Medium || fs[0].Line != 12 || !strings.Contains(fs[0].Title, "CWE-78") || fs[1].File != "y.go" {
		t.Errorf("findings = %+v", fs)
	}
	if _, err := parseGosec("not json", "/r"); err == nil {
		t.Error("bad output gave no error")
	}
}

func TestParseGovulncheck(t *testing.T) {
	out := `{"config":{"scanner_name":"govulncheck"}}
{"osv":{"id":"GO-2024-0001","summary":"bad parser"}}
{"osv":{"id":"GO-2024-0002","summary":"other"}}
{"finding":{"osv":"GO-2024-0001","fixed_version":"v1.2.3","trace":[{"module":"example.com/m"}]}}
{"finding":{"osv":"GO-2024-0001","fixed_version":"v1.2.3","trace":[{"module":"example.com/m","function":"Parse"},{"module":"me","function":"main","position":{"filename":"/r/main.go","line":7}}]}}
{"finding":{"osv":"GO-2024-0002","trace":[{"module":"example.com/n"}]}}`
	fs, err := parseGovulncheck(out, "/r")
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 2 {
		t.Fatalf("findings = %+v", fs)
	}
	if fs[0].Severity != High || fs[0].File != "main.go" || !strings.Contains(fs[0].Detail, "v1.2.3") || !strings.Contains(fs[0].Title, "bad parser") {
		t.Errorf("called vuln = %+v", fs[0])
	}
	if fs[1].Severity != Low || !strings.Contains(fs[1].Detail, "no fixed version") {
		t.Errorf("imported-only vuln = %+v", fs[1])
	}
	if _, err := parseGovulncheck("{bad", "/r"); err == nil {
		t.Error("bad output gave no error")
	}
}

// fakeToken builds a credential-shaped string at run time, so this file
// itself never holds one for the secrets check to find.
func fakeToken(parts ...string) string { return strings.Join(parts, "") }

func TestScanSecrets(t *testing.T) {
	src := strings.Join([]string{
		"package x",
		`var aws = "` + fakeToken("AK", "IA", "ABCDEFGHIJKLMNOP") + `"`,
		`var gh = "` + fakeToken("gh", "p_", strings.Repeat("a", 36)) + `"`,
		`var ok = "` + fakeToken("AK", "IA", "ABCDEFGHIJKLMNOP") + `" // ` + allowSecret,
		fakeToken("-----BEGIN ", "OPENSSH PRIVATE KEY-----"),
		`var fine = "sk-not-a-key"`,
	}, "\n")
	fs := scanSecrets("x.go", []byte(src))
	ids := map[string]int{}
	for _, f := range fs {
		ids[f.ID] = f.Line
		if strings.Contains(f.Title+f.Detail, "ABCDEFGHIJKLMNOP") {
			t.Error("a finding repeats the secret")
		}
	}
	if ids["aws-access-key"] != 2 || ids["github-token"] != 3 || ids["private-key"] != 5 || len(fs) != 3 {
		t.Errorf("findings = %+v", fs)
	}
}

func TestParseLLMFindings(t *testing.T) {
	text := "thinking...\n<findings>[]</findings>\nfinal:\n<findings>```json\n" +
		`[{"id":"race","severity":"high","file":"a.go","line":3,"title":"data race","detail":"d"},{"severity":"bogus","title":"t2"},{"id":"x"}]` +
		"\n```</findings>"
	fs, ok := ParseLLMFindings(text)
	if !ok || len(fs) != 2 {
		t.Fatalf("got %+v, %v", fs, ok)
	}
	if fs[0].ID != "llm:race" || fs[0].Severity != High || fs[1].Severity != Medium || fs[1].ID != "llm:llm" {
		t.Errorf("findings = %+v", fs)
	}
	for _, bad := range []string{"no block", "<findings>[", "<findings>{}</findings>"} {
		if _, ok := ParseLLMFindings(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestReadOnlyAgents(t *testing.T) {
	for _, n := range []string{"claude", "codex", "fake"} {
		if _, err := ReadOnly(n); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
	if _, err := ReadOnly("gpt"); err == nil {
		t.Error("unknown reviewer accepted")
	}
	c, _ := ReadOnly("claude")
	if args := strings.Join(c.(interface{ Args(string) []string }).Args("p"), " "); strings.Contains(args, "Bash") || strings.Contains(args, "Write") || strings.Contains(args, "Edit") {
		t.Errorf("the claude reviewer may write: %s", args)
	}
	x, _ := ReadOnly("codex")
	if args := strings.Join(x.(interface{ Args(string) []string }).Args("p"), " "); !strings.Contains(args, "--sandbox read-only") {
		t.Errorf("the codex reviewer is not read-only: %s", args)
	}
}

func TestSelect(t *testing.T) {
	all := Registry(60)
	got, err := Select(all, "fast,probes", "gosec")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range got {
		names = append(names, c.Name())
	}
	want := "build,mod-tidy,gofmt,vet,staticcheck,secrets,tests,probes"
	if strings.Join(names, ",") != want {
		t.Errorf("got %v, want %s", names, want)
	}
	if a, _ := Select(all, "all", ""); len(a) != len(all) {
		t.Error("all did not select every check")
	}
	for _, tc := range [][2]string{{"nope", ""}, {"all", "nope"}, {"build", "build"}} {
		if _, err := Select(all, tc[0], tc[1]); err == nil {
			t.Errorf("Select(%q, %q) gave no error", tc[0], tc[1])
		}
	}
	for p, names := range Profiles {
		for _, n := range names {
			if _, err := Select(all, n, ""); err != nil {
				t.Errorf("profile %s names unknown check %s", p, n)
			}
		}
	}
	seen := map[string]bool{}
	for _, c := range all {
		if seen[c.Name()] || c.Describe() == "" {
			t.Errorf("check %q is duplicated or undescribed", c.Name())
		}
		seen[c.Name()] = true
	}
}

func TestCoverageParsing(t *testing.T) {
	out := "a.go:1:\tF\t100.0%\nb.go:2:\tG\t0.0%\nc.go:3:\tH\t50.0%\ntotal:\t(statements)\t42.5%\n"
	if v, ok := parseTotalCoverage(out); !ok || v != 42.5 {
		t.Errorf("total = %v, %v", v, ok)
	}
	if _, ok := parseTotalCoverage("nothing"); ok {
		t.Error("found a total in nothing")
	}
	low := lowestCovered(out, 2)
	if !strings.Contains(low, "G 0.0%") || !strings.Contains(low, "H 50.0%") || strings.Contains(low, "F 100") {
		t.Errorf("lowest = %q", low)
	}
}

func TestFindFuzzTargets(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc FuzzOne(f *testing.F) {}\nfunc FuzzTwo(f *testing.F) {}\n")
	write(t, root, "b/b_test.go", "//go:build e2e\n\npackage b\n\nfunc FuzzTagged(f *testing.F) {}\n")
	write(t, root, "c/testdata/x_test.go", "package c\n\nfunc FuzzData(f *testing.F) {}\n")
	write(t, root, "d/d.go", "package d\n\nfunc FuzzNotATest(f *testing.F) {}\n")
	ts, err := findFuzzTargets(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 2 || ts[0].name != "FuzzOne" || ts[0].dir != "a" || ts[1].file != "a/a_test.go" {
		t.Errorf("targets = %+v", ts)
	}
}

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestBaseline(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "b.json")
	if b, err := LoadBaseline(path); err != nil || len(b.Entries) != 0 {
		t.Fatalf("missing file: %+v, %v", b, err)
	}
	rep := &Report{Findings: []Finding{
		{Check: "probes", ID: "esc", Severity: Critical, Title: "escape"},
		{Check: "probes", ID: "esc", Severity: Critical, Title: "escape again"},
		{Check: "gosec", ID: "G204", File: "x.go", Severity: Medium},
		{Check: "fuzz", ID: "check-skipped", Severity: High},
	}}
	nb := NewBaseline(rep, &Baseline{Entries: []BaselineEntry{{Fingerprint: "probes:esc:", Reason: "tracked in #3"}}}, High, "default")
	if len(nb.Entries) != 1 || nb.Entries[0].Reason != "tracked in #3" {
		t.Fatalf("new baseline = %+v", nb.Entries)
	}
	if err := nb.Write(path); err != nil {
		t.Fatal(err)
	}
	b, err := LoadBaseline(path)
	if err != nil {
		t.Fatal(err)
	}
	same := Finding{Check: "probes", ID: "esc", Severity: Critical}
	b.Apply(&same)
	if !same.Baselined || same.Reason != "tracked in #3" {
		t.Errorf("known finding not accepted: %+v", same)
	}
	other := Finding{Check: "probes", ID: "new", Severity: Low}
	b.Apply(&other)
	if other.Baselined {
		t.Error("a new finding was accepted")
	}
	if len(b.Stale()) != 0 {
		t.Error("a used entry is stale")
	}
	b2, _ := LoadBaseline(path)
	if len(b2.Stale()) != 1 {
		t.Error("an unused entry is not stale")
	}
	worse := &Baseline{Entries: []BaselineEntry{{Fingerprint: "x:y:", Severity: Low, Reason: "r"}}}
	f := Finding{Check: "x", ID: "y", Severity: High}
	worse.Apply(&f)
	if f.Baselined {
		t.Error("a finding that got worse was accepted")
	}
	var nilB *Baseline
	nilB.Apply(&f)
	if nilB.Stale() != nil {
		t.Error("nil baseline has stale entries")
	}

	if err := os.WriteFile(path, []byte(`{"findings":[{"fingerprint":"a","reason":" "}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBaseline(path); err == nil {
		t.Error("an entry without a reason was accepted")
	}
	if err := os.WriteFile(path, []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBaseline(path); err == nil {
		t.Error("bad JSON was accepted")
	}
}

// stub is a Check that returns a fixed result.
type stub struct {
	name string
	res  Result
}

func (s stub) Name() string                         { return s.name }
func (s stub) Describe() string                     { return "stub" }
func (s stub) Run(context.Context, *Env) Result     { return s.res }
func gitT(t *testing.T, dir string, args ...string) { t.Helper(); mustRun(t, dir, "git", args...) }

func mustRun(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

// newRepo makes a git repo with one Go file committed, then a second
// commit that changes changed.go.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitT(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "go.mod", "module example.com/x\n\ngo 1.22\n")
	write(t, dir, "ok.go", "package x\n\nfunc OK() int { return 1 }\n")
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "-m", "one")
	write(t, dir, "changed.go", "package x\n\nfunc  Bad() int {return 2}\n") // not gofmt-ed
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "-m", "two")
	return dir
}

func TestPipeline(t *testing.T) {
	repo := newRepo(t)
	var seen []string
	p := &Pipeline{
		Checks: []Check{
			Gofmt(),
			stub{"skips", Result{Status: Skip, Note: "no tool"}},
			stub{"breaks", Result{Status: Error, Note: "crashed"}},
			stub{"finds", Result{Status: Fail, Findings: []Finding{{ID: "k", Severity: Critical, Title: "known"}, {ID: "low", Severity: Low, Title: "minor"}}}},
		},
		Baseline: &Baseline{Entries: []BaselineEntry{{Fingerprint: "finds:k:", Severity: Critical, Reason: "accepted"}}},
		FailOn:   High,
		Strict:   true,
		Progress: func(r Result) { seen = append(seen, r.Check) },
	}
	rep, err := p.Run(context.Background(), &Env{Repo: filepath.Join(repo, "."), Base: "HEAD~1"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(seen, ",") != "gofmt,skips,breaks,finds" {
		t.Errorf("progress = %v", seen)
	}
	if len(rep.Changed) != 1 || rep.Changed[0] != "changed.go" {
		t.Errorf("changed = %v", rep.Changed)
	}
	var gofmtF *Finding
	for i := range rep.Findings {
		if rep.Findings[i].Check == "gofmt" {
			gofmtF = &rep.Findings[i]
		}
	}
	if gofmtF == nil || gofmtF.File != "changed.go" || !gofmtF.InChange {
		t.Errorf("gofmt finding = %+v", gofmtF)
	}
	blocking := rep.Blocking()
	if len(blocking) != 2 { // the skipped check (strict) and the broken one
		t.Errorf("blocking = %+v", blocking)
	}
	open, base := rep.Counts()
	if base[Critical] != 1 || open[High] != 2 || open[Low] != 2 {
		t.Errorf("counts open=%v base=%v", open, base)
	}

	var md, js, sum bytes.Buffer
	rep.WriteMarkdown(&md)
	if err := rep.WriteJSON(&js); err != nil {
		t.Fatal(err)
	}
	rep.WriteSummary(&sum)
	for _, want := range []string{"# sb review: FAIL", "changes since `HEAD~1` (1 files)", "Known findings (baseline) (1)", "Accepted for now: accepted", "(in this change)", "| skips | FAIL |"} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("markdown lacks %q:\n%s", want, md.String())
		}
	}
	var back Report
	if err := json.Unmarshal(js.Bytes(), &back); err != nil || len(back.Findings) != len(rep.Findings) {
		t.Errorf("JSON round trip: %v", err)
	}
	if !strings.Contains(sum.String(), "verdict: FAIL (2 new at high or worse)") {
		t.Errorf("summary = %s", sum.String())
	}

	p.Checks, p.Strict = []Check{stub{"clean", Result{}}}, false
	rep, err = p.Run(context.Background(), &Env{Repo: repo})
	if err != nil || len(rep.Blocking()) != 0 {
		t.Fatalf("clean run: %v, %+v", err, rep.Blocking())
	}
	md.Reset()
	rep.WriteMarkdown(&md)
	sum.Reset()
	rep.WriteSummary(&sum)
	if !strings.Contains(md.String(), "# sb review: PASS") || !strings.Contains(sum.String(), "verdict: PASS") {
		t.Errorf("clean report:\n%s\n%s", md.String(), sum.String())
	}
}

func TestPipelineErrors(t *testing.T) {
	p := &Pipeline{Checks: []Check{stub{"x", Result{}}}}
	if _, err := p.Run(context.Background(), &Env{Repo: t.TempDir()}); err == nil {
		t.Error("a non-git folder was accepted")
	}
	repo := newRepo(t)
	if _, err := p.Run(context.Background(), &Env{Repo: repo, Base: "no-such-ref"}); err == nil {
		t.Error("an unknown base was accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Run(ctx, &Env{Repo: repo}); err == nil {
		t.Error("a cancelled review reported no error")
	}
}

func TestSecretsCheckOnRepo(t *testing.T) {
	repo := newRepo(t)
	write(t, repo, "leak.txt", "token="+fakeToken("gh", "p_", strings.Repeat("b", 36))+"\n")
	write(t, repo, "untracked.txt", "token="+fakeToken("gh", "p_", strings.Repeat("c", 36))+"\n")
	gitT(t, repo, "add", "leak.txt")
	res := Secrets().Run(context.Background(), &Env{Repo: repo, Env: []string{"PATH=" + os.Getenv("PATH")}})
	var files []string
	for _, f := range res.Findings {
		if f.ID == "github-token" {
			files = append(files, f.File)
		}
	}
	if strings.Join(files, ",") != "leak.txt" {
		t.Errorf("secret findings in %v (untracked files are not part of the repo)", files)
	}
}

func TestGofmtAndSimpleChecks(t *testing.T) {
	repo := newRepo(t)
	env := &Env{Repo: repo}
	if r := Gofmt().Run(context.Background(), env); r.Status != Fail || len(r.Findings) != 1 {
		t.Errorf("gofmt = %+v", r)
	}
	ok := simple{name: "ok", argv: []string{"true"}, sev: High}
	if r := ok.Run(context.Background(), env); r.Status != Pass {
		t.Errorf("true = %+v", r)
	}
	bad := simple{name: "bad", argv: []string{"sh", "-c", "echo broken; exit 1"}, sev: High, title: "t"}
	if r := bad.Run(context.Background(), env); r.Status != Fail || !strings.Contains(r.Findings[0].Detail, "broken") {
		t.Errorf("false = %+v", r)
	}
	missing := simple{name: "m", argv: []string{"sb-review-no-such-tool"}}
	if r := missing.Run(context.Background(), env); r.Status != Skip {
		t.Errorf("missing = %+v", r)
	}
	if r := (taggedSuite{name: "e2e", pkgs: []string{"./e2e/..."}}).Run(context.Background(), env); r.Status != Skip {
		t.Errorf("suite without folder = %+v", r)
	}
	if r := Probes().Run(context.Background(), env); r.Status != Skip {
		t.Errorf("probes without folder = %+v", r)
	}
	if r := Fuzz().Run(context.Background(), env); r.Status != Pass || r.Note == "" {
		t.Errorf("fuzz without targets = %+v", r)
	}
}

func TestLLMReviewerWithFakeAgent(t *testing.T) {
	repo := newRepo(t)
	a, _ := ReadOnly("fake")
	c := LLMReviewer(a, time.Minute)
	if !strings.Contains(c.Describe(), "fake") {
		t.Error("describe does not name the agent")
	}
	r := c.Run(context.Background(), &Env{Repo: repo, Base: "HEAD~1"})
	if r.Status != Fail || len(r.Findings) != 1 || r.Findings[0].ID != "llm:fake-reviewer" {
		t.Errorf("result = %+v", r)
	}
	r = c.Run(context.Background(), &Env{Repo: repo, Base: "HEAD"})
	if r.Status != Pass || r.Note != "no changes to review" {
		t.Errorf("empty change = %+v", r)
	}
	// The throwaway worktree is gone afterwards.
	out, _ := exec.Command("git", "-C", repo, "worktree", "list").Output()
	if n := strings.Count(strings.TrimSpace(string(out)), "\n"); n != 0 {
		t.Errorf("leftover worktrees:\n%s", out)
	}
}

func TestParseTestJSONJoinsSplitLines(t *testing.T) {
	// test2json cuts long lines into several output events.
	line := `    x_test.go:1: FINDING {"id":"long","severity":"medium","title":"t","detail":"` + strings.Repeat("d", 5000) + `"}` + "\n"
	var b strings.Builder
	for i := 0; i < len(line); i += 4096 {
		end := min(i+4096, len(line))
		chunk, _ := json.Marshal(line[i:end])
		b.WriteString(`{"Action":"output","Package":"p","Test":"TestLong","Output":` + string(chunk) + "}\n")
	}
	b.WriteString(`{"Action":"fail","Package":"p","Test":"TestLong"}` + "\n")
	tr := parseTestJSON(b.String())
	if len(tr.Findings) != 1 || tr.Findings[0].ID != "long" {
		t.Fatalf("findings = %+v", tr.Findings)
	}
}

func TestParseGosecDedupes(t *testing.T) {
	out := `{"Issues":[{"severity":"MEDIUM","confidence":"HIGH","rule_id":"G204","details":"x","file":"/r/a.go","line":"3"},{"severity":"MEDIUM","confidence":"HIGH","rule_id":"G204","details":"x","file":"/r/a.go","line":"3"}]}`
	fs, err := parseGosec(out, "/r")
	if err != nil || len(fs) != 1 {
		t.Fatalf("findings = %+v, %v", fs, err)
	}
}
