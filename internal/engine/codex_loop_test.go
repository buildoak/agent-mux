package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buildoak/agent-mux/internal/engine/adapter"
	"github.com/buildoak/agent-mux/internal/hooks"
	"github.com/buildoak/agent-mux/internal/types"
)

func codexFixture(t *testing.T, script string) *adapter.CodexAdapter {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return &adapter.CodexAdapter{BinaryPath: path}
}

func TestCodexLoopRequiresFinalAnswerForPhasedTurns(t *testing.T) {
	const (
		start     = `{"type":"turn.started"}` + "\n"
		done      = `{"type":"turn.completed"}` + "\n"
		legacy    = `{"type":"item.completed","item_type":"agent_message","content":"Checking."}` + "\n"
		progress  = `{"type":"item.completed","item_type":"agent_message","phase":"commentary","content":"Working."}` + "\n"
		begun     = `{"type":"item.started","item":{"type":"agent_message","phase":"commentary"}}` + "\n"
		updated   = `{"type":"item.updated","item_type":"agent_message","phase":"partial_answer","content_delta":"Some..."}` + "\n"
		partial   = `{"type":"item.completed","item":{"type":"agent_message","phase":"partial_answer","text":"Partial."}}` + "\n"
		final     = `{"type":"item.completed","item":{"type":"agent_message","phase":"final_answer","text":"Done."}}` + "\n"
		flatFinal = `{"type":"item.completed","item_type":"agent_message","phase":"final_answer","content":"Done."}` + "\n"
	)
	for _, tc := range []struct{ name, stream, want string }{
		{"flat commentary", start + progress + done, ""},
		{"partial invalidates earlier legacy response", start + legacy + partial + done, ""},
		{"phase disables later legacy fallback", start + progress + legacy + done, ""},
		{"phase on start", start + begun + legacy + done, ""},
		{"phase on update", start + legacy + updated + done, ""},
		{"partial then final", start + legacy + partial + final + done, "Done."},
		{"prefer explicit final", start + progress + final + legacy + done, "Done."},
		{"prefer explicit flat final", start + flatFinal + legacy + done, "Done."},
		{"interrupted final without turn start", final, ""},
		{"interrupted explicit turn", start + final, ""},
		{"legacy fallback", legacy + done, "Checking."},
		{"phase resets between turns", start + final + done + start + legacy + done, "Checking."},
		{"implicit next phased turn", start + final + done + partial + done, ""},
		{"later partial does not inherit final", start + final + done + start + legacy + partial + done, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := codexFixture(t, "/bin/cat <<'JSONL'\n"+tc.stream+"JSONL")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			result, err := NewLoopEngine(fake, io.Discard, nil).Dispatch(ctx, testDispatchSpec(t.TempDir()))
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if result.Status != types.StatusFailed || result.Error == nil || result.Error.Code != "missing_final_response" || result.Response != "" {
					t.Fatalf("expected missing_final_response, got %s %q error=%+v", result.Status, result.Response, result.Error)
				}
			} else if result.Status != types.StatusCompleted || result.Response != tc.want {
				t.Fatalf("got %s %q error=%+v, want %q", result.Status, result.Response, result.Error, tc.want)
			}
		})
	}
}

func TestCodexLoopDefersRedirectUntilAllExecutionsFinish(t *testing.T) {
	const (
		execA    = `{"type":"item.started","item":{"id":"a","type":"tool_call","tool":"exec"}}`
		execB    = `{"type":"item.started","item_id":"b","item_type":"tool_call","tool":"exec"}`
		endExecA = `{"type":"item.completed","item":{"id":"a","type":"tool_call","tool":"exec"}}`
		endExecB = `{"type":"item.completed","item":{"id":"b","type":"tool_call","tool":"exec"}}`
		cmdA     = `{"type":"item.started","item":{"id":"a","type":"command_execution","command":"first"}}`
		cmdB     = `{"type":"item.started","item_type":"command_execution","item_id":"b","command":"second"}`
		endCmdA  = `{"type":"item.completed","item":{"id":"a","type":"command_execution","command":"first"}}`
		endCmdB  = `{"type":"item.completed","item_type":"command_execution","item_id":"b","command":"second"}`
	)
	for _, tc := range []struct{ name, starts, early, release string }{
		{"generic exec", execA, endCmdB, endExecA},
		{"legacy command", cmdB, endCmdA, endCmdB},
		{"parallel commands", cmdA + "\n" + cmdB, endCmdB, endCmdA},
		{"parallel execs", execA + "\n" + execB, endExecA, endExecB},
		{"mixed tools", cmdB + "\n" + execA, endCmdB, endExecA},
		{"turn completion clears orphan", execA, endCmdB, `{"type":"turn.completed"}`},
		{"new turn clears orphan", cmdB, endCmdA, `{"type":"turn.started"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			// Wait for the actual event log to confirm processing at each
			// barrier. The worker must survive through the unrelated end.
			fake := codexFixture(t, `dir="$AGENT_MUX_ARTIFACT_DIR"
if [ "$2" = resume ]; then
  answer=early
  if [ -f "$dir/releasable" ]; then answer=resumed; fi
  printf '%s\n' '{"type":"thread.started","thread_id":"session"}' '{"type":"turn.started"}'
  printf '{"type":"item.completed","item":{"type":"agent_message","phase":"final_answer","text":"%s"}}\n' "$answer"
  printf '%s\n' '{"type":"turn.completed"}'
  exit 0
fi
/bin/cat <<'JSONL'
{"type":"thread.started","thread_id":"session"}
{"type":"turn.started"}
`+tc.starts+`
{"type":"item.updated","item":{"type":"agent_message","text":"executions-observed"}}
JSONL
until /usr/bin/grep -q 'executions-observed' "$dir/events.jsonl"; do /bin/sleep 0.02; done
: > "$dir/ready"
until /usr/bin/grep -q 'coordinator_inject' "$dir/events.jsonl"; do /bin/sleep 0.02; done
/bin/cat <<'JSONL'
`+tc.early+`
{"type":"item.completed","item":{"type":"agent_message","text":"Checking."}}
{"type":"item.updated","item":{"type":"agent_message","text":"passed-unrelated-end"}}
JSONL
until /usr/bin/grep -q 'passed-unrelated-end' "$dir/events.jsonl"; do /bin/sleep 0.02; done
: > "$dir/releasable"
printf '%s\n' '`+tc.release+`'
exec /bin/sleep 12`)
			result := runDispatchWithInboxMessageAndSpec(t, fake, testDispatchSpec(dir), filepath.Join(dir, "ready"), "[REDIRECT] finish now")
			events, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != types.StatusCompleted || result.Response != "resumed" || !strings.Contains(string(events), `"type":"steer_deferred"`) || strings.Contains(string(events), `"type":"steer_forced"`) {
				t.Fatalf("premature redirect or missing deferral: status=%s response=%q error=%+v\n%s", result.Status, result.Response, result.Error, events)
			}
		})
	}
}

func TestCodexExecutionPairing(t *testing.T) {
	var active commandExecutions
	for i, tc := range []struct {
		kind                    types.EventKind
		tool, id, command, want string
	}{
		{types.EventToolStart, "exec", "a", "", "exec"},
		{types.EventToolStart, "exec", "a", "", "exec"}, // duplicate start
		{types.EventToolStart, "command_execution", "", "one", "one"},
		{types.EventToolStart, "command_execution", "", "two", "two"},
		{types.EventToolEnd, "command_execution", "", "another", "two"},
		{types.EventToolEnd, "command_execution", "", "one", "two"},
		{types.EventToolEnd, "command_execution", "", "two", "exec"},
		{types.EventToolEnd, "tool_search", "other", "", "exec"},
		{types.EventToolEnd, "exec", "", "", "exec"},
		{types.EventToolEnd, "exec", "a", "", ""},
		{types.EventToolStart, "command_execution", "c", "", "command_execution"},
		{types.EventToolEnd, "command_execution", "c", "", ""},
	} {
		got := active.observe(&types.HarnessEvent{Kind: tc.kind, Tool: tc.tool, ToolCallID: tc.id, Command: tc.command})
		if got != tc.want {
			t.Fatalf("event %d: active execution = %q, want %q", i, got, tc.want)
		}
	}
}

func TestCodexLoopResumeClearsAbandonedTurn(t *testing.T) {
	dir := t.TempDir()
	// The first process exits with an active command and two pending
	// messages. The first resume has no tools and must immediately allow
	// the second redirect. Its successor can again use an unphased reply.
	fake := codexFixture(t, `dir="$AGENT_MUX_ARTIFACT_DIR"
if [ "$2" != resume ]; then
  /bin/cat <<'JSONL'
{"type":"thread.started","thread_id":"session"}
{"type":"turn.started"}
{"type":"item.completed","item_type":"agent_message","content":"First."}
{"type":"turn.completed","usage":{"input_tokens":12,"output_tokens":3}}
{"type":"turn.started"}
{"type":"item.started","item":{"id":"a","type":"tool_call","tool":"exec"}}
{"type":"item.completed","item":{"type":"agent_message","phase":"commentary","text":"abandoned"}}
JSONL
  until /usr/bin/grep -q 'abandoned' "$dir/events.jsonl"; do /bin/sleep 0.02; done
  : > "$dir/ready"
  until /usr/bin/grep -q 'second-reset' "$dir/events.jsonl"; do /bin/sleep 0.02; done
  exit 0
fi
if [ ! -f "$dir/resumed" ]; then
  : > "$dir/resumed"
  printf '%s\n' '{"type":"thread.started","thread_id":"session"}'
  exec /bin/sleep 12
fi
printf '%s\n' '{"type":"item.completed","item_type":"agent_message","content":"Legacy."}' '{"type":"turn.completed","usage":{"input_tokens":7,"output_tokens":1}}'`)
	fake.TurnUsageDeltas = true
	result := runDispatchWithInboxMessageAndSpec(t, fake, testDispatchSpec(dir), filepath.Join(dir, "ready"), "[REDIRECT] first-reset", "[REDIRECT] second-reset")
	if result.Status != types.StatusCompleted || result.Response != "Legacy." {
		t.Fatalf("resume inherited abandoned turn: status=%s response=%q error=%+v", result.Status, result.Response, result.Error)
	}
	if result.Metadata.Turns != 2 || result.Metadata.Tokens.Input != 19 || result.Metadata.Tokens.Output != 4 {
		t.Fatalf("lost Codex turn usage on resume: turns=%d tokens=%+v", result.Metadata.Turns, result.Metadata.Tokens)
	}
}

type slowCodexOutput struct{ dir string }

func (w slowCodexOutput) Write(p []byte) (int, error) {
	if strings.HasPrefix(string(p), `[engine] {"type":"turn.started"}`) {
		// The scanner has read only the first line. Let the fake worker
		// write its final events and exit while verbose output is blocked.
		if err := os.WriteFile(filepath.Join(w.dir, "reading"), nil, 0o600); err != nil {
			return 0, err
		}
		time.Sleep(250 * time.Millisecond)
	}
	return len(p), nil
}

func TestCodexLoopDrainsFinalEventsAfterFastExit(t *testing.T) {
	dir := t.TempDir()
	fake := codexFixture(t, `printf '%s\n' '{"type":"turn.started"}'
until [ -f "$AGENT_MUX_ARTIFACT_DIR/reading" ]; do /bin/sleep 0.01; done
printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","phase":"final_answer","text":"Complete."}}' '{"type":"turn.completed"}'`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	engine := NewLoopEngine(fake, slowCodexOutput{dir}, nil)
	engine.SetVerbose(true)
	result, err := engine.Dispatch(ctx, testDispatchSpec(dir))
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != types.StatusCompleted || result.Response != "Complete." {
		t.Fatalf("lost events at process exit: status=%s response=%q error=%+v", result.Status, result.Response, result.Error)
	}
}

func TestCodexLoopBoundsOpenStreamsAfterExit(t *testing.T) {
	for _, tc := range []struct{ name, redirect string }{
		{"stdout", "2>/dev/null"},
		{"stderr", "1>/dev/null"},
		{"both", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			// A grandchild may retain either or both streams after the CLI exits.
			fake := codexFixture(t, `dir="$AGENT_MUX_ARTIFACT_DIR"
(
  i=0
  while [ ! -f "$dir/stop" ] && [ "$i" -lt 120 ]; do
    /bin/sleep 0.05
    i=$((i+1))
  done
  : > "$dir/closed"
) `+tc.redirect+` &
printf '%s\n' '{"type":"turn.started"}'`)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			result, err := NewLoopEngine(fake, io.Discard, nil).Dispatch(ctx, testDispatchSpec(dir))
			if stopErr := os.WriteFile(filepath.Join(dir, "stop"), nil, 0o600); stopErr != nil {
				t.Fatal(stopErr)
			}
			if ctx.Err() == nil {
				waitForPath(t, filepath.Join(dir, "closed"))
			}
			if err != nil {
				t.Fatal(err)
			}
			if ctx.Err() != nil || result.Status != types.StatusFailed || result.Error == nil || (result.Error.Code != "output_parse_error" && result.Error.Code != "missing_final_response") {
				t.Fatalf("unbounded or misclassified drain: context=%v status=%s error=%+v", ctx.Err(), result.Status, result.Error)
			}
		})
	}
}

type fullSignalQueue struct {
	marker string
	cancel context.CancelFunc
}

func (w fullSignalQueue) Write(p []byte) (int, error) {
	if strings.HasPrefix(string(p), `[engine] {"type":"queue-full"}`) {
		if w.cancel != nil {
			w.cancel()
		}
		if err := os.WriteFile(w.marker, nil, 0o600); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func TestCodexLoopStopsWithFullSignalQueue(t *testing.T) {
	for _, tc := range []struct{ name, hookExit, want string }{
		{"deny", "1", "event_denied"},
		{"cancel", "0", "interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Hold the event loop at the first hook until the scanner fills
			// all 512 slots and reaches the next line.
			line := `{"type":"tick"}` + "\n"
			stream := `{"type":"turn.started"}` + "\n" + strings.Repeat(line, 512) +
				`{"type":"queue-full"}` + "\n" + strings.Repeat(line, 1024)
			fake := codexFixture(t, "/bin/cat <<'JSONL'\n"+stream+"JSONL")
			dir := t.TempDir()
			hookDir := filepath.Join(dir, ".agent-mux", "hooks", "on-event")
			if err := os.MkdirAll(hookDir, 0o700); err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\nuntil [ -f \"$HOME/full\" ]; do /bin/sleep 0.01; done\nexit " + tc.hookExit + "\n"
			if err := os.WriteFile(filepath.Join(hookDir, "fixture"), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			gate := fullSignalQueue{marker: filepath.Join(os.Getenv("HOME"), "full")}
			if tc.name == "cancel" {
				gate.cancel = cancel
			}
			engine := NewLoopEngine(fake, gate, hooks.NewEvaluatorFromDirs(dir))
			engine.SetVerbose(true)
			type outcome struct {
				result *types.DispatchResult
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				result, err := engine.Dispatch(ctx, testDispatchSpec(dir))
				done <- outcome{result, err}
			}()
			select {
			case out := <-done:
				if out.err != nil {
					t.Fatal(out.err)
				}
				if _, err := os.Stat(gate.marker); err != nil {
					t.Fatal("fixture did not fill the signal queue")
				}
				result := out.result
				if ctx.Err() == context.DeadlineExceeded || result.Status != types.StatusFailed || result.Error == nil || result.Error.Code != tc.want {
					t.Fatalf("context=%v status=%s error=%+v, want %s", ctx.Err(), result.Status, result.Error, tc.want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("engine blocked stopping a scanner with a full signal queue")
			}
		})
	}
}
