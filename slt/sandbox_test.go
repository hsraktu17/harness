//go:build slt

package slt

import (
	"fmt"
	"os/exec"
	"testing"

	"github.com/Swiggy/grill"
)

const mockImage = "switchboard-slt-mock:latest"

// dockerReady skips the test when Docker is not running here.
func dockerReady(t *testing.T) {
	t.Helper()
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("docker is not running; skipping sandbox tests")
	}
}

// buildMockImage is a Grill stub: the mock CLIs in a small image.
func buildMockImage() grill.Stub {
	return grill.StubFunc(func() error {
		cmd := exec.Command("docker", "build", "-q", "-t", mockImage, "-f", "testdata/sandbox/Dockerfile", "testdata")
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("docker build: %v: %s", err, out)
		}
		return nil
	})
}

func TestSandbox(t *testing.T) {
	dockerReady(t)
	boxed, onHost, noImage, evalBoxed := newEnv(t), newEnv(t), newEnv(t), newEnv(t)
	secrets := []string{"ANTHROPIC_API_KEY=slt-key", "SLT_OTHER_SECRET=do-not-pass"}

	grill.Run(t, []grill.TestCase{
		{
			Name:  "--sandbox docker hides the host and passes only agent keys",
			Stubs: []grill.Stub{buildMockImage(), boxed.Setup(secrets...)},
			// The test command also runs in the sandbox, so it can't see the host file either.
			Action: boxed.Sb("run", "--sandbox", "docker", "--sandbox-image", mockImage,
				"--test", "test -f CLAUDE_MOCK.md && ! test -e "+hostSecret, "fix the bug in the note"),
			Assertions: []grill.Assertion{
				grill.AssertOutput(0),
				boxed.StdoutContains("Writing the note", "status=ok", "tests=passed"),
				boxed.BranchHasFile("CLAUDE_MOCK.md"),
				boxed.BranchFileContains("SANDBOX_PROBE.txt",
					"host-secret: hidden", "api-key: passed", "other-env: hidden", "git: works"),
				boxed.RepoUntouched(),
			},
			Cleaners: []grill.Cleaner{boxed.Cleanup()},
		},
		{
			Name:   "without a sandbox the same agent can see the host",
			Stubs:  []grill.Stub{onHost.Setup(secrets...)},
			Action: onHost.Sb("run", "fix the bug in the note"),
			Assertions: []grill.Assertion{
				grill.AssertOutput(0),
				onHost.BranchFileContains("SANDBOX_PROBE.txt", "host-secret: visible", "other-env: leaked"),
			},
			Cleaners: []grill.Cleaner{onHost.Cleanup()},
		},
		{
			Name:   "a missing sandbox image stops the run before it starts",
			Stubs:  []grill.Stub{noImage.Setup()},
			Action: noImage.Sb("run", "--sandbox", "docker", "--sandbox-image", "switchboard-slt-no-such-image:0", "fix the bug"),
			Assertions: []grill.Assertion{
				grill.AssertOutput(1),
				noImage.StderrContains("docker build -t switchboard-slt-no-such-image:0 sandbox/"),
				noImage.MockNotCalled("claude"),
				noImage.NoSbBranch(),
			},
			Cleaners: []grill.Cleaner{noImage.Cleanup()},
		},
		{
			Name:  "sb eval runs agents and tests in the sandbox too",
			Stubs: []grill.Stub{evalBoxed.Setup(), writeSuite(evalBoxed)},
			Action: func() interface{} {
				return evalBoxed.Sb("eval", "--sandbox", "docker", "--sandbox-image", mockImage,
					"--agents", "claude,codex", "--out", evalBoxed.root+"/report.json", evalBoxed.root+"/suite.json")()
			},
			Assertions: []grill.Assertion{
				grill.AssertOutput(0),
				evalBoxed.StdoutContains("claude-note", "codex-note", "router picked an agent that passed: 2/2"),
				evalBoxed.RepoUntouched(),
			},
			Cleaners: []grill.Cleaner{evalBoxed.Cleanup()},
		},
	})
}
