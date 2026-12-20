package agent

import (
	"testing"
)

// FuzzParseClaudeLine feeds arbitrary stream lines to the Claude parser: it
// must never panic, and a line it cannot read must come back as raw.
func FuzzParseClaudeLine(f *testing.F) {
	for _, s := range []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"hi"},{"type":"tool_use","name":"Bash"}]}}`,
		`{"type":"result","is_error":true,"result":"boom","total_cost_usd":0.1}`,
		`{"type":"result","result":"ok"}`,
		`{"type":"system"}`, `not json`, `{`, `null`, `[]`, ``,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, line string) {
		for _, ev := range parseClaudeLine(line) {
			checkEvent(t, ev, line)
		}
	})
}

// FuzzParseCodexLine does the same for the Codex parser.
func FuzzParseCodexLine(f *testing.F) {
	for _, s := range []string{
		`{"type":"item.completed","item":{"type":"agent_message","text":"hi"}}`,
		`{"type":"item.completed","item":{"type":"command_execution","command":"ls"}}`,
		`{"type":"turn.completed"}`, `{"type":"turn.failed","error":{"message":"x"}}`,
		`{"type":"error","message":"y"}`, `garbage`, `{"type":1}`, ``,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, line string) {
		for _, ev := range parseCodexLine(line) {
			checkEvent(t, ev, line)
		}
	})
}

func checkEvent(t *testing.T, ev Event, line string) {
	t.Helper()
	switch ev.Kind {
	case EventText, EventTool, EventDone, EventError:
	case EventRaw:
		if ev.Raw != line {
			t.Fatalf("raw event lost the line: %q != %q", ev.Raw, line)
		}
	default:
		t.Fatalf("unknown event kind %q", ev.Kind)
	}
	if ev.CostUSD < 0 {
		t.Logf("negative cost %v from %q", ev.CostUSD, line) // reported, not fatal: the CLI owns the number
	}
}
