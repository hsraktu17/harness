// Package eval runs a fixed suite of tasks through each agent and scores them,
// so routing changes can be measured instead of guessed.
//
// A suite is a JSON file:
//
//	{
//	  "name": "smoke",
//	  "tasks": [
//	    {"id": "readme", "repo": ".", "commit": "HEAD", "prompt": "...", "test": "go test ./..."}
//	  ]
//	}
//
// repo is a local path or a git URL (cloned once into a cache folder).
package eval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/hsraktu17/harness/internal/agent"
	"github.com/hsraktu17/harness/internal/router"
	"github.com/hsraktu17/harness/internal/sandbox"
	"github.com/hsraktu17/harness/internal/verify"
	"github.com/hsraktu17/harness/internal/worktree"
)

// Task is one eval case. Test must pass for the task to count as solved.
type Task struct {
	ID     string `json:"id"`
	Repo   string `json:"repo"`
	Commit string `json:"commit"`
	Prompt string `json:"prompt"`
	Test   string `json:"test"`
	Type   string `json:"type,omitempty"` // e.g. bugfix, refactor, tests
}

// Suite is a named list of tasks.
type Suite struct {
	Name  string `json:"name"`
	Tasks []Task `json:"tasks"`
}

// Load reads a suite file. Relative repo paths are taken from the file's folder.
func Load(path string) (*Suite, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Suite
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	base := filepath.Dir(path)
	for i, t := range s.Tasks {
		if t.ID == "" || t.Prompt == "" || t.Test == "" || t.Repo == "" {
			return nil, fmt.Errorf("%s: task %d needs id, repo, prompt and test", path, i)
		}
		if strings.HasPrefix(t.Repo, "-") || strings.HasPrefix(t.Commit, "-") {
			return nil, fmt.Errorf("%s: task %d (%s): repo and commit cannot start with '-'", path, i, t.ID)
		}
		if t.Commit == "" {
			s.Tasks[i].Commit = "HEAD"
		}
		if !isURL(t.Repo) && !filepath.IsAbs(t.Repo) {
			s.Tasks[i].Repo = filepath.Join(base, t.Repo)
		}
	}
	return &s, nil
}

func isURL(s string) bool {
	return strings.Contains(s, "://") || strings.HasPrefix(s, "git@")
}

// Run is one agent on one task.
type Run struct {
	Task       string  `json:"task"`
	Agent      string  `json:"agent"`
	Passed     bool    `json:"passed"`
	AgentError string  `json:"agent_error,omitempty"`
	DurationMS int64   `json:"duration_ms"`
	CostUSD    float64 `json:"cost_usd"`
}

// TaskResult groups the runs for one task with the router's pick.
type TaskResult struct {
	Task       string `json:"task"`
	Type       string `json:"type,omitempty"`
	RouterPick string `json:"router_pick"`
	Runs       []Run  `json:"runs"`
}

// AnyPassed reports whether at least one agent solved the task.
func (t TaskResult) AnyPassed() bool {
	for _, r := range t.Runs {
		if r.Passed {
			return true
		}
	}
	return false
}

// PickRan reports whether the router's pick was one of the agents run.
func (t TaskResult) PickRan() bool {
	for _, r := range t.Runs {
		if r.Agent == t.RouterPick {
			return true
		}
	}
	return false
}

// PickPassed reports whether the router's pick solved the task.
func (t TaskResult) PickPassed() bool {
	for _, r := range t.Runs {
		if r.Agent == t.RouterPick {
			return r.Passed
		}
	}
	return false
}

// Report is the whole eval.
type Report struct {
	Suite   string       `json:"suite"`
	At      time.Time    `json:"at"`
	Agents  []string     `json:"agents"`
	Results []TaskResult `json:"results"`
}

// Options configure an eval.
type Options struct {
	Agents   []string
	Timeout  time.Duration
	CacheDir string // where git URLs are cloned
	Progress func(task, agent string, r Run)
	Sandbox  sandbox.Sandbox // nil runs agents and tests directly
}

// Runner runs suites.
type Runner struct {
	Registry map[string]agent.Agent
	Router   router.Rules
}

// Run executes every task with every agent, one at a time, each in a fresh
// worktree at the task's commit.
func (e *Runner) Run(ctx context.Context, s *Suite, o Options) (*Report, error) {
	for _, a := range o.Agents {
		if _, ok := e.Registry[a]; !ok {
			return nil, fmt.Errorf("unknown agent %q", a)
		}
	}
	rep := &Report{Suite: s.Name, At: time.Now().UTC(), Agents: o.Agents}
	stamp := time.Now().UTC().Format("20060102-150405")
	for _, t := range s.Tasks {
		repo, err := resolveRepo(t.Repo, o.CacheDir)
		if err != nil {
			return nil, fmt.Errorf("task %s: %w", t.ID, err)
		}
		tr := TaskResult{Task: t.ID, Type: t.Type, RouterPick: e.Router.Route(t.Prompt).Agent}
		for _, name := range o.Agents {
			if err := ctx.Err(); err != nil {
				return rep, err
			}
			r, err := e.runOne(ctx, repo, t, name, fmt.Sprintf("eval-%s-%s-%s", stamp, t.ID, name), o.Timeout, o.Sandbox)
			if err != nil {
				return nil, fmt.Errorf("task %s, agent %s: %w", t.ID, name, err)
			}
			if o.Progress != nil {
				o.Progress(t.ID, name, r)
			}
			tr.Runs = append(tr.Runs, r)
		}
		rep.Results = append(rep.Results, tr)
	}
	return rep, nil
}

func (e *Runner) runOne(ctx context.Context, repo string, t Task, name, id string, timeout time.Duration, sb sandbox.Sandbox) (Run, error) {
	wt, err := worktree.CreateAt(repo, id, t.Commit)
	if err != nil {
		return Run{}, err
	}
	defer func() { _ = wt.Remove(false) }() // best effort: a leftover worktree is harmless

	r := Run{Task: t.ID, Agent: name}
	start := time.Now()
	events, err := e.Registry[name].Run(ctx, agent.Task{Prompt: t.Prompt, Timeout: timeout, Sandbox: sb}, wt.Path)
	if err != nil {
		r.AgentError = err.Error()
	} else {
		for ev := range events {
			switch ev.Kind {
			case agent.EventError:
				r.AgentError = ev.Text
			case agent.EventDone:
				r.CostUSD += ev.CostUSD
			}
		}
	}
	if r.AgentError == "" {
		r.Passed = verify.RunIn(ctx, sb, wt.Path, t.Test).Passed
	}
	r.DurationMS = time.Since(start).Milliseconds()
	return r, nil
}

// resolveRepo returns a local repo path, cloning a URL into cacheDir once.
func resolveRepo(repo, cacheDir string) (string, error) {
	if !isURL(repo) {
		return repo, nil
	}
	sum := sha256.Sum256([]byte(repo))
	dir := filepath.Join(cacheDir, hex.EncodeToString(sum[:8]))
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return dir, nil
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", err
	}
	if strings.HasPrefix(repo, "-") {
		return "", fmt.Errorf("invalid repo %q: cannot start with '-'", repo)
	}
	// "--" ends the options, so the URL can never be read as one.
	out, err := exec.Command("git", "clone", "--quiet", "--", repo, dir).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("clone %s: %v: %s", repo, err, strings.TrimSpace(string(out)))
	}
	return dir, nil
}
