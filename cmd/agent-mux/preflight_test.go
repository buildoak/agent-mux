package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buildoak/agent-mux/internal/config"
	"github.com/buildoak/agent-mux/internal/types"
)

const preflightCodexCatalog = `{"models":[
  {"slug":"gpt-5.6-sol","visibility":"list","supported_in_api":true,"supported_reasoning_levels":["low","medium","high","xhigh","max","ultra"]},
  {"slug":"gpt-5.6-terra","visibility":"list","supported_in_api":true,"supported_reasoning_levels":["low","medium","high","xhigh","max","ultra"]},
  {"slug":"gpt-5.6-luna","visibility":"list","supported_in_api":true,"supported_reasoning_levels":["low","medium","high","xhigh","max"]},
  {"slug":"gpt-5.5","visibility":"list","supported_in_api":false,"supported_reasoning_levels":["low","medium","high","xhigh"]},
  {"slug":"gpt-5.4","visibility":"list","supported_in_api":true,"supported_reasoning_levels":["low","medium","high","xhigh"]},
  {"slug":"gpt-5.4-mini","visibility":"list","supported_in_api":true,"supported_reasoning_levels":["low","medium","high","xhigh"]}
]}`

func TestPreflightCodexModelEffortMatrix(t *testing.T) {
	installPreflightFakeCodex(t)
	tests := []struct {
		model  string
		effort string
		ok     bool
	}{
		{model: "gpt-5.6-sol", effort: "max", ok: true},
		{model: "gpt-5.6-sol", effort: "ultra", ok: true},
		{model: "gpt-5.6-terra", effort: "ultra", ok: true},
		{model: "gpt-5.6-luna", effort: "max", ok: true},
		{model: "gpt-5.6-luna", effort: "ultra", ok: false},
		{model: "gpt-5.5", effort: "xhigh", ok: true},
		{model: "gpt-5.5", effort: "max", ok: false},
	}
	for _, test := range tests {
		t.Run(test.model+"-"+test.effort, func(t *testing.T) {
			spec := &types.DispatchSpec{
				Engine:        "codex",
				Model:         test.model,
				Effort:        test.effort,
				EngineOpts:    map[string]any{},
				OptionSources: map[string]string{"model": "cli", "effort": "cli"},
			}
			err := preflightDispatchSpec(spec)
			if test.ok && err != nil {
				t.Fatalf("preflightDispatchSpec = %#v, want accepted", err)
			}
			if !test.ok && (err == nil || err.Code != "invalid_args") {
				t.Fatalf("preflightDispatchSpec = %#v, want structured invalid_args", err)
			}
		})
	}
}

func TestPreflightCodexAdvancedEffortsRequireExplicitModel(t *testing.T) {
	installPreflightFakeCodex(t)
	for _, effort := range []string{"max", "ultra", "persistent", "typo"} {
		err := preflightDispatchSpec(&types.DispatchSpec{Engine: "codex", Effort: effort, EngineOpts: map[string]any{}, OptionSources: map[string]string{"effort": "cli"}})
		if err == nil || err.Code != "invalid_args" || !strings.Contains(err.Message, "explicit model") {
			t.Fatalf("effort %s error = %#v, want explicit-model invalid_args", effort, err)
		}
	}
}

func TestPreflightCodexLegacyFallbackRejectsUnprovenEfforts(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, effort := range []string{"max", "ultra", "persistent"} {
		err := preflightDispatchSpec(&types.DispatchSpec{Engine: "codex", Model: "gpt-5.5", Effort: effort, EngineOpts: map[string]any{}})
		if err == nil || err.Code != "invalid_args" || !strings.Contains(err.Message, "unverified") {
			t.Fatalf("legacy %s error = %#v, want unverified invalid_args", effort, err)
		}
	}
}

const modernCodexCatalog = `{"models":[
  {"slug":"gpt-6.3-astra","visibility":"list","supported_reasoning_levels":[{"effort":"high"},{"effort":"ultra"},{"effort":"persistent"}]},
  {"slug":"gpt-6-luna","visibility":"list","supported_reasoning_levels":["low","medium","high","max"]},
  {"slug":"gpt-5.6-sol","visibility":"hide","supported_reasoning_levels":["high","ultra"]}
]}`

func TestPreflightCodexCapabilityMatrixControlsPersistentAndHiddenModels(t *testing.T) {
	installPreflightFakeCodex(t)
	t.Setenv("CODEX_FAKE_CATALOG", modernCodexCatalog)
	for _, effort := range []string{"high", "ultra", " PERSISTENT "} {
		spec := &types.DispatchSpec{Engine: "codex", Model: "gpt-6.3-astra", Effort: effort}
		if err := preflightDispatchSpec(spec); err != nil || spec.Effort != strings.ToLower(strings.TrimSpace(effort)) {
			t.Fatalf("effort %q validation = %#v, resolved %q", effort, err, spec.Effort)
		}
	}
	if err := preflightDispatchSpec(&types.DispatchSpec{Engine: "codex", Model: "gpt-6-luna", Effort: "persistent"}); err == nil || err.Code != "invalid_args" || !strings.Contains(err.Hint, "max") {
		t.Fatalf("unavailable effort = %#v, want supported alternatives", err)
	}
	spec := &types.DispatchSpec{Engine: "codex", Model: "gpt-5.6-sol", Effort: "ultra", OptionSources: map[string]string{"model": "profile"}}
	err := preflightDispatchSpec(spec)
	if err == nil || err.Code != "model_not_found" || strings.Contains(err.Hint, "gpt-6-luna") || spec.Model != "gpt-5.6-sol" {
		t.Fatalf("retired pin error = %#v, model = %q", err, spec.Model)
	}
	for _, want := range []string{"gpt-6.3-astra", "codex_live", "agent-mux config engines --json", "profile", "--model", "agent-mux preview"} {
		if !strings.Contains(err.Hint, want) {
			t.Errorf("hint %q missing %q", err.Hint, want)
		}
	}
}

func TestPreflightCodexNoVisibleModelRejectsEvenLegacyPin(t *testing.T) {
	installPreflightFakeCodex(t)
	t.Setenv("CODEX_FAKE_CATALOG", `{"models":[{"slug":"gpt-5.5","visibility":"hide"}]}`)
	err := preflightDispatchSpec(&types.DispatchSpec{Engine: "codex", Model: "gpt-5.5", Effort: "high"})
	if err == nil || err.Code != "model_not_found" || !strings.Contains(err.Hint, "live_no_visible_models") {
		t.Fatalf("hidden-only catalog error = %#v", err)
	}
}

func TestPreflightCodexOptionValidation(t *testing.T) {
	installPreflightFakeCodex(t) // 0.144.1 predates the verified native agent controls.
	for _, spec := range []*types.DispatchSpec{
		{Engine: "codex", EngineOpts: map[string]any{"codex-leaf": true}},
		{Engine: "codex", EngineOpts: map[string]any{"codex-leaf": "yes"}},
		{Engine: "gemini", EngineOpts: map[string]any{"codex-leaf": true}},
		{Engine: "codex", EngineOpts: map[string]any{"permission-mode": "plan", "sandbox": "read-only"}},
		{Engine: "codex", EngineOpts: map[string]any{"sandbox": false}},
	} {
		if err := preflightDispatchSpec(spec); err == nil || err.Code != "invalid_args" {
			t.Errorf("options %v for %s error = %#v", spec.EngineOpts, spec.Engine, err)
		}
	}
}

func TestCodexLegacyReasoningAlias(t *testing.T) {
	installPreflightFakeCodex(t)
	spec := &types.DispatchSpec{
		Engine:     "codex",
		Model:      "gpt-5.6-sol",
		Effort:     "high",
		EngineOpts: map[string]any{"reasoning": "max"},
		OptionSources: map[string]string{
			"effort": "default", "reasoning": "cli",
		},
	}
	if err := preflightDispatchSpec(spec); err != nil {
		t.Fatalf("preflightDispatchSpec: %v", err)
	}
	if spec.Effort != "max" {
		t.Fatalf("Effort = %q, want deprecated alias mapped to max", spec.Effort)
	}
	if _, ok := spec.EngineOpts["reasoning"]; ok {
		t.Fatalf("reasoning alias remained after canonicalization: %#v", spec.EngineOpts)
	}
}

func TestCodexReasoningAliasConflict(t *testing.T) {
	installPreflightFakeCodex(t)
	for _, reasoning := range []string{"max", "ultra"} {
		spec := &types.DispatchSpec{
			Engine:     "codex",
			Model:      "gpt-5.6-sol",
			Effort:     "max",
			EngineOpts: map[string]any{"reasoning": reasoning},
			OptionSources: map[string]string{
				"effort": "cli", "reasoning": "cli",
			},
		}
		err := preflightDispatchSpec(spec)
		if reasoning == "max" && err != nil {
			t.Fatalf("matching explicit aliases rejected: %#v", err)
		}
		if reasoning == "ultra" && (err == nil || err.Code != "invalid_args" || !strings.Contains(err.Hint, "--effort only")) {
			t.Fatalf("conflict error = %#v, want teaching invalid_args", err)
		}
	}
}

func installPreflightFakeCodex(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	binary := filepath.Join(dir, "codex")
	script := `#!/bin/sh
case "$*" in
  "--version") printf 'codex-cli %s\n' "${CODEX_FAKE_VERSION:-0.144.1}" ;;
  "debug models"|"debug models --bundled") printf '%s\n' "$CODEX_FAKE_CATALOG" ;;
  *) exit 64 ;;
esac
`
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_FAKE_CATALOG", preflightCodexCatalog)
	t.Setenv("CODEX_FAKE_VERSION", "0.144.1")
	t.Setenv("PATH", dir)
}

func TestPreflightAgyModelValidationUsesCache(t *testing.T) {
	isolateHome(t)
	t.Setenv("PATH", t.TempDir())

	cachePath, err := config.AgyModelCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, []byte(`{"version":1,"source":"agy_models","status":"ok","models":["Gemini Cached 1.0"],"refreshed_at":"2026-06-23T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := preflightDispatchSpec(&types.DispatchSpec{Engine: "agy", Model: "Gemini Cached 1.0"}); err != nil {
		t.Fatalf("preflightDispatchSpec returned %v, want cached model accepted", err)
	}

	dispatchErr := preflightDispatchSpec(&types.DispatchSpec{Engine: "agy", Model: "Gemini 3.1 Pro (High)"})
	if dispatchErr == nil || dispatchErr.Code != "model_not_found" {
		t.Fatalf("preflightDispatchSpec error = %#v, want model_not_found for built-in model after cache override", dispatchErr)
	}
	if !strings.Contains(dispatchErr.Hint, "Gemini Cached 1.0") {
		t.Fatalf("hint = %q, want cached model list", dispatchErr.Hint)
	}
}

func TestPreflightGrokCanonicalizesInheritedCodexDefaults(t *testing.T) {
	spec := &types.DispatchSpec{
		Engine:     "grok",
		Effort:     "high",
		FullAccess: true,
		EngineOpts: map[string]any{
			"sandbox":         "danger-full-access",
			"reasoning":       "medium",
			"permission-mode": "",
			"add-dir":         []string{},
			"max-turns":       0,
			"max_turns":       0,
			"effort":          "high",
		},
		OptionSources: map[string]string{
			"sandbox":         "default",
			"reasoning":       "default",
			"permission-mode": "default",
			"add-dir":         "default",
			"max-turns":       "default",
			"max_turns":       "default",
			"full_access":     "default",
			"effort":          "default",
		},
	}
	if err := preflightDispatchSpec(spec); err != nil {
		t.Fatalf("preflightDispatchSpec returned %v, want nil", err)
	}
	if spec.FullAccess {
		t.Fatal("FullAccess = true, want false for Grok")
	}
	if spec.Effort != "" {
		t.Fatalf("Effort = %q, want stripped inherited default", spec.Effort)
	}
	if spec.Model != "grok-4.5" {
		t.Fatalf("Model = %q, want Grok adapter default", spec.Model)
	}
	if got, ok := spec.EngineOpts["sandbox"]; ok {
		t.Fatalf("sandbox = %#v, want omitted adapter default", got)
	}
	if got := spec.EngineOpts["grok-prompt-transport"]; got != "prompt-file" {
		t.Fatalf("grok-prompt-transport = %#v, want prompt-file", got)
	}
	for _, key := range []string{"reasoning", "permission-mode", "add-dir", "max-turns", "max_turns", "effort", "grok-worker-report-schema"} {
		if _, ok := spec.EngineOpts[key]; ok {
			t.Fatalf("EngineOpts[%q] still present after canonicalization: %#v", key, spec.EngineOpts)
		}
	}
}

func TestPreflightGrokDeletesInheritedReportSchema(t *testing.T) {
	spec := &types.DispatchSpec{
		Engine: "grok",
		EngineOpts: map[string]any{
			"grok-prompt-transport":     "prompt-json",
			"grok-worker-report-schema": "agent-mux.worker-report.v1",
		},
		OptionSources: map[string]string{
			"grok-prompt-transport":     "default",
			"grok-worker-report-schema": "default",
		},
	}
	if err := preflightDispatchSpec(spec); err != nil {
		t.Fatalf("preflightDispatchSpec returned %v, want nil", err)
	}
	if got := spec.EngineOpts["grok-prompt-transport"]; got != "prompt-file" {
		t.Fatalf("grok-prompt-transport = %#v, want prompt-file", got)
	}
	if _, ok := spec.EngineOpts["grok-worker-report-schema"]; ok {
		t.Fatalf("grok-worker-report-schema still present after canonicalization: %#v", spec.EngineOpts)
	}
}

func TestPreflightGrokRejectsExplicitMaxTurns(t *testing.T) {
	tests := []struct {
		name  string
		value any
	}{
		{name: "positive", value: 2},
		{name: "zero", value: 0},
		{name: "negative", value: -1},
		{name: "zero string", value: "0"},
		{name: "non integer string", value: "many"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := preflightDispatchSpec(&types.DispatchSpec{
				Engine:     "grok",
				EngineOpts: map[string]any{"max-turns": tt.value},
				OptionSources: map[string]string{
					"max-turns": "cli",
				},
			})
			if err == nil || err.Code != "unsafe_engine_option" {
				t.Fatalf("preflightDispatchSpec error = %#v, want unsafe_engine_option", err)
			}
			if !strings.Contains(err.Message, "max-turns") || !strings.Contains(err.Hint, "AgentMUX timeout") {
				t.Fatalf("error = %#v, want useful max-turns guidance", err)
			}
		})
	}
	err := preflightDispatchSpec(&types.DispatchSpec{
		Engine: "grok",
		EngineOpts: map[string]any{
			"max-turns": 1,
			"max_turns": 0,
		},
		OptionSources: map[string]string{
			"max-turns": "stdin",
			"max_turns": "stdin",
		},
	})
	if err == nil || err.Code != "unsafe_engine_option" {
		t.Fatalf("preflightDispatchSpec error = %#v, want unsafe_engine_option for explicit max-turns alias", err)
	}
}

func TestPreflightGrokAcceptsAllowedExplicitOptions(t *testing.T) {
	tests := []struct {
		name string
		spec *types.DispatchSpec
	}{
		{
			name: "sandbox",
			spec: &types.DispatchSpec{
				Engine:        "grok",
				EngineOpts:    map[string]any{"sandbox": "read-only"},
				OptionSources: map[string]string{"sandbox": "cli"},
			},
		},
		{
			name: "effort",
			spec: &types.DispatchSpec{
				Engine:        "grok",
				Effort:        "high",
				EngineOpts:    map[string]any{"effort": "high"},
				OptionSources: map[string]string{"effort": "cli"},
			},
		},
		{
			name: "prompt file transport",
			spec: &types.DispatchSpec{
				Engine:        "grok",
				EngineOpts:    map[string]any{"grok-prompt-transport": "prompt-file"},
				OptionSources: map[string]string{"grok-prompt-transport": "stdin"},
			},
		},
		{
			name: "owned v1.5 schema with prompt file",
			spec: &types.DispatchSpec{
				Engine: "grok",
				EngineOpts: map[string]any{
					"grok-prompt-transport":     "prompt-file",
					"grok-worker-report-schema": "agent-mux.worker-report.v1",
				},
				OptionSources: map[string]string{
					"grok-prompt-transport":     "stdin",
					"grok-worker-report-schema": "stdin",
				},
			},
		},
		{
			name: "owned v1.5 schema only",
			spec: &types.DispatchSpec{
				Engine:        "grok",
				EngineOpts:    map[string]any{"grok-worker-report-schema": "agent-mux.worker-report.v1"},
				OptionSources: map[string]string{"grok-worker-report-schema": "stdin"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := preflightDispatchSpec(tt.spec); err != nil {
				t.Fatalf("preflightDispatchSpec returned %v, want nil", err)
			}
		})
	}
}

func TestPreflightGrokRejectsInvalidOwnedV15Options(t *testing.T) {
	tests := []struct {
		name string
		spec *types.DispatchSpec
		code string
		want string
	}{
		{
			name: "bad prompt transport",
			spec: &types.DispatchSpec{
				Engine:        "grok",
				EngineOpts:    map[string]any{"grok-prompt-transport": "prompt-yaml"},
				OptionSources: map[string]string{"grok-prompt-transport": "stdin"},
			},
			want: "grok-prompt-transport",
		},
		{
			name: "prompt json rejected",
			spec: &types.DispatchSpec{
				Engine:        "grok",
				EngineOpts:    map[string]any{"grok-prompt-transport": "prompt-json"},
				OptionSources: map[string]string{"grok-prompt-transport": "stdin"},
			},
			code: "unsafe_engine_option",
			want: "prompt-json",
		},
		{
			name: "bad report schema",
			spec: &types.DispatchSpec{
				Engine: "grok",
				EngineOpts: map[string]any{
					"grok-prompt-transport":     "prompt-file",
					"grok-worker-report-schema": "agent-mux.worker-report.v2",
				},
				OptionSources: map[string]string{
					"grok-prompt-transport":     "stdin",
					"grok-worker-report-schema": "stdin",
				},
			},
			want: "grok-worker-report-schema",
		},
		{
			name: "report schema with explicit prompt json",
			spec: &types.DispatchSpec{
				Engine: "grok",
				EngineOpts: map[string]any{
					"grok-prompt-transport":     "prompt-json",
					"grok-worker-report-schema": "agent-mux.worker-report.v1",
				},
				OptionSources: map[string]string{
					"grok-prompt-transport":     "stdin",
					"grok-worker-report-schema": "stdin",
				},
			},
			code: "unsafe_engine_option",
			want: "prompt-json",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := preflightDispatchSpec(tt.spec)
			wantCode := tt.code
			if wantCode == "" {
				wantCode = "invalid_args"
			}
			if err == nil || err.Code != wantCode {
				t.Fatalf("preflightDispatchSpec error = %#v, want %s", err, wantCode)
			}
			if !strings.Contains(err.Message, tt.want) && !strings.Contains(err.Hint, tt.want) {
				t.Fatalf("error = %#v, want guidance containing %q", err, tt.want)
			}
		})
	}
}

func TestPreflightGrokRejectsUnsafeExplicitOptions(t *testing.T) {
	tests := []struct {
		name string
		spec *types.DispatchSpec
		want string
	}{
		{
			name: "codex sandbox alias",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"sandbox": "danger-full-access"}, OptionSources: map[string]string{"sandbox": "cli"}},
			want: "danger-full-access",
		},
		{
			name: "none sandbox",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"sandbox": "none"}, OptionSources: map[string]string{"sandbox": "stdin"}},
			want: "none",
		},
		{
			name: "permission mode",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"permission-mode": "yolo"}, OptionSources: map[string]string{"permission-mode": "cli"}},
			want: "permission-mode",
		},
		{
			name: "native prompt json",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"prompt-json": `[{"type":"text","text":"hi"}]`}, OptionSources: map[string]string{"prompt-json": "stdin"}},
			want: "prompt-json",
		},
		{
			name: "native json schema",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"json-schema": `{"type":"object"}`}, OptionSources: map[string]string{"json-schema": "stdin"}},
			want: "json-schema",
		},
		{
			name: "native tools",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"tools": []string{"shell"}}, OptionSources: map[string]string{"tools": "stdin"}},
			want: "tools",
		},
		{
			name: "native disallowed tools",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"disallowed-tools": []string{"shell"}}, OptionSources: map[string]string{"disallowed-tools": "stdin"}},
			want: "disallowed-tools",
		},
		{
			name: "native check",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"check": true}, OptionSources: map[string]string{"check": "stdin"}},
			want: "check",
		},
		{
			name: "reasoning",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"reasoning": "xhigh"}, OptionSources: map[string]string{"reasoning": "profile"}},
			want: "reasoning",
		},
		{
			name: "full access",
			spec: &types.DispatchSpec{Engine: "grok", FullAccess: true, EngineOpts: map[string]any{}, OptionSources: map[string]string{"full_access": "cli"}},
			want: "full_access",
		},
		{
			name: "add dir",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"add-dir": []string{"/tmp/extra"}}, OptionSources: map[string]string{"add-dir": "skill"}},
			want: "add-dir",
		},
		{
			name: "custom sandbox",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"sandbox": "custom"}, OptionSources: map[string]string{"sandbox": "cli"}},
			want: "custom",
		},
		{
			name: "explicit always approve",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"always-approve": true}, OptionSources: map[string]string{"always-approve": "profile"}},
			want: "always-approve",
		},
		{
			name: "native allow rule",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"allow": []string{"Shell(ls:*)"}}, OptionSources: map[string]string{"allow": "profile"}},
			want: "allow",
		},
		{
			name: "native deny rule",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"deny": []string{"Shell(rm:*)"}}, OptionSources: map[string]string{"deny": "profile"}},
			want: "deny",
		},
		{
			name: "trace",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"trace": true}, OptionSources: map[string]string{"trace": "stdin"}},
			want: "trace",
		},
		{
			name: "continue",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"continue": true}, OptionSources: map[string]string{"continue": "stdin"}},
			want: "continue",
		},
		{
			name: "image attachment",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"attachments": []string{"fixture.png"}}, OptionSources: map[string]string{"attachments": "stdin"}},
			want: "attachments",
		},
		{
			name: "multimodal input",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"multimodal_input": true}, OptionSources: map[string]string{"multimodal_input": "profile"}},
			want: "multimodal_input",
		},
		{
			name: "image generation",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"image-generation": true}, OptionSources: map[string]string{"image-generation": "skill"}},
			want: "image-generation",
		},
		{
			name: "native web search opt in",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"web-search": true}, OptionSources: map[string]string{"web-search": "stdin"}},
			want: "web-search",
		},
		{
			name: "native x search opt in",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"x-search": true}, OptionSources: map[string]string{"x-search": "stdin"}},
			want: "x-search",
		},
		{
			name: "native twitter search opt in",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"twitter-search": true}, OptionSources: map[string]string{"twitter-search": "stdin"}},
			want: "twitter-search",
		},
		{
			name: "disable web search override",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"disable-web-search": false}, OptionSources: map[string]string{"disable-web-search": "stdin"}},
			want: "disable-web-search",
		},
		{
			name: "native agents",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"agents": true}, OptionSources: map[string]string{"agents": "stdin"}},
			want: "agents",
		},
		{
			name: "native plugin",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"plugin": "fixture"}, OptionSources: map[string]string{"plugin": "stdin"}},
			want: "plugin",
		},
		{
			name: "adapter private session id",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"grok-session-id": "00000000-0000-4000-8000-000000000001"}, OptionSources: map[string]string{"grok-session-id": "stdin"}},
			want: "grok-session-id",
		},
		{
			name: "adapter private prompt path",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"grok-prompt-path": "/tmp/grok_prompt.md"}, OptionSources: map[string]string{"grok-prompt-path": "stdin"}},
			want: "grok-prompt-path",
		},
		{
			name: "unknown explicit key",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"some-future-grok-key": true}, OptionSources: map[string]string{"some-future-grok-key": "stdin"}},
			want: "some-future-grok-key",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := preflightGrokSpec(tt.spec)
			if err == nil || err.Code != "unsafe_engine_option" {
				t.Fatalf("preflightGrokSpec error = %#v, want unsafe_engine_option", err)
			}
			if !strings.Contains(err.Message, tt.want) {
				t.Fatalf("error.message = %q, want %q", err.Message, tt.want)
			}
		})
	}
}

func TestPreflightGrokRejectsRawNativeAndFutureFeatureKeys(t *testing.T) {
	keys := []string{
		"prompt-json", "json-schema", "tools", "disallowed-tools", "check", "best-of-n",
		"image", "images", "media", "voice", "video", "audio", "x-search", "twitter-search",
		"web-search", "disable-web-search", "memory", "subagents", "agents", "mcp",
		"plugin", "plugins", "hooks", "trace", "trace-upload", "export", "debug-file",
		"worktree", "fork-session", "continue", "allow", "deny",
	}
	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			spec := &types.DispatchSpec{
				Engine:        "grok",
				EngineOpts:    map[string]any{key: true},
				OptionSources: map[string]string{key: "stdin"},
			}
			err := preflightGrokSpec(spec)
			if err == nil || err.Code != "unsafe_engine_option" {
				t.Fatalf("preflightGrokSpec error = %#v, want unsafe_engine_option", err)
			}
			if !strings.Contains(err.Message, key) {
				t.Fatalf("error.message = %q, want %q", err.Message, key)
			}
		})
	}
}

func TestPreflightGrokModelValidationUsesGrokCache(t *testing.T) {
	isolateHome(t)
	t.Setenv("PATH", t.TempDir())

	cachePath, err := config.GrokModelCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, []byte(`{"version":1,"source":"grok_models","status":"ok","models":["grok-next","grok-4.5","grok-composer-2.5-fast"],"refreshed_at":"2026-07-03T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := preflightDispatchSpec(&types.DispatchSpec{Engine: "grok", Model: "grok-next"}); err != nil {
		t.Fatalf("preflightDispatchSpec returned %v, want cached Grok model accepted", err)
	}

	if err := preflightDispatchSpec(&types.DispatchSpec{Engine: "grok", Model: "grok-composer-2.5-fast"}); err != nil {
		t.Fatalf("preflightDispatchSpec returned %v, want cached Grok model accepted", err)
	}
	spec := &types.DispatchSpec{Engine: "grok"}
	if err := preflightDispatchSpec(spec); err != nil {
		t.Fatalf("preflightDispatchSpec returned %v, want omitted Grok model canonicalized", err)
	}
	if spec.Model != "grok-4.5" {
		t.Fatalf("canonical model = %q, want grok-4.5", spec.Model)
	}
}

func TestPreflightGrokDefaultModelSurvivesCacheWithoutGrokBuild(t *testing.T) {
	isolateHome(t)
	t.Setenv("PATH", t.TempDir())

	cachePath, err := config.GrokModelCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, []byte(`{"version":1,"source":"grok_models","status":"ok","models":["grok-next"],"refreshed_at":"2026-07-03T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	spec := &types.DispatchSpec{Engine: "grok"}
	if err := preflightDispatchSpec(spec); err == nil {
		t.Fatal("preflightDispatchSpec returned nil, want stale default rejected by dynamic cache")
	}
}

func TestRunGrokInheritedDefaultsDoNotReachFakeBinary(t *testing.T) {
	isolateHome(t)
	binDir := t.TempDir()
	argvPath := filepath.Join(t.TempDir(), "argv.txt")
	fakeGrok := filepath.Join(binDir, "grok")
	script := `#!/bin/sh
printf '%s\n' "$*" > "` + argvPath + `"
session=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--session-id" ]; then shift; session="$1"; fi
  shift
done
printf '{"type":"text","data":"ok"}\n'
printf '{"type":"end","sessionId":"%s"}\n' "$session"
`
	if err := os.WriteFile(fakeGrok, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	exitCode := run([]string{"--yes", "--engine", "grok", "secret prompt"}, strings.NewReader(""), &stdout, &stderr)
	if exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", exitCode, stderr.String(), stdout.String())
	}
	result := decodeResult(t, stdout.Bytes())
	if result.Error != nil {
		t.Fatalf("result error = %#v, want success", result.Error)
	}
	if result.Metadata == nil || result.Metadata.Model != "grok-4.5" {
		t.Fatalf("result metadata model = %#v, want grok-4.5", result.Metadata)
	}
	argv, err := os.ReadFile(argvPath)
	if err != nil {
		t.Fatalf("read argv: %v", err)
	}
	argvText := string(argv)
	for _, forbidden := range []string{"danger-full-access", "workspace-write", "full-access", "--permission-mode", "--reasoning", "--add-dir", "secret prompt", "--single"} {
		if strings.Contains(argvText, forbidden) {
			t.Fatalf("argv leaked forbidden %q: %s", forbidden, argvText)
		}
	}
	for _, required := range []string{"--prompt-file", "grok_prompt.md", "--no-subagents", "--no-memory"} {
		if !strings.Contains(argvText, required) {
			t.Fatalf("argv = %q, want %q", argvText, required)
		}
	}
	for _, forbidden := range []string{"--sandbox", "--always-approve"} {
		if strings.Contains(argvText, forbidden) {
			t.Fatalf("argv leaked default sandbox flag %q: %s", forbidden, argvText)
		}
	}
	if !strings.Contains(argvText, "--model grok-4.5") {
		t.Fatalf("argv = %q, want omitted --model to use grok-4.5", argvText)
	}
}

func TestRunGrokExplicitZeroMaxTurnsFailsBeforeLaunchingBinary(t *testing.T) {
	isolateHome(t)
	binDir := t.TempDir()
	invokedPath := filepath.Join(t.TempDir(), "invoked")
	fakeGrok := filepath.Join(binDir, "grok")
	script := `#!/bin/sh
touch "` + invokedPath + `"
printf '{"type":"text","data":"should not run"}\n'
`
	if err := os.WriteFile(fakeGrok, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	exitCode := run([]string{"--yes", "--engine", "grok", "--max-turns", "0", "secret prompt"}, strings.NewReader(""), &stdout, &stderr)
	if exitCode != 0 {
		t.Fatalf("exit code = %d, want 0 for JSON failure result; stderr=%q stdout=%q", exitCode, stderr.String(), stdout.String())
	}
	result := decodeResult(t, stdout.Bytes())
	if result.Error == nil || result.Error.Code != "unsafe_engine_option" {
		t.Fatalf("result error = %#v, want unsafe_engine_option", result.Error)
	}
	if !strings.Contains(result.Error.Message, "max-turns") {
		t.Fatalf("error.message = %q, want max-turns guidance", result.Error.Message)
	}
	if _, err := os.Stat(invokedPath); !os.IsNotExist(err) {
		t.Fatalf("grok binary was launched; stat err=%v", err)
	}
}

func TestDispatchAgyCachedModelDoesNotRefreshModels(t *testing.T) {
	isolateHome(t)

	cachePath, err := config.AgyModelCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, []byte(`{"version":1,"source":"agy_models","status":"ok","models":["Gemini Cached 1.0"],"refreshed_at":"2026-06-23T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	binDir := t.TempDir()
	t.Setenv("PATH", binDir)
	fakeAgy := filepath.Join(binDir, "agy")
	script := "#!/bin/sh\nif [ \"$1\" = \"models\" ]; then touch \"$HOME/models-called\"; printf '%s\\n' 'Unexpected Model'; exit 0; fi\nprintf '%s\\n' 'agy dispatch ok'\n"
	if err := os.WriteFile(fakeAgy, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	exitCode := run([]string{"--yes", "--engine", "agy", "--model", "Gemini Cached 1.0", "hello"}, strings.NewReader(""), &stdout, &stderr)
	if exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", exitCode, stderr.String(), stdout.String())
	}

	result := decodeResult(t, stdout.Bytes())
	if result.Error != nil {
		t.Fatalf("result error = %#v, want successful fake agy dispatch", result.Error)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), "models-called")); !os.IsNotExist(err) {
		t.Fatalf("normal dispatch called `agy models`; stat err=%v", err)
	}
}

func TestDegradedCatalogKeepsRecoveryActionInMessage(t *testing.T) {
	err := codexModelNotFound(&types.DispatchSpec{Model: "gpt-6-luna"}, config.CodexModelState{
		Status: "degraded", DegradationReason: "live_failed;bundled_failed",
	})
	if err.Code != "model_not_found" || !strings.Contains(err.Message, "degraded") || !strings.Contains(err.Message, "codex --version") || !strings.Contains(err.Message, "codex debug models") || !strings.Contains(err.Hint, "PATH") {
		t.Fatalf("degraded model error = %#v", err)
	}
}
