package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const codexGPT56CatalogFixture = `{
  "models": [
    {
      "slug": "gpt-5.6-sol",
      "display_name": "GPT-5.6-Sol",
      "visibility": "list",
      "supported_in_api": true,
      "default_reasoning_level": "low",
      "supported_reasoning_levels": [
        {"effort":"low"},{"effort":"medium"},{"effort":"high"},
        {"effort":"xhigh"},{"effort":"max"},{"effort":"ultra"}
      ]
    },
    {
      "slug": "gpt-5.6-terra",
      "display_name": "GPT-5.6-Terra",
      "visibility": "list",
      "supported_in_api": true,
      "default_reasoning_level": "medium",
      "supported_reasoning_levels": ["low","medium","high","xhigh","max","ultra"]
    },
    {
      "slug": "gpt-5.6-luna",
      "display_name": "GPT-5.6-Luna",
      "visibility": "list",
      "supported_in_api": true,
      "default_reasoning_level": "medium",
      "supported_reasoning_levels": [
        {"effort":"low"},{"effort":"medium"},{"effort":"high"},
        {"effort":"xhigh"},{"effort":"max"}
      ]
    }
  ]
}`

func TestParseCodexCatalogGPT56ReasoningMatrix(t *testing.T) {
	capabilities, err := ParseCodexCatalog([]byte(codexGPT56CatalogFixture))
	if err != nil {
		t.Fatalf("ParseCodexCatalog: %v", err)
	}
	if len(capabilities) != 3 {
		t.Fatalf("capabilities = %#v, want three GPT-5.6 models", capabilities)
	}
	want := map[string][]string{
		"gpt-5.6-sol":   {"low", "medium", "high", "xhigh", "max", "ultra"},
		"gpt-5.6-terra": {"low", "medium", "high", "xhigh", "max", "ultra"},
		"gpt-5.6-luna":  {"low", "medium", "high", "xhigh", "max"},
	}
	for _, capability := range capabilities {
		if !reflect.DeepEqual(capability.Reasoning, want[capability.Model]) {
			t.Fatalf("%s reasoning = %#v, want %#v", capability.Model, capability.Reasoning, want[capability.Model])
		}
	}
	if capabilities[0].DefaultReasoning != "low" || capabilities[1].DefaultReasoning != "medium" {
		t.Fatalf("defaults = %q/%q, want low/medium", capabilities[0].DefaultReasoning, capabilities[1].DefaultReasoning)
	}
}

func TestCodexCatalogFiltersHiddenModelsButKeepsVisibleCLIModels(t *testing.T) {
	fixture := `{"models":[
      {"slug":"visible-api","visibility":"list","supported_in_api":true,"supported_reasoning_levels":[{"effort":"high"}]},
      {"slug":"visible-cli","visibility":"list","supported_in_api":false,"supported_reasoning_levels":[{"effort":"high"}]},
      {"slug":"hidden","visibility":"hide","supported_in_api":true,"supported_reasoning_levels":[{"effort":"high"}]}
    ]}`
	capabilities, err := ParseCodexCatalog([]byte(fixture))
	if err != nil {
		t.Fatalf("ParseCodexCatalog: %v", err)
	}
	if got := []string{capabilities[0].Model, capabilities[1].Model}; !reflect.DeepEqual(got, []string{"visible-api", "visible-cli"}) {
		t.Fatalf("visible models = %#v", got)
	}
	if capabilities[1].SupportedInAPI {
		t.Fatal("visible CLI-only model lost supported_in_api=false provenance")
	}
}

func TestCodexCatalogLiveReplacesBundledRatherThanUnioning(t *testing.T) {
	var calls []string
	deps := fakeCodexDiscoveryDeps(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		switch strings.Join(args, " ") {
		case "--version":
			return []byte("codex-cli 0.144.1\n"), nil
		case "debug models":
			return []byte(`{"models":[{"slug":"live-only","visibility":"list","supported_reasoning_levels":[{"effort":"high"}]}]}`), nil
		default:
			return []byte(`{"models":[{"slug":"bundled-only","visibility":"list","supported_reasoning_levels":[{"effort":"high"}]}]}`), nil
		}
	})
	state := discoverCodexModelState(deps)
	if !reflect.DeepEqual(state.Models, []string{"live-only"}) {
		t.Fatalf("models = %#v, want live catalog only", state.Models)
	}
	if state.Source != CodexModelSourceLive || state.CatalogScope != CodexCatalogScopeAccount || state.Status != "ok" {
		t.Fatalf("provenance = %#v", state)
	}
	if len(calls) != 2 || calls[1] != "debug models" {
		t.Fatalf("calls = %#v, bundled discovery should not run after live success", calls)
	}
}

func TestCodexCatalogFallsBackToBundled(t *testing.T) {
	deps := fakeCodexDiscoveryDeps(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "--version":
			return []byte("codex-cli 0.144.1"), nil
		case "debug models":
			return nil, errors.New("live unavailable")
		case "debug models --bundled":
			return []byte(`{"models":[{"slug":"bundled-only","visibility":"list","supported_reasoning_levels":[{"effort":"high"}]}]}`), nil
		default:
			return nil, errors.New("unexpected command")
		}
	})
	state := discoverCodexModelState(deps)
	if !reflect.DeepEqual(state.Models, []string{"bundled-only"}) {
		t.Fatalf("models = %#v", state.Models)
	}
	if state.Source != CodexModelSourceBundled || state.CatalogScope != CodexCatalogScopeBinary || state.Status != "degraded" {
		t.Fatalf("provenance = %#v", state)
	}
	if state.DegradationReason != "live_failed" || state.CatalogFetchedAt == "" {
		t.Fatalf("degraded provenance = %#v", state)
	}
}

func TestCodexCatalogEmptyVisibilityCannotResurrectFallbackPins(t *testing.T) {
	for _, fixture := range []string{
		`{"models":[]}`,
		`[{"slug":"gpt-5.5","visibility":"hide","supported_reasoning_levels":["high"]}]`,
		`{"models":[{"slug":"gpt-5.6-sol","visibility":"hidden"}]}`,
	} {
		deps := fakeCodexDiscoveryDeps(func(_ context.Context, _ string, args ...string) ([]byte, error) {
			switch strings.Join(args, " ") {
			case "--version":
				return []byte("codex-cli 0.178.0"), nil
			case "debug models":
				return []byte(fixture), nil
			default:
				t.Fatalf("empty active catalog must stop discovery before %v", args)
				return nil, errors.New("unexpected fallback")
			}
		})
		state := discoverCodexModelState(deps)
		if state.Source != CodexModelSourceLive || state.DegradationReason != "live_no_visible_models" || len(state.Models) != 0 {
			t.Fatalf("state for %q = %#v", fixture, state)
		}
		if models := ModelsWithCodexState(state)["codex"]; models == nil || len(models) != 0 {
			t.Fatalf("overlay for %q = %#v, want empty list", fixture, models)
		}
		for _, engine := range engineCapabilityMatrixWithStates(AgyModelState{}, GrokModelState{}, state) {
			if engine.Engine == "codex" && (engine.Models == nil || len(engine.Models) != 0) {
				t.Fatalf("engine matrix resurrected %v", engine.Models)
			}
		}
	}
}

func TestCodexCatalogEmptyBundledCannotResurrectLegacyPins(t *testing.T) {
	deps := fakeCodexDiscoveryDeps(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if strings.Join(args, " ") == "debug models --bundled" {
			return []byte(`{"models":[]}`), nil
		}
		return nil, errors.New("unavailable")
	})
	state := discoverCodexModelState(deps)
	if state.Source != CodexModelSourceBundled || state.DegradationReason != "bundled_no_visible_models" || len(state.Models) != 0 {
		t.Fatalf("state = %#v, want degraded empty bundled catalog", state)
	}
}

func TestCodexCLIVersionGates(t *testing.T) {
	for _, test := range []struct {
		version       string
		leaf, perTurn bool
	}{
		{"", false, false},
		{"unknown", false, false},
		{"0.177.2", false, false},
		{"0.177.3", true, false},
		{"0.178.0", true, true},
		{"0.178.1", true, true},
		{"1.0.0", true, true},
	} {
		state := CodexModelState{CLIVersion: test.version}
		if state.CLIAtLeast(0, 177, 3) != test.leaf || state.CLIAtLeast(0, 178, 0) != test.perTurn {
			t.Errorf("incorrect feature gates for %q", test.version)
		}
	}
}

func TestCodexCatalogFallsBackToBundledAfterLiveTimeout(t *testing.T) {
	deps := fakeCodexDiscoveryDeps(func(ctx context.Context, _ string, args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "--version":
			return []byte("codex-cli 0.144.1"), nil
		case "debug models":
			<-ctx.Done()
			return nil, ctx.Err()
		case "debug models --bundled":
			return []byte(`{"models":[{"slug":"bundled-after-timeout","visibility":"list","supported_reasoning_levels":[{"effort":"high"}]}]}`), nil
		default:
			return nil, errors.New("unexpected command")
		}
	})
	deps.timeout = 10 * time.Millisecond
	state := discoverCodexModelState(deps)
	if state.Source != CodexModelSourceBundled || state.DegradationReason != "live_timeout" {
		t.Fatalf("state = %#v, want bundled fallback after bounded live timeout", state)
	}
}

func TestCodexCatalogFallsBackToBundledAfterMalformedLiveOutput(t *testing.T) {
	deps := fakeCodexDiscoveryDeps(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "--version":
			return []byte("codex-cli 0.144.1"), nil
		case "debug models":
			return []byte(`{"models":`), nil
		case "debug models --bundled":
			return []byte(`{"models":[{"slug":"bundled-after-malformed","visibility":"list","supported_reasoning_levels":[{"effort":"high"}]}]}`), nil
		default:
			return nil, errors.New("unexpected command")
		}
	})
	state := discoverCodexModelState(deps)
	if !reflect.DeepEqual(state.Models, []string{"bundled-after-malformed"}) || state.Source != CodexModelSourceBundled {
		t.Fatalf("state = %#v, want bundled catalog replacing malformed live output", state)
	}
}

func TestCodexCatalogFallsBackForOlderCLI(t *testing.T) {
	deps := fakeCodexDiscoveryDeps(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if strings.Join(args, " ") == "--version" {
			return []byte("codex-cli 0.120.0"), nil
		}
		return nil, errors.New("unknown debug command")
	})
	state := discoverCodexModelState(deps)
	if state.Source != CodexModelSourceLegacy || state.CatalogScope != CodexCatalogScopeLegacy || state.Status != "degraded" {
		t.Fatalf("provenance = %#v", state)
	}
	if state.CLIVersion != "0.120.0" || state.CLIPath != "/fake/codex" {
		t.Fatalf("CLI provenance = %#v", state)
	}
	if len(state.Models) == 0 || strings.Contains(strings.Join(state.Models, ","), "gpt-5.6") {
		t.Fatalf("legacy models = %#v, want conservative non-GPT-5.6 fallback", state.Models)
	}
	for _, capability := range state.Capabilities {
		if containsString(capability.Reasoning, "max") || containsString(capability.Reasoning, "ultra") {
			t.Fatalf("legacy capability proves unverified max/ultra: %#v", capability)
		}
	}
}

func TestCodexCatalogRejectsMalformedOrEmptyOutput(t *testing.T) {
	for _, fixture := range []string{"", `{}`, `{"models":[]}`, `{"models":`, `{"models":[{"slug":"hidden","visibility":"hide"}]}`, `{"models":[{"slug":"missing-matrix","visibility":"list"}]}`} {
		t.Run(fixture, func(t *testing.T) {
			if _, err := ParseCodexCatalog([]byte(fixture)); err == nil {
				t.Fatalf("ParseCodexCatalog(%q) error = nil", fixture)
			}
		})
	}
}

func TestParseCodexCatalogOlderModelsStopAtXHigh(t *testing.T) {
	fixture := `{"models":[
      {"slug":"gpt-5.5","visibility":"list","supported_reasoning_levels":["low","medium","high","xhigh"]},
      {"slug":"gpt-5.4","visibility":"list","supported_reasoning_levels":["low","medium","high","xhigh"]},
      {"slug":"gpt-5.4-mini","visibility":"list","supported_reasoning_levels":["low","medium","high","xhigh"]}
    ]}`
	capabilities, err := ParseCodexCatalog([]byte(fixture))
	if err != nil {
		t.Fatalf("ParseCodexCatalog: %v", err)
	}
	for _, capability := range capabilities {
		if !reflect.DeepEqual(capability.Reasoning, []string{"low", "medium", "high", "xhigh"}) {
			t.Fatalf("%s reasoning = %#v, want through xhigh only", capability.Model, capability.Reasoning)
		}
	}
}

func TestCodexModelsReusesDiscoveryForResolvedBinary(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "calls.log")
	script := `#!/bin/sh
printf '%s\n' "$*" >>"$CODEX_FAKE_CALLS"
if [ "$1" = "--version" ]; then
  printf '%s\n' 'codex-cli 0.144.1'
  exit 0
fi
printf '%s\n' '{"models":[{"slug":"cached-live","visibility":"list","supported_reasoning_levels":[{"effort":"high"}]}]}'
`
	binary := filepath.Join(dir, "codex")
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("CODEX_FAKE_CALLS", logPath)

	first := CodexModels()
	second := CodexModels()
	if !reflect.DeepEqual(first.Models, []string{"cached-live"}) || !reflect.DeepEqual(first, second) {
		t.Fatalf("states = %#v / %#v", first, second)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if calls := strings.Fields(strings.TrimSpace(string(data))); len(calls) != 3 {
		// Two command lines contain three whitespace-separated words total:
		// "--version" and "debug models". A second discovery would double it.
		t.Fatalf("discovery calls = %q, want one version and one live catalog call", string(data))
	}
}

func fakeCodexDiscoveryDeps(run func(context.Context, string, ...string) ([]byte, error)) codexDiscoveryDeps {
	return codexDiscoveryDeps{
		lookPath: func(string) (string, error) { return "/fake/codex", nil },
		run:      run,
		now:      func() time.Time { return time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC) },
		timeout:  100 * time.Millisecond,
	}
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
