//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// report mirrors the JSON sb eval writes.
type report struct {
	Suite   string   `json:"suite"`
	At      string   `json:"at"`
	Agents  []string `json:"agents"`
	Results []struct {
		Task       string `json:"task"`
		Type       string `json:"type"`
		RouterPick string `json:"router_pick"`
		Runs       []struct {
			Task       string  `json:"task"`
			Agent      string  `json:"agent"`
			Passed     bool    `json:"passed"`
			AgentError string  `json:"agent_error"`
			DurationMS int64   `json:"duration_ms"`
			CostUSD    float64 `json:"cost_usd"`
		} `json:"runs"`
	} `json:"results"`
}

func readReport(t *testing.T, path string) report {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading report: %v", err)
	}
	var r report
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		t.Fatalf("report is not valid JSON: %v\n%s", err, b)
	}
	return r
}

func writeFile(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// The suite's repo is relative ("repo"), so it must resolve from the suite
// file's folder, not from sb's working directory.
const e2eSuite = `{
  "name": "e2e",
  "tasks": [
    {"id": "note", "repo": "repo", "prompt": "add a note", "test": "test -f FAKE.md", "type": "docs"},
    {"id": "boom", "repo": "repo", "commit": "HEAD", "prompt": "please fail now", "test": "true", "type": "bugfix"},
    {"id": "review", "repo": "repo", "prompt": "review the module", "test": "grep -q 'review the module' FAKE.md"}
  ]
}`

func TestEval_Suite(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	suite := writeFile(t, filepath.Join(w.Root, "suite.json"), e2eSuite)
	out := filepath.Join(w.Root, "out", "nested", "r.json")
	elsewhere := t.TempDir() // run from an unrelated folder

	stdout, stderr, code := runSB(t, w.Env, elsewhere, "eval", "--agents", "fake", "--out", out, suite)
	if code != 0 {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q", stderr)
	}
	mustContain(t, "stdout", stdout,
		"suite e2e: 3 tasks x 1 agents\n",
		"report: "+out+"\n",
		"(fake failed on request)",
	)

	r := readReport(t, out)
	if r.Suite != "e2e" || len(r.Agents) != 1 || r.Agents[0] != "fake" || r.At == "" {
		t.Errorf("report header = %+v", r)
	}
	want := []struct {
		task, typ, pick string
		passed          bool
		agentErr        string
	}{
		{"note", "docs", "claude", true, ""},
		{"boom", "bugfix", "claude", false, "fake failed on request"},
		{"review", "", "codex", true, ""},
	}
	if len(r.Results) != len(want) {
		t.Fatalf("want %d results, got %d", len(want), len(r.Results))
	}
	for i, wt := range want {
		got := r.Results[i]
		if got.Task != wt.task || got.Type != wt.typ || got.RouterPick != wt.pick {
			t.Errorf("result %d = task %q type %q pick %q, want %q %q %q", i, got.Task, got.Type, got.RouterPick, wt.task, wt.typ, wt.pick)
		}
		if len(got.Runs) != 1 {
			t.Fatalf("result %s: want 1 run, got %d", wt.task, len(got.Runs))
		}
		run := got.Runs[0]
		if run.Agent != "fake" || run.Task != wt.task || run.Passed != wt.passed || run.AgentError != wt.agentErr || run.CostUSD != 0 {
			t.Errorf("run for %s = %+v", wt.task, run)
		}
	}

	// Eval leaves the target repo exactly as it found it.
	w.assertPristine()
	if b := gitOK(t, w.Env, w.Repo, "branch", "--list", "--format=%(refname:short)"); b != "main" {
		t.Errorf("branches after eval = %q, want only main", b)
	}
	// And it is not a run: nothing goes to the outcome log.
	if o := w.outcomes(); len(o) != 0 {
		t.Errorf("eval wrote outcomes: %+v", o)
	}
}

func TestEval_DefaultReportPath(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	suite := writeFile(t, filepath.Join(w.Root, "suite.json"), `{"name":"dflt","tasks":[{"id":"a","repo":"repo","prompt":"add a note","test":"true"}]}`)
	stdout, stderr, code := runSB(t, w.Env, w.Root, "eval", "--agents", "fake", suite)
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	matches, err := filepath.Glob(filepath.Join(w.Home, ".switchboard", "evals", "dflt-*.json"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("want one report under $HOME/.switchboard/evals, got %v (%v)", matches, err)
	}
	mustContain(t, "stdout", stdout, "report: "+matches[0]+"\n")
	if r := readReport(t, matches[0]); len(r.Results) != 1 || !r.Results[0].Runs[0].Passed {
		t.Errorf("report = %+v", r)
	}
}

func TestEval_Errors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		suite      string // written to suite.json when not empty
		args       []string
		wantCode   int
		wantStderr []string
	}{
		{name: "no suite", args: []string{"--agents", "fake"},
			wantCode: 1, wantStderr: []string{"sb: eval needs one suite file\n"}},
		{name: "two suites", args: []string{"--agents", "fake", "a.json", "b.json"},
			wantCode: 1, wantStderr: []string{"sb: eval needs one suite file\n"}},
		{name: "missing suite file", args: []string{"--agents", "fake", "{root}/nope.json"},
			wantCode: 1, wantStderr: []string{"sb: open ", "nope.json", "no such file"}},
		{name: "malformed JSON", suite: `{"name": "x", "tasks": [`, args: []string{"--agents", "fake", "{suite}"},
			wantCode: 1, wantStderr: []string{"sb: {suite}: unexpected end of JSON input"}},
		{name: "wrong JSON type", suite: `{"name": "x", "tasks": {"id": "a"}}`, args: []string{"--agents", "fake", "{suite}"},
			wantCode: 1, wantStderr: []string{"sb: {suite}: json: cannot unmarshal"}},
		{name: "task missing test", suite: `{"name":"x","tasks":[{"id":"a","repo":"repo","prompt":"p"}]}`, args: []string{"--agents", "fake", "{suite}"},
			wantCode: 1, wantStderr: []string{"sb: {suite}: task 0 needs id, repo, prompt and test\n"}},
		{name: "second task missing id", suite: `{"name":"x","tasks":[{"id":"a","repo":"repo","prompt":"p","test":"true"},{"repo":"repo","prompt":"p","test":"true"}]}`,
			args: []string{"--agents", "fake", "{suite}"}, wantCode: 1, wantStderr: []string{"task 1 needs id, repo, prompt and test"}},
		{name: "unknown agent", suite: `{"name":"x","tasks":[{"id":"a","repo":"repo","prompt":"p","test":"true"}]}`, args: []string{"--agents", "fake,nope", "--out", "{root}/r.json", "{suite}"},
			wantCode: 1, wantStderr: []string{`sb: unknown agent "nope"` + "\n"}},
		{name: "empty agent list", suite: `{"name":"x","tasks":[{"id":"a","repo":"repo","prompt":"p","test":"true"}]}`, args: []string{"--agents", "", "--out", "{root}/r.json", "{suite}"},
			wantCode: 1, wantStderr: []string{`sb: unknown agent ""` + "\n"}},
		{name: "repo is not git", suite: `{"name":"x","tasks":[{"id":"a","repo":"plain-dir","prompt":"p","test":"true"}]}`, args: []string{"--agents", "fake", "--out", "{root}/r.json", "{suite}"},
			wantCode: 1, wantStderr: []string{"sb: task a, agent fake: git rev-parse", "not a git repository"}},
		{name: "bad commit", suite: `{"name":"x","tasks":[{"id":"a","repo":"repo","commit":"no-such-ref","prompt":"p","test":"true"}]}`, args: []string{"--agents", "fake", "--out", "{root}/r.json", "{suite}"},
			wantCode: 1, wantStderr: []string{"sb: task a, agent fake: git worktree add", "no-such-ref"}},
		{name: "undefined flag", args: []string{"--nope", "x.json"},
			wantCode: 2, wantStderr: []string{"flag provided but not defined: -nope"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			if err := os.MkdirAll(filepath.Join(w.Root, "plain-dir"), 0o755); err != nil {
				t.Fatal(err)
			}
			suite := filepath.Join(w.Root, "suite.json")
			if tc.suite != "" {
				writeFile(t, suite, tc.suite)
			}
			sub := func(s string) string {
				return strings.NewReplacer("{suite}", suite, "{root}", w.Root).Replace(s)
			}
			args := []string{"eval"}
			for _, a := range tc.args {
				args = append(args, sub(a))
			}
			stdout, stderr, code := runSB(t, w.Env, w.Root, args...)
			if code != tc.wantCode {
				t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tc.wantCode, stdout, stderr)
			}
			for _, want := range tc.wantStderr {
				mustContain(t, "stderr", stderr, sub(want))
			}
			if _, err := os.Stat(filepath.Join(w.Root, "r.json")); err == nil {
				t.Error("a failed eval wrote a report")
			}
			w.assertPristine()
			if b := gitOK(t, w.Env, w.Repo, "branch", "--list", "--format=%(refname:short)"); b != "main" {
				t.Errorf("branches after failed eval = %q", b)
			}
		})
	}
}

// TestEval_RepoSmokeSuite runs the repo's own evals/smoke.json with the fake
// agent, as CI does. To leave the developer's checkout alone it runs against
// a local clone (no network) with the working tree's smoke.json copied in.
func TestEval_RepoSmokeSuite(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	w := newWorld(t)
	clone := filepath.Join(w.Root, "clone")
	gitOK(t, w.Env, w.Root, "clone", "--quiet", "--no-hardlinks", "--no-local", repoRoot, clone)
	smoke, err := os.ReadFile(filepath.Join(repoRoot, "evals", "smoke.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(clone, "evals", "smoke.json"), string(smoke))
	out := filepath.Join(w.Root, "eval.json")

	stdout, stderr, code := runSB(t, w.Env, clone, "eval", "--agents", "fake", "--out", out, "evals/smoke.json")
	if code != 0 {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	r := readReport(t, out)
	mustContain(t, "stdout", stdout, "report: "+out+"\n")
	var def struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if err := json.Unmarshal(smoke, &def); err != nil {
		t.Fatal(err)
	}
	if r.Suite != "smoke" || len(r.Results) == 0 || len(r.Results) != len(def.Tasks) {
		t.Fatalf("report has %d results for %d tasks: %+v", len(r.Results), len(def.Tasks), r)
	}
	for _, res := range r.Results {
		for _, run := range res.Runs {
			if !run.Passed {
				t.Errorf("smoke task %s with %s failed: %+v", res.Task, run.Agent, run)
			}
		}
	}
	if b := gitOK(t, w.Env, clone, "branch", "--list", "--format=%(refname:short)", "sb/*"); b != "" {
		t.Errorf("smoke eval left branches in the clone: %q", b)
	}
}
