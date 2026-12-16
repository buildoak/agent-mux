//go:build axeval

package axeval

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fakeCodexResponse = "CODEX_GPT56_FAKE_OK"

const fakeCodexCatalog = `{"models":[
  {"slug":"gpt-5.6-sol","display_name":"GPT-5.6-Sol","visibility":"list","supported_in_api":true,"default_reasoning_level":"low","supported_reasoning_levels":["low","medium","high","xhigh","max","ultra"]},
  {"slug":"gpt-5.6-terra","display_name":"GPT-5.6-Terra","visibility":"list","supported_in_api":true,"default_reasoning_level":"medium","supported_reasoning_levels":["low","medium","high","xhigh","max","ultra"]},
  {"slug":"gpt-5.6-luna","display_name":"GPT-5.6-Luna","visibility":"list","supported_in_api":true,"default_reasoning_level":"medium","supported_reasoning_levels":["low","medium","high","xhigh","max"]},
  {"slug":"gpt-5.5","display_name":"GPT-5.5","visibility":"list","supported_in_api":false,"supported_reasoning_levels":["low","medium","high","xhigh"]}
]}`

func TestCodexFakeGPT56MaxContract(t *testing.T) {
	argvLog := installFakeCodex(t)
	result := dispatch(t, binaryPath, TestCase{
		Engine:       "codex",
		Model:        "gpt-5.6-sol",
		Effort:       "max",
		Prompt:       "Run the deterministic GPT-5.6 Codex contract.",
		CWD:          t.TempDir(),
		TimeoutSec:   5,
		MaxWallClock: 20 * time.Second,
		SkipSkills:   true,
	})

	if result.Status != "completed" || result.Response != fakeCodexResponse {
		t.Fatalf("status/response=%q/%q, want completed/%s\nstdout=%s\nstderr=%s", result.Status, result.Response, fakeCodexResponse, result.RawStdout, result.RawStderr)
	}
	raw, err := stdoutJSONObject(result)
	if err != nil {
		t.Fatalf("parse stdout: %v\nstdout=%s", err, result.RawStdout)
	}
	metadata, err := jsonObjectField(raw, "metadata")
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"engine": "codex", "model": "gpt-5.6-sol", "effort": "max"} {
		if err := requireExactStringField(metadata, key, want); err != nil {
			t.Fatalf("metadata %s: %v\nmetadata=%v", key, err, metadata)
		}
	}
	tokens, err := jsonObjectField(metadata, "tokens")
	if err != nil {
		t.Fatal(err)
	}
	if tokens["reasoning"] != float64(1200) || tokens["cache_read"] != float64(17000) {
		t.Fatalf("tokens=%v, want current reasoning/cache fields", tokens)
	}
	activity, err := jsonObjectField(raw, "activity")
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(activity["files_changed"]); !strings.Contains(got, "a.go") || !strings.Contains(got, "b.go") {
		t.Fatalf("files_changed=%s, want both changes[] paths", got)
	}
	if got := fmt.Sprint(activity["tool_calls"]); !strings.Contains(got, "collab_tool_call") {
		t.Fatalf("tool_calls=%s, want observed native collaboration activity", got)
	}

	logData, err := os.ReadFile(argvLog)
	if err != nil {
		t.Fatal(err)
	}
	invocation := string(logData)
	for _, want := range []string{
		"arg=exec\n",
		"arg=--json\n",
		"arg=-m\narg=gpt-5.6-sol\n",
		"arg=-c\narg=model_reasoning_effort=max\n",
	} {
		if !strings.Contains(invocation, want) {
			t.Fatalf("fake Codex argv missing %q:\n%s", want, invocation)
		}
	}
}

func installFakeCodex(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	dir := t.TempDir()
	argvLog := filepath.Join(t.TempDir(), "codex-argv.log")
	binary := filepath.Join(dir, "codex")
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then
  printf 'codex-cli %s\n' "$CODEX_FAKE_VERSION"
  exit 0
fi
if [ "$1" = "debug" ] && [ "$2" = "models" ]; then
  if [ -n "$CODEX_FAKE_CATALOG_LOG" ]; then
    printf 'catalog\n' >>"$CODEX_FAKE_CATALOG_LOG"
  fi
  printf '%s\n' "$CODEX_FAKE_CATALOG"
  exit 0
fi
if [ "$1" != "exec" ]; then
  exit 64
fi
if [ -n "${CODEX_FAKE_ARGV_LOG:-}" ]; then
  printf '%s\n' BEGIN >>"$CODEX_FAKE_ARGV_LOG"
  for arg in "$@"; do
    printf 'arg=%s\n' "$arg" >>"$CODEX_FAKE_ARGV_LOG"
  done
fi
if [ -n "$CODEX_FAKE_STDIN_LOG" ]; then
  /bin/cat >>"$CODEX_FAKE_STDIN_LOG"
fi
if [ "$CODEX_FAKE_WAIT_RESUME" = "1" ] && [ "$2" != "resume" ]; then
  printf '%s\n' '{"type":"thread.started","thread_id":"thread_fake_astra"}' '{"type":"turn.started"}'
  exec /bin/sleep 8
fi
if [ -n "$CODEX_FAKE_STREAM" ]; then
  printf '%s\n' "$CODEX_FAKE_STREAM"
  exit 0
fi
printf '%s\n' '{"type":"thread.started","thread_id":"thread_fake_gpt56"}'
printf '%s\n' '{"type":"item.started","item":{"type":"collab_tool_call"}}'
printf '%s\n' '{"type":"item.completed","item":{"type":"collab_tool_call"}}'
printf '%s\n' '{"type":"item.completed","item":{"type":"file_change","changes":[{"path":"a.go","kind":"update"},{"path":"b.go","kind":"add"}]}}'
printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"CODEX_GPT56_FAKE_OK"}}'
printf '%s\n' '{"type":"turn.completed","usage":{"input_tokens":23000,"cached_input_tokens":17000,"output_tokens":4500,"reasoning_output_tokens":1200}}'
`
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_FAKE_CATALOG", fakeCodexCatalog)
	t.Setenv("CODEX_FAKE_VERSION", "0.144.1")
	t.Setenv("CODEX_FAKE_CATALOG_LOG", "")
	t.Setenv("CODEX_FAKE_STREAM", "")
	t.Setenv("CODEX_FAKE_WAIT_RESUME", "")
	t.Setenv("CODEX_FAKE_ARGV_LOG", argvLog)
	t.Setenv("CODEX_FAKE_STDIN_LOG", argvLog+".stdin")
	t.Setenv("PATH", dir)
	return argvLog
}

func TestCodexFakeCatalogConfigContract(t *testing.T) {
	installFakeCodex(t)
	result := dispatchWithFlags(t, binaryPath, []string{"config", "engines", "--json"}, 20*time.Second)
	if result.ExitCode != 0 {
		t.Fatalf("config exit=%d stdout=%s stderr=%s", result.ExitCode, result.RawStdout, result.RawStderr)
	}
	var entries []map[string]any
	if err := json.Unmarshal(result.RawStdout, &entries); err != nil {
		t.Fatalf("parse config JSON: %v\nstdout=%s", err, result.RawStdout)
	}
	for _, entry := range entries {
		if entry["engine"] != "codex" {
			continue
		}
		if entry["model_source"] != "codex_live" || entry["catalog_scope"] != "account" || entry["codex_cli_version"] != "0.144.1" {
			t.Fatalf("codex provenance=%v", entry)
		}
		if len(entry["models"].([]any)) != len(entry["model_capabilities"].([]any)) {
			t.Fatalf("flat models and matrix diverged: %v", entry)
		}
		return
	}
	t.Fatal("codex config entry missing")
}
