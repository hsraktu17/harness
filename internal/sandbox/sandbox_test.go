package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNonePassesThrough(t *testing.T) {
	bin, args := None{}.Command("claude", []string{"-p", "hi"}, "/x")
	if bin != "claude" || strings.Join(args, " ") != "-p hi" {
		t.Fatalf("got %s %v", bin, args)
	}
}

func TestDockerCommand(t *testing.T) {
	dir := t.TempDir()
	gitDir := filepath.Join(t.TempDir(), ".git")
	wtGit := filepath.Join(gitDir, "worktrees", "abc")
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+wtGit+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTHROPIC_API_KEY", "secret-value")
	t.Setenv("SOME_OTHER_SECRET", "nope")

	// GitDir is left empty: it must be found from the worktree's .git file.
	d := &Docker{Image: "img", Mounts: []string{"/h/.codex"}}
	bin, args := d.Command("claude", []string{"-p", "hi there"}, dir)
	cmd := strings.Join(args, " ")

	if bin != "docker" {
		t.Fatalf("bin = %s", bin)
	}
	for _, want := range []string{
		"run --rm -i --init",
		"--cap-drop ALL",
		"--security-opt no-new-privileges",
		"-v " + gitDir + ":" + gitDir + ":ro",
		"-v " + wtGit + ":" + wtGit,
		"-v " + dir + ":" + dir + " -w " + dir,
		"-v /h/.codex:/home/agent/.codex",
		"-e ANTHROPIC_API_KEY",
		"img claude -p hi there",
	} {
		if !strings.Contains(cmd, want) {
			t.Errorf("missing %q in\n%s", want, cmd)
		}
	}
	if strings.Contains(cmd, "secret-value") {
		t.Error("a secret value must never be put in argv")
	}
	if strings.Contains(cmd, "SOME_OTHER_SECRET") {
		t.Error("only allowlisted variables may pass into the container")
	}
	// The files that redirect git are mounted read-only over the
	// writable worktree and per-worktree git dir.
	if err := os.MkdirAll(wtGit, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"commondir", "gitdir"} {
		if err := os.WriteFile(filepath.Join(wtGit, f), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, args = d.Command("claude", []string{"-p", "hi there"}, dir)
	cmd = strings.Join(args, " ")
	for _, p := range []string{filepath.Join(dir, ".git"), filepath.Join(wtGit, "commondir"), filepath.Join(wtGit, "gitdir")} {
		if !strings.Contains(cmd, "-v "+p+":"+p+":ro") {
			t.Errorf("%s is not mounted read-only in\n%s", p, cmd)
		}
	}
	// The prompt must stay one argument after the image.
	if args[len(args)-1] != "hi there" {
		t.Errorf("last arg = %q", args[len(args)-1])
	}
}

func TestNewRejectsUnknown(t *testing.T) {
	if _, err := New("vm", "", nil); err == nil {
		t.Fatal("want an error for an unknown sandbox")
	}
	if s, err := New("none", "", nil); err != nil || s.Name() != "none" {
		t.Fatalf("none: %v %v", s, err)
	}
}
