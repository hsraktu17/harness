package review

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hsraktu17/harness/internal/agent"
	"github.com/hsraktu17/harness/internal/worktree"
)

// LLMReviewer asks a coding agent for a strict review of the change. The
// agent runs read-only in a throwaway worktree, so it cannot edit your
// checkout, and its answer is parsed into findings.
func LLMReviewer(a agent.Agent, timeout time.Duration) Check {
	return llmReviewer{agent: a, timeout: timeout}
}

type llmReviewer struct {
	agent   agent.Agent
	timeout time.Duration
}

func (l llmReviewer) Name() string { return "llm-review" }
func (l llmReviewer) Describe() string {
	return "a strict reviewer (" + l.agent.Name() + ", read-only) reads the change for bugs, security holes and missing tests"
}

// ReadOnly returns the named agent set up so it can read but not write.
func ReadOnly(name string) (agent.Agent, error) {
	switch name {
	case "claude":
		c := agent.NewClaude()
		c.AllowedTools = []string{"Read", "Glob", "Grep"}
		return c, nil
	case "codex":
		c := agent.NewCodex()
		c.Sandbox = "read-only"
		return c, nil
	case "fake":
		return fakeReviewer{}, nil
	}
	return nil, fmt.Errorf("unknown reviewer %q (use claude, codex or fake)", name)
}

// maxDiff keeps the prompt under the kernel's limit for one argument.
const maxDiff = 90 << 10

const reviewPrompt = `You are a strict senior reviewer for a Go codebase. Review the change below as if it were going to production tomorrow and you would be paged for it.

Look hard for, in this order:
1. Security: command or argument injection (exec, sh -c, git, docker argv), path traversal, sandbox or container escape, secrets in code or logs, unsafe file permissions, TOCTOU races, untrusted input reaching a shell.
2. Correctness: wrong error handling, ignored errors, goroutine or file-descriptor leaks, deadlocks, data races, context not honoured, off-by-one, nil dereferences.
3. Tests: behaviour that changed without a test, tests that cannot fail, missing edge cases, missing end-to-end coverage.
4. Maintainability, only when it hides a real bug.

You may read any file in this checkout for context. Do not edit anything. Do not praise. Report only real problems you can point to; say how sure you are in the detail.

Answer with nothing but one JSON array between the markers <findings> and </findings>. Each element is
{"id": "short-kebab-id", "severity": "critical|high|medium|low|info", "file": "path/relative/to/repo", "line": 123, "title": "one line", "detail": "what is wrong, how to trigger it, and the fix"}
An empty change or no problems is <findings>[]</findings>.

The change (git diff %s):
%s`

func (l llmReviewer) Run(ctx context.Context, env *Env) Result {
	r := Result{Check: l.Name()}
	base := env.Base
	if base == "" {
		base = emptyTree
	}
	d := run(ctx, env, "git", "diff", "--no-ext-diff", "--no-color", base+"...HEAD", "--")
	if d.Err != nil {
		return broke(r.Check, d.Err)
	}
	if d.Code != 0 { // base...HEAD needs a merge base; fall back to a plain diff
		d = run(ctx, env, "git", "diff", "--no-ext-diff", "--no-color", base, "HEAD", "--")
		if d.Err != nil || d.Code != 0 {
			return Result{Check: r.Check, Status: Error, Note: "git diff " + base + ": " + tail(d.Combined(), 5)}
		}
	}
	diff := d.Stdout
	if strings.TrimSpace(diff) == "" {
		r.Note = "no changes to review"
		return finish(r)
	}
	if len(diff) > maxDiff {
		r.Note = fmt.Sprintf("diff is %d KiB; the reviewer saw the first %d KiB and was told to read the rest", len(diff)>>10, maxDiff>>10)
		diff = diff[:maxDiff] + "\n[... diff cut here; read the changed files for the rest]"
	}

	id := "review-" + time.Now().UTC().Format("20060102-150405.000000000")
	wt, err := worktree.CreateAt(env.Repo, strings.ReplaceAll(id, ".", "-"), "HEAD")
	if err != nil {
		return broke(r.Check, err)
	}
	defer func() { _ = wt.Remove(false) }() // nothing in it is worth keeping

	events, err := l.agent.Run(ctx, agent.Task{Prompt: fmt.Sprintf(reviewPrompt, base, diff), Timeout: l.timeout}, wt.Path)
	if err != nil {
		return broke(r.Check, err)
	}
	var text strings.Builder
	var agentErr string
	for ev := range events {
		switch ev.Kind {
		case agent.EventText, agent.EventDone:
			text.WriteString(ev.Text + "\n")
		case agent.EventError:
			agentErr = ev.Text
		}
	}
	if agentErr != "" {
		return Result{Check: r.Check, Status: Error, Note: "the reviewer failed: " + agentErr}
	}
	fs, ok := ParseLLMFindings(text.String())
	if !ok {
		return Result{Check: r.Check, Status: Error, Note: "the reviewer gave no <findings> block; its answer:\n" + tail(text.String(), 20)}
	}
	r.Findings = fs
	return finish(r)
}

// emptyTree is git's empty tree, used to review a whole repo when no base is set.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// ParseLLMFindings reads the last <findings>[...]</findings> block in s.
func ParseLLMFindings(s string) ([]Finding, bool) {
	start := strings.LastIndex(s, "<findings>")
	if start < 0 {
		return nil, false
	}
	rest := s[start+len("<findings>"):]
	end := strings.Index(rest, "</findings>")
	if end < 0 {
		return nil, false
	}
	var raw []struct {
		ID       string `json:"id"`
		Severity string `json:"severity"`
		File     string `json:"file"`
		Line     int    `json:"line"`
		Title    string `json:"title"`
		Detail   string `json:"detail"`
	}
	body := strings.TrimSpace(rest[:end])
	body = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(body, "```json"), "```"), "```")
	if err := json.Unmarshal([]byte(strings.TrimSpace(body)), &raw); err != nil {
		return nil, false
	}
	fs := make([]Finding, 0, len(raw))
	for _, f := range raw {
		if f.Title == "" {
			continue
		}
		sev, err := ParseSeverity(f.Severity)
		if err != nil {
			sev = Medium
		}
		id := f.ID
		if id == "" {
			id = "llm"
		}
		fs = append(fs, Finding{ID: "llm:" + id, Severity: sev, File: f.File, Line: f.Line, Title: f.Title, Detail: f.Detail})
	}
	return fs, true
}

// fakeReviewer stands in for a model in tests and CI: it answers at once
// with one info finding, so the whole path can be checked without a model.
type fakeReviewer struct{}

func (fakeReviewer) Name() string { return "fake" }

func (fakeReviewer) Run(_ context.Context, _ agent.Task, _ string) (<-chan agent.Event, error) {
	out := make(chan agent.Event, 1)
	out <- agent.Event{Kind: agent.EventDone, Text: `<findings>[{"id":"fake-reviewer","severity":"info","title":"the fake reviewer ran","detail":"use --llm claude or --llm codex for a real review"}]</findings>`}
	close(out)
	return out, nil
}
