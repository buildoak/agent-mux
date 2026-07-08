package report

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAndSanitizeJSONRedactsBeforeCanonicalOutput(t *testing.T) {
	cwd := filepath.Clean("/Users/otonashi/thinking/building/agent-mux")
	artifactDir := filepath.Join(cwd, ".agent-mux", "artifacts")
	dispatchStore := filepath.Clean("/Users/otonashi/.agent-mux/dispatches")
	ctx := SanitizeContext{
		Cwd:              cwd,
		ArtifactDir:      artifactDir,
		DispatchStoreDir: dispatchStore,
	}

	raw := WorkerReportV1{
		Schema:  SchemaID,
		Status:  StatusDone,
		Summary: "Finished with PRIVATE_GROK_SUMMARY and Authorization: Bearer secret-value near /etc/passwd and ~/.grok/auth.json",
		Done: []string{
			"Changed " + filepath.Join(cwd, "internal/report/report.go"),
			"Left sk-testsecret123456789 in text and grok_prompt.json in a note",
		},
		Found: []string{"provider token=xox-token-should-be-sanitized"},
		Evidence: []Evidence{
			{Kind: EvidenceCommand, Value: "cat /etc/shadow", Result: "PRIVATE_GROK_EVIDENCE xox-token-should-be-sanitized"},
			{Kind: EvidenceFile, Value: filepath.Join(cwd, "internal/engine/adapter/grok.go"), Result: "source path is safe"},
		},
		Blocked: []string{"No blocker; debug file grok.debug.log stayed private"},
		Next:    []string{"Persist " + filepath.Join(artifactDir, "worker_report.json")},
		FilesChanged: []string{
			filepath.Join(cwd, "internal/report/report.go"),
			"internal/engine/adapter/grok.go",
			"internal/auth/auth.go",
			"grok_prompt.json",
			"grok_private_report.json",
			"token-bearing.log",
			"../escape.txt",
			"/tmp/outside/private.txt",
		},
		Artifacts: []string{
			filepath.Join(artifactDir, "worker_report.json"),
			filepath.Join(artifactDir, "grok.debug.log"),
			filepath.Join(dispatchStore, "01ABCDEF", "public.txt"),
			"/etc/shadow",
		},
		Verification: []VerificationStep{
			{Command: "go test ./internal/report -count=1", Status: "passed", OutputSummary: "ok with PRIVATE_GROK_TEST"},
		},
	}
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}

	sanitized, canonical, err := ParseAndSanitizeJSON(data, ctx)
	if err != nil {
		t.Fatalf("ParseAndSanitizeJSON() error = %v", err)
	}

	public := string(canonical)
	for _, leak := range []string{
		"PRIVATE_GROK_",
		"secret-value",
		"sk-testsecret123456789",
		"xox-token-should-be-sanitized",
		"/etc/passwd",
		"/etc/shadow",
		"~/.grok/auth.json",
		"grok_prompt.json",
		"grok_private_report.json",
		"grok.debug.log",
		"token-bearing.log",
		"../escape.txt",
		"/tmp/outside/private.txt",
	} {
		if strings.Contains(public, leak) {
			t.Fatalf("canonical JSON leaked %q:\n%s", leak, public)
		}
	}

	for _, want := range []string{
		"<redacted-grok-private>",
		"<redacted-token>",
		"<redacted-path>",
		"<redacted-private-artifact>",
		filepath.ToSlash("internal/engine/adapter/grok.go"),
		filepath.ToSlash("internal/auth/auth.go"),
		filepath.Join(artifactDir, "worker_report.json"),
		filepath.Join(dispatchStore, "01ABCDEF", "public.txt"),
	} {
		if !strings.Contains(public, want) {
			t.Fatalf("canonical JSON missing %q:\n%s", want, public)
		}
	}
	if err := Validate(*sanitized); err != nil {
		t.Fatalf("sanitized report failed validation: %v", err)
	}
}

func TestValidateGoldenCases(t *testing.T) {
	valid := validReport()
	long := strings.Repeat("x", MaxSummaryLen+1)

	tests := []struct {
		name      string
		report    WorkerReportV1
		wantError string
	}{
		{name: "valid", report: valid},
		{
			name: "schema",
			report: func() WorkerReportV1 {
				r := valid
				r.Schema = "wrong"
				return r
			}(),
			wantError: "schema must be",
		},
		{
			name: "status",
			report: func() WorkerReportV1 {
				r := valid
				r.Status = Status("unknown")
				return r
			}(),
			wantError: "status must be",
		},
		{
			name: "summary required",
			report: func() WorkerReportV1 {
				r := valid
				r.Summary = " "
				return r
			}(),
			wantError: "summary is required",
		},
		{
			name: "summary bounded",
			report: func() WorkerReportV1 {
				r := valid
				r.Summary = long
				return r
			}(),
			wantError: "summary exceeds",
		},
		{
			name: "evidence kind",
			report: func() WorkerReportV1 {
				r := valid
				r.Evidence = []Evidence{{Kind: EvidenceKind("native_tool"), Value: "x", Result: "y"}}
				return r
			}(),
			wantError: "evidence[0].kind is invalid",
		},
		{
			name: "arrays required",
			report: func() WorkerReportV1 {
				r := valid
				r.Done = nil
				return r
			}(),
			wantError: "done must be an array",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(tt.report)
			if tt.wantError == "" {
				if err != nil {
					t.Fatalf("Validate() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("Validate() error = %v, want containing %q", err, tt.wantError)
			}
		})
	}
}

func TestSchemaJSONMatchesValidatorConstants(t *testing.T) {
	data, err := SchemaJSON()
	if err != nil {
		t.Fatalf("SchemaJSON() error = %v", err)
	}

	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	if got := schema["$id"]; got != SchemaURI {
		t.Fatalf("$id = %v, want %q", got, SchemaURI)
	}
	if got := schema["additionalProperties"]; got != false {
		t.Fatalf("additionalProperties = %v, want false", got)
	}

	props := schema["properties"].(map[string]any)
	status := props["status"].(map[string]any)
	assertStringSet(t, status["enum"].([]any), []string{"done", "partial", "blocked", "failed"})

	evidence := props["evidence"].(map[string]any)
	items := evidence["items"].(map[string]any)
	evidenceProps := items["properties"].(map[string]any)
	kind := evidenceProps["kind"].(map[string]any)
	assertStringSet(t, kind["enum"].([]any), []string{"command", "test", "file", "artifact", "source", "manual", "live"})

	summary := props["summary"].(map[string]any)
	if got := int(summary["maxLength"].(float64)); got != MaxSummaryLen {
		t.Fatalf("summary maxLength = %d, want %d", got, MaxSummaryLen)
	}
}

func TestRenderEmitsCompactReportSections(t *testing.T) {
	r := WorkerReportV1{
		Schema:  SchemaID,
		Status:  StatusPartial,
		Summary: "Implemented the report contract.",
		Done:    []string{"Added internal/report."},
		Found:   []string{"Dispatch status remains transport-level."},
		Evidence: []Evidence{
			{Kind: EvidenceTest, Value: "go test ./internal/report -count=1", Result: "passed"},
		},
		Blocked:      []string{},
		Next:         []string{"Wire into Grok parser after privacy blockers land."},
		FilesChanged: []string{},
		Artifacts:    []string{},
		Verification: []VerificationStep{},
	}

	rendered := Render(r)
	for _, want := range []string{
		"Implemented the report contract.",
		"Done:\n- Added internal/report.",
		"Found:\n- Dispatch status remains transport-level.",
		"Evidence:\n- [test] go test ./internal/report -count=1 -> passed",
		"Blocked:\n- None.",
		"Next:\n- Wire into Grok parser after privacy blockers land.",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered report missing %q:\n%s", want, rendered)
		}
	}
}

func TestParseRejectsUnknownFields(t *testing.T) {
	raw := `{
		"schema":"agent-mux.worker-report.v1",
		"status":"done",
		"summary":"ok",
		"done":[],
		"found":[],
		"evidence":[],
		"blocked":[],
		"next":[],
		"worker_report":"not allowed"
	}`
	if _, _, err := ParseAndSanitizeJSON([]byte(raw), SanitizeContext{}); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("ParseAndSanitizeJSON() error = %v, want unknown field", err)
	}
}

func validReport() WorkerReportV1 {
	return WorkerReportV1{
		Schema:       SchemaID,
		Status:       StatusDone,
		Summary:      "One sentence summary.",
		Done:         []string{"Completed one concrete change."},
		Found:        []string{"Found one important fact."},
		Evidence:     []Evidence{{Kind: EvidenceCommand, Value: "go test ./internal/report -count=1", Result: "passed"}},
		Blocked:      []string{},
		Next:         []string{},
		FilesChanged: []string{"internal/report/report.go"},
		Artifacts:    []string{"worker_report.json"},
		Verification: []VerificationStep{{Command: "go test ./internal/report -count=1", Status: "passed", OutputSummary: "ok"}},
	}
}

func assertStringSet(t *testing.T, raw []any, want []string) {
	t.Helper()
	got := make(map[string]bool, len(raw))
	for _, item := range raw {
		got[item.(string)] = true
	}
	for _, item := range want {
		if !got[item] {
			t.Fatalf("set missing %q; got %#v", item, raw)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("set length = %d, want %d; got %#v", len(got), len(want), raw)
	}
}
