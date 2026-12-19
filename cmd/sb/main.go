// Command sb is the Switchboard CLI.
//
//	sb run [--agent claude|codex|fake] [--test "go test ./..."] "<task>"
//	sb route "<task>"
//	sb eval [--agents claude,codex] suite.json
//	sb review [--base origin/main] [--llm claude]
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-isatty"

	"github.com/hsraktu17/harness/internal/agent"
	"github.com/hsraktu17/harness/internal/eval"
	"github.com/hsraktu17/harness/internal/router"
	"github.com/hsraktu17/harness/internal/runner"
	"github.com/hsraktu17/harness/internal/sandbox"
	"github.com/hsraktu17/harness/internal/store"
	"github.com/hsraktu17/harness/internal/tui"
)

var version = "dev"

func usage() {
	fmt.Fprint(os.Stderr, `Switchboard routes coding tasks between Claude Code and Codex.

Usage:
  sb run [flags] "<task>"   route the task, run the agent in a worktree, test it
  sb route "<task>"         print which agent would get the task and why
  sb eval [flags] suite.json  run a task suite through each agent and score them
  sb review [flags]         strict review: build, lint, tests, security, probes, e2e
  sb version

Run "sb run -h", "sb eval -h" or "sb review -h" for flags.
`)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var err error
	switch os.Args[1] {
	case "run":
		err = cmdRun(ctx, os.Args[2:])
	case "route":
		err = cmdRoute(os.Args[2:])
	case "eval":
		err = cmdEval(ctx, os.Args[2:])
	case "review":
		err = cmdReview(ctx, os.Args[2:])
	case "version":
		fmt.Println(version)
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sb:", err)
		os.Exit(1)
	}
}

func cmdRoute(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("route needs a task")
	}
	d := router.DefaultRules().Route(strings.Join(args, " "))
	fmt.Printf("%s (%s, confidence %.1f)\n", d.Agent, d.Reason, d.Confidence)
	return nil
}

func cmdRun(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	agentName := fs.String("agent", "", "force an agent: claude, codex or fake")
	testCmd := fs.String("test", "", "command that checks the result, e.g. \"go test ./...\"")
	timeout := fs.Duration("timeout", 20*time.Minute, "stop the agent after this long")
	keep := fs.Bool("keep", true, "keep the sb/<id> branch with the agent's changes")
	repo := fs.String("repo", ".", "path to the git repo")
	plain := fs.Bool("plain", false, "print plain lines instead of the interactive view")
	sbox := sandboxFlags(fs)
	_ = fs.Parse(args) // ExitOnError: Parse exits on a bad flag
	if fs.NArg() == 0 {
		return fmt.Errorf("run needs a task")
	}
	isolate, err := sbox()
	if err != nil {
		return err
	}

	path, err := store.DefaultPath()
	if err != nil {
		return err
	}
	r := &runner.Runner{
		Agents: agent.Registry(),
		Router: router.DefaultRules(),
		Store:  &store.JSONL{Path: path},
		Out:    os.Stdout,
	}
	opts := runner.Options{
		Repo: *repo, Prompt: strings.Join(fs.Args(), " "), ForceAgent: *agentName,
		TestCommand: *testCmd, Timeout: *timeout, KeepBranch: *keep, Sandbox: isolate,
	}
	if !*plain && isatty.IsTerminal(os.Stdout.Fd()) && isatty.IsTerminal(os.Stdin.Fd()) {
		r.Out = io.Discard
		return runTUI(ctx, r, opts)
	}
	res, err := r.Run(ctx, opts)
	if err != nil {
		return err
	}

	fmt.Println()
	fmt.Println(res.Diff)
	o := res.Outcome
	tests := "not run"
	if o.TestsRan {
		tests = map[bool]string{true: "passed", false: "failed"}[o.TestsPass]
	}
	status := "ok"
	if o.AgentError != "" {
		status = "agent-failed"
	} else if o.TestsRan && !o.TestsPass {
		status = "tests-failed"
	}
	fmt.Printf("\nagent=%s status=%s tests=%s time=%s cost=$%.4f branch=%s\n",
		o.Agent, status, tests, time.Duration(o.DurationMS)*time.Millisecond, o.CostUSD, res.Branch)
	if f := res.Failure(); f != "" {
		return errors.New(f) // exit 1, so scripts and CI see the failure
	}
	return nil
}

// sandboxFlags adds --sandbox and --sandbox-image to fs and returns a
// function that builds the chosen sandbox once flags are parsed.
func sandboxFlags(fs *flag.FlagSet) func() (sandbox.Sandbox, error) {
	kind := fs.String("sandbox", "none", "run the agent and tests isolated: none or docker")
	image := fs.String("sandbox-image", sandbox.DefaultImage, "Docker image for --sandbox docker (build: docker build -t "+sandbox.DefaultImage+" sandbox/)")
	return func() (sandbox.Sandbox, error) {
		var mounts []string
		if *kind == "docker" {
			// Codex keeps its login in ~/.codex; Claude Code's comes from
			// CLAUDE_CODE_OAUTH_TOKEN or ANTHROPIC_API_KEY instead.
			if h, err := os.UserHomeDir(); err == nil {
				if st, err := os.Stat(filepath.Join(h, ".codex")); err == nil && st.IsDir() {
					mounts = append(mounts, filepath.Join(h, ".codex"))
				}
			}
		}
		sb, err := sandbox.New(*kind, *image, mounts)
		if err != nil {
			return nil, err
		}
		if _, none := sb.(sandbox.None); none {
			return nil, nil
		}
		return sb, nil
	}
}

// runTUI runs the task in the interactive view: live progress, then the
// diff and test result, then keep or drop.
func runTUI(parent context.Context, r *runner.Runner, opts runner.Options) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	s, err := r.Start(ctx, opts)
	if err != nil {
		return err
	}
	m := tui.New(ctx, cancel, s, opts.Prompt, s.Decision.Agent, s.Decision.Reason)
	final, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(parent)).Run()
	if err != nil {
		// The view died (or the parent was cancelled): stop the agent and
		// keep whatever it made, so nothing is lost.
		cancel()
		if _, ferr := s.Finish(context.Background()); ferr == nil {
			_ = s.Keep()
		}
		return err
	}
	fm := final.(tui.Model)
	fmt.Print(fm.View())
	if err := fm.Err(); err != nil {
		return err
	}
	if res := fm.Result(); res != nil {
		if f := res.Failure(); f != "" {
			return errors.New(f)
		}
	}
	return nil
}

func cmdEval(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("eval", flag.ExitOnError)
	agents := fs.String("agents", "claude,codex", "comma-separated agents to compare")
	timeout := fs.Duration("timeout", 20*time.Minute, "stop each agent run after this long")
	out := fs.String("out", "", "write the full report as JSON here (default ~/.switchboard/evals/)")
	sbox := sandboxFlags(fs)
	_ = fs.Parse(args) // ExitOnError: Parse exits on a bad flag
	if fs.NArg() != 1 {
		return fmt.Errorf("eval needs one suite file")
	}

	suite, err := eval.Load(fs.Arg(0))
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	base := filepath.Join(home, ".switchboard")

	names := strings.Split(*agents, ",")
	fmt.Printf("suite %s: %d tasks x %d agents\n\n", suite.Name, len(suite.Tasks), len(names))
	e := &eval.Runner{Registry: agent.Registry(), Router: router.DefaultRules()}
	isolate, err := sbox()
	if err != nil {
		return err
	}
	rep, err := e.Run(ctx, suite, eval.Options{
		Sandbox:  isolate,
		Agents:   names,
		Timeout:  *timeout,
		CacheDir: filepath.Join(base, "eval-repos"),
		Progress: func(task, ag string, r eval.Run) {
			status := "pass"
			if !r.Passed {
				status = "fail"
			}
			if r.AgentError != "" {
				status += " (" + r.AgentError + ")"
			}
			fmt.Printf("  %-24s %-8s %s  %s\n", task, ag, status, time.Duration(r.DurationMS)*time.Millisecond)
		},
	})
	if err != nil {
		return err
	}

	fmt.Println()
	rep.Summarize().Print(os.Stdout)

	path := *out
	if path == "" {
		path = filepath.Join(base, "evals", fmt.Sprintf("%s-%s.json", suite.Name, rep.At.Format("20060102-150405")))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return err
	}
	fmt.Println("\nreport:", path)
	return nil
}
