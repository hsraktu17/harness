package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestParseClaudeResult(t *testing.T) {
	evs := parseClaudeLine(`{"type":"result","subtype":"success","is_error":false,"result":"ok","total_cost_usd":0.042}`)
	if len(evs) != 1 || evs[0].Kind != EventDone || evs[0].CostUSD != 0.042 {
		t.Fatalf("got %+v", evs)
	}
}

func TestParseClaudeAssistant(t *testing.T) {
	evs := parseClaudeLine(`{"type":"assistant","message":{"content":[{"type":"text","text":"hi"},{"type":"tool_use","name":"Edit"}]}}`)
	if len(evs) != 2 || evs[0].Kind != EventText || evs[1].Kind != EventTool || evs[1].Text != "Edit" {
		t.Fatalf("got %+v", evs)
	}
}

func TestParseCodex(t *testing.T) {
	cases := map[string]EventKind{
		`{"type":"item.completed","item":{"type":"agent_message","text":"done"}}`:      EventText,
		`{"type":"item.completed","item":{"type":"command_execution","command":"ls"}}`: EventTool,
		`{"type":"turn.completed","usage":{}}`:                                         EventDone,
		`{"type":"turn.failed","error":{"message":"limit"}}`:                           EventError,
		`not json`: EventRaw,
	}
	for line, want := range cases {
		evs := parseCodexLine(line)
		if len(evs) != 1 || evs[0].Kind != want {
			t.Errorf("%s: got %+v, want %s", line, evs, want)
		}
	}
}

func TestFakeAgent(t *testing.T) {
	dir := t.TempDir()
	ch, err := NewFake().Run(context.Background(), Task{Prompt: "add a note"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	var last Event
	for ev := range ch {
		last = ev
	}
	if last.Kind != EventDone {
		t.Fatalf("last event %+v", last)
	}
	if _, err := os.Stat(filepath.Join(dir, "FAKE.md")); err != nil {
		t.Fatal(err)
	}
}
