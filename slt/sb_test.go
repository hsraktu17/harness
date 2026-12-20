//go:build slt

package slt

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Swiggy/grill"
)

func TestCLI(t *testing.T) {
	version, routeFix, routeReview, noTask := newEnv(t), newEnv(t), newEnv(t), newEnv(t)
	grill.Run(t, []grill.TestCase{
		{
			Name:       "version prints a version",
			Stubs:      []grill.Stub{version.Setup()},
			Action:     version.Sb("version"),
			Assertions: []grill.Assertion{grill.AssertOutput(0), version.StdoutContains("dev")},
			Cleaners:   []grill.Cleaner{version.Cleanup()},
		},
		{
			Name:       "route sends a bug fix to claude",
			Stubs:      []grill.Stub{routeFix.Setup()},
			Action:     routeFix.Sb("route", "fix the flaky test in payments"),
			Assertions: []grill.Assertion{grill.AssertOutput(0), routeFix.StdoutContains("claude")},
			Cleaners:   []grill.Cleaner{routeFix.Cleanup()},
		},
		{
			Name:       "route sends a review to codex",
			Stubs:      []grill.Stub{routeReview.Setup()},
			Action:     routeReview.Sb("route", "review the payments module"),
			Assertions: []grill.Assertion{grill.AssertOutput(0), routeReview.StdoutContains("codex")},
			Cleaners:   []grill.Cleaner{routeReview.Cleanup()},
		},
		{
			Name:   "run without a task fails",
			Stubs:  []grill.Stub{noTask.Setup()},
			Action: noTask.Sb("run"),
			Assertions: []grill.Assertion{
				grill.AssertOutput(1), noTask.StderrContains("run needs a task"),
				noTask.MockNotCalled("claude"), noTask.MockNotCalled("codex"),
			},
			Cleaners: []grill.Cleaner{noTask.Cleanup()},
		},
	})
}

// The TUI needs a terminal; without one, sb must not start an agent.
func TestTUIWithoutTerminal(t *testing.T) {
	bare, tuiCmd, extra := newEnv(t), newEnv(t), newEnv(t)
	grill.Run(t, []grill.TestCase{
		{
			Name:   "sb with no arguments and no terminal prints usage",
			Stubs:  []grill.Stub{bare.Setup()},
			Action: bare.Sb(),
			Assertions: []grill.Assertion{
				grill.AssertOutput(2),
				bare.StderrContains("Usage:"),
				bare.StderrContains("sb tui"),
				bare.MockNotCalled("claude"), bare.MockNotCalled("codex"),
			},
			Cleaners: []grill.Cleaner{bare.Cleanup()},
		},
		{
			Name:   "sb tui with no terminal fails",
			Stubs:  []grill.Stub{tuiCmd.Setup()},
			Action: tuiCmd.Sb("tui"),
			Assertions: []grill.Assertion{
				grill.AssertOutput(1),
				tuiCmd.StderrContains("needs a terminal"),
				tuiCmd.MockNotCalled("claude"), tuiCmd.MockNotCalled("codex"),
			},
			Cleaners: []grill.Cleaner{tuiCmd.Cleanup()},
		},
		{
			Name:   "sb tui takes no task",
			Stubs:  []grill.Stub{extra.Setup()},
			Action: extra.Sb("tui", "extra"),
			Assertions: []grill.Assertion{
				grill.AssertOutput(1),
				extra.StderrContains("tui takes no task"),
				extra.MockNotCalled("claude"), extra.MockNotCalled("codex"),
			},
			Cleaners: []grill.Cleaner{extra.Cleanup()},
		},
	})
}

func TestRun(t *testing.T) {
	claude, codex, forced, failing, dropped, badTest := newEnv(t), newEnv(t), newEnv(t), newEnv(t), newEnv(t), newEnv(t)
	grill.Run(t, []grill.TestCase{
		{
			Name:   "a bug fix is routed to claude, tested and kept",
			Stubs:  []grill.Stub{claude.Setup()},
			Action: claude.Sb("run", "--test", "test -f CLAUDE_MOCK.md", "fix the bug in the note"),
			Assertions: []grill.Assertion{
				grill.AssertOutput(0),
				claude.MockCalledWith("claude", "-p",
					"--output-format", "stream-json", "--verbose",
					"--allowedTools", "Read", "--allowedTools", "Edit", "--allowedTools", "Write",
					"--allowedTools", "Glob", "--allowedTools", "Grep", "--allowedTools", "Bash",
					"--", "fix the bug in the note"),
				claude.MockRanInWorktree("claude"),
				claude.MockNotCalled("codex"),
				claude.StdoutContains("Writing the note", "[tool] Write", "status=ok", "tests=passed"),
				claude.BranchHasFile("CLAUDE_MOCK.md"),
				claude.RepoUntouched(),
				claude.Outcome(func(o outcome) error {
					if o.Agent != "claude" || !o.TestsRan || !o.TestsPass || o.Kept == nil || !*o.Kept || o.CostUSD != 0.0123 {
						return fmt.Errorf("outcome %+v", o)
					}
					return nil
				}),
			},
			Cleaners: []grill.Cleaner{claude.Cleanup()},
		},
		{
			Name:   "writing tests is routed to codex",
			Stubs:  []grill.Stub{codex.Setup()},
			Action: codex.Sb("run", "--test", "test -f CODEX_MOCK.md", "write tests for the note parser"),
			Assertions: []grill.Assertion{
				grill.AssertOutput(0),
				codex.MockCalledWith("codex", "exec", "--json", "--sandbox", "workspace-write", "--", "write tests for the note parser"),
				codex.MockRanInWorktree("codex"),
				codex.MockNotCalled("claude"),
				codex.StdoutContains("Planning the tests", "[tool] touch CODEX_MOCK.md", "Added the tests", "tests=passed"),
				codex.BranchHasFile("CODEX_MOCK.md"),
				codex.RepoUntouched(),
				codex.Outcome(func(o outcome) error {
					if o.Agent != "codex" || !o.TestsPass || o.AgentError != "" {
						return fmt.Errorf("outcome %+v", o)
					}
					return nil
				}),
			},
			Cleaners: []grill.Cleaner{codex.Cleanup()},
		},
		{
			Name:   "--agent overrides the router",
			Stubs:  []grill.Stub{forced.Setup()},
			Action: forced.Sb("run", "--agent", "codex", "fix the bug in the note"),
			Assertions: []grill.Assertion{
				grill.AssertOutput(0),
				forced.MockNotCalled("claude"),
				forced.Outcome(func(o outcome) error {
					if o.Agent != "codex" || o.Reason != "forced with --agent" || o.TestsRan {
						return fmt.Errorf("outcome %+v", o)
					}
					return nil
				}),
			},
			Cleaners: []grill.Cleaner{forced.Cleanup()},
		},
		{
			Name:  "a failing agent fails the run even when the tests would pass",
			Stubs: []grill.Stub{failing.Setup("MOCK_FAIL=1")},
			// "true" passes on the untouched repo; a failed agent must not count as a pass.
			Action: failing.Sb("run", "--test", "true", "fix the bug in the note"),
			Assertions: []grill.Assertion{
				grill.AssertOutput(1),
				failing.StdoutContains("[error] mock claude failed", "status=agent-failed", "tests=not run"),
				failing.StderrContains("the agent failed"),
				failing.RepoUntouched(),
				failing.Outcome(func(o outcome) error {
					if o.AgentError == "" || o.TestsRan || o.TestsPass {
						return fmt.Errorf("outcome %+v", o)
					}
					return nil
				}),
			},
			Cleaners: []grill.Cleaner{failing.Cleanup()},
		},
		{
			Name:   "--keep=false drops the branch",
			Stubs:  []grill.Stub{dropped.Setup()},
			Action: dropped.Sb("run", "--keep=false", "fix the bug in the note"),
			Assertions: []grill.Assertion{
				grill.AssertOutput(0),
				dropped.NoSbBranch(),
				dropped.RepoUntouched(),
				dropped.Outcome(func(o outcome) error {
					if o.Kept == nil || *o.Kept {
						return fmt.Errorf("outcome %+v", o)
					}
					return nil
				}),
			},
			Cleaners: []grill.Cleaner{dropped.Cleanup()},
		},
		{
			Name:   "a failing test command marks the run failed",
			Stubs:  []grill.Stub{badTest.Setup()},
			Action: badTest.Sb("run", "--test", "exit 3", "fix the bug in the note"),
			Assertions: []grill.Assertion{
				grill.AssertOutput(1),
				badTest.StdoutContains("status=tests-failed", "tests=failed"),
				badTest.StderrContains("the tests failed"),
				badTest.Outcome(func(o outcome) error {
					if !o.TestsRan || o.TestsPass {
						return fmt.Errorf("outcome %+v", o)
					}
					return nil
				}),
			},
			Cleaners: []grill.Cleaner{badTest.Cleanup()},
		},
	})
}

func TestEval(t *testing.T) {
	e := newEnv(t)
	suite := func() string { return filepath.Join(e.root, "suite.json") }
	report := func() string { return filepath.Join(e.root, "report.json") }

	grill.Run(t, []grill.TestCase{{
		Name:  "eval runs both agents on each task and scores the router",
		Stubs: []grill.Stub{e.Setup(), writeSuite(e)},
		Action: func() interface{} {
			return e.Sb("eval", "--agents", "claude,codex", "--out", report(), suite())()
		},
		Assertions: []grill.Assertion{
			grill.AssertOutput(0),
			e.StdoutContains("router"),
			e.RepoUntouched(),
			grill.AssertionFunc(func() error {
				b, err := os.ReadFile(report())
				if err != nil {
					return err
				}
				var r struct {
					Results []struct {
						Task       string `json:"task"`
						RouterPick string `json:"router_pick"`
						Runs       []struct {
							Agent  string `json:"agent"`
							Passed bool   `json:"passed"`
						} `json:"runs"`
					} `json:"results"`
				}
				if err := json.Unmarshal(b, &r); err != nil {
					return err
				}
				want := map[string]struct {
					pick, passes string
				}{
					"claude-note": {"claude", "claude"},
					"codex-note":  {"codex", "codex"},
				}
				if len(r.Results) != 2 {
					return fmt.Errorf("want 2 results, have %d", len(r.Results))
				}
				for _, res := range r.Results {
					w := want[res.Task]
					if res.RouterPick != w.pick {
						return fmt.Errorf("%s: router picked %s, want %s", res.Task, res.RouterPick, w.pick)
					}
					if len(res.Runs) != 2 {
						return fmt.Errorf("%s: want 2 runs, have %d", res.Task, len(res.Runs))
					}
					for _, run := range res.Runs {
						if run.Passed != (run.Agent == w.passes) {
							return fmt.Errorf("%s: %s passed=%v", res.Task, run.Agent, run.Passed)
						}
					}
				}
				return nil
			}),
		},
		Cleaners: []grill.Cleaner{e.Cleanup()},
	}})
}

// writeSuite is a Grill stub: a two-task suite next to e's repo.
func writeSuite(e *env) grill.Stub {
	return grill.StubFunc(func() error {
		s := map[string]any{"name": "slt", "tasks": []map[string]string{
			{"id": "claude-note", "repo": "repo", "prompt": "fix the bug in the note", "test": "test -f CLAUDE_MOCK.md"},
			{"id": "codex-note", "repo": "repo", "prompt": "write tests for the note", "test": "test -f CODEX_MOCK.md"},
		}}
		b, err := json.Marshal(s)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(e.root, "suite.json"), b, 0o644)
	})
}
