package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buildoak/agent-mux/internal/dispatch"
	"github.com/buildoak/agent-mux/internal/types"
)

func TestAsyncRequiresDurableStatusBeforeAcknowledging(t *testing.T) {
	isolateHome(t)
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "status.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	spec := &types.DispatchSpec{Engine: "codex", DispatchID: "01TEST", ArtifactDir: dir}
	var stdout bytes.Buffer
	if code := runAsyncDispatch(context.Background(), spec, types.DispatchAnnotations{}, io.Discard, &stdout, false, false, nil); code != 1 {
		t.Fatalf("exit=%d, stdout=%s", code, stdout.String())
	}
	result := decodeResult(t, stdout.Bytes())
	if result.Error == nil || result.Error.Code != "artifact_dir_unwritable" || !strings.Contains(result.Error.Message, "status.json") || strings.Contains(stdout.String(), "async_started") {
		t.Fatalf("startup error = %s", stdout.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "host.pid")); !os.IsNotExist(err) {
		t.Fatalf("host.pid survived failure: %v", err)
	}
	if stored, err := dispatch.ReadPersistentResult(spec.DispatchID); err != nil || stored == nil || stored.Status != types.StatusFailed || stored.Error == nil || stored.Error.Code != "artifact_dir_unwritable" {
		t.Fatalf("missing terminal startup failure: result=%+v err=%v", stored, err)
	}
}

type failedAckWriter struct{}

func (failedAckWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestAsyncFailedAcknowledgementStopsBeforeDispatch(t *testing.T) {
	isolateHome(t)
	t.Setenv("PATH", t.TempDir())
	spec := &types.DispatchSpec{Engine: "codex", DispatchID: "01TEST", ArtifactDir: t.TempDir()}
	if code := runAsyncDispatch(context.Background(), spec, types.DispatchAnnotations{}, io.Discard, failedAckWriter{}, false, false, nil); code != 1 {
		t.Fatalf("exit=%d", code)
	}
	status, err := dispatch.ReadStatusJSON(spec.ArtifactDir)
	if err != nil || status.State != "failed" || status.LastActivity != "ack_failed" {
		t.Fatalf("status = %#v, err=%v", status, err)
	}
	if stored, err := dispatch.ReadPersistentResult(spec.DispatchID); err != nil || stored == nil || stored.Status != types.StatusFailed || stored.Error == nil || stored.Error.Code != "startup_failed" {
		t.Fatalf("missing terminal ack failure: result=%+v err=%v", stored, err)
	}
}

func TestCodexAsyncToolCountIncludesCommandsOnce(t *testing.T) {
	spec := &types.DispatchSpec{Engine: "codex", DispatchID: "01TEST", ArtifactDir: t.TempDir()}
	result := &types.DispatchResult{Activity: &types.DispatchActivity{ToolCalls: []string{"command_execution", "exec"}, CommandsRun: []string{"pwd"}}}
	if status := finalAsyncStatus(spec, result, "completed"); status.ToolsUsed != 2 {
		t.Errorf("tools_used = %d, want 2", status.ToolsUsed)
	}
}

func TestFinalAsyncStatusPreservesLoopFields(t *testing.T) {
	artifactDir := t.TempDir()
	spec := &types.DispatchSpec{DispatchID: "01TEST", ArtifactDir: artifactDir}
	if err := dispatch.WriteStatusJSON(artifactDir, dispatch.LiveStatus{
		State:          "running",
		ElapsedS:       1,
		LastActivity:   "session discovered",
		ToolsUsed:      2,
		FilesChanged:   3,
		StdinPipeReady: true,
		DispatchID:     spec.DispatchID,
		SessionID:      "session-123",
	}); err != nil {
		t.Fatal(err)
	}

	status := finalAsyncStatus(spec, &types.DispatchResult{
		DurationMS: 42000,
		Metadata:   &types.DispatchMetadata{SessionID: "result-session"},
	}, "completed")

	if status.State != "completed" {
		t.Fatalf("State=%q, want completed", status.State)
	}
	if status.ElapsedS != 42 {
		t.Fatalf("ElapsedS=%d, want 42", status.ElapsedS)
	}
	if status.LastActivity != "done" {
		t.Fatalf("LastActivity=%q, want done", status.LastActivity)
	}
	if status.SessionID != "session-123" {
		t.Fatalf("SessionID=%q, want preserved session-123", status.SessionID)
	}
	if !status.StdinPipeReady {
		t.Fatal("StdinPipeReady=false, want preserved true")
	}
	if status.ToolsUsed != 2 || status.FilesChanged != 3 {
		t.Fatalf("activity=%d/%d, want preserved 2/3", status.ToolsUsed, status.FilesChanged)
	}
}

func TestFinalAsyncStatusFallsBackToResultSession(t *testing.T) {
	artifactDir := t.TempDir()
	spec := &types.DispatchSpec{DispatchID: "01TEST", ArtifactDir: artifactDir}

	status := finalAsyncStatus(spec, &types.DispatchResult{
		DurationMS: 1000,
		Metadata:   &types.DispatchMetadata{SessionID: "result-session"},
	}, "completed")

	if status.SessionID != "result-session" {
		t.Fatalf("SessionID=%q, want result-session", status.SessionID)
	}
	if status.DispatchID != spec.DispatchID {
		t.Fatalf("DispatchID=%q, want %q", status.DispatchID, spec.DispatchID)
	}
}
