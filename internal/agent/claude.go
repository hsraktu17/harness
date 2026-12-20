package agent

import (
	"context"
	"encoding/json"
)

// Claude drives the Claude Code CLI in headless mode:
//
//	claude -p --output-format stream-json --verbose [--allowedTools ...] -- "<prompt>"
//
// It uses whatever login the CLI already has; Switchboard never reads it.
type Claude struct {
	Bin          string
	AllowedTools []string
}

func NewClaude() *Claude {
	return &Claude{Bin: "claude", AllowedTools: []string{"Read", "Edit", "Write", "Glob", "Grep", "Bash"}}
}

func (c *Claude) Name() string { return "claude" }

func (c *Claude) Args(prompt string) []string {
	args := []string{"-p", "--output-format", "stream-json", "--verbose"}
	for _, t := range c.AllowedTools {
		args = append(args, "--allowedTools", t)
	}
	// "--" ends the options, so a prompt that starts with "-" (say, from an
	// eval suite) is never read as a flag such as one that skips permissions.
	// It also stops --allowedTools, which takes several values, from
	// swallowing the prompt.
	return append(args, "--", prompt)
}

func (c *Claude) Run(ctx context.Context, task Task, dir string) (<-chan Event, error) {
	return runCLI(ctx, task, dir, c.Bin, c.Args(task.Prompt), parseClaudeLine)
}

type claudeLine struct {
	Type         string  `json:"type"`
	Subtype      string  `json:"subtype"`
	IsError      bool    `json:"is_error"`
	Result       string  `json:"result"`
	TotalCostUSD float64 `json:"total_cost_usd"`
	Message      struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Name string `json:"name"`
		} `json:"content"`
	} `json:"message"`
}

func parseClaudeLine(line string) []Event {
	var l claudeLine
	if err := json.Unmarshal([]byte(line), &l); err != nil {
		return []Event{{Kind: EventRaw, Raw: line}}
	}
	switch l.Type {
	case "assistant":
		var evs []Event
		for _, c := range l.Message.Content {
			switch c.Type {
			case "text":
				evs = append(evs, Event{Kind: EventText, Text: c.Text, Raw: line})
			case "tool_use":
				evs = append(evs, Event{Kind: EventTool, Text: c.Name, Raw: line})
			}
		}
		return evs
	case "result":
		if l.IsError {
			return []Event{{Kind: EventError, Text: l.Result, CostUSD: l.TotalCostUSD, Raw: line}}
		}
		return []Event{{Kind: EventDone, Text: l.Result, CostUSD: l.TotalCostUSD, Raw: line}}
	default:
		return nil // system/user lines are not shown
	}
}
