// Package verify checks an agent's work by running the repo's own tests.
package verify

import (
	"context"
	"os/exec"
	"time"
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
	if command == "" {
		return Result{Skipped: true}
	}
	start := time.Now()
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return Result{Passed: err == nil, Output: string(out), Duration: time.Since(start)}
}
