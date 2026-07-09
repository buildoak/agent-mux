package config

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const grokModelCacheVersion = 1

var grokModelsRefreshTimeout = 5 * time.Second

type GrokModelState struct {
	Models    []string `json:"models"`
	Source    string   `json:"source"`
	Status    string   `json:"status"`
	CachePath string   `json:"cache_path,omitempty"`
}

type grokModelCacheFile struct {
	Version     int       `json:"version"`
	Source      string    `json:"source"`
	Status      string    `json:"status"`
	Models      []string  `json:"models"`
	GrokVersion string    `json:"grok_version,omitempty"`
	RefreshedAt time.Time `json:"refreshed_at"`
}

// GrokModelCachePath returns the agent-mux cache path for dynamic Grok models.
func GrokModelCachePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(home) == "" {
		return "", errors.New("empty home directory")
	}
	return filepath.Join(home, ".agent-mux", "cache", "grok-models.json"), nil
}

// GrokLocalModelCachePath returns the Grok CLI's local model cache path.
func GrokLocalModelCachePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(home) == "" {
		return "", errors.New("empty home directory")
	}
	return filepath.Join(home, ".grok", "models_cache.json"), nil
}

// ModelsWithCachedAgyAndGrok returns deterministic built-ins unless valid local
// model caches exist. Grok caches override built-ins because stale Grok models
// fail preflight and dispatch. This never invokes provider CLIs.
func ModelsWithCachedAgyAndGrok() map[string][]string {
	models := ModelsWithCachedAgy()
	state := CachedGrokModelState()
	if state.Source != "built_in" && len(state.Models) > 0 {
		models["grok"] = cloneStrings(state.Models)
	}
	return models
}

// CachedGrokModelState returns cached Grok models when a valid cache exists,
// otherwise the Grok CLI local cache when present, otherwise built-ins. It
// never invokes the Grok CLI.
func CachedGrokModelState() GrokModelState {
	cachePath, err := GrokModelCachePath()
	if err == nil {
		if state, readErr := readGrokModelCache(cachePath); readErr == nil {
			state.CachePath = cachePath
			return state
		}
	}

	localPath, err := GrokLocalModelCachePath()
	if err == nil {
		if models, readErr := ReadGrokLocalModelCache(localPath); readErr == nil && len(models) > 0 {
			return GrokModelState{
				Models:    cloneStrings(models),
				Source:    "grok_local_cache",
				Status:    "ok",
				CachePath: localPath,
			}
		}
	}

	status := "fallback"
	if _, err := GrokModelCachePath(); err != nil {
		status = "cache_unavailable"
	}
	return fallbackGrokModelState(status)
}

// RefreshGrokModelCache runs `grok models` with a short timeout, parses model
// names, and writes the agent-mux cache. Normal config/dispatch paths should
// not call it.
func RefreshGrokModelCache() (GrokModelState, error) {
	cachePath, pathErr := GrokModelCachePath()
	ctx, cancel := context.WithTimeout(context.Background(), grokModelsRefreshTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "grok", "models")
	output, err := cmd.Output()
	if ctx.Err() == context.DeadlineExceeded {
		state := fallbackGrokModelState("refresh_timeout")
		state.CachePath = cachePath
		return state, fmt.Errorf("grok models timed out after %s", grokModelsRefreshTimeout)
	}
	if err != nil {
		state := fallbackGrokModelState("refresh_failed")
		state.CachePath = cachePath
		return state, fmt.Errorf("grok models failed: %w", err)
	}

	models := ParseGrokModelNames(output)
	if len(models) == 0 {
		state := fallbackGrokModelState("refresh_empty")
		state.CachePath = cachePath
		return state, fmt.Errorf("grok models returned no parseable model names")
	}
	if pathErr != nil {
		return GrokModelState{
			Models: cloneStrings(models),
			Source: "grok_models",
			Status: "refresh_cache_unavailable",
		}, pathErr
	}
	grokVersion := readGrokVersion(ctx)
	if err := writeGrokModelCache(cachePath, models, grokVersion); err != nil {
		return GrokModelState{
			Models:    cloneStrings(models),
			Source:    "grok_models",
			Status:    "refresh_cache_write_failed",
			CachePath: cachePath,
		}, err
	}
	return GrokModelState{
		Models:    cloneStrings(models),
		Source:    "grok_models",
		Status:    "refreshed",
		CachePath: cachePath,
	}, nil
}

// ReadGrokLocalModelCache extracts model ids from the Grok CLI local cache.
func ReadGrokLocalModelCache(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	models := parseGrokModelJSON(bytes.TrimSpace(data))
	if len(models) == 0 {
		return nil, errors.New("grok local model cache has no models")
	}
	return filterGrokModelNames(models), nil
}

// ParseGrokModelNames extracts model ids from common `grok models` output
// shapes: JSON arrays/objects and simple text or bullet lists.
func ParseGrokModelNames(output []byte) []string {
	trimmed := bytes.TrimSpace(output)
	if len(trimmed) == 0 {
		return nil
	}
	if models := parseGrokModelJSON(trimmed); len(models) > 0 {
		return filterGrokModelNames(models)
	}

	var models []string
	scanner := bufio.NewScanner(bytes.NewReader(trimmed))
	for scanner.Scan() {
		name := cleanGrokModelLine(scanner.Text())
		if name == "" {
			continue
		}
		models = append(models, name)
	}
	return filterGrokModelNames(models)
}

func parseGrokModelJSON(output []byte) []string {
	var raw any
	if err := json.Unmarshal(output, &raw); err != nil {
		return nil
	}
	return extractGrokModelNames(raw)
}

func extractGrokModelNames(raw any) []string {
	switch v := raw.(type) {
	case []any:
		var out []string
		for _, item := range v {
			out = append(out, extractGrokModelNames(item)...)
		}
		return out
	case map[string]any:
		for _, key := range []string{"models", "data", "items"} {
			if nested, ok := v[key]; ok {
				if names := extractGrokModelNames(nested); len(names) > 0 {
					return names
				}
			}
		}
		for _, key := range []string{"id", "model", "name"} {
			if s, ok := v[key].(string); ok {
				if name := strings.TrimSpace(s); name != "" {
					return []string{name}
				}
			}
		}

		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		var out []string
		for _, key := range keys {
			if isLikelyGrokModelName(key) {
				out = append(out, key)
				continue
			}
			out = append(out, extractGrokModelNames(v[key])...)
		}
		return out
	case string:
		if name := strings.TrimSpace(v); name != "" {
			return []string{name}
		}
	}
	return nil
}

func cleanGrokModelLine(line string) string {
	line = strings.TrimSpace(line)
	if line == "" {
		return ""
	}
	line = strings.Trim(line, "`")
	line = strings.TrimSpace(line)
	lower := strings.ToLower(line)
	if strings.HasPrefix(lower, "default model:") {
		line = strings.TrimSpace(line[strings.Index(line, ":")+1:])
		lower = strings.ToLower(line)
	}
	if lower == "models" || lower == "models:" || lower == "available models" || lower == "available models:" {
		return ""
	}
	if strings.HasPrefix(lower, "name ") || strings.HasPrefix(lower, "name\t") || strings.HasPrefix(lower, "name|") {
		return ""
	}

	line = strings.TrimLeft(line, "-* \t")
	line = strings.TrimSpace(line)
	line = trimOrderedPrefix(line)
	if idx := strings.Index(line, "|"); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	if idx := strings.Index(line, "\t"); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	if strings.HasSuffix(strings.ToLower(line), " (default)") {
		line = strings.TrimSpace(line[:len(line)-len(" (default)")])
	}
	return strings.TrimSpace(line)
}

func filterGrokModelNames(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	var models []string
	for _, item := range items {
		name := strings.TrimSpace(item)
		if !isLikelyGrokModelName(name) {
			continue
		}
		models = append(models, name)
	}
	return orderGrokModelNames(deduplicateStrings(models))
}

func isLikelyGrokModelName(name string) bool {
	if name == "" || len(name) > 120 {
		return false
	}
	lower := strings.ToLower(name)
	rejectFragments := []string{
		"error", "failed", "failure", "unauthorized", "forbidden",
		"authenticate", "authentication", "login", "log in",
		"usage:", "command not found", "not configured",
	}
	for _, fragment := range rejectFragments {
		if strings.Contains(lower, fragment) {
			return false
		}
	}
	if strings.ContainsAny(name, "\r\n") || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return false
	}
	if strings.ContainsAny(name, " \t:") {
		return false
	}
	return strings.HasPrefix(lower, "grok-") || strings.Contains(lower, "composer")
}

func orderGrokModelNames(models []string) []string {
	if len(models) < 2 {
		return models
	}
	priority := map[string]int{}
	for i, model := range DefaultModels()["grok"] {
		priority[model] = i
	}
	out := cloneStrings(models)
	sort.SliceStable(out, func(i, j int) bool {
		pi, iKnown := priority[out[i]]
		pj, jKnown := priority[out[j]]
		if iKnown && jKnown {
			return pi < pj
		}
		if iKnown != jKnown {
			return iKnown
		}
		return out[i] < out[j]
	})
	return out
}

func grokModelsWithBuiltInDefaults(models []string) []string {
	combined := append(cloneStrings(DefaultModels()["grok"]), models...)
	return orderGrokModelNames(deduplicateStrings(combined))
}

func readGrokModelCache(path string) (GrokModelState, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return GrokModelState{}, err
	}
	var cache grokModelCacheFile
	if err := json.Unmarshal(data, &cache); err != nil {
		return GrokModelState{}, err
	}
	if cache.Version != grokModelCacheVersion {
		return GrokModelState{}, fmt.Errorf("grok model cache version %d unsupported", cache.Version)
	}
	if cache.Source != "grok_models" || cache.Status != "ok" {
		return GrokModelState{}, fmt.Errorf("grok model cache source/status invalid: %s/%s", cache.Source, cache.Status)
	}
	if cache.RefreshedAt.IsZero() {
		return GrokModelState{}, errors.New("grok model cache missing refreshed_at")
	}
	models := filterGrokModelNames(cache.Models)
	if len(models) == 0 {
		return GrokModelState{}, errors.New("grok model cache has no models")
	}
	return GrokModelState{
		Models: cloneStrings(models),
		Source: "cache",
		Status: "ok",
	}, nil
}

func writeGrokModelCache(path string, models []string, grokVersion string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	models = filterGrokModelNames(models)
	if len(models) == 0 {
		return errors.New("grok model cache has no valid models")
	}
	cache := grokModelCacheFile{
		Version:     grokModelCacheVersion,
		Source:      "grok_models",
		Status:      "ok",
		Models:      models,
		GrokVersion: strings.TrimSpace(grokVersion),
		RefreshedAt: time.Now().UTC(),
	}
	data, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(path), ".grok-models-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func readGrokVersion(parent context.Context) string {
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()

	output, err := exec.CommandContext(ctx, "grok", "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}

func fallbackGrokModelState(status string) GrokModelState {
	if status == "" {
		status = "fallback"
	}
	return GrokModelState{
		Models: cloneStrings(DefaultModels()["grok"]),
		Source: "built_in",
		Status: status,
	}
}
