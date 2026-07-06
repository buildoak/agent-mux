package adapter

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/buildoak/agent-mux/internal/types"
)

const testGrokSessionID = "550e8400-e29b-41d4-a716-446655440000"

func TestGrokBinary(t *testing.T) {
	a := &GrokAdapter{}
	if got := a.Binary(); got != "grok" {
		t.Fatalf("Binary() = %q, want grok", got)
	}
}

func TestGrokPrepareWritesPromptAndSessionSidecars(t *testing.T) {
	a := &GrokAdapter{}
	artifactDir := t.TempDir()
	spec := &types.DispatchSpec{
		Model:        "grok-build",
		Prompt:       "Build the adapter",
		SystemPrompt: "You are careful.",
		Cwd:          "/repo",
		ArtifactDir:  artifactDir,
		EngineOpts: map[string]any{
			"grok-session-id": testGrokSessionID,
			"effort":          "high",
		},
	}

	prep, err := a.Prepare(spec)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if prep == nil || prep.SessionID != testGrokSessionID {
		t.Fatalf("Prepare result = %#v, want session %q", prep, testGrokSessionID)
	}
	got := a.BuildArgs(spec)
	want := []string{
		"--cwd", "/repo",
		"--prompt-file", filepath.Join(artifactDir, grokPromptFilename),
		"--output-format", "streaming-json",
		"--session-id", testGrokSessionID,
		"--model", "grok-build",
		"--sandbox", "workspace",
		"--always-approve",
		"--no-subagents",
		"--no-memory",
		"--no-auto-update",
		"--no-alt-screen",
		"--disable-web-search",
		"--max-turns", "20",
		"--effort", "high",
		"--debug-file", filepath.Join(artifactDir, grokDebugFilename),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %#v, want %#v", got, want)
	}

	prompt, err := os.ReadFile(filepath.Join(artifactDir, grokPromptFilename))
	if err != nil {
		t.Fatalf("read prompt file: %v", err)
	}
	if string(prompt) != "You are careful.\n\nBuild the adapter" {
		t.Fatalf("prompt file = %q", string(prompt))
	}

	var sidecar grokSessionSidecar
	data, err := os.ReadFile(filepath.Join(artifactDir, grokSessionFilename))
	if err != nil {
		t.Fatalf("read session sidecar: %v", err)
	}
	if err := json.Unmarshal(data, &sidecar); err != nil {
		t.Fatalf("unmarshal session sidecar: %v", err)
	}
	if sidecar.SessionID != testGrokSessionID {
		t.Fatalf("sidecar session_id = %q, want %q", sidecar.SessionID, testGrokSessionID)
	}
	if sidecar.PromptTransport != "prompt-file" {
		t.Fatalf("sidecar prompt_transport = %q, want prompt-file", sidecar.PromptTransport)
	}
}

func TestGrokPreparePromptJSONWritesPrivateSidecarAndArgv(t *testing.T) {
	a := &GrokAdapter{}
	artifactDir := t.TempDir()
	spec := &types.DispatchSpec{
		Model:        "grok-build",
		Prompt:       "Build the adapter",
		SystemPrompt: "You are careful.",
		Cwd:          "/repo",
		ArtifactDir:  artifactDir,
		EngineOpts: map[string]any{
			"grok-session-id":            testGrokSessionID,
			"grok-prompt-transport":      "prompt-json",
			"grok-worker-report-schema":  grokWorkerReportSchemaV1,
			"effort":                     "high",
			"grok-ignored-report-schema": "left inert",
		},
	}

	prep, err := a.Prepare(spec)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if prep == nil || prep.SessionID != testGrokSessionID {
		t.Fatalf("Prepare result = %#v, want session %q", prep, testGrokSessionID)
	}
	got := a.BuildArgs(spec)
	compact := argValueAfter(t, got, "--prompt-json")
	wantCompact := `[{"type":"text","text":"You are careful."},{"type":"text","text":"Build the adapter"}]`
	if compact != wantCompact {
		t.Fatalf("prompt-json arg = %q, want %q", compact, wantCompact)
	}
	assertNotContains(t, got, "--prompt-file")
	assertNotContains(t, got, "--json-schema")
	assertContains(t, got, "--output-format")
	assertContains(t, got, "streaming-json")

	if _, err := os.Stat(filepath.Join(artifactDir, grokPromptFilename)); !os.IsNotExist(err) {
		t.Fatalf("prompt-file sidecar exists or stat failed unexpectedly: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(artifactDir, grokPromptJSONFilename))
	if err != nil {
		t.Fatalf("read prompt-json sidecar: %v", err)
	}
	if !strings.Contains(string(data), "\n  {") {
		t.Fatalf("prompt-json sidecar is not pretty JSON: %q", string(data))
	}
	var blocks []grokPromptBlock
	if err := json.Unmarshal(data, &blocks); err != nil {
		t.Fatalf("unmarshal prompt-json sidecar: %v", err)
	}
	if !reflect.DeepEqual(blocks, []grokPromptBlock{
		{Type: "text", Text: "You are careful."},
		{Type: "text", Text: "Build the adapter"},
	}) {
		t.Fatalf("prompt-json blocks = %#v", blocks)
	}

	var sidecar grokSessionSidecar
	sessionData, err := os.ReadFile(filepath.Join(artifactDir, grokSessionFilename))
	if err != nil {
		t.Fatalf("read session sidecar: %v", err)
	}
	if err := json.Unmarshal(sessionData, &sidecar); err != nil {
		t.Fatalf("unmarshal session sidecar: %v", err)
	}
	if sidecar.PromptTransport != "prompt-json" {
		t.Fatalf("sidecar prompt_transport = %q, want prompt-json", sidecar.PromptTransport)
	}
	if sidecar.PromptPath != filepath.Join(artifactDir, grokPromptJSONFilename) {
		t.Fatalf("sidecar prompt_path = %q, want prompt-json sidecar", sidecar.PromptPath)
	}
}

func TestGrokPreparePromptJSONOversizeFailsInvalidArgs(t *testing.T) {
	a := &GrokAdapter{}
	spec := &types.DispatchSpec{
		Prompt:      strings.Repeat("x", grokPromptJSONMaxBytes+1),
		ArtifactDir: t.TempDir(),
		EngineOpts: map[string]any{
			"grok-session-id":       testGrokSessionID,
			"grok-prompt-transport": "prompt-json",
		},
	}

	_, err := a.Prepare(spec)
	if err == nil {
		t.Fatal("Prepare error = nil, want invalid_args")
	}
	var prepareErr *types.AdapterPrepareError
	if !errors.As(err, &prepareErr) {
		t.Fatalf("Prepare error = %T %[1]v, want AdapterPrepareError", err)
	}
	if prepareErr.Code != "invalid_args" {
		t.Fatalf("prepare error code = %q, want invalid_args", prepareErr.Code)
	}
	if !strings.Contains(prepareErr.Message, grokPromptJSONOversizeError) {
		t.Fatalf("prepare error message = %q, want oversize message", prepareErr.Message)
	}
	if prepareErr.Hint != grokPromptJSONOversizeHint {
		t.Fatalf("prepare error hint = %q, want %q", prepareErr.Hint, grokPromptJSONOversizeHint)
	}
	if _, statErr := os.Stat(filepath.Join(spec.ArtifactDir, grokPromptJSONFilename)); !os.IsNotExist(statErr) {
		t.Fatalf("prompt-json sidecar exists after oversize failure or stat failed unexpectedly: %v", statErr)
	}
}

func TestGrokBuildArgsGeneratesUUIDAndUsesDefaults(t *testing.T) {
	a := &GrokAdapter{}
	spec := &types.DispatchSpec{
		Prompt:      "Reply OK",
		ArtifactDir: t.TempDir(),
		EngineOpts:  map[string]any{},
	}

	if _, err := a.Prepare(spec); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	args := a.BuildArgs(spec)
	sessionID, _ := spec.EngineOpts["grok-session-id"].(string)
	if !grokUUIDExactPattern.MatchString(sessionID) {
		t.Fatalf("generated session id = %q, want UUID", sessionID)
	}
	assertContains(t, args, "--model")
	assertContains(t, args, defaultGrokModel)
	assertContains(t, args, "--sandbox")
	assertContains(t, args, defaultGrokSandbox)
}

func TestGrokPrepareWithoutArtifactDirFailsAndBuildArgsDoesNotUseSingle(t *testing.T) {
	a := &GrokAdapter{}
	spec := &types.DispatchSpec{
		Prompt:     "Hello",
		EngineOpts: map[string]any{"grok-session-id": testGrokSessionID},
	}
	if _, err := a.Prepare(spec); err == nil {
		t.Fatal("Prepare error = nil, want missing artifact dir error")
	}
	args := a.BuildArgs(spec)

	assertContains(t, args, "--prompt-file")
	assertNotContains(t, args, "--single")
	assertNotContains(t, args, "Hello")
}

func TestGrokBuildArgsUnsafeSandboxAliasesDoNotReachArgv(t *testing.T) {
	a := &GrokAdapter{}
	for _, sandbox := range []string{"off", "none", "danger-full-access", "workspace-write", "full-access", "custom"} {
		t.Run(sandbox, func(t *testing.T) {
			args := a.BuildArgs(&types.DispatchSpec{
				Prompt:      "Hello",
				ArtifactDir: t.TempDir(),
				EngineOpts: map[string]any{
					"grok-session-id":    testGrokSessionID,
					"grok-prompt-path":   filepath.Join(t.TempDir(), "grok_prompt.md"),
					"sandbox":            sandbox,
					"disable-web-search": true,
				},
			})
			assertContains(t, args, "--sandbox")
			assertContains(t, args, defaultGrokSandbox)
			assertNotContains(t, args, sandbox)
		})
	}
}

func TestGrokBuildArgsDoNotForwardNativePolicyOptions(t *testing.T) {
	a := &GrokAdapter{}
	args := a.BuildArgs(&types.DispatchSpec{
		Prompt:      "Hello",
		ArtifactDir: t.TempDir(),
		EngineOpts: map[string]any{
			"grok-session-id":    testGrokSessionID,
			"grok-prompt-path":   filepath.Join(t.TempDir(), "grok_prompt.md"),
			"sandbox":            "workspace",
			"always-approve":     false,
			"disable-web-search": false,
			"allow":              []string{"Shell(ls:*)"},
			"deny":               []string{"Shell(rm:*)"},
		},
	})
	for _, forbidden := range []string{"--allow", "Shell(ls:*)", "--deny", "Shell(rm:*)"} {
		assertNotContains(t, args, forbidden)
	}
	assertContains(t, args, "--always-approve")
	assertContains(t, args, "--disable-web-search")
}

func TestGrokParseEventAccumulatesTextAndRedactsThought(t *testing.T) {
	a := &GrokAdapter{}
	spec := &types.DispatchSpec{
		Prompt:      "Hello",
		ArtifactDir: t.TempDir(),
		EngineOpts:  map[string]any{"grok-session-id": testGrokSessionID},
	}
	if _, err := a.Prepare(spec); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	if evt, err := a.ParseEvent(`{"type":"thought","data":"private chain of thought"}`); err != nil {
		t.Fatalf("ParseEvent thought: %v", err)
	} else if evt != nil {
		t.Fatalf("thought event = %#v, want nil", evt)
	}

	evt, err := a.ParseEvent(`{"type":"text","data":"Hello "}`)
	if err != nil {
		t.Fatalf("ParseEvent text: %v", err)
	}
	if evt.Kind != types.EventProgress || evt.Text != "Hello " {
		t.Fatalf("text evt = %#v", evt)
	}

	evt, err = a.ParseEvent(`{"type":"text","data":"world"}`)
	if err != nil {
		t.Fatalf("ParseEvent text 2: %v", err)
	}
	if evt.Kind != types.EventProgress || evt.Text != "world" {
		t.Fatalf("text evt 2 = %#v", evt)
	}

	evt, err = a.ParseEvent(`{"type":"end","sessionId":"` + testGrokSessionID + `","requestId":"req-1"}`)
	if err != nil {
		t.Fatalf("ParseEvent end: %v", err)
	}
	if evt.Kind != types.EventResponse || evt.Text != "Hello world" || evt.SessionID != testGrokSessionID {
		t.Fatalf("end evt = %#v", evt)
	}
	if strings.Contains(evt.Text, "private chain of thought") {
		t.Fatalf("response leaked thought text: %q", evt.Text)
	}
}

func TestGrokParseEventSessionMismatchFails(t *testing.T) {
	a := &GrokAdapter{}
	if _, err := a.Prepare(&types.DispatchSpec{
		Prompt:      "Hello",
		ArtifactDir: t.TempDir(),
		EngineOpts:  map[string]any{"grok-session-id": testGrokSessionID},
	}); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	_, err := a.ParseEvent(`{"type":"end","sessionId":"11111111-1111-4111-8111-111111111111"}`)
	if err == nil {
		t.Fatal("ParseEvent mismatch error = nil, want error")
	}
	if !strings.Contains(err.Error(), "session mismatch") {
		t.Fatalf("error = %q, want session mismatch", err)
	}
}

func TestGrokParseEventErrorAndMaxTurns(t *testing.T) {
	a := &GrokAdapter{}

	evt, err := a.ParseEvent(`{"type":"error","message":"unknown model id"}`)
	if err != nil {
		t.Fatalf("ParseEvent error: %v", err)
	}
	if evt.Kind != types.EventError || evt.ErrorCode != "model_not_found" {
		t.Fatalf("error evt = %#v", evt)
	}

	evt, err = a.ParseEvent(`{"type":"max_turns_reached"}`)
	if err != nil {
		t.Fatalf("ParseEvent max_turns: %v", err)
	}
	if evt.Kind != types.EventTurnFailed || evt.ErrorCode != "max_turns_reached" {
		t.Fatalf("max turns evt = %#v", evt)
	}
}

func TestGrokParseEventUnknownAndMalformed(t *testing.T) {
	a := &GrokAdapter{}

	evt, err := a.ParseEvent(`{"type":"future_event","data":"x"}`)
	if err != nil {
		t.Fatalf("ParseEvent unknown: %v", err)
	}
	if evt.Kind != types.EventRawPassthrough {
		t.Fatalf("unknown evt kind = %v, want raw passthrough", evt.Kind)
	}

	if _, err := a.ParseEvent(`{bad json`); err == nil {
		t.Fatal("ParseEvent malformed error = nil, want error")
	}
}

func TestGrokResumeArgsUsesResumeWithoutSessionID(t *testing.T) {
	a := &GrokAdapter{}
	artifactDir := t.TempDir()
	args := a.ResumeArgs(&types.DispatchSpec{
		Model:        "grok-build",
		SystemPrompt: "System",
		Cwd:          "/repo",
		ArtifactDir:  artifactDir,
		EngineOpts: map[string]any{
			"max-turns": 7,
		},
	}, testGrokSessionID, "continue")

	assertContains(t, args, "--resume")
	assertContains(t, args, testGrokSessionID)
	assertNotContains(t, args, "--session-id")
	assertNotContains(t, args, "--sandbox")
	assertContains(t, args, "--prompt-file")

	prompt, err := os.ReadFile(filepath.Join(artifactDir, "grok_resume_1.md"))
	if err != nil {
		t.Fatalf("read resume prompt: %v", err)
	}
	if string(prompt) != "System\n\ncontinue" {
		t.Fatalf("resume prompt = %q", string(prompt))
	}
}

func TestGrokResumeArgsPromptJSONUsesInitialTransport(t *testing.T) {
	a := &GrokAdapter{}
	artifactDir := t.TempDir()
	spec := &types.DispatchSpec{
		Model:        "grok-build",
		SystemPrompt: "System",
		Cwd:          "/repo",
		ArtifactDir:  artifactDir,
		EngineOpts: map[string]any{
			"grok-session-id":       testGrokSessionID,
			"grok-prompt-transport": "prompt-json",
		},
	}
	if _, err := a.Prepare(spec); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	spec.EngineOpts["grok-prompt-transport"] = "prompt-file"
	args := a.ResumeArgs(spec, testGrokSessionID, "continue")

	assertContains(t, args, "--resume")
	assertContains(t, args, testGrokSessionID)
	assertNotContains(t, args, "--session-id")
	assertNotContains(t, args, "--sandbox")
	assertContains(t, args, "--prompt-json")
	assertNotContains(t, args, "--prompt-file")
	compact := argValueAfter(t, args, "--prompt-json")
	wantCompact := `[{"type":"text","text":"System"},{"type":"text","text":"continue"}]`
	if compact != wantCompact {
		t.Fatalf("resume prompt-json arg = %q, want %q", compact, wantCompact)
	}

	data, err := os.ReadFile(filepath.Join(artifactDir, "grok_resume_1.json"))
	if err != nil {
		t.Fatalf("read resume prompt-json sidecar: %v", err)
	}
	var blocks []grokPromptBlock
	if err := json.Unmarshal(data, &blocks); err != nil {
		t.Fatalf("unmarshal resume prompt-json sidecar: %v", err)
	}
	if !reflect.DeepEqual(blocks, []grokPromptBlock{
		{Type: "text", Text: "System"},
		{Type: "text", Text: "continue"},
	}) {
		t.Fatalf("resume prompt-json blocks = %#v", blocks)
	}
}

func TestGrokResumeArgsClearsUnfinishedResponseBuffer(t *testing.T) {
	a := &GrokAdapter{}
	artifactDir := t.TempDir()
	if _, err := a.ParseEvent(`{"type":"text","data":"stale partial +"}`); err != nil {
		t.Fatalf("ParseEvent stale text: %v", err)
	}

	_ = a.ResumeArgs(&types.DispatchSpec{
		Model:       "grok-build",
		ArtifactDir: artifactDir,
	}, testGrokSessionID, "continue")

	if _, err := a.ParseEvent(`{"type":"text","data":"resumed final"}`); err != nil {
		t.Fatalf("ParseEvent resumed text: %v", err)
	}
	evt, err := a.ParseEvent(`{"type":"end","sessionId":"` + testGrokSessionID + `"}`)
	if err != nil {
		t.Fatalf("ParseEvent end: %v", err)
	}
	if evt.Kind != types.EventResponse {
		t.Fatalf("event kind = %v, want response", evt.Kind)
	}
	if evt.Text != "resumed final" {
		t.Fatalf("response = %q, want resumed final", evt.Text)
	}
}

func TestGrokDiscoverSessionID(t *testing.T) {
	a := &GrokAdapter{}
	artifactDir := t.TempDir()
	if _, err := a.Prepare(&types.DispatchSpec{
		Prompt:      "Hello",
		ArtifactDir: artifactDir,
		EngineOpts:  map[string]any{"grok-session-id": testGrokSessionID},
	}); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	got, err := a.DiscoverSessionID(&types.DispatchSpec{ArtifactDir: artifactDir})
	if err != nil {
		t.Fatalf("DiscoverSessionID: %v", err)
	}
	if got != testGrokSessionID {
		t.Fatalf("session id = %q, want %q", got, testGrokSessionID)
	}
}

func TestGrokRuntimePolicy(t *testing.T) {
	a := &GrokAdapter{}
	policy := types.ResolveAdapterRuntimePolicy("grok", a)
	if policy.StdinMode != types.AdapterStdinEOF {
		t.Fatalf("StdinMode = %q, want %q", policy.StdinMode, types.AdapterStdinEOF)
	}
	if policy.OutputMode != types.AdapterOutputEventStream {
		t.Fatalf("OutputMode = %q, want %q", policy.OutputMode, types.AdapterOutputEventStream)
	}
	if !policy.RequireNonEmptyResponse {
		t.Fatal("RequireNonEmptyResponse = false, want true")
	}
	if policy.SoftTimeoutWrapupMode != types.AdapterSoftTimeoutInboxResume {
		t.Fatalf("SoftTimeoutWrapupMode = %q, want %q", policy.SoftTimeoutWrapupMode, types.AdapterSoftTimeoutInboxResume)
	}
	if policy.FailureContextMode != types.AdapterFailureContextPrivateDiagnostics {
		t.Fatalf("FailureContextMode = %q, want %q", policy.FailureContextMode, types.AdapterFailureContextPrivateDiagnostics)
	}
}

func TestGrokEnvironmentPolicyAllowsOnlyBaselineAndXAI(t *testing.T) {
	a := &GrokAdapter{}
	policy := a.EnvironmentPolicy()
	if policy.Mode != types.AdapterEnvironmentAllowlist {
		t.Fatalf("mode = %q, want allowlist", policy.Mode)
	}
	for _, want := range []string{"HOME", "PATH", "GROK_*", "XAI_API_KEY", "XAI_*"} {
		if !containsString(policy.Allowlist, want) {
			t.Fatalf("allowlist missing %q: %#v", want, policy.Allowlist)
		}
	}
	for _, denied := range []string{"OPENAI_*", "ANTHROPIC_*", "GITHUB_*", "DATABASE_*", "TG_*"} {
		if !containsString(policy.Unset, denied) {
			t.Fatalf("unset missing %q: %#v", denied, policy.Unset)
		}
	}
}

func TestGrokDiagnoseFailureClassifiesPrivateDebugWithoutLeaking(t *testing.T) {
	a := &GrokAdapter{}
	artifactDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(artifactDir, grokDebugFilename), []byte("Authorization: secret-token\nError: rate limit 429\n"), 0o644); err != nil {
		t.Fatalf("write debug: %v", err)
	}

	diagnosis := a.DiagnoseFailure(types.AdapterFailureDiagnosticContext{
		Spec: &types.DispatchSpec{ArtifactDir: artifactDir},
	})
	if diagnosis == nil {
		t.Fatal("diagnosis = nil, want rate limit")
	}
	if diagnosis.Code != "provider_rate_limited" {
		t.Fatalf("diagnosis code = %q, want provider_rate_limited", diagnosis.Code)
	}
	if strings.Contains(diagnosis.Message, "secret-token") || strings.Contains(diagnosis.Suggestion, "secret-token") {
		t.Fatalf("diagnosis leaked private debug: %#v", diagnosis)
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func argValueAfter(t *testing.T, args []string, flag string) string {
	t.Helper()
	for i, arg := range args {
		if arg == flag {
			if i+1 >= len(args) {
				t.Fatalf("%s has no value in args %#v", flag, args)
			}
			return args[i+1]
		}
	}
	t.Fatalf("%s missing from args %#v", flag, args)
	return ""
}
