package sandbox

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeDocker puts a docker script first on PATH. It answers "docker info"
// unless FAKE_DOCKER_DOWN is set, and "docker image inspect X" only when X is
// in FAKE_DOCKER_IMAGES. Every call is logged to the returned file.
func fakeDocker(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "calls")
	script := `#!/bin/sh
echo "$@" >> "$FAKE_DOCKER_LOG"
case "$1" in
info)
  if [ -n "$FAKE_DOCKER_DOWN" ]; then echo "Cannot connect to the Docker daemon"; exit 1; fi
  echo 27.0.0 ;;
image)
  for i in $FAKE_DOCKER_IMAGES; do [ "$i" = "$3" ] && exit 0; done
  echo "No such image: $3" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DOCKER_LOG", log)
	t.Setenv("FAKE_DOCKER_DOWN", "")
	t.Setenv("FAKE_DOCKER_IMAGES", DefaultImage)
	return log
}

func TestDockerName(t *testing.T) {
	if n := (&Docker{}).Name(); n != "docker" {
		t.Fatalf("Name() = %q", n)
	}
}

func TestCheckWithoutDocker(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // nothing on it
	err := (&Docker{}).Check()
	if err == nil || !strings.Contains(err.Error(), "needs Docker installed") {
		t.Fatalf("got %v", err)
	}
}

func TestCheckDockerNotRunning(t *testing.T) {
	fakeDocker(t)
	t.Setenv("FAKE_DOCKER_DOWN", "1")
	err := (&Docker{}).Check()
	if err == nil || !strings.Contains(err.Error(), "not running") || !strings.Contains(err.Error(), "Cannot connect") {
		t.Fatalf("want a not-running error with Docker's message, got %v", err)
	}
}

func TestCheckMissingImageSaysHowToBuildIt(t *testing.T) {
	fakeDocker(t)
	t.Setenv("FAKE_DOCKER_IMAGES", "")
	err := (&Docker{}).Check()
	if err == nil || !strings.Contains(err.Error(), "docker build -t "+DefaultImage) {
		t.Fatalf("got %v", err)
	}
	err = (&Docker{Image: "mine:1"}).Check()
	if err == nil || !strings.Contains(err.Error(), "mine:1") {
		t.Fatalf("the error should name the image asked for, got %v", err)
	}
}

func TestCheckPassesAndInspectsTheRightImage(t *testing.T) {
	log := fakeDocker(t)
	t.Setenv("FAKE_DOCKER_IMAGES", "custom:2")
	if err := (&Docker{Image: "custom:2"}).Check(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "image inspect custom:2") {
		t.Fatalf("docker calls:\n%s", b)
	}
}

func TestNewDocker(t *testing.T) {
	fakeDocker(t)
	sb, err := New("docker", "", []string{"/h/.codex"})
	if err != nil {
		t.Fatal(err)
	}
	d, ok := sb.(*Docker)
	if !ok || d.Name() != "docker" || !slices.Equal(d.Mounts, []string{"/h/.codex"}) {
		t.Fatalf("New returned %#v", sb)
	}

	t.Setenv("FAKE_DOCKER_DOWN", "1")
	if sb, err := New("docker", "", nil); err == nil || sb != nil {
		t.Fatalf("New should refuse a Docker that is not running, got %v, %v", sb, err)
	}
}

func TestNewEmptyKindIsNone(t *testing.T) {
	sb, err := New("", "ignored", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := sb.(None); !ok {
		t.Fatalf("New(\"\") = %#v, want None", sb)
	}
}

func TestNewUnknownNamesTheChoices(t *testing.T) {
	_, err := New("firecracker", "", nil)
	if err == nil || !strings.Contains(err.Error(), "firecracker") || !strings.Contains(err.Error(), "docker") {
		t.Fatalf("got %v", err)
	}
}

// pairs reports whether args holds flag followed by value.
func pairs(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

func TestDockerCommandDefaultsAndLimits(t *testing.T) {
	dir := t.TempDir() // not a worktree: no .git file
	for _, k := range DefaultEnv {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	_, args := (&Docker{}).Command("codex", []string{"exec"}, dir)
	if !pairs(args, "--network", "bridge") {
		t.Errorf("default network should be bridge: %q", args)
	}
	if i := slices.Index(args, DefaultImage); i < 0 || args[i+1] != "codex" {
		t.Errorf("default image should run the CLI: %q", args)
	}
	if slices.Contains(args, "--memory") || slices.Contains(args, "--cpus") {
		t.Errorf("no limits were asked for: %q", args)
	}
	if n := strings.Count(" "+strings.Join(args, " ")+" ", " -e "); n != 1 || !pairs(args, "-e", "HOME=/home/agent") {
		t.Errorf("with no API keys set only HOME goes in: %q", args)
	}
	for _, a := range args {
		if strings.HasSuffix(a, ":ro") {
			t.Errorf("with no git data there is nothing to mount read-only, got %q", a)
		}
	}

	_, args = (&Docker{Image: "i", Network: "none", Memory: "4g", CPUs: "2"}).Command("codex", nil, dir)
	for _, p := range [][2]string{{"--network", "none"}, {"--memory", "4g"}, {"--cpus", "2"}} {
		if !pairs(args, p[0], p[1]) {
			t.Errorf("missing %s %s in %q", p[0], p[1], args)
		}
	}
}

func TestDockerCommandPassesOnlyChosenEnv(t *testing.T) {
	t.Setenv("MY_TOKEN", "v")
	t.Setenv("ANTHROPIC_API_KEY", "v")
	_, args := (&Docker{Env: []string{"MY_TOKEN", "UNSET_VAR_FOR_TEST"}}).Command("claude", nil, t.TempDir())
	if !pairs(args, "-e", "MY_TOKEN") {
		t.Errorf("MY_TOKEN should pass through: %q", args)
	}
	if pairs(args, "-e", "ANTHROPIC_API_KEY") {
		t.Errorf("an explicit Env replaces the default list: %q", args)
	}
	if slices.Contains(args, "UNSET_VAR_FOR_TEST") {
		t.Errorf("an unset variable should not be passed: %q", args)
	}
}

func TestDockerCommandExplicitGitDir(t *testing.T) {
	dir := t.TempDir()
	gitDir := filepath.Join(t.TempDir(), "repo.git")
	_, args := (&Docker{GitDir: gitDir}).Command("claude", nil, dir)
	if !pairs(args, "-v", gitDir+":"+gitDir+":ro") {
		t.Fatalf("GitDir should be mounted read-only: %q", args)
	}
}

// A worktree whose metadata lives outside the git dir (it was moved, or the
// .git file was edited) must not get that outside folder mounted writable.
func TestDockerCommandIgnoresWorktreeGitOutsideGitDir(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+outside+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitDir := filepath.Join(t.TempDir(), "repo.git")
	_, args := (&Docker{GitDir: gitDir}).Command("claude", nil, dir)
	if pairs(args, "-v", outside+":"+outside) {
		t.Fatalf("a worktree git dir outside GitDir must not be mounted writable: %q", args)
	}
}

func TestWorktreeGitDir(t *testing.T) {
	if got := worktreeGitDir(t.TempDir()); got != "" {
		t.Errorf("no .git file: got %q", got)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("not a gitdir line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := worktreeGitDir(dir); got != "" {
		t.Errorf("a .git file without gitdir: got %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("  gitdir: /r/.git/worktrees/x  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := worktreeGitDir(dir); got != "/r/.git/worktrees/x" {
		t.Errorf("got %q", got)
	}
	// A normal checkout has a .git folder, not a file.
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := worktreeGitDir(repo); got != "" {
		t.Errorf(".git folder: got %q", got)
	}
}
