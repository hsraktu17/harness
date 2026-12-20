package store

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDefaultPathIsUnderHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	p, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".switchboard", "outcomes.jsonl"); p != want {
		t.Fatalf("DefaultPath() = %q, want %q", p, want)
	}
}

func TestDefaultPathWithoutHome(t *testing.T) {
	t.Setenv("HOME", "")
	if p, err := DefaultPath(); err == nil {
		t.Fatalf("with no home directory DefaultPath should fail, got %q", p)
	}
}

func TestSaveCreatesMissingFolders(t *testing.T) {
	s := &JSONL{Path: filepath.Join(t.TempDir(), "a", "b", "outcomes.jsonl")}
	if err := s.Save(Outcome{ID: "x"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.List()
	if err != nil || len(got) != 1 || got[0].ID != "x" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestSaveFailsWhenFolderIsAFile(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s := &JSONL{Path: filepath.Join(blocker, "outcomes.jsonl")}
	if err := s.Save(Outcome{ID: "x"}); err == nil {
		t.Fatal("want an error when the log's folder is a file")
	}
}

func TestSaveFailsWhenPathIsAFolder(t *testing.T) {
	s := &JSONL{Path: t.TempDir()}
	if err := s.Save(Outcome{ID: "x"}); err == nil {
		t.Fatal("want an error when the log path is a folder")
	}
}

// An outcome that cannot be encoded must fail without leaving a broken line
// that would sit between good ones.
func TestSaveRejectsUnencodableOutcomeCleanly(t *testing.T) {
	s := &JSONL{Path: filepath.Join(t.TempDir(), "o.jsonl")}
	if err := s.Save(Outcome{ID: "before"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(Outcome{ID: "nan", CostUSD: math.NaN()}); err == nil {
		t.Fatal("a NaN cost cannot be JSON and should be an error")
	}
	if err := s.Save(Outcome{ID: "after"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "\n"); n != 2 {
		t.Fatalf("the log has %d lines, want 2:\n%s", n, b)
	}
	got, err := s.List()
	if err != nil || len(got) != 2 || got[0].ID != "before" || got[1].ID != "after" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestListMissingFileIsEmpty(t *testing.T) {
	s := &JSONL{Path: filepath.Join(t.TempDir(), "never-written.jsonl")}
	got, err := s.List()
	if err != nil || got != nil {
		t.Fatalf("got %+v, %v; want nothing and no error", got, err)
	}
}

func TestListFailsOnAFolder(t *testing.T) {
	s := &JSONL{Path: t.TempDir()}
	if _, err := s.List(); err == nil {
		t.Fatal("listing a folder should be an error, not an empty log")
	}
}

func TestListUnreadableFile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can read any file")
	}
	p := filepath.Join(t.TempDir(), "o.jsonl")
	if err := os.WriteFile(p, []byte(`{"id":"a"}`+"\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := (&JSONL{Path: p}).List(); err == nil {
		t.Fatal("want a permission error")
	}
}

func TestOutcomeFieldsRoundTrip(t *testing.T) {
	s := &JSONL{Path: filepath.Join(t.TempDir(), "o.jsonl")}
	kept, dropped := true, false
	at := time.Date(2026, 12, 20, 4, 40, 0, 0, time.UTC)
	in := []Outcome{
		{ID: "k", At: at, Prompt: "fix it", Agent: "claude", Reason: "bug words", TestsRan: true, TestsPass: true,
			Kept: &kept, DurationMS: 1234, CostUSD: 0.5},
		{ID: "d", Agent: "codex", AgentError: "rate limited", Kept: &dropped},
		{ID: "u", Agent: "fake"}, // never decided
	}
	for _, o := range in {
		if err := s.Save(o); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.List()
	if err != nil || len(got) != 3 {
		t.Fatalf("got %+v, %v", got, err)
	}
	k := got[0]
	if !k.At.Equal(at) || k.Prompt != "fix it" || k.Reason != "bug words" || !k.TestsRan || !k.TestsPass ||
		k.Kept == nil || !*k.Kept || k.DurationMS != 1234 || k.CostUSD != 0.5 {
		t.Errorf("kept outcome came back as %+v", k)
	}
	if got[1].Kept == nil || *got[1].Kept || got[1].AgentError != "rate limited" {
		t.Errorf("dropped outcome came back as %+v", got[1])
	}
	if got[2].Kept != nil {
		t.Errorf("an undecided outcome should have no Kept, got %v", *got[2].Kept)
	}
	b, _ := os.ReadFile(s.Path)
	if strings.Count(string(b), "agent_error") != 1 || strings.Count(string(b), `"kept"`) != 2 {
		t.Errorf("empty agent_error and kept should be left out of the log:\n%s", b)
	}
}

func TestConcurrentSavesKeepEveryLine(t *testing.T) {
	s := &JSONL{Path: filepath.Join(t.TempDir(), "o.jsonl")}
	const n = 50
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := s.Save(Outcome{ID: fmt.Sprint(i), Prompt: strings.Repeat("p", 4096)}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	got, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != n {
		t.Fatalf("got %d outcomes, want %d", len(got), n)
	}
	seen := map[string]bool{}
	for _, o := range got {
		seen[o.ID] = true
	}
	if len(seen) != n {
		t.Fatalf("got %d distinct outcomes, want %d", len(seen), n)
	}
}
