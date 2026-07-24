package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/buildoak/agent-mux/internal/sanitize"
	"gopkg.in/yaml.v3"
)

type CoordinatorSpec struct {
	Name                  string
	Model                 string
	Effort                string
	Engine                string
	Skills                []string
	Timeout               int
	Grace                 int
	ConvergenceCheckpoint int
	Description           string
	SystemPrompt          string
}

func LoadProfile(name string) (*CoordinatorSpec, error) {
	name = strings.TrimSpace(name)
	if err := sanitize.ValidateBasename(name); err != nil {
		return nil, fmt.Errorf("invalid profile name %q: %w", name, err)
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("get home directory: %w", err)
	}

	promptsDir := filepath.Join(homeDir, ".agent-mux", "prompts")

	path := filepath.Join(promptsDir, name+".md")
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			available, aerr := availableCoordinators([]string{promptsDir})
			if aerr != nil {
				return nil, aerr
			}
			return nil, fmt.Errorf("profile %q not found. Available profiles: %v", name, available)
		}
		return nil, fmt.Errorf("stat profile %q: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("profile path %q is a directory", path)
	}

	spec, err := loadCoordinatorSpec(path, name)
	if err != nil {
		return nil, err
	}
	return spec, nil
}

func loadCoordinatorSpec(path, name string) (*CoordinatorSpec, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read profile %q: %w", path, err)
	}

	frontmatter, body, err := splitFrontmatter(data)
	if err != nil {
		return nil, fmt.Errorf("parse profile %q: %w", path, err)
	}

	spec := &CoordinatorSpec{
		Name:         name,
		SystemPrompt: body,
	}

	if len(frontmatter) == 0 {
		return spec, nil
	}

	var parsed struct {
		Model                 string   `yaml:"model"`
		Effort                string   `yaml:"effort"`
		Engine                string   `yaml:"engine"`
		Skills                []string `yaml:"skills"`
		Timeout               int      `yaml:"timeout"`
		Grace                 int      `yaml:"grace"`
		ConvergenceCheckpoint int      `yaml:"convergence_checkpoint"`
		Description           string   `yaml:"description"`
	}
	if err := yaml.Unmarshal(frontmatter, &parsed); err != nil {
		return nil, fmt.Errorf("decode frontmatter: %w", err)
	}

	var raw map[string]any
	if err := yaml.Unmarshal(frontmatter, &raw); err != nil {
		return nil, fmt.Errorf("decode frontmatter fields: %w", err)
	}
	if _, ok := raw["timeout"]; ok {
		if err := validatePositiveInt("timeout", path, parsed.Timeout); err != nil {
			return nil, err
		}
	}
	if _, ok := raw["grace"]; ok {
		if err := validatePositiveInt("grace", path, parsed.Grace); err != nil {
			return nil, err
		}
	}
	if _, ok := raw["convergence_checkpoint"]; ok {
		if err := validatePositiveInt("convergence_checkpoint", path, parsed.ConvergenceCheckpoint); err != nil {
			return nil, err
		}
	}
	if parsed.Timeout > 0 && parsed.ConvergenceCheckpoint >= parsed.Timeout {
		return nil, &profileConstraintError{
			field:  "convergence_checkpoint",
			source: path,
			detail: fmt.Sprintf("must be less than timeout (%d)", parsed.Timeout),
		}
	}

	spec.Model = parsed.Model
	spec.Effort = parsed.Effort
	spec.Engine = parsed.Engine
	spec.Skills = append([]string(nil), parsed.Skills...)
	spec.Timeout = parsed.Timeout
	spec.Grace = parsed.Grace
	spec.ConvergenceCheckpoint = parsed.ConvergenceCheckpoint
	spec.Description = parsed.Description

	return spec, nil
}

type profileConstraintError struct {
	field  string
	source string
	detail string
}

func (e *profileConstraintError) Error() string {
	return fmt.Sprintf("invalid %s in %q: %s", e.field, e.source, e.detail)
}

func (e *profileConstraintError) Unwrap() error {
	return &ValidationError{Field: e.field, Source: e.source, Value: 1}
}

func splitFrontmatter(data []byte) ([]byte, string, error) {
	content := string(data)
	if !strings.HasPrefix(content, "---") {
		return nil, content, nil
	}

	lines := strings.SplitAfter(content, "\n")
	if len(lines) == 0 || strings.TrimRight(lines[0], "\r\n") != "---" {
		return nil, content, nil
	}

	var frontmatter strings.Builder
	offset := len(lines[0])
	for i := 1; i < len(lines); i++ {
		line := lines[i]
		offset += len(line)
		if strings.TrimRight(line, "\r\n") == "---" {
			return []byte(frontmatter.String()), content[offset:], nil
		}
		frontmatter.WriteString(line)
	}

	return nil, "", fmt.Errorf("missing closing frontmatter delimiter")
}

// PromptFileInfo describes a discovered prompt/profile file for `config prompts`.
type PromptFileInfo struct {
	Name                  string   `json:"name"`
	Path                  string   `json:"path"`
	Source                string   `json:"source"`
	Skills                []string `json:"skills,omitempty"`
	Effort                string   `json:"effort,omitempty"`
	Engine                string   `json:"engine,omitempty"`
	Model                 string   `json:"model,omitempty"`
	Timeout               int      `json:"timeout,omitempty"`
	Grace                 int      `json:"grace,omitempty"`
	ConvergenceCheckpoint int      `json:"convergence_checkpoint,omitempty"`
	Description           string   `json:"description,omitempty"`
}

// DiscoverPromptFiles scans ~/.agent-mux/prompts/ and returns all prompt files.
func DiscoverPromptFiles() []PromptFileInfo {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil
	}

	promptsDir := filepath.Join(homeDir, ".agent-mux", "prompts")
	entries, err := os.ReadDir(promptsDir)
	if err != nil {
		return nil
	}

	var results []PromptFileInfo
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		fname := entry.Name()
		if filepath.Ext(fname) != ".md" {
			continue
		}
		name := strings.TrimSuffix(fname, ".md")

		fullPath := filepath.Join(promptsDir, fname)
		info := PromptFileInfo{
			Name:   name,
			Path:   fullPath,
			Source: "~/.agent-mux/prompts",
		}

		// Try to parse frontmatter for metadata.
		if spec, err := loadCoordinatorSpec(fullPath, name); err == nil {
			info.Skills = spec.Skills
			info.Effort = spec.Effort
			info.Engine = spec.Engine
			info.Model = spec.Model
			info.Timeout = spec.Timeout
			info.Grace = spec.Grace
			info.ConvergenceCheckpoint = spec.ConvergenceCheckpoint
			info.Description = spec.Description
		}

		results = append(results, info)
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].Name < results[j].Name
	})
	return results
}

func availableCoordinators(dirs []string) ([]string, error) {
	seen := map[string]struct{}{}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("read profile directory %q: %w", dir, err)
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if filepath.Ext(name) != ".md" {
				continue
			}
			seen[strings.TrimSuffix(name, ".md")] = struct{}{}
		}
	}

	available := make([]string, 0, len(seen))
	for name := range seen {
		available = append(available, name)
	}
	sort.Strings(available)
	return available, nil
}
