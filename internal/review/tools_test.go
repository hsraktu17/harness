package review

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// fakeBin puts an empty folder first on PATH and returns it. Tools written
// there with fakeTool shadow the real ones for this test only.
func fakeBin(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return bin
}

// fakeTool writes a tool that prints stdout and stderr and exits with code.
func fakeTool(t *testing.T, bin, name, stdout, stderr string, code int) {
	t.Helper()
	script := "#!/bin/sh\n" +
		"cat <<'SB_STDOUT'\n" + stdout + "\nSB_STDOUT\n" +
		"cat >&2 <<'SB_STDERR'\n" + stderr + "\nSB_STDERR\n" +
		"exit " + strconv.Itoa(code) + "\n"
	writeExec(t, filepath.Join(bin, name), script)
}

func writeExec(t *testing.T, path, script string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// fakeGo writes a go that answers "go test" from $FAKE_TEST_OUT with exit
// code $FAKE_TEST_CODE, "go tool cover" from $FAKE_COVER_OUT, and the mod
// subcommands with $FAKE_VERIFY_CODE and $FAKE_TIDY_CODE.
func fakeGo(t *testing.T, bin string) {
	t.Helper()
	writeExec(t, filepath.Join(bin, "go"), `#!/bin/sh
case "$1" in
test)
  [ -n "$FAKE_TEST_OUT" ] && cat "$FAKE_TEST_OUT"
  exit "${FAKE_TEST_CODE:-0}" ;;
tool)
  [ -n "$FAKE_COVER_OUT" ] && cat "$FAKE_COVER_OUT"
  exit 0 ;;
mod)
  if [ "$2" = verify ]; then echo "verify says hi" >&2; exit "${FAKE_VERIFY_CODE:-0}"; fi
  if [ "$2" = tidy ]; then echo "+require x v1"; exit "${FAKE_TIDY_CODE:-0}"; fi ;;
vet)
  echo "x.go:3: unreachable code" >&2; exit "${FAKE_VET_CODE:-0}" ;;
esac
exit 0
`)
}

func fileWith(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "out")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func findingIDs(r Result) []string {
	var ids []string
	for _, f := range r.Findings {
		ids = append(ids, f.ID)
	}
	return ids
}

func hasID(r Result, id string) bool {
	for _, f := range r.Findings {
		if f.ID == id {
			return true
		}
	}
	return false
}

func TestStaticcheckRun(t *testing.T) {
	bin := fakeBin(t)
	repo := t.TempDir()
	fakeTool(t, bin, "staticcheck",
		`{"code":"SA4006","location":{"file":"`+filepath.Join(repo, "a.go")+`","line":3},"message":"value never used"}`, "", 1)
	r := Staticcheck().Run(context.Background(), &Env{Repo: repo})
	if r.Status != Fail || len(r.Findings) != 1 || r.Findings[0].File != "a.go" || r.Findings[0].Check != "staticcheck" {
		t.Fatalf("got %+v", r)
	}

	fakeTool(t, bin, "staticcheck", "", "panic: internal error", 2)
	r = Staticcheck().Run(context.Background(), &Env{Repo: repo})
	if r.Status != Error || !strings.Contains(r.Note, "internal error") {
		t.Fatalf("a crash with no findings is an error, not a pass: %+v", r)
	}

	fakeTool(t, bin, "staticcheck", "", "", 0)
	if r := Staticcheck().Run(context.Background(), &Env{Repo: repo}); r.Status != Pass {
		t.Fatalf("got %+v", r)
	}
}

func TestToolChecksSkipWhenMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, c := range []Check{Staticcheck(), Gosec(), Govulncheck(), Lint(), Vet(), ModTidy(), Gofmt(), Tests(60)} {
		r := c.Run(context.Background(), &Env{Repo: t.TempDir()})
		if r.Status != Skip || !strings.Contains(r.Note, ErrToolMissing.Error()) {
			t.Errorf("%s: got %+v, want a skip that says the tool is missing", c.Name(), r)
		}
	}
}

func TestGosecRun(t *testing.T) {
	bin := fakeBin(t)
	repo := t.TempDir()
	fakeTool(t, bin, "gosec",
		`{"Issues":[{"severity":"HIGH","confidence":"HIGH","rule_id":"G204","details":"subprocess launched with variable","file":"`+filepath.Join(repo, "x.go")+`","line":"9"}]}`, "", 1)
	r := Gosec().Run(context.Background(), &Env{Repo: repo})
	if r.Status != Fail || len(r.Findings) != 1 || r.Findings[0].File != "x.go" || r.Findings[0].Line != 9 {
		t.Fatalf("got %+v", r)
	}

	fakeTool(t, bin, "gosec", "this is not json", "", 1)
	r = Gosec().Run(context.Background(), &Env{Repo: repo})
	if r.Status != Error || !strings.Contains(r.Note, "cannot read gosec output") {
		t.Fatalf("unreadable output must not pass: %+v", r)
	}
}

func TestGovulncheckRun(t *testing.T) {
	bin := fakeBin(t)
	repo := t.TempDir()
	fakeTool(t, bin, "govulncheck", "", "govulncheck: fetching vulnerabilities: dial tcp: no route to host", 1)
	r := Govulncheck().Run(context.Background(), &Env{Repo: repo})
	if r.Status != Skip || !strings.Contains(r.Note, "vuln.go.dev") {
		t.Fatalf("offline should be a skip that says why: %+v", r)
	}

	fakeTool(t, bin, "govulncheck", "{broken", "", 0)
	if r := Govulncheck().Run(context.Background(), &Env{Repo: repo}); r.Status != Error {
		t.Fatalf("unreadable output must not pass: %+v", r)
	}

	fakeTool(t, bin, "govulncheck", `{"osv":{"id":"GO-1","summary":"bad"}}
{"finding":{"osv":"GO-1","fixed_version":"v2","trace":[{"module":"m","function":"F"},{"module":"me","function":"main","position":{"filename":"`+filepath.Join(repo, "main.go")+`","line":4}}]}}`, "", 0)
	r = Govulncheck().Run(context.Background(), &Env{Repo: repo})
	if r.Status != Fail || len(r.Findings) != 1 || r.Findings[0].Severity != High {
		t.Fatalf("a called vulnerability should fail at high: %+v", r)
	}
}

func TestSimpleCheckRun(t *testing.T) {
	bin := fakeBin(t)
	fakeGo(t, bin)
	repo := t.TempDir()
	if r := Vet().Run(context.Background(), &Env{Repo: repo}); r.Status != Pass {
		t.Fatalf("got %+v", r)
	}
	r := Vet().Run(context.Background(), &Env{Repo: repo, Env: []string{"FAKE_VET_CODE=1"}})
	if r.Status != Fail || len(r.Findings) != 1 || r.Findings[0].Severity != High {
		t.Fatalf("got %+v", r)
	}
	if d := r.Findings[0].Detail; !strings.HasPrefix(d, "$ go vet") || !strings.Contains(d, "unreachable code") {
		t.Fatalf("the finding should show the command and its output: %q", d)
	}
}

func TestModTidyRun(t *testing.T) {
	bin := fakeBin(t)
	fakeGo(t, bin)
	repo := t.TempDir()
	for _, c := range []struct {
		env  []string
		want []string
	}{
		{nil, nil},
		{[]string{"FAKE_VERIFY_CODE=1"}, []string{"mod-verify"}},
		{[]string{"FAKE_TIDY_CODE=1"}, []string{"mod-tidy"}},
		{[]string{"FAKE_VERIFY_CODE=1", "FAKE_TIDY_CODE=1"}, []string{"mod-verify", "mod-tidy"}},
	} {
		r := ModTidy().Run(context.Background(), &Env{Repo: repo, Env: c.env})
		if got := strings.Join(findingIDs(r), ","); got != strings.Join(c.want, ",") {
			t.Errorf("%v: findings %s, want %v", c.env, got, c.want)
		}
	}
}

const failingTestJSON = `{"Action":"run","Package":"m/p","Test":"TestA"}
{"Action":"output","Package":"m/p","Test":"TestA","Output":"    a_test.go:5: want 2, got 3\n"}
{"Action":"fail","Package":"m/p","Test":"TestA"}
{"Action":"fail","Package":"m/p"}`

func TestTestsCheckReportsFailures(t *testing.T) {
	bin := fakeBin(t)
	fakeGo(t, bin)
	r := Tests(60).Run(context.Background(), &Env{Repo: t.TempDir(), Env: []string{
		"FAKE_TEST_OUT=" + fileWith(t, failingTestJSON), "FAKE_TEST_CODE=1"}})
	if r.Status != Fail || !hasID(r, "failed:m/p.TestA") {
		t.Fatalf("got %v", findingIDs(r))
	}
	if hasID(r, "coverage") {
		t.Fatal("coverage is not judged when the tests fail")
	}
}

func TestTestsCheckBuildErrorOutsideTests(t *testing.T) {
	bin := fakeBin(t)
	fakeGo(t, bin)
	r := Tests(60).Run(context.Background(), &Env{Repo: t.TempDir(), Env: []string{
		"FAKE_TEST_OUT=" + fileWith(t, "go: go.mod file not found"), "FAKE_TEST_CODE=1"}})
	if !hasID(r, "tests-error") {
		t.Fatalf("a failure with no failed test should still be reported: %v", findingIDs(r))
	}
}

func TestTestsCheckDataRace(t *testing.T) {
	bin := fakeBin(t)
	fakeGo(t, bin)
	out := `{"Action":"output","Package":"m/p","Output":"WARNING: DATA RACE\n"}
WARNING: DATA RACE
{"Action":"pass","Package":"m/p"}`
	r := Tests(0).Run(context.Background(), &Env{Repo: t.TempDir(), Env: []string{"FAKE_TEST_OUT=" + fileWith(t, out)}})
	if !hasID(r, "data-race") {
		t.Fatalf("got %v", findingIDs(r))
	}
}

func TestTestsCheckCoverageFloor(t *testing.T) {
	bin := fakeBin(t)
	fakeGo(t, bin)
	cover := fileWith(t, `m/a.go:3:	Low		10.0%
m/b.go:9:	High		95.0%
total:		(statements)	55.5%`)
	pass := fileWith(t, `{"Action":"pass","Package":"m/p","Test":"TestA"}`)
	env := &Env{Repo: t.TempDir(), Env: []string{"FAKE_TEST_OUT=" + pass, "FAKE_COVER_OUT=" + cover}}

	r := Tests(60).Run(context.Background(), env)
	if r.Status != Fail || len(r.Findings) != 1 || r.Findings[0].ID != "coverage" {
		t.Fatalf("got %+v", r)
	}
	f := r.Findings[0]
	if !strings.Contains(f.Title, "55.5%") || !strings.Contains(f.Title, "60%") || !strings.Contains(f.Detail, "Low 10.0%") {
		t.Fatalf("the finding should give the numbers and the weakest function: %+v", f)
	}
	if r := Tests(50).Run(context.Background(), env); r.Status != Pass {
		t.Fatalf("55.5%% is above a 50%% floor: %+v", r)
	}
	if r := Tests(0).Run(context.Background(), env); r.Status != Pass {
		t.Fatalf("a 0 floor turns coverage off: %+v", r)
	}
}

func TestTaggedSuiteRun(t *testing.T) {
	bin := fakeBin(t)
	fakeGo(t, bin)
	repo := t.TempDir()
	s := TaggedSuite("slt", "service tests", "slt", "SLT", High, "./slt/...")
	if r := s.Run(context.Background(), &Env{Repo: repo}); r.Status != Skip || !strings.Contains(r.Note, "no slt folder") {
		t.Fatalf("got %+v", r)
	}
	if err := os.Mkdir(filepath.Join(repo, "slt"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := s.Run(context.Background(), &Env{Repo: repo, Env: []string{"FAKE_TEST_OUT=" + fileWith(t, failingTestJSON), "FAKE_TEST_CODE=1"}})
	if r.Status != Fail || !hasID(r, "failed:m/p.TestA") || r.Findings[0].Severity != High {
		t.Fatalf("got %+v", r)
	}
	if !strings.HasPrefix(r.Findings[0].Title, "SLT failed") {
		t.Fatalf("the title should name the kind of suite: %q", r.Findings[0].Title)
	}
	r = s.Run(context.Background(), &Env{Repo: repo, Env: []string{"FAKE_TEST_OUT=" + fileWith(t, "build failed"), "FAKE_TEST_CODE=2"}})
	if !hasID(r, "slt-error") {
		t.Fatalf("got %v", findingIDs(r))
	}
	if r := s.Run(context.Background(), &Env{Repo: repo}); r.Status != Pass {
		t.Fatalf("got %+v", r)
	}
}

func TestProbesRun(t *testing.T) {
	bin := fakeBin(t)
	fakeGo(t, bin)
	repo := t.TempDir()
	if r := Probes().Run(context.Background(), &Env{Repo: repo}); r.Status != Skip {
		t.Fatalf("no pentest folder: %+v", r)
	}
	if err := os.Mkdir(filepath.Join(repo, "pentest"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := Probes().Run(context.Background(), &Env{Repo: repo, Env: []string{"FAKE_TEST_OUT=" + fileWith(t, sampleTestJSON), "FAKE_TEST_CODE=1"}})
	// The probe's FINDING is reported once; TestProbe only failed because
	// its subtest did; TestBroken failed without a finding.
	if got := strings.Join(findingIDs(r), ","); got != "esc,probe-broken:TestBroken" {
		t.Fatalf("findings %s", got)
	}
	r = Probes().Run(context.Background(), &Env{Repo: repo, Env: []string{"FAKE_TEST_OUT=" + fileWith(t, "cannot build"), "FAKE_TEST_CODE=1"}})
	if !hasID(r, "probes-error") {
		t.Fatalf("got %v", findingIDs(r))
	}
}

func TestFuzzRun(t *testing.T) {
	bin := fakeBin(t)
	fakeGo(t, bin)
	repo := t.TempDir()
	r := Fuzz().Run(context.Background(), &Env{Repo: repo})
	if r.Status != Pass || !strings.Contains(r.Note, "no fuzz targets") {
		t.Fatalf("got %+v", r)
	}
	write(t, repo, "p/p_test.go", "package p\n\nimport \"testing\"\n\nfunc FuzzParse(f *testing.F) {}\n")
	if r := Fuzz().Run(context.Background(), &Env{Repo: repo}); r.Status != Pass {
		t.Fatalf("got %+v", r)
	}
	r = Fuzz().Run(context.Background(), &Env{Repo: repo, Env: []string{"FAKE_TEST_CODE=1"}})
	if r.Status != Fail || !hasID(r, "fuzz:FuzzParse") || r.Findings[0].File != "p/p_test.go" {
		t.Fatalf("got %+v", r)
	}
	if !strings.Contains(r.Findings[0].Detail, "p/testdata/fuzz/FuzzParse") {
		t.Fatalf("the finding should say where the crashing input is: %q", r.Findings[0].Detail)
	}
	t.Setenv("PATH", t.TempDir())
	if r := Fuzz().Run(context.Background(), &Env{Repo: repo}); r.Status != Skip {
		t.Fatalf("without go the fuzz check is skipped: %+v", r)
	}
}

func gitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "t@example.com"},
		{"config", "user.name", "t"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return repo
}

func TestSecretsReadsGitleaksHistory(t *testing.T) {
	bin := fakeBin(t)
	repo := gitRepo(t)
	fakeTool(t, bin, "gitleaks", `[{"RuleID":"aws-access-key","Description":"AWS key","File":"old.env","StartLine":2,"Commit":"abc123"}]`, "", 0)
	r := Secrets().Run(context.Background(), &Env{Repo: repo})
	if r.Status != Fail || len(r.Findings) != 1 {
		t.Fatalf("got %+v", r)
	}
	f := r.Findings[0]
	if f.ID != "gitleaks:aws-access-key" || f.Severity != Critical || f.File != "old.env" || !strings.Contains(f.Detail, "abc123") {
		t.Fatalf("finding %+v", f)
	}

	fakeTool(t, bin, "gitleaks", "not json", "", 0)
	if r := Secrets().Run(context.Background(), &Env{Repo: repo}); r.Status != Pass {
		t.Fatalf("unreadable gitleaks output adds nothing: %+v", r)
	}
}

func TestSecretsOutsideAGitRepo(t *testing.T) {
	fakeBin(t)
	r := Secrets().Run(context.Background(), &Env{Repo: t.TempDir()})
	if r.Status != Error {
		t.Fatalf("not a git repo: %+v", r)
	}
}

func TestCombinedAndBroke(t *testing.T) {
	if got := (cmdOut{Stderr: "e"}).Combined(); got != "e" {
		t.Errorf("Combined() = %q", got)
	}
	if got := (cmdOut{Stdout: "o"}).Combined(); got != "o" {
		t.Errorf("Combined() = %q", got)
	}
	if got := (cmdOut{Stdout: "o", Stderr: "e"}).Combined(); got != "o\ne" {
		t.Errorf("Combined() = %q", got)
	}
	r := broke("x", context.DeadlineExceeded)
	if r.Status != Error || r.Note == "" {
		t.Errorf("a check that broke for another reason is an error: %+v", r)
	}
}

func TestFirstLineAndCell(t *testing.T) {
	if got := firstLine("one\ntwo"); got != "one ..." {
		t.Errorf("firstLine = %q", got)
	}
	if got := cell("a|b"); got != `a\|b` {
		t.Errorf("cell should escape pipes: %q", got)
	}
	long := cell(strings.Repeat("x", 200))
	if len(long) != 120 || !strings.HasSuffix(long, "...") {
		t.Errorf("cell should cut long text to 120: %d %q", len(long), long[len(long)-5:])
	}
}

func TestBaselineWriteErrors(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (&Baseline{}).Write(filepath.Join(blocker, "b.json")); err == nil {
		t.Fatal("want an error when the folder is a file")
	}
	p := filepath.Join(t.TempDir(), "sub", "b.json")
	if err := (&Baseline{}).Write(p); err != nil {
		t.Fatal(err)
	}
	b, err := LoadBaseline(p)
	if err != nil || len(b.Entries) != 0 {
		t.Fatalf("round trip of an empty baseline: %+v, %v", b, err)
	}
}

func TestNewBaselineSkipsLowAndNoise(t *testing.T) {
	rep := &Report{Findings: []Finding{
		{ID: "a", Check: "c", Severity: High, Title: "A"},
		{ID: "a", Check: "c", Severity: High, Title: "A"}, // duplicate
		{ID: "low", Check: "c", Severity: Low, Title: "L"},
		{ID: "check-skipped", Check: "c", Severity: Critical, Title: "S"},
		{ID: "check-error", Check: "c", Severity: Critical, Title: "E"},
		{ID: "b", Check: "c", Severity: Critical, Title: "B"},
	}}
	old := &Baseline{Entries: []BaselineEntry{{Fingerprint: rep.Findings[0].Fingerprint(), Reason: "known, tracked in #7"}}}
	nb := NewBaseline(rep, old, High, "new reason")
	if len(nb.Entries) != 2 {
		t.Fatalf("entries %+v", nb.Entries)
	}
	if nb.Entries[0].Severity != Critical || nb.Entries[1].Reason != "known, tracked in #7" {
		t.Fatalf("want critical first and the old reason kept: %+v", nb.Entries)
	}
	if nb.Entries[0].Reason != "new reason" {
		t.Fatalf("a new entry gets the given reason: %+v", nb.Entries[0])
	}
	if nb := NewBaseline(rep, nil, Critical, "r"); len(nb.Entries) != 1 {
		t.Fatalf("with no old baseline: %+v", nb.Entries)
	}
}
