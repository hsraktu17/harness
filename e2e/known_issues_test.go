//go:build e2e

package e2e

import (
	"os"
	"testing"
	"time"
)

// TestKnownIssue_SameSecondRunsCollide documents a real bug, so it is skipped
// unless E2E_KNOWN_ISSUES=1.
//
// sb run names each task by a per-second UTC timestamp
// (internal/runner/runner.go: id := time.Now().UTC().Format("20060102-150405"))
// and creates branch sb/<id> with `git worktree add -b`. A kept run leaves that
// branch behind, so a second run in the same repo within the same second fails
// with "fatal: a branch named 'sb/<id>' already exists" (exit 1). Scripts that
// run sb in a loop, or two runs started together, hit this.
//
// Reproduce: in any repo, run
//
//	sb run --plain --agent fake one; sb run --plain --agent fake two
//
// Both runs should succeed on distinct branches.
func TestKnownIssue_SameSecondRunsCollide(t *testing.T) {
	if os.Getenv("E2E_KNOWN_ISSUES") != "1" {
		t.Skip("known issue: task ids are per-second timestamps; set E2E_KNOWN_ISSUES=1 to run")
	}
	w := newWorld(t)
	// Start just after a second boundary so both runs share the second.
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second + 20*time.Millisecond)))

	out1, err1, code1 := w.sb("run", "--plain", "--agent", "fake", "first")
	out2, err2, code2 := w.sb("run", "--plain", "--agent", "fake", "second")
	if code1 != 0 {
		t.Fatalf("first run: exit %d\n%s\n%s", code1, out1, err1)
	}
	if code2 != 0 {
		t.Fatalf("second run in the same second failed: exit %d\n%s", code2, err2)
	}
	if s1, s2 := parseSummary(t, out1), parseSummary(t, out2); s1.Branch == s2.Branch {
		t.Errorf("both runs used branch %s", s1.Branch)
	}
	if n := len(w.sbBranches()); n != 2 {
		t.Errorf("want 2 sb branches, got %d", n)
	}
}
