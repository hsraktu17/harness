// Package runner ties the stages together:
// route -> worktree -> agent -> verify -> decide -> record.
//
// Start begins a Session; a caller (the plain printer or the TUI) reads its
// events, calls Finish to verify, then Keep or Drop to decide and record.
package runner

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/hsraktu17/harness/internal/agent"
	"github.com/hsraktu17/harness/internal/router"
	"github.com/hsraktu17/harness/internal/sandbox"
	"github.com/hsraktu17/harness/internal/store"
	"github.com/hsraktu17/harness/internal/verify"
	"github.com/hsraktu17/harness/internal/worktree"
)

// ForcedReason is the router reason logged when --agent picks the agent.
const ForcedReason = "forced with --agent"

// Options configure one run.
type Options struct {
	Repo        string
	Prompt      string
	ForceAgent  string // skip the router when set
	ForceReason string // why ForceAgent was set; default "forced with --agent"
	TestCommand string
	Timeout     time.Duration
	KeepBranch  bool            // used by Run: keep the change without asking
	Sandbox     sandbox.Sandbox // nil runs the agent and tests directly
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
	Test    verify.Result
}

// Session is one task in progress.
type Session struct {
	Decision router.Decision
	Prompt   string

	r      *Runner
	opts   Options
	wt     *worktree.Worktree
	start  time.Time
	events chan agent.Event
	done   chan struct{}
	out    store.Outcome
	result *Result
	closed bool
	mu     sync.Mutex // Finish and the decision may be called from two places
}

// Start routes the task, creates its worktree and starts the agent.
func (r *Runner) Start(ctx context.Context, o Options) (*Session, error) {
	id := time.Now().UTC().Format("20060102-150405")
	dec := r.Router.Route(o.Prompt)
	if o.ForceAgent != "" {
		reason := o.ForceReason
		if reason == "" {
			reason = ForcedReason
		}
		dec = router.Decision{Agent: o.ForceAgent, Reason: reason, Confidence: 1}
	}
	ag, ok := r.Agents[dec.Agent]
	if !ok {
		return nil, fmt.Errorf("unknown agent %q", dec.Agent)
	}
	wt, err := worktree.Create(o.Repo, id)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	src, err := ag.Run(ctx, agent.Task{Prompt: o.Prompt, Timeout: o.Timeout, Sandbox: o.Sandbox}, wt.Path)
	if err != nil {
		_ = wt.Remove(false) // the agent never started; the start error matters more
		return nil, err
	}
	s := &Session{
		Decision: dec, Prompt: o.Prompt, r: r, opts: o, wt: wt, start: start,
		events: make(chan agent.Event, 64), done: make(chan struct{}),
		out: store.Outcome{ID: id, At: start.UTC(), Prompt: o.Prompt, Agent: dec.Agent, Reason: dec.Reason},
	}
	go func() {
		defer close(s.done)
		defer close(s.events)
		for ev := range src {
			switch ev.Kind {
			case agent.EventError:
				s.out.AgentError = ev.Text
			case agent.EventDone:
				s.out.CostUSD += ev.CostUSD
			}
			s.events <- ev
		}
	}()
	return s, nil
}

// Events streams the agent's events; it is closed when the agent exits.
func (s *Session) Events() <-chan agent.Event { return s.events }

// Branch is the branch that holds the change if it is kept.
func (s *Session) Branch() string { return s.wt.Branch }

// Finish waits for the agent, runs the tests and collects the diff.
// It is safe to call more than once: later calls wait for the first and
// return its result, so the tests run only once.
func (s *Session) Finish(ctx context.Context) (*Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.result != nil {
		return s.result, nil
	}
	for range s.events { // drain anything the caller did not read
	}
	<-s.done
	// Only test a change the agent finished: if it failed, the tests would
	// run on whatever it left (often the untouched repo) and could pass.
	vr := verify.Result{Skipped: true}
	if s.out.AgentError == "" {
		vr = verify.RunIn(ctx, s.opts.Sandbox, s.wt.Path, s.opts.TestCommand)
	}
	s.out.TestsRan, s.out.TestsPass = !vr.Skipped, vr.Passed
	s.out.DurationMS = time.Since(s.start).Milliseconds()
	diff, err := s.wt.Diff()
	if err != nil {
		return nil, err
	}
	s.result = &Result{Outcome: s.out, Diff: diff, Branch: s.wt.Branch, Test: vr}
	return s.result, nil
}

// Failure says why the run failed, or "" when it succeeded: the agent
// finished and the tests passed (or there were no tests to run).
func (r *Result) Failure() string {
	switch o := r.Outcome; {
	case o.AgentError != "":
		return "the agent failed: " + o.AgentError
	case o.TestsRan && !o.TestsPass:
		return "the tests failed"
	}
	return ""
}

// Keep commits the change to its branch, records the outcome and removes the worktree.
func (s *Session) Keep() error { return s.decide(true) }

// Drop discards the change and its branch, records the outcome and removes the worktree.
func (s *Session) Drop() error { return s.decide(false) }

// Abort stops tracking a run that cannot be finished: it removes the
// worktree and its branch without recording an outcome.
func (s *Session) Abort() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return s.wt.Remove(false)
}

func (s *Session) decide(keep bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if s.result == nil {
		return fmt.Errorf("call Finish before deciding")
	}
	if keep && s.result.Diff != "" {
		if err := s.wt.Commit("switchboard: " + s.out.Agent + ": " + s.Prompt); err != nil {
			// Leave the worktree in place so the change can be saved by hand.
			return fmt.Errorf("%w (the change is still in %s)", err, s.wt.Path)
		}
	}
	s.closed = true
	s.out.Kept = &keep
	s.result.Outcome = s.out
	if err := s.wt.Remove(keep); err != nil {
		return err
	}
	if s.r.Store != nil {
		return s.r.Store.Save(s.out)
	}
	return nil
}

// Run does a whole task without asking, printing plain progress lines to Out.
func (r *Runner) Run(ctx context.Context, o Options) (*Result, error) {
	s, err := r.Start(ctx, o)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(r.Out, "-> %s (%s)\n", s.Decision.Agent, s.Decision.Reason)
	for ev := range s.Events() {
		switch ev.Kind {
		case agent.EventText:
			fmt.Fprintf(r.Out, "   %s\n", ev.Text)
		case agent.EventTool:
			fmt.Fprintf(r.Out, "   [tool] %s\n", ev.Text)
		case agent.EventError:
			fmt.Fprintf(r.Out, "   [error] %s\n", ev.Text)
		}
	}
	if _, err := s.Finish(ctx); err != nil {
		// Finish failed, so there is no result to decide on; just clean up.
		_ = s.Abort()
		return nil, err
	}
	if o.KeepBranch {
		err = s.Keep()
	} else {
		err = s.Drop()
	}
	return s.result, err
}
