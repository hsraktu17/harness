package worktree

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests act as an agent that can write in its worktree and in the
// worktree's own git metadata, which is what the Docker sandbox exposes,
// and check that host-side git never runs what the agent planted.

// evilGitDir builds a git dir under parent whose config runs marker-making
// commands through core.fsmonitor, the way an attacker would.
func evilGitDir(t *testing.T, repo, parent, marker string) string {
	t.Helper()
	evil := filepath.Join(parent, "evil")
	common := filepath.Join(repo, ".git")
	if err := os.MkdirAll(evil, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"objects", "refs"} {
		if err := os.Symlink(filepath.Join(common, d), filepath.Join(evil, d)); err != nil {
			t.Fatal(err)
		}
	}
	head, err := os.ReadFile(filepath.Join(common, "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evil, "HEAD"), head, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := "[core]\n\trepositoryformatversion = 0\n\tfsmonitor = \"touch " + marker + "; false\"\n"
	if err := os.WriteFile(filepath.Join(evil, "config"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return evil
}

func assertNoMarker(t *testing.T, marker string) {
	t.Helper()
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("host git ran a command the agent planted")
	}
}

func TestTamperedCommondirDoesNotRunAgentCommand(t *testing.T) {
	repo := initRepo(t)
	w, err := Create(repo, "commondir")
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "pwned")
	evil := evilGitDir(t, repo, w.Path, marker)
	if err := os.WriteFile(filepath.Join(w.gitDir, "commondir"), []byte(evil+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Diff(); !errors.Is(err, ErrTampered) {
		t.Errorf("Diff = %v, want ErrTampered", err)
	}
	if err := w.Commit("x"); !errors.Is(err, ErrTampered) {
		t.Errorf("Commit = %v, want ErrTampered", err)
	}
	assertNoMarker(t, marker)
	if err := w.Remove(false); err != nil {
		t.Fatal(err)
	}
	assertNoMarker(t, marker)
}

func TestTamperedDotGitFileDoesNotRunAgentCommand(t *testing.T) {
	repo := initRepo(t)
	w, err := Create(repo, "dotgit")
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "pwned")
	evil := evilGitDir(t, repo, w.Path, marker)
	if err := os.WriteFile(filepath.Join(w.Path, ".git"), []byte("gitdir: "+evil+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Diff(); !errors.Is(err, ErrTampered) {
		t.Errorf("Diff = %v, want ErrTampered", err)
	}
	if err := w.Commit("x"); !errors.Is(err, ErrTampered) {
		t.Errorf("Commit = %v, want ErrTampered", err)
	}
	assertNoMarker(t, marker)
	if err := w.Remove(false); err != nil {
		t.Fatal(err)
	}
	assertNoMarker(t, marker)
}

func TestDotGitReplacedBySymlinkIsRefused(t *testing.T) {
	repo := initRepo(t)
	w, err := Create(repo, "symlink")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Remove(false) }()
	dotgit := filepath.Join(w.Path, ".git")
	b, _ := os.ReadFile(dotgit)
	target := filepath.Join(t.TempDir(), "same-content")
	if err := os.WriteFile(target, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dotgit); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, dotgit); err != nil {
		t.Fatal(err)
	}
	if err := w.Check(); !errors.Is(err, ErrTampered) {
		t.Errorf("Check = %v, want ErrTampered for a symlinked .git file", err)
	}
}

func TestNewConfigWorktreeIsRefused(t *testing.T) {
	repo := initRepo(t)
	w, err := Create(repo, "cfgwt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Remove(false) }()
	if err := os.WriteFile(filepath.Join(w.gitDir, "config.worktree"), []byte("[core]\n\tfsmonitor = \"true\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Diff(); !errors.Is(err, ErrTampered) {
		t.Errorf("Diff = %v, want ErrTampered", err)
	}
}

func TestTamperedGitdirCannotRedirectRemove(t *testing.T) {
	repo := initRepo(t)
	w, err := Create(repo, "gitdir")
	if err != nil {
		t.Fatal(err)
	}
	// A folder outside the worktree that "git worktree remove" would delete
	// if it trusted the gitdir file.
	victim := t.TempDir()
	if err := os.WriteFile(filepath.Join(victim, "precious.txt"), []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(victim, ".git"), []byte("gitdir: "+w.gitDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.gitDir, "gitdir"), []byte(filepath.Join(victim, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.Remove(false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(victim, "precious.txt")); err != nil {
		t.Fatalf("Remove deleted a folder outside the worktree: %v", err)
	}
	if _, err := os.Stat(w.Path); !os.IsNotExist(err) {
		t.Errorf("the worktree is still there: %v", err)
	}
	if out, _ := git(repo, "worktree", "list"); strings.Count(out, "\n") != 0 {
		t.Errorf("git still lists the worktree:\n%s", out)
	}
	if out, _ := git(repo, "branch", "--list", w.Branch); out != "" {
		t.Errorf("branch %s survived Remove(false)", w.Branch)
	}
}

func TestCommitRefusesMovedHEAD(t *testing.T) {
	repo := initRepo(t)
	mainBefore, err := git(repo, "rev-parse", "main")
	if err != nil {
		t.Fatal(err)
	}
	w, err := Create(repo, "head")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Remove(false) }()
	if err := os.WriteFile(filepath.Join(w.Path, "x.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The agent points the worktree at main, hoping its change lands there.
	if err := os.WriteFile(filepath.Join(w.gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.Commit("sneaky"); err == nil || !strings.Contains(err.Error(), "HEAD") {
		t.Fatalf("Commit = %v, want a refusal about HEAD", err)
	}
	if after, _ := git(repo, "rev-parse", "main"); after != mainBefore {
		t.Fatal("main moved")
	}
}

func TestCreateAtRejectsOptionLikeRefAndID(t *testing.T) {
	repo := initRepo(t)
	for _, ref := range []string{"--orphan", "-b", ""} {
		if _, err := CreateAt(repo, "r", ref); err == nil {
			t.Errorf("CreateAt accepted ref %q", ref)
		}
	}
	for _, id := range []string{"", "-x", "a/b", "..", `a\b`} {
		if _, err := Create(repo, id); err == nil {
			t.Errorf("Create accepted id %q", id)
		}
	}
	if out, _ := git(repo, "worktree", "list"); strings.Count(out, "\n") != 0 {
		t.Errorf("a refused Create left a worktree:\n%s", out)
	}
}

func TestCheckOnUnpinnedWorktree(t *testing.T) {
	w := &Worktree{Path: t.TempDir()}
	if err := w.Check(); !errors.Is(err, ErrTampered) {
		t.Errorf("Check on a hand-made Worktree = %v", err)
	}
}
