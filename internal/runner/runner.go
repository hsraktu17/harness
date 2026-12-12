// Package runner ties the stages together:
// route -> worktree -> agent -> verify -> record.
package runner

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/hsraktu17/switchboard/internal/agent"
	"github.com/hsraktu17/switchboard/internal/router"
	"github.com/hsraktu17/switchboard/internal/store"
	"github.com/hsraktu17/switchboard/internal/verify"
	"github.com/hsraktu17/switchboard/internal/worktree"
)

// Options configure one run.
type Options struct {
	Repo        string
	Prompt      string
	ForceAgent  string // skip the router when set
	TestCommand string
	Timeout     time.Duration
	KeepBranch  bool
}

// Runner holds the pieces a run needs.
type Runner struct {
	Agents map[string]agent.Agent
	Router router.Rules
	Store  store.Store
	Out    io.Writer
}

// Result is what a run produced.
type Result struct {
	Outcome store.Outcome
	Diff    string
	Branch  string
}

func (r *Runner) Run(ctx context.Context, o Options) (*Result, error) {
	id := time.Now().UTC().Format("20060102-150405")

	// 1-2. Read the task and route it.
	dec := r.Router.Route(o.Prompt)
	if o.ForceAgent != "" {
		dec = router.Decision{Agent: o.ForceAgent, Reason: "forced with --agent", Confidence: 1}
	}
	ag, ok := r.Agents[dec.Agent]
	if !ok {
		return nil, fmt.Errorf("unknown agent %q", dec.Agent)
	}
	fmt.Fprintf(r.Out, "-> %s (%s)\n", dec.Agent, dec.Reason)

	// 3. Run the agent in its own worktree.
	wt, err := worktree.Create(o.Repo, id)
	if err != nil {
		return nil, err
	}
	defer wt.Remove(o.KeepBranch)

	start := time.Now()
	events, err := ag.Run(ctx, agent.Task{Prompt: o.Prompt, Timeout: o.Timeout}, wt.Path)
	if err != nil {
		return nil, err
	}
	out := store.Outcome{ID: id, At: start.UTC(), Prompt: o.Prompt, Agent: dec.Agent, Reason: dec.Reason}
	for ev := range events {
		switch ev.Kind {
		case agent.EventText:
			fmt.Fprintf(r.Out, "   %s\n", ev.Text)
		case agent.EventTool:
			fmt.Fprintf(r.Out, "   [tool] %s\n", ev.Text)
		case agent.EventError:
			out.AgentError = ev.Text
			fmt.Fprintf(r.Out, "   [error] %s\n", ev.Text)
		case agent.EventDone:
			out.CostUSD += ev.CostUSD
		}
	}

	// 4. Verify with the repo's own tests.
	vr := verify.Run(ctx, wt.Path, o.TestCommand)
	out.TestsRan, out.TestsPass = !vr.Skipped, vr.Passed
	out.DurationMS = time.Since(start).Milliseconds()

	diff, err := wt.Diff()
	if err != nil {
		return nil, err
	}
	if o.KeepBranch && diff != "" {
		if err := wt.Commit("switchboard: " + dec.Agent + ": " + o.Prompt); err != nil {
			return nil, err
		}
	}

	// 6. Record the outcome for the router to learn from.
	if r.Store != nil {
		if err := r.Store.Save(out); err != nil {
			return nil, err
		}
	}
	return &Result{Outcome: out, Diff: diff, Branch: wt.Branch}, nil
}
