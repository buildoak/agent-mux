package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buildoak/agent-mux/internal/config"
)

func isolateConfigCommand(t *testing.T) {
	t.Helper()
	isolateHome(t)
	t.Setenv("PATH", t.TempDir())
}

func TestConfigRoot_Summary(t *testing.T) {
	isolateConfigCommand(t)

	var stdout bytes.Buffer
	exit := runConfigCommand(nil, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	var result map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("invalid JSON: %v\noutput: %s", err, stdout.String())
	}

	if result["kind"] != "config_summary" {
		t.Fatalf("kind = %v, want config_summary", result["kind"])
	}

	defaults, _ := result["defaults"].(map[string]any)
	if defaults["effort"] != "high" {
		t.Fatalf("defaults.effort = %v, want high", defaults["effort"])
	}

	engines, _ := result["engines"].([]any)
	if len(engines) == 0 {
		t.Fatalf("engines missing from config summary: %#v", result["engines"])
	}
}

func TestConfigRoot_SummaryUsesCachedAgyModels(t *testing.T) {
	isolateConfigCommand(t)

	cachePath, err := config.AgyModelCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, []byte(`{"version":1,"source":"agy_models","status":"ok","models":["Gemini Cached Root 1.0"],"refreshed_at":"2026-06-23T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	exit := runConfigCommand(nil, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	var result map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("invalid JSON: %v\noutput: %s", err, stdout.String())
	}
	models, _ := result["models"].(map[string]any)
	agyModels, _ := models["agy"].([]any)
	if len(agyModels) != 1 || agyModels[0] != "Gemini Cached Root 1.0" {
		t.Fatalf("models.agy = %#v, want cached root model", models["agy"])
	}
}

func TestConfigRoot_SummaryUsesCachedGrokModels(t *testing.T) {
	isolateConfigCommand(t)

	cachePath, err := config.GrokModelCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, []byte(`{"version":1,"source":"grok_models","status":"ok","models":["grok-cached-root","grok-build"],"refreshed_at":"2026-07-03T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	exit := runConfigCommand(nil, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	var result map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("invalid JSON: %v\noutput: %s", err, stdout.String())
	}
	models, _ := result["models"].(map[string]any)
	grokModels, _ := models["grok"].([]any)
	if len(grokModels) != 2 || grokModels[0] != "grok-build" || grokModels[1] != "grok-cached-root" {
		t.Fatalf("models.grok = %#v, want cached grok models only", models["grok"])
	}
}

// ---------------------------------------------------------------------------
// config engines tests
// ---------------------------------------------------------------------------

func TestConfigEngines_Table(t *testing.T) {
	isolateConfigCommand(t)

	var stdout bytes.Buffer
	exit := runConfigCommand([]string{"engines"}, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	out := stdout.String()
	for _, want := range []string{"ENGINE", "MODELS", "MODEL_SOURCE", "MODEL_STATUS", "RESUME", "STEER", "agy", "resume_inbox_or_abort", "Gemini 3.1 Pro (High)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in output:\n%s", want, out)
		}
	}
}

func TestConfigEngines_JSON(t *testing.T) {
	isolateConfigCommand(t)

	var stdout bytes.Buffer
	exit := runConfigCommand([]string{"engines", "--json"}, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	var entries []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
		t.Fatalf("invalid JSON: %v\noutput: %s", err, stdout.String())
	}

	if len(entries) != 5 {
		t.Fatalf("expected 5 engines, got %d: %#v", len(entries), entries)
	}

	byEngine := make(map[string]map[string]any)
	for _, e := range entries {
		name, _ := e["engine"].(string)
		byEngine[name] = e
	}

	agy := byEngine["agy"]
	if agy == nil {
		t.Fatalf("missing agy entry: %#v", entries)
	}
	if agy["supports_resume"] != true {
		t.Fatalf("agy.supports_resume = %v, want true", agy["supports_resume"])
	}
	if agy["steer_semantics"] != "resume_inbox_or_abort" {
		t.Fatalf("agy.steer_semantics = %v, want resume_inbox_or_abort", agy["steer_semantics"])
	}
	if agy["event_stream"] != false {
		t.Fatalf("agy.event_stream = %v, want false", agy["event_stream"])
	}
	models, _ := agy["models"].([]any)
	if len(models) == 0 {
		t.Fatalf("agy.models missing: %#v", agy["models"])
	}
	if agy["model_source"] != "built_in" {
		t.Fatalf("agy.model_source = %v, want built_in", agy["model_source"])
	}
	if agy["model_status"] != "fallback" {
		t.Fatalf("agy.model_status = %v, want fallback", agy["model_status"])
	}

	codex := byEngine["codex"]
	if codex == nil {
		t.Fatalf("missing codex entry: %#v", entries)
	}
	if codex["supports_resume"] != true {
		t.Fatalf("codex.supports_resume = %v, want true", codex["supports_resume"])
	}
	if codex["token_usage"] != true {
		t.Fatalf("codex.token_usage = %v, want true", codex["token_usage"])
	}
	if codex["cost_usage"] != false {
		t.Fatalf("codex.cost_usage = %v, want false", codex["cost_usage"])
	}

	grok := byEngine["grok"]
	if grok == nil {
		t.Fatalf("missing grok entry: %#v", entries)
	}
	if grok["model_source"] != "built_in" || grok["model_status"] != "fallback" {
		t.Fatalf("grok source/status = %v/%v, want built_in/fallback", grok["model_source"], grok["model_status"])
	}
	grokModels, _ := grok["models"].([]any)
	if len(grokModels) != 2 || grokModels[0] != "grok-4.5" || grokModels[1] != "grok-composer-2.5-fast" {
		t.Fatalf("grok.models = %#v, want conservative built-ins", grok["models"])
	}
	for _, key := range []string{"supports_resume", "event_stream", "artifact_scan"} {
		if grok[key] != true {
			t.Fatalf("grok.%s = %v, want true after fake adapter verification", key, grok[key])
		}
	}
	for _, key := range []string{"activity_tracking", "token_usage", "cost_usage", "multimodal_input", "image_generation"} {
		if grok[key] != false {
			t.Fatalf("grok.%s = %v, want false for unproven capability", key, grok[key])
		}
	}
	if grok["steer_semantics"] != "resume_inbox_or_abort" {
		t.Fatalf("grok.steer_semantics = %v, want resume_inbox_or_abort", grok["steer_semantics"])
	}
}

func TestConfigEngines_CodexDiscoveryProvenanceAndMatrix(t *testing.T) {
	isolateConfigCommand(t)
	installPreflightFakeCodex(t)

	var stdout bytes.Buffer
	if exit := runConfigCommand([]string{"engines", "--json"}, &stdout); exit != 0 {
		t.Fatalf("exit code = %d; output = %q", exit, stdout.String())
	}
	var entries []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
		t.Fatalf("invalid JSON: %v\noutput: %s", err, stdout.String())
	}
	var codex map[string]any
	for _, entry := range entries {
		if entry["engine"] == "codex" {
			codex = entry
			break
		}
	}
	if codex == nil {
		t.Fatal("missing codex capability entry")
	}
	for key, want := range map[string]any{
		"model_source":      "codex_live",
		"model_status":      "ok",
		"catalog_scope":     "account",
		"codex_cli_version": "0.144.1",
	} {
		if codex[key] != want {
			t.Fatalf("codex.%s = %#v, want %#v", key, codex[key], want)
		}
	}
	if codex["codex_cli_path"] == "" || codex["catalog_fetched_at"] == "" {
		t.Fatalf("missing CLI/fetch provenance: %#v", codex)
	}
	models, _ := codex["models"].([]any)
	capabilities, _ := codex["model_capabilities"].([]any)
	if len(models) != 6 || len(capabilities) != 6 {
		t.Fatalf("flat models/capability matrix mismatch: models=%#v capabilities=%#v", models, capabilities)
	}
}

func TestConfigEngines_UsesCachedAgyModels(t *testing.T) {
	isolateConfigCommand(t)

	cachePath, err := config.AgyModelCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, []byte(`{"version":1,"source":"agy_models","status":"ok","models":["Gemini Cached 1.0"],"refreshed_at":"2026-06-23T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	exit := runConfigCommand([]string{"engines", "--json"}, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	var entries []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
		t.Fatalf("invalid JSON: %v\noutput: %s", err, stdout.String())
	}

	var agy map[string]any
	for _, e := range entries {
		if e["engine"] == "agy" {
			agy = e
			break
		}
	}
	if agy == nil {
		t.Fatalf("missing agy entry: %#v", entries)
	}
	models, _ := agy["models"].([]any)
	if len(models) != 1 || models[0] != "Gemini Cached 1.0" {
		t.Fatalf("agy.models = %#v, want cached model", agy["models"])
	}
	if agy["model_source"] != "cache" || agy["model_status"] != "ok" {
		t.Fatalf("agy source/status = %v/%v, want cache/ok", agy["model_source"], agy["model_status"])
	}
}

func TestConfigEngines_RefreshModelsWritesCache(t *testing.T) {
	isolateConfigCommand(t)
	binDir := t.TempDir()
	t.Setenv("PATH", binDir)

	fakeAgy := filepath.Join(binDir, "agy")
	if err := os.WriteFile(fakeAgy, []byte("#!/bin/sh\nprintf '%s\\n' '- Gemini Refreshed 1.0' '- Claude Refreshed 2.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	exit := runConfigCommand([]string{"engines", "--refresh-models", "--json"}, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	var entries []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
		t.Fatalf("invalid JSON: %v\noutput: %s", err, stdout.String())
	}

	var agy map[string]any
	for _, e := range entries {
		if e["engine"] == "agy" {
			agy = e
			break
		}
	}
	if agy == nil {
		t.Fatalf("missing agy entry: %#v", entries)
	}
	if agy["model_source"] != "agy_models" || agy["model_status"] != "refreshed" {
		t.Fatalf("agy source/status = %v/%v, want agy_models/refreshed", agy["model_source"], agy["model_status"])
	}
	models, _ := agy["models"].([]any)
	if len(models) != 2 || models[0] != "Gemini Refreshed 1.0" {
		t.Fatalf("agy.models = %#v, want refreshed models", agy["models"])
	}

	cachePath, err := config.AgyModelCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("expected cache at %s: %v", cachePath, err)
	}
}

func TestConfigEngines_UsesCachedGrokModels(t *testing.T) {
	isolateConfigCommand(t)

	cachePath, err := config.GrokModelCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, []byte(`{"version":1,"source":"grok_models","status":"ok","models":["grok-cached-1","grok-build"],"refreshed_at":"2026-07-03T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	exit := runConfigCommand([]string{"engines", "--json"}, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	var entries []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
		t.Fatalf("invalid JSON: %v\noutput: %s", err, stdout.String())
	}

	var grok map[string]any
	for _, e := range entries {
		if e["engine"] == "grok" {
			grok = e
			break
		}
	}
	if grok == nil {
		t.Fatalf("missing grok entry: %#v", entries)
	}
	models, _ := grok["models"].([]any)
	if len(models) != 2 || models[0] != "grok-build" || models[1] != "grok-cached-1" {
		t.Fatalf("grok.models = %#v, want cached Grok models only", grok["models"])
	}
	if grok["model_source"] != "cache" || grok["model_status"] != "ok" {
		t.Fatalf("grok source/status = %v/%v, want cache/ok", grok["model_source"], grok["model_status"])
	}
}

func TestConfigEngines_RefreshGrokModelsWritesCache(t *testing.T) {
	isolateConfigCommand(t)
	binDir := t.TempDir()
	t.Setenv("PATH", binDir)

	fakeGrok := filepath.Join(binDir, "grok")
	script := `#!/bin/sh
if [ "$1" = "models" ]; then
  printf '%s\n' '- grok-composer-2.5-fast' '- grok-4.5'
  exit 0
fi
if [ "$1" = "--version" ]; then
  printf '%s\n' 'grok test-version'
  exit 0
fi
exit 1
`
	if err := os.WriteFile(fakeGrok, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	exit := runConfigCommand([]string{"engines", "--refresh-models", "--engine", "grok", "--json"}, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	var entries []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
		t.Fatalf("invalid JSON: %v\noutput: %s", err, stdout.String())
	}

	var grok map[string]any
	for _, e := range entries {
		if e["engine"] == "grok" {
			grok = e
			break
		}
	}
	if grok == nil {
		t.Fatalf("missing grok entry: %#v", entries)
	}
	if grok["model_source"] != "grok_models" || grok["model_status"] != "refreshed" {
		t.Fatalf("grok source/status = %v/%v, want grok_models/refreshed", grok["model_source"], grok["model_status"])
	}
	models, _ := grok["models"].([]any)
	if len(models) != 2 || models[0] != "grok-4.5" {
		t.Fatalf("grok.models = %#v, want refreshed models", grok["models"])
	}

	cachePath, err := config.GrokModelCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("expected cache at %s: %v", cachePath, err)
	}
}

func TestConfigEngines_RejectsUnknownRefreshEngine(t *testing.T) {
	isolateConfigCommand(t)

	var stdout bytes.Buffer
	exit := runConfigCommand([]string{"engines", "--refresh-models", "--engine", "unknown"}, &stdout)
	if exit != 1 {
		t.Fatalf("exit code = %d, want 1; output = %q", exit, stdout.String())
	}
	if !strings.Contains(stdout.String(), "Unknown refresh engine") {
		t.Fatalf("output = %q, want unknown engine message", stdout.String())
	}
}

// ---------------------------------------------------------------------------
// config skills tests
// ---------------------------------------------------------------------------

func TestConfigSkills_Table(t *testing.T) {
	isolateConfigCommand(t)

	dir := t.TempDir()
	setupTestSkillDir(t, dir, "alpha-skill")
	setupTestSkillDir(t, dir, "beta-skill")

	var stdout bytes.Buffer
	exit := runConfigCommand([]string{"skills", "--cwd", dir}, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	out := stdout.String()
	if !strings.Contains(out, "NAME") {
		t.Fatalf("missing table header in output:\n%s", out)
	}
	if !strings.Contains(out, "alpha-skill") {
		t.Fatalf("missing skill 'alpha-skill' in output:\n%s", out)
	}
	if !strings.Contains(out, "beta-skill") {
		t.Fatalf("missing skill 'beta-skill' in output:\n%s", out)
	}
}

func TestConfigSkills_JSON(t *testing.T) {
	isolateConfigCommand(t)

	dir := t.TempDir()
	setupTestSkillDir(t, dir, "alpha-skill")
	setupTestSkillDir(t, dir, "beta-skill")

	var stdout bytes.Buffer
	exit := runConfigCommand([]string{"skills", "--json", "--cwd", dir}, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	var entries []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
		t.Fatalf("invalid JSON: %v\noutput: %s", err, stdout.String())
	}

	if len(entries) < 2 {
		t.Fatalf("expected at least 2 skill entries, got %d", len(entries))
	}

	names := make(map[string]bool)
	for _, e := range entries {
		name, _ := e["name"].(string)
		names[name] = true
	}
	if !names["alpha-skill"] {
		t.Fatalf("missing 'alpha-skill' in JSON output")
	}
	if !names["beta-skill"] {
		t.Fatalf("missing 'beta-skill' in JSON output")
	}
}

func TestConfigSkills_EnvSearchPath(t *testing.T) {
	isolateConfigCommand(t)

	dir := t.TempDir()
	extraDir := filepath.Join(t.TempDir(), "extra-skills")
	setupTestSkillDirAt(t, extraDir, "extra-skill")

	t.Setenv("AGENT_MUX_SKILL_PATH", extraDir)

	var stdout bytes.Buffer
	exit := runConfigCommand([]string{"skills", "--json", "--cwd", dir}, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	var entries []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
		t.Fatalf("invalid JSON: %v\noutput: %s", err, stdout.String())
	}

	found := false
	for _, e := range entries {
		if e["name"] == "extra-skill" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("missing 'extra-skill' from AGENT_MUX_SKILL_PATH in JSON output")
	}
}

func TestConfigSkills_Deduplication(t *testing.T) {
	isolateConfigCommand(t)

	dir := t.TempDir()
	// Place the same skill in both cwd/.claude/skills and an extra search path.
	setupTestSkillDir(t, dir, "shared-skill")

	extraDir := filepath.Join(t.TempDir(), "extra-skills")
	setupTestSkillDirAt(t, extraDir, "shared-skill")

	t.Setenv("AGENT_MUX_SKILL_PATH", extraDir)

	var stdout bytes.Buffer
	exit := runConfigCommand([]string{"skills", "--json", "--cwd", dir}, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	var entries []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
		t.Fatalf("invalid JSON: %v\noutput: %s", err, stdout.String())
	}

	count := 0
	for _, e := range entries {
		if e["name"] == "shared-skill" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected 1 entry for 'shared-skill' (dedup), got %d", count)
	}
}

// ---------------------------------------------------------------------------
// config prompts tests
// ---------------------------------------------------------------------------

func TestConfigPrompts_Table(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)

	promptsDir := filepath.Join(homeDir, ".agent-mux", "prompts")
	if err := os.MkdirAll(promptsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(promptsDir, "scout.md"), []byte("---\neffort: low\ntimeout: 120\ngrace: 30\nconvergence_checkpoint: 90\n---\nScout prompt.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(promptsDir, "lifter.md"), []byte("---\neffort: high\n---\nLifter prompt.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	exit := runConfigCommand([]string{"prompts"}, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	out := stdout.String()
	if !strings.Contains(out, "NAME") {
		t.Fatalf("missing table header in output:\n%s", out)
	}
	if !strings.Contains(out, "scout") {
		t.Fatalf("missing prompt 'scout' in output:\n%s", out)
	}
	if !strings.Contains(out, "lifter") {
		t.Fatalf("missing prompt 'lifter' in output:\n%s", out)
	}
	for _, want := range []string{"GRACE", "CHECKPOINT", "120", "30", "90"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in prompt table output:\n%s", want, out)
		}
	}
}

func TestConfigPrompts_JSON(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)

	promptsDir := filepath.Join(homeDir, ".agent-mux", "prompts")
	if err := os.MkdirAll(promptsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(promptsDir, "scout.md"), []byte("---\neffort: low\ntimeout: 120\ngrace: 30\nconvergence_checkpoint: 90\nskills:\n  - web-search\n---\nScout prompt.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	exit := runConfigCommand([]string{"prompts", "--json"}, &stdout)
	if exit != 0 {
		t.Fatalf("exit code = %d, want 0; output = %q", exit, stdout.String())
	}

	var entries []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
		t.Fatalf("invalid JSON: %v\noutput: %s", err, stdout.String())
	}

	if len(entries) < 1 {
		t.Fatalf("expected at least 1 prompt entry, got %d", len(entries))
	}
	if entries[0]["name"] != "scout" {
		t.Fatalf("entries[0].name = %v, want 'scout'", entries[0]["name"])
	}
	if entries[0]["effort"] != "low" {
		t.Fatalf("entries[0].effort = %v, want 'low'", entries[0]["effort"])
	}
	if entries[0]["timeout"] != float64(120) || entries[0]["grace"] != float64(30) || entries[0]["convergence_checkpoint"] != float64(90) {
		t.Fatalf("entries[0] timing = timeout:%v grace:%v checkpoint:%v, want 120/30/90", entries[0]["timeout"], entries[0]["grace"], entries[0]["convergence_checkpoint"])
	}
}

// ---------------------------------------------------------------------------
// config skills helpers
// ---------------------------------------------------------------------------

// setupTestSkillDir creates a skill under <dir>/.claude/skills/<name>/SKILL.md.
func setupTestSkillDir(t *testing.T, dir, name string) {
	t.Helper()
	skillDir := filepath.Join(dir, ".claude", "skills", name)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("# "+name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// setupTestSkillDirAt creates a skill under <root>/<name>/SKILL.md (flat search_path layout).
func setupTestSkillDirAt(t *testing.T, root, name string) {
	t.Helper()
	skillDir := filepath.Join(root, name)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("# "+name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}
