package adapter

import (
	"reflect"
	"strings"
	"testing"

	"github.com/buildoak/agent-mux/internal/types"
)

func TestClaudeBuildArgs(t *testing.T) {
	a := &ClaudeAdapter{}

	spec := &types.DispatchSpec{
		Model:  "claude-opus-4-6",
		Prompt: "Build the parser",
	}

	args := a.BuildArgs(spec)
	want := []string{"-p", "--output-format", "stream-json", "--verbose", "--model", "claude-opus-4-6", "--", "Build the parser"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %#v, want %#v", args, want)
	}
}

func TestClaudeBuildArgsMaxTurns(t *testing.T) {
	a := &ClaudeAdapter{}

	spec := &types.DispatchSpec{
		Prompt: "Build the parser",
		EngineOpts: map[string]any{
			"max-turns": float64(12),
		},
	}

	args := a.BuildArgs(spec)
	assertContains(t, args, "--max-turns")
	assertContains(t, args, "12")
}

func TestClaudeBuildArgsPermissionMode(t *testing.T) {
	a := &ClaudeAdapter{}

	spec := &types.DispatchSpec{
		Prompt: "Build the parser",
		EngineOpts: map[string]any{
			"permission-mode": "plan",
		},
	}

	args := a.BuildArgs(spec)
	assertContains(t, args, "--permission-mode")
	assertContains(t, args, "plan")
}

func TestClaudeBuildArgsEmptyPermissionMode(t *testing.T) {
	a := &ClaudeAdapter{}

	spec := &types.DispatchSpec{
		Prompt: "Build the parser",
		EngineOpts: map[string]any{
			"permission-mode": "",
		},
	}

	args := a.BuildArgs(spec)
	assertNotContains(t, args, "--permission-mode")
}

func TestClaudeBuildArgsWithAddDirs(t *testing.T) {
	a := &ClaudeAdapter{}

	spec := &types.DispatchSpec{
		Prompt: "test prompt",
		EngineOpts: map[string]any{
			"add-dir": []any{"/tmp/scripts", "/tmp/helpers"},
		},
	}

	args := a.BuildArgs(spec)
	assertContains(t, args, "--add-dir")
	assertContains(t, args, "/tmp/scripts")
	assertContains(t, args, "/tmp/helpers")
}

func TestClaudeBuildArgsNoAddDirsWhenEmpty(t *testing.T) {
	a := &ClaudeAdapter{}

	spec := &types.DispatchSpec{
		Prompt:     "test prompt",
		EngineOpts: map[string]any{},
	}

	args := a.BuildArgs(spec)
	assertNotContains(t, args, "--add-dir")
}

func TestClaudeBuildArgsSystemPrompt(t *testing.T) {
	a := &ClaudeAdapter{}

	spec := &types.DispatchSpec{
		SystemPrompt: "You are a Go expert.",
		Prompt:       "Build the parser",
	}

	args := a.BuildArgs(spec)
	assertContains(t, args, "--system-prompt")
	assertContains(t, args, "You are a Go expert.")
	if got := args[len(args)-1]; got != "Build the parser" {
		t.Fatalf("last arg = %q, want prompt", got)
	}
}

func TestClaudeParseSystemInit(t *testing.T) {
	a := &ClaudeAdapter{}

	line := `{"type":"system","subtype":"init","session_id":"abc123-def456","model":"claude-opus-4-6"}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Kind != types.EventSessionStart {
		t.Fatalf("kind = %d, want %d", evt.Kind, types.EventSessionStart)
	}
	if evt.SessionID != "abc123-def456" {
		t.Fatalf("session_id = %q, want abc123-def456", evt.SessionID)
	}
}

func TestClaudeParseAssistantText(t *testing.T) {
	a := &ClaudeAdapter{}

	line := `{"type":"assistant","message":{"content":[{"type":"text","text":"I'll start by reading the main configuration file."}]}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Kind != types.EventProgress {
		t.Fatalf("kind = %d, want %d", evt.Kind, types.EventProgress)
	}
	if evt.Text != "I'll start by reading the main configuration file." {
		t.Fatalf("text = %q", evt.Text)
	}
}

func TestClaudeParseToolUseRead(t *testing.T) {
	a := &ClaudeAdapter{}

	line := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tool_01ABC","name":"Read","input":{"file_path":"/path/to/project/src/main.go"}}]}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Kind != types.EventFileRead {
		t.Fatalf("kind = %d, want %d", evt.Kind, types.EventFileRead)
	}
	if evt.SecondaryKind != types.EventToolStart {
		t.Fatalf("secondary kind = %d, want %d", evt.SecondaryKind, types.EventToolStart)
	}
	if evt.FilePath != "/path/to/project/src/main.go" {
		t.Fatalf("file_path = %q", evt.FilePath)
	}
}

func TestClaudeParseToolUseGlob(t *testing.T) {
	a := &ClaudeAdapter{}

	line := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tool_01ABC","name":"Glob","input":{}}]}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Kind != types.EventFileRead {
		t.Fatalf("kind = %d, want %d", evt.Kind, types.EventFileRead)
	}
}

func TestClaudeParseToolUseGrep(t *testing.T) {
	a := &ClaudeAdapter{}

	line := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tool_01ABC","name":"Grep","input":{}}]}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Kind != types.EventFileRead {
		t.Fatalf("kind = %d, want %d", evt.Kind, types.EventFileRead)
	}
}

func TestClaudeParseToolUseEdit(t *testing.T) {
	a := &ClaudeAdapter{}

	line := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tool_01ABC","name":"Edit","input":{"file_path":"/path/to/project/src/main.go"}}]}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Kind != types.EventToolStart {
		t.Fatalf("kind = %d, want %d", evt.Kind, types.EventToolStart)
	}
	if evt.Tool != "Edit" {
		t.Fatalf("tool = %q", evt.Tool)
	}
}

func TestClaudeParseToolUseWrite(t *testing.T) {
	a := &ClaudeAdapter{}

	line := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tool_01ABC","name":"Write","input":{"file_path":"/path/to/project/src/main.go"}}]}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Kind != types.EventToolStart {
		t.Fatalf("kind = %d, want %d", evt.Kind, types.EventToolStart)
	}
	if evt.Tool != "Write" {
		t.Fatalf("tool = %q", evt.Tool)
	}
}

func TestClaudeParseToolUseBash(t *testing.T) {
	a := &ClaudeAdapter{}

	line := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tool_01ABC","name":"Bash","input":{"command":"go test ./..."}}]}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Kind != types.EventCommandRun {
		t.Fatalf("kind = %d, want %d", evt.Kind, types.EventCommandRun)
	}
	if evt.Command != "go test ./..." {
		t.Fatalf("command = %q", evt.Command)
	}
}

func TestClaudeParseToolUseOther(t *testing.T) {
	a := &ClaudeAdapter{}

	line := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tool_01ABC","name":"WebSearch","input":{}}]}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Kind != types.EventToolStart {
		t.Fatalf("kind = %d, want %d", evt.Kind, types.EventToolStart)
	}
	if evt.Tool != "WebSearch" {
		t.Fatalf("tool = %q", evt.Tool)
	}
}

func TestClaudeParseToolResultEditSuccess(t *testing.T) {
	a := &ClaudeAdapter{}

	_, err := a.ParseEvent(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tool_01ABC","name":"Edit","input":{"file_path":"/path/to/project/src/main.go"}}]}}`)
	if err != nil {
		t.Fatalf("ParseEvent tool_use: %v", err)
	}

	line := `{"type":"assistant","message":{"content":[{"type":"tool_result","tool_use_id":"tool_01ABC","content":"file written","is_error":false}]}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent tool_result: %v", err)
	}
	if evt.Kind != types.EventFileWrite {
		t.Fatalf("kind = %d, want %d", evt.Kind, types.EventFileWrite)
	}
	if evt.FilePath != "/path/to/project/src/main.go" {
		t.Fatalf("file_path = %q", evt.FilePath)
	}
}

func TestClaudeParseToolResultReadOther(t *testing.T) {
	a := &ClaudeAdapter{}

	line := `{"type":"assistant","message":{"content":[{"type":"tool_result","tool_use_id":"tool_01ABC","name":"Read","content":"package main...","is_error":false}]}}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Kind != types.EventToolEnd {
		t.Fatalf("kind = %d, want %d", evt.Kind, types.EventToolEnd)
	}
	if evt.Tool != "Read" {
		t.Fatalf("tool = %q", evt.Tool)
	}
}

func TestClaudeParseResultSuccess(t *testing.T) {
	a := &ClaudeAdapter{}

	line := `{"type":"result","subtype":"success","result":"Built the parser. 3 files modified.","session_id":"abc123-def456","usage":{"input_tokens":45000,"output_tokens":8200,"cache_read_input_tokens":12000,"cache_creation_input_tokens":3000},"duration_ms":45200,"num_turns":12}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Kind != types.EventResponse {
		t.Fatalf("kind = %d, want %d", evt.Kind, types.EventResponse)
	}
	if evt.Text != "Built the parser. 3 files modified." {
		t.Fatalf("text = %q", evt.Text)
	}
	if evt.SessionID != "abc123-def456" {
		t.Fatalf("session_id = %q", evt.SessionID)
	}
	if evt.Tokens == nil {
		t.Fatal("tokens should not be nil")
	}
	if evt.Tokens.Input != 45000 {
		t.Fatalf("tokens.input = %d", evt.Tokens.Input)
	}
	if evt.Tokens.Output != 8200 {
		t.Fatalf("tokens.output = %d", evt.Tokens.Output)
	}
	if evt.Tokens.CacheRead != 12000 || evt.Tokens.CacheWrite != 3000 {
		t.Fatalf("cache tokens = %+v", evt.Tokens)
	}
	if evt.Turns != 12 {
		t.Fatalf("turns = %d, want 12", evt.Turns)
	}
}

func TestClaudeParseResultError(t *testing.T) {
	a := &ClaudeAdapter{}

	line := `{"type":"result","subtype":"error","error":"OMIT_LEGACY_DIAGNOSTIC","session_id":"abc123-def456"}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt.Kind != types.EventTurnFailed {
		t.Fatalf("kind = %d, want %d", evt.Kind, types.EventTurnFailed)
	}
	if evt.ErrorCode != "result_error" {
		t.Fatalf("error_code = %q", evt.ErrorCode)
	}
	if evt.Text != "Claude Code ended without a completed turn." || strings.Contains(evt.Text, "OMIT_LEGACY_DIAGNOSTIC") {
		t.Fatalf("text = %q", evt.Text)
	}
}

func TestClaudeParseMalformedOutput(t *testing.T) {
	a := &ClaudeAdapter{}
	for _, line := range []string{"not json", "{}", `{"type":"system","subtype":"init"}`, `{"type":"result","result":{}}`} {
		if event, err := a.ParseEvent(line); err == nil || event != nil {
			t.Errorf("ParseEvent(%q) = %v, %v, want error", line, event, err)
		}
	}
}

func TestClaudeParseEmptyLine(t *testing.T) {
	a := &ClaudeAdapter{}

	evt, err := a.ParseEvent("")
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if evt != nil {
		t.Fatalf("evt = %#v, want nil", evt)
	}
}

func TestClaudeSupportsResume(t *testing.T) {
	a := &ClaudeAdapter{}
	if !a.SupportsResume() {
		t.Fatal("SupportsResume() = false, want true")
	}
}

func TestClaudeResumeArgs(t *testing.T) {
	a := &ClaudeAdapter{}

	args := a.ResumeArgs(nil, "abc123-def456", "continue from there")
	want := []string{"-p", "--output-format", "stream-json", "--verbose", "--resume", "abc123-def456", "--", "continue from there"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %#v, want %#v", args, want)
	}
}

func TestClaudeResumePreservesOptionsAndLiteralPrompt(t *testing.T) {
	a := &ClaudeAdapter{}
	spec := &types.DispatchSpec{
		Model: "sonnet", Prompt: "--literal", SystemPrompt: "context",
		EngineOpts: map[string]any{"max-turns": 3, "permission-mode": "plan", "add-dir": []string{"/project/two"}},
	}
	want := []string{"-p", "--output-format", "stream-json", "--verbose", "--resume", "selected", "--model", "sonnet", "--max-turns", "3", "--permission-mode", "plan", "--system-prompt", "context", "--add-dir", "/project/two", "--", "--continue"}
	if args := a.ResumeArgs(spec, "selected", "--continue"); !reflect.DeepEqual(args, want) {
		t.Fatalf("resume args = %q, want %q", args, want)
	}
	if args := a.BuildArgs(spec); !reflect.DeepEqual(args[len(args)-2:], []string{"--", "--literal"}) {
		t.Fatalf("prompt is not separated from flags: %q", args)
	}
	policy := types.ResolveAdapterRuntimePolicy("claude", a)
	if policy.HasWritableStdin() || policy.UsesPlainStdout() || !policy.RequireNonEmptyResponse || policy.FailureContextMode != types.AdapterFailureContextPrivateDiagnostics {
		t.Fatalf("unexpected headless policy %+v", policy)
	}
}

func TestClaudeToolCompletionsMatchUserEnvelopes(t *testing.T) {
	a := &ClaudeAdapter{}
	parse := func(line string) *types.HarnessEvent {
		event, err := a.ParseEvent(line)
		if err != nil || event == nil {
			t.Fatalf("ParseEvent(%s) = %+v, %v", line, event, err)
		}
		return event
	}
	parse(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Edit","input":{"file_path":"one"}},{"type":"tool_use","id":"b","name":"Write","input":{"file_path":"two"}},{"type":"tool_use","id":"c","name":"Write","input":{"file_path":"denied"}}]}}`)
	result := parse(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"c","is_error":true,"content":"error"},{"type":"tool_result","tool_use_id":"a","content":[{"type":"text","text":"done"}]},{"type":"tool_result","tool_use_id":"b","is_error":false}]}}`)
	if result.Kind != types.EventFileWrite || !reflect.DeepEqual(result.FilePaths, []string{"one", "two"}) {
		t.Fatalf("completed paths: %+v", result)
	}
	result = parse(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"b"}]}}`)
	if result.Kind != types.EventToolEnd {
		t.Fatalf("duplicate completion credited: %+v", result)
	}
	parse(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"x","name":"Edit","input":{"file_path":"old"}}]}}`)
	a.ResumeArgs(nil, "id", "resume")
	result = parse(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"x"}]}}`)
	if result.Kind != types.EventToolEnd {
		t.Fatalf("previous generation credited: %+v", result)
	}
}

func TestClaudeResultBoundaries(t *testing.T) {
	a := &ClaudeAdapter{}
	for _, tc := range []struct{ line, code string }{
		{`{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"result":"PRIVATE"}`, "provider_rate_limited"},
		{`{"type":"result","subtype":"success","is_error":true,"api_error_status":401,"result":"PRIVATE"}`, "provider_auth_failed"},
		{`{"type":"result","subtype":"success","result":"blocked","num_turns":0}`, "result_error"},
		{`{"type":"result","subtype":"success","result":"partial","terminal_reason":"aborted_tools"}`, "result_error"},
		{`{"type":"result","subtype":"success","is_error":false,"num_turns":1,"stop_reason":"pause_turn","terminal_reason":"completed","result":"PRIVATE"}`, "result_error"},
		{`{"type":"result","subtype":"success","stop_reason":"max_tokens","result":"PRIVATE"}`, "result_error"},
		{`{"type":"result","subtype":"success","stop_reason":"refusal","result":"PRIVATE"}`, "result_error"},
		{`{"type":"result","subtype":"error_during_execution","errors":["PRIVATE"]}`, "result_error"},
		{`{"type":"result","subtype":"unrecognized","result":"partial"}`, "result_error"},
	} {
		result, err := a.ParseEvent(tc.line)
		if err != nil || result == nil || result.Kind != types.EventTurnFailed || result.ErrorCode != tc.code || strings.Contains(result.Text, "PRIVATE") {
			t.Errorf("ParseEvent(%s) = %+v, %v", tc.line, result, err)
		}
	}
	evt, err := a.ParseEvent(`{"type":"result","subtype":"success","stop_reason":"stop_sequence","result":"done"}`)
	if err != nil || evt == nil || evt.Kind != types.EventResponse || evt.Text != "done" {
		t.Fatalf("expected completed stop sequence, got %+v, %v", evt, err)
	}
}
