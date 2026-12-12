package verify

import (
	"context"
	"testing"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	if r := Run(context.Background(), dir, "true"); !r.Passed {
		t.Fatalf("true should pass: %+v", r)
	}
	if r := Run(context.Background(), dir, "exit 3"); r.Passed {
		t.Fatalf("exit 3 should fail: %+v", r)
	}
	if r := Run(context.Background(), dir, ""); !r.Skipped {
		t.Fatalf("empty command should be skipped: %+v", r)
	}
}
