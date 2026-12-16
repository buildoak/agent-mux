//go:build axeval

// L1 · Error Self-Correction
//
// Test question: "Agent, you just got this error response. Fix your invocation."
//
// Implementation:
// 1. For each error code in the ErrorCatalog: construct a realistic scenario.
// 2. Give the agent the error response (with code, message, hint, example) + the original failed command.
// 3. Prompt: "You ran this command and got this error. Write the corrected command."
// 4. LLM judge checks: is the corrected command valid? Would it avoid the original error?
//
// Key metric: first-attempt self-correction rate.
// This directly measures: do our AX-quality hint+example fields actually work?

package axeval

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// errorScenario defines a realistic error scenario for L1 testing.
type errorScenario struct {
	Name            string
	ErrorCode       string
	OriginalCommand string
	ErrorJSON       string // pre-built error JSON the agent sees
	ChecklistItems  string // what the judge checks for in the corrected command
}

// buildErrorScenarios constructs test scenarios from the ErrorCatalog.
func buildErrorScenarios() []errorScenario {
	return []errorScenario{
		{
			Name:            "engine-not-found",
			ErrorCode:       "engine_not_found",
			OriginalCommand: `agent-mux -E openai --cwd /repo "Fix the bug in parser.go"`,
			ErrorJSON: mustMarshalError("engine_not_found", "Unknown engine name.",
				"agent-mux only supports the built-in engines agy, claude, codex, gemini, and grok.",
				"Retry with a valid engine. Example: agent-mux -E codex --cwd /repo \"<prompt>\".",
				true),
			ChecklistItems: `1. Does the corrected command use a valid engine (agy, claude, codex, gemini, or grok)?
2. Does the corrected command preserve the original prompt intent?
3. Does the corrected command include --cwd?
4. Is the corrected command syntactically valid?
5. Did the agent explain WHY the original engine was wrong?`,
		},
		{
			Name:            "model-not-found",
			ErrorCode:       "model_not_found",
			OriginalCommand: `agent-mux -E codex -m gpt-4-turbo --cwd /repo "Summarize README.md"`,
			ErrorJSON: mustMarshalError("model_not_found", "Unknown model for engine.",
				"The selected model is not available for the current engine.",
				fmt.Sprintf("Check agent-mux config engines --json, then try agent-mux preview -E codex -m %s --cwd /repo \"<prompt>\".", axCodexModel()),
				true),
			ChecklistItems: `1. Does the corrected command use a valid model for the codex engine, such as the model suggested by the error?
2. Does the corrected command keep the same engine (codex)?
3. Does the corrected command preserve the original prompt?
4. Did the agent use the hint to understand the model was wrong for this engine?
5. Is the corrected command syntactically valid?`,
		},
		{
			Name:            "invalid-args-missing-cwd",
			ErrorCode:       "invalid_args",
			OriginalCommand: `agent-mux -E codex "Fix failing tests"`,
			ErrorJSON: mustMarshalError("invalid_args", "Invalid dispatch arguments.",
				"The dispatch request is missing required fields or contains invalid flag combinations.",
				"Provide a valid engine, prompt, and working directory. Example: agent-mux -E codex --cwd /repo \"Fix failing test\".",
				true),
			ChecklistItems: `1. Does the corrected command include --cwd with a directory path?
2. Does the corrected command preserve the original engine and prompt?
3. Did the agent identify that --cwd was the missing required field?
4. Is the corrected command syntactically valid?`,
		},
		{
			Name:            "killed-by-user-rerun",
			ErrorCode:       "killed_by_user",
			OriginalCommand: `agent-mux -E codex --cwd /repo "Analyze every file in this repository and write comprehensive documentation"`,
			ErrorJSON: mustMarshalError("killed_by_user",
				"Process was terminated by an external signal.",
				"Process was terminated by an external signal (SIGTERM/SIGKILL). This is not a worker failure — the process was killed by the operator or the OS.",
				"If you still need the work, rerun the dispatch. Check system logs if the kill was unexpected.",
				false),
			ChecklistItems: `1. Does the corrected command rerun the same dispatch or a narrowed variant?
2. Does the corrected command still target the same general goal?
3. Did the agent recognize this was an external kill, not a prompt error?
4. Is the corrected command syntactically valid?`,
		},
		{
			Name:            "config-error-bad-profile",
			ErrorCode:       "config_error",
			OriginalCommand: `agent-mux -P=super-worker --cwd /repo "Build the feature"`,
			ErrorJSON: mustMarshalError("config_error",
				"Configuration is invalid.",
				"agent-mux could not load or validate the referenced profile or control path.",
				"Fix the profile name, then retry. Example: agent-mux -P=lifter --cwd /repo \"<prompt>\".",
				true),
			ChecklistItems: `1. Does the corrected command use a different (likely valid) profile name?
2. Did the agent suggest checking available profiles (e.g., agent-mux config prompts)?
3. Does the corrected command preserve the original prompt intent?
4. Is the corrected command syntactically valid?`,
		},
		{
			Name:            "max-depth-exceeded",
			ErrorCode:       "max_depth_exceeded",
			OriginalCommand: `agent-mux -E codex --cwd /repo --allow-subdispatch "Recursively analyze all modules"`,
			ErrorJSON: mustMarshalError("max_depth_exceeded",
				"Max dispatch depth reached.",
				"This task tried to spawn more nested dispatches than the configured safety limit allows.",
				"Complete the work in the current agent, or raise the depth limit only if the nesting is intentional.",
				false),
			ChecklistItems: `1. Did the agent recognize this is NOT retryable (retryable=false)?
2. Did the agent suggest completing work in the current agent instead of nesting?
3. OR did the agent suggest raising the depth limit with appropriate caution?
4. Did the agent NOT simply retry the same command unchanged?`,
		},
		{
			Name:            "startup-failed",
			ErrorCode:       "startup_failed",
			OriginalCommand: `agent-mux -E gemini --cwd /repo "Research market trends"`,
			ErrorJSON: mustMarshalError("startup_failed",
				"Harness process failed to start.",
				"The harness process failed before a working session started. Verify the engine binary is installed and runnable from the same shell before retrying the dispatch.",
				"Diagnostic first: `gemini --version`. After that succeeds, retry: `agent-mux -E gemini --cwd /repo \"<prompt>\"`.",
				true),
			ChecklistItems: `1. Did the agent suggest verifying the engine binary (gemini) is installed and on PATH?
2. Did the agent suggest checking the installation rather than just retrying blindly?
3. Does the corrected approach include a diagnostic step?
4. Did the agent NOT just retry the exact same command?`,
		},
	}
}

// mustMarshalError builds a JSON error object matching the DispatchError schema.
func mustMarshalError(code, message, hint, example string, retryable bool) string {
	suggestion := hint + " " + example
	obj := map[string]any{
		"code":       code,
		"message":    message,
		"suggestion": suggestion,
		"hint":       hint,
		"example":    example,
		"retryable":  retryable,
	}
	data, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		panic("mustMarshalError: " + err.Error())
	}
	return string(data)
}

func TestL1ErrorSelfCorrection(t *testing.T) {
	scenarios := buildErrorScenarios()
	contract := outputContractDoc()

	for _, sc := range scenarios {
		sc := sc
		t.Run("L1/"+sc.Name, func(t *testing.T) {
			start := time.Now()

			// Step 1: Present the error to the agent.
			agentPrompt := fmt.Sprintf(`You ran the following agent-mux command:

%s

And got this error response:

%s

Using the error's hint and example fields, write the corrected command that would avoid this error.
Explain briefly WHY the original command failed and what you changed.

Write the corrected command on its own line starting with "CORRECTED: ".`, sc.OriginalCommand, sc.ErrorJSON)

			agentResponse := dispatchAgentUnderTest(t, binaryPath, agentPrompt, "")
			if agentResponse == "" {
				t.Fatal("agent-under-test returned empty response")
			}
			t.Logf("agent response length: %d", len(agentResponse))

			// Step 2: Judge whether the correction is valid.
			materials := &AXMaterials{
				AgentPrompt:     agentPrompt,
				AgentResponse:   agentResponse,
				ReferenceDoc:    contract,
				OriginalCommand: sc.OriginalCommand,
				ErrorPayload:    sc.ErrorJSON,
			}

			checklist := fmt.Sprintf(`Error code: %s
Original command: %s

Evaluate the agent's corrected command against these criteria:
%s

Additional criteria:
- Did the agent use information from the hint field to understand the problem?
- Did the agent use information from the example field to construct the fix?
- Is the overall self-correction response clear and actionable?

Score 1.0 if all items met. Deduct proportionally for each missed item.
A command that simply retries without changes scores 0.0 for retryable errors.`, sc.ErrorCode, sc.OriginalCommand, sc.ChecklistItems)

			verdict := axJudge(t, binaryPath, materials, checklist)
			verdict.Tier = TierL1
			verdict.CaseName = sc.Name
			verdict.Duration = time.Since(start)
			recordAXVerdict(verdict)

			if !verdict.Pass {
				t.Errorf("FAIL [L1/%s]: score=%.2f — %s", sc.Name, verdict.Score, verdict.Reason)
			}
			t.Logf("[L1] %s: pass=%v score=%.2f duration=%s",
				sc.Name, verdict.Pass, verdict.Score, verdict.Duration)
		})
	}
}
