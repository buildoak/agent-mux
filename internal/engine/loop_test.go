package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/buildoak/agent-mux/internal/dispatch"
	"github.com/buildoak/agent-mux/internal/engine/adapter"
	"github.com/buildoak/agent-mux/internal/event"
	"github.com/buildoak/agent-mux/internal/steer"
	"github.com/buildoak/agent-mux/internal/types"
)

type resumeCall struct {
	sessionID string
	message   string
	model     string
}

type scriptedAdapter struct {
	mu                  sync.Mutex
	baseBinary          string
	resumeBinary        string
	supportsResume      bool
	initialScript       string
	initialPrompt       string
	prepareFunc         func(*types.DispatchSpec) (*types.AdapterPrepareResult, error)
	prepareCalls        int
	buildArgsSawPrepare bool
	env                 []string
	envErr              error
	envPolicy           *types.AdapterEnvironmentPolicy
	runtimePolicy       *types.AdapterRuntimePolicy
	resumeScript        func(sessionID, message string) string
	resumeCalls         []resumeCall
	failResumeStart     bool
	discoveredSessionID string
	discoverErr         error
}

type diagnosticScriptedAdapter struct {
	*scriptedAdapter
	mu        sync.Mutex
	diagnosis *types.AdapterFailureDiagnosis
	calls     []types.AdapterFailureDiagnosticContext
}

func newScriptedAdapter(initialScript string) *scriptedAdapter {
	return &scriptedAdapter{
		baseBinary:     "bash",
		supportsResume: true,
		initialScript:  initialScript,
		resumeScript: func(sessionID, message string) string {
			return "exit 0"
		},
	}
}

func newDiagnosticScriptedAdapter(initialScript string, diagnosis *types.AdapterFailureDiagnosis) *diagnosticScriptedAdapter {
	return &diagnosticScriptedAdapter{
		scriptedAdapter: newScriptedAdapter(initialScript),
		diagnosis:       diagnosis,
	}
}

func (a *diagnosticScriptedAdapter) DiagnoseFailure(ctx types.AdapterFailureDiagnosticContext) *types.AdapterFailureDiagnosis {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, ctx)
	return a.diagnosis
}

func (a *diagnosticScriptedAdapter) DiagnosticCalls() []types.AdapterFailureDiagnosticContext {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]types.AdapterFailureDiagnosticContext, len(a.calls))
	copy(out, a.calls)
	return out
}

func (a *scriptedAdapter) Binary() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.resumeBinary != "" {
		return a.resumeBinary
	}
	return a.baseBinary
}

func (a *scriptedAdapter) BuildArgs(spec *types.DispatchSpec) []string {
	a.mu.Lock()
	if spec != nil {
		a.initialPrompt = spec.Prompt
		if spec.ArtifactDir != "" {
			_, err := os.Stat(filepath.Join(spec.ArtifactDir, "prepared.marker"))
			a.buildArgsSawPrepare = err == nil
		}
	}
	a.mu.Unlock()
	return []string{"-c", a.initialScript}
}

func (a *scriptedAdapter) Prepare(spec *types.DispatchSpec) (*types.AdapterPrepareResult, error) {
	a.mu.Lock()
	a.prepareCalls++
	prepareFunc := a.prepareFunc
	a.mu.Unlock()
	if prepareFunc == nil {
		return nil, nil
	}
	return prepareFunc(spec)
}

func (a *scriptedAdapter) EnvVars(spec *types.DispatchSpec) ([]string, error) {
	if a.envErr != nil {
		return nil, a.envErr
	}
	if len(a.env) == 0 {
		return nil, nil
	}
	return append([]string(nil), a.env...), nil
}

func (a *scriptedAdapter) EnvironmentPolicy() types.AdapterEnvironmentPolicy {
	if a.envPolicy == nil {
		return types.AdapterEnvironmentPolicy{}
	}
	return *a.envPolicy
}

func (a *scriptedAdapter) RuntimePolicy() types.AdapterRuntimePolicy {
	if a.runtimePolicy == nil {
		return types.AdapterRuntimePolicy{}
	}
	return *a.runtimePolicy
}

func (a *scriptedAdapter) SupportsResume() bool {
	return a.supportsResume
}

func (a *scriptedAdapter) ResumeArgs(spec *types.DispatchSpec, sessionID, message string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	model := ""
	if spec != nil {
		model = spec.Model
	}
	a.resumeCalls = append(a.resumeCalls, resumeCall{sessionID: sessionID, message: message, model: model})
	if a.failResumeStart {
		a.resumeBinary = "nonexistent-binary-for-resume"
	}
	return []string{"-c", a.resumeScript(sessionID, message)}
}

func (a *scriptedAdapter) DiscoverSessionID(_ *types.DispatchSpec) (string, error) {
	if a.discoverErr != nil {
		return "", a.discoverErr
	}
	return a.discoveredSessionID, nil
}

func (a *scriptedAdapter) Calls() []resumeCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]resumeCall, len(a.resumeCalls))
	copy(out, a.resumeCalls)
	return out
}

func (a *scriptedAdapter) InitialPrompt() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.initialPrompt
}

func (a *scriptedAdapter) PrepareCalls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.prepareCalls
}

func (a *scriptedAdapter) BuildArgsSawPrepare() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.buildArgsSawPrepare
}

func (a *scriptedAdapter) ParseEvent(line string) (*types.HarnessEvent, error) {
	if line == "" {
		return nil, nil
	}
	parts := strings.SplitN(line, ":", 2)
	if len(parts) != 2 {
		return nil, nil
	}
	value := parts[1]
	switch parts[0] {
	case "SESSION":
		return &types.HarnessEvent{Kind: types.EventSessionStart, SessionID: value}, nil
	case "FILE_READ":
		return &types.HarnessEvent{Kind: types.EventFileRead, FilePath: value}, nil
	case "FILE_WRITE":
		return &types.HarnessEvent{Kind: types.EventFileWrite, FilePath: value}, nil
	case "COMMAND":
		return &types.HarnessEvent{Kind: types.EventCommandRun, Tool: "shell", Command: value}, nil
	case "TOOL_START":
		return &types.HarnessEvent{Kind: types.EventToolStart, Tool: "command_execution", Command: value}, nil
	case "TOOL_END":
		return &types.HarnessEvent{Kind: types.EventToolEnd, Tool: value}, nil
	case "PROGRESS":
		return &types.HarnessEvent{Kind: types.EventProgress, Text: value}, nil
	case "RESPONSE":
		return &types.HarnessEvent{Kind: types.EventResponse, Text: value}, nil
	case "TURN":
		tokenParts := strings.Split(value, ",")
		if len(tokenParts) != 3 {
			return nil, fmt.Errorf("invalid TURN payload %q", value)
		}
		input, err := strconv.Atoi(tokenParts[0])
		if err != nil {
			return nil, err
		}
		output, err := strconv.Atoi(tokenParts[1])
		if err != nil {
			return nil, err
		}
		reasoning, err := strconv.Atoi(tokenParts[2])
		if err != nil {
			return nil, err
		}
		return &types.HarnessEvent{
			Kind:   types.EventTurnComplete,
			Tokens: &types.TokenUsage{Input: input, Output: output, Reasoning: reasoning},
		}, nil
	case "ERROR":
		errParts := strings.SplitN(value, ":", 2)
		if len(errParts) != 2 {
			return nil, fmt.Errorf("invalid ERROR payload %q", value)
		}
		return &types.HarnessEvent{Kind: types.EventError, ErrorCode: errParts[0], Text: errParts[1]}, nil
	default:
		return nil, nil
	}
}

func TestLoopEngineInboxResumeHappyPath(t *testing.T) {
	artifactDir := t.TempDir()
	readyPath := filepath.Join(artifactDir, "ready")
	adapter := newScriptedAdapter(strings.Join([]string{
		fmt.Sprintf("touch %q", readyPath),
		"echo 'SESSION:session-1'",
		"trap 'exit 0' TERM",
		"while :; do sleep 0.1; done",
	}, "\n"))
	adapter.resumeScript = func(sessionID, message string) string {
		return strings.Join([]string{
			fmt.Sprintf("echo %q", "PROGRESS:resuming"),
			fmt.Sprintf("echo %q", "RESPONSE:resumed response"),
			fmt.Sprintf("echo %q", "TURN:3,2,1"),
		}, "\n")
	}

	result := runDispatchWithInboxMessage(t, adapter, artifactDir, readyPath, "inject now")

	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed, error = %+v", result.Status, result.Error)
	}
	if result.Response != "resumed response" {
		t.Fatalf("response = %q, want resumed response", result.Response)
	}
	calls := adapter.Calls()
	if len(calls) != 1 {
		t.Fatalf("resume calls = %d, want 1", len(calls))
	}
	if calls[0].sessionID != "session-1" || calls[0].message != "inject now" {
		t.Fatalf("resume call = %+v, want session-1/inject now", calls[0])
	}
	if calls[0].model != "gpt-5.4" {
		t.Fatalf("resume model = %q, want gpt-5.4", calls[0].model)
	}
	eventsPath := filepath.Join(artifactDir, "events.jsonl")
	eventsData, err := os.ReadFile(eventsPath)
	if err != nil {
		t.Fatalf("read events log: %v", err)
	}
	if !strings.Contains(string(eventsData), "\"type\":\"coordinator_inject\"") {
		t.Fatalf("events log missing coordinator_inject: %s", string(eventsData))
	}
}

func TestLoopEngineResumeUnsupportedFailsDispatch(t *testing.T) {
	artifactDir := t.TempDir()
	readyPath := filepath.Join(artifactDir, "ready")
	adapter := newScriptedAdapter(strings.Join([]string{
		fmt.Sprintf("touch %q", readyPath),
		"echo 'SESSION:session-unsupported'",
		"trap 'exit 0' TERM",
		"while :; do sleep 0.1; done",
	}, "\n"))
	adapter.supportsResume = false

	result := runDispatchWithInboxMessage(t, adapter, artifactDir, readyPath, "cannot resume")

	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "resume_unsupported" {
		t.Fatalf("error = %+v, want resume_unsupported", result.Error)
	}
}

func TestLoopEnginePersistsCompletedDispatchToStore(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	artifactDir := t.TempDir()
	response := strings.Repeat("x", 64)
	adapter := newScriptedAdapter(strings.Join([]string{
		fmt.Sprintf("echo %q", "RESPONSE:"+response),
		"echo 'TURN:1,1,0'",
	}, "\n"))

	spec := testDispatchSpec(artifactDir)

	engine := NewLoopEngine(adapter, io.Discard, nil)
	engine.SetAnnotations(types.DispatchAnnotations{})
	result, err := engine.Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed", result.Status)
	}

	record, err := dispatch.FindDispatchRecordByRef(spec.DispatchID)
	if err != nil {
		t.Fatalf("FindRecord: %v", err)
	}
	if record == nil {
		t.Fatal("FindRecord = nil, want record")
	}
	if record.Status != "completed" {
		t.Fatalf("status = %q, want completed", record.Status)
	}
	if record.Truncated {
		t.Fatal("truncated = true, want false (truncation removed)")
	}
	if record.ResponseChars != len(response) {
		t.Fatalf("response_chars = %d, want %d", record.ResponseChars, len(response))
	}
	if record.StartedAt == "" || record.EndedAt == "" {
		t.Fatalf("timestamps = %#v, want started_at and ended_at", record)
	}

	storedResponse, err := dispatch.ReadResult(spec.DispatchID)
	if err != nil {
		t.Fatalf("ReadResult: %v", err)
	}
	if storedResponse != response {
		t.Fatalf("stored response = %q, want %q", storedResponse, response)
	}
}

func TestLoopEnginePersistsFailedDispatchToStore(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	adapter := newScriptedAdapter("exit 0")
	adapter.baseBinary = "nonexistent-binary-that-does-not-exist"
	engine := NewLoopEngine(adapter, io.Discard, nil)

	spec := testDispatchSpec(t.TempDir())
	result, err := engine.Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}

	record, err := dispatch.FindDispatchRecordByRef(spec.DispatchID)
	if err != nil {
		t.Fatalf("FindRecord: %v", err)
	}
	if record == nil {
		t.Fatal("FindRecord = nil, want record")
	}
	if record.Status != "failed" {
		t.Fatalf("status = %q, want failed", record.Status)
	}

	storedResponse, err := dispatch.ReadResult(spec.DispatchID)
	if err != nil {
		t.Fatalf("ReadResult: %v", err)
	}
	if storedResponse != "" {
		t.Fatalf("stored response = %q, want empty string", storedResponse)
	}
}

func TestLoopEngineFailsParseErrorWithoutFinalResponse(t *testing.T) {
	artifactDir := t.TempDir()
	adapter := newScriptedAdapter("echo 'TURN:broken'")
	engine := NewLoopEngine(adapter, io.Discard, nil)

	result, err := engine.Dispatch(context.Background(), testDispatchSpec(artifactDir))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "parse_error" {
		t.Fatalf("error = %+v, want parse_error", result.Error)
	}
	if !strings.Contains(result.Error.Message, "no final response could be trusted") {
		t.Fatalf("error.message = %q, want parse error summary", result.Error.Message)
	}
}

func TestLoopEngineParseErrorExitZeroNoResponseIsFailed(t *testing.T) {
	// Engine exits 0 but produces only malformed NDJSON — no valid response.
	// This should be marked failed with parse_error code.
	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		"echo 'TURN:not,a,number'",
		"echo 'ERROR:badformat'",
		"exit 0",
	}, "\n"))
	engine := NewLoopEngine(adapter, io.Discard, nil)

	result, err := engine.Dispatch(context.Background(), testDispatchSpec(artifactDir))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "parse_error" {
		t.Fatalf("error = %+v, want parse_error", result.Error)
	}
	if !strings.Contains(result.Error.Message, "parse error") {
		t.Fatalf("error.message = %q, want parse error explanation", result.Error.Message)
	}
}

func TestLoopEngineKeepsCompletedStatusWhenParseErrorHasFinalResponse(t *testing.T) {
	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		"echo 'TURN:broken'",
		"echo 'RESPONSE:real answer'",
	}, "\n"))
	engine := NewLoopEngine(adapter, io.Discard, nil)

	result, err := engine.Dispatch(context.Background(), testDispatchSpec(artifactDir))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed, error = %+v", result.Status, result.Error)
	}
	if result.Response != "real answer" {
		t.Fatalf("response = %q, want real answer", result.Response)
	}
}

func TestLoopEngineFailsWhenAdapterEnvSetupFails(t *testing.T) {
	artifactDir := t.TempDir()
	markerPath := filepath.Join(artifactDir, "started")
	adapter := newScriptedAdapter(fmt.Sprintf("touch %q", markerPath))
	adapter.envErr = fmt.Errorf("write Gemini system prompt %q: permission denied", filepath.Join(artifactDir, "system_prompt.md"))
	engine := NewLoopEngine(adapter, io.Discard, nil)

	result, err := engine.Dispatch(context.Background(), testDispatchSpec(artifactDir))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "artifact_dir_unwritable" {
		t.Fatalf("error = %+v, want artifact_dir_unwritable", result.Error)
	}
	if !strings.Contains(result.Error.Message, "write Gemini system prompt") {
		t.Fatalf("error.message = %q, want surfaced env setup error", result.Error.Message)
	}
	if _, statErr := os.Stat(markerPath); !os.IsNotExist(statErr) {
		t.Fatalf("marker file exists or unexpected stat error = %v, harness should not have started", statErr)
	}
}

func TestLoopEngineGeminiPromptWriteFailure(t *testing.T) {
	artifactDir := t.TempDir()
	markerPath := filepath.Join(artifactDir, "started")
	adapter := newScriptedAdapter(fmt.Sprintf("touch %q", markerPath))
	adapter.envErr = fmt.Errorf("write system prompt to %q: permission denied", filepath.Join(artifactDir, "system_prompt.md"))
	engine := NewLoopEngine(adapter, io.Discard, nil)

	result, err := engine.Dispatch(context.Background(), testDispatchSpec(artifactDir))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "artifact_dir_unwritable" {
		t.Fatalf("error = %+v, want artifact_dir_unwritable", result.Error)
	}
	if !strings.Contains(result.Error.Message, "write system prompt") {
		t.Fatalf("error.message = %q, want system prompt write error", result.Error.Message)
	}
	// Verify harness was never started.
	if _, statErr := os.Stat(markerPath); !os.IsNotExist(statErr) {
		t.Fatalf("marker file exists, harness should not have started")
	}
}

func TestLoopEngineResumePreservesActivityAndTokens(t *testing.T) {
	artifactDir := t.TempDir()
	readyPath := filepath.Join(artifactDir, "ready")
	adapter := newScriptedAdapter(strings.Join([]string{
		fmt.Sprintf("touch %q", readyPath),
		"echo 'SESSION:session-activity'",
		"echo 'FILE_READ:first.txt'",
		"echo 'COMMAND:git status'",
		"echo 'TURN:2,1,0'",
		"trap 'exit 0' TERM",
		"while :; do sleep 0.1; done",
	}, "\n"))
	adapter.resumeScript = func(sessionID, message string) string {
		return strings.Join([]string{
			"echo 'FILE_WRITE:second.txt'",
			"echo 'RESPONSE:done after resume'",
			"echo 'TURN:5,3,1'",
		}, "\n")
	}

	result := runDispatchWithInboxMessage(t, adapter, artifactDir, readyPath, "resume and finish")

	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed, error = %+v", result.Status, result.Error)
	}
	if result.Activity == nil {
		t.Fatal("activity is nil")
	}
	if !containsString(result.Activity.FilesRead, "first.txt") {
		t.Fatalf("files_read = %#v, want first.txt", result.Activity.FilesRead)
	}
	if !containsString(result.Activity.FilesChanged, "second.txt") {
		t.Fatalf("files_changed = %#v, want second.txt", result.Activity.FilesChanged)
	}
	if !containsString(result.Activity.CommandsRun, "git status") {
		t.Fatalf("commands_run = %#v, want git status", result.Activity.CommandsRun)
	}
	if result.Metadata == nil || result.Metadata.Tokens == nil {
		t.Fatalf("metadata tokens missing: %+v", result.Metadata)
	}
	if result.Metadata.Tokens.Input != 5 || result.Metadata.Tokens.Output != 3 || result.Metadata.Tokens.Reasoning != 1 {
		t.Fatalf("tokens = %+v, want cumulative resumed tokens", result.Metadata.Tokens)
	}
	if result.Metadata.Turns != 2 {
		t.Fatalf("turns = %d, want 2", result.Metadata.Turns)
	}
	if result.Metadata.SessionID != "session-activity" {
		t.Fatalf("session_id = %q, want session-activity", result.Metadata.SessionID)
	}
}

func TestLoopEngineNaturalExitWhileRestartPendingStillResumes(t *testing.T) {
	artifactDir := t.TempDir()
	readyPath := filepath.Join(artifactDir, "ready")
	adapter := newScriptedAdapter(strings.Join([]string{
		fmt.Sprintf("touch %q", readyPath),
		"echo 'SESSION:session-natural-exit'",
		"while [ ! -s \"$AGENT_MUX_ARTIFACT_DIR/inbox.md\" ]; do sleep 0.01; done",
		"echo 'PROGRESS:about to exit'",
		"exit 0",
	}, "\n"))
	adapter.resumeScript = func(sessionID, message string) string {
		return strings.Join([]string{
			"echo 'RESPONSE:resumed after exit'",
			"echo 'TURN:4,3,2'",
		}, "\n")
	}

	result := runDispatchWithInboxMessage(t, adapter, artifactDir, readyPath, "restart after exit")

	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed, error = %+v", result.Status, result.Error)
	}
	if result.Response != "resumed after exit" {
		t.Fatalf("response = %q, want resumed after exit", result.Response)
	}
	calls := adapter.Calls()
	if len(calls) != 1 {
		t.Fatalf("resume calls = %d, want 1", len(calls))
	}
	if calls[0].sessionID != "session-natural-exit" || calls[0].message != "restart after exit" {
		t.Fatalf("resume call = %+v, want session-natural-exit/restart after exit", calls[0])
	}
}

func TestLoopEngineResumePassesOriginalModel(t *testing.T) {
	artifactDir := t.TempDir()
	readyPath := filepath.Join(artifactDir, "ready")
	adapter := newScriptedAdapter(strings.Join([]string{
		fmt.Sprintf("touch %q", readyPath),
		"echo 'SESSION:session-model'",
		"trap 'exit 0' TERM",
		"while :; do sleep 0.1; done",
	}, "\n"))
	adapter.resumeScript = func(sessionID, message string) string {
		return strings.Join([]string{
			"echo 'RESPONSE:model preserved'",
			"echo 'TURN:1,1,0'",
		}, "\n")
	}

	spec := testDispatchSpec(artifactDir)
	spec.Model = "gpt-5.4-mini"
	result := runDispatchWithInboxMessageAndSpec(t, adapter, spec, readyPath, "resume on same model")

	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed, error = %+v", result.Status, result.Error)
	}
	calls := adapter.Calls()
	if len(calls) != 1 {
		t.Fatalf("resume calls = %d, want 1", len(calls))
	}
	if calls[0].model != "gpt-5.4-mini" {
		t.Fatalf("resume model = %q, want gpt-5.4-mini", calls[0].model)
	}
}

func TestLoopEngineInjectsUsefulPreambleIntoPrompt(t *testing.T) {
	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		"echo 'RESPONSE:ok'",
		"echo 'TURN:1,1,0'",
	}, "\n"))

	spec := testDispatchSpec(artifactDir)
	spec.DispatchID = "01TRACE"
	spec.ContextFile = "/tmp/context.md"
	spec.Prompt = "build the parser"

	engine := NewLoopEngine(adapter, io.Discard, nil)
	result, err := engine.Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed", result.Status)
	}

	wantPrefix := strings.Join([]string{
		"Relevant context from the coordinator is at $AGENT_MUX_CONTEXT. Read it before starting.",
		"$AGENT_MUX_ARTIFACT_DIR is for durable deliverables worth recovering. Use mktemp -d for large scratch data, caches, indexes, mirrors, and downloads unless they are themselves requested deliverables.",
		"",
		"build the parser",
	}, "\n")
	if got := adapter.InitialPrompt(); got != wantPrefix {
		t.Fatalf("initial prompt = %q, want %q", got, wantPrefix)
	}
}

func TestLoopEngineExportsDispatchEnvVars(t *testing.T) {
	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		`echo "RESPONSE:$AGENT_MUX_DISPATCH_ID|$AGENT_MUX_ARTIFACT_DIR"`,
		"echo 'TURN:1,1,0'",
	}, "\n"))

	spec := testDispatchSpec(artifactDir)
	spec.DispatchID = "01TRACEENV"

	engine := NewLoopEngine(adapter, io.Discard, nil)
	result, err := engine.Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed", result.Status)
	}
	want := "01TRACEENV|" + artifactDir
	if result.Response != want {
		t.Fatalf("response = %q, want %q", result.Response, want)
	}
}

func TestLoopEngineRunsPrepareBeforeBuildArgsAndPersistsPredeclaredSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		"echo 'RESPONSE:prepared ok'",
		"echo 'TURN:1,1,0'",
	}, "\n"))
	adapter.prepareFunc = func(spec *types.DispatchSpec) (*types.AdapterPrepareResult, error) {
		if spec == nil {
			t.Fatal("Prepare spec is nil")
		}
		if spec.ArtifactDir != artifactDir {
			t.Fatalf("Prepare artifact dir = %q, want %q", spec.ArtifactDir, artifactDir)
		}
		if _, err := os.Stat(spec.ArtifactDir); err != nil {
			t.Fatalf("artifact dir does not exist before Prepare: %v", err)
		}
		if err := os.WriteFile(filepath.Join(spec.ArtifactDir, "prepared.marker"), []byte("ok"), 0o600); err != nil {
			t.Fatalf("write prepare marker: %v", err)
		}
		return &types.AdapterPrepareResult{SessionID: "predeclared-session-1"}, nil
	}

	spec := testDispatchSpec(artifactDir)
	engine := NewLoopEngine(adapter, io.Discard, nil)
	result, err := engine.Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed; error = %+v", result.Status, result.Error)
	}
	if adapter.PrepareCalls() != 1 {
		t.Fatalf("Prepare calls = %d, want 1", adapter.PrepareCalls())
	}
	if !adapter.BuildArgsSawPrepare() {
		t.Fatal("BuildArgs did not observe marker written by Prepare")
	}
	if result.Metadata == nil || result.Metadata.SessionID != "predeclared-session-1" {
		t.Fatalf("metadata session_id = %+v, want predeclared-session-1", result.Metadata)
	}
	record, err := dispatch.FindDispatchRecordByRef(spec.DispatchID)
	if err != nil {
		t.Fatalf("FindRecord: %v", err)
	}
	if record == nil || record.SessionID != "predeclared-session-1" {
		t.Fatalf("record = %+v, want persisted predeclared session", record)
	}
	meta, err := dispatch.ReadPersistentMeta(spec.DispatchID)
	if err != nil {
		t.Fatalf("ReadPersistentMeta: %v", err)
	}
	if meta.SessionID != "predeclared-session-1" {
		t.Fatalf("persistent meta session_id = %q, want predeclared-session-1", meta.SessionID)
	}
}

func TestLoopEnginePrepareFailureFailsBeforeBuildArgsAndStart(t *testing.T) {
	artifactDir := t.TempDir()
	startedPath := filepath.Join(artifactDir, "started")
	adapter := newScriptedAdapter(fmt.Sprintf("touch %q", startedPath))
	adapter.prepareFunc = func(spec *types.DispatchSpec) (*types.AdapterPrepareResult, error) {
		return nil, errors.New("write grok_prompt.md: permission denied")
	}

	engine := NewLoopEngine(adapter, io.Discard, nil)
	result, err := engine.Dispatch(context.Background(), testDispatchSpec(artifactDir))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "adapter_prepare_failed" {
		t.Fatalf("error = %+v, want adapter_prepare_failed", result.Error)
	}
	if adapter.BuildArgsSawPrepare() {
		t.Fatal("BuildArgs should not have run after prepare failure")
	}
	if _, statErr := os.Stat(startedPath); !os.IsNotExist(statErr) {
		t.Fatalf("started marker stat error = %v, harness should not start", statErr)
	}
}

func TestLoopEngineTypedPrepareFailureUsesRequestedDispatchError(t *testing.T) {
	artifactDir := t.TempDir()
	startedPath := filepath.Join(artifactDir, "started")
	adapter := newScriptedAdapter(fmt.Sprintf("touch %q", startedPath))
	adapter.prepareFunc = func(spec *types.DispatchSpec) (*types.AdapterPrepareResult, error) {
		return nil, types.NewAdapterPrepareError(
			"unsafe_engine_option",
			"grok-prompt-transport=prompt-json is not supported by the production Grok adapter.",
			"Use prompt-file transport.",
		)
	}

	engine := NewLoopEngine(adapter, io.Discard, nil)
	result, err := engine.Dispatch(context.Background(), testDispatchSpec(artifactDir))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil {
		t.Fatal("error = nil, want unsafe_engine_option")
	}
	if result.Error.Code != "unsafe_engine_option" {
		t.Fatalf("error.code = %q, want unsafe_engine_option; error = %+v", result.Error.Code, result.Error)
	}
	if result.Error.Message != "grok-prompt-transport=prompt-json is not supported by the production Grok adapter." {
		t.Fatalf("error.message = %q", result.Error.Message)
	}
	if result.Error.Hint != "Use prompt-file transport." {
		t.Fatalf("error.hint = %q", result.Error.Hint)
	}
	if _, statErr := os.Stat(startedPath); !os.IsNotExist(statErr) {
		t.Fatalf("started marker stat error = %v, harness should not start", statErr)
	}
}

func TestLoopEngineAdapterEnvironmentAllowlistScrubsParentSecrets(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("LC_TEST", "locale-ok")
	t.Setenv("OPENAI_API_KEY", "secret-openai")
	t.Setenv("UNRELATED_SECRET", "secret-unrelated")

	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		`echo "RESPONSE:${HOME}|${LC_TEST}|${OPENAI_API_KEY}|${UNRELATED_SECRET}|${AGENT_MUX_DISPATCH_ID}|${ADAPTER_ONLY}"`,
		"echo 'TURN:1,1,0'",
	}, "\n"))
	adapter.env = []string{"ADAPTER_ONLY=adapter-ok"}
	policy := types.RestrictedAdapterEnvironmentPolicy()
	adapter.envPolicy = &policy

	spec := testDispatchSpec(artifactDir)
	spec.DispatchID = "01ENVALLOW"
	engine := NewLoopEngine(adapter, io.Discard, nil)
	result, err := engine.Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed; error = %+v", result.Status, result.Error)
	}
	want := homeDir + "|locale-ok|||01ENVALLOW|adapter-ok"
	if result.Response != want {
		t.Fatalf("response = %q, want %q", result.Response, want)
	}
}

func TestLoopEngineGrokEnvironmentScrubsParentSecrets(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "openai-secret")
	t.Setenv("ANTHROPIC_API_KEY", "anthropic-secret")
	t.Setenv("GITHUB_TOKEN", "github-secret")
	t.Setenv("DATABASE_URL", "database-secret")
	t.Setenv("DB_PASSWORD", "db-secret")
	t.Setenv("TG_TOKEN", "tg-secret")
	t.Setenv("UNRELATED_SECRET", "unrelated-secret")
	t.Setenv("XAI_API_KEY", "xai-ok")
	t.Setenv("GROK_TOKEN", "grok-ok")

	installFakeGrok(t, `#!/bin/sh
session=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--session-id" ]; then shift; session="$1"; fi
  shift
done
printf '{"type":"text","data":"%s"}\n' "$OPENAI_API_KEY|$ANTHROPIC_API_KEY|$GITHUB_TOKEN|$DATABASE_URL|$DB_PASSWORD|$TG_TOKEN|$UNRELATED_SECRET|$XAI_API_KEY|$GROK_TOKEN"
printf '{"type":"end","sessionId":"%s"}\n' "$session"
`)

	artifactDir := t.TempDir()
	spec := testGrokDispatchSpec(artifactDir)
	result, err := NewLoopEngine(&adapter.GrokAdapter{}, io.Discard, nil).Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed; error = %+v", result.Status, result.Error)
	}
	if result.Response != "|||||||xai-ok|grok-ok" {
		t.Fatalf("response = %q, want unrelated secrets scrubbed", result.Response)
	}
}

func TestLoopEngineGrokPersistsPredeclaredSessionBeforeStart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	argvPath := filepath.Join(t.TempDir(), "argv.txt")
	installFakeGrok(t, fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" > %q
session=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--session-id" ]; then shift; session="$1"; fi
  shift
done
printf '{"type":"text","data":"ok"}\n'
printf '{"type":"end","sessionId":"%%s"}\n' "$session"
`, argvPath))

	artifactDir := t.TempDir()
	spec := testGrokDispatchSpec(artifactDir)
	spec.Prompt = "secret prompt must stay in file"
	spec.EngineOpts["sandbox"] = "danger-full-access"
	spec.FullAccess = true

	result, err := NewLoopEngine(&adapter.GrokAdapter{}, io.Discard, nil).Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed; error = %+v", result.Status, result.Error)
	}
	if result.Metadata == nil || !strings.Contains(result.Metadata.SessionID, "-") {
		t.Fatalf("metadata session_id = %+v, want predeclared UUID", result.Metadata)
	}
	meta, err := dispatch.ReadPersistentMeta(spec.DispatchID)
	if err != nil {
		t.Fatalf("ReadPersistentMeta: %v", err)
	}
	if meta.SessionID != result.Metadata.SessionID {
		t.Fatalf("persistent session_id = %q, want %q", meta.SessionID, result.Metadata.SessionID)
	}
	argv, err := os.ReadFile(argvPath)
	if err != nil {
		t.Fatalf("read argv capture: %v", err)
	}
	argvText := string(argv)
	for _, forbidden := range []string{"secret prompt must stay in file", "--single", "danger-full-access", "workspace-write", "full-access"} {
		if strings.Contains(argvText, forbidden) {
			t.Fatalf("argv leaked forbidden %q: %s", forbidden, argvText)
		}
	}
	for _, required := range []string{"--prompt-file", filepath.Join(artifactDir, "grok_prompt.md")} {
		if !strings.Contains(argvText, required) {
			t.Fatalf("argv = %q, want %q", argvText, required)
		}
	}
	for _, forbidden := range []string{"--sandbox", "--always-approve"} {
		if strings.Contains(argvText, forbidden) {
			t.Fatalf("argv leaked default sandbox flag %q: %s", forbidden, argvText)
		}
	}
}

func TestLoopEngineGrokResumeDropsStalePreResumeText(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	readyPath := filepath.Join(t.TempDir(), "grok-ready")
	installFakeGrok(t, fmt.Sprintf(`#!/bin/sh
session=""
resume=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--session-id" ]; then shift; session="$1"; fi
  if [ "$1" = "--resume" ]; then shift; resume="$1"; fi
  shift
done
if [ -n "$resume" ]; then
  printf '{"type":"text","data":"resumed final"}\n'
  printf '{"type":"end","sessionId":"%%s"}\n' "$resume"
  exit 0
fi
printf '{"type":"text","data":"stale partial +"}\n'
: > %q
trap 'exit 0' TERM
while :; do /bin/sleep 0.1; done
`, readyPath))

	artifactDir := t.TempDir()
	spec := testGrokDispatchSpec(artifactDir)
	engine := NewLoopEngine(&adapter.GrokAdapter{}, io.Discard, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	type dispatchOutcome struct {
		result *types.DispatchResult
		err    error
	}
	outcomeCh := make(chan dispatchOutcome, 1)
	go func() {
		result, err := engine.Dispatch(ctx, spec)
		outcomeCh <- dispatchOutcome{result: result, err: err}
	}()

	waitForPath(t, readyPath)
	if err := steer.WriteInbox(artifactDir, "continue cleanly"); err != nil {
		t.Fatalf("write inbox: %v", err)
	}

	select {
	case outcome := <-outcomeCh:
		if outcome.err != nil {
			t.Fatalf("Dispatch: %v", outcome.err)
		}
		if outcome.result.Status != types.StatusCompleted {
			t.Fatalf("status = %q, want completed; error = %+v", outcome.result.Status, outcome.result.Error)
		}
		if outcome.result.Response != "resumed final" {
			t.Fatalf("response = %q, want resumed final", outcome.result.Response)
		}
		if strings.Contains(outcome.result.Response, "stale partial") {
			t.Fatalf("response contains stale pre-resume text: %q", outcome.result.Response)
		}
	case <-ctx.Done():
		t.Fatal("dispatch timed out")
	}
}

func TestLoopEngineGrokResumeRequiresFreshTerminalEnd(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	readyPath := filepath.Join(t.TempDir(), "grok-ready")
	installFakeGrok(t, fmt.Sprintf(`#!/bin/sh
session=""
resume=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--session-id" ]; then shift; session="$1"; fi
  if [ "$1" = "--resume" ]; then shift; resume="$1"; fi
  shift
done
if [ -n "$resume" ]; then
  printf '{"type":"text","data":"resumed progress only"}\n'
  exit 0
fi
printf '{"type":"text","data":"first final"}\n'
printf '{"type":"end","sessionId":"%%s"}\n' "$session"
: > %q
trap 'exit 0' TERM
while :; do /bin/sleep 0.1; done
`, readyPath))

	artifactDir := t.TempDir()
	spec := testGrokDispatchSpec(artifactDir)
	engine := NewLoopEngine(&adapter.GrokAdapter{}, io.Discard, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	type dispatchOutcome struct {
		result *types.DispatchResult
		err    error
	}
	outcomeCh := make(chan dispatchOutcome, 1)
	go func() {
		result, err := engine.Dispatch(ctx, spec)
		outcomeCh <- dispatchOutcome{result: result, err: err}
	}()

	waitForPath(t, readyPath)
	if err := steer.WriteInbox(artifactDir, "continue but miss terminal end"); err != nil {
		t.Fatalf("write inbox: %v", err)
	}

	select {
	case outcome := <-outcomeCh:
		if outcome.err != nil {
			t.Fatalf("Dispatch: %v", outcome.err)
		}
		if outcome.result.Status != types.StatusFailed {
			t.Fatalf("status = %q, want failed", outcome.result.Status)
		}
		if outcome.result.Error == nil || outcome.result.Error.Code != "missing_final_response" {
			t.Fatalf("error = %+v, want missing_final_response", outcome.result.Error)
		}
		if strings.Contains(outcome.result.Response, "first final") {
			t.Fatalf("response reused stale first-run final response: %q", outcome.result.Response)
		}
	case <-ctx.Done():
		t.Fatal("dispatch timed out")
	}
}

func TestLoopEngineGrokErrorEventFailsZeroExit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	installFakeGrok(t, `#!/bin/sh
printf '{"type":"text","data":"partial"}\n'
printf '{"type":"error","message":"rate limit 429 Authorization: Bearer secret-token"}\n'
exit 0
`)
	result := runGrokLoopTest(t, t.TempDir())
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "provider_rate_limited" {
		t.Fatalf("error = %+v, want provider_rate_limited", result.Error)
	}
	if strings.Contains(result.Error.Message+result.Error.Hint, "secret-token") {
		t.Fatalf("error leaked provider token: %+v", result.Error)
	}
}

func TestLoopEngineGrokMaxTurnsFailsZeroExit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	installFakeGrok(t, `#!/bin/sh
printf '{"type":"text","data":"partial"}\n'
printf '{"type":"max_turns_reached"}\n'
exit 0
`)
	result := runGrokLoopTest(t, t.TempDir())
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "max_turns_reached" {
		t.Fatalf("error = %+v, want max_turns_reached", result.Error)
	}
}

func TestLoopEngineGrokMalformedAndEmptyOutputFail(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	installFakeGrok(t, "#!/bin/sh\nprintf '{bad json\\n'\n")
	result := runGrokLoopTest(t, t.TempDir())
	if result.Status != types.StatusFailed {
		t.Fatalf("malformed status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "output_parse_error" {
		t.Fatalf("malformed error = %+v, want output_parse_error", result.Error)
	}

	installFakeGrok(t, "#!/bin/sh\nexit 0\n")
	result = runGrokLoopTest(t, t.TempDir())
	if result.Status != types.StatusFailed {
		t.Fatalf("empty status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "harness_empty_output" {
		t.Fatalf("empty error = %+v, want harness_empty_output", result.Error)
	}
}

func TestLoopEngineGrokVerboseDoesNotRawPrintThoughtEvents(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	secret := "PRIVATE_THOUGHT_SHOULD_NOT_LEAK"
	installFakeGrok(t, fmt.Sprintf(`#!/bin/sh
session=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--session-id" ]; then shift; session="$1"; fi
  shift
done
printf '{"type":"thought","data":"%s"}\n'
printf '{"type":"text","data":"public"}\n'
printf '{"type":"end","sessionId":"%%s"}\n' "$session"
`, secret))

	var stream strings.Builder
	engine := NewLoopEngine(&adapter.GrokAdapter{}, &stream, nil)
	engine.SetVerbose(true)
	result, err := engine.Dispatch(context.Background(), testGrokDispatchSpec(t.TempDir()))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed; error = %+v", result.Status, result.Error)
	}
	public := stream.String() + result.Response + result.HandoffSummary
	if strings.Contains(public, secret) {
		t.Fatalf("public surfaces leaked thought text: %q", public)
	}
}

func TestLoopEngineDiscardStaleSignalsFromOldRun(t *testing.T) {
	artifactDir := t.TempDir()
	readyPath := filepath.Join(artifactDir, "ready")
	adapter := newScriptedAdapter(strings.Join([]string{
		fmt.Sprintf("touch %q", readyPath),
		"echo 'SESSION:session-stale'",
		"trap 'echo \"FILE_WRITE:stale.txt\"; echo \"TURN:9,9,9\"; exit 0' TERM",
		"while :; do sleep 0.1; done",
	}, "\n"))
	adapter.resumeScript = func(sessionID, message string) string {
		return strings.Join([]string{
			"echo 'FILE_WRITE:fresh.txt'",
			"echo 'RESPONSE:clean resume'",
			"echo 'TURN:5,4,3'",
		}, "\n")
	}

	result := runDispatchWithInboxMessage(t, adapter, artifactDir, readyPath, "discard stale")

	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed, error = %+v", result.Status, result.Error)
	}
	if result.Response != "clean resume" {
		t.Fatalf("response = %q, want clean resume", result.Response)
	}
	if result.Activity == nil {
		t.Fatal("activity is nil")
	}
	if containsString(result.Activity.FilesChanged, "stale.txt") {
		t.Fatalf("files_changed = %#v, stale.txt should have been discarded", result.Activity.FilesChanged)
	}
	if !containsString(result.Activity.FilesChanged, "fresh.txt") {
		t.Fatalf("files_changed = %#v, want fresh.txt", result.Activity.FilesChanged)
	}
	if result.Metadata == nil || result.Metadata.Tokens == nil {
		t.Fatalf("metadata tokens missing: %+v", result.Metadata)
	}
	if result.Metadata.Tokens.Input != 5 || result.Metadata.Tokens.Output != 4 || result.Metadata.Tokens.Reasoning != 3 {
		t.Fatalf("tokens = %+v, want resumed tokens only", result.Metadata.Tokens)
	}
	if result.Metadata.Turns != 1 {
		t.Fatalf("turns = %d, want 1", result.Metadata.Turns)
	}
}

func TestScanHarnessOutputDeliversInboxSignalWhenChannelWasFull(t *testing.T) {
	artifactDir := t.TempDir()
	if err := steer.CreateInbox(artifactDir); err != nil {
		t.Fatalf("CreateInbox: %v", err)
	}

	adapter := newScriptedAdapter("exit 0")
	engine := NewLoopEngine(adapter, io.Discard, nil)
	signals := make(chan loopSignal, 1)
	reader, writer := io.Pipe()
	defer reader.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		engine.scanHarnessOutput(reader, 7, artifactDir, signals)
	}()

	if _, err := io.WriteString(writer, "SESSION:session-burst\n"); err != nil {
		t.Fatalf("write session line: %v", err)
	}

	select {
	case sig := <-signals:
		if sig.kind != loopSignalEvent || sig.event == nil || sig.event.Kind != types.EventSessionStart || sig.event.SessionID != "session-burst" {
			t.Fatalf("first signal = %+v, want session-start event", sig)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for session signal")
	}

	if err := steer.WriteInbox(artifactDir, "resume during burst"); err != nil {
		t.Fatalf("write inbox: %v", err)
	}
	signals <- loopSignal{kind: loopSignalEvent, runGen: 7}
	if _, err := io.WriteString(writer, "noop\n"); err != nil {
		t.Fatalf("write scanner line: %v", err)
	}

	time.Sleep(20 * time.Millisecond)
	select {
	case sig := <-signals:
		if sig.kind != loopSignalEvent || sig.runGen != 7 {
			t.Fatalf("unexpected buffered signal before inbox delivery: %+v", sig)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting to drain blocking signal")
	}

	select {
	case sig := <-signals:
		if sig.kind != loopSignalInbox || sig.runGen != 7 || sig.message != "resume during burst" {
			t.Fatalf("inbox signal = %+v, want loopSignalInbox/resume during burst", sig)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for inbox signal")
	}

	if steer.HasMessages(artifactDir) {
		t.Fatal("inbox still has messages after delivery")
	}

	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("scanner did not exit")
	}
}

func TestIsIgnorableStreamScanErr(t *testing.T) {
	t.Parallel()

	if !isIgnorableStreamScanErr(os.ErrClosed) {
		t.Fatal("os.ErrClosed should be ignored")
	}
	if !isIgnorableStreamScanErr(fmt.Errorf("read |0: %w", os.ErrClosed)) {
		t.Fatal("wrapped os.ErrClosed should be ignored")
	}
	if isIgnorableStreamScanErr(io.EOF) {
		t.Fatal("io.EOF should not be treated as an ignorable scanner error")
	}
}

func TestLoopEngineResumeStartFailureFailsCleanly(t *testing.T) {
	artifactDir := t.TempDir()
	readyPath := filepath.Join(artifactDir, "ready")
	adapter := newScriptedAdapter(strings.Join([]string{
		fmt.Sprintf("touch %q", readyPath),
		"echo 'SESSION:session-start-fail'",
		"trap 'exit 0' TERM",
		"while :; do sleep 0.1; done",
	}, "\n"))
	adapter.failResumeStart = true

	result := runDispatchWithInboxMessage(t, adapter, artifactDir, readyPath, "resume should fail")

	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "resume_start_failed" {
		t.Fatalf("error = %+v, want resume_start_failed", result.Error)
	}
}

func TestLoopEngineBinaryNotFound(t *testing.T) {
	adapter := newScriptedAdapter("exit 0")
	adapter.baseBinary = "nonexistent-binary-that-does-not-exist"
	engine := NewLoopEngine(adapter, io.Discard, nil)

	spec := testDispatchSpec(t.TempDir())
	result, err := engine.Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "binary_not_found" {
		t.Fatalf("error = %+v, want binary_not_found", result.Error)
	}
}

func TestLoopEnginePlainStdoutPreservesMultilineRawOutput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	artifactDir := t.TempDir()
	want := "first line\nsecond line\n\nthird line\n"
	adapter := newScriptedAdapter("printf 'first line\\nsecond line\\n\\nthird line\\n'")
	adapter.supportsResume = false
	adapter.runtimePolicy = &types.AdapterRuntimePolicy{
		StdinMode:               types.AdapterStdinEOF,
		OutputMode:              types.AdapterOutputPlainStdout,
		RequireNonEmptyResponse: true,
	}

	spec := testDispatchSpec(artifactDir)
	spec.Engine = "agy"

	engine := NewLoopEngine(adapter, io.Discard, nil)
	result, err := engine.Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed; error = %+v", result.Status, result.Error)
	}
	if result.Response != want {
		t.Fatalf("response = %q, want %q", result.Response, want)
	}
}

func TestLoopEnginePlainStdoutDiscoversSessionIDForTerminalStatus(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	artifactDir := t.TempDir()
	adapter := newScriptedAdapter("printf 'done\\n'")
	adapter.supportsResume = true
	adapter.discoveredSessionID = "550e8400-e29b-41d4-a716-446655440000"
	adapter.runtimePolicy = &types.AdapterRuntimePolicy{
		StdinMode:               types.AdapterStdinEOF,
		OutputMode:              types.AdapterOutputPlainStdout,
		RequireNonEmptyResponse: true,
	}

	spec := testDispatchSpec(artifactDir)
	spec.Engine = "agy"

	engine := NewLoopEngine(adapter, io.Discard, nil)
	result, err := engine.Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed; error = %+v", result.Status, result.Error)
	}
	if result.Metadata == nil || result.Metadata.SessionID != "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("result metadata = %+v, want discovered session_id", result.Metadata)
	}
	status, err := dispatch.ReadStatusJSON(artifactDir)
	if err != nil {
		t.Fatalf("ReadStatusJSON: %v", err)
	}
	if status.SessionID != "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("status session_id = %q, want discovered session_id", status.SessionID)
	}
	record, err := dispatch.FindDispatchRecordByRef(spec.DispatchID)
	if err != nil {
		t.Fatalf("FindRecord: %v", err)
	}
	if record == nil || record.SessionID != "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("record = %+v, want discovered session_id", record)
	}
}

func TestLoopEnginePlainStdoutDiscoversSessionIDForResume(t *testing.T) {
	artifactDir := t.TempDir()
	readyPath := filepath.Join(artifactDir, "ready")
	adapter := newScriptedAdapter(strings.Join([]string{
		fmt.Sprintf("touch %q", readyPath),
		"trap 'exit 0' TERM",
		"while :; do sleep 0.1; done",
	}, "\n"))
	adapter.discoveredSessionID = "550e8400-e29b-41d4-a716-446655440000"
	adapter.runtimePolicy = &types.AdapterRuntimePolicy{
		StdinMode:               types.AdapterStdinEOF,
		OutputMode:              types.AdapterOutputPlainStdout,
		RequireNonEmptyResponse: true,
	}
	adapter.resumeScript = func(sessionID, message string) string {
		return "printf 'resumed plain stdout\\n'"
	}

	spec := testDispatchSpec(artifactDir)
	spec.Engine = "agy"
	result := runDispatchWithInboxMessageAndSpec(t, adapter, spec, readyPath, "resume plain stdout")

	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed; error = %+v", result.Status, result.Error)
	}
	if result.Response != "resumed plain stdout\n" {
		t.Fatalf("response = %q, want resumed plain stdout", result.Response)
	}
	calls := adapter.Calls()
	if len(calls) != 1 {
		t.Fatalf("resume calls = %d, want 1", len(calls))
	}
	if calls[0].sessionID != "550e8400-e29b-41d4-a716-446655440000" || calls[0].message != "resume plain stdout" {
		t.Fatalf("resume call = %+v, want discovered session/message", calls[0])
	}
}

func TestLoopEnginePlainStdoutEmptyCleanExitFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	artifactDir := t.TempDir()
	adapter := newScriptedAdapter("exit 0")
	adapter.supportsResume = false
	adapter.runtimePolicy = &types.AdapterRuntimePolicy{
		StdinMode:               types.AdapterStdinEOF,
		OutputMode:              types.AdapterOutputPlainStdout,
		RequireNonEmptyResponse: true,
	}

	spec := testDispatchSpec(artifactDir)
	spec.Engine = "agy"

	engine := NewLoopEngine(adapter, io.Discard, nil)
	result, err := engine.Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "harness_empty_output" {
		t.Fatalf("error = %+v, want harness_empty_output", result.Error)
	}

	record, err := dispatch.FindDispatchRecordByRef(spec.DispatchID)
	if err != nil {
		t.Fatalf("FindRecord: %v", err)
	}
	if record == nil {
		t.Fatal("FindRecord = nil, want record")
	}
	if record.Status != "failed" {
		t.Fatalf("persisted status = %q, want failed", record.Status)
	}
}

func TestLoopEnginePlainStdoutDiagnosticOverridesEmptyOutput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	artifactDir := t.TempDir()
	adapter := newDiagnosticScriptedAdapter("exit 0", &types.AdapterFailureDiagnosis{Code: "provider_rate_limited"})
	adapter.supportsResume = false
	adapter.runtimePolicy = &types.AdapterRuntimePolicy{
		StdinMode:               types.AdapterStdinEOF,
		OutputMode:              types.AdapterOutputPlainStdout,
		RequireNonEmptyResponse: true,
		FailureContextMode:      types.AdapterFailureContextPrivateDiagnostics,
	}

	spec := testDispatchSpec(artifactDir)
	spec.Engine = "agy"

	engine := NewLoopEngine(adapter, io.Discard, nil)
	result, err := engine.Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "provider_rate_limited" {
		t.Fatalf("error = %+v, want provider_rate_limited", result.Error)
	}
	if !result.Error.Retryable {
		t.Fatalf("retryable = false, want true")
	}
	calls := adapter.DiagnosticCalls()
	if len(calls) != 1 {
		t.Fatalf("diagnostic calls = %d, want 1", len(calls))
	}
	if !calls[0].EmptyRequiredResponse || calls[0].ProcessFailed {
		t.Fatalf("diagnostic ctx = %+v, want empty required response without process failure", calls[0])
	}
}

func TestLoopEngineAgyAdapterClassifiesPrivateTranscript429(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	binDir := t.TempDir()
	agyPath := filepath.Join(binDir, "agy")
	fakeAgy := `#!/bin/sh
log_file=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--log-file" ]; then
    shift
    log_file="$1"
  fi
  shift
done
if [ -n "$log_file" ]; then
  mkdir -p "$(dirname "$log_file")"
  printf '%s\n' "Created conversation 550e8400-e29b-41d4-a716-446655440000" > "$log_file"
fi
exit 0
`
	if err := os.WriteFile(agyPath, []byte(fakeAgy), 0o755); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	conversationID := "550e8400-e29b-41d4-a716-446655440000"
	transcriptPath := filepath.Join(home, ".gemini", "antigravity-cli", "brain", conversationID, ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcriptPath), 0o755); err != nil {
		t.Fatalf("mkdir private transcript dir: %v", err)
	}
	privateText := "private prompt should not escape"
	transcript := strings.Join([]string{
		`{"source":"USER","type":"TEXT","text":"` + privateText + `"}`,
		`{"source":"SYSTEM","type":"ERROR_MESSAGE","error_code":429,"error":"` + privateText + `"}`,
	}, "\n")
	if err := os.WriteFile(transcriptPath, []byte(transcript), 0o644); err != nil {
		t.Fatalf("write private transcript: %v", err)
	}

	artifactDir := t.TempDir()
	spec := testDispatchSpec(artifactDir)
	spec.Engine = "agy"
	spec.Prompt = "trigger provider limit"

	engine := NewLoopEngine(&adapter.AgyAdapter{}, io.Discard, nil)
	result, err := engine.Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil || result.Error.Code != "provider_rate_limited" {
		t.Fatalf("error = %+v, want provider_rate_limited", result.Error)
	}
	if !result.Error.Retryable {
		t.Fatal("retryable = false, want true")
	}
	public := result.Error.Code + result.Error.Message + result.Error.Hint + result.Error.Example + result.Response
	for _, forbidden := range []string{privateText, conversationID, transcriptPath, "transcript_full.jsonl"} {
		if strings.Contains(public, forbidden) {
			t.Fatalf("public result leaked private diagnostic content %q in %+v", forbidden, result.Error)
		}
	}
}

func TestLoopEngineDiagnosticOverridesProcessFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	artifactDir := t.TempDir()
	adapter := newDiagnosticScriptedAdapter("printf 'partial work\\n'; exit 7", &types.AdapterFailureDiagnosis{Code: "provider_rate_limited"})
	adapter.supportsResume = false
	adapter.runtimePolicy = &types.AdapterRuntimePolicy{
		StdinMode:          types.AdapterStdinEOF,
		OutputMode:         types.AdapterOutputPlainStdout,
		FailureContextMode: types.AdapterFailureContextPrivateDiagnostics,
	}

	spec := testDispatchSpec(artifactDir)
	spec.Engine = "agy"

	engine := NewLoopEngine(adapter, io.Discard, nil)
	result, err := engine.Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Response != "partial work\n" {
		t.Fatalf("response = %q, want preserved partial stdout", result.Response)
	}
	if result.Error == nil || result.Error.Code != "provider_rate_limited" {
		t.Fatalf("error = %+v, want provider_rate_limited", result.Error)
	}
	calls := adapter.DiagnosticCalls()
	if len(calls) != 1 {
		t.Fatalf("diagnostic calls = %d, want 1", len(calls))
	}
	if !calls[0].ProcessFailed || calls[0].ExitCode != 7 {
		t.Fatalf("diagnostic ctx = %+v, want process failure exit 7", calls[0])
	}
}

func TestLoopEnginePrivateDiagnosticsSuppressesStderrInFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	artifactDir := t.TempDir()
	adapter := newScriptedAdapter("echo 'provider secret detail' >&2; exit 7")
	adapter.supportsResume = false
	adapter.runtimePolicy = &types.AdapterRuntimePolicy{
		StdinMode:          types.AdapterStdinEOF,
		OutputMode:         types.AdapterOutputPlainStdout,
		FailureContextMode: types.AdapterFailureContextPrivateDiagnostics,
	}

	spec := testDispatchSpec(artifactDir)
	spec.Engine = "agy"

	engine := NewLoopEngine(adapter, io.Discard, nil)
	result, err := engine.Dispatch(context.Background(), spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error == nil {
		t.Fatal("error = nil, want process failure")
	}
	if strings.Contains(result.Error.Message, "provider secret detail") || strings.Contains(result.Error.Hint, "provider secret detail") {
		t.Fatalf("error leaks stderr despite private diagnostics: %+v", result.Error)
	}
	if !strings.Contains(result.Error.Message, "Exit code 7") {
		t.Fatalf("error.message = %q, want exit code without stderr tail", result.Error.Message)
	}
}

func TestLoopEngineStdinEOFPolicyDoesNotHangStdinDrain(t *testing.T) {
	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		"cat >/dev/null",
		"printf 'READY\\n'",
	}, "\n"))
	adapter.supportsResume = false
	adapter.runtimePolicy = &types.AdapterRuntimePolicy{
		StdinMode:               types.AdapterStdinEOF,
		OutputMode:              types.AdapterOutputPlainStdout,
		RequireNonEmptyResponse: true,
	}

	spec := testDispatchSpec(artifactDir)
	spec.Engine = "agy"

	engine := NewLoopEngine(adapter, io.Discard, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	result, err := engine.Dispatch(ctx, spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed; error = %+v", result.Status, result.Error)
	}
	if result.Response != "READY\n" {
		t.Fatalf("response = %q, want READY with newline", result.Response)
	}
}

func TestLoopEngineDoesNotCreateFIFOWithoutWritableStdin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("FIFO steering is Unix-only")
	}

	artifactDir := t.TempDir()
	readyPath := filepath.Join(artifactDir, "ready")
	adapter := newScriptedAdapter(strings.Join([]string{
		fmt.Sprintf("touch %q", readyPath),
		"sleep 0.5",
		"printf 'done\\n'",
	}, "\n"))
	adapter.supportsResume = false
	adapter.runtimePolicy = &types.AdapterRuntimePolicy{
		StdinMode:               types.AdapterStdinEOF,
		OutputMode:              types.AdapterOutputPlainStdout,
		RequireNonEmptyResponse: true,
	}

	spec := testDispatchSpec(artifactDir)
	spec.Engine = "agy"

	engine := NewLoopEngine(adapter, io.Discard, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	type dispatchOutcome struct {
		result *types.DispatchResult
		err    error
	}
	outcomeCh := make(chan dispatchOutcome, 1)
	go func() {
		result, err := engine.Dispatch(ctx, spec)
		outcomeCh <- dispatchOutcome{result: result, err: err}
	}()

	waitForPath(t, readyPath)
	if _, statErr := os.Stat(steer.Path(artifactDir)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("stdin.pipe stat error = %v, want not exists while process is running", statErr)
	}

	select {
	case outcome := <-outcomeCh:
		if outcome.err != nil {
			t.Fatalf("Dispatch: %v", outcome.err)
		}
		if outcome.result.Status != types.StatusCompleted {
			t.Fatalf("status = %q, want completed; error = %+v", outcome.result.Status, outcome.result.Error)
		}
	case <-ctx.Done():
		t.Fatal("dispatch timed out")
	}
}

func TestLoopEngineSoftTimeoutSkipsWrapupWhenPolicyUnsupported(t *testing.T) {
	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		"trap 'exit 0' TERM",
		"sleep 10",
	}, "\n"))
	adapter.supportsResume = false
	adapter.runtimePolicy = &types.AdapterRuntimePolicy{
		StdinMode:             types.AdapterStdinEOF,
		OutputMode:            types.AdapterOutputPlainStdout,
		SoftTimeoutWrapupMode: types.AdapterSoftTimeoutNoWrapup,
	}

	spec := testDispatchSpec(artifactDir)
	spec.Engine = "agy"
	spec.TimeoutSec = 1
	spec.GraceSec = 1

	engine := NewLoopEngine(adapter, io.Discard, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result, err := engine.Dispatch(ctx, spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusTimedOut {
		t.Fatalf("status = %q, want timed_out; error = %+v", result.Status, result.Error)
	}

	inboxPath := filepath.Join(artifactDir, "inbox.md")
	data, err := os.ReadFile(inboxPath)
	if err != nil {
		t.Fatalf("read inbox: %v", err)
	}
	if strings.Contains(string(data), "Soft timeout reached") {
		t.Fatalf("inbox contains wrapup prompt despite unsupported policy: %q", string(data))
	}
}

func TestLoopEngineConvergenceCheckpointDeliveredExactlyOnceAcrossResume(t *testing.T) {
	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		"echo 'SESSION:checkpoint-session'",
		"trap 'exit 0' TERM",
		"while :; do sleep 0.1; done",
	}, "\n"))
	adapter.resumeScript = func(sessionID, message string) string {
		return strings.Join([]string{
			"echo 'SESSION:checkpoint-resumed'",
			"sleep 2",
			"echo 'RESPONSE:checkpoint complete'",
		}, "\n")
	}

	spec := testDispatchSpec(artifactDir)
	spec.TimeoutSec = 5
	spec.ConvergenceCheckpointSec = 1

	engine := NewLoopEngine(adapter, io.Discard, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	result, err := engine.Dispatch(ctx, spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted || result.Response != "checkpoint complete" {
		t.Fatalf("result = status:%q response:%q error:%+v, want completed checkpoint response", result.Status, result.Response, result.Error)
	}

	calls := adapter.Calls()
	if len(calls) != 1 {
		t.Fatalf("resume calls = %d, want exactly 1", len(calls))
	}
	if calls[0].message != convergenceCheckpointMessage {
		t.Fatalf("checkpoint message = %q, want exact required message %q", calls[0].message, convergenceCheckpointMessage)
	}

	events := readConvergenceCheckpointEvents(t, artifactDir)
	if len(events) != 2 {
		t.Fatalf("convergence events = %+v, want queued and delivered exactly once", events)
	}
	if events[0].Status != "queued" || events[1].Status != "delivered" {
		t.Fatalf("convergence statuses = %q, %q; want queued, delivered", events[0].Status, events[1].Status)
	}
}

func TestLoopEngineConvergenceCheckpointDoesNotResetAbsoluteTimeout(t *testing.T) {
	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		"echo 'SESSION:absolute-timeout-session'",
		"trap 'exit 0' TERM",
		"while :; do sleep 0.1; done",
	}, "\n"))
	adapter.resumeScript = func(sessionID, message string) string {
		return strings.Join([]string{
			"echo 'SESSION:absolute-timeout-resumed'",
			"trap 'exit 0' TERM",
			"while :; do sleep 0.1; done",
		}, "\n")
	}

	spec := testDispatchSpec(artifactDir)
	spec.TimeoutSec = 2
	spec.GraceSec = 1
	spec.ConvergenceCheckpointSec = 1

	engine := NewLoopEngine(adapter, io.Discard, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	started := time.Now()
	result, err := engine.Dispatch(ctx, spec)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusTimedOut {
		t.Fatalf("status = %q, want timed_out; error = %+v", result.Status, result.Error)
	}
	if elapsed >= 3900*time.Millisecond {
		t.Fatalf("elapsed = %s, want absolute checkpoint+timeout schedule under 3.9s", elapsed)
	}

	calls := adapter.Calls()
	if len(calls) == 0 || calls[0].message != convergenceCheckpointMessage {
		t.Fatalf("resume calls = %+v, want first call to carry exact convergence checkpoint", calls)
	}
	events := readConvergenceCheckpointEvents(t, artifactDir)
	delivered := 0
	for _, evt := range events {
		if evt.Status == "delivered" {
			delivered++
		}
	}
	if delivered != 1 {
		t.Fatalf("convergence events = %+v, want exactly one delivered event", events)
	}
}

func TestLoopEngineConvergenceCheckpointUnsupportedDoesNotResumeOrFailDispatch(t *testing.T) {
	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		"echo 'SESSION:checkpoint-unsupported'",
		"sleep 2",
		"echo 'RESPONSE:completed without checkpoint delivery'",
	}, "\n"))
	adapter.runtimePolicy = &types.AdapterRuntimePolicy{
		SoftTimeoutWrapupMode: types.AdapterSoftTimeoutNoWrapup,
	}

	spec := testDispatchSpec(artifactDir)
	spec.TimeoutSec = 4
	spec.ConvergenceCheckpointSec = 1

	engine := NewLoopEngine(adapter, io.Discard, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	result, err := engine.Dispatch(ctx, spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted || result.Response != "completed without checkpoint delivery" {
		t.Fatalf("result = status:%q response:%q error:%+v, want normal completion", result.Status, result.Response, result.Error)
	}
	if calls := adapter.Calls(); len(calls) != 0 {
		t.Fatalf("resume calls = %+v, want none for unsupported wrap-up policy", calls)
	}
	events := readConvergenceCheckpointEvents(t, artifactDir)
	if len(events) != 1 || events[0].Status != "unsupported" || !strings.Contains(events[0].Message, "no message was delivered") {
		t.Fatalf("convergence events = %+v, want one truthful unsupported event", events)
	}
}

func TestLoopEngineConvergenceResumeStartFailureIsRuntimeFailure(t *testing.T) {
	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		"echo 'SESSION:checkpoint-start-failure'",
		"trap 'exit 0' TERM",
		"while :; do sleep 0.1; done",
	}, "\n"))
	adapter.failResumeStart = true

	spec := testDispatchSpec(artifactDir)
	spec.TimeoutSec = 4
	spec.ConvergenceCheckpointSec = 1

	engine := NewLoopEngine(adapter, io.Discard, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	result, err := engine.Dispatch(ctx, spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed || result.Error == nil || result.Error.Code != "resume_start_failed" {
		t.Fatalf("result = status:%q error:%+v, want runtime resume_start_failed", result.Status, result.Error)
	}
	events := readConvergenceCheckpointEvents(t, artifactDir)
	if len(events) != 2 || events[0].Status != "queued" || events[1].Status != "failure" {
		t.Fatalf("convergence events = %+v, want queued then failure", events)
	}
}

func TestLoopEngineConvergenceCheckpointReportsUndeliveredFailureWithoutTerminalizing(t *testing.T) {
	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		"sleep 2",
		"echo 'RESPONSE:completed before resumable session'",
	}, "\n"))

	spec := testDispatchSpec(artifactDir)
	spec.TimeoutSec = 4
	spec.ConvergenceCheckpointSec = 1

	engine := NewLoopEngine(adapter, io.Discard, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	result, err := engine.Dispatch(ctx, spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted || result.Response != "completed before resumable session" {
		t.Fatalf("result = status:%q response:%q error:%+v, want normal completion", result.Status, result.Response, result.Error)
	}
	if calls := adapter.Calls(); len(calls) != 0 {
		t.Fatalf("resume calls = %+v, want none without a session", calls)
	}
	events := readConvergenceCheckpointEvents(t, artifactDir)
	if len(events) != 2 || events[0].Status != "queued" || events[1].Status != "failure" {
		t.Fatalf("convergence events = %+v, want queued then failure", events)
	}
}

func readConvergenceCheckpointEvents(t *testing.T, artifactDir string) []event.Event {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(artifactDir, "events.jsonl"))
	if err != nil {
		t.Fatalf("read events.jsonl: %v", err)
	}
	var events []event.Event
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var evt event.Event
		if err := json.Unmarshal([]byte(line), &evt); err != nil {
			t.Fatalf("unmarshal event %q: %v", line, err)
		}
		if evt.Type == "convergence_checkpoint" {
			events = append(events, evt)
		}
	}
	return events
}

func runDispatchWithInboxMessage(t *testing.T, adapter *scriptedAdapter, artifactDir, readyPath, message string) *types.DispatchResult {
	t.Helper()
	return runDispatchWithInboxMessageAndSpec(t, adapter, testDispatchSpec(artifactDir), readyPath, message)
}

func runDispatchWithInboxMessageAndSpec(t *testing.T, adapter *scriptedAdapter, spec *types.DispatchSpec, readyPath, message string) *types.DispatchResult {
	t.Helper()
	engine := NewLoopEngine(adapter, io.Discard, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	type dispatchOutcome struct {
		result *types.DispatchResult
		err    error
	}
	outcomeCh := make(chan dispatchOutcome, 1)
	go func() {
		result, err := engine.Dispatch(ctx, spec)
		outcomeCh <- dispatchOutcome{result: result, err: err}
	}()

	artifactDir := spec.ArtifactDir
	waitForPath(t, readyPath)
	if err := steer.WriteInbox(artifactDir, message); err != nil {
		t.Fatalf("write inbox: %v", err)
	}

	select {
	case outcome := <-outcomeCh:
		if outcome.err != nil {
			t.Fatalf("Dispatch: %v", outcome.err)
		}
		return outcome.result
	case <-ctx.Done():
		t.Fatal("dispatch timed out")
		return nil
	}
}

func testDispatchSpec(artifactDir string) *types.DispatchSpec {
	return &types.DispatchSpec{
		DispatchID:  "01TEST",
		Engine:      "codex",
		Model:       "gpt-5.4",
		Prompt:      "ignored by scripted adapter",
		Cwd:         "/tmp",
		ArtifactDir: artifactDir,
		GraceSec:    1,
	}
}

func TestMarkDispatchFinalizingAfterSteerDrain(t *testing.T) {
	t.Run("control abort wins before finalizing", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		artifactDir := t.TempDir()
		spec := testDispatchSpec(artifactDir)
		spec.DispatchID = "01FINALIZINGCONTROL"
		if err := dispatch.WritePersistentMeta(spec, types.DispatchAnnotations{}); err != nil {
			t.Fatalf("WritePersistentMeta: %v", err)
		}
		if err := os.WriteFile(filepath.Join(artifactDir, "control.json"), []byte(`{"abort":true}`), 0o600); err != nil {
			t.Fatalf("write control file: %v", err)
		}

		marked, abortPending, err := markDispatchFinalizingAfterSteerDrain(
			spec.DispatchID,
			nil,
			func() bool { return false },
			func() bool {
				cf := readControlFile(artifactDir)
				return cf != nil && cf.Abort
			},
		)
		if err != nil {
			t.Fatalf("markDispatchFinalizingAfterSteerDrain: %v", err)
		}
		if !marked || !abortPending {
			t.Fatalf("marked=%t abortPending=%t, want true/true", marked, abortPending)
		}
		if finalizing, err := dispatch.ReadDispatchFinalizing(spec.DispatchID); err != nil || finalizing.Status != "finalizing" {
			t.Fatalf("ReadDispatchFinalizing = %#v, %v; want finalizing", finalizing, err)
		}
	})

	t.Run("inbox message wins before finalizing", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		spec := testDispatchSpec(t.TempDir())
		spec.DispatchID = "01FINALIZINGINBOX"
		if err := dispatch.WritePersistentMeta(spec, types.DispatchAnnotations{}); err != nil {
			t.Fatalf("WritePersistentMeta: %v", err)
		}

		pending := false
		marked, abortPending, err := markDispatchFinalizingAfterSteerDrain(
			spec.DispatchID,
			func() { pending = true },
			func() bool { return pending },
			func() bool { return false },
		)
		if err != nil {
			t.Fatalf("markDispatchFinalizingAfterSteerDrain: %v", err)
		}
		if marked || abortPending {
			t.Fatalf("marked=%t abortPending=%t, want false/false", marked, abortPending)
		}
		if _, err := dispatch.ReadDispatchFinalizing(spec.DispatchID); !os.IsNotExist(err) {
			t.Fatalf("finalizing marker exists while inbox is pending; err=%v", err)
		}
	})
}

func testGrokDispatchSpec(artifactDir string) *types.DispatchSpec {
	spec := testDispatchSpec(artifactDir)
	spec.DispatchID = "01GROKTEST"
	spec.Engine = "grok"
	spec.Model = "grok-4.5"
	spec.Prompt = "hello grok"
	spec.EngineOpts = map[string]any{}
	return spec
}

func installFakeGrok(t *testing.T, script string) {
	t.Helper()
	binDir := t.TempDir()
	path := filepath.Join(binDir, "grok")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake grok: %v", err)
	}
	t.Setenv("PATH", binDir)
}

func runGrokLoopTest(t *testing.T, artifactDir string) *types.DispatchResult {
	t.Helper()
	result, err := NewLoopEngine(&adapter.GrokAdapter{}, io.Discard, nil).Dispatch(context.Background(), testGrokDispatchSpec(artifactDir))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	return result
}

func testMetadata() *types.DispatchMetadata {
	return &types.DispatchMetadata{
		Engine: "codex",
		Model:  "gpt-5.4",
		Tokens: &types.TokenUsage{},
	}
}

func newTestEmitter(t *testing.T, spec *types.DispatchSpec, stream *strings.Builder) *event.Emitter {
	t.Helper()
	if err := dispatch.WritePersistentMeta(spec, types.DispatchAnnotations{}); err != nil {
		t.Fatalf("WritePersistentMeta: %v", err)
	}
	if err := dispatch.WriteDispatchRef(spec.ArtifactDir, spec.DispatchID); err != nil {
		t.Fatalf("WriteDispatchRef: %v", err)
	}
	emitter, err := event.NewEmitter(spec.DispatchID, stream, filepath.Join(spec.ArtifactDir, "events.jsonl"))
	if err != nil {
		t.Fatalf("NewEmitter: %v", err)
	}
	emitter.SetStreamMode(event.StreamSilent)
	return emitter
}

func waitForPath(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("path did not appear: %s", path)
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func TestFinalizeCompletedStoresFullResponse(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	artifactDir := t.TempDir()
	spec := testDispatchSpec(artifactDir)
	response := strings.Repeat("A", 50000)

	var stream strings.Builder
	emitter := newTestEmitter(t, spec, &stream)
	defer func() { _ = emitter.Close() }()

	result := finalizeCompleted(spec, types.DispatchAnnotations{}, emitter, response, emptyActivity(), testMetadata(), 25)

	if result.Response != response {
		t.Fatalf("response len = %d, want %d", len(result.Response), len(response))
	}
	storedResponse, err := dispatch.ReadResult(spec.DispatchID)
	if err != nil {
		t.Fatalf("ReadResult: %v", err)
	}
	if storedResponse != response {
		t.Fatalf("stored response len = %d, want %d", len(storedResponse), len(response))
	}
}

func TestFinalizeTimedOutStoresFullResponse(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	artifactDir := t.TempDir()
	spec := testDispatchSpec(artifactDir)
	spec.TimeoutSec = 1
	response := strings.Repeat("B", 50000)

	var stream strings.Builder
	emitter := newTestEmitter(t, spec, &stream)
	defer func() { _ = emitter.Close() }()

	result := finalizeTimedOut(spec, types.DispatchAnnotations{}, emitter, response, emptyActivity(), testMetadata(), 25)

	if result.Status != types.StatusTimedOut {
		t.Fatalf("status = %q, want timed_out", result.Status)
	}
	if result.Response != response {
		t.Fatalf("response len = %d, want %d", len(result.Response), len(response))
	}
	storedResponse, err := dispatch.ReadResult(spec.DispatchID)
	if err != nil {
		t.Fatalf("ReadResult: %v", err)
	}
	if storedResponse != response {
		t.Fatalf("stored response len = %d, want %d", len(storedResponse), len(response))
	}
}

func TestFinalizeFailedStoresFullResponse(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	artifactDir := t.TempDir()
	spec := testDispatchSpec(artifactDir)
	response := "你好" + strings.Repeat("C", 50000)

	var stream strings.Builder
	emitter := newTestEmitter(t, spec, &stream)
	defer func() { _ = emitter.Close() }()

	result := finalizeFailed(spec, types.DispatchAnnotations{}, emitter, response, emptyActivity(), testMetadata(), 25, dispatch.NewDispatchError("internal_error", "", ""))

	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Response != response {
		t.Fatalf("response len = %d, want %d", len(result.Response), len(response))
	}
	storedResponse, err := dispatch.ReadResult(spec.DispatchID)
	if err != nil {
		t.Fatalf("ReadResult: %v", err)
	}
	if storedResponse != response {
		t.Fatalf("stored response len = %d, want %d", len(storedResponse), len(response))
	}
}

func TestSoftSteerFIFOInjectsWithoutResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("FIFO steering is Unix-only")
	}

	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		"echo 'SESSION:fifo-live'",
		"read -t 10 line",
		"case \"$line\" in",
		"  *'Note from coordinator: FIFO nudge message'*) echo 'RESPONSE:fifo-live-ok' ;;",
		"  *) echo \"RESPONSE:unexpected:$line\" ;;",
		"esac",
		"echo 'TURN:1,1,0'",
	}, "\n"))

	// Use a non-codex engine: codex ≥0.121 disables the FIFO→stdin bridge
	// (see loop.go startRun) so this mechanism is only exercised for other
	// engines today. The scripted adapter models a generic engine that
	// reads from stdin.
	spec := testDispatchSpec(artifactDir)
	spec.Engine = "claude"
	var eventBuf strings.Builder
	engine := NewLoopEngine(adapter, &eventBuf, nil)
	engine.SetStreamMode(event.StreamNormal)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	type dispatchOutcome struct {
		result *types.DispatchResult
		err    error
	}
	outcomeCh := make(chan dispatchOutcome, 1)
	go func() {
		result, err := engine.Dispatch(ctx, spec)
		outcomeCh <- dispatchOutcome{result: result, err: err}
	}()

	waitForPath(t, steer.Path(artifactDir))
	writeSoftSteerFIFO(t, artifactDir, "nudge", "FIFO nudge message")

	select {
	case outcome := <-outcomeCh:
		if outcome.err != nil {
			t.Fatalf("Dispatch: %v", outcome.err)
		}
		if outcome.result.Status != types.StatusCompleted {
			t.Fatalf("status = %q, want completed; error = %+v", outcome.result.Status, outcome.result.Error)
		}
		if outcome.result.Response != "fifo-live-ok" {
			t.Fatalf("response = %q, want fifo-live-ok", outcome.result.Response)
		}
	case <-ctx.Done():
		t.Fatal("dispatch timed out")
	}

	if got := len(adapter.Calls()); got != 0 {
		t.Fatalf("resume calls = %d, want 0", got)
	}
	if !strings.Contains(eventBuf.String(), "coordinator_inject") {
		t.Fatalf("event stream missing coordinator_inject; got:\n%s", eventBuf.String())
	}
}

func TestSoftSteerFIFODeferredUntilToolEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("FIFO steering is Unix-only")
	}

	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		"echo 'SESSION:fifo-deferred'",
		"echo 'TOOL_START:long running tool'",
		"sleep 1",
		"echo 'TOOL_END:command_execution'",
		"read -t 10 line",
		"case \"$line\" in",
		"  *'Note from coordinator: deferred message'*) echo 'RESPONSE:deferred-ok' ;;",
		"  *) echo \"RESPONSE:unexpected:$line\" ;;",
		"esac",
		"echo 'TURN:1,1,0'",
	}, "\n"))

	// See TestSoftSteerFIFOInjectsWithoutResume for why we use a non-codex engine here.
	spec := testDispatchSpec(artifactDir)
	spec.Engine = "claude"
	var eventBuf strings.Builder
	engine := NewLoopEngine(adapter, &eventBuf, nil)
	engine.SetStreamMode(event.StreamNormal)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	type dispatchOutcome struct {
		result *types.DispatchResult
		err    error
	}
	outcomeCh := make(chan dispatchOutcome, 1)
	go func() {
		result, err := engine.Dispatch(ctx, spec)
		outcomeCh <- dispatchOutcome{result: result, err: err}
	}()

	waitForPath(t, steer.Path(artifactDir))
	time.Sleep(150 * time.Millisecond)
	writeSoftSteerFIFO(t, artifactDir, "nudge", "deferred message")

	select {
	case outcome := <-outcomeCh:
		if outcome.err != nil {
			t.Fatalf("Dispatch: %v", outcome.err)
		}
		if outcome.result.Status != types.StatusCompleted {
			t.Fatalf("status = %q, want completed; error = %+v", outcome.result.Status, outcome.result.Error)
		}
		if outcome.result.Response != "deferred-ok" {
			t.Fatalf("response = %q, want deferred-ok", outcome.result.Response)
		}
	case <-ctx.Done():
		t.Fatal("dispatch timed out")
	}

	if got := len(adapter.Calls()); got != 0 {
		t.Fatalf("resume calls = %d, want 0", got)
	}
	events := eventBuf.String()
	if !strings.Contains(events, "steer_deferred") {
		t.Fatalf("event stream missing steer_deferred; got:\n%s", events)
	}
	if !strings.Contains(events, "tool_active: deferring stdin steer") {
		t.Fatalf("event stream missing deferred stdin steer message; got:\n%s", events)
	}
}

func TestSoftSteerFIFOCleanupRemovesPipe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("FIFO steering is Unix-only")
	}

	artifactDir := t.TempDir()
	adapter := newScriptedAdapter(strings.Join([]string{
		"echo 'SESSION:fifo-cleanup'",
		"echo 'RESPONSE:done'",
		"echo 'TURN:1,1,0'",
	}, "\n"))

	engine := NewLoopEngine(adapter, io.Discard, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	result, err := engine.Dispatch(ctx, testDispatchSpec(artifactDir))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed; error = %+v", result.Status, result.Error)
	}

	if _, err := os.Stat(steer.Path(artifactDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stdin.pipe stat error = %v, want not exists", err)
	}
}

func TestScanHarnessOutputBufferOverflow(t *testing.T) {
	sa := newScriptedAdapter("exit 0")
	eng := NewLoopEngine(sa, io.Discard, nil)

	// Use a small buffer to trigger ErrTooLong without allocating megabytes.
	// We override the scanner inside scanHarnessOutput by feeding a line longer
	// than the 4MB limit through a pipe. Instead, we test the exported behaviour
	// by writing an oversized line to a pipe and calling scanHarnessOutput.
	pr, pw := io.Pipe()
	signals := make(chan loopSignal, 16)
	artifactDir := t.TempDir()

	go func() {
		// Write a single line that exceeds 4MB (the new buffer max).
		oversized := strings.Repeat("x", 4*1024*1024+1)
		_, _ = pw.Write([]byte(oversized + "\n"))
		pw.Close()
	}()

	eng.scanHarnessOutput(pr, 1, artifactDir, signals)

	// Drain signals and look for the ErrTooLong scan error.
	found := false
	for {
		select {
		case sig := <-signals:
			if sig.kind == loopSignalScanError && strings.Contains(sig.err.Error(), "buffer limit") {
				found = true
			}
		default:
			goto done
		}
	}
done:
	if !found {
		t.Error("expected a loopSignalScanError mentioning buffer limit for oversized output line")
	}
}

func TestFM7ProcessExitRaceFinalResponseCaptured(t *testing.T) {
	// FM-7: When the harness process exits immediately after emitting the final
	// RESPONSE line, the scanner goroutine may not have pushed the signal to the
	// channel before drainCurrentSignals runs on the procDone path. The fix adds
	// a second drain after <-streamDone.  This test verifies the response is
	// captured even when it races with process exit.
	//
	// Strategy: the script sleeps briefly so procDone fires before the scanner
	// goroutine finishes pushing the RESPONSE signal.  We repeat the test several
	// times to increase the chance of hitting the race window.
	for i := 0; i < 5; i++ {
		t.Run(fmt.Sprintf("iteration_%d", i), func(t *testing.T) {
			artifactDir := t.TempDir()
			adp := newScriptedAdapter(strings.Join([]string{
				"echo 'SESSION:fm7-race'",
				"echo 'PROGRESS:working'",
				// Emit the RESPONSE and immediately exit — this creates
				// the race between procDone and the scanner goroutine
				// pushing the EventResponse signal.
				"echo 'RESPONSE:final-answer-fm7'",
			}, "\n"))
			adp.supportsResume = false

			spec := testDispatchSpec(artifactDir)
			engine := NewLoopEngine(adp, io.Discard, nil)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			result, err := engine.Dispatch(ctx, spec)
			if err != nil {
				t.Fatalf("Dispatch: %v", err)
			}
			if result.Status != types.StatusCompleted {
				t.Fatalf("status = %q, want completed; error = %+v", result.Status, result.Error)
			}
			if result.Response != "final-answer-fm7" {
				t.Fatalf("response = %q, want final-answer-fm7 (FM-7 race lost)", result.Response)
			}
		})
	}
}

func TestFM9FailedDispatchPreservesPartialResponse(t *testing.T) {
	// FM-9: When a dispatch fails after accumulating a partial response,
	// the DispatchResult should include that response instead of empty string.
	t.Setenv("HOME", t.TempDir())

	artifactDir := t.TempDir()
	adp := newScriptedAdapter(strings.Join([]string{
		"echo 'SESSION:fm9-partial'",
		"echo 'RESPONSE:partial work done'",
		"echo 'ERROR:test_error:simulated failure'",
		"exit 1",
	}, "\n"))
	adp.supportsResume = false

	spec := testDispatchSpec(artifactDir)
	engine := NewLoopEngine(adp, io.Discard, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	result, err := engine.Dispatch(ctx, spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Response != "partial work done" {
		t.Fatalf("response = %q, want 'partial work done' (FM-9: partial response should be preserved)", result.Response)
	}

	// Also verify the response was persisted to the dispatch dir.
	storedResponse, readErr := dispatch.ReadResult(spec.DispatchID)
	if readErr != nil {
		t.Fatalf("ReadResult: %v", readErr)
	}
	if storedResponse != "partial work done" {
		t.Fatalf("stored response = %q, want 'partial work done'", storedResponse)
	}
}

// TestCodex0121StdinClosedImmediately verifies the fix for codex-cli ≥0.121
// stdin drain (upstream PR openai/codex#15917). agent-mux must wire the
// child's stdin to an already-EOF reader, otherwise codex blocks forever in
// read(2) before processing the prompt.
//
// The scripted adapter mimics the codex behavior: it reads stdin to EOF via
// `cat` before emitting any events. Under the pre-fix behavior the engine
// attached an open, unwritten stdin pipe and this test would hang until the
// context timed out. Under the fix, stdin hits EOF immediately and the
// dispatch completes within milliseconds.
func TestCodex0121StdinClosedImmediately(t *testing.T) {
	artifactDir := t.TempDir()
	adp := newScriptedAdapter(strings.Join([]string{
		// Read stdin to EOF — same behavior codex 0.121 has. If the
		// engine leaves stdin open, this blocks forever.
		"cat >/dev/null",
		"echo 'SESSION:codex-stdin-test'",
		"echo 'RESPONSE:READY'",
		"echo 'TURN:1,1,0'",
	}, "\n"))
	adp.supportsResume = false

	spec := testDispatchSpec(artifactDir)
	// testDispatchSpec already sets Engine: "codex" — this is the path we want.
	if spec.Engine != "codex" {
		t.Fatalf("precondition: testDispatchSpec must use codex engine, got %q", spec.Engine)
	}

	engine := NewLoopEngine(adp, io.Discard, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	result, err := engine.Dispatch(ctx, spec)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != types.StatusCompleted {
		t.Fatalf("status = %q, want completed; error = %+v", result.Status, result.Error)
	}
	if result.Response != "READY" {
		t.Fatalf("response = %q, want READY", result.Response)
	}

	// For codex the FIFO bridge is skipped, so stdin.pipe must not exist.
	if _, statErr := os.Stat(steer.Path(artifactDir)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("stdin.pipe stat error = %v, want not exists (codex skips FIFO bridge)", statErr)
	}
}

// TestDeliverSoftSteerReturnsUnsupportedOnNilPipe verifies the deliverSoftSteer
// helper surfaces ErrSoftSteerUnsupported (not a generic error) when stdinPipe
// is nil — the condition we hit for codex ≥0.121 dispatches.
func TestDeliverSoftSteerReturnsUnsupportedOnNilPipe(t *testing.T) {
	run := &runHandle{stdinPipe: nil}
	err := deliverSoftSteer(run, adapter.CodexSoftSteerEnvelope{Action: "nudge", Message: "x"})
	if !errors.Is(err, ErrSoftSteerUnsupported) {
		t.Fatalf("err = %v, want ErrSoftSteerUnsupported", err)
	}
}

// TestDetachedSkipsParentDeathReaper verifies that `SetDetached(true)` (the
// --async path) does NOT install the parent-death reaper. If it did, a short-
// lived caller (e.g. a scheduler running `agent-mux --async` and exiting ~30s
// later) would SIGKILL the worker's process group the moment it exits, which
// is exactly the tickets/paper-ops `killed_by_user` regression this fix
// closes. The complementary case — detached=false keeps the existing
// interactive-shell behavior — is covered to prevent silent drift.
func TestDetachedSkipsParentDeathReaper(t *testing.T) {
	cases := []struct {
		name       string
		detached   bool
		wantCalled bool
	}{
		{name: "detached_skips_reaper", detached: true, wantCalled: false},
		{name: "attached_arms_reaper", detached: false, wantCalled: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var called atomic.Int32
			done := make(chan struct{})
			original := watchParentDeathFn
			watchParentDeathFn = func(pgid int) {
				called.Add(1)
				close(done)
			}
			t.Cleanup(func() { watchParentDeathFn = original })

			artifactDir := t.TempDir()
			adp := newScriptedAdapter(strings.Join([]string{
				"echo 'SESSION:reaper-test'",
				"echo 'RESPONSE:ok'",
				"echo 'TURN:1,1,0'",
			}, "\n"))
			adp.supportsResume = false

			eng := NewLoopEngine(adp, io.Discard, nil)
			eng.SetDetached(tc.detached)
			eng.SetAnnotations(types.DispatchAnnotations{})

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			result, err := eng.Dispatch(ctx, testDispatchSpec(artifactDir))
			if err != nil {
				t.Fatalf("Dispatch: %v", err)
			}
			if result.Status != types.StatusCompleted {
				t.Fatalf("status = %q, want completed; error = %+v", result.Status, result.Error)
			}

			if tc.wantCalled {
				// The reaper spawns in a goroutine; give it a tick to fire.
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Fatalf("reaper was never invoked (detached=%v); expected 1 call", tc.detached)
				}
			} else {
				// Let any would-be scheduling settle, then assert zero.
				time.Sleep(100 * time.Millisecond)
			}
			got := called.Load()
			want := int32(0)
			if tc.wantCalled {
				want = 1
			}
			if got != want {
				t.Fatalf("watchParentDeathFn calls = %d, want %d (detached=%v)", got, want, tc.detached)
			}
		})
	}
}

func writeSoftSteerFIFO(t *testing.T, artifactDir, action, message string) {
	t.Helper()

	payload, err := adapter.EncodeSoftSteerEnvelope(action, message)
	if err != nil {
		t.Fatalf("EncodeSoftSteerEnvelope: %v", err)
	}
	pipe, err := steer.OpenWriteNonblock(steer.Path(artifactDir))
	if err != nil {
		t.Fatalf("OpenWriteNonblock(%q): %v", steer.Path(artifactDir), err)
	}
	defer pipe.Close()
	if _, err := pipe.Write(payload); err != nil {
		t.Fatalf("write FIFO payload: %v", err)
	}
}
