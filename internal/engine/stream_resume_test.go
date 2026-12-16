package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/buildoak/agent-mux/internal/engine/adapter"
	"github.com/buildoak/agent-mux/internal/types"
)

func TestGrokResumeDropsStaleTerminalCounters(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	installFakeGrok(t, `#!/bin/sh
set -eu
dir="$AGENT_MUX_ARTIFACT_DIR"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --resume)
      printf '%s\n' '{"type":"text","data":"resumed"}'
      printf '{"type":"end","sessionId":"%s","usage_is_incomplete":true,"usage":{"input_tokens":1,"output_tokens":1}}\n' "$2"
      exit 0 ;;
    --session-id) session="$2" ;;
  esac
  shift
done
printf '%s\n' '{"type":"text","data":"first"}'
printf '{"type":"end","sessionId":"%s","num_turns":3,"usage":{"input_tokens":55,"output_tokens":11}}\n' "$session"
until /usr/bin/grep -q 'received response' "$dir/status.json"; do /bin/sleep 0.02; done
: > "$dir/ready"
exec /bin/sleep 12`)
	result := runDispatchWithInboxMessageAndSpec(t, &adapter.GrokAdapter{}, testGrokDispatchSpec(dir), filepath.Join(dir, "ready"), "continue")
	if result.Status != types.StatusCompleted || result.Response != "resumed" {
		t.Fatalf("resume failed: %s %q error=%+v", result.Status, result.Response, result.Error)
	}
	if result.Metadata.Turns != 0 || *result.Metadata.Tokens != (types.TokenUsage{}) {
		t.Fatalf("incomplete result inherited turns=%d tokens=%+v", result.Metadata.Turns, result.Metadata.Tokens)
	}
}

func TestAgyStreamDefersNudgeUntilAllCommandsFinish(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("PATH", root)
	t.Setenv("AGENT_MUX_AGY_STREAM_JSON", "1")
	// Wait for the engine's own observations. A nudge must survive both
	// an unrelated tool completion and the end of just one command.
	const script = `#!/bin/sh
set -eu
dir="$AGENT_MUX_ARTIFACT_DIR"
id=abcde003-1111-4444-8888-111111111111
while [ "$#" -gt 0 ]; do
  if [ "$1" = --conversation ]; then
    [ "$2" = "$id" ] && [ -f "$dir/releasable" ] || exit 52
    printf '{"event":"result","result":{"conversation_id":"%s","status":"SUCCESS","response":"resumed"}}\n' "$id"
    exit 0
  fi
  shift
done
step() {
  printf '{"event":"step_update","step_update":{"conversation_id":"%s","step_index":%s,"state":"%s","step_type":"tool","tool_name":"%s","tool_info":%s}}\n' "$id" "$1" "$2" "$3" "$4"
}
wait_event() {
  until /usr/bin/grep -q "$1" "$dir/events.jsonl"; do /bin/sleep 0.02; done
}
printf '{"event":"init","conversation_id":"%s"}\n' "$id"
step 0 ACTIVE run_command '{"parameters":{"CommandLine":"unconfirmed-command"}}'
step 1 ACTIVE run_command '{"parameters":{"CommandLine":"wc -l witness.txt"}}'
step 2 ACTIVE read_file '{}'
wait_event read_file
: > "$dir/ready"
wait_event coordinator_inject
step 2 DONE read_file '{"parameters":{"Path":"witness.txt"},"output":"ok"}'
step 9 CANCELED run_command '{}'
step 1 DONE run_command '{"parameters":{"CommandLine":"wc -l witness.txt"},"output":"Command exited with code 0."}'
wait_event command_run
: > "$dir/releasable"
step 0 ERROR run_command '{"error":"permission denied"}'
exec /bin/sleep 12`
	if err := os.WriteFile(filepath.Join(root, "agy"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	spec := testDispatchSpec(dir)
	spec.Cwd, spec.Engine, spec.Model = root, "agy", "fixture"
	result := runDispatchWithInboxMessageAndSpec(t, &adapter.AgyAdapter{}, spec, filepath.Join(dir, "ready"), "continue")
	events, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != types.StatusCompleted || result.Response != "resumed" || !strings.Contains(string(events), `"type":"steer_deferred"`) || strings.Contains(string(events), `"type":"steer_forced"`) {
		t.Fatalf("nudge timing: status=%s response=%q error=%+v\n%s", result.Status, result.Response, result.Error, events)
	}
	if strings.Count(string(events), `"type":"tool_end"`) != 4 || !slices.Equal(result.Activity.CommandsRun, []string{"wc -l witness.txt"}) || strings.Contains(string(events), "unconfirmed-command") {
		t.Fatalf("incorrect command evidence: %+v\n%s", result.Activity, events)
	}
}
