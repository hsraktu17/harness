//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// goRepo turns the world's repo into a tiny Go module with a second commit,
// so sb review has something to build and a change to look at.
func (w *world) goRepo(files map[string]string) {
	w.t.Helper()
	files["go.mod"] = "module example.com/fixture\n\ngo 1.22\n"
	if _, ok := files["ok.go"]; !ok {
		files["ok.go"] = "package fixture\n\n// OK is fine.\nfunc OK() int { return 1 }\n"
	}
	for name, body := range files {
		p := filepath.Join(w.Repo, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			w.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			w.t.Fatal(err)
		}
	}
	gitOK(w.t, w.Env, w.Repo, "add", "-A")
	gitOK(w.t, w.Env, w.Repo, "commit", "-q", "-m", "fixture")
}

type reviewReport struct {
	Base     string `json:"base"`
	Changed  []string
	FailOn   string `json:"fail_on"`
	Results  []struct{ Check, Status, Note string }
	Findings []struct {
		Check, ID, Severity, Title, File string
		Line                             int
		Baselined                        bool
		InChange                         bool `json:"in_change"`
	}
}

func (w *world) readReport(path string) reviewReport {
	w.t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		w.t.Fatal(err)
	}
	var r reviewReport
	if err := json.Unmarshal(b, &r); err != nil {
		w.t.Fatalf("report is not JSON: %v\n%s", err, b)
	}
	return r
}

func TestReview_List(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	out, _, code := w.sb("review", "--list")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	mustContain(t, "list", out, "build", "gosec", "govulncheck", "secrets", "probes", "e2e", "fuzz")
	out, _, _ = w.sb("review", "--list", "--llm", "fake")
	mustContain(t, "list with reviewer", out, "llm-review")
}

func TestReview_Errors(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"review", "--fail-on", "severe"}, "unknown severity"},
		{[]string{"review", "--checks", "nope"}, "unknown check or profile"},
		{[]string{"review", "--skip", "nope"}, "unknown check"},
		{[]string{"review", "--llm", "gpt"}, "unknown reviewer"},
		{[]string{"review", "extra"}, "review takes no arguments"},
		{[]string{"review", "--checks", "gofmt", "--repo", t.TempDir()}, "not a git repository"},
		{[]string{"review", "--checks", "gofmt", "--base", "no-such-ref"}, "cannot diff against no-such-ref"},
	} {
		_, errOut, code := w.sb(tc.args...)
		if code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("sb %v: exit %d, stderr %q; want exit 1 and %q", tc.args, code, errOut, tc.want)
		}
	}
	bad := filepath.Join(w.Root, "baseline.json")
	if err := os.WriteFile(bad, []byte(`{"findings":[{"fingerprint":"x"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := w.sb("review", "--checks", "gofmt", "--baseline", bad); code != 1 || !strings.Contains(errOut, "needs a reason") {
		t.Errorf("baseline without reason: exit %d, %q", code, errOut)
	}
}

func TestReview_CleanRepoPasses(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.goRepo(map[string]string{})
	js := filepath.Join(w.Root, "r.json")
	md := filepath.Join(w.Root, "r.md")
	_, errOut, code := w.sb("review", "--checks", "build,gofmt,vet,secrets", "--json", js, "--out", md)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, errOut)
	}
	mustContain(t, "stderr", errOut, "verdict: PASS")
	r := w.readReport(js)
	if len(r.Results) != 4 || len(r.Findings) != 0 || r.FailOn != "high" {
		t.Errorf("report = %+v", r)
	}
	b, _ := os.ReadFile(md)
	mustContain(t, "markdown", string(b), "# sb review: PASS", "| build | pass |")
	w.assertPristine()
}

func TestReview_FindsAndGates(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.goRepo(map[string]string{})
	// The change: an unformatted file and a committed credential, built at
	// run time so this test file holds none.
	token := "gh" + "p_" + strings.Repeat("Z", 36)
	w.goRepo(map[string]string{
		"bad.go":     "package fixture\n\nfunc  Bad() int {return 2}\n",
		"config.txt": "token=" + token + "\n",
	})
	js := filepath.Join(w.Root, "r.json")
	out, errOut, code := w.sb("review", "--checks", "build,gofmt,secrets", "--base", "HEAD~1", "--json", js)
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, errOut)
	}
	if strings.Contains(out+errOut, token) {
		t.Error("the report repeats the secret it found")
	}
	mustContain(t, "stderr", errOut, "verdict: FAIL", "secrets/github-token config.txt:1")
	mustContain(t, "stdout", out, "# sb review: FAIL", "(in this change)")
	r := w.readReport(js)
	if r.Base != "HEAD~1" || len(r.Changed) != 2 {
		t.Errorf("scope = %q %v", r.Base, r.Changed)
	}
	sev := map[string]string{}
	for _, f := range r.Findings {
		sev[f.Check+"/"+f.File] = f.Severity
		if !f.InChange {
			t.Errorf("%s/%s not marked as in the change", f.Check, f.File)
		}
	}
	if sev["secrets/config.txt"] != "critical" || sev["gofmt/bad.go"] != "low" {
		t.Errorf("findings = %v", sev)
	}

	// A low gate also fails on the gofmt finding; a critical gate still
	// fails on the secret.
	if _, _, code := w.sb("review", "--checks", "gofmt", "--fail-on", "low"); code != 1 {
		t.Errorf("gofmt at --fail-on low: exit %d", code)
	}
	if _, _, code := w.sb("review", "--checks", "gofmt", "--fail-on", "medium"); code != 0 {
		t.Errorf("gofmt at --fail-on medium: exit %d", code)
	}

	// Baselining accepts what is known; the review then passes, and a
	// fixed issue shows up as a stale entry.
	base := filepath.Join(w.Root, "baseline.json")
	if _, errOut, code := w.sb("review", "--checks", "secrets", "--baseline", base, "--update-baseline"); code != 0 {
		t.Fatalf("update-baseline: exit %d\n%s", code, errOut)
	}
	b, err := os.ReadFile(base)
	if err != nil || !strings.Contains(string(b), "secrets:github-token:config.txt") {
		t.Fatalf("baseline = %s, %v", b, err)
	}
	if _, errOut, code := w.sb("review", "--checks", "secrets", "--baseline", base); code != 0 {
		t.Errorf("baselined review: exit %d\n%s", code, errOut)
	}
	if err := os.WriteFile(filepath.Join(w.Repo, "config.txt"), []byte("token=redacted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, errOut, code = w.sb("review", "--checks", "secrets", "--baseline", base)
	if code != 0 || !strings.Contains(errOut, "baseline entry no longer found") {
		t.Errorf("after the fix: exit %d\n%s", code, errOut)
	}
}

func TestReview_StrictFailsOnSkippedCheck(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.goRepo(map[string]string{})
	// No e2e folder in the fixture, so the e2e check skips.
	if _, errOut, code := w.sb("review", "--checks", "e2e"); code != 0 || !strings.Contains(errOut, "skip") {
		t.Errorf("non-strict: exit %d\n%s", code, errOut)
	}
	if _, errOut, code := w.sb("review", "--checks", "e2e", "--strict"); code != 1 || !strings.Contains(errOut, "check did not run") {
		t.Errorf("strict: exit %d\n%s", code, errOut)
	}
}

func TestReview_FakeLLMReviewer(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.goRepo(map[string]string{})
	w.goRepo(map[string]string{"more.go": "package fixture\n\n// More is new.\nfunc More() int { return 3 }\n"})
	js := filepath.Join(w.Root, "r.json")
	_, errOut, code := w.sb("review", "--checks", "gofmt", "--llm", "fake", "--base", "HEAD~1", "--json", js)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, errOut)
	}
	r := w.readReport(js)
	found := false
	for _, f := range r.Findings {
		found = found || (f.Check == "llm-review" && f.ID == "llm:fake-reviewer" && f.Severity == "info")
	}
	if !found {
		t.Errorf("no finding from the fake reviewer: %+v", r.Findings)
	}
	// The reviewer's throwaway worktree and branch are gone.
	if wt := gitOK(t, w.Env, w.Repo, "worktree", "list"); strings.Count(wt, "\n") != 0 {
		t.Errorf("leftover worktree:\n%s", wt)
	}
	if br := gitOK(t, w.Env, w.Repo, "branch", "--list", "sb/*"); br != "" {
		t.Errorf("leftover branch: %s", br)
	}
	w.assertPristine()
}
