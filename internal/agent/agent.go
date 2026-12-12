// Package agent defines the common interface every coding agent adapter
// implements, so the rest of Switchboard never cares which CLI is running.
package agent

import (
	"context"
	"time"

	"github.com/hsraktu17/harness/internal/sandbox"
)

// EventKind says what an Event carries.
type EventKind string

const (
	EventText  EventKind = "text"  // assistant text or progress message
	EventTool  EventKind = "tool"  // the agent ran a tool or command
	EventDone  EventKind = "done"  // the run finished; CostUSD may be set
	EventError EventKind = "error" // the run failed
	EventRaw   EventKind = "raw"   // a line we do not understand yet
)

// Event is one normalised message from an agent's output stream.
type Event struct {
	Kind    EventKind
	Text    string
	CostUSD float64
	Raw     string
}

// Task is the unit of work handed to an agent.
type Task struct {
	Prompt  string
	Timeout time.Duration
	// Sandbox isolates the agent's CLI. Nil runs it directly. The in-process
	// fake agent ignores it.
	Sandbox sandbox.Sandbox
}

// Agent runs a task inside dir (a git worktree) and streams events.
// The channel is closed when the agent exits.
type Agent interface {
	Name() string
	Run(ctx context.Context, task Task, dir string) (<-chan Event, error)
}

// Registry returns the built-in agents by name.
func Registry() map[string]Agent {
	return map[string]Agent{
		"claude": NewClaude(),
		"codex":  NewCodex(),
		"fake":   NewFake(),
	}
}
