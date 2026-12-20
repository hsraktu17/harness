package agent

import (
	"context"
	"encoding/json"
)

// Codex drives the Codex CLI non-interactively:
//
//	codex exec --json --sandbox workspace-write -- "<prompt>"
//
// It uses whatever login the CLI already has; Switchboard never reads it.
type Codex struct {
	Bin     string
	Sandbox string
}

func NewCodex() *Codex { return &Codex{Bin: "codex", Sandbox: "workspace-write"} }

func (c *Codex) Name() string { return "codex" }

func (c *Codex) Args(prompt string) []string {
	// "--" ends the options, so a prompt that starts with "-" can never
	// change the sandbox or approval settings.
	return []string{"exec", "--json", "--sandbox", c.Sandbox, "--", prompt}
}

func (c *Codex) Run(ctx context.Context, task Task, dir string) (<-chan Event, error) {
	return runCLI(ctx, task, dir, c.Bin, c.Args(task.Prompt), parseCodexLine)
}

type codexLine struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Item    struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Command string `json:"command"`
	} `json:"item"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

func parseCodexLine(line string) []Event {
	var l codexLine
	if err := json.Unmarshal([]byte(line), &l); err != nil {
		return []Event{{Kind: EventRaw, Raw: line}}
	}
	switch l.Type {
	case "item.completed":
		switch l.Item.Type {
		case "agent_message", "reasoning":
			return []Event{{Kind: EventText, Text: l.Item.Text, Raw: line}}
		case "command_execution":
			return []Event{{Kind: EventTool, Text: l.Item.Command, Raw: line}}
		}
		return nil
	case "turn.completed":
		return []Event{{Kind: EventDone, Raw: line}}
	case "turn.failed":
		return []Event{{Kind: EventError, Text: l.Error.Message, Raw: line}}
	case "error":
		return []Event{{Kind: EventError, Text: l.Message, Raw: line}}
	default:
		return nil
	}
}
