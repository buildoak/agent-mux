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
		},
		OptionSources: map[string]string{
			"sandbox":         "default",
			"reasoning":       "default",
			"permission-mode": "default",
			"add-dir":         "default",
			"max-turns":       "default",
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
	if spec.Model != "grok-build" {
		t.Fatalf("Model = %q, want Grok adapter default", spec.Model)
	}
	if got := spec.EngineOpts["sandbox"]; got != "workspace" {
		t.Fatalf("sandbox = %#v, want workspace", got)
	}
	for _, key := range []string{"reasoning", "permission-mode", "add-dir", "max-turns"} {
		if _, ok := spec.EngineOpts[key]; ok {
			t.Fatalf("EngineOpts[%q] still present after canonicalization: %#v", key, spec.EngineOpts)
		}
	}
}

func TestPreflightGrokRejectsExplicitNonPositiveMaxTurns(t *testing.T) {
	tests := []struct {
		name  string
		value any
	}{
		{name: "zero", value: 0},
		{name: "negative", value: -1},
		{name: "zero string", value: "0"},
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
			if err == nil || err.Code != "invalid_args" {
				t.Fatalf("preflightDispatchSpec error = %#v, want invalid_args", err)
			}
			if !strings.Contains(err.Message, "max-turns") || !strings.Contains(err.Hint, "--max-turns") {
				t.Fatalf("error = %#v, want useful max-turns guidance", err)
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
			name: "off sandbox",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"sandbox": "off"}, OptionSources: map[string]string{"sandbox": "stdin"}},
			want: "off",
		},
		{
			name: "permission mode",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"permission-mode": "yolo"}, OptionSources: map[string]string{"permission-mode": "cli"}},
			want: "permission-mode",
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
			name: "disable web search override",
			spec: &types.DispatchSpec{Engine: "grok", EngineOpts: map[string]any{"disable-web-search": false}, OptionSources: map[string]string{"disable-web-search": "stdin"}},
			want: "disable-web-search",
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
	if err := os.WriteFile(cachePath, []byte(`{"version":1,"source":"grok_models","status":"ok","models":["grok-next","grok-build"],"refreshed_at":"2026-07-03T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := preflightDispatchSpec(&types.DispatchSpec{Engine: "grok", Model: "grok-next"}); err != nil {
		t.Fatalf("preflightDispatchSpec returned %v, want cached Grok model accepted", err)
	}

	dispatchErr := preflightDispatchSpec(&types.DispatchSpec{Engine: "grok", Model: "grok-composer-2.5-fast"})
	if dispatchErr == nil || dispatchErr.Code != "model_not_found" {
		t.Fatalf("preflightDispatchSpec error = %#v, want model_not_found for built-in model after cache override", dispatchErr)
	}
	if !strings.Contains(dispatchErr.Hint, "grok-next") {
		t.Fatalf("hint = %q, want cached Grok model list", dispatchErr.Hint)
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
	if result.Metadata == nil || result.Metadata.Model != "grok-build" {
		t.Fatalf("result metadata model = %#v, want grok-build", result.Metadata)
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
	for _, required := range []string{"--prompt-file", "grok_prompt.md", "--sandbox workspace", "--always-approve", "--no-subagents", "--no-memory"} {
		if !strings.Contains(argvText, required) {
			t.Fatalf("argv = %q, want %q", argvText, required)
		}
	}
	if !strings.Contains(argvText, "--model grok-build") {
		t.Fatalf("argv = %q, want omitted --model to use grok-build", argvText)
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
	if result.Error == nil || result.Error.Code != "invalid_args" {
		t.Fatalf("result error = %#v, want invalid_args", result.Error)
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
