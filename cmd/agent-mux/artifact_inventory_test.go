package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buildoak/agent-mux/internal/dispatch"
	"github.com/buildoak/agent-mux/internal/types"
)

func TestLifecycleArtifactViewsBoundLargeInventory(t *testing.T) {
	isolateHome(t)

	record := testStoreRecord("01KMT4E7BBNN1KQEC8MYJRW5H5", "completed")
	writeStoreRecord(t, record, "large artifact response", true)
	total, rootDeliverable, workerReport := writeLifecycleLargeArtifactFixture(t, record.ArtifactDir)

	t.Run("result json", func(t *testing.T) {
		var stdout bytes.Buffer
		var stderr bytes.Buffer
		exitCode := run([]string{"result", "--json", "--artifacts", record.ID}, strings.NewReader(""), &stdout, &stderr)
		if exitCode != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", exitCode, stderr.String(), stdout.String())
		}

		payload := decodeJSONMap(t, stdout.Bytes())
		assertLifecycleArtifactInventory(t, payload, record.ArtifactDir, total, rootDeliverable, workerReport)
	})

	t.Run("result human", func(t *testing.T) {
		var stdout bytes.Buffer
		var stderr bytes.Buffer
		exitCode := run([]string{"result", "--artifacts", record.ID}, strings.NewReader(""), &stdout, &stderr)
		if exitCode != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", exitCode, stderr.String(), stdout.String())
		}

		out := stdout.String()
		for _, want := range []string{
			fmt.Sprintf("showing %d of %d public artifacts", dispatch.MaxReportedArtifacts, total),
			"additional artifacts remain under " + record.ArtifactDir,
			rootDeliverable,
			workerReport,
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("stdout missing %q: %q", want, out)
			}
		}
	})

	t.Run("inspect json", func(t *testing.T) {
		var stdout bytes.Buffer
		var stderr bytes.Buffer
		exitCode := run([]string{"inspect", "--json", record.ID}, strings.NewReader(""), &stdout, &stderr)
		if exitCode != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", exitCode, stderr.String(), stdout.String())
		}

		payload := decodeJSONMap(t, stdout.Bytes())
		assertLifecycleArtifactInventory(t, payload, record.ArtifactDir, total, rootDeliverable, workerReport)
	})

	t.Run("inspect human", func(t *testing.T) {
		var stdout bytes.Buffer
		var stderr bytes.Buffer
		exitCode := run([]string{"inspect", record.ID}, strings.NewReader(""), &stdout, &stderr)
		if exitCode != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", exitCode, stderr.String(), stdout.String())
		}
		if !strings.Contains(stdout.String(), fmt.Sprintf("showing %d of %d public artifacts", dispatch.MaxReportedArtifacts, total)) {
			t.Fatalf("stdout missing truncation notice: %q", stdout.String())
		}
	})
}

func TestLifecycleArtifactViewSmallInventoryKeepsShape(t *testing.T) {
	isolateHome(t)

	record := testStoreRecord("01KMT4E7CDDD1KQEC8MYJRW9Z9", "completed")
	writeStoreRecord(t, record, "small artifact response", true)
	first := filepath.Join(record.ArtifactDir, "a.txt")
	second := filepath.Join(record.ArtifactDir, "nested", "b.txt")
	if err := os.MkdirAll(filepath.Dir(second), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, []byte("public"), 0o644); err != nil {
			t.Fatalf("WriteFile(%s): %v", path, err)
		}
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	exitCode := run([]string{"result", "--json", "--artifacts", record.ID}, strings.NewReader(""), &stdout, &stderr)
	if exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", exitCode, stderr.String(), stdout.String())
	}

	payload := decodeJSONMap(t, stdout.Bytes())
	if _, exists := payload["artifacts_total"]; exists {
		t.Fatalf("small artifact payload unexpectedly contains artifacts_total: %#v", payload)
	}
	if _, exists := payload["artifacts_truncated"]; exists {
		t.Fatalf("small artifact payload unexpectedly contains artifacts_truncated: %#v", payload)
	}
	artifacts, ok := payload["artifacts"].([]any)
	if !ok || len(artifacts) != 2 {
		t.Fatalf("artifacts = %#v, want two paths", payload["artifacts"])
	}
	if artifacts[0] != first || artifacts[1] != second {
		t.Fatalf("artifacts = %#v, want [%q %q]", artifacts, first, second)
	}
}

func TestInspectJSONPreservesNullArtifactsWithoutKnownArtifactRoot(t *testing.T) {
	isolateHome(t)

	spec := &types.DispatchSpec{
		DispatchID: "01LEGACYNOARTIFACTROOT",
		Engine:     "codex",
		Model:      "gpt-5.4",
		Prompt:     "legacy dispatch",
		Cwd:        t.TempDir(),
	}
	annotations := types.DispatchAnnotations{}
	if err := dispatch.WritePersistentMeta(spec, annotations); err != nil {
		t.Fatalf("WritePersistentMeta: %v", err)
	}
	result := &types.DispatchResult{
		SchemaVersion: 1,
		Status:        types.StatusCompleted,
		DispatchID:    spec.DispatchID,
		Response:      "done",
		Artifacts:     []string{},
		Activity:      &types.DispatchActivity{},
		Metadata: &types.DispatchMetadata{
			Engine: spec.Engine,
			Model:  spec.Model,
			Tokens: &types.TokenUsage{},
		},
	}
	if err := dispatch.WritePersistentResult(spec, annotations, result, "done", "2026-07-24T10:00:00Z", "2026-07-24T10:01:00Z"); err != nil {
		t.Fatalf("WritePersistentResult: %v", err)
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	exitCode := run([]string{"inspect", "--json", spec.DispatchID}, strings.NewReader(""), &stdout, &stderr)
	if exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", exitCode, stderr.String(), stdout.String())
	}
	payload := decodeJSONMap(t, stdout.Bytes())
	if payload["artifact_dir"] != "" {
		t.Fatalf("artifact_dir = %#v, want empty", payload["artifact_dir"])
	}
	if artifacts, exists := payload["artifacts"]; !exists || artifacts != nil {
		t.Fatalf("artifacts = %#v (exists=%t), want JSON null", artifacts, exists)
	}
}

func writeLifecycleLargeArtifactFixture(t *testing.T, artifactDir string) (total int, rootDeliverable, workerReport string) {
	t.Helper()

	cacheDir := filepath.Join(artifactDir, "aaa-cache", "index")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(cache): %v", err)
	}
	cacheFiles := dispatch.MaxReportedArtifacts + 30
	for i := 0; i < cacheFiles; i++ {
		path := filepath.Join(cacheDir, fmt.Sprintf("%04d.idx", i))
		if err := os.WriteFile(path, []byte("cache"), 0o644); err != nil {
			t.Fatalf("WriteFile(cache %d): %v", i, err)
		}
	}

	rootDeliverable = filepath.Join(artifactDir, "zz-final-deliverable.md")
	workerReport = filepath.Join(artifactDir, "worker_report.json")
	for _, path := range []string{rootDeliverable, workerReport} {
		if err := os.WriteFile(path, []byte("deliverable"), 0o644); err != nil {
			t.Fatalf("WriteFile(%s): %v", path, err)
		}
	}
	for _, name := range []string{"grok_prompt.md", "grok_resume_1.md", "token-bearing.log"} {
		if err := os.WriteFile(filepath.Join(artifactDir, name), []byte("private"), 0o644); err != nil {
			t.Fatalf("WriteFile(private %s): %v", name, err)
		}
	}
	return cacheFiles + 2, rootDeliverable, workerReport
}

func assertLifecycleArtifactInventory(t *testing.T, payload map[string]any, artifactDir string, total int, required ...string) {
	t.Helper()

	if payload["artifact_dir"] != artifactDir {
		t.Fatalf("artifact_dir = %#v, want %q", payload["artifact_dir"], artifactDir)
	}
	if payload["artifacts_total"] != float64(total) {
		t.Fatalf("artifacts_total = %#v, want %d", payload["artifacts_total"], total)
	}
	if payload["artifacts_truncated"] != true {
		t.Fatalf("artifacts_truncated = %#v, want true", payload["artifacts_truncated"])
	}
	artifacts, ok := payload["artifacts"].([]any)
	if !ok {
		t.Fatalf("artifacts = %#v, want array", payload["artifacts"])
	}
	if len(artifacts) != dispatch.MaxReportedArtifacts {
		t.Fatalf("len(artifacts) = %d, want %d", len(artifacts), dispatch.MaxReportedArtifacts)
	}

	joined := fmt.Sprint(artifacts)
	for _, want := range required {
		if !strings.Contains(joined, want) {
			t.Fatalf("bounded artifacts missing %q: %s", want, joined)
		}
	}
	for _, privateName := range []string{"grok_prompt.md", "grok_resume_1.md", "token-bearing.log"} {
		if strings.Contains(joined, privateName) {
			t.Fatalf("bounded artifacts leaked private file %q: %s", privateName, joined)
		}
	}
}
