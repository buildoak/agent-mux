package types

import (
	"encoding/json"
	"errors"
	"testing"
)

type runtimePolicyTestAdapter struct {
	resume    bool
	policy    AdapterRuntimePolicy
	envPolicy AdapterEnvironmentPolicy
}

func (a runtimePolicyTestAdapter) Binary() string { return "test" }

func (a runtimePolicyTestAdapter) BuildArgs(*DispatchSpec) []string { return nil }

func (a runtimePolicyTestAdapter) EnvVars(*DispatchSpec) ([]string, error) { return nil, nil }

func (a runtimePolicyTestAdapter) ParseEvent(string) (*HarnessEvent, error) { return nil, nil }

func (a runtimePolicyTestAdapter) SupportsResume() bool { return a.resume }

func (a runtimePolicyTestAdapter) ResumeArgs(*DispatchSpec, string, string) []string { return nil }

func (a runtimePolicyTestAdapter) RuntimePolicy() AdapterRuntimePolicy { return a.policy }

func (a runtimePolicyTestAdapter) EnvironmentPolicy() AdapterEnvironmentPolicy { return a.envPolicy }

func TestDispatchResultCompleted(t *testing.T) {
	r := &DispatchResult{
		SchemaVersion:     1,
		Status:            StatusCompleted,
		DispatchID:        "01JQXYZ",
		Response:          "Built the parser.",
		ResponseTruncated: false,
		FullOutput:        nil,
		HandoffSummary:    "Implemented Go parser.",
		Artifacts:         []string{"/tmp/agent-mux/01JQXYZ/src/parser.go"},
		Activity: &DispatchActivity{
			FilesChanged: []string{"src/parser.go"},
			FilesRead:    []string{"src/types.go"},
			CommandsRun:  []string{"go build ./..."},
			ToolCalls:    []string{"Read", "Edit"},
		},
		Metadata: &DispatchMetadata{
			Engine:  "codex",
			Model:   "gpt-5.4",
			Tokens:  &TokenUsage{Input: 45000, Output: 8200},
			Turns:   12,
			CostUSD: 0.23,
		},
		DurationMS: 45200,
	}

	data, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded DispatchResult
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if decoded.Status != StatusCompleted {
		t.Errorf("status = %q, want %q", decoded.Status, StatusCompleted)
	}
	if decoded.DispatchID != "01JQXYZ" {
		t.Errorf("dispatch_id = %q, want %q", decoded.DispatchID, "01JQXYZ")
	}
	if decoded.FullOutput != nil {
		t.Errorf("full_output should be nil")
	}
	if decoded.FullOutputPath != nil {
		t.Errorf("full_output_path should be nil")
	}
	if decoded.Error != nil {
		t.Errorf("error should be nil for completed")
	}
	if decoded.Partial {
		t.Errorf("partial should be false for completed")
	}
}

func TestResolveAdapterRuntimePolicyDefaults(t *testing.T) {
	policy := ResolveAdapterRuntimePolicy("claude", runtimePolicyTestAdapter{resume: true})

	if policy.StdinMode != AdapterStdinWritablePipe {
		t.Fatalf("stdin mode = %q, want %q", policy.StdinMode, AdapterStdinWritablePipe)
	}
	if policy.OutputMode != AdapterOutputEventStream {
		t.Fatalf("output mode = %q, want %q", policy.OutputMode, AdapterOutputEventStream)
	}
	if policy.SoftTimeoutWrapupMode != AdapterSoftTimeoutInboxResume {
		t.Fatalf("soft timeout wrapup = %q, want %q", policy.SoftTimeoutWrapupMode, AdapterSoftTimeoutInboxResume)
	}
	if policy.FailureContextMode != AdapterFailureContextStderrTail {
		t.Fatalf("failure context = %q, want %q", policy.FailureContextMode, AdapterFailureContextStderrTail)
	}
}

func TestResolveAdapterRuntimePolicyCodexKeepsStdinEOFDefault(t *testing.T) {
	policy := ResolveAdapterRuntimePolicy("codex", runtimePolicyTestAdapter{resume: true})

	if policy.StdinMode != AdapterStdinEOF {
		t.Fatalf("stdin mode = %q, want %q", policy.StdinMode, AdapterStdinEOF)
	}
	if policy.SoftTimeoutWrapupMode != AdapterSoftTimeoutInboxResume {
		t.Fatalf("soft timeout wrapup = %q, want %q", policy.SoftTimeoutWrapupMode, AdapterSoftTimeoutInboxResume)
	}
}

func TestResolveAdapterRuntimePolicyAdapterOverride(t *testing.T) {
	policy := ResolveAdapterRuntimePolicy("agy", runtimePolicyTestAdapter{
		resume: false,
		policy: AdapterRuntimePolicy{
			StdinMode:               AdapterStdinEOF,
			OutputMode:              AdapterOutputPlainStdout,
			RequireNonEmptyResponse: true,
			SoftTimeoutWrapupMode:   AdapterSoftTimeoutNoWrapup,
			FailureContextMode:      AdapterFailureContextPrivateDiagnostics,
		},
	})

	if policy.StdinMode != AdapterStdinEOF {
		t.Fatalf("stdin mode = %q, want %q", policy.StdinMode, AdapterStdinEOF)
	}
	if policy.OutputMode != AdapterOutputPlainStdout {
		t.Fatalf("output mode = %q, want %q", policy.OutputMode, AdapterOutputPlainStdout)
	}
	if !policy.RequireNonEmptyResponse {
		t.Fatal("RequireNonEmptyResponse = false, want true")
	}
	if policy.SoftTimeoutWrapupMode != AdapterSoftTimeoutNoWrapup {
		t.Fatalf("soft timeout wrapup = %q, want %q", policy.SoftTimeoutWrapupMode, AdapterSoftTimeoutNoWrapup)
	}
	if policy.FailureContextMode != AdapterFailureContextPrivateDiagnostics {
		t.Fatalf("failure context = %q, want %q", policy.FailureContextMode, AdapterFailureContextPrivateDiagnostics)
	}
	if policy.HasWritableStdin() {
		t.Fatal("HasWritableStdin() = true, want false")
	}
	if !policy.UsesPlainStdout() {
		t.Fatal("UsesPlainStdout() = false, want true")
	}
	if policy.SupportsSoftTimeoutWrapup() {
		t.Fatal("SupportsSoftTimeoutWrapup() = true, want false")
	}
}

func TestResolveAdapterEnvironmentPolicyDefaultsToInherit(t *testing.T) {
	policy := ResolveAdapterEnvironmentPolicy(runtimePolicyTestAdapter{})

	if policy.Mode != AdapterEnvironmentInheritParent {
		t.Fatalf("mode = %q, want %q", policy.Mode, AdapterEnvironmentInheritParent)
	}
}

func TestRestrictedAdapterEnvironmentPolicy(t *testing.T) {
	policy := RestrictedAdapterEnvironmentPolicy("GROK_*", "XAI_API_KEY")

	if policy.Mode != AdapterEnvironmentAllowlist {
		t.Fatalf("mode = %q, want %q", policy.Mode, AdapterEnvironmentAllowlist)
	}
	for _, want := range []string{"HOME", "PATH", "LC_*", "GROK_*", "XAI_API_KEY"} {
		found := false
		for _, got := range policy.Allowlist {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("allowlist missing %q: %#v", want, policy.Allowlist)
		}
	}
	if len(policy.Unset) == 0 {
		t.Fatal("unset patterns empty, want common secret scrub patterns")
	}
}

func TestAdapterPrepareErrorCarriesPublicDispatchFields(t *testing.T) {
	err := NewAdapterPrepareError("invalid_args", "payload too large", "Use prompt-file transport.")

	if err.Code != "invalid_args" {
		t.Fatalf("code = %q, want invalid_args", err.Code)
	}
	if err.Error() != "payload too large" {
		t.Fatalf("Error() = %q, want message", err.Error())
	}
	if err.Hint != "Use prompt-file transport." {
		t.Fatalf("hint = %q", err.Hint)
	}
}

func TestAdapterPrepareErrorUnwrapsCause(t *testing.T) {
	cause := errors.New("compact prompt-json exceeds argv limit")
	err := &AdapterPrepareError{Code: "invalid_args", Err: cause}

	if err.Error() != cause.Error() {
		t.Fatalf("Error() = %q, want cause text", err.Error())
	}
	if !errors.Is(err, cause) {
		t.Fatal("errors.Is did not match wrapped cause")
	}
}

func TestDispatchResultTimedOut(t *testing.T) {
	r := &DispatchResult{
		SchemaVersion:  1,
		Status:         StatusTimedOut,
		DispatchID:     "01JQXYZ",
		Response:       "Was building parser when timeout hit.",
		HandoffSummary: "Parser partially built.",
		Artifacts:      []string{"/tmp/agent-mux/01JQXYZ/src/parser.go"},
		Partial:        true,
		Recoverable:    true,
		Reason:         "Soft timeout at 600s.",
		Activity:       &DispatchActivity{FilesChanged: []string{}, FilesRead: []string{}, CommandsRun: []string{}, ToolCalls: []string{}},
		Metadata:       &DispatchMetadata{Engine: "codex", Model: "gpt-5.4", Tokens: &TokenUsage{Input: 1000, Output: 500}},
		DurationMS:     660000,
	}

	data, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded DispatchResult
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if decoded.Status != StatusTimedOut {
		t.Errorf("status = %q, want %q", decoded.Status, StatusTimedOut)
	}
	if !decoded.Partial {
		t.Error("partial should be true for timed_out")
	}
	if !decoded.Recoverable {
		t.Error("recoverable should be true for timed_out")
	}
}

func TestDispatchResultFailed(t *testing.T) {
	r := &DispatchResult{
		SchemaVersion:  1,
		Status:         StatusFailed,
		DispatchID:     "01JQXYZ",
		Response:       "",
		HandoffSummary: "",
		Artifacts:      []string{},
		Error: &DispatchError{
			Code:      "model_not_found",
			Message:   "Model 'gpt-99' not found.",
			Hint:      "The selected model is not available for the current engine.",
			Example:   "Retry with a supported model. Example: agent-mux -E codex -m gpt-5.4 --cwd /repo \"<prompt>\".",
			Retryable: true,
		},
		Activity:   &DispatchActivity{FilesChanged: []string{}, FilesRead: []string{}, CommandsRun: []string{}, ToolCalls: []string{}},
		Metadata:   &DispatchMetadata{Engine: "codex", Model: "", Tokens: &TokenUsage{}},
		DurationMS: 430,
	}

	data, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded DispatchResult
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if decoded.Status != StatusFailed {
		t.Errorf("status = %q, want %q", decoded.Status, StatusFailed)
	}
	if decoded.Error == nil {
		t.Fatal("error should not be nil for failed")
	}
	if decoded.Error.Code != "model_not_found" {
		t.Errorf("error.code = %q, want %q", decoded.Error.Code, "model_not_found")
	}
	if !decoded.Error.Retryable {
		t.Error("error.retryable should be true")
	}
	if decoded.Error.Hint != "The selected model is not available for the current engine." {
		t.Errorf("error.hint = %q", decoded.Error.Hint)
	}
	if decoded.Error.Example != "Retry with a supported model. Example: agent-mux -E codex -m gpt-5.4 --cwd /repo \"<prompt>\"." {
		t.Errorf("error.example = %q", decoded.Error.Example)
	}
}

func TestFullOutputNullMarshal(t *testing.T) {
	r := &DispatchResult{
		SchemaVersion: 1,
		Status:        StatusCompleted,
		FullOutput:    nil,
		Artifacts:     []string{},
		Activity:      &DispatchActivity{FilesChanged: []string{}, FilesRead: []string{}, CommandsRun: []string{}, ToolCalls: []string{}},
		Metadata:      &DispatchMetadata{Engine: "codex", Tokens: &TokenUsage{}},
	}

	data, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	// full_output should be null in JSON
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal raw: %v", err)
	}
	if string(raw["full_output"]) != "null" {
		t.Errorf("full_output = %s, want null", string(raw["full_output"]))
	}
}

func TestFullOutputStringMarshal(t *testing.T) {
	path := "/tmp/agent-mux/01JQXYZ/full_output.md"
	r := &DispatchResult{
		SchemaVersion:  1,
		Status:         StatusCompleted,
		FullOutput:     &path,
		FullOutputPath: &path,
		Artifacts:      []string{},
		Activity:       &DispatchActivity{FilesChanged: []string{}, FilesRead: []string{}, CommandsRun: []string{}, ToolCalls: []string{}},
		Metadata:       &DispatchMetadata{Engine: "codex", Tokens: &TokenUsage{}},
	}

	data, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded DispatchResult
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.FullOutput == nil || *decoded.FullOutput != path {
		t.Errorf("full_output = %v, want %q", decoded.FullOutput, path)
	}
	if decoded.FullOutputPath == nil || *decoded.FullOutputPath != path {
		t.Errorf("full_output_path = %v, want %q", decoded.FullOutputPath, path)
	}
}

func TestOmitemptyFields(t *testing.T) {
	r := &DispatchResult{
		SchemaVersion: 1,
		Status:        StatusCompleted,
		Artifacts:     []string{},
		Activity:      &DispatchActivity{FilesChanged: []string{}, FilesRead: []string{}, CommandsRun: []string{}, ToolCalls: []string{}},
		Metadata:      &DispatchMetadata{Engine: "codex", Tokens: &TokenUsage{}},
	}

	data, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal raw: %v", err)
	}

	// These should be omitted when zero-valued
	for _, key := range []string{"partial", "recoverable", "reason", "error", "full_output_path", "artifacts_total", "artifacts_truncated"} {
		if _, exists := raw[key]; exists {
			t.Errorf("%q should be omitted when zero-valued, got %s", key, string(raw[key]))
		}
	}

	// These should always be present (no omitempty)
	for _, key := range []string{"schema_version", "status", "dispatch_id", "response", "response_truncated", "full_output", "handoff_summary", "artifacts", "activity", "metadata", "duration_ms"} {
		if _, exists := raw[key]; !exists {
			t.Errorf("%q should always be present", key)
		}
	}
}

func TestDispatchSpecRoundTrip(t *testing.T) {
	spec := &DispatchSpec{
		DispatchID:               "01JQXYZ",
		Engine:                   "codex",
		Model:                    "gpt-5.4",
		Effort:                   "high",
		Prompt:                   "Build the parser",
		Cwd:                      "/path/to/project",
		ContextFile:              "/tmp/context.md",
		ArtifactDir:              "/tmp/agent-mux/01JQXYZ/",
		MaxDepth:                 2,
		Depth:                    1,
		FullAccess:               true,
		TimeoutSec:               120,
		GraceSec:                 60,
		ConvergenceCheckpointSec: 90,
		EngineOpts:               map[string]any{"sandbox": "danger-full-access"},
	}

	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded DispatchSpec
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if decoded.Engine != "codex" {
		t.Errorf("engine = %q, want %q", decoded.Engine, "codex")
	}
	if decoded.ContextFile != "/tmp/context.md" {
		t.Errorf("context_file = %q, want %q", decoded.ContextFile, "/tmp/context.md")
	}
	if decoded.FullAccess != true {
		t.Error("full_access should be true")
	}
	if decoded.TimeoutSec != 120 || decoded.GraceSec != 60 || decoded.ConvergenceCheckpointSec != 90 {
		t.Errorf("timing = timeout:%d grace:%d checkpoint:%d, want 120/60/90", decoded.TimeoutSec, decoded.GraceSec, decoded.ConvergenceCheckpointSec)
	}
	if decoded.EngineOpts["sandbox"] != "danger-full-access" {
		t.Errorf("engine_opts.sandbox = %v, want danger-full-access", decoded.EngineOpts["sandbox"])
	}
}

func TestDispatchSpecJSONTagNames(t *testing.T) {
	spec := &DispatchSpec{
		DispatchID:               "01JQXYZ",
		Engine:                   "codex",
		Effort:                   "high",
		Prompt:                   "test",
		Cwd:                      "/tmp",
		ContextFile:              "/tmp/context.md",
		ArtifactDir:              "/tmp/agent-mux/01JQXYZ/",
		MaxDepth:                 2,
		Depth:                    1,
		FullAccess:               true,
		TimeoutSec:               120,
		GraceSec:                 60,
		ConvergenceCheckpointSec: 90,
	}

	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal raw: %v", err)
	}

	expectedKeys := []string{
		"dispatch_id", "engine", "effort", "prompt", "cwd",
		"context_file", "artifact_dir", "timeout_sec", "grace_sec",
		"convergence_checkpoint_sec", "max_depth", "depth", "full_access",
	}
	for _, key := range expectedKeys {
		if _, exists := raw[key]; !exists {
			t.Errorf("expected JSON key %q not found", key)
		}
	}
	if _, exists := raw["coordinator"]; exists {
		t.Errorf("legacy JSON key %q should be omitted when marshaling", "coordinator")
	}
}

func TestTokenUsageOmitempty(t *testing.T) {
	tok := &TokenUsage{Input: 100, Output: 50}
	data, err := json.Marshal(tok)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal raw: %v", err)
	}

	// reasoning=0 should be omitted
	if _, exists := raw["reasoning"]; exists {
		t.Error("reasoning should be omitted when zero")
	}
	if _, exists := raw["cache_read"]; exists {
		t.Error("cache_read should be omitted when zero")
	}
	if _, exists := raw["cache_write"]; exists {
		t.Error("cache_write should be omitted when zero")
	}

	// With reasoning set
	tok.Reasoning = 1200
	data, err = json.Marshal(tok)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal raw: %v", err)
	}
	if _, exists := raw["reasoning"]; !exists {
		t.Error("reasoning should be present when non-zero")
	}
	tok.CacheRead = 12
	tok.CacheWrite = 34
	data, err = json.Marshal(tok)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal raw: %v", err)
	}
	if _, exists := raw["cache_read"]; !exists {
		t.Error("cache_read should be present when non-zero")
	}
	if _, exists := raw["cache_write"]; !exists {
		t.Error("cache_write should be present when non-zero")
	}
}
