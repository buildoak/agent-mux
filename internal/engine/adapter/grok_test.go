package adapter

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/buildoak/agent-mux/internal/dispatch"
	"github.com/buildoak/agent-mux/internal/report"
	"github.com/buildoak/agent-mux/internal/types"
)

const testGrokSessionID = "550e8400-e29b-41d4-a716-446655440000"

func TestGrokBinary(t *testing.T) {
	a := &GrokAdapter{}
	if got := a.Binary(); got != "grok" {
		t.Fatalf("Binary() = %q, want grok", got)
	}
}

const fixtureGrokID = "11111111-2222-4333-8444-555555555555"

func parseGrok112Fixture(t *testing.T, a *GrokAdapter, name string) *types.HarnessEvent {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "tests", "fixtures", "grok-cli", "1.0.112", name))
	if err != nil {
		t.Fatal(err)
	}
	var last *types.HarnessEvent
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		evt, err := a.ParseEvent(line)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		if evt == nil {
			continue
		}
		if strings.Contains(string(evt.Raw), "GROK_TOOL_REPLY") || strings.Contains(evt.Text, "GROK_TOOL_REPLY") {
			t.Fatal("private tool output escaped")
		}
		last = evt
	}
	if last == nil {
		t.Fatalf("no event for %s", name)
	}
	return last
}

func TestGrok112TerminalUsageAndResume(t *testing.T) {
	a := &GrokAdapter{}
	a.setExpectedSessionID(fixtureGrokID)
	first := parseGrok112Fixture(t, a, "initial.jsonl")
	if first.Kind != types.EventResponse || first.Text != "GROK_REPLY_ONE" || first.SessionID != fixtureGrokID ||
		first.Turns != 2 || first.Tokens == nil || *first.Tokens != (types.TokenUsage{Input: 14, CacheRead: 10, Output: 8}) {
		t.Fatalf("first prompt: %+v", first)
	}
	a.ResumeArgs(&types.DispatchSpec{ArtifactDir: t.TempDir()}, fixtureGrokID, "GROK_INPUT_TWO")
	second := parseGrok112Fixture(t, a, "resume.jsonl")
	if second.Kind != types.EventResponse || second.Text != "GROK_REPLY_TWO" || second.SessionID != fixtureGrokID ||
		second.Turns != 1 || second.Tokens == nil || *second.Tokens != (types.TokenUsage{Input: 7, CacheRead: 5, Output: 4}) {
		t.Fatalf("resumed prompt: %+v", second)
	}
}

func TestGrok112TerminalFailureAndIncompleteUsage(t *testing.T) {
	a := &GrokAdapter{}
	a.setExpectedSessionID(fixtureGrokID)
	if evt := parseGrok112Fixture(t, a, "filter.jsonl"); evt.Kind != types.EventTurnFailed || evt.ErrorCode != "provider_refusal" {
		t.Fatalf("refusal after partial text: %+v", evt)
	}
	if evt := parseGrok112Fixture(t, a, "failure.jsonl"); evt.Kind != types.EventError || evt.ErrorCode != "model_not_found" {
		t.Fatalf("provider error: %+v", evt)
	}
	for _, reason := range []string{"max_tokens", "max_turn_requests", "cancelled", "PRIVATE_GROK_UNKNOWN"} {
		evt, err := a.ParseEvent(`{"type":"end","stopReason":"` + reason + `"}`)
		if err != nil || evt == nil || evt.Kind != types.EventTurnFailed {
			t.Fatalf("terminal reason %s: %+v %v", reason, evt, err)
		}
		assertNoGrokCanary(t, evt.Text+string(evt.Raw))
	}
	evt, err := a.ParseEvent(`{"type":"end","stopReason":"end_turn","usage_is_incomplete":true,"usage":{"input_tokens":5,"output_tokens":3}}`)
	if err != nil || evt == nil || evt.Tokens != nil || evt.Text != "" {
		t.Fatalf("incomplete ledger: %+v %v", evt, err)
	}
}

func TestGrok112ReportChecksOutcomeBeforePublishing(t *testing.T) {
	a, spec := prepareGrokReportMode(t)
	a.setExpectedSessionID(fixtureGrokID)
	failed := parseGrok112Fixture(t, a, "refuse.json")
	if failed.Kind != types.EventTurnFailed || failed.ErrorCode != "provider_refusal" {
		t.Fatalf("refused schema-valid report: %+v", failed)
	}
	if _, err := os.Stat(filepath.Join(spec.ArtifactDir, workerReportFilename)); !os.IsNotExist(err) {
		t.Fatalf("refused report published a sidecar or stat failed: %v", err)
	}
	done := parseGrok112Fixture(t, a, "report.json")
	if done.Kind != types.EventResponse || !strings.Contains(done.Text, "GROK_REPORT_VALID") ||
		done.Tokens == nil || *done.Tokens != (types.TokenUsage{Input: 7, CacheRead: 5, Output: 4}) {
		t.Fatalf("report: %+v", done)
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
		"--no-subagents",
		"--no-memory",
		"--no-auto-update",
		"--no-alt-screen",
		"--disable-web-search",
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

func TestGrokPrepareWorkerReportUsesPromptFileAndSchema(t *testing.T) {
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
	assertContains(t, got, "--prompt-file")
	assertNotContains(t, got, "--prompt-json")
	promptPath := argValueAfter(t, got, "--prompt-file")
	if promptPath != filepath.Join(artifactDir, grokPromptFilename) {
		t.Fatalf("prompt-file arg = %q, want prompt sidecar", promptPath)
	}
	assertContains(t, got, "--json-schema")
	schemaArg := argValueAfter(t, got, "--json-schema")
	if !strings.Contains(schemaArg, report.SchemaID) {
		t.Fatalf("json-schema arg = %q, want schema id %q", schemaArg, report.SchemaID)
	}
	if strings.Contains(schemaArg, "\n") {
		t.Fatalf("json-schema arg is not compact: %q", schemaArg)
	}
	assertContains(t, got, "--output-format")
	assertContains(t, got, "json")

	data, err := os.ReadFile(filepath.Join(artifactDir, grokPromptFilename))
	if err != nil {
		t.Fatalf("read prompt-file sidecar: %v", err)
	}
	if string(data) != "You are careful.\n\nBuild the adapter" {
		t.Fatalf("prompt-file sidecar = %q", string(data))
	}
	if _, err := os.Stat(filepath.Join(artifactDir, grokPromptJSONFilename)); !os.IsNotExist(err) {
		t.Fatalf("prompt-json sidecar exists or stat failed unexpectedly: %v", err)
	}

	var sidecar grokSessionSidecar
	sessionData, err := os.ReadFile(filepath.Join(artifactDir, grokSessionFilename))
	if err != nil {
		t.Fatalf("read session sidecar: %v", err)
	}
	if err := json.Unmarshal(sessionData, &sidecar); err != nil {
		t.Fatalf("unmarshal session sidecar: %v", err)
	}
	if sidecar.PromptTransport != "prompt-file" {
		t.Fatalf("sidecar prompt_transport = %q, want prompt-file", sidecar.PromptTransport)
	}
	if sidecar.PromptPath != filepath.Join(artifactDir, grokPromptFilename) {
		t.Fatalf("sidecar prompt_path = %q, want prompt-file sidecar", sidecar.PromptPath)
	}
}

func TestGrokPreparePromptJSONRejected(t *testing.T) {
	a := &GrokAdapter{}
	spec := &types.DispatchSpec{
		Prompt:      "Build the adapter",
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
	if prepareErr.Code != "unsafe_engine_option" {
		t.Fatalf("prepare error code = %q, want unsafe_engine_option", prepareErr.Code)
	}
	if !strings.Contains(prepareErr.Message, "prompt-json") {
		t.Fatalf("prepare error message = %q, want prompt-json guidance", prepareErr.Message)
	}
	if !strings.Contains(prepareErr.Hint, "prompt-file") {
		t.Fatalf("prepare error hint = %q, want prompt-file guidance", prepareErr.Hint)
	}
	if _, statErr := os.Stat(filepath.Join(spec.ArtifactDir, grokPromptJSONFilename)); !os.IsNotExist(statErr) {
		t.Fatalf("prompt-json sidecar exists after rejection or stat failed unexpectedly: %v", statErr)
	}
}

func TestGrokPrepareReportSchemaAllowsPromptFileTransport(t *testing.T) {
	a := &GrokAdapter{}
	spec := &types.DispatchSpec{
		Prompt:      "report",
		ArtifactDir: t.TempDir(),
		EngineOpts: map[string]any{
			"grok-session-id":           testGrokSessionID,
			"grok-worker-report-schema": report.SchemaID,
		},
	}

	if _, err := a.Prepare(spec); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	args := a.BuildArgs(spec)
	assertContains(t, args, "--prompt-file")
	assertNotContains(t, args, "--prompt-json")
	assertContains(t, args, "--json-schema")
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
	assertNotContains(t, args, "--sandbox")
	assertNotContains(t, args, "--always-approve")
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
	for _, sandbox := range []string{"none", "danger-full-access", "workspace-write", "full-access", "custom"} {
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
			assertNotContains(t, args, "--sandbox")
			assertNotContains(t, args, sandbox)
		})
	}
}

func TestGrokBuildArgsAllowsExplicitSandboxOff(t *testing.T) {
	a := &GrokAdapter{}
	args := a.BuildArgs(&types.DispatchSpec{
		Prompt:      "Hello",
		ArtifactDir: t.TempDir(),
		EngineOpts: map[string]any{
			"grok-session-id":    testGrokSessionID,
			"grok-prompt-path":   filepath.Join(t.TempDir(), "grok_prompt.md"),
			"sandbox":            "off",
			"disable-web-search": true,
		},
	})
	assertContains(t, args, "--sandbox")
	assertContains(t, args, "off")
	assertContains(t, args, "--always-approve")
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

func TestGrokReportModeDirectReportWritesSanitizedSidecarAndRendersText(t *testing.T) {
	a, spec := prepareGrokReportMode(t)
	args := a.BuildArgs(spec)
	assertContains(t, args, "--json-schema")
	assertContains(t, args, "--output-format")
	assertContains(t, args, "json")

	line := `{"schema":"agent-mux.worker-report.v1","status":"failed","summary":"Completed with PRIVATE_GROK_DIRECT_CANARY token=sk-directsecret123456","done":["Patched /etc/passwd and grok_prompt.json"],"found":["Report status is task-semantic."],"evidence":[{"kind":"command","value":"go test ./internal/engine/adapter","result":"passed"}],"blocked":[],"next":[],"files_changed":["/etc/passwd","grok_prompt.json"],"artifacts":["worker_report.json"],"verification":[{"command":"go test ./internal/engine/adapter","status":"passed","output_summary":"ok"}]}`
	evt, err := a.ParseEvent(line)
	if err != nil {
		t.Fatalf("ParseEvent direct report: %v", err)
	}
	if evt.Kind != types.EventResponse {
		t.Fatalf("event kind = %v, want response", evt.Kind)
	}
	for _, want := range []string{"Status: failed", "Done:", "Found:", "Evidence:", "Blocked:", "Next:"} {
		if !strings.Contains(evt.Text, want) {
			t.Fatalf("response missing %q: %s", want, evt.Text)
		}
	}
	assertNoGrokCanary(t, evt.Text)
	assertNoGrokCanary(t, string(evt.Raw))
	if strings.Contains(evt.Text, "sk-directsecret") {
		t.Fatalf("response leaked token: %s", evt.Text)
	}

	if _, err := os.Lstat(filepath.Join(spec.ArtifactDir, workerReportFilename)); !os.IsNotExist(err) {
		t.Fatalf("report published by scanner or stat failed: %v", err)
	}
	if err := a.PublishFinalReport(); err != nil {
		t.Fatal(err)
	}
	sidecar := readWorkerReportSidecar(t, spec.ArtifactDir)
	assertNoGrokCanary(t, sidecar)
	if strings.Contains(sidecar, "sk-directsecret") {
		t.Fatalf("sidecar leaked token: %s", sidecar)
	}
	if !strings.Contains(sidecar, `"status":"failed"`) {
		t.Fatalf("sidecar missing task-semantic failed status: %s", sidecar)
	}
	if !strings.Contains(sidecar, `<redacted-private-artifact>`) {
		t.Fatalf("sidecar did not redact private Grok artifact path: %s", sidecar)
	}
	if !strings.Contains(sidecar, `<redacted-path>`) {
		t.Fatalf("sidecar did not redact unsafe absolute path: %s", sidecar)
	}

	artifacts := dispatch.ScanArtifacts(spec.ArtifactDir)
	if !reflect.DeepEqual(artifacts, []string{filepath.Join(spec.ArtifactDir, workerReportFilename)}) {
		t.Fatalf("ScanArtifacts = %#v, want only worker_report.json", artifacts)
	}
	assertNoGrokCanary(t, strings.Join(artifacts, "\n"))
}

func TestGrokReportModeWrapperReportPreservesSessionAndDropsThought(t *testing.T) {
	a, spec := prepareGrokReportMode(t)
	reportText := `{"schema":"agent-mux.worker-report.v1","status":"blocked","summary":"Waiting on input.","done":[],"found":["Wrapper parsed."],"evidence":[{"kind":"manual","value":"review","result":"blocked"}],"blocked":["Need credential."],"next":["Retry after setup."],"files_changed":[],"artifacts":[],"verification":[]}`
	wrapper, err := json.Marshal(map[string]any{
		"text":       reportText,
		"thought":    "PRIVATE_GROK_THOUGHT_CANARY",
		"sessionId":  testGrokSessionID,
		"requestId":  "req-1",
		"stopReason": "EndTurn",
	})
	if err != nil {
		t.Fatalf("marshal wrapper: %v", err)
	}

	evt, err := a.ParseEvent(string(wrapper))
	if err != nil {
		t.Fatalf("ParseEvent wrapper report: %v", err)
	}
	if evt.Kind != types.EventResponse || evt.SessionID != testGrokSessionID {
		t.Fatalf("wrapper evt = %#v, want response with session", evt)
	}
	if !strings.Contains(evt.Text, "Status: blocked") || !strings.Contains(evt.Text, "Need credential.") {
		t.Fatalf("wrapper response missing blocked status/details: %s", evt.Text)
	}
	assertNoGrokCanary(t, evt.Text)
	assertNoGrokCanary(t, string(evt.Raw))

	if err := a.PublishFinalReport(); err != nil {
		t.Fatal(err)
	}
	sidecar := readWorkerReportSidecar(t, spec.ArtifactDir)
	assertNoGrokCanary(t, sidecar)
	if !strings.Contains(sidecar, `"status":"blocked"`) {
		t.Fatalf("sidecar missing blocked status: %s", sidecar)
	}
	assertNoGrokCanary(t, strings.Join(dispatch.ScanArtifacts(spec.ArtifactDir), "\n"))
}

func TestGrokReportModeArgsPreservePreparedSchemaAfterSpecMutation(t *testing.T) {
	a, spec := prepareGrokReportMode(t)
	spec.EngineOpts["grok-worker-report-schema"] = ""
	args := a.BuildArgs(spec)

	assertContains(t, args, "--json-schema")
	assertContains(t, args, "--output-format")
	assertContains(t, args, "json")

	resumeArgs := a.ResumeArgs(spec, testGrokSessionID, "continue")
	assertContains(t, resumeArgs, "--json-schema")
	assertContains(t, resumeArgs, "--output-format")
	assertContains(t, resumeArgs, "json")
	assertNotContains(t, resumeArgs, "--session-id")
}

func TestGrokReportModeSessionMismatchFails(t *testing.T) {
	a, _ := prepareGrokReportMode(t)
	wrapper := `{"text":"{\"schema\":\"agent-mux.worker-report.v1\",\"status\":\"done\",\"summary\":\"ok\",\"done\":[],\"found\":[],\"evidence\":[],\"blocked\":[],\"next\":[]}","sessionId":"11111111-1111-4111-8111-111111111111"}`
	_, err := a.ParseEvent(wrapper)
	if err == nil {
		t.Fatal("ParseEvent mismatch error = nil, want error")
	}
	if !strings.Contains(err.Error(), "session mismatch") {
		t.Fatalf("error = %q, want session mismatch", err)
	}
}

func TestGrokReportModeErrorObjectClassifiesAndSanitizes(t *testing.T) {
	a, _ := prepareGrokReportMode(t)
	evt, err := a.ParseEvent(`{"type":"error","message":"unknown model id PRIVATE_GROK_ERROR_CANARY token=sk-errorsecret123456"}`)
	if err != nil {
		t.Fatalf("ParseEvent error object: %v", err)
	}
	if evt.Kind != types.EventError || evt.ErrorCode != "model_not_found" {
		t.Fatalf("error evt = %#v, want model_not_found", evt)
	}
	assertNoGrokCanary(t, evt.Text)
	assertNoGrokCanary(t, string(evt.Raw))
	if strings.Contains(evt.Text, "sk-errorsecret") {
		t.Fatalf("error text leaked token: %s", evt.Text)
	}
}

func TestGrokReportModeInvalidReportFailsForOutputParseError(t *testing.T) {
	a, _ := prepareGrokReportMode(t)
	_, err := a.ParseEvent(`{"schema":"agent-mux.worker-report.v1","status":"done","done":[],"found":[],"evidence":[],"blocked":[],"next":[]}`)
	if err == nil {
		t.Fatal("ParseEvent invalid report error = nil, want parse error")
	}
	if !strings.Contains(err.Error(), "parse worker report") {
		t.Fatalf("error = %q, want worker report parse error", err)
	}
}

func TestGrokReportModeMultilineJSONBuffersUntilComplete(t *testing.T) {
	a, _ := prepareGrokReportMode(t)
	lines := []string{
		"{",
		`  "schema": "agent-mux.worker-report.v1",`,
		`  "status": "done",`,
		`  "summary": "Buffered multiline JSON.",`,
		`  "done": [],`,
		`  "found": [],`,
		`  "evidence": [{"kind":"manual","value":"multiline","result":"passed"}],`,
		`  "blocked": [],`,
		`  "next": []`,
		"}",
	}
	for i, line := range lines[:len(lines)-1] {
		evt, err := a.ParseEvent(line)
		if err != nil {
			t.Fatalf("ParseEvent partial line %d returned error: %v", i, err)
		}
		if evt != nil {
			t.Fatalf("ParseEvent partial line %d returned event %#v, want nil", i, evt)
		}
	}
	evt, err := a.ParseEvent(lines[len(lines)-1])
	if err != nil {
		t.Fatalf("ParseEvent final multiline line: %v", err)
	}
	if evt == nil || evt.Kind != types.EventResponse {
		t.Fatalf("final multiline event = %#v, want response", evt)
	}
	if !strings.Contains(evt.Text, "Buffered multiline JSON.") {
		t.Fatalf("multiline response missing summary: %s", evt.Text)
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
		EngineOpts:   map[string]any{},
	}, testGrokSessionID, "continue")

	assertContains(t, args, "--resume")
	assertContains(t, args, testGrokSessionID)
	assertNotContains(t, args, "--session-id")
	assertNotContains(t, args, "--sandbox")
	assertContains(t, args, "--prompt-file")
	assertNotContains(t, args, "--max-turns")

	prompt, err := os.ReadFile(filepath.Join(artifactDir, "grok_resume_1.md"))
	if err != nil {
		t.Fatalf("read resume prompt: %v", err)
	}
	if string(prompt) != "System\n\ncontinue" {
		t.Fatalf("resume prompt = %q", string(prompt))
	}
}

func TestGrokResumeArgsRejectsPromptJSONTransport(t *testing.T) {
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
	_, err := a.Prepare(spec)
	if err == nil {
		t.Fatal("Prepare error = nil, want unsafe_engine_option")
	}
	var prepareErr *types.AdapterPrepareError
	if !errors.As(err, &prepareErr) {
		t.Fatalf("Prepare error = %T %[1]v, want AdapterPrepareError", err)
	}
	if prepareErr.Code != "unsafe_engine_option" {
		t.Fatalf("prepare error code = %q, want unsafe_engine_option", prepareErr.Code)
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

func prepareGrokReportMode(t *testing.T) (*GrokAdapter, *types.DispatchSpec) {
	t.Helper()
	a := &GrokAdapter{}
	spec := &types.DispatchSpec{
		Model:        "grok-build",
		Prompt:       "Build the adapter",
		SystemPrompt: "You are careful.",
		Cwd:          filepath.Join(t.TempDir(), "repo"),
		ArtifactDir:  t.TempDir(),
		EngineOpts: map[string]any{
			"grok-session-id":           testGrokSessionID,
			"grok-worker-report-schema": report.SchemaID,
		},
	}
	if err := os.MkdirAll(spec.Cwd, 0o755); err != nil {
		t.Fatalf("MkdirAll cwd: %v", err)
	}
	if _, err := a.Prepare(spec); err != nil {
		t.Fatalf("Prepare report mode: %v", err)
	}
	return a, spec
}

func readWorkerReportSidecar(t *testing.T, artifactDir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(artifactDir, workerReportFilename))
	if err != nil {
		t.Fatalf("read worker report sidecar: %v", err)
	}
	return string(data)
}

func assertNoGrokCanary(t *testing.T, value string) {
	t.Helper()
	if strings.Contains(value, "PRIVATE_GROK_") {
		t.Fatalf("value leaked Grok canary: %s", value)
	}
}
