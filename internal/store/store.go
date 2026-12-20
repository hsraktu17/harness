// Package store keeps the outcome log that trains the router.
//
// Weekend one writes JSON lines to ~/.switchboard/outcomes.jsonl. Weekend two
// moves this to SQLite behind the same Store interface.
package store

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Outcome is one scored run.
type Outcome struct {
	ID         string    `json:"id"`
	At         time.Time `json:"at"`
	Prompt     string    `json:"prompt"`
	Agent      string    `json:"agent"`
	Reason     string    `json:"reason"`
	TestsRan   bool      `json:"tests_ran"`
	TestsPass  bool      `json:"tests_pass"`
	AgentError string    `json:"agent_error,omitempty"`
	Kept       *bool     `json:"kept,omitempty"`
	DurationMS int64     `json:"duration_ms"`
	CostUSD    float64   `json:"cost_usd"`
}

// Store saves and lists outcomes.
type Store interface {
	Save(Outcome) error
	List() ([]Outcome, error)
}

// JSONL is a Store backed by a JSON-lines file.
type JSONL struct {
	Path string
	mu   sync.Mutex
}

// maxLine is the longest outcome line List reads. A task prompt can be long
// (it is pasted text), so this is far above bufio's 64 KB default.
const maxLine = 64 << 20

// DefaultPath is ~/.switchboard/outcomes.jsonl.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".switchboard", "outcomes.jsonl"), nil
}

func (s *JSONL) Save(o Outcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(s.Path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(f).Encode(o); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close() // a failed close can lose the line, so report it
}

func (s *JSONL) List() ([]Outcome, error) {
	f, err := os.Open(s.Path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read only
	var out []Outcome
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), maxLine)
	for sc.Scan() {
		var o Outcome
		if err := json.Unmarshal(sc.Bytes(), &o); err != nil {
			// A half-written or hand-edited line must not hide the rest of
			// the log, so it is skipped.
			continue
		}
		out = append(out, o)
	}
	return out, sc.Err()
}
