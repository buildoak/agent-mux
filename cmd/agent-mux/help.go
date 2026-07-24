package main

import (
	"io"
	"strings"
)

const topLevelHelpText = `
Usage:
  agent-mux [flags] <prompt>
  agent-mux dispatch [flags] <prompt>
  agent-mux preview [flags] <prompt>
  agent-mux onboard
  agent-mux help

  "dispatch" is the default subcommand — both forms are equivalent:
    agent-mux -P=auditor "Review the code"
    agent-mux dispatch -P=auditor "Review the code"

Quickstart:
  agent-mux onboard --dry-run
  agent-mux config prompts
  agent-mux -P=lifter -E=codex -e=high -C=/repo "Implement retries in client.ts"
  agent-mux wait <dispatch_id>
  agent-mux result <dispatch_id> --json

Key flags:
  -E, --engine       Engine: {{VALID_ENGINES}}
  -P, --profile      Profile / prompt file
  -e, --effort       Effort: low, medium, high, xhigh, max, ultra
                     (Codex tiers are model-dependent; default high)
  -m, --model        Model override (engine-specific)
  -C, --cwd          Working directory
  -t, --timeout       Soft timeout in seconds
  --grace             Grace seconds after soft timeout
  --convergence-checkpoint
                      One-shot convergence checkpoint in seconds
  -r, --reasoning    Deprecated Codex alias for --effort
  --permission-mode  Permission mode: default, auto_edit, yolo, plan
                     (Gemini defaults to yolo; Codex uses --sandbox instead)
  --sandbox          Engine sandbox; Codex and Grok support different safe values
  --context-file     File to prepend as context (for pipeline handoffs)
  --prompt-file      Read prompt from file instead of positional arg
  --async            Return dispatch ID immediately, run in background

  Grok caveat: omit --reasoning, --permission-mode, --add-dir,
  --max-turns, --full, and --no-full; use --effort, supported
  --sandbox values, --timeout, and stdin engine_opts for the opt-in
  v1.5 worker report path.

  Note: use double-dash for long flags (--engine) or short alias (-E).
  Single-dash long flags (-engine) are rejected with a suggestion.

Multi-step pipeline example:
  # Gemini analysis → Codex writing via context-file handoff
  agent-mux -P=researcher -E=gemini --async "Analyze the paper" > /tmp/analysis-ack.json
  ID=$(jq -r .dispatch_id < /tmp/analysis-ack.json)
  agent-mux wait "$ID"
  agent-mux result "$ID" > /tmp/analysis.md
  agent-mux -P=writer -E=codex --context-file /tmp/analysis.md "Write a summary"

Lifecycle:
  agent-mux list [--json]
  agent-mux status <dispatch_id> [--json]
  agent-mux result <dispatch_id> [--json]
  agent-mux inspect <dispatch_id> [--json]
  agent-mux wait [--poll 30s] <dispatch_id>

Steer actions (both arg orderings work):
  agent-mux steer <dispatch_id> <action>
  agent-mux steer <action> <dispatch_id>

  Actions:
    abort                     Kill the running dispatch
    nudge ["message"]         Send a wrap-up nudge (resume-capable engines only)
    redirect "<instructions>" Redirect the worker mid-flight (resume-capable engines only)

  Steering is live-only. After timeout, use the --recover command returned
  by the structured dispatch_terminal error.

Other control paths:
  agent-mux --signal <dispatch_id> "<message>"
  agent-mux --stdin < spec.json
  agent-mux --version

Literal prompt escape:
  agent-mux -- help

New here?
  agent-mux onboard --dry-run     Explain skill/profile setup after package install
  agent-mux onboard               Agent-facing setup guide
`

func emitTopLevelHelp(stdout io.Writer) int {
	usage := strings.ReplaceAll(topLevelHelpText, "{{VALID_ENGINES}}", validEngineCSV())
	emitResult(stdout, map[string]any{
		"kind":  "help",
		"usage": strings.TrimSpace(usage),
	})
	return 0
}
