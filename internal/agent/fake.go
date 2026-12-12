package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// Fake is a stand-in agent for tests and CI. It never calls a model.
// A prompt containing "fail" makes it fail; otherwise it writes FAKE.md.
type Fake struct{}

func NewFake() *Fake { return &Fake{} }

func (f *Fake) Name() string { return "fake" }

func (f *Fake) Run(ctx context.Context, task Task, dir string) (<-chan Event, error) {
	out := make(chan Event, 4)
	go func() {
		defer close(out)
		if strings.Contains(strings.ToLower(task.Prompt), "fail") {
			out <- Event{Kind: EventError, Text: "fake agent failed on request"}
			return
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
