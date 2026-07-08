package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseGrokModelNamesText(t *testing.T) {
	got := ParseGrokModelNames([]byte("Available models:\n- grok-build\n2. grok-composer-2.5-fast\n"))
	want := []string{"grok-build", "grok-composer-2.5-fast"}
	if len(got) != len(want) {
		t.Fatalf("ParseGrokModelNames = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ParseGrokModelNames[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestParseGrokModelNamesCurrentCLIText(t *testing.T) {
	got := ParseGrokModelNames([]byte(`You are logged in with grok.com.

Default model: grok-composer-2.5-fast

Available models:
  * grok-composer-2.5-fast (default)
  - grok-build
`))
	want := []string{"grok-build", "grok-composer-2.5-fast"}
	if len(got) != len(want) {
		t.Fatalf("ParseGrokModelNames = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ParseGrokModelNames[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestParseGrokModelNamesJSON(t *testing.T) {
	got := ParseGrokModelNames([]byte(`{"models":{"grok-composer-2.5-fast":{"info":{"id":"grok-composer-2.5-fast"}},"grok-build":{"info":{"id":"grok-build"}}}}`))
	want := []string{"grok-build", "grok-composer-2.5-fast"}
	if len(got) != len(want) {
		t.Fatalf("ParseGrokModelNames = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ParseGrokModelNames[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestParseGrokModelNamesRejectsErrorProse(t *testing.T) {
	got := ParseGrokModelNames([]byte("ERROR: authentication required\nPlease login to continue\n"))
	if len(got) != 0 {
		t.Fatalf("ParseGrokModelNames accepted error prose: %v", got)
	}
}

func TestReadGrokLocalModelCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models_cache.json")
	data := []byte(`{
  "fetched_at": "2026-07-03T14:04:35Z",
  "grok_version": "0.2.82",
  "auth_method": "session",
  "models": {
    "grok-composer-2.5-fast": {"info": {"id": "grok-composer-2.5-fast"}},
    "grok-build": {"info": {"id": "grok-build"}},
    "not-a-model": {"info": {"id": "not-a-model"}}
  }
}`)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := ReadGrokLocalModelCache(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"grok-build", "grok-composer-2.5-fast"}
	if len(got) != len(want) {
		t.Fatalf("ReadGrokLocalModelCache = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ReadGrokLocalModelCache[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestCachedGrokModelStateUsesAgentMuxCacheFirst(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	localPath := filepath.Join(home, ".grok", "models_cache.json")
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localPath, []byte(`{"models":{"grok-local":{"info":{"id":"grok-local"}}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	cachePath, err := GrokModelCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := writeGrokModelCache(cachePath, []string{"grok-agent-mux"}, "grok test"); err != nil {
		t.Fatal(err)
	}

	state := CachedGrokModelState()
	if state.Source != "cache" || state.Status != "ok" {
		t.Fatalf("state source/status = %s/%s, want cache/ok", state.Source, state.Status)
	}
	if len(state.Models) != 1 || state.Models[0] != "grok-agent-mux" {
		t.Fatalf("state models = %v, want agent-mux cache model", state.Models)
	}
}

func TestCachedGrokModelStateUsesLocalGrokCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	localPath := filepath.Join(home, ".grok", "models_cache.json")
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localPath, []byte(`{"models":{"grok-build":{"info":{"id":"grok-build"}}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	state := CachedGrokModelState()
	if state.Source != "grok_local_cache" || state.Status != "ok" {
		t.Fatalf("state source/status = %s/%s, want grok_local_cache/ok", state.Source, state.Status)
	}
	if len(state.Models) != 1 || state.Models[0] != "grok-build" {
		t.Fatalf("state models = %v, want local grok-build", state.Models)
	}
}

func TestCachedGrokModelStateFallsBackWithoutCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	state := CachedGrokModelState()
	if state.Source != "built_in" || state.Status != "fallback" {
		t.Fatalf("state source/status = %s/%s, want built_in/fallback", state.Source, state.Status)
	}
	if len(state.Models) != 2 || state.Models[0] != "grok-build" {
		t.Fatalf("state models = %v, want built-in grok models", state.Models)
	}
}

func TestRefreshGrokModelCacheUsesFakeGrokAndWritesCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	binDir := t.TempDir()
	t.Setenv("PATH", binDir)

	fakeGrok := filepath.Join(binDir, "grok")
	script := `#!/bin/sh
if [ "$1" = "models" ]; then
  printf '%s\n' '- grok-composer-2.5-fast' '- grok-build'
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

	state, err := RefreshGrokModelCache()
	if err != nil {
		t.Fatal(err)
	}
	if state.Source != "grok_models" || state.Status != "refreshed" {
		t.Fatalf("refresh state source/status = %s/%s, want grok_models/refreshed", state.Source, state.Status)
	}
	if len(state.Models) != 2 || state.Models[0] != "grok-build" {
		t.Fatalf("refresh models = %v, want ordered grok models", state.Models)
	}

	cached := CachedGrokModelState()
	if cached.Source != "cache" || cached.Status != "ok" {
		t.Fatalf("cached source/status = %s/%s, want cache/ok", cached.Source, cached.Status)
	}
	if len(cached.Models) != 2 || cached.Models[1] != "grok-composer-2.5-fast" {
		t.Fatalf("cached models = %v", cached.Models)
	}
}

func TestRefreshGrokModelCacheRejectsErrorBanner(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	binDir := t.TempDir()
	t.Setenv("PATH", binDir)

	fakeGrok := filepath.Join(binDir, "grok")
	if err := os.WriteFile(fakeGrok, []byte("#!/bin/sh\nprintf '%s\\n' 'ERROR: authentication required' 'Please login to continue'\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	state, err := RefreshGrokModelCache()
	if err == nil {
		t.Fatal("RefreshGrokModelCache succeeded for error banner, want error")
	}
	if state.Source != "built_in" || state.Status != "refresh_empty" {
		t.Fatalf("state source/status = %s/%s, want built_in/refresh_empty", state.Source, state.Status)
	}
	cachePath, err := GrokModelCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
		t.Fatalf("error banner wrote cache unexpectedly; stat err=%v", err)
	}
}

func TestCachedGrokModelStateRejectsInvalidMetadata(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cachePath, err := GrokModelCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, []byte(`{"version":999,"source":"grok_models","status":"ok","models":["grok-build"],"refreshed_at":"2026-07-03T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	state := CachedGrokModelState()
	if state.Source != "built_in" || state.Status != "fallback" {
		t.Fatalf("state source/status = %s/%s, want built_in/fallback", state.Source, state.Status)
	}
	if got := ModelsWithCachedAgyAndGrok()["grok"][0]; got != "grok-build" {
		t.Fatalf("ModelsWithCachedAgyAndGrok first grok model = %q, want built-in fallback", got)
	}
}
