package adapter

import (
	"reflect"
	"testing"

	"github.com/buildoak/agent-mux/internal/types"
)

func TestCodexBuildArgs(t *testing.T) {
	a := &CodexAdapter{}

	spec := &types.DispatchSpec{
		Model:  "gpt-5.4",
		Effort: "high",
		Prompt: "Build the parser",
		Cwd:    "/path/to/project",
		EngineOpts: map[string]any{
			"sandbox": "workspace-write",
		},
	}

	args := a.BuildArgs(spec)

	assertContains(t, args, "exec")
	assertContains(t, args, "--json")
	assertContains(t, args, "-m")
	assertContains(t, args, "gpt-5.4")
	assertContains(t, args, "-s")
	assertContains(t, args, "workspace-write")
	assertContains(t, args, "-C")
	assertContains(t, args, "/path/to/project")
	assertContains(t, args, "-c")
	assertContains(t, args, "model_reasoning_effort=high")
	assertContains(t, args, "Build the parser")
}

func TestCodexBuildArgsDefaults(t *testing.T) {
	a := &CodexAdapter{}

	spec := &types.DispatchSpec{
		Prompt:     "test prompt",
		FullAccess: true,
		EngineOpts: map[string]any{},
	}

	args := a.BuildArgs(spec)

	// Default full access -> dangerously bypass
	assertContains(t, args, "--dangerously-bypass-approvals-and-sandbox")
}

func TestBuildArgsUsesDispatchEffortMax(t *testing.T) {
	a := &CodexAdapter{}
	args := a.BuildArgs(&types.DispatchSpec{
		Model:      "gpt-5.6-sol",
		Effort:     "max",
		Prompt:     "work",
		Cwd:        "/repo",
		EngineOpts: map[string]any{"sandbox": "workspace-write"},
	})
	want := []string{"exec", "--json", "-m", "gpt-5.6-sol", "-s", "workspace-write", "-C", "/repo", "-c", "model_reasoning_effort=max", "work"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %#v, want %#v", args, want)
	}
}

func TestBuildArgsUsesDispatchEffortUltra(t *testing.T) {
	a := &CodexAdapter{}
	args := a.BuildArgs(&types.DispatchSpec{Model: "gpt-5.6-sol", Effort: "ultra", Prompt: "work", EngineOpts: map[string]any{}})
	assertContains(t, args, "model_reasoning_effort=ultra")
}

func TestCodexBuildArgsWithSystemPrompt(t *testing.T) {
	a := &CodexAdapter{}

	spec := &types.DispatchSpec{
		Prompt:       "Build it",
		SystemPrompt: "You are a Go expert.",
		EngineOpts:   map[string]any{},
	}

	args := a.BuildArgs(spec)

	// Last arg should be the combined prompt
	lastArg := args[len(args)-1]
	if lastArg != "You are a Go expert.\n\nBuild it" {
		t.Errorf("prompt = %q, want system + user combined", lastArg)
	}
}

func TestCodexBuildArgsPermissionModeOverridesSandbox(t *testing.T) {
	a := &CodexAdapter{}

	spec := &types.DispatchSpec{
		Prompt:     "test prompt",
		FullAccess: true,
		EngineOpts: map[string]any{
			"permission-mode": "plan",
			"sandbox":         "workspace-write",
		},
	}

	args := a.BuildArgs(spec)

	assertContains(t, args, "-s")
	assertContains(t, args, "plan")
	assertNotContains(t, args, "--dangerously-bypass-approvals-and-sandbox")
	assertNotContains(t, args, "workspace-write")
}

func TestCodexBuildArgsEmptyPermissionModeUsesSandboxLogic(t *testing.T) {
	a := &CodexAdapter{}

	spec := &types.DispatchSpec{
		Prompt:     "test prompt",
		FullAccess: true,
		EngineOpts: map[string]any{
			"permission-mode": "",
		},
	}

	args := a.BuildArgs(spec)

	assertContains(t, args, "--dangerously-bypass-approvals-and-sandbox")
	assertNotContains(t, args, "plan")
}

func TestCodexParseThreadStarted(t *testing.T) {
	a := &CodexAdapter{}

	line := `{"type":"thread.started","thread_id":"thread_abc123","model":"gpt-5.4"}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}

	if evt.Kind != types.EventSessionStart {
		t.Errorf("kind = %d, want EventSessionStart", evt.Kind)
	}
	if evt.SessionID != "thread_abc123" {
		t.Errorf("session_id = %q, want thread_abc123", evt.SessionID)
	}
}

func TestCodexParseTurnStarted(t *testing.T) {
	a := &CodexAdapter{}

	line := `{"type":"turn.started","turn_index":0}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}

	// turn.started has no direct mapping
	if evt != nil {
		t.Errorf("turn.started should return nil event, got kind=%d", evt.Kind)
	}
}

func TestCodexParseItemStartedCommand(t *testing.T) {
	a := &CodexAdapter{}

	line := `{"type":"item.started","item_id":"item_001","item":{"type":"command_execution","command":"go test ./..."}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}

	if evt.Kind != types.EventCommandRun {
		t.Errorf("kind = %d, want EventCommandRun", evt.Kind)
	}
	if evt.SecondaryKind != types.EventToolStart {
		t.Errorf("secondary kind = %d, want EventToolStart", evt.SecondaryKind)
	}
	if evt.Command != "go test ./..." {
		t.Errorf("command = %q, want 'go test ./...'", evt.Command)
	}
}

func TestCodexBuildArgsAcceptsJSONDecodedAddDir(t *testing.T) {
	a := &CodexAdapter{}

	spec := &types.DispatchSpec{
		Prompt: "test prompt",
		EngineOpts: map[string]any{
			"add-dir": []any{"/tmp/a", "/tmp/b"},
		},
	}

	args := a.BuildArgs(spec)
	assertContains(t, args, "--add-dir")
	assertContains(t, args, "/tmp/a")
	assertContains(t, args, "/tmp/b")
}

func TestCodexParseItemUpdatedMessage(t *testing.T) {
	a := &CodexAdapter{}

	line := `{"type":"item.updated","item_id":"item_002","item":{"type":"agent_message","text":"I'll run the tests"}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}

	if evt.Kind != types.EventProgress {
		t.Errorf("kind = %d, want EventProgress", evt.Kind)
	}
	if evt.Text != "I'll run the tests" {
		t.Errorf("text = %q", evt.Text)
	}
}

func TestCodexParseItemCompletedMessage(t *testing.T) {
	a := &CodexAdapter{}

	line := `{"type":"item.completed","item_id":"item_002","item":{"type":"agent_message","text":"Done building the parser."},"duration_ms":2300}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}

	if evt.Kind != types.EventResponse {
		t.Errorf("kind = %d, want EventResponse", evt.Kind)
	}
	if evt.Text != "Done building the parser." {
		t.Errorf("text = %q", evt.Text)
	}
}

func TestCodexParseItemCompletedCommand(t *testing.T) {
	a := &CodexAdapter{}

	line := `{"type":"item.completed","item_id":"item_001","item":{"type":"command_execution","command":"go test ./..."},"exit_code":0,"duration_ms":1200}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}

	if evt.Kind != types.EventToolEnd {
		t.Errorf("kind = %d, want EventToolEnd", evt.Kind)
	}
	if evt.DurationMS != 1200 {
		t.Errorf("duration_ms = %d, want 1200", evt.DurationMS)
	}
}

func TestCodexParseItemCompletedFileChange(t *testing.T) {
	a := &CodexAdapter{}

	line := `{"type":"item.completed","item_id":"item_003","item":{"type":"file_change","file_path":"internal/parser/parser.go"},"change_type":"modified","duration_ms":150}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}

	if evt.Kind != types.EventFileWrite {
		t.Errorf("kind = %d, want EventFileWrite", evt.Kind)
	}
	if evt.FilePath != "internal/parser/parser.go" {
		t.Errorf("file_path = %q", evt.FilePath)
	}
}

func TestCodexParseTurnCompleted(t *testing.T) {
	a := &CodexAdapter{}

	line := `{"type":"turn.completed","turn_index":0,"usage":{"input_tokens":23000,"output_tokens":4500,"reasoning_tokens":1200},"duration_ms":34000}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}

	if evt.Kind != types.EventTurnComplete {
		t.Errorf("kind = %d, want EventTurnComplete", evt.Kind)
	}
	if evt.Tokens == nil {
		t.Fatal("tokens should not be nil")
	}
	if evt.Tokens.Input != 23000 {
		t.Errorf("tokens.input = %d, want 23000", evt.Tokens.Input)
	}
	if evt.Tokens.Output != 4500 {
		t.Errorf("tokens.output = %d, want 4500", evt.Tokens.Output)
	}
	if evt.Tokens.Reasoning != 1200 {
		t.Errorf("tokens.reasoning = %d, want 1200", evt.Tokens.Reasoning)
	}
}

func TestParseReasoningOutputTokensAndCachedInputTokens(t *testing.T) {
	a := &CodexAdapter{}
	line := `{"type":"turn.completed","usage":{"input_tokens":23000,"cached_input_tokens":17000,"output_tokens":4500,"reasoning_output_tokens":1200}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Tokens == nil || evt.Tokens.Reasoning != 1200 || evt.Tokens.CacheRead != 17000 {
		t.Fatalf("tokens = %#v, want reasoning=1200 cache_read=17000", evt.Tokens)
	}
}

func TestParseFileChangesArray(t *testing.T) {
	a := &CodexAdapter{}
	line := `{"type":"item.completed","item":{"type":"file_change","changes":[{"path":"a.go","kind":"update"},{"path":"b.go","kind":"add"}]}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Kind != types.EventFileWrite || !reflect.DeepEqual(evt.FilePaths, []string{"a.go", "b.go"}) || evt.FilePath != "a.go" {
		t.Fatalf("event = %#v, want both changed paths", evt)
	}
}

func TestParseCollaborationActivity(t *testing.T) {
	a := &CodexAdapter{}
	for _, eventType := range []string{"item.started", "item.completed"} {
		evt, err := a.ParseEvent(`{"type":"` + eventType + `","item":{"type":"collab_tool_call"}}`)
		if err != nil {
			t.Fatalf("ParseEvent(%s): %v", eventType, err)
		}
		if evt == nil || evt.Tool != "collab_tool_call" {
			t.Fatalf("ParseEvent(%s) = %#v, want observed collaboration tool activity", eventType, evt)
		}
	}
}

func TestCodexParseTurnFailed(t *testing.T) {
	a := &CodexAdapter{}

	line := `{"type":"turn.failed","turn_index":0,"error":{"code":"context_length_exceeded","message":"Conversation exceeded maximum context length."}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}

	if evt.Kind != types.EventTurnFailed {
		t.Errorf("kind = %d, want EventTurnFailed", evt.Kind)
	}
	if evt.ErrorCode != "context_length_exceeded" {
		t.Errorf("error_code = %q", evt.ErrorCode)
	}
}

func TestCodexParseError(t *testing.T) {
	a := &CodexAdapter{}

	line := `{"type":"error","code":"model_not_found","message":"Model 'gpt-99' is not available."}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}

	if evt.Kind != types.EventError {
		t.Errorf("kind = %d, want EventError", evt.Kind)
	}
	if evt.ErrorCode != "model_not_found" {
		t.Errorf("error_code = %q, want model_not_found", evt.ErrorCode)
	}
}

func TestCodexParseMalformedJSON(t *testing.T) {
	a := &CodexAdapter{}

	line := `not json at all`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent should not error on malformed, got: %v", err)
	}
	if evt.Kind != types.EventRawPassthrough {
		t.Errorf("kind = %d, want EventRawPassthrough", evt.Kind)
	}
}

func TestCodexParseEmptyLine(t *testing.T) {
	a := &CodexAdapter{}

	evt, err := a.ParseEvent("")
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt != nil {
		t.Error("empty line should return nil")
	}
}

func TestCodexParseUnknownType(t *testing.T) {
	a := &CodexAdapter{}

	line := `{"type":"future.new_event","data":"something"}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Kind != types.EventRawPassthrough {
		t.Errorf("kind = %d, want EventRawPassthrough", evt.Kind)
	}
}

func TestCodexSupportsResume(t *testing.T) {
	a := &CodexAdapter{}
	if !a.SupportsResume() {
		t.Error("Codex should support resume")
	}
}

func TestCodexResumeArgsIncludesInitialModel(t *testing.T) {
	a := &CodexAdapter{}
	args := a.ResumeArgs(&types.DispatchSpec{Model: "gpt-5.4-mini", Effort: "xhigh"}, "thread_abc123", "wrap up")
	want := []string{"exec", "resume", "-m", "gpt-5.4-mini", "-c", "model_reasoning_effort=xhigh", "--json", "thread_abc123", "wrap up"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %#v, want %#v", args, want)
	}
}

func TestCodexResumeArgsOmitsModelWhenUnset(t *testing.T) {
	a := &CodexAdapter{}
	args := a.ResumeArgs(&types.DispatchSpec{}, "thread_abc123", "wrap up")
	want := []string{"exec", "resume", "--json", "thread_abc123", "wrap up"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %#v, want %#v", args, want)
	}
}

func assertContains(t *testing.T, slice []string, want string) {
	t.Helper()
	for _, s := range slice {
		if s == want {
			return
		}
	}
	t.Errorf("slice %v does not contain %q", slice, want)
}

func assertNotContains(t *testing.T, slice []string, want string) {
	t.Helper()
	for _, s := range slice {
		if s == want {
			t.Errorf("slice %v unexpectedly contains %q", slice, want)
			return
		}
	}
}

func TestValidateCodexSandboxAcceptsValidValues(t *testing.T) {
	for _, val := range []string{"danger-full-access", "workspace-write", "read-only"} {
		spec := &types.DispatchSpec{
			Prompt:     "test",
			EngineOpts: map[string]any{"sandbox": val},
		}
		badVal, ok := ValidateCodexSandbox(spec)
		if !ok {
			t.Errorf("ValidateCodexSandbox rejected valid value %q (returned %q)", val, badVal)
		}
	}
}

func TestValidateCodexSandboxRejectsInvalidValues(t *testing.T) {
	for _, val := range []string{"none", "full-access", "write", "readOnly", "sandbox-off"} {
		spec := &types.DispatchSpec{
			Prompt:     "test",
			EngineOpts: map[string]any{"sandbox": val},
		}
		badVal, ok := ValidateCodexSandbox(spec)
		if ok {
			t.Errorf("ValidateCodexSandbox accepted invalid value %q", val)
		}
		if badVal != val {
			t.Errorf("ValidateCodexSandbox returned badVal=%q, want %q", badVal, val)
		}
	}
}

func TestValidateCodexSandboxSkipsWhenPermissionModeSet(t *testing.T) {
	spec := &types.DispatchSpec{
		Prompt: "test",
		EngineOpts: map[string]any{
			"permission-mode": "plan",
			"sandbox":         "totally-invalid",
		},
	}
	_, ok := ValidateCodexSandbox(spec)
	if !ok {
		t.Error("ValidateCodexSandbox should skip validation when permission-mode is set")
	}
}

func TestValidateCodexSandboxDefaultIsValid(t *testing.T) {
	spec := &types.DispatchSpec{
		Prompt:     "test",
		EngineOpts: map[string]any{},
	}
	_, ok := ValidateCodexSandbox(spec)
	if !ok {
		t.Error("ValidateCodexSandbox should accept default (no sandbox key)")
	}
}
