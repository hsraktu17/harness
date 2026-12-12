// Package worktree gives each task its own git worktree, so an agent never
// touches the branch you are working on.
package worktree

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// Worktree is a checkout created for one task.
type Worktree struct {
	Repo   string // the repo it was created from
	Path   string // where the agent runs
	Branch string // sb/<id>
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// Create adds a worktree for task id on a new branch sb/<id> from HEAD.
// It lives in <repo>/.git/switchboard/<id> so it never shows up in the repo.
func Create(repo, id string) (*Worktree, error) { return CreateAt(repo, id, "HEAD") }

// CreateAt is Create starting from ref (a commit, tag or branch).
func CreateAt(repo, id, ref string) (*Worktree, error) {
	root, err := git(repo, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	gitDir, err := git(root, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	w := &Worktree{Repo: root, Path: filepath.Join(gitDir, "switchboard", id), Branch: "sb/" + id}
	if _, err := git(root, "worktree", "add", "-b", w.Branch, w.Path, ref); err != nil {
		return nil, err
	}
	return w, nil
}

// Diff returns the agent's changes, including new files.
func (w *Worktree) Diff() (string, error) {
	if _, err := git(w.Path, "add", "-A"); err != nil {
		return "", err
	}
	return git(w.Path, "diff", "--cached", "HEAD")
}

// Commit saves the staged changes on the task branch, so they survive Remove.
func (w *Worktree) Commit(msg string) error {
	if _, err := git(w.Path, "add", "-A"); err != nil {
		return err
	}
	args := []string{"commit", "-q", "--no-verify", "-m", msg}
	// A fresh machine or CI runner may have no git identity. Fall back to a
	// Switchboard one so a kept change is never lost over a missing setting.
	if email, _ := git(w.Path, "config", "user.email"); email == "" {
		args = append([]string{"-c", "user.name=Switchboard", "-c", "user.email=switchboard@localhost"}, args...)
	}
	_, err := git(w.Path, args...)
	return err
}

// Remove deletes the worktree. Pass keepBranch to keep sb/<id> for later.
func (w *Worktree) Remove(keepBranch bool) error {
	if _, err := git(w.Repo, "worktree", "remove", "--force", w.Path); err != nil {
		return err
	}
	if !keepBranch {
		_, err := git(w.Repo, "branch", "-D", w.Branch)
		return err
	}
	return nil
}
