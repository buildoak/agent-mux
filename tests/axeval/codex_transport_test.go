//go:build axeval

package axeval

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buildoak/agent-mux/internal/engine/adapter"
	"github.com/buildoak/agent-mux/internal/types"
)

// TestCodexLocalTransport exercises the real CLI parser, its exec JSON protocol
// and its on-disk rollouts. Never pass the caller's login, home or API key
// through to this subprocess. The only provider is a local Responses fixture.
func TestCodexLocalTransport(t *testing.T) {
	cli := os.Getenv("AX_EVAL_CODEX_CLI")
	if cli == "" {
		t.Skip("set AX_EVAL_CODEX_CLI to an absolute codex executable")
	}
	if !filepath.IsAbs(cli) || filepath.Base(cli) != "codex" {
		t.Fatal("expected an absolute path ending in codex")
	}
	if _, err := exec.LookPath(cli); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		model, effort string
		reject        bool
	}{
		{"gpt-6.3-astra", "ultra", false},
		{"gpt-6.3-astra", "persistent", false},
		{"gpt-6-luna", "high", true},
	} {
		t.Run(tc.effort, func(t *testing.T) {
			root := t.TempDir()
			cfg := filepath.Join(root, ".codex")
			project := filepath.Join(root, "demo")
			for _, dir := range []string{cfg, project} {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			env := []string{"HOME=" + root, "CODEX_HOME=" + cfg, "TMPDIR=" + root, "CI=1", "TERM=dumb", "NO_COLOR=1", "AGENT_MUX_PERMISSION_MODE=workspace-write",
				"PATH=" + filepath.Dir(cli) + string(os.PathListSeparator) + os.Getenv("PATH")}
			initRepo := exec.Command("git", "init", "-q", project)
			initRepo.Env = env
			if msg, err := initRepo.CombinedOutput(); err != nil {
				t.Fatalf("init isolated repository: %v (%s)", err, msg)
			}
			type request struct{ model, lastUser string }
			called := make(chan request, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/v1/responses" {
					http.NotFound(w, r)
					return
				}
				if r.Header.Get("Authorization") != "" {
					t.Error("unexpected authorization on fixture request")
					http.Error(w, "unexpected credentials", 400)
					return
				}
				var req struct {
					Model string
					Tools []json.RawMessage
					Input []struct {
						Type    string
						Role    string
						Content json.RawMessage
						Tools   []json.RawMessage
					}
				}
				if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
					t.Error(err)
					http.Error(w, "invalid input", 400)
					return
				}
				// Modern Codex advertises tools inside developer input items.
				// Inspect both wire shapes on initial execution and resume.
				var lastUser string
				for _, item := range req.Input {
					if item.Role == "user" {
						lastUser = string(item.Content)
					}
					if item.Type == "additional_tools" {
						req.Tools = append(req.Tools, item.Tools...)
					}
				}
				if len(req.Tools) == 0 {
					t.Error("missing tool catalog on local fixture request")
				}
				for _, tool := range req.Tools {
					for _, name := range []string{"spawn_agent", "send_input", "wait_agent", "close_agent", "resume_agent", "spawn_agents_on_csv"} {
						if bytes.Contains(tool, []byte(`"`+name+`"`)) {
							t.Errorf("native collaboration tool %q advertised despite --codex-leaf", name)
						}
					}
				}
				select {
				case called <- request{req.Model, lastUser}:
				default:
					t.Error("unexpected second request")
				}
				if tc.reject {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprintln(w, `{"error":{"message":"Synthetic route is unavailable","type":"invalid_request_error","code":"model_not_found"}}`)
					return
				}
				writeCodexFixture(w, tc.model)
			}))
			defer server.Close()
			config := fmt.Sprintf(`model = %q
model_provider = "fixture"
approval_policy = "never"
sandbox_mode = "workspace-write"
[model_providers.fixture]
name = "Isolated local Responses fixture"
base_url = %q
wire_api = "responses"
requires_openai_auth = false
supports_websockets = false
request_max_retries = 0
stream_max_retries = 0
[analytics]
enabled = false
[feedback]
enabled = false
[projects.%q]
trust_level = "trusted"
`, tc.model, server.URL+"/v1", project)
			if err := os.WriteFile(filepath.Join(cfg, "config.toml"), []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binaryPath, "--engine", "codex", "--codex-leaf", "--model", tc.model,
				"--effort", tc.effort, "--sandbox", "read-only", "--cwd", project, "--timeout", "30", "--yes",
				"Return the verification marker. Do not use any tools.")
			cmd.Dir = project
			cmd.Env = env
			cmd.Stdin = strings.NewReader("")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			stdout, err := cmd.Output()
			if err != nil {
				t.Fatalf("mux transport: %v (%s)", err, stderr.String())
			}
			select {
			case got := <-called:
				if got.model != tc.model || strings.Count(got.lastUser, "Return the verification marker.") != 1 {
					t.Fatalf("incorrect initial prompt or model %q", got.model)
				}
			default:
				t.Fatalf("local fixture never contacted: %s", stdout)
			}
			var result struct {
				Status, Response string
				Metadata         struct {
					Model, Effort string
					SessionID     string `json:"session_id"`
					Tokens        types.TokenUsage
				}
			}
			if err := json.Unmarshal(stdout, &result); err != nil {
				t.Fatal(err)
			}
			if tc.reject {
				if result.Status != "failed" || result.Response != "" || !bytes.Contains(stdout, []byte("Synthetic route is unavailable")) {
					t.Fatalf("expected typed failure, got %s", stdout)
				}
				return
			}
			m := result.Metadata
			if result.Status != "completed" || result.Response != "PROBE-731 verified" || m.Model != tc.model || m.Effort != tc.effort ||
				m.SessionID == "" || m.Tokens != (types.TokenUsage{Input: 23, Output: 5, CacheRead: 7, CacheWrite: 6, Reasoning: 2}) {
				t.Fatalf("unexpected mux result: %s", stdout)
			}
			// Test the same argv builder used by steering. The isolated
			// project defaults to workspace-write to expose a dropped restriction.
			spec := &types.DispatchSpec{Engine: "codex", Model: tc.model, Effort: tc.effort,
				FullAccess: true, EngineOpts: map[string]any{"sandbox": "read-only", "codex-leaf": true}}
			resumeArgs := (&adapter.CodexAdapter{}).ResumeArgs(spec, m.SessionID, "Repeat the marker. Do not use tools.")
			resume := exec.CommandContext(ctx, cli, resumeArgs...)
			resume.Stdin = strings.NewReader("Repeat the marker. Do not use tools.")
			resume.Env = env
			resume.Dir = project
			resumed, err := resume.CombinedOutput()
			if err != nil || !bytes.Contains(resumed, []byte("PROBE-731 verified")) ||
				!bytes.Contains(resumed, []byte("turn.completed")) {
				t.Fatalf("resume failed: %v (%s)", err, resumed)
			}
			select {
			case got := <-called:
				if got.model != tc.model || strings.Count(got.lastUser, "Repeat the marker.") != 1 {
					t.Fatalf("incorrect resume prompt or model %q", got.model)
				}
			default:
				t.Fatal("no response request on resume")
			}
			// Reasoning modes can be encoded differently on the wire. Verify
			// the configured local mode in the CLI's own turn metadata.
			files, err := filepath.Glob(filepath.Join(cfg, "sessions", "*", "*", "*", "rollout-*-"+m.SessionID+".jsonl"))
			if err != nil || len(files) != 1 {
				t.Fatalf("expected one native rollout, found %d (%v)", len(files), err)
			}
			f, err := os.Open(files[0])
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			scan := bufio.NewScanner(f)
			scan.Buffer(make([]byte, 64<<10), 4<<20)
			observed := map[string]bool{}
			for scan.Scan() {
				var record struct {
					Type    string
					Payload struct {
						Model, Effort string
						TurnID        string                `json:"turn_id"`
						Sandbox       struct{ Type string } `json:"sandbox_policy"`
					}
				}
				if json.Unmarshal(scan.Bytes(), &record) != nil || record.Type != "turn_context" {
					continue
				}
				p := record.Payload
				if p.TurnID == "" || p.Model != tc.model || p.Effort != tc.effort || p.Sandbox.Type != "read-only" {
					t.Fatalf("unexpected native turn model=%s effort=%s sandbox=%s", p.Model, p.Effort, p.Sandbox.Type)
				}
				observed[p.TurnID] = true
			}
			if len(observed) != 2 || scan.Err() != nil {
				t.Fatalf("expected initial and resumed native turns, got %d (%v)", len(observed), scan.Err())
			}

		})
	}
}

func writeCodexFixture(w http.ResponseWriter, model string) {
	w.Header().Set("Content-Type", "text/event-stream")
	res := map[string]any{"id": "resp_fixture", "object": "response", "created_at": time.Now().Unix(), "model": model, "status": "in_progress", "output": []any{}}
	msg := map[string]any{"id": "msg_fixture", "type": "message", "role": "assistant", "phase": "final_answer", "status": "in_progress", "content": []any{}}
	text := "PROBE-731 verified"
	seq := 0
	send := func(kind string, payload map[string]any) {
		payload["type"] = kind
		payload["sequence_number"] = seq
		seq++
		body, _ := json.Marshal(payload)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, body)
	}
	send("response.created", map[string]any{"response": res})
	send("response.output_item.added", map[string]any{"output_index": 0, "item": msg})
	send("response.output_text.delta", map[string]any{"item_id": msg["id"], "output_index": 0, "content_index": 0, "delta": text})
	msg["status"] = "completed"
	msg["content"] = []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}}
	send("response.output_item.done", map[string]any{"output_index": 0, "item": msg})
	res["status"] = "completed"
	res["output"] = []any{msg}
	res["usage"] = map[string]any{"input_tokens": 23, "output_tokens": 5, "total_tokens": 28,
		"input_tokens_details": map[string]int{"cached_tokens": 7, "cache_write_tokens": 6}, "output_tokens_details": map[string]int{"reasoning_tokens": 2}}
	send("response.completed", map[string]any{"response": res})
}
