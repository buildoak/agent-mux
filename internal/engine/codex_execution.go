package engine

import (
	"slices"

	"github.com/buildoak/agent-mux/internal/types"
)

// Codex can run several commands concurrently. The most recent active
// execution supplies the steering/status label. Generic exec calls provide
// no command text, so keep their tool name out of CommandsRun.
type codexExecution struct {
	id, tool, command string
}

type codexExecutions []codexExecution

func (running *codexExecutions) observe(evt *types.HarnessEvent) string {
	switch evt.Kind {
	case types.EventToolStart:
		if evt.Tool == "command_execution" || evt.Tool == "exec" {
			if evt.ToolCallID == "" || running.find(evt) < 0 {
				*running = append(*running, codexExecution{evt.ToolCallID, evt.Tool, evt.Command})
			}
		}
	case types.EventToolEnd:
		if i := running.find(evt); i >= 0 {
			*running = slices.Delete(*running, i, i+1)
		}
	}
	if len(*running) == 0 {
		return ""
	}
	current := (*running)[len(*running)-1]
	if current.command != "" {
		return current.command
	}
	return current.tool
}

func (running codexExecutions) find(evt *types.HarnessEvent) int {
	return slices.IndexFunc(running, func(exec codexExecution) bool {
		if exec.id != evt.ToolCallID || exec.tool != evt.Tool {
			return false
		}
		// Some legacy command pairs have no ID. Match a single pending
		// command by name when the completion includes it.
		return exec.id != "" || exec.command == "" || evt.Command == "" || exec.command == evt.Command
	})
}
