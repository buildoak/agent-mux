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
	"github.com/buildoak/agent-mux/internal/report"
	"github.com/buildoak/agent-mux/internal/types"
)

func grokReportSpec(t *testing.T, script string) *types.DispatchSpec {
	t.Helper()
	fixtures, err := filepath.Abs("../../tests/fixtures/grok-cli/1.0.112")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GROK_FIXTURES", fixtures)
	installFakeGrok(t, "#!/bin/sh\nset -eu\n"+script)
	spec := testGrokDispatchSpec(t.TempDir())
	spec.Cwd = t.TempDir()
	spec.EngineOpts["grok-worker-report-schema"] = report.SchemaID
	spec.EngineOpts["grok-session-id"] = "11111111-2222-4333-8444-555555555555"
	return spec
}

func TestGrokReportPublicationWaitsForFinalSuccess(t *testing.T) {
	for _, tc := range []struct{ name, trailer, code string }{
		{"success", "exit 0", ""},
		{"malformed", "echo '{bad'", "output_parse_error"},
		{"truncated", "printf '{'", "output_parse_error"},
		{"nonzero", "exit 7", "process_killed"},
		{"collision", "exit 0", "report_publish_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := grokReportSpec(t, "/bin/cat \"$GROK_FIXTURES/report.json\"\n"+tc.trailer+"\n")
			path := filepath.Join(spec.ArtifactDir, "worker_report.json")
			if tc.name == "collision" {
				if err := os.WriteFile(path, []byte("caller-owned"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			result, err := NewLoopEngine(&adapter.GrokAdapter{}, io.Discard, nil).Dispatch(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			data, readErr := os.ReadFile(path)
			if tc.name == "success" {
				if result.Status != types.StatusCompleted || !strings.Contains(result.Response, "GROK_REPORT_VALID") || readErr != nil || !slices.Contains(result.Artifacts, path) {
					t.Fatalf("successful report missing: %+v %v", result, readErr)
				}
				return
			}
			if result.Status != types.StatusFailed || result.Error == nil || result.Error.Code != tc.code {
				t.Fatalf("expected failed dispatch, code %q: %+v %+v", tc.code, result, result.Error)
			}
			if result.Response != "" {
				t.Fatal("failed dispatch returned a rendered worker report")
			}
			if tc.name == "collision" {
				if readErr != nil || string(data) != "caller-owned" {
					t.Fatal("preexisting report was changed")
				}
			} else if !os.IsNotExist(readErr) || slices.Contains(result.Artifacts, path) {
				t.Fatalf("failed dispatch published a report: %+v, %v", result, readErr)
			}
		})
	}
}

func TestGrokReportRefusedResumeDoesNotPublishEarlierGeneration(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv("GROK_READY", ready)
	spec := grokReportSpec(t, `
for arg in "$@"; do
  if [ "$arg" = "--resume" ]; then
    /bin/cat "$GROK_FIXTURES/refuse.json"
    exit 0
  fi
done
/bin/cat "$GROK_FIXTURES/report.json"
trap 'exit 0' TERM
: > "$GROK_READY"
while :; do /bin/sleep 0.1; done
`)
	result := runDispatchWithInboxMessageAndSpec(t, &adapter.GrokAdapter{}, spec, ready, "resume the report")
	if result.Status != types.StatusFailed || result.Error == nil || result.Error.Code != "provider_refusal" || result.Response != "" {
		t.Fatalf("refusal was lost: %+v %+v", result, result.Error)
	}
	path := filepath.Join(spec.ArtifactDir, "worker_report.json")
	if _, err := os.Lstat(path); !os.IsNotExist(err) || slices.Contains(result.Artifacts, path) {
		t.Fatalf("stale report published: %+v %v", result, err)
	}
}
