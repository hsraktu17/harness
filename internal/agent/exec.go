package agent

import (
	"bufio"
	"context"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

// lineParser turns one line of a CLI's JSON stream into zero or more events.
type lineParser func(line string) []Event

// runCLI starts name with args in dir and streams parsed events. The process
// is stopped when ctx is cancelled or the task timeout passes.
func runCLI(ctx context.Context, task Task, dir, name string, args []string, parse lineParser) (<-chan Event, error) {
	cancel := func() {}
	if task.Timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, task.Timeout)
	}

	bin, argv := name, args
	if task.Sandbox != nil {
		bin, argv = task.Sandbox.Command(name, args, dir)
	}
	cmd := exec.CommandContext(ctx, bin, argv...)
	cmd.Dir = dir
	// Ask the agent to stop gracefully before it is killed.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGINT) }
	cmd.WaitDelay = 10 * time.Second

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start %s: %w", name, err)
	}

	out := make(chan Event, 64)
	go func() {
		defer close(out)
		defer cancel()
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
		for sc.Scan() {
			for _, ev := range parse(sc.Text()) {
				out <- ev
			}
		}
		if err := cmd.Wait(); err != nil {
			out <- Event{Kind: EventError, Text: fmt.Sprintf("%s exited: %v", name, err)}
		}
	}()
	return out, nil
}
