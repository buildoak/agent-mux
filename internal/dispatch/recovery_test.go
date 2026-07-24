package dispatch

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buildoak/agent-mux/internal/types"
)

func TestRecoverDispatch_NotFound(t *testing.T) {
	dispatchID := "missing-" + strings.ReplaceAll(time.Now().UTC().Format(time.RFC3339Nano), ":", "-")

	_, err := RecoverDispatch(dispatchID)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "no artifact directory") {
		t.Fatalf("expected not found error, got %v", err)
	}
}

func TestRecoverDispatch_ValidDir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dispatchID := "valid-" + strings.ReplaceAll(time.Now().UTC().Format(time.RFC3339Nano), ":", "-")
	artifactDir := t.TempDir()
	spec := &types.DispatchSpec{
		DispatchID:  dispatchID,
		Engine:      "codex",
		Model:       "gpt-5.4",
		Cwd:         "/tmp",
		ArtifactDir: artifactDir,
		Prompt:      "recover test",
	}
	annotations := types.DispatchAnnotations{}

	if err := WritePersistentMeta(spec, annotations); err != nil {
		t.Fatalf("WritePersistentMeta: %v", err)
	}
	if err := WriteDispatchRef(artifactDir, spec.DispatchID); err != nil {
		t.Fatalf("WriteDispatchRef: %v", err)
	}
	artifactPath := filepath.Join(artifactDir, "notes.txt")
	if err := os.WriteFile(artifactPath, []byte("artifact"), 0o644); err != nil {
		t.Fatalf("write artifact: %v", err)
	}

	ctx, err := RecoverDispatch(dispatchID)
	if err != nil {
		t.Fatalf("RecoverDispatch: %v", err)
	}
	if ctx.DispatchID != dispatchID {
		t.Fatalf("DispatchID = %q, want %q", ctx.DispatchID, dispatchID)
	}
	if ctx.ArtifactDir != artifactDir {
		t.Fatalf("ArtifactDir = %q, want %q", ctx.ArtifactDir, artifactDir)
	}
	if ctx.OriginalMeta == nil {
		t.Fatal("OriginalMeta is nil")
	}
	if len(ctx.Artifacts) != 1 || ctx.Artifacts[0] != artifactPath {
		t.Fatalf("Artifacts = %#v, want %q", ctx.Artifacts, artifactPath)
	}
	if ctx.ArtifactsTotal != 1 || ctx.ArtifactsTruncated {
		t.Fatalf("artifact inventory = total %d truncated %t, want 1 false", ctx.ArtifactsTotal, ctx.ArtifactsTruncated)
	}
}

func TestRecoverDispatchLargeInventoryKeepsRootAndTruncationAwareness(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dispatchID := "large-recovery"
	artifactDir := t.TempDir()
	spec := &types.DispatchSpec{
		DispatchID:  dispatchID,
		Engine:      "codex",
		Model:       "gpt-5.4",
		Cwd:         "/tmp",
		ArtifactDir: artifactDir,
		Prompt:      "recover a large artifact tree",
	}
	if err := WritePersistentMeta(spec, types.DispatchAnnotations{}); err != nil {
		t.Fatalf("WritePersistentMeta: %v", err)
	}
	if err := WriteDispatchRef(artifactDir, spec.DispatchID); err != nil {
		t.Fatalf("WriteDispatchRef: %v", err)
	}
	total, rootDeliverable, _, workerReport := writeLargeArtifactFixture(t, artifactDir)

	ctx, err := RecoverDispatch(dispatchID)
	if err != nil {
		t.Fatalf("RecoverDispatch: %v", err)
	}
	if ctx.ArtifactDir != artifactDir {
		t.Fatalf("ArtifactDir = %q, want %q", ctx.ArtifactDir, artifactDir)
	}
	if ctx.ArtifactsTotal != total || !ctx.ArtifactsTruncated {
		t.Fatalf("artifact inventory = total %d truncated %t, want %d true", ctx.ArtifactsTotal, ctx.ArtifactsTruncated, total)
	}
	if len(ctx.Artifacts) != MaxReportedArtifacts {
		t.Fatalf("len(Artifacts) = %d, want cap %d", len(ctx.Artifacts), MaxReportedArtifacts)
	}
	for _, want := range []string{rootDeliverable, workerReport} {
		if !containsArtifactPath(ctx.Artifacts, want) {
			t.Fatalf("recovery inventory omitted protected deliverable %q", want)
		}
	}

	prompt := BuildRecoveryPrompt(ctx, "Finish verification.")
	for _, want := range []string{
		"Artifact root from previous run: " + artifactDir,
		fmt.Sprintf("showing %d of %d public files", MaxReportedArtifacts, total),
		"Additional public artifacts remain under " + artifactDir,
		"Inspect the artifact root before assuming a deliverable is missing.",
		"Finish verification.",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("recovery prompt missing %q: %q", want, prompt)
		}
	}
	for _, privateName := range []string{"grok_prompt.md", "grok_resume_1.md", "token-bearing.log"} {
		if strings.Contains(prompt, privateName) {
			t.Fatalf("recovery prompt leaked private artifact %q: %q", privateName, prompt)
		}
	}
}

func TestRecoverDispatchExcludesPrivateDiagnosticsFromPrompt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dispatchID := "private-recovery"
	artifactDir := t.TempDir()
	spec := &types.DispatchSpec{
		DispatchID:  dispatchID,
		Engine:      "agy",
		Model:       "agy-provider",
		Cwd:         "/tmp",
		ArtifactDir: artifactDir,
		Prompt:      "recover without private diagnostics",
	}
	if err := WritePersistentMeta(spec, types.DispatchAnnotations{}); err != nil {
		t.Fatalf("WritePersistentMeta: %v", err)
	}
	if err := WriteDispatchRef(artifactDir, spec.DispatchID); err != nil {
		t.Fatalf("WriteDispatchRef: %v", err)
	}

	publicArtifact := filepath.Join(artifactDir, "worker-notes.md")
	for _, path := range []string{
		filepath.Join(artifactDir, "agy.log"),
		filepath.Join(artifactDir, "raw_stdout.txt"),
		filepath.Join(artifactDir, "provider-internal.trace"),
		filepath.Join(artifactDir, "grok_prompt.md"),
		filepath.Join(artifactDir, "grok_resume_1.md"),
		filepath.Join(artifactDir, "grok.debug.log"),
		filepath.Join(artifactDir, "grok-trace.tar.gz"),
		filepath.Join(artifactDir, "auth.json"),
		filepath.Join(artifactDir, "config.toml"),
		filepath.Join(artifactDir, "user-settings.json"),
		filepath.Join(artifactDir, "models_cache.json"),
		filepath.Join(artifactDir, "session.jsonl"),
		filepath.Join(artifactDir, "updates.jsonl"),
		filepath.Join(artifactDir, "summary.json"),
		filepath.Join(artifactDir, "signals.json"),
		filepath.Join(artifactDir, "trace-local.tar.gz"),
		filepath.Join(artifactDir, "export-session.md"),
		filepath.Join(artifactDir, "grok-private-debug.json"),
		filepath.Join(artifactDir, "provider_diagnostic_auth.log"),
		filepath.Join(artifactDir, "token-bearing.log"),
		publicArtifact,
	} {
		if err := os.WriteFile(path, []byte("artifact"), 0o644); err != nil {
			t.Fatalf("write artifact %s: %v", path, err)
		}
	}

	ctx, err := RecoverDispatch(dispatchID)
	if err != nil {
		t.Fatalf("RecoverDispatch: %v", err)
	}
	if len(ctx.Artifacts) != 1 || ctx.Artifacts[0] != publicArtifact {
		t.Fatalf("Artifacts = %#v, want only %q", ctx.Artifacts, publicArtifact)
	}

	prompt := BuildRecoveryPrompt(ctx, "")
	for _, privateName := range []string{"agy.log", "raw_stdout.txt", "provider-internal.trace", "grok_prompt.md", "grok_resume_1.md", "grok.debug.log", "grok-trace.tar.gz", "auth.json", "config.toml", "user-settings.json", "models_cache.json", "session.jsonl", "updates.jsonl", "summary.json", "signals.json", "trace-local.tar.gz", "export-session.md", "grok-private-debug.json", "provider_diagnostic_auth.log", "token-bearing.log"} {
		if strings.Contains(prompt, privateName) {
			t.Fatalf("recovery prompt leaked %s: %q", privateName, prompt)
		}
	}
	if !strings.Contains(prompt, publicArtifact) {
		t.Fatalf("recovery prompt missing public artifact %q: %q", publicArtifact, prompt)
	}
}

func TestRegisterDispatchSpecPersistsMetadata(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	artifactDir := t.TempDir()
	spec := &types.DispatchSpec{
		DispatchID:  "traceable-dispatch",
		ArtifactDir: artifactDir,
		Engine:      "codex",
		Model:       "gpt-5.4",
		Prompt:      "traceability",
	}

	if err := RegisterDispatchSpec(spec); err != nil {
		t.Fatalf("RegisterDispatchSpec: %v", err)
	}

	meta, err := ReadPersistentMeta(spec.DispatchID)
	if err != nil {
		t.Fatalf("ReadPersistentMeta: %v", err)
	}
	if meta.ArtifactDir != artifactDir {
		t.Fatalf("artifact_dir = %q, want %q", meta.ArtifactDir, artifactDir)
	}
}

func TestResolveArtifactDirUsesPersistentMeta(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dispatchID := "persisted-artifact"
	artifactDir := t.TempDir()
	spec := &types.DispatchSpec{
		DispatchID:  dispatchID,
		ArtifactDir: artifactDir,
		Engine:      "codex",
		Model:       "gpt-5.4",
		Prompt:      "artifact dir",
	}
	if err := RegisterDispatchSpec(spec); err != nil {
		t.Fatalf("RegisterDispatchSpec: %v", err)
	}

	resolved, err := ResolveArtifactDir(dispatchID)
	if err != nil {
		t.Fatalf("ResolveArtifactDir: %v", err)
	}
	if resolved != artifactDir {
		t.Fatalf("resolved = %q, want %q", resolved, artifactDir)
	}
}

func TestResolveControlRecordUsesDispatchDirMeta(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dispatchID := "control-ref"
	spec := &types.DispatchSpec{
		DispatchID:  dispatchID,
		ArtifactDir: t.TempDir(),
		Engine:      "codex",
		Model:       "gpt-5.4",
		Prompt:      "control record",
	}
	if err := RegisterDispatchSpec(spec); err != nil {
		t.Fatalf("RegisterDispatchSpec: %v", err)
	}

	record, err := ResolveControlRecord(dispatchID[:8])
	if err != nil {
		t.Fatalf("ResolveControlRecord: %v", err)
	}
	if record.DispatchID != dispatchID {
		t.Fatalf("dispatch_id = %q, want %q", record.DispatchID, dispatchID)
	}
}

func TestDefaultArtifactDirRejectsInvalidDispatchID(t *testing.T) {
	if _, err := DefaultArtifactDir("../bad"); err == nil {
		t.Fatal("DefaultArtifactDir error = nil, want invalid dispatch ID error")
	}
}

func TestResolveArtifactDirRejectsInvalidDispatchID(t *testing.T) {
	_, err := ResolveArtifactDir("../bad")
	if err == nil {
		t.Fatal("ResolveArtifactDir error = nil, want invalid dispatch ID error")
	}
	if !strings.Contains(err.Error(), "invalid dispatch ID") {
		t.Fatalf("error = %q, want invalid dispatch ID message", err)
	}
}

func TestBuildRecoveryPrompt_ContainsDispatchID(t *testing.T) {
	ctx := &RecoveryContext{
		DispatchID: "abc123",
		OriginalMeta: &DispatchMeta{
			Status:     "timed_out",
			PromptHash: "sha256:1234",
		},
	}

	prompt := BuildRecoveryPrompt(ctx, "")
	if !strings.Contains(prompt, "abc123") {
		t.Fatalf("prompt missing dispatch ID: %q", prompt)
	}
}
