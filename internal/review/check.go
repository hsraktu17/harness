package review

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Status is how a check ended.
type Status string

const (
	Pass  Status = "pass"  // ran and found nothing
	Fail  Status = "fail"  // ran and found something
	Skip  Status = "skip"  // could not run here (tool missing, no network)
	Error Status = "error" // the check itself broke
)

// Result is what one check produced.
type Result struct {
	Check    string        `json:"check"`
	Status   Status        `json:"status"`
	Note     string        `json:"note,omitempty"` // why it skipped or errored
	Findings []Finding     `json:"findings,omitempty"`
	Duration time.Duration `json:"duration_ns"`
}

// Env is what every check sees.
type Env struct {
	Repo    string   // repo root, absolute
	Base    string   // git ref the change is compared with; "" reviews everything
	Changed []string // files changed since Base, relative to Repo
	// FuzzTime is how long each fuzz target runs.
	FuzzTime time.Duration
	// Env is extra environment for commands, as KEY=VALUE.
	Env []string
	// MaxOutput caps how much of a command's output is kept.
	MaxOutput int
}

// Check is one step of the review.
type Check interface {
	Name() string
	// Describe says in one line what the check looks for.
	Describe() string
	Run(ctx context.Context, env *Env) Result
}

// ErrToolMissing marks a check that could not find its tool.
var ErrToolMissing = errors.New("tool not installed")

// cmdOut is the result of running a command.
type cmdOut struct {
	Stdout, Stderr string
	Code           int
	Err            error // start failure or context end, not a non-zero exit
}

// Combined is stdout then stderr.
func (o cmdOut) Combined() string {
	switch {
	case o.Stderr == "":
		return o.Stdout
	case o.Stdout == "":
		return o.Stderr
	}
	return o.Stdout + "\n" + o.Stderr
}

// capBuffer keeps the first max bytes written and counts the rest, so a
// runaway command cannot fill memory.
type capBuffer struct {
	buf     bytes.Buffer
	max     int
	dropped int
}

func (c *capBuffer) Write(p []byte) (int, error) {
	room := c.max - c.buf.Len()
	if room <= 0 {
		c.dropped += len(p)
		return len(p), nil
	}
	if len(p) > room {
		c.buf.Write(p[:room])
		c.dropped += len(p) - room
		return len(p), nil
	}
	return c.buf.Write(p)
}

func (c *capBuffer) String() string {
	if c.dropped > 0 {
		return c.buf.String() + fmt.Sprintf("\n[... %d more bytes not kept]", c.dropped)
	}
	return c.buf.String()
}

// run executes name with args in env.Repo. A non-zero exit is not an error;
// callers read Code.
func run(ctx context.Context, env *Env, name string, args ...string) cmdOut {
	path, err := exec.LookPath(name)
	if err != nil {
		return cmdOut{Code: -1, Err: fmt.Errorf("%s: %w", name, ErrToolMissing)}
	}
	max := env.MaxOutput
	if max <= 0 {
		max = 8 << 20
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = env.Repo
	cmd.Env = append(os.Environ(), env.Env...)
	cmd.WaitDelay = 5 * time.Second
	stdout, stderr := &capBuffer{max: max}, &capBuffer{max: max}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = cmd.Run()
	out := cmdOut{Stdout: stdout.String(), Stderr: stderr.String()}
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit) && ctx.Err() == nil:
		out.Code = exit.ExitCode()
	default:
		out.Code = -1
		out.Err = err
		if ctx.Err() != nil {
			out.Err = fmt.Errorf("%s stopped: %w", name, ctx.Err())
		}
	}
	return out
}

// tail returns the last n lines of s, for findings that quote output.
func tail(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = append([]string{fmt.Sprintf("[... %d earlier lines]", len(lines)-n)}, lines[len(lines)-n:]...)
	}
	return strings.Join(lines, "\n")
}

// skipped is the Result for a check that cannot run here.
func skipped(name, note string) Result { return Result{Check: name, Status: Skip, Note: note} }

// broke is the Result for a check that failed to run at all.
func broke(name string, err error) Result {
	if errors.Is(err, ErrToolMissing) {
		return skipped(name, err.Error())
	}
	return Result{Check: name, Status: Error, Note: err.Error()}
}

// finish sets Status from the findings.
func finish(r Result) Result {
	if r.Status == "" {
		r.Status = Pass
		if len(r.Findings) > 0 {
			r.Status = Fail
		}
	}
	for i := range r.Findings {
		r.Findings[i].Check = r.Check
	}
	return r
}
