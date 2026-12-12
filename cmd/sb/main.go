// Command sb is the Switchboard CLI.
//
//	sb run [--agent claude|codex|fake] [--test "go test ./..."] "<task>"
//	sb route "<task>"
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/hsraktu17/switchboard/internal/agent"
	"github.com/hsraktu17/switchboard/internal/router"
	"github.com/hsraktu17/switchboard/internal/runner"
	"github.com/hsraktu17/switchboard/internal/store"
)

var version = "dev"

func usage() {
	fmt.Fprint(os.Stderr, `Switchboard routes coding tasks between Claude Code and Codex.

Usage:
  sb run [flags] "<task>"   route the task, run the agent in a worktree, test it
  sb route "<task>"         print which agent would get the task and why
  sb version

Run "sb run -h" for flags.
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
	fs.Parse(args)
	if fs.NArg() == 0 {
		return fmt.Errorf("run needs a task")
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
	res, err := r.Run(ctx, runner.Options{
		Repo: *repo, Prompt: strings.Join(fs.Args(), " "), ForceAgent: *agentName,
		TestCommand: *testCmd, Timeout: *timeout, KeepBranch: *keep,
	})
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
	fmt.Printf("\nagent=%s tests=%s time=%s cost=$%.4f branch=%s\n",
		o.Agent, tests, time.Duration(o.DurationMS)*time.Millisecond, o.CostUSD, res.Branch)
	return nil
}
