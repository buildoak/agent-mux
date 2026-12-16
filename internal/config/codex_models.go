package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	CodexModelSourceLive     = "codex_live"
	CodexModelSourceBundled  = "codex_bundled"
	CodexModelSourceLegacy   = "built_in_legacy"
	CodexCatalogScopeAccount = "account"
	CodexCatalogScopeBinary  = "binary"
	CodexCatalogScopeLegacy  = "legacy"
)

var codexDiscoveryTimeout = 5 * time.Second

// A valid account response can intentionally hide every model. Falling back
// in that case could re-enable a retired pin from the bundled or legacy list.
var errNoVisibleCodexModels = errors.New("codex model catalog has no visible models")

// CodexModelCapability is the user-visible, dispatch-relevant subset of one
// Codex catalog entry. Reasoning values are kept in CLI catalog order.
type CodexModelCapability struct {
	Model            string   `json:"model"`
	DisplayName      string   `json:"display_name,omitempty"`
	DefaultReasoning string   `json:"default_reasoning,omitempty"`
	Reasoning        []string `json:"reasoning"`
	SupportedInAPI   bool     `json:"supported_in_api"`
}

// CodexModelState records both the normalized model matrix and how trustworthy
// that matrix is. A bundled or legacy result is deliberately marked degraded:
// neither is current-account truth.
type CodexModelState struct {
	Models            []string               `json:"models"`
	Capabilities      []CodexModelCapability `json:"model_capabilities"`
	Source            string                 `json:"source"`
	Status            string                 `json:"status"`
	CatalogScope      string                 `json:"catalog_scope"`
	CatalogFetchedAt  string                 `json:"catalog_fetched_at,omitempty"`
	CLIPath           string                 `json:"codex_cli_path,omitempty"`
	CLIVersion        string                 `json:"codex_cli_version,omitempty"`
	DegradationReason string                 `json:"degradation_reason,omitempty"`
}

// CLIAtLeast checks the numeric release reported by the discovered executable.
// Unknown or development versions without a release number keep legacy behavior.
func (s CodexModelState) CLIAtLeast(major, minor, patch int) bool {
	var a, b, c int
	if _, err := fmt.Sscanf(s.CLIVersion, "%d.%d.%d", &a, &b, &c); err != nil {
		return false
	}
	return a > major || a == major && (b > minor || b == minor && c >= patch)
}

type codexCatalogEnvelope struct {
	Models json.RawMessage `json:"models"`
}

type codexCatalogEntry struct {
	Slug                     string                       `json:"slug"`
	DisplayName              string                       `json:"display_name"`
	Visibility               string                       `json:"visibility"`
	SupportedInAPI           bool                         `json:"supported_in_api"`
	DefaultReasoningLevel    string                       `json:"default_reasoning_level"`
	SupportedReasoningLevels []codexCatalogReasoningLevel `json:"supported_reasoning_levels"`
}

type codexCatalogReasoningLevel struct {
	Effort string
}

func (l *codexCatalogReasoningLevel) UnmarshalJSON(data []byte) error {
	var effort string
	if err := json.Unmarshal(data, &effort); err == nil {
		l.Effort = strings.TrimSpace(effort)
		return nil
	}
	var object struct {
		Effort string `json:"effort"`
	}
	if err := json.Unmarshal(data, &object); err != nil {
		return err
	}
	l.Effort = strings.TrimSpace(object.Effort)
	return nil
}

// ParseCodexCatalog normalizes both supported `codex debug models` shapes: a
// top-level array and the current {"models": [...]} envelope. Hidden entries
// are removed, while visible CLI entries remain even when supported_in_api is
// false because agent-mux invokes the CLI rather than the API directly.
func ParseCodexCatalog(output []byte) ([]CodexModelCapability, error) {
	trimmed := bytes.TrimSpace(output)
	if len(trimmed) == 0 {
		return nil, errors.New("codex model catalog is empty")
	}

	modelJSON := trimmed
	if trimmed[0] == '{' {
		var envelope codexCatalogEnvelope
		if err := json.Unmarshal(trimmed, &envelope); err != nil {
			return nil, fmt.Errorf("parse codex model catalog envelope: %w", err)
		}
		if len(bytes.TrimSpace(envelope.Models)) == 0 {
			return nil, errors.New("codex model catalog has no models field")
		}
		modelJSON = envelope.Models
	}

	var entries []codexCatalogEntry
	if err := json.Unmarshal(modelJSON, &entries); err != nil {
		return nil, fmt.Errorf("parse codex model catalog entries: %w", err)
	}
	if entries == nil {
		return nil, errors.New("codex model catalog must contain a models array")
	}

	hasHidden := false
	seen := make(map[string]struct{}, len(entries))
	capabilities := make([]CodexModelCapability, 0, len(entries))
	for _, entry := range entries {
		model := strings.TrimSpace(entry.Slug)
		if model == "" {
			continue
		}
		if codexModelHidden(entry.Visibility) {
			hasHidden = true
			continue
		}
		if _, exists := seen[model]; exists {
			continue
		}

		reasoning := make([]string, 0, len(entry.SupportedReasoningLevels))
		reasoningSeen := make(map[string]struct{}, len(entry.SupportedReasoningLevels))
		for _, level := range entry.SupportedReasoningLevels {
			effort := strings.ToLower(strings.TrimSpace(level.Effort))
			if effort == "" {
				continue
			}
			if _, exists := reasoningSeen[effort]; exists {
				continue
			}
			reasoningSeen[effort] = struct{}{}
			reasoning = append(reasoning, effort)
		}
		if len(reasoning) == 0 {
			continue
		}
		seen[model] = struct{}{}
		capabilities = append(capabilities, CodexModelCapability{
			Model:            model,
			DisplayName:      strings.TrimSpace(entry.DisplayName),
			DefaultReasoning: strings.ToLower(strings.TrimSpace(entry.DefaultReasoningLevel)),
			Reasoning:        reasoning,
			SupportedInAPI:   entry.SupportedInAPI,
		})
	}
	if len(capabilities) == 0 {
		if len(entries) > 0 && !hasHidden {
			return nil, errors.New("codex model catalog contains no usable reasoning matrix")
		}
		return nil, errNoVisibleCodexModels
	}
	return capabilities, nil
}

func codexModelHidden(visibility string) bool {
	switch strings.ToLower(strings.TrimSpace(visibility)) {
	case "hide", "hidden":
		return true
	default:
		return false
	}
}

type codexDiscoveryDeps struct {
	lookPath func(string) (string, error)
	run      func(context.Context, string, ...string) ([]byte, error)
	now      func() time.Time
	timeout  time.Duration
}

func defaultCodexDiscoveryDeps() codexDiscoveryDeps {
	return codexDiscoveryDeps{
		lookPath: exec.LookPath,
		run:      runCodexDiscoveryCommand,
		now:      time.Now,
		timeout:  codexDiscoveryTimeout,
	}
}

func runCodexDiscoveryCommand(ctx context.Context, binary string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, binary, args...).Output()
}

func discoverCodexModelState(deps codexDiscoveryDeps) CodexModelState {
	if deps.lookPath == nil {
		deps.lookPath = exec.LookPath
	}
	binary, err := deps.lookPath("codex")
	if err != nil || strings.TrimSpace(binary) == "" {
		return legacyCodexModelState("codex_binary_not_found", "", "")
	}
	return discoverCodexModelStateForBinary(strings.TrimSpace(binary), deps)
}

func discoverCodexModelStateForBinary(binary string, deps codexDiscoveryDeps) CodexModelState {
	if deps.run == nil {
		deps.run = runCodexDiscoveryCommand
	}
	if deps.now == nil {
		deps.now = time.Now
	}
	if deps.timeout <= 0 {
		deps.timeout = codexDiscoveryTimeout
	}

	version := readCodexCLIVersion(binary, deps)
	liveOutput, liveErr := runCodexDiscovery(binary, deps, "debug", "models")
	if liveErr == nil {
		capabilities, parseErr := ParseCodexCatalog(liveOutput)
		if parseErr == nil {
			return dynamicCodexModelState(capabilities, CodexModelSourceLive, CodexCatalogScopeAccount, "ok", binary, version, deps.now(), "")
		}
		if errors.Is(parseErr, errNoVisibleCodexModels) {
			return dynamicCodexModelState(nil, CodexModelSourceLive, CodexCatalogScopeAccount, "degraded", binary, version, deps.now(), "live_no_visible_models")
		}
		liveErr = parseErr
	}

	bundledOutput, bundledErr := runCodexDiscovery(binary, deps, "debug", "models", "--bundled")
	if bundledErr == nil {
		capabilities, parseErr := ParseCodexCatalog(bundledOutput)
		if errors.Is(parseErr, errNoVisibleCodexModels) {
			return dynamicCodexModelState(nil, CodexModelSourceBundled, CodexCatalogScopeBinary, "degraded", binary, version, deps.now(), "bundled_no_visible_models")
		}
		if parseErr == nil {
			return dynamicCodexModelState(
				capabilities,
				CodexModelSourceBundled,
				CodexCatalogScopeBinary,
				"degraded",
				binary,
				version,
				deps.now(),
				codexDiscoveryFailureReason("live", liveErr),
			)
		}
		bundledErr = parseErr
	}

	reason := strings.Join([]string{
		codexDiscoveryFailureReason("live", liveErr),
		codexDiscoveryFailureReason("bundled", bundledErr),
	}, ";")
	return legacyCodexModelState(reason, binary, version)
}

func runCodexDiscovery(binary string, deps codexDiscoveryDeps, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), deps.timeout)
	defer cancel()
	output, err := deps.run(ctx, binary, args...)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, context.DeadlineExceeded
	}
	return output, err
}

func readCodexCLIVersion(binary string, deps codexDiscoveryDeps) string {
	output, err := runCodexDiscovery(binary, deps, "--version")
	if err != nil {
		return ""
	}
	version := strings.TrimSpace(string(output))
	version = strings.TrimPrefix(version, "codex-cli ")
	if line, _, ok := strings.Cut(version, "\n"); ok {
		version = line
	}
	return strings.TrimSpace(version)
}

// CodexCLIInfo skips catalog refresh for an unpinned dispatch. Only the CLI
// version is needed to interpret multi-turn token usage.
func CodexCLIInfo() CodexModelState {
	deps := defaultCodexDiscoveryDeps()
	binary, err := deps.lookPath("codex")
	if err != nil {
		return CodexModelState{}
	}
	return CodexModelState{CLIPath: binary, CLIVersion: readCodexCLIVersion(binary, deps)}
}

func codexDiscoveryFailureReason(stage string, err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return stage + "_timeout"
	}
	if err == nil {
		return stage + "_invalid"
	}
	return stage + "_failed"
}

func dynamicCodexModelState(capabilities []CodexModelCapability, source, scope, status, binary, version string, fetchedAt time.Time, reason string) CodexModelState {
	models := make([]string, 0, len(capabilities))
	for _, capability := range capabilities {
		models = append(models, capability.Model)
	}
	state := CodexModelState{
		Models:            models,
		Capabilities:      cloneCodexCapabilities(capabilities),
		Source:            source,
		Status:            status,
		CatalogScope:      scope,
		CLIPath:           binary,
		CLIVersion:        version,
		DegradationReason: reason,
	}
	if !fetchedAt.IsZero() {
		state.CatalogFetchedAt = fetchedAt.UTC().Format(time.RFC3339Nano)
	}
	return state
}

func legacyCodexModelState(reason, binary, version string) CodexModelState {
	models := cloneStrings(DefaultModels()["codex"])
	standardReasoning := []string{"low", "medium", "high", "xhigh"}
	capabilities := make([]CodexModelCapability, 0, len(models))
	for _, model := range models {
		capabilities = append(capabilities, CodexModelCapability{
			Model:     model,
			Reasoning: cloneStrings(standardReasoning),
		})
	}
	return CodexModelState{
		Models:            models,
		Capabilities:      capabilities,
		Source:            CodexModelSourceLegacy,
		Status:            "degraded",
		CatalogScope:      CodexCatalogScopeLegacy,
		CLIPath:           binary,
		CLIVersion:        version,
		DegradationReason: strings.Trim(reason, ";"),
	}
}

func builtInCodexModelState() CodexModelState {
	state := legacyCodexModelState("", "", "")
	state.Source = "built_in"
	state.Status = "ok"
	state.DegradationReason = ""
	return state
}

func cloneCodexCapabilities(items []CodexModelCapability) []CodexModelCapability {
	if len(items) == 0 {
		return nil
	}
	out := make([]CodexModelCapability, len(items))
	for i, item := range items {
		out[i] = item
		out[i].Reasoning = cloneStrings(item.Reasoning)
	}
	return out
}

func cloneCodexModelState(state CodexModelState) CodexModelState {
	state.Models = append([]string{}, state.Models...)
	state.Capabilities = cloneCodexCapabilities(state.Capabilities)
	return state
}

type codexDiscoveryCacheEntry struct {
	once  sync.Once
	state CodexModelState
}

var codexDiscoveryCache = struct {
	sync.Mutex
	entries map[string]*codexDiscoveryCacheEntry
}{entries: make(map[string]*codexDiscoveryCacheEntry)}

// CodexModels resolves the PATH-selected Codex executable and discovers its
// model catalog at most once per resolved executable path in this process.
// Path-keyed reuse keeps production discovery hot-path bounded while allowing
// deterministic tests (and an operator who intentionally changes PATH) to use
// a different executable without inheriting another binary's catalog.
func CodexModels() CodexModelState {
	deps := defaultCodexDiscoveryDeps()
	binary, err := deps.lookPath("codex")
	key := strings.TrimSpace(binary)
	if err != nil || key == "" {
		key = "<codex-not-found>"
	}

	codexDiscoveryCache.Lock()
	entry := codexDiscoveryCache.entries[key]
	if entry == nil {
		entry = &codexDiscoveryCacheEntry{}
		codexDiscoveryCache.entries[key] = entry
	}
	codexDiscoveryCache.Unlock()

	entry.once.Do(func() {
		if key == "<codex-not-found>" {
			entry.state = legacyCodexModelState("codex_binary_not_found", "", "")
			return
		}
		entry.state = discoverCodexModelStateForBinary(key, deps)
	})
	return cloneCodexModelState(entry.state)
}

// ModelsWithCodexState overlays one complete Codex catalog onto the existing
// agy/Grok-aware model map. The Codex list replaces the fallback; it is never
// unioned with it.
func ModelsWithCodexState(state CodexModelState) map[string][]string {
	models := ModelsWithCachedAgyAndGrok()
	if state.Source != "" || len(state.Models) > 0 {
		models["codex"] = append([]string{}, state.Models...)
	}
	return models
}

// CodexCapabilityForModel returns a defensive copy of a model capability.
func CodexCapabilityForModel(state CodexModelState, model string) (CodexModelCapability, bool) {
	model = strings.TrimSpace(model)
	for _, capability := range state.Capabilities {
		if capability.Model == model {
			capability.Reasoning = cloneStrings(capability.Reasoning)
			return capability, true
		}
	}
	return CodexModelCapability{}, false
}
