package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/buildoak/agent-mux/internal/engine/adapter"
	"github.com/buildoak/agent-mux/internal/types"
)

// These events come from the CLI, stripped of private and variable fields.
// PATH contains only a deterministic fixture reader, so no account is needed.
func claudeFixture(t *testing.T, script string) *types.DispatchSpec {
	t.Helper()
	root := t.TempDir()
	fixtures, err := filepath.Abs(filepath.Join("adapter", "testdata", "claude-2.1.349"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "claude"), []byte("#!/bin/sh\nset -eu\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_FIXTURES", fixtures)
	t.Setenv("HOME", root)
	t.Setenv("PATH", root)
	spec := testDispatchSpec(t.TempDir())
	spec.Cwd = root
	spec.Engine = "claude"
	spec.Model = "sonnet"
	return spec
}

func runClaudeFixture(t *testing.T, script string) *types.DispatchResult {
	t.Helper()
	spec := claudeFixture(t, script)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := NewLoopEngine(&adapter.ClaudeAdapter{}, io.Discard, nil).Dispatch(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestClaudeLoopReadsActualToolResults(t *testing.T) {
	result := runClaudeFixture(t, `
if read -r line; then exit 51; fi
/bin/cat "$CLAUDE_FIXTURES/initial.jsonl"
`)
	if result.Status != types.StatusCompleted || result.Response != "FIXTURE_DONE" {
		t.Fatalf("dispatch: %+v", result)
	}
	if result.Metadata.Model != "claude-sonnet-5-5" || result.Metadata.Turns != 5 || result.Metadata.Tokens.Input != 60 || result.Metadata.Tokens.Output != 35 {
		t.Fatalf("metadata: %+v", result.Metadata)
	}
	if !slices.Equal(result.Activity.FilesChanged, []string{"note.txt"}) || !slices.Equal(result.Activity.FilesRead, []string{"note.txt"}) || !slices.Equal(result.Activity.CommandsRun, []string{"printf fixture-sentinel"}) {
		t.Fatalf("activity: %+v", result.Activity)
	}
}

func TestClaudeLoopRejectsFalseSuccess(t *testing.T) {
	for _, tc := range []struct{ name, script, code string }{
		{"api-error", `/bin/cat "$CLAUDE_FIXTURES/api-error.jsonl"`, "provider_error"},
		{"turn-limit", `/bin/cat "$CLAUDE_FIXTURES/turn-limit.jsonl";exit 1`, "max_turns_reached"},
		{"partial", `echo '{"type":"assistant","message":{"content":[{"type":"text","text":"work in progress"}]}}'`, "missing_final_response"},
		{"invalid-after-result", `/bin/cat "$CLAUDE_FIXTURES/initial.jsonl";echo '{bad'`, "output_parse_error"},
		{"failed-after-result", `/bin/cat "$CLAUDE_FIXTURES/initial.jsonl";echo '{"type":"result","subtype":"error_max_turns","is_error":true}'`, "max_turns_reached"},
		{"wrong-session", `echo '{"type":"system","subtype":"init","session_id":"other"}';/bin/cat "$CLAUDE_FIXTURES/initial.jsonl"`, "session_mismatch"},
		{"empty", `exit 0`, "harness_empty_output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := runClaudeFixture(t, tc.script)
			if result.Status != types.StatusFailed || result.Error == nil || result.Error.Code != tc.code || result.Response != "" {
				t.Fatalf("dispatch: %+v, error: %+v", result, result.Error)
			}
			if strings.Contains(result.Error.Message, "fixture_rejection") {
				t.Fatalf("private diagnostic echoed: %+v", result.Error)
			}
			if tc.name == "turn-limit" && (result.Metadata.Tokens.Input != 12 || result.Metadata.Turns != 2) {
				t.Fatalf("failure usage: %+v", result.Metadata)
			}
		})
	}
}

func TestClaudeLoopResumeSelectsExactSession(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv("CLAUDE_READY", ready)
	spec := claudeFixture(t, `
if [ "${5:-}" = "--resume" ]; then
  [ "$1" = "-p" ] && [ "$2" = "--output-format" ] && [ "$3" = stream-json ] && [ "$4" = --verbose ] || exit 51
  [ "$6" = ca11ab1e-0000-4000-8000-000000000001 ] || exit 52
  for arg in "$@"; do if [ "$arg" = --continue ]; then exit 53; fi; done
  /bin/cat "$CLAUDE_FIXTURES/resume.jsonl"
  exit 0
fi
/bin/cat "$CLAUDE_FIXTURES/initial.jsonl"
trap 'exit 0' TERM
: > "$CLAUDE_READY"
while :; do /bin/sleep 0.1; done
`)
	result := runDispatchWithInboxMessageAndSpec(t, &adapter.ClaudeAdapter{}, spec, ready, "resume fixture")
	if result.Status != types.StatusCompleted || result.Response != "FIXTURE_RESUMED" || result.Metadata.SessionID != "ca11ab1e-0000-4000-8000-000000000001" {
		t.Fatalf("dispatch: %+v, error: %+v", result, result.Error)
	}
}

func TestClaudeFailureAllowsTranscriptFlush(t *testing.T) {
	// The CLI can emit the result before its final JSONL append. A SIGTERM
	// here can leave the transcript without its user message.
	marker := filepath.Join(t.TempDir(), "flushed")
	t.Setenv("CLAUDE_FLUSH", marker)
	result := runClaudeFixture(t, `
trap 'exit 1' TERM
/bin/cat "$CLAUDE_FIXTURES/api-error.jsonl"
/bin/sleep 0.1
: > "$CLAUDE_FLUSH"
exit 1
`)
	if result.Status != types.StatusFailed || result.Error == nil || result.Error.Code != "provider_error" {
		t.Fatalf("dispatch: %+v, error: %+v", result, result.Error)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("terminated before writing the transcript: %v", err)
	}
}
