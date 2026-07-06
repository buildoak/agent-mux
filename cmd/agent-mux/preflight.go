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
	if strings.EqualFold(spec.Engine, "grok") {
		if err := preflightGrokSpec(spec); err != nil {
			return err
		}
		canonicalizeGrokSpec(spec)
	}

	reg := adapter.NewRegistry(config.ModelsWithCachedAgyAndGrok())
	adp, err := reg.Get(spec.Engine)
	if err != nil {
		return dispatch.NewDispatchError("engine_not_found", fmt.Sprintf("Engine %q not found.", spec.Engine), "Valid engines: "+validEngineBracketed())
	}

	validModels := reg.ValidModels(spec.Engine)
	if spec.Model != "" && len(validModels) > 0 && !slices.Contains(validModels, spec.Model) {
		suggestion := dispatch.FuzzyMatchModel(spec.Model, validModels)
		suggestionText := fmt.Sprintf("Valid models for %s: %v", spec.Engine, validModels)
		if suggestion != "" {
			suggestionText = fmt.Sprintf("Did you mean %q? %s", suggestion, suggestionText)
		}
		return dispatch.NewDispatchError("model_not_found", fmt.Sprintf("Model %q not found for engine %s.", spec.Model, spec.Engine), suggestionText)
	}

	switch adp.(type) {
	case *adapter.CodexAdapter:
		if badVal, valid := adapter.ValidateCodexSandbox(spec); !valid {
			return dispatch.NewDispatchError(
				"invalid_args",
				fmt.Sprintf("Invalid sandbox value %q for codex engine.", badVal),
				"Valid sandbox values: danger-full-access, workspace-write, read-only. Example: agent-mux -E codex --sandbox workspace-write --cwd /repo \"<prompt>\".",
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
	if badVal, valid := validateGrokSandbox(spec); !valid {
		return dispatch.NewDispatchError(
			"unsafe_engine_option",
			fmt.Sprintf("Invalid sandbox value %q for grok engine.", badVal),
			"Use a supported Grok sandbox profile: workspace, read-only, strict, or devbox. Do not use custom, off, none, danger-full-access, workspace-write, or full-access for Grok.",
		)
	}
	if maxTurns, explicit, valid := explicitGrokMaxTurns(spec); explicit {
		if !valid {
			return dispatch.NewDispatchError(
				"invalid_args",
				"Grok max-turns must be a positive integer when set explicitly.",
				"Use --max-turns N with N >= 1, or omit --max-turns to use the Grok adapter default.",
			)
		}
		if maxTurns <= 0 {
			return dispatch.NewDispatchError(
				"invalid_args",
				fmt.Sprintf("Grok max-turns must be positive when set explicitly; got %d.", maxTurns),
				"Use --max-turns N with N >= 1, or omit --max-turns to use the Grok adapter default.",
			)
		}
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
				"Use only AgentMUX-owned Grok controls: sandbox, max-turns, max_turns, effort, grok-prompt-transport, and grok-worker-report-schema.",
			)
		}
	}
	if optionSourceIsExplicit(spec, "grok-prompt-transport") {
		transport, _ := spec.EngineOpts["grok-prompt-transport"].(string)
		switch transport {
		case "prompt-file", "prompt-json":
		default:
			return dispatch.NewDispatchError(
				"invalid_args",
				fmt.Sprintf("Invalid grok-prompt-transport value %q.", transport),
				"Use grok-prompt-transport=prompt-file or grok-prompt-transport=prompt-json.",
			)
		}
	}
	if optionSourceIsExplicit(spec, "grok-worker-report-schema") {
		schema, _ := spec.EngineOpts["grok-worker-report-schema"].(string)
		if schema != "agent-mux.worker-report.v1" {
			return dispatch.NewDispatchError(
				"invalid_args",
				fmt.Sprintf("Invalid grok-worker-report-schema value %q.", schema),
				"Use grok-worker-report-schema=agent-mux.worker-report.v1 with grok-prompt-transport=prompt-json.",
			)
		}
		transport, _ := spec.EngineOpts["grok-prompt-transport"].(string)
		if !optionSourceIsExplicit(spec, "grok-prompt-transport") || transport != "prompt-json" {
			return dispatch.NewDispatchError(
				"invalid_args",
				"grok-worker-report-schema requires grok-prompt-transport=prompt-json.",
				"Set both grok-prompt-transport=prompt-json and grok-worker-report-schema=agent-mux.worker-report.v1, or omit the report schema.",
			)
		}
	}
	return nil
}

func isAllowedExplicitGrokOption(key string) bool {
	switch key {
	case "sandbox", "max-turns", "max_turns", "effort", "grok-prompt-transport", "grok-worker-report-schema":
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
	case "workspace", "read-only", "strict", "devbox":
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
	if !optionSourceIsExplicit(spec, "sandbox") {
		spec.EngineOpts["sandbox"] = "workspace"
		setOptionSourceForce(spec, "sandbox", "adapter_default")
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

func explicitGrokMaxTurns(spec *types.DispatchSpec) (int, bool, bool) {
	if spec == nil {
		return 0, false, true
	}
	first := 0
	explicit := false
	for _, key := range []string{"max-turns", "max_turns"} {
		if !optionSourceIsExplicit(spec, key) {
			continue
		}
		n, ok := grokOptInt(spec.EngineOpts[key])
		if !ok {
			return 0, true, false
		}
		if !explicit {
			first = n
			explicit = true
		}
		if n <= 0 {
			return n, true, true
		}
	}
	return first, explicit, true
}

func grokOptInt(value any) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		if v != float64(int(v)) {
			return 0, false
		}
		return int(v), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		return n, err == nil
	default:
		return 0, false
	}
}
