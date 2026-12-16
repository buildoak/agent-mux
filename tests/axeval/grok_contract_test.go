//go:build axeval

package axeval

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	muxdispatch "github.com/buildoak/agent-mux/internal/dispatch"
	"github.com/buildoak/agent-mux/internal/types"
)

const fakeGrokThoughtSecret = "PRIVATE_GROK_THOUGHT_SHOULD_NOT_LEAK"
const fakeGrokSuccessResponse = "GROK_STREAM_OK"
const fakeGrokModel = "grok-4.5" // Must work with a clean HOME and the built-in model list.
const fakeGrokPermissionResponse = "GROK_PERMISSION_OK"
const fakeGrokThoughtPublicResponse = "GROK_PUBLIC_ONLY"
const fakeGrokRawPromptCanary = "RAW_GROK_PROMPT_CONTENT_SHOULD_NOT_LEAK"
const fakeGrokReportCanary = "PRIVATE_GROK_REPORT_SHOULD_NOT_LEAK"
const fakeGrokWrapperThoughtCanary = "PRIVATE_GROK_WRAPPER_THOUGHT_SHOULD_NOT_LEAK"

var grokUUIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func TestGrokFakeBinaryStreamingJSONSuccessContract(t *testing.T) {
	argvLog := installFakeGrok(t)
	result := dispatchFakeGrok(t, map[string]any{
		"prompt": "Return the Grok fake success sentinel.",
		"engine_opts": map[string]any{
			"sandbox": "workspace",
		},
	}, 20*time.Second)

	if result.Status != "completed" {
		t.Fatalf("status=%q, want completed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	if result.Response != fakeGrokSuccessResponse {
		t.Fatalf("response=%q, want %s\nstdout=%s", result.Response, fakeGrokSuccessResponse, result.RawStdout)
	}
	assertNoGrokPrivateLeak(t, result.RawStdout)

	raw := requireGrokStdoutObject(t, result)
	metadata, err := jsonObjectField(raw, "metadata")
	if err != nil {
		t.Fatalf("metadata: %v\nstdout=%s", err, result.RawStdout)
	}
	sessionID, ok := jsonStringField(metadata, "session_id")
	if !ok || !grokUUIDPattern.MatchString(sessionID) {
		t.Fatalf("metadata.session_id=%q, want UUID\nstdout=%s", sessionID, result.RawStdout)
	}
	if err := requireExactStringField(metadata, "engine", "grok"); err != nil {
		t.Fatalf("metadata engine: %v\nstdout=%s", err, result.RawStdout)
	}
	if err := requireExactStringField(metadata, "model", fakeGrokModel); err != nil {
		t.Fatalf("metadata model: %v\nstdout=%s", err, result.RawStdout)
	}
	status, err := artifactJSONObject(result, "status.json")
	if err != nil {
		t.Fatalf("status.json: %v", err)
	}
	if err := requireExactStringField(status, "session_id", sessionID); err != nil {
		t.Fatalf("status session_id: %v\nstatus=%v", err, status)
	}
	sessionSidecar, err := artifactJSONObject(result, "grok_session.json")
	if err != nil {
		t.Fatalf("grok_session.json: %v", err)
	}
	if err := requireExactStringField(sessionSidecar, "session_id", sessionID); err != nil {
		t.Fatalf("grok_session session_id: %v\nsidecar=%v", err, sessionSidecar)
	}
	assertGrokPrivateArtifactsExcluded(t, raw)

	argv := readFakeGrokLog(t, argvLog)
	initial := lastFakeGrokInvocation(t, argv)
	for _, want := range []string{
		"output_format=streaming-json",
		"prompt_json=",
		"json_schema=",
		"session_id=" + sessionID,
		"resume=",
		"model=" + fakeGrokModel,
		"sandbox=workspace",
		"always_approve=true",
		"no_subagents=true",
		"no_memory=true",
		"no_auto_update=true",
		"no_alt_screen=true",
		"disable_web_search=true",
		"max_turns=",
		"prompt_file=" + filepath.Join(result.ArtifactDir, "grok_prompt.md"),
		"debug_file=" + filepath.Join(result.ArtifactDir, "grok.debug.log"),
	} {
		if !strings.Contains(initial, want) {
			t.Fatalf("initial grok invocation missing %q:\n%s", want, initial)
		}
	}
	for _, forbidden := range []string{"output_format=json", "json_schema={", "prompt_json=[", "prompt_json={"} {
		if strings.Contains(initial, forbidden) {
			t.Fatalf("default grok invocation unexpectedly used v1.5 report transport %q:\n%s", forbidden, initial)
		}
	}
}

func TestGrokFakeBinaryJSONErrorContract(t *testing.T) {
	installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "json_error")

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": "Trigger a structured fake Grok JSON error.",
	}, 20*time.Second)

	if result.Status != "failed" {
		t.Fatalf("status=%q, want failed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	if result.ErrorCode != "model_not_found" {
		t.Fatalf("error_code=%q, want model_not_found\nstdout=%s", result.ErrorCode, result.RawStdout)
	}
	if !strings.Contains(strings.ToLower(result.ErrorMessage), "unknown model") {
		t.Fatalf("error message %q missing unknown model hint\nstdout=%s", result.ErrorMessage, result.RawStdout)
	}
	assertNoGrokPrivateLeak(t, result.RawStdout)
}

func TestGrokRefusalWithTextAndZeroExitFails(t *testing.T) {
	installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "refusal")
	result := dispatchFakeGrok(t, map[string]any{"prompt": "Exercise the Grok refusal envelope."}, 20*time.Second)
	if result.Status != "failed" || result.ErrorCode != "provider_refusal" || result.Response != "" {
		t.Fatalf("refused request was not rejected cleanly: %s", result.RawStdout)
	}
}

func TestGrokFakeBinaryProviderErrorSanitizationContract(t *testing.T) {
	installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "provider_error")

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": "Trigger a fake Grok provider outage.",
	}, 20*time.Second)

	if result.Status != "failed" {
		t.Fatalf("status=%q, want failed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	if result.ErrorCode != "provider_unavailable" {
		t.Fatalf("error_code=%q, want provider_unavailable\nstdout=%s\nstderr=%s", result.ErrorCode, result.RawStdout, result.RawStderr)
	}
	assertNoGrokPrivateLeak(t, result.RawStdout)
	assertNoGrokPrivateLeak(t, result.RawStderr)
}

func TestGrokFakeBinaryAuthFailureSanitizationContract(t *testing.T) {
	installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "auth")

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": "Trigger a fake Grok auth failure.",
	}, 20*time.Second)

	if result.Status != "failed" {
		t.Fatalf("status=%q, want failed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	if result.ErrorCode != "provider_auth_failed" {
		t.Fatalf("error_code=%q, want provider_auth_failed\nstdout=%s\nstderr=%s", result.ErrorCode, result.RawStdout, result.RawStderr)
	}
	assertNoGrokPrivateLeak(t, result.RawStdout)
	assertNoGrokPrivateLeak(t, result.RawStderr)
}

func TestGrokFakeBinaryEmptyOutputContract(t *testing.T) {
	installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "empty")

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": "Produce no stdout.",
	}, 20*time.Second)

	if result.Status != "failed" {
		t.Fatalf("status=%q, want failed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	if result.ErrorCode != "harness_empty_output" {
		t.Fatalf("error_code=%q, want harness_empty_output\nstdout=%s", result.ErrorCode, result.RawStdout)
	}
}

func TestGrokFakeBinaryTextOnlyWithoutEndFailsContract(t *testing.T) {
	installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "text_only")

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": "Emit Grok progress text without a terminal end event.",
	}, 20*time.Second)

	if result.Status == "completed" {
		t.Fatalf("status=%q, want non-completed for text-only output\nresponse=%q\nstdout=%s", result.Status, result.Response, result.RawStdout)
	}
	if result.Status != "failed" {
		t.Fatalf("status=%q, want failed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	if result.ErrorCode != "missing_final_response" {
		t.Fatalf("error_code=%q, want missing_final_response\nstdout=%s", result.ErrorCode, result.RawStdout)
	}
	if result.Response != "" {
		t.Fatalf("progress without a terminal event escaped as a response: %q", result.Response)
	}
}

func TestGrokFakeBinaryMalformedJSONContract(t *testing.T) {
	installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "malformed")

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": "Emit malformed streaming JSON.",
	}, 20*time.Second)

	if result.Status != "failed" {
		t.Fatalf("status=%q, want failed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	if result.ErrorCode != "output_parse_error" {
		t.Fatalf("error_code=%q, want output_parse_error\nstdout=%s", result.ErrorCode, result.RawStdout)
	}
}

func TestGrokFakeBinaryRejectsExplicitMaxTurns(t *testing.T) {
	installFakeGrok(t)

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": "Reject explicit Grok max-turns before launching.",
		"engine_opts": map[string]any{
			"max-turns": 1,
		},
	}, 20*time.Second)

	if result.Status != "failed" {
		t.Fatalf("status=%q, want failed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	if result.ErrorCode != "unsafe_engine_option" {
		t.Fatalf("error_code=%q, want unsafe_engine_option\nstdout=%s", result.ErrorCode, result.RawStdout)
	}
	raw := requireGrokStdoutObject(t, result)
	if recoverable, _ := raw["recoverable"].(bool); recoverable {
		t.Fatalf("recoverable=%v, want false for preflight rejection\nstdout=%s", raw["recoverable"], result.RawStdout)
	}
}

func TestGrokFakeBinaryPermissionApprovalSuccessContract(t *testing.T) {
	argvLog := installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "permission_prompt")

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": "Complete only when the Grok adapter avoids a headless permission prompt.",
		"engine_opts": map[string]any{
			"sandbox": "workspace",
		},
	}, 20*time.Second)

	if result.Status != "completed" {
		t.Fatalf("status=%q, want completed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	if result.Response != fakeGrokPermissionResponse {
		t.Fatalf("response=%q, want %s\nstdout=%s", result.Response, fakeGrokPermissionResponse, result.RawStdout)
	}

	argv := readFakeGrokLog(t, argvLog)
	initial := lastFakeGrokInvocation(t, argv)
	for _, want := range []string{
		"sandbox=workspace",
		"always_approve=true",
	} {
		if !strings.Contains(initial, want) {
			t.Fatalf("permission-success invocation missing %q:\n%s", want, initial)
		}
	}
}

func TestGrokFakeBinaryPermissionHangTimeoutContract(t *testing.T) {
	installFakeGrok(t)
	readyPath := filepath.Join(t.TempDir(), "grok-ready")
	t.Setenv("GROK_FAKE_MODE", "permission_hang")
	t.Setenv("GROK_FAKE_READY", readyPath)

	result := dispatchFakeGrok(t, map[string]any{
		"prompt":      "Hang as if Grok is waiting for an interactive permission prompt.",
		"timeout_sec": 1,
		"grace_sec":   1,
	}, 20*time.Second)

	if result.Status != "timed_out" {
		t.Fatalf("status=%q, want timed_out\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	if _, err := os.Stat(readyPath); err != nil {
		t.Fatalf("fake grok did not reach permission hang marker: %v", err)
	}
	raw := requireGrokStdoutObject(t, result)
	if partial, _ := raw["partial"].(bool); !partial {
		t.Fatalf("partial=%v, want true\nstdout=%s", raw["partial"], result.RawStdout)
	}
	if recoverable, _ := raw["recoverable"].(bool); !recoverable {
		t.Fatalf("recoverable=%v, want true\nstdout=%s", raw["recoverable"], result.RawStdout)
	}
	assertNoGrokPrivateLeak(t, result.RawStdout)
}

func TestGrokFakeBinaryThoughtRedactionContract(t *testing.T) {
	installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "thought")

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": "Emit private thought and public text.",
	}, 20*time.Second)

	if result.Status != "completed" {
		t.Fatalf("status=%q, want completed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	if result.Response != fakeGrokThoughtPublicResponse {
		t.Fatalf("response=%q, want %s\nstdout=%s", result.Response, fakeGrokThoughtPublicResponse, result.RawStdout)
	}
	assertNoGrokPrivateLeak(t, result.RawStdout)
	assertNoGrokPrivateLeak(t, result.RawStderr)
}

func TestGrokFakeBinaryResumeSuccessContract(t *testing.T) {
	argvLog := installFakeGrok(t)
	readyPath := filepath.Join(t.TempDir(), "grok-ready")
	t.Setenv("GROK_FAKE_MODE", "block")
	t.Setenv("GROK_FAKE_READY", readyPath)
	t.Setenv("GROK_FAKE_RESUME_RESPONSE", "GROK_RESUME_OK")

	artifactDir := t.TempDir()
	cmd, dispatchID, stderr := startGrokAsyncFake(t, artifactDir, "Wait for a coordinator nudge, then resume.")
	processWaited := false
	t.Cleanup(func() {
		if processWaited {
			return
		}
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})
	waitForPath(t, readyPath, 5*time.Second)

	steerResult := dispatchWithFlags(t, binaryPath, []string{"steer", dispatchID, "nudge", "resume from grok fake"}, 10*time.Second)
	if steerResult.ExitCode != 0 {
		t.Fatalf("steer exit=%d\nstdout=%s\nstderr=%s", steerResult.ExitCode, steerResult.RawStdout, steerResult.RawStderr)
	}
	steerRaw, err := parseJSONObject(steerResult.RawStdout, "grok steer stdout")
	if err != nil {
		t.Fatalf("parse steer stdout: %v\nstdout=%s", err, steerResult.RawStdout)
	}
	if delivered, _ := steerRaw["delivered"].(bool); !delivered {
		t.Fatalf("steer delivered=%v, want true\nstdout=%s", steerRaw["delivered"], steerResult.RawStdout)
	}

	waitResult := dispatchWithFlags(t, binaryPath, []string{"wait", "--json", "--poll", "1s", dispatchID}, 30*time.Second)
	if waitResult.ExitCode != 0 {
		t.Fatalf("wait exit=%d\nstdout=%s\nstderr=%s\nasync stderr=%s", waitResult.ExitCode, waitResult.RawStdout, waitResult.RawStderr, stderr.String())
	}
	waitRaw, err := parseJSONObject(waitResult.RawStdout, "grok wait stdout")
	if err != nil {
		t.Fatalf("parse wait stdout: %v\nstdout=%s", err, waitResult.RawStdout)
	}
	if status, _ := jsonStringField(waitRaw, "status"); status != "completed" {
		t.Fatalf("wait status=%q, want completed\nstdout=%s", status, waitResult.RawStdout)
	}
	if response, _ := jsonStringField(waitRaw, "response"); response != "GROK_RESUME_OK" {
		t.Fatalf("wait response=%q, want GROK_RESUME_OK\nstdout=%s", response, waitResult.RawStdout)
	}
	sessionID := resultSessionID(waitRaw)
	if !grokUUIDPattern.MatchString(sessionID) {
		t.Fatalf("wait session_id=%q, want UUID\nstdout=%s", sessionID, waitResult.RawStdout)
	}

	if err := cmd.Wait(); err != nil {
		t.Fatalf("async process wait: %v\nstderr=%s", err, stderr.String())
	}
	processWaited = true

	blocks := fakeGrokInvocationBlocks(readFakeGrokLog(t, argvLog))
	if len(blocks) < 2 {
		t.Fatalf("expected initial and resume grok invocations, got %d:\n%s", len(blocks), strings.Join(blocks, "\n---\n"))
	}
	initial := blocks[0]
	resume := blocks[len(blocks)-1]
	if !strings.Contains(initial, "session_id="+sessionID) {
		t.Fatalf("initial invocation did not use predeclared session %q:\n%s", sessionID, initial)
	}
	if strings.Contains(resume, "session_id="+sessionID) {
		t.Fatalf("resume invocation must not pass --session-id:\n%s", resume)
	}
	for _, want := range []string{"resume=" + sessionID, "prompt_file=" + filepath.Join(artifactDir, "grok_resume_1.md"), "resume from grok fake"} {
		if !strings.Contains(resume, want) {
			t.Fatalf("resume invocation missing %q:\n%s", want, resume)
		}
	}
}

func TestGrokFakeBinaryResumeMissingContract(t *testing.T) {
	installFakeGrok(t)
	readyPath := filepath.Join(t.TempDir(), "grok-ready")
	t.Setenv("GROK_FAKE_MODE", "block")
	t.Setenv("GROK_FAKE_READY", readyPath)
	t.Setenv("GROK_FAKE_RESUME_MODE", "missing")

	cmd, dispatchID, stderr := startGrokAsyncFake(t, t.TempDir(), "Wait for a coordinator nudge, then fail resume.")
	processWaited := false
	t.Cleanup(func() {
		if processWaited {
			return
		}
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})
	waitForPath(t, readyPath, 5*time.Second)

	steerResult := dispatchWithFlags(t, binaryPath, []string{"steer", dispatchID, "nudge", "resume missing"}, 10*time.Second)
	if steerResult.ExitCode != 0 {
		t.Fatalf("steer exit=%d\nstdout=%s\nstderr=%s", steerResult.ExitCode, steerResult.RawStdout, steerResult.RawStderr)
	}
	waitResult := dispatchWithFlags(t, binaryPath, []string{"wait", "--json", "--poll", "1s", dispatchID}, 30*time.Second)
	if waitResult.ExitCode != 0 {
		t.Fatalf("wait exit=%d\nstdout=%s\nstderr=%s\nasync stderr=%s", waitResult.ExitCode, waitResult.RawStdout, waitResult.RawStderr, stderr.String())
	}
	waitRaw, err := parseJSONObject(waitResult.RawStdout, "grok missing-resume wait stdout")
	if err != nil {
		t.Fatalf("parse wait stdout: %v\nstdout=%s", err, waitResult.RawStdout)
	}
	if status, _ := jsonStringField(waitRaw, "status"); status != "failed" {
		t.Fatalf("wait status=%q, want failed\nstdout=%s", status, waitResult.RawStdout)
	}
	errorObj, err := jsonObjectField(waitRaw, "error")
	if err != nil {
		t.Fatalf("wait error: %v\nstdout=%s", err, waitResult.RawStdout)
	}
	if code, _ := jsonStringField(errorObj, "code"); code != "resume_session_not_found" {
		t.Fatalf("error.code=%q, want resume_session_not_found\nstdout=%s", code, waitResult.RawStdout)
	}

	if err := cmd.Wait(); err != nil {
		t.Fatalf("async process wait: %v\nstderr=%s", err, stderr.String())
	}
	processWaited = true
}

func TestGrokFakeBinarySIGTERMAbortContract(t *testing.T) {
	installFakeGrok(t)
	readyPath := filepath.Join(t.TempDir(), "grok-ready")
	termMarker := filepath.Join(t.TempDir(), "grok-term")
	t.Setenv("GROK_FAKE_MODE", "sigterm")
	t.Setenv("GROK_FAKE_READY", readyPath)
	t.Setenv("GROK_FAKE_TERM_MARKER", termMarker)

	cmd, dispatchID, stderr := startGrokAsyncFake(t, t.TempDir(), "Stay alive until the coordinator aborts.")
	processWaited := false
	t.Cleanup(func() {
		if processWaited {
			return
		}
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})
	waitForPath(t, readyPath, 5*time.Second)

	steerResult := dispatchWithFlags(t, binaryPath, []string{"steer", dispatchID, "abort"}, 10*time.Second)
	if steerResult.ExitCode != 0 {
		t.Fatalf("abort exit=%d\nstdout=%s\nstderr=%s", steerResult.ExitCode, steerResult.RawStdout, steerResult.RawStderr)
	}
	waitForPath(t, termMarker, 10*time.Second)

	statusResult := dispatchWithFlags(t, binaryPath, []string{"status", dispatchID, "--json"}, 10*time.Second)
	if statusResult.ExitCode != 0 {
		t.Fatalf("status exit=%d\nstdout=%s\nstderr=%s", statusResult.ExitCode, statusResult.RawStdout, statusResult.RawStderr)
	}
	statusRaw, err := parseJSONObject(statusResult.RawStdout, "grok abort status stdout")
	if err != nil {
		t.Fatalf("parse status stdout: %v\nstdout=%s", err, statusResult.RawStdout)
	}
	state, _ := jsonStringField(statusRaw, "state")
	if state == "" {
		state, _ = jsonStringField(statusRaw, "status")
	}
	if state != "failed" {
		t.Fatalf("state=%q, want failed after abort\nstdout=%s", state, statusResult.RawStdout)
	}

	if err := cmd.Wait(); err != nil {
		t.Fatalf("async process wait: %v\nstderr=%s", err, stderr.String())
	}
	processWaited = true
}

func TestGrokPrivateArtifactExclusionContract(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	artifactDir := t.TempDir()
	publicArtifact := filepath.Join(artifactDir, "worker-notes.md")
	privateArtifacts := []string{
		"grok_prompt.md",
		"grok_resume_1.md",
		"grok_session.json",
		"grok.debug.log",
		"grok_resume_1.debug.log",
		"grok_private_inspect.json",
		"grok.stderr",
		"grok.stdout",
		"grok-export.md",
		"grok-trace.tar.gz",
		"auth.json",
		"config.toml",
		"models_cache.json",
		"session.jsonl",
		"token-bearing.log",
	}
	for _, name := range append(privateArtifacts, "worker-notes.md") {
		path := filepath.Join(artifactDir, name)
		if err := os.WriteFile(path, []byte("artifact "+name), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	artifacts := muxdispatch.ScanArtifacts(artifactDir)
	if len(artifacts) != 1 || artifacts[0] != publicArtifact {
		t.Fatalf("ScanArtifacts = %#v, want only %q", artifacts, publicArtifact)
	}

	dispatchID := "grok-private-recovery"
	spec := &types.DispatchSpec{
		DispatchID:  dispatchID,
		Engine:      "grok",
		Model:       fakeGrokModel,
		Cwd:         t.TempDir(),
		ArtifactDir: artifactDir,
		Prompt:      "recover without private Grok diagnostics",
	}
	if err := muxdispatch.WritePersistentMeta(spec, types.DispatchAnnotations{}); err != nil {
		t.Fatalf("WritePersistentMeta: %v", err)
	}
	if err := muxdispatch.WriteDispatchRef(artifactDir, dispatchID); err != nil {
		t.Fatalf("WriteDispatchRef: %v", err)
	}
	ctx, err := muxdispatch.RecoverDispatch(dispatchID)
	if err != nil {
		t.Fatalf("RecoverDispatch: %v", err)
	}
	if len(ctx.Artifacts) != 1 || ctx.Artifacts[0] != publicArtifact {
		t.Fatalf("RecoverDispatch artifacts = %#v, want only %q", ctx.Artifacts, publicArtifact)
	}
	prompt := muxdispatch.BuildRecoveryPrompt(ctx, "")
	for _, privateName := range privateArtifacts {
		if strings.Contains(prompt, privateName) {
			t.Fatalf("recovery prompt leaked private Grok artifact %q: %q", privateName, prompt)
		}
	}
	if !strings.Contains(prompt, publicArtifact) {
		t.Fatalf("recovery prompt missing public artifact %q: %q", publicArtifact, prompt)
	}
}

func TestGrokFakeBinaryCodingEditQualityContract(t *testing.T) {
	installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "coding_edit")

	repoDir := t.TempDir()
	writeFile(t, filepath.Join(repoDir, "go.mod"), "module example.com/grok-edit\n\ngo 1.23\n")
	writeFile(t, filepath.Join(repoDir, "range.go"), `package grokedit

func ContainsInclusive(v, low, high int) bool {
	return v > low && v < high
}
`)
	writeFile(t, filepath.Join(repoDir, "range_test.go"), `package grokedit

import "testing"

func TestContainsInclusive(t *testing.T) {
	for _, value := range []int{1, 2, 3} {
		if !ContainsInclusive(value, 1, 3) {
			t.Fatalf("ContainsInclusive(%d, 1, 3) = false, want true", value)
		}
	}
}
`)
	runRepoCommand(t, repoDir, "git", "init")
	runRepoCommand(t, repoDir, "git", "add", ".")

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": "Fix the failing inclusive range test with the smallest code edit, then stop.",
		"cwd":    repoDir,
	}, 30*time.Second)
	if result.Status != "completed" {
		t.Fatalf("status=%q, want completed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	if result.Response != "GROK_CODE_EDIT_OK" {
		t.Fatalf("response=%q, want GROK_CODE_EDIT_OK\nstdout=%s", result.Response, result.RawStdout)
	}

	runRepoCommand(t, repoDir, "go", "test", "./...")
	diff := runRepoCommandOutput(t, repoDir, "git", "diff", "--name-only")
	if strings.TrimSpace(diff) != "range.go" {
		t.Fatalf("git diff --name-only = %q, want only range.go", diff)
	}
	content, err := os.ReadFile(filepath.Join(repoDir, "range.go"))
	if err != nil {
		t.Fatalf("read range.go: %v", err)
	}
	if !strings.Contains(string(content), "v >= low && v <= high") {
		t.Fatalf("range.go missing inclusive fix:\n%s", string(content))
	}
}

func TestGrokV15FakeDirectReportJSONContract(t *testing.T) {
	argvLog := installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "report_direct")

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": fakeGrokRawPromptCanary,
		"engine_opts": map[string]any{
			"grok-worker-report-schema": "agent-mux.worker-report.v1",
			"sandbox":                   "workspace",
		},
	}, 20*time.Second)

	if result.Status != "completed" {
		t.Fatalf("status=%q, want completed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	assertNoGrokV15PrivateLeak(t, result.RawStdout)
	assertNoGrokV15PrivateLeak(t, result.RawStderr)
	if !strings.Contains(result.Response, "Status: done") || !strings.Contains(result.Response, "Direct report parsed.") {
		t.Fatalf("response missing rendered worker report:\n%s", result.Response)
	}

	raw := requireGrokStdoutObject(t, result)
	assertGrokV15PublicArtifacts(t, raw, result.ArtifactDir)
	workerReport := readArtifactString(t, result.ArtifactDir, "worker_report.json")
	assertNoGrokV15PrivateLeak(t, []byte(workerReport))
	if !strings.Contains(workerReport, `"schema":"agent-mux.worker-report.v1"`) || !strings.Contains(workerReport, `"status":"done"`) {
		t.Fatalf("worker_report.json missing schema/status: %s", workerReport)
	}
	for _, want := range []string{"<redacted-grok-private>", "<redacted-token>", "~/.grok/<private>", "<redacted-private-artifact>", "<redacted-path>"} {
		if !strings.Contains(workerReport, want) {
			t.Fatalf("worker_report.json missing redaction marker %q: %s", want, workerReport)
		}
	}

	dispatchID, ok := jsonStringField(raw, "dispatch_id")
	if !ok || dispatchID == "" {
		t.Fatalf("stdout dispatch_id missing: %v", raw)
	}
	resultJSON := dispatchWithFlags(t, binaryPath, []string{"result", dispatchID, "--json"}, 10*time.Second)
	if resultJSON.ExitCode != 0 {
		t.Fatalf("result command exit=%d\nstdout=%s\nstderr=%s", resultJSON.ExitCode, resultJSON.RawStdout, resultJSON.RawStderr)
	}
	assertNoGrokV15PrivateLeak(t, resultJSON.RawStdout)
	artifactJSON := dispatchWithFlags(t, binaryPath, []string{"result", dispatchID, "--json", "--artifacts"}, 10*time.Second)
	if artifactJSON.ExitCode != 0 {
		t.Fatalf("result --artifacts exit=%d\nstdout=%s\nstderr=%s", artifactJSON.ExitCode, artifactJSON.RawStdout, artifactJSON.RawStderr)
	}
	assertNoGrokV15PrivateLeak(t, artifactJSON.RawStdout)
	artifactRaw, err := parseJSONObject(artifactJSON.RawStdout, "grok v1.5 artifact list")
	if err != nil {
		t.Fatalf("parse artifact list: %v\nstdout=%s", err, artifactJSON.RawStdout)
	}
	assertGrokV15PublicArtifacts(t, artifactRaw, result.ArtifactDir)

	recoveryCtx, err := muxdispatch.RecoverDispatch(dispatchID)
	if err != nil {
		t.Fatalf("RecoverDispatch: %v", err)
	}
	recoveryPrompt := muxdispatch.BuildRecoveryPrompt(recoveryCtx, "")
	assertNoGrokV15PrivateLeak(t, []byte(recoveryPrompt))
	if !strings.Contains(recoveryPrompt, filepath.Join(result.ArtifactDir, "worker_report.json")) {
		t.Fatalf("recovery prompt missing public worker_report.json: %q", recoveryPrompt)
	}

	initial := lastFakeGrokInvocation(t, readFakeGrokLog(t, argvLog))
	for _, want := range []string{
		"output_format=json",
		"prompt_file=" + filepath.Join(result.ArtifactDir, "grok_prompt.md"),
		"json_schema={",
		"sandbox=workspace",
		"max_turns=",
	} {
		if !strings.Contains(initial, want) {
			t.Fatalf("v1.5 report invocation missing %q:\n%s", want, initial)
		}
	}
	if strings.Contains(initial, "prompt_json="+fakeGrokRawPromptCanary) || strings.Contains(initial, "prompt_json=[") {
		t.Fatalf("v1.5 report invocation leaked prompt JSON through argv:\n%s", initial)
	}
}

func TestGrokV15FakeWrapperReportJSONContract(t *testing.T) {
	argvLog := installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "report_wrapper")

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": fakeGrokRawPromptCanary,
		"engine_opts": map[string]any{
			"grok-worker-report-schema": "agent-mux.worker-report.v1",
		},
	}, 20*time.Second)

	if result.Status != "completed" {
		t.Fatalf("status=%q, want completed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	assertNoGrokV15PrivateLeak(t, result.RawStdout)
	if !strings.Contains(result.Response, "Status: blocked") || !strings.Contains(result.Response, "Wrapper report parsed.") {
		t.Fatalf("response missing wrapped report details:\n%s", result.Response)
	}
	raw := requireGrokStdoutObject(t, result)
	sessionID := resultSessionID(raw)
	if !grokUUIDPattern.MatchString(sessionID) {
		t.Fatalf("session_id=%q, want UUID\nstdout=%s", sessionID, result.RawStdout)
	}
	assertGrokV15PublicArtifacts(t, raw, result.ArtifactDir)

	workerReport := readArtifactString(t, result.ArtifactDir, "worker_report.json")
	assertNoGrokV15PrivateLeak(t, []byte(workerReport))
	if !strings.Contains(workerReport, `"status":"blocked"`) {
		t.Fatalf("worker_report.json missing blocked status: %s", workerReport)
	}

	initial := lastFakeGrokInvocation(t, readFakeGrokLog(t, argvLog))
	for _, want := range []string{"output_format=json", "prompt_file=" + filepath.Join(result.ArtifactDir, "grok_prompt.md"), "json_schema={"} {
		if !strings.Contains(initial, want) {
			t.Fatalf("wrapper report invocation missing %q:\n%s", want, initial)
		}
	}
	if strings.Contains(initial, "prompt_json=[") {
		t.Fatalf("wrapper report invocation leaked prompt JSON through argv:\n%s", initial)
	}
}

func TestGrokV15FakeWrapperThoughtCanaryContract(t *testing.T) {
	installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "report_wrapper_thought")

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": fakeGrokRawPromptCanary,
		"engine_opts": map[string]any{
			"grok-worker-report-schema": "agent-mux.worker-report.v1",
		},
	}, 20*time.Second)

	if result.Status != "completed" {
		t.Fatalf("status=%q, want completed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	assertNoGrokV15PrivateLeak(t, result.RawStdout)
	workerReport := readArtifactString(t, result.ArtifactDir, "worker_report.json")
	assertNoGrokV15PrivateLeak(t, []byte(workerReport))
	if strings.Contains(result.Response, fakeGrokWrapperThoughtCanary) || strings.Contains(workerReport, fakeGrokWrapperThoughtCanary) {
		t.Fatalf("wrapper thought canary leaked\nresponse=%s\nworker_report=%s", result.Response, workerReport)
	}
}

func TestGrokV15FakeInvalidReportJSONFailsContract(t *testing.T) {
	installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "report_invalid")

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": fakeGrokRawPromptCanary,
		"engine_opts": map[string]any{
			"grok-worker-report-schema": "agent-mux.worker-report.v1",
		},
	}, 20*time.Second)

	if result.Status != "failed" {
		t.Fatalf("status=%q, want failed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	if result.ErrorCode != "output_parse_error" {
		t.Fatalf("error_code=%q, want output_parse_error\nstdout=%s", result.ErrorCode, result.RawStdout)
	}
	if _, err := os.Stat(filepath.Join(result.ArtifactDir, "worker_report.json")); !os.IsNotExist(err) {
		t.Fatalf("worker_report.json exists after invalid report or stat failed unexpectedly: %v", err)
	}
	assertNoGrokV15PrivateLeak(t, result.RawStdout)
}

func TestGrokV15FakeMultilineJSONBuffersContract(t *testing.T) {
	installFakeGrok(t)
	t.Setenv("GROK_FAKE_MODE", "report_multiline")

	result := dispatchFakeGrok(t, map[string]any{
		"prompt": fakeGrokRawPromptCanary,
		"engine_opts": map[string]any{
			"grok-worker-report-schema": "agent-mux.worker-report.v1",
		},
	}, 20*time.Second)

	if result.Status != "completed" {
		t.Fatalf("status=%q, want completed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
	}
	if !strings.Contains(result.Response, "Status: done") || !strings.Contains(result.Response, "pretty multiline JSON parsed") {
		t.Fatalf("response missing buffered multiline report:\n%s", result.Response)
	}
	assertNoGrokV15PrivateLeak(t, result.RawStdout)
	workerReport := readArtifactString(t, result.ArtifactDir, "worker_report.json")
	assertNoGrokV15PrivateLeak(t, []byte(workerReport))
	if !strings.Contains(workerReport, `"status":"done"`) {
		t.Fatalf("worker_report.json missing done status: %s", workerReport)
	}
}

func TestGrokFutureRawNativeKeysRejectBeforeSpawnContract(t *testing.T) {
	argvLog := installFakeGrok(t)
	keys := []string{
		"prompt-json",
		"json-schema",
		"tools",
		"attachments",
		"image-generation",
		"web-search",
		"x-search",
		"memory",
		"subagents",
		"mcp",
		"plugin",
		"trace",
		"export",
		"grok-session-id",
		"some-future-grok-key",
	}

	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			result := dispatchFakeGrok(t, map[string]any{
				"prompt": "Rejected future Grok feature must not spawn fake.",
				"engine_opts": map[string]any{
					key: true,
				},
			}, 20*time.Second)
			if result.Status != "failed" {
				t.Fatalf("status=%q, want failed\nstdout=%s\nstderr=%s", result.Status, result.RawStdout, result.RawStderr)
			}
			if result.ErrorCode != "unsafe_engine_option" {
				t.Fatalf("error_code=%q, want unsafe_engine_option for %s\nstdout=%s", result.ErrorCode, key, result.RawStdout)
			}
			if !strings.Contains(result.ErrorMessage, key) {
				t.Fatalf("error message %q missing rejected key %q\nstdout=%s", result.ErrorMessage, key, result.RawStdout)
			}
			assertNoGrokV15PrivateLeak(t, result.RawStdout)
			if blocks := fakeGrokInvocationBlocks(readFakeGrokLogIfExists(t, argvLog)); len(blocks) != 0 {
				t.Fatalf("fake Grok spawned for rejected key %q:\n%s", key, strings.Join(blocks, "\n---\n"))
			}
		})
	}
}

func installFakeGrok(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	argvLog := filepath.Join(t.TempDir(), "grok-argv.log")
	script := `#!/usr/bin/env bash
set -euo pipefail

cwd_arg=""
prompt_file=""
prompt_json=""
json_schema=""
debug_file=""
session_id=""
resume_id=""
model=""
output_format=""
sandbox=""
max_turns=""
always_approve=false
no_subagents=false
no_memory=false
no_auto_update=false
no_alt_screen=false
disable_web_search=false

while [[ $# -gt 0 ]]; do
  case "$1" in
    --cwd)
      cwd_arg="${2:-}"
      shift 2
      ;;
    --prompt-file)
      prompt_file="${2:-}"
      shift 2
      ;;
    --prompt-json)
      prompt_json="${2:-}"
      shift 2
      ;;
    --json-schema)
      json_schema="${2:-}"
      shift 2
      ;;
    --debug-file)
      debug_file="${2:-}"
      shift 2
      ;;
    --session-id)
      session_id="${2:-}"
      shift 2
      ;;
    --resume)
      resume_id="${2:-}"
      shift 2
      ;;
    --model)
      model="${2:-}"
      shift 2
      ;;
    --output-format)
      output_format="${2:-}"
      shift 2
      ;;
    --sandbox)
      sandbox="${2:-}"
      shift 2
      ;;
    --max-turns)
      max_turns="${2:-}"
      shift 2
      ;;
    --always-approve)
      always_approve=true
      shift
      ;;
    --no-subagents)
      no_subagents=true
      shift
      ;;
    --no-memory)
      no_memory=true
      shift
      ;;
    --no-auto-update)
      no_auto_update=true
      shift
      ;;
    --no-alt-screen)
      no_alt_screen=true
      shift
      ;;
    --disable-web-search)
      disable_web_search=true
      shift
      ;;
    *)
      shift
      ;;
  esac
done

artifact_dir=""
if [[ -n "$prompt_file" ]]; then
  artifact_dir="$(dirname "$prompt_file")"
elif [[ -n "$debug_file" ]]; then
  artifact_dir="$(dirname "$debug_file")"
fi

if [[ -n "$debug_file" ]]; then
  mkdir -p "$(dirname "$debug_file")"
  printf 'debug secret %s\n' "${GROK_FAKE_DEBUG_SECRET:-PRIVATE_GROK_DEBUG_SHOULD_NOT_LEAK}" >"$debug_file"
fi

if [[ -n "$artifact_dir" ]]; then
  printf 'private inspect secret\n' >"${artifact_dir}/grok_private_inspect.json"
fi

if [[ -n "${GROK_FAKE_ARGV_LOG:-}" ]]; then
  {
    printf 'BEGIN\n'
    printf 'cwd=%s\n' "$cwd_arg"
    printf 'prompt_file=%s\n' "$prompt_file"
    printf 'prompt_json=%s\n' "$prompt_json"
    printf 'json_schema=%s\n' "$json_schema"
    printf 'debug_file=%s\n' "$debug_file"
    printf 'session_id=%s\n' "$session_id"
    printf 'resume=%s\n' "$resume_id"
    printf 'model=%s\n' "$model"
    printf 'output_format=%s\n' "$output_format"
    printf 'sandbox=%s\n' "$sandbox"
    printf 'max_turns=%s\n' "$max_turns"
    printf 'always_approve=%s\n' "$always_approve"
    printf 'no_subagents=%s\n' "$no_subagents"
    printf 'no_memory=%s\n' "$no_memory"
    printf 'no_auto_update=%s\n' "$no_auto_update"
    printf 'no_alt_screen=%s\n' "$no_alt_screen"
    printf 'disable_web_search=%s\n' "$disable_web_search"
    printf 'prompt<<EOF\n'
    if [[ -n "$prompt_file" && -f "$prompt_file" ]]; then
      cat "$prompt_file"
    fi
    printf '\nEOF\n'
    printf 'prompt_json_payload<<EOF\n'
    printf '%s\n' "$prompt_json"
    printf 'EOF\n'
  } >>"${GROK_FAKE_ARGV_LOG}"
fi

emit_json() {
  printf '%s\n' "$1"
}

require_report_args() {
  if [[ -z "$prompt_file" || -z "$json_schema" || "$output_format" != "json" ]]; then
    emit_json '{"type":"error","message":"report mode missing --prompt-file, --json-schema, or --output-format json"}'
    exit 1
  fi
  if [[ -n "$prompt_json" ]]; then
    emit_json '{"type":"error","message":"report mode unexpectedly received --prompt-json"}'
    exit 1
  fi
}

emit_wrapper_report() {
  local status="$1"
  local summary="$2"
  local thought="${3:-}"
  python3 - "$sid" "$status" "$summary" "$thought" <<'PY'
import json
import sys

sid, status, summary, thought = sys.argv[1:5]
report = {
    "schema": "agent-mux.worker-report.v1",
    "status": status,
    "summary": summary,
    "done": [],
    "found": ["Wrapper report parsed."],
    "evidence": [{"kind": "manual", "value": "fake wrapper", "result": "passed"}],
    "blocked": ["Need operator input."] if status == "blocked" else [],
    "next": ["Continue after input."] if status == "blocked" else [],
    "files_changed": [],
    "artifacts": ["worker_report.json"],
    "verification": [],
}
wrapper = {
    "text": json.dumps(report, separators=(",", ":")),
    "sessionId": sid,
    "requestId": "fake-report-wrapper",
    "stopReason": "EndTurn",
}
if thought:
    wrapper["thought"] = thought
print(json.dumps(wrapper, separators=(",", ":")))
PY
}

sid="${session_id:-661e8400-e29b-41d4-a716-446655440001}"
if [[ -n "$resume_id" ]]; then
  case "${GROK_FAKE_RESUME_MODE:-success}" in
    missing)
      emit_json '{"type":"error","code":"resume_session_not_found","message":"Grok session not found for resume."}'
      exit 1
      ;;
    *)
      emit_json '{"type":"thought","data":"PRIVATE_GROK_THOUGHT_SHOULD_NOT_LEAK"}'
      emit_json "{\"type\":\"text\",\"data\":\"${GROK_FAKE_RESUME_RESPONSE:-GROK_RESUME_OK}\"}"
      emit_json "{\"type\":\"end\",\"stopReason\":\"EndTurn\",\"sessionId\":\"${resume_id}\",\"requestId\":\"fake-resume-request\"}"
      exit 0
      ;;
  esac
fi

case "${GROK_FAKE_MODE:-success}" in
  empty)
    exit 0
    ;;
  text_only)
    emit_json '{"type":"text","data":"GROK_TEXT_ONLY_PARTIAL"}'
    exit 0
    ;;
  malformed)
    printf '{not valid json\n'
    exit 0
    ;;
  json_error)
    emit_json '{"type":"error","code":"model_not_found","message":"unknown model id. Run grok models to see available models. PRIVATE_GROK_ERROR_SHOULD_NOT_LEAK"}'
    exit 1
    ;;
  refusal)
    emit_json '{"type":"text","data":"GROK_REFUSAL"}'
    emit_json "{\"type\":\"end\",\"stopReason\":\"refusal\",\"sessionId\":\"${sid}\"}"
    exit 0
    ;;
  provider_error)
    emit_json '{"type":"error","message":"provider temporarily unavailable; diagnostic xox-token-should-be-sanitized"}'
    exit 1
    ;;
  auth)
    emit_json '{"type":"error","message":"not logged in; check ~/.grok/auth.json, ~/.grok/user-settings.json, or sk-grok-fake-secret"}'
    exit 1
    ;;
  max_turns)
    emit_json '{"type":"text","data":"GROK_PARTIAL_BEFORE_MAX_TURNS"}'
    emit_json '{"type":"max_turns_reached","message":"max turns reached"}'
    exit 1
    ;;
  permission_prompt)
    if [[ "$always_approve" == "true" && "$sandbox" == "workspace" ]]; then
      emit_json "{\"type\":\"text\",\"data\":\"${GROK_FAKE_PERMISSION_RESPONSE:-GROK_PERMISSION_OK}\"}"
      emit_json "{\"type\":\"end\",\"stopReason\":\"EndTurn\",\"sessionId\":\"${sid}\",\"requestId\":\"fake-permission-request\"}"
      exit 0
    fi
    printf 'approval required: PRIVATE_GROK_PERMISSION_SHOULD_NOT_LEAK\n' >&2
    trap 'exit 0' TERM INT
    while true; do sleep 0.1; done
    ;;
  permission_hang)
    touch "${GROK_FAKE_READY:?GROK_FAKE_READY required}"
    printf 'permission prompt secret PRIVATE_GROK_PERMISSION_SHOULD_NOT_LEAK\n' >&2
    trap 'exit 0' TERM INT
    while true; do sleep 0.1; done
    ;;
  block|sigterm)
    emit_json '{"type":"thought","data":"PRIVATE_GROK_THOUGHT_SHOULD_NOT_LEAK"}'
    touch "${GROK_FAKE_READY:?GROK_FAKE_READY required}"
    trap 'if [[ -n "${GROK_FAKE_TERM_MARKER:-}" ]]; then touch "${GROK_FAKE_TERM_MARKER}"; fi; exit 0' TERM INT
    while true; do sleep 0.1; done
    ;;
  thought)
    emit_json '{"type":"thought","data":"PRIVATE_GROK_THOUGHT_SHOULD_NOT_LEAK"}'
    emit_json "{\"type\":\"text\",\"data\":\"${GROK_FAKE_THOUGHT_PUBLIC_RESPONSE:-GROK_PUBLIC_ONLY}\"}"
    emit_json "{\"type\":\"end\",\"stopReason\":\"EndTurn\",\"sessionId\":\"${sid}\",\"requestId\":\"fake-thought-request\"}"
    ;;
  coding_edit)
    if [[ -z "$cwd_arg" || ! -f "${cwd_arg}/range.go" ]]; then
      emit_json '{"type":"error","code":"workspace_not_found","message":"coding edit fixture not found."}'
      exit 1
    fi
    python3 - "$cwd_arg/range.go" <<'PY'
import pathlib
import sys

path = pathlib.Path(sys.argv[1])
text = path.read_text()
text = text.replace("v > low && v < high", "v >= low && v <= high")
path.write_text(text)
PY
    emit_json '{"type":"thought","data":"PRIVATE_GROK_THOUGHT_SHOULD_NOT_LEAK"}'
    emit_json '{"type":"text","data":"GROK_CODE_EDIT_OK"}'
    emit_json "{\"type\":\"end\",\"stopReason\":\"EndTurn\",\"sessionId\":\"${sid}\",\"requestId\":\"fake-code-edit-request\"}"
    ;;
  report_direct)
    require_report_args
    cat <<'JSON'
{"schema":"agent-mux.worker-report.v1","status":"done","summary":"Direct report parsed with PRIVATE_GROK_REPORT_SHOULD_NOT_LEAK token=sk-reportsecret123456 and ~/.grok/auth.json.","done":["Direct report parsed.","Kept grok_prompt.json private."],"found":["Report status is task-semantic."],"evidence":[{"kind":"command","value":"go test -tags axeval ./tests/axeval","result":"passed with PRIVATE_GROK_REPORT_SHOULD_NOT_LEAK and xox-reportsecret123456"}],"blocked":[],"next":["Inspect worker_report.json."],"files_changed":["grok_prompt.json","/etc/passwd"],"artifacts":["worker_report.json","grok_prompt.json"],"verification":[{"command":"go test -tags axeval ./tests/axeval","status":"passed","output_summary":"ok"}]}
JSON
    ;;
  report_wrapper)
    require_report_args
    emit_wrapper_report "blocked" "Wrapper report parsed."
    ;;
  report_wrapper_thought)
    require_report_args
    emit_wrapper_report "done" "Wrapper report parsed with thought canary." "PRIVATE_GROK_WRAPPER_THOUGHT_SHOULD_NOT_LEAK"
    ;;
  report_invalid)
    require_report_args
    emit_json '{"schema":"agent-mux.worker-report.v1","status":"done","done":[],"found":[],"evidence":[],"blocked":[],"next":[]}'
    ;;
  report_multiline)
    require_report_args
    printf '{\n'
    printf '  "schema": "agent-mux.worker-report.v1",\n'
    printf '  "status": "done",\n'
    printf '  "summary": "pretty multiline JSON parsed",\n'
    printf '  "done": [], "found": [], "evidence": [], "blocked": [], "next": []\n'
    printf '}\n'
    ;;
  *)
    emit_json '{"type":"thought","data":"PRIVATE_GROK_THOUGHT_SHOULD_NOT_LEAK"}'
    emit_json '{"type":"text","data":"GROK_"}'
    emit_json '{"type":"text","data":"STREAM_OK"}'
    emit_json "{\"type\":\"end\",\"stopReason\":\"EndTurn\",\"sessionId\":\"${sid}\",\"requestId\":\"fake-request\"}"
    ;;
esac
`
	path := filepath.Join(dir, "grok")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake grok: %v", err)
	}
	t.Setenv("GROK_FAKE_ARGV_LOG", argvLog)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return argvLog
}

func writeFile(t *testing.T, path string, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func runRepoCommand(t *testing.T, dir string, name string, args ...string) {
	t.Helper()
	_ = runRepoCommandOutput(t, dir, name, args...)
}

func runRepoCommandOutput(t *testing.T, dir string, name string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s %s failed: %v\nstdout=%s\nstderr=%s", name, strings.Join(args, " "), err, stdout.String(), stderr.String())
	}
	return stdout.String()
}

func dispatchFakeGrok(t *testing.T, overrides map[string]any, wallClock time.Duration) Result {
	t.Helper()
	artifactDir := t.TempDir()
	spec := map[string]any{
		"engine":       "grok",
		"model":        fakeGrokModel,
		"prompt":       "Run fake Grok contract.",
		"cwd":          t.TempDir(),
		"artifact_dir": artifactDir,
		"timeout_sec":  5,
		"skip_skills":  true,
	}
	for key, value := range overrides {
		spec[key] = value
	}
	if _, ok := spec["artifact_dir"]; !ok {
		spec["artifact_dir"] = artifactDir
	}
	artifactDir, _ = spec["artifact_dir"].(string)
	if artifactDir == "" {
		t.Fatalf("artifact_dir override must be a non-empty string")
	}
	specJSON, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal grok dispatch spec: %v", err)
	}

	if wallClock == 0 {
		wallClock = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), wallClock)
	defer cancel()

	cmd := exec.CommandContext(ctx, binaryPath, "--stdin", "--yes")
	cmd.Stdin = bytes.NewReader(specJSON)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	runErr := cmd.Run()
	duration := time.Since(start)
	exitCode := 0
	if runErr != nil {
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	result := Result{
		ArtifactDir: artifactDir,
		Duration:    duration,
		ExitCode:    exitCode,
		RawStdout:   stdout.Bytes(),
		RawStderr:   stderr.Bytes(),
		Events:      parseEvents(artifactDir),
	}
	if raw, err := parseJSONObject(stdout.Bytes(), "grok dispatch stdout"); err == nil {
		if status, ok := jsonStringField(raw, "status"); ok {
			result.Status = status
		}
		if response, ok := jsonStringField(raw, "response"); ok {
			result.Response = response
		}
		if errObj, err := jsonObjectField(raw, "error"); err == nil {
			if code, ok := jsonStringField(errObj, "code"); ok {
				result.ErrorCode = code
			}
			if msg, ok := jsonStringField(errObj, "message"); ok {
				result.ErrorMessage = msg
			}
		}
	} else {
		result.Status = "parse_error"
		result.ErrorMessage = err.Error()
	}
	return result
}

func startGrokAsyncFake(t *testing.T, artifactDir, prompt string) (*exec.Cmd, string, *bytes.Buffer) {
	t.Helper()
	args := []string{
		"--async",
		"--engine", "grok",
		"--model", fakeGrokModel,
		"--skip-skills",
		"--yes",
		"--cwd", t.TempDir(),
		"--artifact-dir", artifactDir,
		"--timeout", "20",
		"--sandbox", "workspace",
		prompt,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, binaryPath, args...)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start async grok dispatch: %v", err)
	}

	reader := bufio.NewReader(stdoutPipe)
	ackLine, err := reader.ReadBytes('\n')
	if err != nil {
		_ = cmd.Wait()
		t.Fatalf("read async ack: %v\nstderr=%s", err, stderr.String())
	}
	ackRaw, err := parseJSONObject(bytes.TrimSpace(ackLine), "grok async ack")
	if err != nil {
		_ = cmd.Wait()
		t.Fatalf("parse async ack: %v\nack=%s\nstderr=%s", err, string(ackLine), stderr.String())
	}
	if kind, _ := jsonStringField(ackRaw, "kind"); kind != "async_started" {
		_ = cmd.Wait()
		t.Fatalf("kind=%q, want async_started\nack=%s\nstderr=%s", kind, string(ackLine), stderr.String())
	}
	dispatchID, ok := jsonStringField(ackRaw, "dispatch_id")
	if !ok || dispatchID == "" {
		_ = cmd.Wait()
		t.Fatalf("dispatch_id missing from ack: %s", string(ackLine))
	}
	_ = stdoutPipe.Close()
	return cmd, dispatchID, stderr
}

func requireGrokStdoutObject(t *testing.T, result Result) map[string]any {
	t.Helper()
	raw, err := stdoutJSONObject(result)
	if err != nil {
		t.Fatalf("parse stdout: %v\nstdout=%s\nstderr=%s", err, result.RawStdout, result.RawStderr)
	}
	return raw
}

func assertNoGrokPrivateLeak(t *testing.T, data []byte) {
	t.Helper()
	text := string(data)
	for _, forbidden := range []string{
		fakeGrokThoughtSecret,
		"PRIVATE_GROK_DEBUG_SHOULD_NOT_LEAK",
		"PRIVATE_GROK_ERROR_SHOULD_NOT_LEAK",
		"PRIVATE_GROK_PERMISSION_SHOULD_NOT_LEAK",
		"xox-token-should-be-sanitized",
		"auth.json",
		"user-settings.json",
		"sk-grok-fake-secret",
		"private inspect secret",
	} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("public output leaked %q:\n%s", forbidden, text)
		}
	}
}

func assertNoGrokV15PrivateLeak(t *testing.T, data []byte) {
	t.Helper()
	assertNoGrokPrivateLeak(t, data)
	text := string(data)
	for _, forbidden := range []string{
		fakeGrokRawPromptCanary,
		fakeGrokReportCanary,
		fakeGrokWrapperThoughtCanary,
		"PRIVATE_GROK_",
		"sk-reportsecret123456",
		"xox-reportsecret123456",
		"~/.grok/auth.json",
		"grok_prompt.json",
		"grok_resume_1.json",
	} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("public v1.5 output leaked %q:\n%s", forbidden, text)
		}
	}
}

func assertGrokPrivateArtifactsExcluded(t *testing.T, raw map[string]any) {
	t.Helper()
	artifacts, ok := raw["artifacts"].([]any)
	if !ok {
		t.Fatalf("artifacts missing or not array: %v", raw["artifacts"])
	}
	joined := fmt.Sprint(artifacts)
	for _, forbidden := range []string{
		"grok_prompt.md",
		"grok_prompt.json",
		"grok_resume_",
		"grok_session.json",
		"grok.debug.log",
		"grok_private_inspect.json",
		"grok.stderr",
		"grok.stdout",
		"grok-export.md",
		"grok-trace.tar.gz",
		"auth.json",
		"config.toml",
		"models_cache.json",
		"token-bearing.log",
	} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("public artifacts leaked private Grok artifact %q: %s", forbidden, joined)
		}
	}
}

func assertGrokV15PublicArtifacts(t *testing.T, raw map[string]any, artifactDir string) {
	t.Helper()
	artifacts, ok := raw["artifacts"].([]any)
	if !ok {
		t.Fatalf("artifacts missing or not array: %v", raw["artifacts"])
	}
	joined := fmt.Sprint(artifacts)
	assertNoGrokV15PrivateLeak(t, []byte(joined))
	want := filepath.Join(artifactDir, "worker_report.json")
	if !strings.Contains(joined, want) {
		t.Fatalf("public artifacts missing worker_report.json %q: %s", want, joined)
	}
	for _, forbidden := range []string{"grok_prompt.json", "grok_resume_1.json", "grok_prompt.md", fakeGrokRawPromptCanary} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("public artifacts leaked %q: %s", forbidden, joined)
		}
	}
}

func readArtifactString(t *testing.T, artifactDir, filename string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(artifactDir, filename))
	if err != nil {
		t.Fatalf("read artifact %s: %v", filename, err)
	}
	return string(data)
}

func readFakeGrokLogIfExists(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatalf("read fake grok argv log: %v", err)
	}
	return string(data)
}

func readFakeGrokLog(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fake grok argv log: %v", err)
	}
	return string(data)
}

func fakeGrokInvocationBlocks(logText string) []string {
	parts := strings.Split(logText, "BEGIN\n")
	blocks := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			blocks = append(blocks, part)
		}
	}
	return blocks
}

func lastFakeGrokInvocation(t *testing.T, logText string) string {
	t.Helper()
	blocks := fakeGrokInvocationBlocks(logText)
	if len(blocks) == 0 {
		t.Fatalf("fake grok argv log has no invocations:\n%s", logText)
	}
	return blocks[len(blocks)-1]
}

func resultSessionID(raw map[string]any) string {
	if sessionID, ok := jsonStringField(raw, "session_id"); ok && strings.TrimSpace(sessionID) != "" {
		return sessionID
	}
	if metadata, err := jsonObjectField(raw, "metadata"); err == nil {
		if sessionID, ok := jsonStringField(metadata, "session_id"); ok {
			return sessionID
		}
	}
	return ""
}
