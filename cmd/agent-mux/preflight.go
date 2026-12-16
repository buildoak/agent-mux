package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/buildoak/agent-mux/internal/config"
	"github.com/buildoak/agent-mux/internal/dispatch"
	"github.com/buildoak/agent-mux/internal/engine/adapter"
	"github.com/buildoak/agent-mux/internal/types"
)

func preflightDispatchSpec(spec *types.DispatchSpec) *types.DispatchError {
	if spec == nil {
		return dispatch.NewDispatchError("invalid_args", "Missing dispatch spec.", "")
	}
	if value, present := spec.EngineOpts["codex-leaf"]; present {
		if _, ok := value.(bool); !ok || spec.Engine != "codex" {
			return dispatch.NewDispatchError("invalid_args", "codex-leaf requires the Codex engine and a boolean value.",
				"Use --codex-leaf with -E codex, or set engine_opts[\"codex-leaf\"] to true in a Codex JSON request.")
		}
	}
	var codexState config.CodexModelState
	if strings.EqualFold(spec.Engine, "codex") {
		if err := canonicalizeCodexEffort(spec); err != nil {
			return err
		}
		if codexCatalogRequired(spec) {
			codexState = config.CodexModels()
		}
	}
	if strings.EqualFold(spec.Engine, "grok") {
		if err := preflightGrokSpec(spec); err != nil {
			return err
		}
		canonicalizeGrokSpec(spec)
	}

	models := config.ModelsWithCachedAgyAndGrok()
	codexBinary := ""
	if strings.EqualFold(spec.Engine, "codex") && codexCatalogRequired(spec) {
		models = config.ModelsWithCodexState(codexState)
		codexBinary = codexState.CLIPath
	}
	reg := adapter.NewRegistryWithCodexBinary(models, codexBinary)
	adp, err := reg.Get(spec.Engine)
	if err != nil {
		return dispatch.NewDispatchError("engine_not_found", fmt.Sprintf("Engine %q not found.", spec.Engine), "Valid engines: "+validEngineBracketed())
	}

	validModels := reg.ValidModels(spec.Engine)
	if spec.Model != "" && (len(validModels) > 0 || spec.Engine == "codex") && !slices.Contains(validModels, spec.Model) {
		if spec.Engine == "codex" {
			return codexModelNotFound(spec, codexState)
		}
		suggestion := dispatch.FuzzyMatchModel(spec.Model, validModels)
		suggestionText := fmt.Sprintf("Valid models for %s: %v", spec.Engine, validModels)
		if suggestion != "" {
			suggestionText = fmt.Sprintf("Did you mean %q? %s", suggestion, suggestionText)
		}
		return dispatch.NewDispatchError("model_not_found", fmt.Sprintf("Model %q not found for engine %s.", spec.Model, spec.Engine), suggestionText)
	}

	switch adp.(type) {
	case *adapter.CodexAdapter:
		if adapter.CodexLeaf(spec) && !codexState.CLIAtLeast(0, 177, 3) {
			return dispatch.NewDispatchError("invalid_args", "Cannot verify native agent controls for this Codex CLI.",
				"Use Codex CLI 0.177.3 or newer with --codex-leaf. Check codex_cli_version in `agent-mux config engines --json`.")
		}
		if err := preflightCodexModelEffort(spec, codexState); err != nil {
			return err
		}
		if badVal, valid := adapter.ValidateCodexSandbox(spec); !valid {
			return dispatch.NewDispatchError(
				"invalid_args",
				fmt.Sprintf("Invalid sandbox value %q for codex engine.", badVal),
				"Remove any --permission-mode override and use --sandbox read-only, workspace-write or danger-full-access.",
			)
		}
	case *adapter.GeminiAdapter:
		if mode, _ := spec.EngineOpts["permission-mode"].(string); mode != "" {
			if err := adapter.ValidateGeminiApprovalMode(mode); err != nil {
				return dispatch.NewDispatchError("invalid_args", err.Error(), "Use one of: default, auto_edit, yolo, plan.")
			}
		}
	case *adapter.AgyAdapter:
		if err := preflightAgySpec(spec); err != nil {
			return err
		}
	}

	return nil
}

func codexCatalogRequired(spec *types.DispatchSpec) bool {
	if spec == nil {
		return false
	}
	return strings.TrimSpace(spec.Model) != "" || adapter.CodexLeaf(spec)
}

func codexModelNotFound(spec *types.DispatchSpec, state config.CodexModelState) *types.DispatchError {
	var candidates []string
	for _, capability := range state.Capabilities {
		if spec.Effort == "" || slices.Contains(capability.Reasoning, spec.Effort) {
			candidates = append(candidates, capability.Model)
		}
	}
	hint := fmt.Sprintf("Check `agent-mux config engines --json`. Catalog %s has no visible model for the requested effort.", state.Source)
	if len(candidates) > 0 {
		hint = fmt.Sprintf("Visible candidates for the requested effort in %s include %v. Check `agent-mux config engines --json`.", state.Source, candidates)
		if suggestion := dispatch.FuzzyMatchModel(spec.Model, candidates); suggestion != "" {
			hint = fmt.Sprintf("Did you mean %q? ", suggestion) + hint
		}
	}
	if optionSource(spec, "model") == "profile" {
		hint += " Update the profile pin or override it with --model."
	}
	message := fmt.Sprintf("Model %q is unavailable in the Codex catalog.", spec.Model)
	if state.Status == "degraded" {
		// An incomplete catalog cannot prove a pin is retired. Put the
		// actionable distinction in the message even for callers omitting hints.
		message = fmt.Sprintf("Cannot verify model %q. Codex discovery is degraded (%s). Check `codex --version` and `codex debug models` in the worker environment.", spec.Model, state.DegradationReason)
		hint = fmt.Sprintf("Discovery is degraded (%s). Verify the Codex launcher, its dependencies, PATH and account before changing model pins.", state.DegradationReason)
	}
	hint += " Test the selected model and effort with `agent-mux preview` before dispatch."
	return dispatch.NewDispatchError("model_not_found", message, hint)
}

func canonicalizeCodexEffort(spec *types.DispatchSpec) *types.DispatchError {
	if spec.EngineOpts == nil {
		spec.EngineOpts = map[string]any{}
	}
	effort := strings.ToLower(strings.TrimSpace(spec.Effort))
	reasoning, _ := spec.EngineOpts["reasoning"].(string)
	reasoning = strings.ToLower(strings.TrimSpace(reasoning))
	reasoningSource := optionSource(spec, "reasoning")
	effortSource := optionSource(spec, "effort")
	reasoningExplicit := optionSourceIsExplicit(spec, "reasoning") || (reasoning != "" && reasoningSource == "")
	effortExplicit := optionSourceIsExplicit(spec, "effort") || (effort != "" && effortSource == "")

	if reasoning != "" && reasoningExplicit {
		if effort != "" && effortExplicit && effort != reasoning {
			return dispatch.NewDispatchError(
				"invalid_args",
				fmt.Sprintf("Conflicting Codex effort values: effort=%q and deprecated reasoning=%q.", effort, reasoning),
				"Use --effort only. During the one-release compatibility window, --reasoning is accepted only when --effort is omitted or has the same value.",
			)
		}
		effort = reasoning
		if reasoningSource == "" {
			reasoningSource = "cli"
		}
		setOptionSourceForce(spec, "effort", reasoningSource)
	}

	spec.Effort = effort
	delete(spec.EngineOpts, "reasoning")
	return nil
}

func preflightCodexModelEffort(spec *types.DispatchSpec, state config.CodexModelState) *types.DispatchError {
	effort := strings.ToLower(strings.TrimSpace(spec.Effort))
	if effort == "" {
		return nil
	}
	standard := effort == "low" || effort == "medium" || effort == "high" || effort == "xhigh"
	if !standard && strings.TrimSpace(spec.Model) == "" {
		return dispatch.NewDispatchError(
			"invalid_args",
			fmt.Sprintf("Codex effort %q requires an explicit model.", effort),
			"Check `agent-mux config engines --json` and set --model to a visible model that supports this effort.",
		)
	}
	if strings.TrimSpace(spec.Model) == "" {
		return nil
	}
	capability, ok := config.CodexCapabilityForModel(state, spec.Model)
	if !ok {
		return nil // model membership produces the more specific model_not_found error first
	}
	if !standard && state.Source == config.CodexModelSourceLegacy {
		return dispatch.NewDispatchError(
			"invalid_args",
			fmt.Sprintf("Codex effort %q is unverified under the legacy model catalog.", effort),
			"Use a Codex CLI with `codex debug models`, then confirm model_source is codex_live or codex_bundled in `agent-mux config engines --json`.",
		)
	}
	if !slices.Contains(capability.Reasoning, effort) {
		return dispatch.NewDispatchError(
			"invalid_args",
			fmt.Sprintf("Codex model %q does not support effort %q.", spec.Model, effort),
			fmt.Sprintf("Supported effort values for %s in %s are %v. Confirm the change with `agent-mux preview`.", spec.Model, state.Source, capability.Reasoning),
		)
	}
	return nil
}

func preflightAgySpec(spec *types.DispatchSpec) *types.DispatchError {
	for _, key := range []string{"sandbox", "permission-mode", "reasoning", "max-turns", "full_access"} {
		if !optionSourceIsExplicit(spec, key) {
			continue
		}
		return dispatch.NewDispatchError(
			"invalid_args",
			fmt.Sprintf("Option %q is not supported by agy dispatches.", key),
			"Use agy without portable sandbox, permission, reasoning, max-turns, or full-access options; agent-mux always invokes agy with the local CLI --sandbox flag.",
		)
	}
	return nil
}

func preflightGrokSpec(spec *types.DispatchSpec) *types.DispatchError {
	if err := validateExplicitGrokOptions(spec); err != nil {
		return err
	}
	if !optionSourceIsExplicit(spec, "sandbox") {
		delete(spec.EngineOpts, "sandbox")
	}
	if badVal, valid := validateGrokSandbox(spec); !valid {
		return dispatch.NewDispatchError(
			"unsafe_engine_option",
			fmt.Sprintf("Invalid sandbox value %q for grok engine.", badVal),
			"Use a supported Grok sandbox profile: off, workspace, read-only, strict, or devbox. Omit --sandbox for the adapter default.",
		)
	}
	for _, key := range []string{"full_access"} {
		if !optionSourceIsExplicit(spec, key) {
			continue
		}
		return dispatch.NewDispatchError(
			"unsafe_engine_option",
			fmt.Sprintf("Option %q is not supported by grok dispatches.", key),
			"Use Grok through agent-mux's built-in safe defaults: sandboxed headless mode, disabled native subagents/memory, and adapter-owned prompt/session/debug files.",
		)
	}
	return nil
}

func validateExplicitGrokOptions(spec *types.DispatchSpec) *types.DispatchError {
	if spec == nil {
		return nil
	}
	for key := range spec.EngineOpts {
		if !optionSourceIsExplicit(spec, key) {
			continue
		}
		if !isAllowedExplicitGrokOption(key) {
			return dispatch.NewDispatchError(
				"unsafe_engine_option",
				fmt.Sprintf("Option %q is not supported by grok dispatches.", key),
				"Use only AgentMUX-owned Grok controls: sandbox, effort, grok-prompt-transport, and grok-worker-report-schema. Bound Grok runs with the AgentMUX timeout, not Grok --max-turns.",
			)
		}
	}
	if optionSourceIsExplicit(spec, "grok-prompt-transport") {
		transport, _ := spec.EngineOpts["grok-prompt-transport"].(string)
		switch transport {
		case "prompt-file":
		case "prompt-json":
			return dispatch.NewDispatchError(
				"unsafe_engine_option",
				"grok-prompt-transport=prompt-json is not supported by the production Grok adapter.",
				"Use prompt-file transport. Structured reports use prompt-file plus grok-worker-report-schema=agent-mux.worker-report.v1 until Grok exposes a prompt-json file/stdin transport.",
			)
		default:
			return dispatch.NewDispatchError(
				"invalid_args",
				fmt.Sprintf("Invalid grok-prompt-transport value %q.", transport),
				"Use grok-prompt-transport=prompt-file, or omit it.",
			)
		}
	}
	if optionSourceIsExplicit(spec, "grok-worker-report-schema") {
		schema, _ := spec.EngineOpts["grok-worker-report-schema"].(string)
		if schema != "agent-mux.worker-report.v1" {
			return dispatch.NewDispatchError(
				"invalid_args",
				fmt.Sprintf("Invalid grok-worker-report-schema value %q.", schema),
				"Use grok-worker-report-schema=agent-mux.worker-report.v1 with prompt-file transport.",
			)
		}
		transport, _ := spec.EngineOpts["grok-prompt-transport"].(string)
		if optionSourceIsExplicit(spec, "grok-prompt-transport") && transport != "prompt-file" {
			return dispatch.NewDispatchError(
				"invalid_args",
				"grok-worker-report-schema requires prompt-file transport.",
				"Set grok-prompt-transport=prompt-file or omit the transport key; do not use prompt-json.",
			)
		}
	}
	return nil
}

func isAllowedExplicitGrokOption(key string) bool {
	switch key {
	case "sandbox", "effort", "grok-prompt-transport", "grok-worker-report-schema":
		return true
	default:
		return false
	}
}

func validateGrokSandbox(spec *types.DispatchSpec) (string, bool) {
	if !optionSourceIsExplicit(spec, "sandbox") {
		return "", true
	}
	sandbox, _ := spec.EngineOpts["sandbox"].(string)
	sandbox = strings.TrimSpace(sandbox)
	switch sandbox {
	case "off", "workspace", "read-only", "strict", "devbox":
		return sandbox, true
	default:
		return sandbox, false
	}
}

func canonicalizeGrokSpec(spec *types.DispatchSpec) {
	if spec == nil {
		return
	}
	if spec.EngineOpts == nil {
		spec.EngineOpts = map[string]any{}
	}
	if strings.TrimSpace(spec.Model) == "" {
		spec.Model = adapter.DefaultGrokModel()
		setOptionSourceForce(spec, "model", "adapter_default")
	}
	if !optionSourceIsExplicit(spec, "full_access") {
		spec.FullAccess = false
		setOptionSourceForce(spec, "full_access", "adapter_default")
	}
	if !optionSourceIsExplicit(spec, "effort") && strings.TrimSpace(spec.Effort) != "" {
		spec.Effort = ""
		setOptionSourceForce(spec, "effort", "adapter_default")
	}
	if !optionSourceIsExplicit(spec, "effort") {
		delete(spec.EngineOpts, "effort")
	}
	if !optionSourceIsExplicit(spec, "grok-prompt-transport") {
		spec.EngineOpts["grok-prompt-transport"] = "prompt-file"
		setOptionSourceForce(spec, "grok-prompt-transport", "adapter_default")
	}
	if !optionSourceIsExplicit(spec, "grok-worker-report-schema") {
		delete(spec.EngineOpts, "grok-worker-report-schema")
		setOptionSourceForce(spec, "grok-worker-report-schema", "adapter_default")
	}
	for _, key := range []string{"reasoning", "permission-mode", "add-dir"} {
		if !optionSourceIsExplicit(spec, key) {
			delete(spec.EngineOpts, key)
			setOptionSourceForce(spec, key, "adapter_default")
		}
	}
	if !optionSourceIsExplicit(spec, "max-turns") && grokOptIsZero(spec.EngineOpts["max-turns"]) {
		delete(spec.EngineOpts, "max-turns")
		setOptionSourceForce(spec, "max-turns", "adapter_default")
	}
	if !optionSourceIsExplicit(spec, "max_turns") && grokOptIsZero(spec.EngineOpts["max_turns"]) {
		delete(spec.EngineOpts, "max_turns")
		setOptionSourceForce(spec, "max_turns", "adapter_default")
	}
	for _, key := range []string{
		"always-approve", "always_approve",
		"prompt-json", "json-schema", "tools", "disallowed-tools", "check",
		"subagents", "agents", "memory", "plugin", "plugins", "mcp", "hooks",
		"best-of-n", "trace", "trace-upload", "export", "debug-file",
		"worktree", "fork-session", "continue",
		"allow", "deny",
		"image", "images", "attachment", "attachments", "media", "audio", "voice", "video",
		"multimodal-input", "multimodal_input", "image-generation", "image_generation",
		"x-search", "x_search", "twitter-search", "twitter_search",
		"web-search", "web_search", "disable-web-search", "disable_web_search",
	} {
		if !optionSourceIsExplicit(spec, key) {
			delete(spec.EngineOpts, key)
		}
	}
}

func grokOptIsZero(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case int:
		return v == 0
	case int64:
		return v == 0
	case float64:
		return v == 0
	case string:
		trimmed := strings.TrimSpace(v)
		n, err := strconv.Atoi(trimmed)
		return trimmed == "" || (err == nil && n == 0)
	default:
		return false
	}
}
