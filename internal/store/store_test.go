package store

import (
	"path/filepath"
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
