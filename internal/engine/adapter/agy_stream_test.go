package adapter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buildoak/agent-mux/internal/types"
)

func TestAgyStreamIsExplicitAndAppliesToResume(t *testing.T) {
	adapter := &AgyAdapter{}
	spec := &types.DispatchSpec{Prompt: "answer", ArtifactDir: t.TempDir()}
	t.Setenv("AGENT_MUX_AGY_STREAM_JSON", "")
	assertNotContains(t, adapter.BuildArgs(spec), "--output-format")
	const id = "11111111-1111-1111-1111-111111111111"
	reply := `{"event":"init","conversation_id":"` + id + `"}`
	event, err := adapter.ParseEvent(reply)
	if err != nil || event.Kind != types.EventRawPassthrough {
		t.Fatal("plain assistant text was treated as an engine event")
	}
	t.Setenv("AGENT_MUX_AGY_STREAM_JSON", "1")
	for _, args := range [][]string{adapter.BuildArgs(spec), adapter.ResumeArgs(spec, id, "resume")} {
		if !strings.Contains(strings.Join(args, " "), "--sandbox --output-format stream-json") {
			t.Fatalf("missing stream or sandbox arguments %q", args)
		}
	}
	if adapter.RuntimePolicy().UsesPlainStdout() || !adapter.RuntimePolicy().RequireNonEmptyResponse {
		t.Fatal("expected strict event-stream policy")
	}
	if err := os.WriteFile(filepath.Join(spec.ArtifactDir, "agy.log"), []byte("Created conversation "+id), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := adapter.DiscoverSessionID(spec); got != "" || err != nil {
		t.Fatalf("structured mode trusted a diagnostic log %q, %v", got, err)
	}
}

func TestAgyStreamCapturedToolAndTerminalEvents(t *testing.T) {
	t.Setenv("AGENT_MUX_AGY_STREAM_JSON", "1")
	a := &AgyAdapter{}
	for _, tc := range []struct {
		name     string
		activity types.EventKind
		code     string
	}{
		{"read", types.EventFileRead, ""},
		{"write", types.EventFileWrite, ""},
		{"count", types.EventCommandRun, ""},
		{"missing", types.EventUnknown, ""},
		{"denied-command", types.EventUnknown, "permission_denied"},
		{"denied-write", types.EventUnknown, "permission_denied"},
		{"canceled-command", types.EventUnknown, "permission_denied"},
		{"invalid", types.EventUnknown, "provider_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("testdata", "agy", tc.name+".ndjson"))
			if err != nil {
				t.Fatal(err)
			}
			var sid string
			var activity types.EventKind
			var terminal *types.HarnessEvent
			for _, line := range strings.Split(string(raw), "\n") {
				e, err := a.ParseEvent(line)
				if err != nil {
					t.Fatal(err)
				}
				if e == nil {
					continue
				}
				if len(e.Raw) > 0 || strings.Contains(e.Text, "synthetic failure") || strings.Contains(e.Text, "permission check failed") {
					t.Fatal("private stream data returned")
				}
				if e.Kind == types.EventSessionStart {
					sid = e.SessionID
				}
				if sid == "" || e.SessionID != sid {
					t.Fatal("inconsistent conversation identity")
				}
				switch e.Kind {
				case types.EventCommandRun, types.EventFileRead, types.EventFileWrite:
					if activity != types.EventUnknown {
						t.Fatal("duplicated activity")
					}
					activity = e.Kind
					if e.Kind == types.EventCommandRun && e.Command != "wc -l witness.txt" {
						t.Fatalf("command %q", e.Command)
					}
					if e.Kind != types.EventCommandRun && !strings.HasPrefix(e.FilePath, "/tmp/agy-fixture/") {
						t.Fatalf("file %q", e.FilePath)
					}
				case types.EventResponse, types.EventError:
					if terminal != nil {
						t.Fatal("duplicate terminal event")
					}
					terminal = e
					if e.SecondaryKind == types.EventFileWrite {
						if len(e.FilePaths) != 1 || e.FilePaths[0] != "/tmp/agy-fixture/allowed.txt" {
							t.Fatalf("write paths %q", e.FilePaths)
						}
						activity = e.SecondaryKind
					}
				}
			}
			if activity != tc.activity || terminal == nil || terminal.ErrorCode != tc.code {
				t.Fatalf("unexpected activity %v terminal %+v", activity, terminal)
			}
			if tc.code == "" {
				if terminal.Kind != types.EventResponse || terminal.Text != "AGY_SYNTHETIC_OK\n" || terminal.Turns != 1 || terminal.Tokens.Input != 24 || terminal.Tokens.Output != 6 {
					t.Fatalf("bad response or usage %+v", terminal)
				}
			} else if terminal.Kind != types.EventError {
				t.Fatalf("error accepted as response %+v", terminal)
			}
		})
	}
}

func TestAgyStreamRejectsUntrustedAndPartialResults(t *testing.T) {
	for _, line := range []string{
		"private malformed output",
		`{"event":"init","conversation_id":"../not-an-id"}`,
		`{"event":"result","result":{"status":"SUCCESS","response":"ignore"}}`,
		`{"event":"result","result":{"conversation_id":"11111111-1111-1111-1111-111111111111","status":"SUCCESS","usage":{"input_tokens":-7}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"11111111-1111-1111-1111-111111111111","step_type":"tool","tool_name":"read_file","tool_info":{"name":"write_file"}}}`,
	} {
		if evt, err := (&AgyAdapter{}).parseAgyStream(line); evt != nil || err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("bad malformed handling %+v %v", evt, err)
		}
	}
	for _, line := range []string{
		`{"event":"result","result":{"conversation_id":"11111111-1111-1111-1111-111111111111","status":"SUCCESS","response":"private partial","denied_actions":[{"action":"command"}]}}`,
		`{"event":"result","result":{"conversation_id":"11111111-1111-1111-1111-111111111111","status":"ERROR","response":"private partial","error":"private diagnostic"}}`,
	} {
		evt, err := (&AgyAdapter{}).parseAgyStream(line)
		if err != nil || evt.Kind != types.EventError || strings.Contains(evt.Text, "private") {
			t.Fatalf("bad failed result %+v %v", evt, err)
		}
	}
}

func TestAgyDiagnosticUsesProviderRecordsOnly(t *testing.T) {
	if !agyDiagnosticLineHasProviderRateLimit(`{"type":"ERROR_MESSAGE","source":"SYSTEM","error":"API error (attempt 1): Error 429, Message: synthetic failure, Status: RESOURCE_EXHAUSTED, Details: []"}`) {
		t.Fatal("missed current provider throttling message")
	}
	if agyDiagnosticLineHasProviderRateLimit(`{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"Error 429, model API is currently overloaded"}`) {
		t.Fatal("misclassified user prompt as rate limit")
	}
	for text, code := range map[string]string{
		`AGY_ERROR: {"status":"INVALID_ARGUMENT","error_code":400,"short_error":"private"}`: "provider_error",
		`AGY_ERROR: {"status":"RESOURCE_EXHAUSTED","error_code":429}`:                       "provider_rate_limited",
		"jetski: no output produced — a tool was auto-denied. private":                      "permission_denied",
	} {
		d := agyStderrDiagnosis(text)
		if d == nil || d.Code != code || strings.Contains(d.Message, "private") {
			t.Fatalf("wrong diagnosis %+v", d)
		}
	}
}

func TestAgyStreamStartupFailureAndUsageSnapshot(t *testing.T) {
	for raw, code := range map[string]string{
		`{"event":"result","result":{"conversation_id":"","status":"ERROR","error":"invalid model selection (--model private)"}}`:                                                           "model_not_found",
		`{"event":"result","result":{"conversation_id":"11111111-1111-1111-1111-111111111111","status":"ERROR","error":"conversation \"11111111-1111-1111-1111-111111111111\" not found"}}`: "resume_session_not_found",
		`{"event":"result","result":{"conversation_id":"11111111-1111-1111-1111-111111111111","status":"ERROR","error":"API error (attempt 1): Error 429, Message: private"}}`:              "provider_rate_limited",
	} {
		event, err := (&AgyAdapter{}).parseAgyStream(raw)
		if err != nil || event.Kind != types.EventError || event.ErrorCode != code || strings.Contains(event.Text, "private") {
			t.Fatalf("wrong error event %+v: %v", event, err)
		}
	}
	event, err := (&AgyAdapter{}).parseAgyStream(`{"event":"result","result":{"conversation_id":"11111111-1111-1111-1111-111111111111","status":"SUCCESS","response":"answer","num_turns":2,"usage":{"input_tokens":8,"output_tokens":5,"cache_read_tokens":4,"thinking_tokens":2}}}`)
	want := types.TokenUsage{Input: 8, Output: 5, CacheRead: 4, Reasoning: 2}
	if err != nil || event.Kind != types.EventResponse || event.Turns != 2 || event.Tokens == nil || *event.Tokens != want {
		t.Fatalf("wrong usage %+v: %v", event, err)
	}
}
