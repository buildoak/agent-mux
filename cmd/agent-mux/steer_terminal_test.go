package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buildoak/agent-mux/internal/dispatch"
	"github.com/buildoak/agent-mux/internal/steer"
)

func TestSteerRejectsTerminalDispatches(t *testing.T) {
	statuses := []string{"completed", "failed", "timed_out"}
	actions := []struct {
		name string
		args func(string) []string
	}{
		{
			name: "abort",
			args: func(id string) []string { return []string{id, "abort"} },
		},
		{
			name: "nudge",
			args: func(id string) []string { return []string{id, "nudge", "wrap up"} },
		},
		{
			name: "redirect",
			args: func(id string) []string { return []string{id, "redirect", "focus on tests"} },
		},
	}

	for _, status := range statuses {
		for _, action := range actions {
			t.Run(status+"/"+action.name, func(t *testing.T) {
				record := prepareTerminalSteerFixture(t, status, "sol-ultra", "/repo")

				var stdout bytes.Buffer
				exitCode := runSteerCommand(action.args(record.ID), &stdout, ioDiscard{})
				if exitCode != 1 {
					t.Fatalf("exit code = %d, want 1; stdout=%q", exitCode, stdout.String())
				}

				raw := decodeJSONMap(t, stdout.Bytes())
				if raw["kind"] != "error" {
					t.Fatalf("kind = %#v, want error; raw=%#v", raw["kind"], raw)
				}
				if raw["action"] != action.name {
					t.Fatalf("action = %#v, want %q", raw["action"], action.name)
				}
				if raw["dispatch_id"] != record.ID {
					t.Fatalf("dispatch_id = %#v, want %q", raw["dispatch_id"], record.ID)
				}
				if raw["dispatch_status"] != status {
					t.Fatalf("dispatch_status = %#v, want %q", raw["dispatch_status"], status)
				}
				if _, ok := raw["delivered"]; ok {
					t.Fatalf("terminal response contains delivered: %#v", raw)
				}

				errObj, ok := raw["error"].(map[string]any)
				if !ok {
					t.Fatalf("error = %#v, want object", raw["error"])
				}
				if errObj["code"] != "dispatch_terminal" {
					t.Fatalf("error.code = %#v, want dispatch_terminal", errObj["code"])
				}

				example, _ := errObj["example"].(string)
				switch status {
				case "completed":
					want := fmt.Sprintf("agent-mux result %s --json", record.ID)
					if example != want {
						t.Fatalf("completed example = %q, want %q", example, want)
					}
				case "failed":
					want := fmt.Sprintf("agent-mux inspect %s --json", record.ID)
					if example != want {
						t.Fatalf("failed example = %q, want %q", example, want)
					}
				case "timed_out":
					want := fmt.Sprintf(`agent-mux -P=sol-ultra --recover=%s --cwd /repo "Continue from the existing edits..."`, record.ID)
					if example != want {
						t.Fatalf("timed_out example = %q, want %q", example, want)
					}
				}

				messages, err := steer.ReadInbox(record.ArtifactDir)
				if err != nil {
					t.Fatalf("ReadInbox: %v", err)
				}
				if len(messages) != 0 {
					t.Fatalf("terminal steer wrote inbox messages: %#v", messages)
				}
				if _, err := os.Stat(filepath.Join(record.ArtifactDir, controlFileName)); !os.IsNotExist(err) {
					t.Fatalf("terminal steer created control file; stat err=%v", err)
				}
			})
		}
	}
}

func TestSignalRejectsTimedOutDispatchWithRecoveryCommand(t *testing.T) {
	record := prepareTerminalSteerFixture(t, "timed_out", "sol-ultra", "/repo")

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	exitCode := run([]string{"--signal", record.ID, "too late"}, strings.NewReader(""), &stdout, &stderr)
	if exitCode != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q stdout=%q", exitCode, stderr.String(), stdout.String())
	}

	raw := decodeJSONMap(t, stdout.Bytes())
	if raw["kind"] != "error" || raw["action"] != "signal" || raw["dispatch_status"] != "timed_out" {
		t.Fatalf("terminal signal payload = %#v", raw)
	}
	errObj, _ := raw["error"].(map[string]any)
	if errObj["code"] != "dispatch_terminal" {
		t.Fatalf("error = %#v, want dispatch_terminal", errObj)
	}
	want := fmt.Sprintf(`agent-mux -P=sol-ultra --recover=%s --cwd /repo "Continue from the existing edits..."`, record.ID)
	if errObj["example"] != want {
		t.Fatalf("error.example = %#v, want %q", errObj["example"], want)
	}

	messages, err := steer.ReadInbox(record.ArtifactDir)
	if err != nil {
		t.Fatalf("ReadInbox: %v", err)
	}
	if len(messages) != 0 {
		t.Fatalf("terminal signal wrote inbox messages: %#v", messages)
	}
}

func TestSteerRejectsFinalizingDispatchBeforePersistentResult(t *testing.T) {
	actions := []struct {
		name   string
		invoke func(string, *bytes.Buffer) int
	}{
		{
			name: "abort_control",
			invoke: func(id string, stdout *bytes.Buffer) int {
				return runSteerCommand([]string{id, "abort"}, stdout, ioDiscard{})
			},
		},
		{
			name: "nudge",
			invoke: func(id string, stdout *bytes.Buffer) int {
				return runSteerCommand([]string{id, "nudge", "too late"}, stdout, ioDiscard{})
			},
		},
		{
			name: "redirect",
			invoke: func(id string, stdout *bytes.Buffer) int {
				return runSteerCommand([]string{id, "redirect", "too late"}, stdout, ioDiscard{})
			},
		},
		{
			name: "signal",
			invoke: func(id string, stdout *bytes.Buffer) int {
				var stderr bytes.Buffer
				return run([]string{"--signal", id, "too late"}, strings.NewReader(""), stdout, &stderr)
			},
		},
	}

	for _, action := range actions {
		t.Run(action.name, func(t *testing.T) {
			dispatchID, artifactDir := prepareSteerDispatchFixture(t, false)
			if action.name == "abort_control" {
				if err := os.Remove(filepath.Join(artifactDir, "host.pid")); err != nil {
					t.Fatalf("remove host.pid: %v", err)
				}
			}
			if err := dispatch.MarkDispatchFinalizing(dispatchID, "finalizing"); err != nil {
				t.Fatalf("MarkDispatchFinalizing: %v", err)
			}
			if _, err := dispatch.ReadPersistentResult(dispatchID); !os.IsNotExist(err) {
				t.Fatalf("persistent result exists before finalizing-window steer; err=%v", err)
			}

			var stdout bytes.Buffer
			if exitCode := action.invoke(dispatchID, &stdout); exitCode != 1 {
				t.Fatalf("exit code = %d, want 1; stdout=%q", exitCode, stdout.String())
			}
			raw := decodeJSONMap(t, stdout.Bytes())
			if raw["dispatch_status"] != "finalizing" {
				t.Fatalf("dispatch_status = %#v, want finalizing; raw=%#v", raw["dispatch_status"], raw)
			}
			if _, exists := raw["delivered"]; exists {
				t.Fatalf("finalizing response contains delivered: %#v", raw)
			}

			messages, err := steer.ReadInbox(artifactDir)
			if err != nil {
				t.Fatalf("ReadInbox: %v", err)
			}
			if len(messages) != 0 {
				t.Fatalf("finalizing steer wrote inbox messages: %#v", messages)
			}
			if _, err := os.Stat(filepath.Join(artifactDir, controlFileName)); !os.IsNotExist(err) {
				t.Fatalf("finalizing steer created control file; stat err=%v", err)
			}
		})
	}
}

func TestTerminalRecoveryCommandUsesTruthfulPlaceholders(t *testing.T) {
	isolateHome(t)

	dispatchID := "01TERMINALUNKNOWNMETADATA"
	artifactDir := t.TempDir()
	if err := dispatch.WriteStatusJSON(artifactDir, dispatch.LiveStatus{
		State:      "timed_out",
		DispatchID: dispatchID,
	}); err != nil {
		t.Fatalf("WriteStatusJSON: %v", err)
	}
	resolved := &dispatchRefResolution{
		InputRef:    dispatchID,
		DispatchID:  dispatchID,
		ArtifactDir: artifactDir,
	}
	terminal := freshTerminalDispatchState(resolved)
	if terminal == nil {
		t.Fatal("freshTerminalDispatchState = nil, want timed_out")
	}

	errObj := newTerminalDispatchError(resolved, terminal, "nudge")
	want := fmt.Sprintf(`agent-mux -P=<profile> --recover=%s --cwd <cwd> "Continue from the existing edits..."`, dispatchID)
	if errObj.Example != want {
		t.Fatalf("example = %q, want %q", errObj.Example, want)
	}
}

func TestSteerRejectsRunningDispatchWithKnownDeadHost(t *testing.T) {
	actions := []struct {
		name string
		args func(string) []string
	}{
		{
			name: "abort",
			args: func(id string) []string { return []string{id, "abort"} },
		},
		{
			name: "nudge",
			args: func(id string) []string { return []string{id, "nudge", "wrap up"} },
		},
		{
			name: "redirect",
			args: func(id string) []string { return []string{id, "redirect", "focus tests"} },
		},
	}

	for _, action := range actions {
		t.Run(action.name, func(t *testing.T) {
			dispatchID, artifactDir := prepareSteerDispatchFixture(t, false)
			// This is above the supported PID range on the target Unix
			// platforms, so signal 0 reports a positively known dead host.
			if err := os.WriteFile(filepath.Join(artifactDir, "host.pid"), []byte("1073741824\n"), 0o644); err != nil {
				t.Fatalf("write dead host.pid: %v", err)
			}

			var stdout bytes.Buffer
			exitCode := runSteerCommand(action.args(dispatchID), &stdout, ioDiscard{})
			if exitCode != 1 {
				t.Fatalf("exit code = %d, want 1; stdout=%q", exitCode, stdout.String())
			}
			raw := decodeJSONMap(t, stdout.Bytes())
			if raw["dispatch_status"] != "orphaned" {
				t.Fatalf("dispatch_status = %#v, want orphaned; raw=%#v", raw["dispatch_status"], raw)
			}
			if _, exists := raw["delivered"]; exists {
				t.Fatalf("orphan response contains delivered: %#v", raw)
			}

			messages, err := steer.ReadInbox(artifactDir)
			if err != nil {
				t.Fatalf("ReadInbox: %v", err)
			}
			if len(messages) != 0 {
				t.Fatalf("orphan steer wrote inbox messages: %#v", messages)
			}
			if _, err := os.Stat(filepath.Join(artifactDir, controlFileName)); !os.IsNotExist(err) {
				t.Fatalf("orphan steer created control file; stat err=%v", err)
			}
		})
	}
}

func TestSteerPreservesLiveForegroundDispatchWithoutHostPID(t *testing.T) {
	actions := []struct {
		name          string
		args          func(string) []string
		wantMechanism string
		wantMessage   string
	}{
		{
			name:          "abort",
			args:          func(id string) []string { return []string{id, "abort"} },
			wantMechanism: "control_file",
		},
		{
			name:          "nudge",
			args:          func(id string) []string { return []string{id, "nudge", "wrap up"} },
			wantMechanism: "inbox",
			wantMessage:   "[NUDGE] wrap up",
		},
		{
			name:          "redirect",
			args:          func(id string) []string { return []string{id, "redirect", "focus tests"} },
			wantMechanism: "inbox",
			wantMessage:   "[REDIRECT] focus tests",
		},
	}

	for _, action := range actions {
		t.Run(action.name, func(t *testing.T) {
			dispatchID, artifactDir := prepareSteerDispatchFixture(t, false)
			if err := os.Remove(filepath.Join(artifactDir, "host.pid")); err != nil {
				t.Fatalf("remove host.pid: %v", err)
			}

			resolved, err := resolveDispatchReference(dispatchID)
			if err != nil {
				t.Fatalf("resolveDispatchReference: %v", err)
			}
			if terminal := freshTerminalDispatchState(resolved); terminal != nil {
				t.Fatalf("missing-PID foreground dispatch classified terminal: %#v", terminal)
			}

			var stdout bytes.Buffer
			exitCode := runSteerCommand(action.args(dispatchID), &stdout, ioDiscard{})
			if exitCode != 0 {
				t.Fatalf("exit code = %d, want 0; stdout=%q", exitCode, stdout.String())
			}
			raw := decodeJSONMap(t, stdout.Bytes())
			if raw["mechanism"] != action.wantMechanism || raw["delivered"] != true {
				t.Fatalf("steer response = %#v, want mechanism=%q delivered=true", raw, action.wantMechanism)
			}

			if action.name == "abort" {
				if cf := ReadControlFile(artifactDir); cf == nil || !cf.Abort {
					t.Fatalf("control file = %#v, want abort=true", cf)
				}
				return
			}
			messages, err := steer.ReadInbox(artifactDir)
			if err != nil {
				t.Fatalf("ReadInbox: %v", err)
			}
			if len(messages) != 1 || messages[0].Message != action.wantMessage {
				t.Fatalf("messages = %#v, want [%q]", messages, action.wantMessage)
			}
		})
	}
}

func TestInboxFallbackRejectsCompletionAfterLastUnlockedGuard(t *testing.T) {
	dispatchID, artifactDir := prepareSteerDispatchFixture(t, false)
	resolved, err := resolveDispatchReference(dispatchID)
	if err != nil {
		t.Fatalf("resolveDispatchReference: %v", err)
	}
	if terminal := freshTerminalDispatchState(resolved); terminal != nil {
		t.Fatalf("initial terminal state = %#v, want live", terminal)
	}

	record := dispatch.DispatchRecord{
		ID:          dispatchID,
		Status:      "completed",
		Engine:      "codex",
		Model:       "gpt-5.4",
		StartedAt:   "2026-07-24T10:00:00Z",
		EndedAt:     "2026-07-24T10:01:00Z",
		DurationMs:  60_000,
		Cwd:         artifactDir,
		ArtifactDir: artifactDir,
		Profile:     "sol-ultra",
	}

	// The hook runs after FIFO/support resolution and the unlocked prewrite
	// terminal check. Persisting here deterministically models completion in
	// the old check/write gap; the lifecycle-locked guard must reject it.
	var stdout bytes.Buffer
	exitCode := deliverSteerAfterInitialCheckWithHook(resolved, "nudge", "too late", &stdout, func() {
		writeStoreRecord(t, record, "completed during steering", true)
	})
	if exitCode != 1 {
		t.Fatalf("exit code = %d, want 1; stdout=%q", exitCode, stdout.String())
	}
	raw := decodeJSONMap(t, stdout.Bytes())
	if raw["dispatch_status"] != "completed" {
		t.Fatalf("dispatch_status = %#v, want completed; raw=%#v", raw["dispatch_status"], raw)
	}
	errObj, _ := raw["error"].(map[string]any)
	if errObj["code"] != "dispatch_terminal" {
		t.Fatalf("error.code = %#v, want dispatch_terminal", errObj["code"])
	}

	messages, err := steer.ReadInbox(artifactDir)
	if err != nil {
		t.Fatalf("ReadInbox: %v", err)
	}
	if len(messages) != 0 {
		t.Fatalf("race fallback wrote inbox messages: %#v", messages)
	}
}

func TestInboxFallbackRejectsFinalizingAfterLastUnlockedGuard(t *testing.T) {
	dispatchID, artifactDir := prepareSteerDispatchFixture(t, false)
	resolved, err := resolveDispatchReference(dispatchID)
	if err != nil {
		t.Fatalf("resolveDispatchReference: %v", err)
	}
	if terminal := freshTerminalDispatchState(resolved); terminal != nil {
		t.Fatalf("initial terminal state = %#v, want live", terminal)
	}

	var stdout bytes.Buffer
	exitCode := deliverSteerAfterInitialCheckWithHook(resolved, "nudge", "too late", &stdout, func() {
		if err := dispatch.MarkDispatchFinalizing(dispatchID, "finalizing"); err != nil {
			t.Fatalf("MarkDispatchFinalizing: %v", err)
		}
	})
	if exitCode != 1 {
		t.Fatalf("exit code = %d, want 1; stdout=%q", exitCode, stdout.String())
	}
	raw := decodeJSONMap(t, stdout.Bytes())
	if raw["dispatch_status"] != "finalizing" {
		t.Fatalf("dispatch_status = %#v, want finalizing; raw=%#v", raw["dispatch_status"], raw)
	}

	messages, err := steer.ReadInbox(artifactDir)
	if err != nil {
		t.Fatalf("ReadInbox: %v", err)
	}
	if len(messages) != 0 {
		t.Fatalf("finalizing race fallback wrote inbox messages: %#v", messages)
	}
}

func TestAbortRejectsCompletionBeforeLockedSIGTERM(t *testing.T) {
	dispatchID, artifactDir := prepareSteerDispatchFixture(t, false)
	resolved, err := resolveDispatchReference(dispatchID)
	if err != nil {
		t.Fatalf("resolveDispatchReference: %v", err)
	}
	if terminal := freshTerminalDispatchState(resolved); terminal != nil {
		t.Fatalf("initial terminal state = %#v, want live", terminal)
	}

	record := dispatch.DispatchRecord{
		ID:          dispatchID,
		Status:      "completed",
		Engine:      "codex",
		Model:       "gpt-5.4",
		StartedAt:   "2026-07-24T10:00:00Z",
		EndedAt:     "2026-07-24T10:01:00Z",
		DurationMs:  60_000,
		Cwd:         artifactDir,
		ArtifactDir: artifactDir,
		Profile:     "sol-ultra",
	}
	signalCalled := false
	var stdout bytes.Buffer
	exitCode := steerAbortAfterInitialCheckWithHook(
		resolved,
		&stdout,
		func() {
			writeStoreRecord(t, record, "completed before abort lock", true)
		},
		func(int) error {
			signalCalled = true
			return nil
		},
	)
	if exitCode != 1 {
		t.Fatalf("exit code = %d, want 1; stdout=%q", exitCode, stdout.String())
	}
	if signalCalled {
		t.Fatal("SIGTERM attempted after terminal result committed")
	}
	raw := decodeJSONMap(t, stdout.Bytes())
	if raw["dispatch_status"] != "completed" {
		t.Fatalf("dispatch_status = %#v, want completed; raw=%#v", raw["dispatch_status"], raw)
	}
	if _, err := os.Stat(filepath.Join(artifactDir, controlFileName)); !os.IsNotExist(err) {
		t.Fatalf("terminal abort created control file; stat err=%v", err)
	}
}

func TestFreshTerminalStatePrefersDurableResultOverRunningStatus(t *testing.T) {
	record := prepareTerminalSteerFixture(t, "timed_out", "sol-ultra", "/repo")
	if err := dispatch.WriteStatusJSON(record.ArtifactDir, dispatch.LiveStatus{
		State:        "running",
		DispatchID:   record.ID,
		LastActivity: "stale running state",
	}); err != nil {
		t.Fatalf("WriteStatusJSON: %v", err)
	}

	resolved, err := resolveDispatchReference(record.ID)
	if err != nil {
		t.Fatalf("resolveDispatchReference: %v", err)
	}
	terminal := freshTerminalDispatchState(resolved)
	if terminal == nil || terminal.Status != "timed_out" {
		t.Fatalf("terminal state = %#v, want timed_out from durable result", terminal)
	}
}

func prepareTerminalSteerFixture(t *testing.T, status, profile, cwd string) dispatch.DispatchRecord {
	t.Helper()
	isolateHome(t)

	name := strings.NewReplacer("/", "-", " ", "-").Replace(t.Name())
	record := dispatch.DispatchRecord{
		ID:          "01TERMINAL-" + name,
		Status:      status,
		Engine:      "codex",
		Model:       "gpt-5.4",
		StartedAt:   "2026-07-24T10:00:00Z",
		EndedAt:     "2026-07-24T10:01:00Z",
		DurationMs:  60_000,
		Cwd:         cwd,
		ArtifactDir: t.TempDir(),
		Profile:     profile,
	}
	writeStoreRecord(t, record, "terminal steer fixture", true)
	return record
}
