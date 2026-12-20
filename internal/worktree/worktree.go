// Package worktree gives each task its own git worktree, so an agent never
// touches the branch you are working on.
//
// The agent may write anywhere in its worktree, and in the Docker sandbox
// also in the worktree's own git metadata (<repo>/.git/worktrees/<name>).
// Switchboard then runs git on the host in that worktree (to diff, commit
// and remove it), so what the agent wrote there must never steer host git.
// Every host-side git call names the worktree's git dir, common dir and
// work tree explicitly instead of trusting the .git file and commondir the
// agent could rewrite, and first checks that the metadata files that
// redirect git are exactly as Create left them.
package worktree

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Worktree is a checkout created for one task.
type Worktree struct {
	Repo   string // the repo it was created from
	Path   string // where the agent runs
	Branch string // sb/<id>

	gitDir    string            // <common>/worktrees/<name>, recorded at Create
	commonDir string            // the repo's .git, recorded at Create
	pinned    map[string][]byte // metadata files that must not change; nil means absent
}

// ErrTampered means the worktree's git metadata was changed after Create,
// for example by the agent, so Switchboard refuses to run git on it.
var ErrTampered = errors.New("the worktree's git metadata was changed after it was created")

func git(dir string, args ...string) (string, error) {
	return gitEnv(dir, nil, args...)
}

func gitEnv(dir string, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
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
	if ref == "" || strings.HasPrefix(ref, "-") {
		return nil, fmt.Errorf("invalid ref %q: a ref cannot be empty or start with '-'", ref)
	}
	if id == "" || strings.HasPrefix(id, "-") || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return nil, fmt.Errorf("invalid worktree id %q", id)
	}
	root, err := git(repo, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	gitDir, err := git(root, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	common, err := git(root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	w := &Worktree{Repo: root, Path: filepath.Join(gitDir, "switchboard", id), Branch: "sb/" + id, commonDir: filepath.Clean(common)}
	// "--" ends the options, so a ref from an eval suite file can never be
	// read as one.
	if _, err := git(root, "worktree", "add", "-b", w.Branch, "--", w.Path, ref); err != nil {
		return nil, err
	}
	wtGit, err := git(w.Path, "rev-parse", "--absolute-git-dir")
	if err == nil {
		w.gitDir = filepath.Clean(wtGit)
		err = w.pin()
	}
	if err != nil {
		_ = w.Remove(false) // never hand out a worktree that is not pinned
		return nil, err
	}
	return w, nil
}

// pinnedFiles are the metadata files that tell git where the repo and its
// config are, or that add config. An agent that rewrites one could make
// host git read a config it wrote, which can run any command (for example
// through core.fsmonitor), or point "git worktree remove" at another folder.
func (w *Worktree) pinnedFiles() []string {
	return []string{
		filepath.Join(w.Path, ".git"),
		filepath.Join(w.gitDir, "commondir"),
		filepath.Join(w.gitDir, "gitdir"),
		filepath.Join(w.gitDir, "config.worktree"),
	}
}

// pin records the pinned files as Create left them.
func (w *Worktree) pin() error {
	w.pinned = map[string][]byte{}
	for _, p := range w.pinnedFiles() {
		b, err := readRegular(p)
		if err != nil {
			return err
		}
		w.pinned[p] = b
	}
	return nil
}

// readRegular reads p, which must be a regular file, or returns nil when p
// does not exist.
func readRegular(p string) ([]byte, error) {
	st, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", p)
	}
	b, err := os.ReadFile(p) // #nosec G304 -- a path Create chose
	if err != nil {
		return nil, err
	}
	if b == nil {
		b = []byte{}
	}
	return b, nil
}

// Check returns ErrTampered when a pinned metadata file changed since Create.
func (w *Worktree) Check() error {
	if w.pinned == nil {
		return fmt.Errorf("%w: this worktree was not made by Create", ErrTampered)
	}
	for _, p := range w.pinnedFiles() {
		want := w.pinned[p]
		got, err := readRegular(p)
		if err != nil || (got == nil) != (want == nil) || !bytes.Equal(got, want) {
			return fmt.Errorf("%w (%s); the agent's files are still in %s, but Switchboard will not run git there", ErrTampered, p, w.Path)
		}
	}
	return nil
}

// hostGit runs git in the worktree with its git dir, common dir and work
// tree given explicitly, so git never follows the .git file or commondir.
func (w *Worktree) hostGit(args ...string) (string, error) {
	if err := w.Check(); err != nil {
		return "", err
	}
	env := []string{
		"GIT_DIR=" + w.gitDir,
		"GIT_COMMON_DIR=" + w.commonDir,
		"GIT_WORK_TREE=" + w.Path,
	}
	return gitEnv(w.Path, env, args...)
}

// Diff returns the agent's changes, including new files.
func (w *Worktree) Diff() (string, error) {
	if _, err := w.hostGit("add", "-A"); err != nil {
		return "", err
	}
	// No external diff or textconv: both run programs a config names.
	return w.hostGit("diff", "--cached", "--no-ext-diff", "--no-textconv", "HEAD")
}

// Commit saves the staged changes on the task branch, so they survive Remove.
func (w *Worktree) Commit(msg string) error {
	// The agent can move the worktree's HEAD; committing then would update
	// another branch, such as main.
	head, err := w.hostGit("symbolic-ref", "-q", "HEAD")
	if err != nil {
		return err
	}
	if head != "refs/heads/"+w.Branch {
		return fmt.Errorf("the worktree's HEAD is %q, not refs/heads/%s; not committing", head, w.Branch)
	}
	if _, err := w.hostGit("add", "-A"); err != nil {
		return err
	}
	args := []string{"commit", "-q", "--no-verify", "-m", msg}
	// A fresh machine or CI runner may have no git identity. Fall back to a
	// Switchboard one so a kept change is never lost over a missing setting.
	if email, _ := w.hostGit("config", "user.email"); email == "" {
		args = append([]string{"-c", "user.name=Switchboard", "-c", "user.email=switchboard@localhost"}, args...)
	}
	_, err = w.hostGit(args...)
	return err
}

// Remove deletes the worktree. Pass keepBranch to keep sb/<id> for later.
//
// It deletes the paths Create recorded instead of asking "git worktree
// remove", which finds the folder to delete through the gitdir file the
// agent can rewrite.
func (w *Worktree) Remove(keepBranch bool) error {
	if err := os.RemoveAll(w.Path); err != nil {
		return err
	}
	if w.gitDir != "" && strings.HasPrefix(w.gitDir, filepath.Join(w.commonDir, "worktrees")+string(filepath.Separator)) {
		if err := os.RemoveAll(w.gitDir); err != nil {
			return err
		}
	}
	if _, err := git(w.Repo, "worktree", "prune"); err != nil {
		return err
	}
	if !keepBranch {
		_, err := git(w.Repo, "branch", "-D", "--", w.Branch)
		return err
	}
	return nil
}
