package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// writeScript writes an executable shell script and returns its path.
func writeScript(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cli")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func collect(t *testing.T, ch <-chan Event) []Event {
	t.Helper()
	var evs []Event
	timeout := time.After(30 * time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return evs
			}
			evs = append(evs, ev)
		case <-timeout:
			t.Fatal("the event channel was never closed")
		}
	}
}

func kinds(evs []Event) []EventKind {
	var ks []EventKind
	for _, e := range evs {
		ks = append(ks, e.Kind)
	}
	return ks
}

func TestRegistryNamesMatchKeys(t *testing.T) {
	reg := Registry()
	for _, name := range []string{"claude", "codex", "fake"} {
		a, ok := reg[name]
		if !ok {
			t.Fatalf("registry has no %q agent", name)
		}
		if a.Name() != name {
			t.Errorf("registry[%q].Name() = %q", name, a.Name())
		}
	}
	if len(reg) != 3 {
		t.Errorf("registry has %d agents, want 3", len(reg))
	}
}

func TestArgsCarryPromptAndSettings(t *testing.T) {
	prompt := "fix the bug in main.go"
	c := NewClaude()
	args := c.Args(prompt)
	if !slices.Contains(args, prompt) {
		t.Fatalf("claude args %q do not carry the prompt as one argument", args)
	}
	if !slices.Contains(args, "stream-json") {
		t.Errorf("claude args %q do not ask for stream-json", args)
	}
	for _, tool := range c.AllowedTools {
		if !slices.Contains(args, tool) {
			t.Errorf("claude args %q do not allow %s", args, tool)
		}
	}

	x := NewCodex()
	args = x.Args(prompt)
	if !slices.Contains(args, prompt) || args[0] != "exec" || !slices.Contains(args, "--json") {
		t.Fatalf("codex args %q", args)
	}
	if i := slices.Index(args, "--sandbox"); i < 0 || i+1 >= len(args) || args[i+1] != "workspace-write" {
		t.Errorf("codex args %q do not keep its own sandbox at workspace-write", args)
	}
}

func TestParseClaudeEdges(t *testing.T) {
	cases := []struct {
		line string
		want []EventKind
	}{
		{`{"type":"result","is_error":true,"result":"rate limited","total_cost_usd":0.01}`, []EventKind{EventError}},
		{`{"type":"system","subtype":"init"}`, nil},
		{`{"type":"user","message":{"content":[{"type":"tool_result"}]}}`, nil},
		{`{"type":"assistant","message":{"content":[{"type":"thinking"}]}}`, nil},
		{`not json at all`, []EventKind{EventRaw}},
	}
	for _, c := range cases {
		got := kinds(parseClaudeLine(c.line))
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.line, got, c.want)
		}
	}
	evs := parseClaudeLine(`{"type":"result","is_error":true,"result":"rate limited","total_cost_usd":0.01}`)
	if evs[0].Text != "rate limited" || evs[0].CostUSD != 0.01 {
		t.Errorf("an error result should keep its text and cost: %+v", evs[0])
	}
	if raw := parseClaudeLine("garbage")[0]; raw.Raw != "garbage" {
		t.Errorf("a raw event should keep the line: %+v", raw)
	}
}

func TestParseCodexEdges(t *testing.T) {
	cases := []struct {
		line string
		want []EventKind
		text string
	}{
		{`{"type":"error","message":"stream disconnected"}`, []EventKind{EventError}, "stream disconnected"},
		{`{"type":"item.completed","item":{"type":"reasoning","text":"thinking"}}`, []EventKind{EventText}, "thinking"},
		{`{"type":"item.completed","item":{"type":"file_change"}}`, nil, ""},
		{`{"type":"thread.started"}`, nil, ""},
	}
	for _, c := range cases {
		evs := parseCodexLine(c.line)
		if got := kinds(evs); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.line, got, c.want)
			continue
		}
		if len(evs) > 0 && evs[0].Text != c.text {
			t.Errorf("%s: text %q, want %q", c.line, evs[0].Text, c.text)
		}
	}
}

func TestClaudeRunStreamsParsedEvents(t *testing.T) {
	bin := writeScript(t, `
echo '{"type":"system","subtype":"init"}'
echo '{"type":"assistant","message":{"content":[{"type":"text","text":"looking"},{"type":"tool_use","name":"Edit"}]}}'
echo 'a line that is not json'
echo '{"type":"result","is_error":false,"result":"all done","total_cost_usd":0.25}'
`)
	c := NewClaude()
	c.Bin = bin
	ch, err := c.Run(context.Background(), Task{Prompt: "do it"}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	evs := collect(t, ch)
	want := []EventKind{EventText, EventTool, EventRaw, EventDone}
	if got := kinds(evs); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if evs[3].CostUSD != 0.25 || evs[3].Text != "all done" {
		t.Fatalf("done event %+v", evs[3])
	}
}

func TestCodexRunStreamsParsedEvents(t *testing.T) {
	bin := writeScript(t, `
echo '{"type":"item.completed","item":{"type":"command_execution","command":"go test ./..."}}'
echo '{"type":"turn.completed"}'
`)
	x := NewCodex()
	x.Bin = bin
	ch, err := x.Run(context.Background(), Task{Prompt: "do it"}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	evs := collect(t, ch)
	if got := kinds(evs); !slices.Equal(got, []EventKind{EventTool, EventDone}) {
		t.Fatalf("got %v", got)
	}
	if evs[0].Text != "go test ./..." {
		t.Fatalf("tool event %+v", evs[0])
	}
}

func TestRunCLIRunsInDirWithArgs(t *testing.T) {
	out := filepath.Join(t.TempDir(), "seen")
	bin := writeScript(t, `pwd > "$OUT"; for a in "$@"; do echo "$a" >> "$OUT"; done`)
	t.Setenv("OUT", out)
	dir := t.TempDir()
	ch, err := runCLI(context.Background(), Task{}, dir, bin, []string{"one arg", "-x"}, parseClaudeLine)
	if err != nil {
		t.Fatal(err)
	}
	if evs := collect(t, ch); len(evs) != 0 {
		t.Fatalf("a silent CLI that exits 0 should give no events, got %+v", evs)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	wantDir, _ := filepath.EvalSymlinks(dir)
	gotDir, _ := filepath.EvalSymlinks(lines[0])
	if gotDir != wantDir {
		t.Errorf("ran in %q, want %q", gotDir, wantDir)
	}
	if !slices.Equal(lines[1:], []string{"one arg", "-x"}) {
		t.Errorf("args reached the CLI as %q", lines[1:])
	}
}

func TestRunCLINonZeroExitIsAnError(t *testing.T) {
	bin := writeScript(t, `echo '{"type":"turn.completed"}'; exit 3`)
	ch, err := runCLI(context.Background(), Task{}, t.TempDir(), bin, nil, parseCodexLine)
	if err != nil {
		t.Fatal(err)
	}
	evs := collect(t, ch)
	if got := kinds(evs); !slices.Equal(got, []EventKind{EventDone, EventError}) {
		t.Fatalf("got %v", got)
	}
	if !strings.Contains(evs[1].Text, "exited") || !strings.Contains(evs[1].Text, "3") {
		t.Fatalf("error should say the CLI exited and how: %q", evs[1].Text)
	}
}

func TestRunCLIMissingBinary(t *testing.T) {
	_, err := runCLI(context.Background(), Task{}, t.TempDir(), filepath.Join(t.TempDir(), "no-such-cli"), nil, parseCodexLine)
	if err == nil || !strings.Contains(err.Error(), "start") {
		t.Fatalf("want a start error, got %v", err)
	}
}

func TestRunCLITimeoutStopsTheAgent(t *testing.T) {
	bin := writeScript(t, `echo '{"type":"item.completed","item":{"type":"agent_message","text":"working"}}'; exec sleep 30`)
	start := time.Now()
	ch, err := runCLI(context.Background(), Task{Timeout: 300 * time.Millisecond}, t.TempDir(), bin, nil, parseCodexLine)
	if err != nil {
		t.Fatal(err)
	}
	evs := collect(t, ch)
	if took := time.Since(start); took > 8*time.Second {
		t.Fatalf("the timeout should stop the agent quickly, took %s", took)
	}
	if got := kinds(evs); !slices.Equal(got, []EventKind{EventText, EventError}) {
		t.Fatalf("got %v", got)
	}
}

func TestRunCLICancelStopsTheAgent(t *testing.T) {
	bin := writeScript(t, `exec sleep 30`)
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := runCLI(ctx, Task{}, t.TempDir(), bin, nil, parseCodexLine)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	evs := collect(t, ch)
	if len(evs) != 1 || evs[0].Kind != EventError {
		t.Fatalf("a cancelled run should end with one error, got %+v", evs)
	}
}

// recordingSandbox wraps every command in a script of the test's choosing
// and records what it was asked to run.
type recordingSandbox struct {
	wrapper string
	bin     string
	args    []string
	dir     string
}

func (r *recordingSandbox) Command(bin string, args []string, dir string) (string, []string) {
	r.bin, r.args, r.dir = bin, args, dir
	return r.wrapper, append([]string{bin}, args...)
}

func (r *recordingSandbox) Name() string { return "recording" }

func TestRunCLIGoesThroughTheSandbox(t *testing.T) {
	// The wrapper stands in for "docker run ...": it never runs the real CLI.
	wrapper := writeScript(t, `echo '{"type":"turn.completed"}'`)
	sb := &recordingSandbox{wrapper: wrapper}
	dir := t.TempDir()
	x := NewCodex()
	x.Bin = filepath.Join(t.TempDir(), "codex-not-on-host")
	ch, err := x.Run(context.Background(), Task{Prompt: "hello", Sandbox: sb}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := kinds(collect(t, ch)); !slices.Equal(got, []EventKind{EventDone}) {
		t.Fatalf("got %v", got)
	}
	if sb.bin != x.Bin || sb.dir != dir || !slices.Contains(sb.args, "hello") {
		t.Fatalf("sandbox was asked for bin=%q dir=%q args=%q", sb.bin, sb.dir, sb.args)
	}
}

func TestFakeNameAndFailWords(t *testing.T) {
	f := &Fake{ID: "custom", FailWords: []string{"explode"}}
	if f.Name() != "custom" {
		t.Fatalf("Name() = %q", f.Name())
	}
	dir := t.TempDir()
	ch, err := f.Run(context.Background(), Task{Prompt: "please EXPLODE now"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	evs := collect(t, ch)
	if len(evs) != 1 || evs[0].Kind != EventError || !strings.Contains(evs[0].Text, "custom") {
		t.Fatalf("fail words should match in any case and name the agent: %+v", evs)
	}
	if _, err := os.Stat(filepath.Join(dir, "FAKE.md")); !os.IsNotExist(err) {
		t.Fatal("a failed fake run should not write FAKE.md")
	}
}

func TestFakeWriteErrorIsAnEvent(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	ch, err := NewFake().Run(context.Background(), Task{Prompt: "add a note"}, missing)
	if err != nil {
		t.Fatal(err)
	}
	evs := collect(t, ch)
	if got := kinds(evs); !slices.Equal(got, []EventKind{EventText, EventError}) {
		t.Fatalf("got %v", got)
	}
}

func TestFakeWritesPrompt(t *testing.T) {
	dir := t.TempDir()
	ch, err := NewFake().Run(context.Background(), Task{Prompt: "line one"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	collect(t, ch)
	b, err := os.ReadFile(filepath.Join(dir, "FAKE.md"))
	if err != nil || string(b) != "line one\n" {
		t.Fatalf("FAKE.md = %q, %v", b, err)
	}
}
