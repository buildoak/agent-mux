//go:build axeval

package axeval

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/buildoak/agent-mux/internal/types"
)

// All fixtures are synthetic. The provider PATH contains only the fake
// executable and no shell command from a simulated event actually runs.
func installModernFakeCodex(t *testing.T, version string) string {
	t.Helper()
	log := installFakeCodex(t)
	t.Setenv("CODEX_FAKE_VERSION", version)
	t.Setenv("CODEX_FAKE_CATALOG", `{"models":[
		{"slug":"gpt-6.3-astra","visibility":"list","supported_reasoning_levels":["high","ultra","persistent"]},
		{"slug":"gpt-5.6-sol","visibility":"hide","supported_reasoning_levels":["high","ultra"]}
	]}`)
	return log
}

func fakeCodexDispatch(t *testing.T, stream string) types.DispatchResult {
	t.Helper()
	t.Setenv("CODEX_FAKE_STREAM", stream)
	run := dispatchWithFlags(t, binaryPath, []string{"--yes", "-E", "codex", "-m", "gpt-6.3-astra", "-e", "persistent", "--codex-leaf", "--sandbox", "read-only", "-C", t.TempDir(), "-t", "5", "Read fixture."}, 15*time.Second)
	var result types.DispatchResult
	if err := json.Unmarshal(run.RawStdout, &result); err != nil || run.ExitCode != 0 || result.SchemaVersion != 1 {
		t.Fatalf("dispatch exit=%d err=%v stdout=%s stderr=%s", run.ExitCode, err, run.RawStdout, run.RawStderr)
	}
	return result
}

func TestCodexFakeModernGoalTurns(t *testing.T) {
	for _, version := range []string{"0.177.3", "0.178.0"} {
		t.Run(version, func(t *testing.T) {
			installModernFakeCodex(t, version)
			stream := `{"type":"thread.started","thread_id":"thread_fake_astra"}
{"type":"turn.started"}
{"type":"item.completed","item":{"type":"agent_message","phase":"commentary","text":"Working."}}
{"type":"item.started","item":{"id":"c","type":"command_execution","command":"pwd","status":"in_progress"}}
{"type":"item.completed","item":{"id":"c","type":"command_execution","command":"pwd","status":"completed","exit_code":0}}
{"type":"item.completed","item":{"type":"file_change","changes":[{"path":"rejected.go"}],"status":"failed"}}
{"type":"item.completed","item":{"type":"agent_message","phase":"final_answer","text":"Initial result"}}
{"type":"turn.completed","usage":{"input_tokens":20,"cached_input_tokens":8,"cache_write_input_tokens":4,"output_tokens":10,"reasoning_output_tokens":2}}
{"type":"turn.started"}
{"type":"error","message":"Retrying"}
`
			lastUsage := `{"input_tokens":25,"cached_input_tokens":10,"cache_write_input_tokens":5,"output_tokens":13,"reasoning_output_tokens":3}`
			tools := []string{"command_execution"}
			if version == "0.178.0" {
				stream += `{"type":"item.completed","item":{"id":"w","type":"error","severity":"warning","message":"Notice"}}
{"type":"item.started","item":{"id":"a","type":"tool_call","tool":"exec"}}
{"type":"item.completed","item":{"id":"b","type":"tool_call","tool":"tool_search"}}
{"type":"item.completed","item":{"id":"a","type":"tool_call","tool":"exec"}}
{"type":"item.completed","item":{"id":"d","type":"function_call_output","name":"unrelated"}}
`
				lastUsage = `{"input_tokens":5,"cached_input_tokens":2,"cache_write_input_tokens":1,"output_tokens":3,"reasoning_output_tokens":1}`
				tools = append(tools, "exec", "tool_search")
			}
			stream += `{"type":"item.completed","item":{"type":"agent_message","phase":"final_answer","text":"Done."}}
{"type":"turn.completed","usage":` + lastUsage + "}"
			result := fakeCodexDispatch(t, stream)
			if result.Status != types.StatusCompleted || result.Response != "Done." || result.Error != nil {
				t.Fatalf("unexpected result = %+v", result)
			}
			meta := result.Metadata
			if meta == nil || meta.Turns != 2 || meta.SessionID != "thread_fake_astra" || meta.Model != "gpt-6.3-astra" || meta.Effort != "persistent" {
				t.Fatalf("metadata = %+v", meta)
			}
			if meta.Tokens == nil || *meta.Tokens != (types.TokenUsage{Input: 25, CacheRead: 10, CacheWrite: 5, Output: 13, Reasoning: 3}) {
				t.Fatalf("usage = %+v", meta.Tokens)
			}
			act := result.Activity
			if act == nil || !slices.Equal(act.ToolCalls, tools) || !slices.Equal(act.CommandsRun, []string{"pwd"}) || len(act.FilesChanged) != 0 {
				t.Fatalf("activity = %+v, want tools %v, one command, zero changes", act, tools)
			}
		})
	}
}

func TestCodexFakeModernIncompleteStreams(t *testing.T) {
	installModernFakeCodex(t, "0.178.0")
	for _, tc := range []struct{ name, stream, code string }{
		{"commentary", `{"type":"item.completed","item":{"type":"agent_message","phase":"commentary","text":"Working."}}
{"type":"turn.completed"}`, "missing_final_response"},
		{"partial", `{"type":"item.completed","item":{"type":"agent_message","phase":"partial_answer","text":"Part."}}
{"type":"turn.completed"}`, "missing_final_response"},
		{"interrupted", `{"type":"item.completed","item":{"type":"agent_message","phase":"final_answer","text":"Interrupted."}}`, "missing_final_response"},
		{"stale", `{"type":"item.completed","item":{"type":"agent_message","text":"Earlier."}}
{"type":"turn.completed"}
{"type":"turn.started"}
{"type":"item.completed","item":{"type":"reasoning","text":"Working."}}
{"type":"turn.completed"}`, "missing_final_response"},
		{"failed", `{"type":"turn.failed","error":{"message":"Fixture failed"}}`, "harness_failed"},
		{"error", `{"type":"error","message":"Fixture failed"}`, "harness_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := fakeCodexDispatch(t, "{\"type\":\"turn.started\"}\n"+tc.stream)
			if result.Status != types.StatusFailed || result.Response != "" || result.Error == nil || result.Error.Code != tc.code {
				t.Fatalf("incomplete stream accepted or misclassified = %+v, error = %+v", result, result.Error)
			}
		})
	}
}

func TestCodexFakeUnpinnedUsesVersionWithoutCatalogRefresh(t *testing.T) {
	installModernFakeCodex(t, "0.178.0")
	catalogLog := filepath.Join(t.TempDir(), "catalog.log")
	t.Setenv("CODEX_FAKE_CATALOG_LOG", catalogLog)
	t.Setenv("CODEX_FAKE_STREAM", `{"type":"turn.started"}
{"type":"item.completed","item":{"type":"agent_message","text":"First."}}
{"type":"turn.completed","usage":{"input_tokens":10}}
{"type":"turn.started"}
{"type":"item.completed","item":{"type":"agent_message","text":"Second."}}
{"type":"turn.completed","usage":{"input_tokens":5}}`)
	run := dispatchWithFlags(t, binaryPath, []string{"--yes", "-E", "codex", "-C", t.TempDir(), "work"}, 10*time.Second)
	var result types.DispatchResult
	if err := json.Unmarshal(run.RawStdout, &result); err != nil || result.Status != types.StatusCompleted || result.Response != "Second." || result.Metadata == nil || result.Metadata.Tokens == nil || result.Metadata.Tokens.Input != 15 {
		t.Fatalf("unpinned dispatch = %s, err=%v", run.RawStdout, err)
	}
	if _, err := os.Stat(catalogLog); !os.IsNotExist(err) {
		t.Fatalf("unpinned dispatch requested the catalog: %v", err)
	}
}

func TestCodexFakeStaleProfileHasNoAsyncAck(t *testing.T) {
	log := installModernFakeCodex(t, "0.178.0")
	profiles := filepath.Join(os.Getenv("HOME"), ".agent-mux", "prompts")
	if err := os.MkdirAll(profiles, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profiles, "old.md"), []byte("---\nengine: codex\nmodel: gpt-5.6-sol\neffort: ultra\n---\nRead only.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--async", "--yes", "-P", "old", "-C", t.TempDir(), "work"}
	run := dispatchWithFlags(t, binaryPath, args, 10*time.Second)
	var result types.DispatchResult
	if err := json.Unmarshal(run.RawStdout, &result); err != nil || result.Status != types.StatusFailed || result.Error == nil || result.Error.Code != "model_not_found" || !strings.Contains(result.Error.Hint, "gpt-6.3-astra") || strings.Contains(string(run.RawStdout), "async_started") {
		t.Fatalf("unexpected failure envelope %s, err=%v", run.RawStdout, err)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatalf("preflight reached provider exec: %v", err)
	}
	retry := dispatchWithFlags(t, binaryPath, []string{"preview", "-P", "old", "-m", "gpt-6.3-astra", "-C", t.TempDir(), "work"}, 10*time.Second)
	if retry.ExitCode != 0 || !strings.Contains(string(retry.RawStdout), `"kind":"preview"`) || !strings.Contains(string(retry.RawStdout), `"effort":"ultra"`) {
		t.Fatalf("preview with an explicit replacement failed: %s", retry.RawStdout)
	}
}

func TestCodexFakeAsyncResumeKeepsSettingsAndThread(t *testing.T) {
	log := installModernFakeCodex(t, "0.178.0")
	t.Setenv("CODEX_FAKE_WAIT_RESUME", "1")
	t.Setenv("CODEX_FAKE_STREAM", `{"type":"thread.started","thread_id":"thread_fake_astra"}
{"type":"turn.started"}
{"type":"item.completed","item":{"type":"agent_message","phase":"final_answer","text":"Resumed."}}
{"type":"turn.completed"}`)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binaryPath, "--async", "--yes", "-E", "codex", "-m", "gpt-6.3-astra", "-e", "persistent", "--codex-leaf", "--sandbox", "read-only", "-C", t.TempDir(), "-t", "10", "work")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()
	var ack struct {
		Kind string `json:"kind"`
		ID   string `json:"dispatch_id"`
		Dir  string `json:"artifact_dir"`
	}
	if err := json.NewDecoder(out).Decode(&ack); err != nil || ack.Kind != "async_started" || ack.ID == "" || ack.Dir == "" {
		t.Fatalf("startup ack = %+v, err=%v", ack, err)
	}
	if _, err := os.Stat(filepath.Join(ack.Dir, "host.pid")); err != nil {
		t.Fatal(err)
	}
	for {
		data, err := os.ReadFile(filepath.Join(ack.Dir, "status.json"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "thread_fake_astra") {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("thread did not arrive: %s", data)
		case <-time.After(20 * time.Millisecond):
		}
	}
	steer := dispatchWithFlags(t, binaryPath, []string{"steer", ack.ID, "redirect", "finish now"}, 5*time.Second)
	if steer.ExitCode != 0 {
		t.Fatalf("steer failed: %s", steer.RawStdout)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	result := dispatchWithFlags(t, binaryPath, []string{"result", "--json", "--no-wait", ack.ID}, 5*time.Second)
	if result.ExitCode != 0 || result.Response != "Resumed." {
		t.Fatalf("result: %s", result.RawStdout)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	argv := string(data)
	for _, want := range []string{"arg=-m\narg=gpt-6.3-astra\n", "arg=-c\narg=model_reasoning_effort=persistent\n", "arg=-c\narg=agents.enabled=false\n", "arg=--json\n"} {
		if strings.Count(argv, want) != 2 {
			t.Errorf("missing paired setting %q in %s", want, argv)
		}
	}
	stdin, err := os.ReadFile(log + ".stdin")
	if err != nil || !strings.Contains(string(stdin), "finish now") || strings.Contains(argv, "finish now") {
		t.Fatalf("steering message did not move to finite stdin: %v", err)
	}
	for _, want := range []string{"arg=exec\narg=resume\n", "arg=thread_fake_astra\narg=-\n"} {
		if !strings.Contains(argv, want) {
			t.Errorf("resume missing %q in %s", want, argv)
		}
	}
}

func TestCodexFakeAXModelOverrideAndVerdicts(t *testing.T) {
	log := installModernFakeCodex(t, "0.178.0")
	t.Setenv("AX_EVAL_CODEX_MODEL", "")
	if got := axCodexModel(); got != "gpt-5.4-mini" {
		t.Fatalf("legacy model = %q", got)
	}
	t.Setenv("AX_EVAL_CODEX_MODEL", " gpt-6-luna ")
	t.Setenv("CODEX_FAKE_CATALOG", `{"models":[{"slug":"gpt-6-luna","visibility":"list","supported_reasoning_levels":["high"]}]}`)
	t.Setenv("CODEX_FAKE_STREAM", `{"type":"item.completed","item":{"type":"agent_message","text":"AX_L0_COMPLETED_OK"}}
{"type":"turn.completed"}`)
	if _, err := generateRealDispatchResult(t, binaryPath); err != nil {
		t.Fatal(err)
	}
	if _, err := generateFailedDispatchResult(t, binaryPath, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if got := dispatchAgentUnderTest(t, binaryPath, "Respond.", ""); got != "AX_L0_COMPLETED_OK" {
		t.Fatalf("agent response = %q", got)
	}
	t.Setenv("CODEX_FAKE_STREAM", `{"type":"item.completed","item":{"type":"agent_message","text":"{\"pass\":true,\"score\":1,\"reason\":\"ok\"}"}}
{"type":"turn.completed"}`)
	if verdict := axJudge(t, binaryPath, &AXMaterials{AgentResponse: "OK"}, "Check the fixture."); !verdict.Pass {
		t.Fatalf("judge = %+v", verdict)
	}
	if verdict := judge(t, binaryPath, "Respond.", "OK", "Check the fixture."); !verdict.Pass {
		t.Fatalf("legacy judge = %+v", verdict)
	}
	data, err := os.ReadFile(log)
	if err != nil || strings.Count(string(data), "arg=-m\narg=gpt-6-luna\n") != 4 {
		t.Fatalf("selected model missing from fixture, worker or judge (err=%v)", err)
	}
	t.Setenv("AX_EVAL_CODEX_MODEL", "unavailable")
	if _, err := generateRealDispatchResult(t, binaryPath); err == nil || !strings.Contains(err.Error(), "model_not_found") {
		t.Fatalf("preflight rejection was misread as a completed fixture: %v", err)
	}
	if _, err := completedAXResponse([]byte(`{"status":"timed_out","response":"partial verdict"}`)); err == nil {
		t.Fatal("partial response accepted as a verdict")
	}
}

func TestCodexFakeAXProfileRequestsUseStdinJSON(t *testing.T) {
	installModernFakeCodex(t, "0.178.0")
	t.Setenv("AX_EVAL_CODEX_MODEL", "gpt-6.3-astra")
	profiles := filepath.Join(os.Getenv("HOME"), ".agent-mux", "prompts")
	if err := os.MkdirAll(profiles, 0o700); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	seen := 0
	for _, tc := range append(buildCasesV1(cwd), buildCasesV2(cwd)...) {
		if tc.Profile == "" {
			continue
		}
		seen++
		if err := os.WriteFile(filepath.Join(profiles, tc.Profile+".md"), []byte("---\nengine: codex\nmodel: gpt-6.3-astra\n---\nFixture.\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		result := dispatch(t, binaryPath, tc)
		var envelope types.DispatchResult
		if err := json.Unmarshal(result.RawStdout, &envelope); err != nil || envelope.Status != types.StatusCompleted || envelope.Metadata == nil || envelope.Metadata.Profile != tc.Profile || envelope.Metadata.Model != axCodexModel() {
			t.Fatalf("profile case %s did not resolve under --stdin: %s", tc.Name, result.RawStdout)
		}
	}
	if seen != 4 {
		t.Fatalf("profile cases = %d, want 4", seen)
	}
}

func TestCodexFakeLongPromptUsesFiniteStdin(t *testing.T) {
	log := installModernFakeCodex(t, "0.178.0")
	prompt := "--not-a-flag\n" + strings.Repeat("Synthetic-unicode-λ-data-\n", 100000) + "only-on-stdin"
	path := filepath.Join(t.TempDir(), "handoff.md")
	if err := os.WriteFile(path, []byte(prompt), 0600); err != nil {
		t.Fatal(err)
	}
	run := dispatchWithFlags(t, binaryPath, []string{"--yes", "--engine", "codex", "--model", "gpt-6.3-astra", "--effort", "high", "--codex-leaf", "--sandbox", "read-only", "--cwd", t.TempDir(), "--timeout", "10", "--prompt-file", path}, 20*time.Second)
	var result types.DispatchResult
	if err := json.Unmarshal(run.RawStdout, &result); err != nil || run.ExitCode != 0 || result.Status != "completed" {
		t.Fatalf("long prompt did not complete: exit=%d, status=%s, error=%v, provider=%v", run.ExitCode, result.Status, err, result.Error)
	}
	got, err := os.ReadFile(log + ".stdin")
	if err != nil || !strings.HasSuffix(string(got), prompt) || strings.Count(string(got), "only-on-stdin") != 1 {
		t.Fatalf("incomplete input: bytes=%d, error=%v", len(got), err)
	}
	argv, err := os.ReadFile(log)
	if err != nil || !strings.HasSuffix(string(argv), "arg=-\n") || strings.Contains(string(argv), "only-on-stdin") {
		t.Fatal("prompt must be delivered on stdin exactly once")
	}
}
