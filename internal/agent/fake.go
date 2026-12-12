package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// Fake is a stand-in agent for tests and CI. It never calls a model.
// A prompt containing any of FailWords makes it fail; otherwise it writes
// FAKE.md with the prompt in it.
type Fake struct {
	ID        string
	FailWords []string
}

func NewFake() *Fake { return &Fake{ID: "fake", FailWords: []string{"fail"}} }

func (f *Fake) Name() string { return f.ID }

func (f *Fake) Run(ctx context.Context, task Task, dir string) (<-chan Event, error) {
	out := make(chan Event, 4)
	go func() {
		defer close(out)
		p := strings.ToLower(task.Prompt)
		for _, w := range f.FailWords {
			if strings.Contains(p, w) {
				out <- Event{Kind: EventError, Text: f.ID + " failed on request"}
				return
			}
		}
		out <- Event{Kind: EventText, Text: "editing FAKE.md"}
		if err := os.WriteFile(filepath.Join(dir, "FAKE.md"), []byte(task.Prompt+"\n"), 0o644); err != nil {
			out <- Event{Kind: EventError, Text: err.Error()}
			return
		}
		out <- Event{Kind: EventDone, Text: "done"}
	}()
	return out, nil
}
