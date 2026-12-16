package engine

import (
	"slices"

	"github.com/buildoak/agent-mux/internal/types"
)

// The most recent active execution supplies the steering/status label.
// Use a generic label when the command is absent or not yet confirmed,
// without recording the attempt in CommandsRun.
type commandExecution struct {
	id, tool, command string
}

type commandExecutions []commandExecution

func (running *commandExecutions) observe(evt *types.HarnessEvent) string {
	switch evt.Kind {
	case types.EventToolStart:
		if evt.ToolCallID == "" || running.find(evt) < 0 {
			*running = append(*running, commandExecution{evt.ToolCallID, evt.Tool, evt.Command})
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

func (running commandExecutions) find(evt *types.HarnessEvent) int {
	return slices.IndexFunc(running, func(exec commandExecution) bool {
		if exec.id != evt.ToolCallID || exec.tool != evt.Tool {
			return false
		}
		// Some legacy command pairs have no ID. Match a single pending
		// command by name when the completion includes it.
		return exec.id != "" || exec.command == "" || evt.Command == "" || exec.command == evt.Command
	})
}
