package verify

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// prefixSandbox runs every command through env, with a marker variable set,
// so a test can see that the command went through the sandbox.
type prefixSandbox struct{ called bool }

func (p *prefixSandbox) Command(bin string, args []string, _ string) (string, []string) {
	p.called = true
	return "env", append([]string{"SANDBOXED=yes", bin}, args...)
}

func (p *prefixSandbox) Name() string { return "prefix" }

func TestRunInUsesTheSandbox(t *testing.T) {
	sb := &prefixSandbox{}
	r := RunIn(context.Background(), sb, t.TempDir(), `test "$SANDBOXED" = yes && echo inside`)
	if !sb.called || !r.Passed || !strings.Contains(r.Output, "inside") {
		t.Fatalf("called=%v result=%+v", sb.called, r)
	}
}

func TestRunInSkipsEmptyCommandWithoutTheSandbox(t *testing.T) {
	sb := &prefixSandbox{}
	if r := RunIn(context.Background(), sb, t.TempDir(), ""); !r.Skipped || sb.called {
		t.Fatalf("an empty command should be skipped before the sandbox: %+v called=%v", r, sb.called)
	}
}

func TestRunCapturesOutputAndRunsInDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "marker"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r := Run(context.Background(), dir, "test -f marker && echo out && echo err >&2")
	if !r.Passed || !strings.Contains(r.Output, "out") || !strings.Contains(r.Output, "err") {
		t.Fatalf("got %+v", r)
	}
	if r.Duration <= 0 {
		t.Fatalf("duration %s", r.Duration)
	}
}

func TestRunStopsAtDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	r := Run(ctx, t.TempDir(), "exec sleep 30")
	if r.Passed {
		t.Fatal("a test command stopped at the deadline must not pass")
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("took %s", took)
	}
}
