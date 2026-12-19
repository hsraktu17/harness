package review

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Staticcheck runs staticcheck and reports each issue.
func Staticcheck() Check { return staticcheck{} }

type staticcheck struct{}

func (staticcheck) Name() string     { return "staticcheck" }
func (staticcheck) Describe() string { return "staticcheck finds no bugs, dead code or misuse" }

func (staticcheck) Run(ctx context.Context, env *Env) Result {
	r := Result{Check: "staticcheck"}
	out := run(ctx, env, "staticcheck", "-f", "json", "-tags", "slt,e2e,pentest", "./...")
	if out.Err != nil {
		return broke(r.Check, out.Err)
	}
	r.Findings = parseStaticcheck(out.Stdout, env.Repo)
	if out.Code != 0 && len(r.Findings) == 0 {
		return Result{Check: r.Check, Status: Error, Note: tail(out.Combined(), 20)}
	}
	return finish(r)
}

// parseStaticcheck reads staticcheck -f json output.
func parseStaticcheck(out, repo string) []Finding {
	var fs []Finding
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		var p struct {
			Code     string `json:"code"`
			Severity string `json:"severity"`
			Location struct {
				File string `json:"file"`
				Line int    `json:"line"`
			} `json:"location"`
			Message string `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &p) != nil || p.Code == "" {
			continue
		}
		sev := Medium
		if p.Code == "compile" {
			sev = High
		}
		fs = append(fs, Finding{ID: p.Code, Severity: sev, Title: p.Message,
			File: relTo(repo, p.Location.File), Line: p.Location.Line})
	}
	return fs
}

// Gosec runs gosec, the Go security checker.
func Gosec() Check { return gosec{} }

type gosec struct{}

func (gosec) Name() string { return "gosec" }
func (gosec) Describe() string {
	return "gosec: command injection, path traversal, weak crypto, unsafe permissions"
}

func (gosec) Run(ctx context.Context, env *Env) Result {
	r := Result{Check: "gosec"}
	out := run(ctx, env, "gosec", "-quiet", "-fmt", "json", "-exclude-dir=pentest", "-exclude-dir=e2e", "./...")
	if out.Err != nil {
		return broke(r.Check, out.Err)
	}
	fs, err := parseGosec(out.Stdout, env.Repo)
	if err != nil {
		return Result{Check: r.Check, Status: Error, Note: "cannot read gosec output: " + err.Error() + "\n" + tail(out.Combined(), 10)}
	}
	r.Findings = fs
	return finish(r)
}

// parseGosec reads gosec -fmt json output.
func parseGosec(out, repo string) ([]Finding, error) {
	var rep struct {
		Issues []struct {
			Severity   string `json:"severity"`
			Confidence string `json:"confidence"`
			RuleID     string `json:"rule_id"`
			Details    string `json:"details"`
			File       string `json:"file"`
			Line       string `json:"line"`
			Code       string `json:"code"`
			Cwe        struct {
				ID string `json:"id"`
			} `json:"cwe"`
		} `json:"Issues"`
	}
	if err := json.Unmarshal([]byte(jsonObject(out)), &rep); err != nil {
		return nil, err
	}
	var fs []Finding
	seen := map[string]bool{}
	for _, is := range rep.Issues {
		k := is.RuleID + "|" + is.File + "|" + is.Line
		if seen[k] {
			continue // gosec can report one spot once per package that holds it
		}
		seen[k] = true
		sev, err := ParseSeverity(is.Severity)
		if err != nil {
			sev = Medium
		}
		if strings.EqualFold(is.Confidence, "LOW") && sev > Low {
			sev-- // a low-confidence hit is a lead, not a fact
		}
		line, _ := strconv.Atoi(strings.SplitN(is.Line, "-", 2)[0])
		title := is.Details
		if is.Cwe.ID != "" {
			title += " (CWE-" + is.Cwe.ID + ")"
		}
		fs = append(fs, Finding{ID: is.RuleID, Severity: sev, Title: title,
			Detail: strings.TrimSpace(is.Code), File: relTo(repo, is.File), Line: line})
	}
	return fs, nil
}

// jsonObject trims anything printed before the first '{'.
func jsonObject(s string) string {
	if i := strings.IndexByte(s, '{'); i > 0 {
		return s[i:]
	}
	return s
}

// Govulncheck reports known vulnerabilities in code the module calls.
func Govulncheck() Check { return govuln{} }

type govuln struct{}

func (govuln) Name() string { return "govulncheck" }
func (govuln) Describe() string {
	return "govulncheck: no known vulnerability (Go vuln DB) in code the module reaches"
}

func (govuln) Run(ctx context.Context, env *Env) Result {
	r := Result{Check: "govulncheck"}
	out := run(ctx, env, "govulncheck", "-format", "json", "./...")
	if out.Err != nil {
		return broke(r.Check, out.Err)
	}
	if strings.Contains(out.Stderr, "fetching vulnerabilities") {
		return skipped(r.Check, "cannot reach the Go vulnerability database (vuln.go.dev): "+tail(out.Stderr, 3))
	}
	fs, err := parseGovulncheck(out.Stdout, env.Repo)
	if err != nil {
		return Result{Check: r.Check, Status: Error, Note: "cannot read govulncheck output: " + err.Error()}
	}
	r.Findings = fs
	return finish(r)
}

// parseGovulncheck reads govulncheck -format json output: a stream of
// messages, some carrying an OSV entry and some a finding with its trace.
func parseGovulncheck(out, repo string) ([]Finding, error) {
	osvs := map[string]string{} // id -> summary
	type hit struct {
		called bool
		module string
		fn     string
		fixed  string
		file   string
		line   int
	}
	hits := map[string]*hit{}
	var order []string
	dec := json.NewDecoder(strings.NewReader(out))
	for dec.More() {
		var msg struct {
			OSV *struct {
				ID      string `json:"id"`
				Summary string `json:"summary"`
			} `json:"osv"`
			Finding *struct {
				OSV          string `json:"osv"`
				FixedVersion string `json:"fixed_version"`
				Trace        []struct {
					Module   string `json:"module"`
					Function string `json:"function"`
					Position *struct {
						Filename string `json:"filename"`
						Line     int    `json:"line"`
					} `json:"position"`
				} `json:"trace"`
			} `json:"finding"`
		}
		if err := dec.Decode(&msg); err != nil {
			return nil, err
		}
		if msg.OSV != nil {
			osvs[msg.OSV.ID] = msg.OSV.Summary
		}
		if f := msg.Finding; f != nil && len(f.Trace) > 0 {
			h := hits[f.OSV]
			if h == nil {
				h = &hit{module: f.Trace[0].Module, fixed: f.FixedVersion}
				hits[f.OSV] = h
				order = append(order, f.OSV)
			}
			if f.Trace[0].Function != "" {
				h.called = true
				h.fn = f.Trace[0].Function
				last := f.Trace[len(f.Trace)-1]
				if last.Position != nil {
					h.file, h.line = relTo(repo, last.Position.Filename), last.Position.Line
				}
			}
		}
	}
	var fs []Finding
	for _, id := range order {
		h := hits[id]
		sev, how := Low, "the module requires a vulnerable version, but no vulnerable code is reached"
		if h.called {
			sev, how = High, "your code reaches the vulnerable function "+h.fn
		}
		fix := "no fixed version yet"
		if h.fixed != "" {
			fix = "fixed in " + h.fixed
		}
		fs = append(fs, Finding{ID: id, Severity: sev,
			Title:  fmt.Sprintf("%s in %s: %s", id, h.module, osvs[id]),
			Detail: how + "; " + fix + "\nhttps://pkg.go.dev/vuln/" + id,
			File:   h.file, Line: h.line})
	}
	return fs, nil
}

// Secrets looks for credentials committed to the repo: a built-in scan of
// tracked files, plus gitleaks over the git history when it is installed.
func Secrets() Check { return secrets{} }

type secrets struct{}

func (secrets) Name() string { return "secrets" }
func (secrets) Describe() string {
	return "no API keys, tokens or private keys in tracked files or history"
}

// secretRule is one pattern of a known credential format.
type secretRule struct {
	id   string
	re   *regexp.Regexp
	what string
}

var secretRules = []secretRule{
	{"anthropic-api-key", regexp.MustCompile(`sk-ant-(?:api|admin)\d{2}-[A-Za-z0-9_\-]{80,}`), "Anthropic API key"},
	{"openai-api-key", regexp.MustCompile(`sk-(?:proj-|svcacct-)?[A-Za-z0-9_\-]{20}T3BlbkFJ[A-Za-z0-9_\-]{20,}`), "OpenAI API key"},
	{"github-token", regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36}\b|\bgithub_pat_[A-Za-z0-9_]{82}\b`), "GitHub token"},
	{"aws-access-key", regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`), "AWS access key id"},
	{"google-api-key", regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{35}\b`), "Google API key"},
	{"slack-token", regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`), "Slack token"},
	{"stripe-live-key", regexp.MustCompile(`\b[sr]k_live_[A-Za-z0-9]{20,}\b`), "Stripe live key"},
	{"private-key", regexp.MustCompile(`-----BEGIN (?:RSA |EC |DSA |OPENSSH |PGP |ENCRYPTED )?PRIVATE KEY( BLOCK)?-----`), "private key"},
}

// allowSecret marks a line whose match is a deliberate test value.
const allowSecret = "review:allow-secret"

func (secrets) Run(ctx context.Context, env *Env) Result {
	r := Result{Check: "secrets"}
	ls := run(ctx, env, "git", "ls-files", "-z")
	if ls.Err != nil {
		return broke(r.Check, ls.Err)
	}
	if ls.Code != 0 {
		return Result{Check: r.Check, Status: Error, Note: tail(ls.Combined(), 5)}
	}
	for _, rel := range strings.Split(strings.TrimRight(ls.Stdout, "\x00"), "\x00") {
		if rel == "" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(env.Repo, rel)) // #nosec G304 -- tracked files of the repo under review
		if err != nil || len(b) > 4<<20 || bytes.IndexByte(b, 0) >= 0 {
			continue // deleted in the worktree, too large or binary
		}
		r.Findings = append(r.Findings, scanSecrets(rel, b)...)
	}
	// gitleaks also reads the history, where a deleted key still lives.
	gl := run(ctx, env, "gitleaks", "git", "--no-banner", "--redact", "--report-format", "json", "--report-path", "-", "--exit-code", "0", ".")
	switch {
	case gl.Err != nil && strings.Contains(gl.Err.Error(), ErrToolMissing.Error()):
		r.Note = "gitleaks not installed: only tracked files were scanned, not git history"
	case gl.Err != nil:
		r.Note = "gitleaks failed: " + gl.Err.Error()
	default:
		var leaks []struct {
			RuleID      string `json:"RuleID"`
			Description string `json:"Description"`
			File        string `json:"File"`
			StartLine   int    `json:"StartLine"`
			Commit      string `json:"Commit"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(gl.Stdout)), &leaks); err == nil {
			for _, l := range leaks {
				r.Findings = append(r.Findings, Finding{ID: "gitleaks:" + l.RuleID, Severity: Critical,
					Title:  "gitleaks: " + l.Description,
					Detail: "commit " + l.Commit + "; rotate the credential, then remove it from history",
					File:   l.File, Line: l.StartLine})
			}
		}
	}
	return finish(r)
}

// scanSecrets reports credential-shaped strings in one file. The match
// itself is never put in the finding, so the report cannot leak it.
func scanSecrets(rel string, b []byte) []Finding {
	var fs []Finding
	for i, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, allowSecret) {
			continue
		}
		for _, rule := range secretRules {
			if rule.re.MatchString(line) {
				fs = append(fs, Finding{ID: rule.id, Severity: Critical, File: rel, Line: i + 1,
					Title:  "possible " + rule.what + " committed",
					Detail: "rotate the credential, then remove it from the file and from git history. A deliberate test value can carry the comment " + allowSecret + "."})
			}
		}
	}
	return fs
}

// relTo makes path relative to root when it is inside it.
func relTo(root, path string) string {
	if path == "" {
		return ""
	}
	if rel, err := filepath.Rel(root, path); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(path)
}
