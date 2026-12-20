package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJSONLRoundTrip(t *testing.T) {
	s := &JSONL{Path: filepath.Join(t.TempDir(), "o.jsonl")}
	if err := s.Save(Outcome{ID: "a", Agent: "claude", TestsPass: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(Outcome{ID: "b", Agent: "codex"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "a" || got[1].Agent != "codex" {
		t.Fatalf("got %+v", got)
	}
}

func TestJSONLLongAndBrokenLines(t *testing.T) {
	s := &JSONL{Path: filepath.Join(t.TempDir(), "outcomes.jsonl")}
	long := strings.Repeat("a long pasted task ", 5000) // ~95 KB, over bufio's 64 KB default
	if err := s.Save(Outcome{ID: "1", Prompt: long}); err != nil {
		t.Fatal(err)
	}
	// A half-written line, as a crash mid-write would leave.
	f, err := os.OpenFile(s.Path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"id":"2","prompt":"cut of` + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if err := s.Save(Outcome{ID: "3", Prompt: "short"}); err != nil {
		t.Fatal(err)
	}
	outs, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(outs) != 2 || outs[0].Prompt != long || outs[1].ID != "3" {
		t.Fatalf("got %d outcomes, want the long one and the one after the broken line", len(outs))
	}
}
