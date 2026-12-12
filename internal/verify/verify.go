// Package verify checks an agent's work by running the repo's own tests.
package verify

import (
	"context"
	"os/exec"
	"time"

	"github.com/hsraktu17/harness/internal/sandbox"
)

// Result is the outcome of one verification run.
type Result struct {
	Passed   bool
	Output   string
	Duration time.Duration
	Skipped  bool
}

// Run executes command with sh -c inside dir. An empty command is skipped.
func Run(ctx context.Context, dir, command string) Result {
	return RunIn(ctx, nil, dir, command)
}

// RunIn is Run inside a sandbox (nil runs directly). The tests run code the
// agent wrote, so they get the same isolation as the agent.
func RunIn(ctx context.Context, sb sandbox.Sandbox, dir, command string) Result {
	if command == "" {
		return Result{Skipped: true}
	}
	start := time.Now()
	bin, args := "sh", []string{"-c", command}
	if sb != nil {
		bin, args = sb.Command(bin, args, dir)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return Result{Passed: err == nil, Output: string(out), Duration: time.Since(start)}
}
