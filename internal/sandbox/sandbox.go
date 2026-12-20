// Package sandbox runs agent and test commands in an isolated environment.
//
// With Docker, a command runs in a throwaway container that sees only the
// task's worktree (read-write) and the repo's git data (read-only). Your home
// directory, SSH keys, cloud credentials and other repos stay outside.
package sandbox

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Sandbox turns a command into one that runs isolated.
type Sandbox interface {
	// Command returns the program and args that run bin with args in dir.
	Command(bin string, args []string, dir string) (string, []string)
	Name() string
}

// None runs commands directly on this machine.
type None struct{}

func (None) Command(bin string, args []string, _ string) (string, []string) { return bin, args }
func (None) Name() string                                                   { return "none" }

// DefaultImage is built from sandbox/Dockerfile in this repo.
const DefaultImage = "switchboard-agent:latest"

// DefaultEnv lists the variables passed into the container when they are set:
// the agents' API keys and tokens, and nothing else from your environment.
var DefaultEnv = []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "OPENAI_API_KEY", "CODEX_API_KEY"}

// Docker runs each command in a fresh container.
type Docker struct {
	Image   string
	Network string   // "bridge" by default; agents need it to reach their APIs
	Env     []string // variable names to pass through when set
	// Mounts are extra host paths to mount read-write at the same place in
	// $HOME inside the container, e.g. ~/.codex for Codex's login.
	Mounts []string
	Memory string // e.g. "4g"; empty means no limit
	CPUs   string // e.g. "2"
	// GitDir is the repo's .git directory, mounted read-only so the agent can
	// run git in its worktree without rewriting history. When empty it is
	// found from the worktree's .git file.
	GitDir string
}

func (d *Docker) Name() string { return "docker" }

// home is HOME inside the container; it is a tmpfs, so nothing persists.
const home = "/home/agent"

func (d *Docker) Command(bin string, args []string, dir string) (string, []string) {
	image := d.Image
	if image == "" {
		image = DefaultImage
	}
	network := d.Network
	if network == "" {
		network = "bridge"
	}
	a := []string{
		"run", "--rm", "-i", "--init",
		"--network", network,
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--pids-limit", "1024",
		"--tmpfs", "/tmp:exec",
		"--tmpfs", home + ":exec,uid=" + strconv.Itoa(os.Getuid()) + ",gid=" + strconv.Itoa(os.Getgid()),
		"-e", "HOME=" + home,
		// Run as you, so files the agent writes in the worktree are yours.
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
	}
	if d.Memory != "" {
		a = append(a, "--memory", d.Memory)
	}
	if d.CPUs != "" {
		a = append(a, "--cpus", d.CPUs)
	}
	wtGit := worktreeGitDir(dir)
	gitDir := d.GitDir
	if gitDir == "" && wtGit != "" {
		gitDir = filepath.Dir(filepath.Dir(wtGit)) // <gitdir>/worktrees/<name>
	}
	if gitDir != "" {
		a = append(a, "-v", gitDir+":"+gitDir+":ro")
		// The worktree's own git metadata (index, HEAD) must stay writable.
		if wtGit != "" && strings.HasPrefix(wtGit, gitDir) {
			a = append(a, "-v", wtGit+":"+wtGit)
		}
	}
	// The worktree, at the same path so git's absolute links keep working.
	a = append(a, "-v", dir+":"+dir, "-w", dir)
	// The files that tell git where the repo and its config are stay
	// read-only, mounted over the writable folders above. Switchboard runs
	// git on the host in this worktree afterwards; if the agent could point
	// these at a config it wrote, that git would run the agent's commands.
	pinned := []string{filepath.Join(dir, ".git")}
	if wtGit != "" {
		pinned = append(pinned, filepath.Join(wtGit, "commondir"), filepath.Join(wtGit, "gitdir"))
	}
	for _, p := range pinned {
		if st, err := os.Lstat(p); err == nil && st.Mode().IsRegular() {
			a = append(a, "-v", p+":"+p+":ro")
		}
	}
	for _, m := range d.Mounts {
		a = append(a, "-v", m+":"+filepath.Join(home, filepath.Base(m)))
	}
	env := d.Env
	if env == nil {
		env = DefaultEnv
	}
	for _, name := range env {
		if _, ok := os.LookupEnv(name); ok {
			a = append(a, "-e", name) // value comes from this process, not argv
		}
	}
	a = append(a, image, bin)
	return "docker", append(a, args...)
}

// worktreeGitDir reads dir/.git, which in a worktree is "gitdir: <path>".
func worktreeGitDir(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(b))
	if !strings.HasPrefix(s, "gitdir: ") {
		return ""
	}
	return strings.TrimPrefix(s, "gitdir: ")
}

// Check says whether Docker is usable and the image exists.
func (d *Docker) Check() error {
	if _, err := exec.LookPath("docker"); err != nil {
		return fmt.Errorf("--sandbox docker needs Docker installed: %w", err)
	}
	if out, err := exec.Command("docker", "info", "--format", "{{.ServerVersion}}").CombinedOutput(); err != nil {
		return fmt.Errorf("docker is installed but not running: %s", strings.TrimSpace(string(out)))
	}
	image := d.Image
	if image == "" {
		image = DefaultImage
	}
	if err := exec.Command("docker", "image", "inspect", image).Run(); err != nil {
		return fmt.Errorf("no %s image; build it with: docker build -t %s sandbox/", image, image)
	}
	return nil
}

// New returns the sandbox for a --sandbox value.
func New(kind, image string, mounts []string) (Sandbox, error) {
	switch kind {
	case "", "none":
		return None{}, nil
	case "docker":
		d := &Docker{Image: image, Mounts: mounts}
		if err := d.Check(); err != nil {
			return nil, err
		}
		return d, nil
	}
	return nil, fmt.Errorf("unknown sandbox %q (use none or docker)", kind)
}
