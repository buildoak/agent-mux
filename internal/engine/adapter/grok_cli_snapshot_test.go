//go:build grokdrift

package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

const (
	grokCLISnapshotSchema = "agent-mux.grok-cli.snapshot.v1"
	grokDriftUpdateEnv    = "GROK_DRIFT_UPDATE"
)

var grokSnapshotHelpCommands = []grokSnapshotCommandSpec{
	{Name: "help", Args: []string{"--help"}},
	{Name: "agent-help", Args: []string{"agent", "--help"}},
	{Name: "agent-stdio-help", Args: []string{"agent", "stdio", "--help"}},
}

type grokCLISnapshot struct {
	Schema        string                `json:"schema"`
	Version       string                `json:"version"`
	VersionOutput string                `json:"version_output"`
	Commands      []grokCommandSnapshot `json:"commands"`
}

type grokCommandSnapshot struct {
	Name        string   `json:"name"`
	Args        []string `json:"args"`
	Flags       []string `json:"flags,omitempty"`
	Subcommands []string `json:"subcommands,omitempty"`
}

type grokSnapshotCommandSpec struct {
	Name string
	Args []string
}

func TestGrokCLISnapshot(t *testing.T) {
	if _, err := exec.LookPath("grok"); err != nil {
		t.Skipf("grok binary not found on PATH; tagged drift snapshot is a local/manual gate: %v", err)
	}

	snapshot, commands := collectGrokCLISnapshot(t)
	fixturePath := grokCLISnapshotFixturePath(t, snapshot.Version)

	if os.Getenv(grokDriftUpdateEnv) == "1" {
		writeGrokCLISnapshotFixture(t, fixturePath, snapshot)
		t.Logf("updated Grok CLI snapshot fixture: %s", fixturePath)
		t.Logf("read-only commands: %s", strings.Join(commands, "; "))
		return
	}

	expected := readGrokCLISnapshotFixture(t, fixturePath)
	if diff := diffGrokCLISnapshot(expected, snapshot); diff != "" {
		t.Fatalf("Grok CLI snapshot drift for %s\n%s\nread-only commands: %s\nset %s=1 to accept this local CLI drift into %s",
			snapshot.Version, diff, strings.Join(commands, "; "), grokDriftUpdateEnv, fixturePath)
	}
	t.Logf("Grok CLI snapshot matched %s", fixturePath)
	t.Logf("read-only commands: %s", strings.Join(commands, "; "))
}

func collectGrokCLISnapshot(t *testing.T) (grokCLISnapshot, []string) {
	t.Helper()

	versionOutput := strings.TrimSpace(runGrokSnapshotCommand(t, "--version"))
	version := parseGrokVersion(t, versionOutput)

	snapshot := grokCLISnapshot{
		Schema:        grokCLISnapshotSchema,
		Version:       version,
		VersionOutput: scrubGrokHelpOutput(versionOutput),
	}
	commands := []string{"grok --version"}

	for _, spec := range grokSnapshotHelpCommands {
		output := scrubGrokHelpOutput(runGrokSnapshotCommand(t, spec.Args...))
		flags, subcommands := parseGrokHelpSnapshot(output)
		snapshot.Commands = append(snapshot.Commands, grokCommandSnapshot{
			Name:        spec.Name,
			Args:        append([]string(nil), spec.Args...),
			Flags:       flags,
			Subcommands: subcommands,
		})
		commands = append(commands, "grok "+strings.Join(spec.Args, " "))
	}

	if encoded, err := json.Marshal(snapshot); err != nil {
		t.Fatalf("marshal snapshot for scrub check: %v", err)
	} else if bytes.Contains(encoded, []byte(os.Getenv("HOME"))) && os.Getenv("HOME") != "" {
		t.Fatalf("snapshot contains local HOME path")
	}

	return snapshot, commands
}

func runGrokSnapshotCommand(t *testing.T, args ...string) string {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	sandboxDir := t.TempDir()
	cmd := exec.CommandContext(ctx, "grok", args...)
	cmd.Dir = sandboxDir
	cmd.Env = scrubbedGrokSnapshotEnv(sandboxDir)

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("grok %s timed out", strings.Join(args, " "))
	}
	if err != nil {
		t.Fatalf("grok %s failed: %v\nstdout:\n%s\nstderr:\n%s",
			strings.Join(args, " "), err, scrubGrokHelpOutput(stdout.String()), scrubGrokHelpOutput(stderr.String()))
	}
	return stdout.String()
}

func scrubbedGrokSnapshotEnv(root string) []string {
	path := os.Getenv("PATH")
	temp := filepath.Join(root, "tmp")
	home := filepath.Join(root, "home")
	return []string{
		"PATH=" + path,
		"HOME=" + home,
		"USER=agent-mux-drift",
		"LOGNAME=agent-mux-drift",
		"TMPDIR=" + temp,
		"XDG_CONFIG_HOME=" + filepath.Join(root, "config"),
		"XDG_CACHE_HOME=" + filepath.Join(root, "cache"),
		"XDG_DATA_HOME=" + filepath.Join(root, "data"),
		"GROK_CONFIG_HOME=" + filepath.Join(root, "grok-config"),
		"NO_COLOR=1",
		"TERM=dumb",
		"CI=1",
		"LANG=C",
		"LC_ALL=C",
	}
}

func parseGrokVersion(t *testing.T, output string) string {
	t.Helper()
	re := regexp.MustCompile(`\bgrok\s+([0-9]+\.[0-9]+\.[0-9]+)\b`)
	matches := re.FindStringSubmatch(output)
	if len(matches) != 2 {
		t.Fatalf("could not parse grok semantic version from %q", output)
	}
	return matches[1]
}

func grokCLISnapshotFixturePath(t *testing.T, version string) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test source path")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(filename), "..", "..", ".."))
	return filepath.Join(repoRoot, "tests", "fixtures", "grok-cli", version, "snapshot.json")
}

func readGrokCLISnapshotFixture(t *testing.T, path string) grokCLISnapshot {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read snapshot fixture %s: %v", path, err)
	}
	var snapshot grokCLISnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatalf("unmarshal snapshot fixture %s: %v", path, err)
	}
	return snapshot
}

func writeGrokCLISnapshotFixture(t *testing.T, path string, snapshot grokCLISnapshot) {
	t.Helper()
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		t.Fatalf("marshal snapshot fixture: %v", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create snapshot fixture directory: %v", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write snapshot fixture %s: %v", path, err)
	}
}

func parseGrokHelpSnapshot(output string) ([]string, []string) {
	var flags []string
	var subcommands []string
	flagSet := make(map[string]bool)
	subcommandSet := make(map[string]bool)

	section := ""
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		switch trimmed {
		case "Options:":
			section = "options"
			continue
		case "Commands:":
			section = "commands"
			continue
		case "Arguments:", "Usage:":
			section = ""
			continue
		}
		if trimmed == "" {
			continue
		}

		switch section {
		case "options":
			if !strings.HasPrefix(line, "  ") {
				section = ""
				continue
			}
			for _, flag := range parseGrokOptionLineFlags(line) {
				flagSet[flag] = true
			}
		case "commands":
			if !strings.HasPrefix(line, "  ") {
				section = ""
				continue
			}
			fields := strings.Fields(trimmed)
			if len(fields) > 0 && isGrokSubcommandName(fields[0]) {
				subcommandSet[fields[0]] = true
			}
		}
	}

	for flag := range flagSet {
		flags = append(flags, flag)
	}
	for subcommand := range subcommandSet {
		subcommands = append(subcommands, subcommand)
	}
	sort.Strings(flags)
	sort.Strings(subcommands)
	return flags, subcommands
}

func parseGrokOptionLineFlags(line string) []string {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "-") {
		return nil
	}

	var flags []string
	for _, field := range strings.Fields(trimmed) {
		cleaned := strings.TrimRight(strings.TrimSuffix(field, ","), ",")
		cleaned = strings.Trim(cleaned, "[]()")
		if !strings.HasPrefix(cleaned, "-") {
			continue
		}
		cleaned = strings.TrimRight(cleaned, ",")
		if strings.HasPrefix(cleaned, "----") {
			cleaned = "--" + strings.TrimLeft(cleaned, "-")
		}
		if isGrokFlagName(cleaned) {
			flags = append(flags, cleaned)
		}
	}
	return flags
}

func isGrokFlagName(value string) bool {
	if strings.HasPrefix(value, "--") {
		name := strings.TrimPrefix(value, "--")
		return name != "" && isGrokKebabIdentifier(name)
	}
	if strings.HasPrefix(value, "-") {
		name := strings.TrimPrefix(value, "-")
		return len(name) == 1 && ((name[0] >= 'a' && name[0] <= 'z') || (name[0] >= 'A' && name[0] <= 'Z'))
	}
	return false
}

func isGrokSubcommandName(value string) bool {
	return isGrokKebabIdentifier(value)
}

func isGrokKebabIdentifier(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			continue
		}
		return false
	}
	return true
}

func diffGrokCLISnapshot(expected, actual grokCLISnapshot) string {
	var b strings.Builder
	if expected.Schema != actual.Schema {
		fmt.Fprintf(&b, "schema: expected %q, actual %q\n", expected.Schema, actual.Schema)
	}
	if expected.Version != actual.Version {
		fmt.Fprintf(&b, "version: expected %q, actual %q\n", expected.Version, actual.Version)
	}
	if expected.VersionOutput != actual.VersionOutput {
		fmt.Fprintf(&b, "version_output: expected %q, actual %q\n", expected.VersionOutput, actual.VersionOutput)
	}

	expectedCommands := commandsByName(expected.Commands)
	actualCommands := commandsByName(actual.Commands)
	for _, name := range sortedCommandNames(expectedCommands, actualCommands) {
		exp, hasExpected := expectedCommands[name]
		act, hasActual := actualCommands[name]
		switch {
		case !hasExpected:
			fmt.Fprintf(&b, "%s: added command snapshot\n", name)
			continue
		case !hasActual:
			fmt.Fprintf(&b, "%s: removed command snapshot\n", name)
			continue
		}
		if !equalStringSlices(exp.Args, act.Args) {
			fmt.Fprintf(&b, "%s args: expected %v, actual %v\n", name, exp.Args, act.Args)
		}
		appendSetDiff(&b, name+" flags", exp.Flags, act.Flags)
		appendSetDiff(&b, name+" subcommands", exp.Subcommands, act.Subcommands)
	}
	return strings.TrimSpace(b.String())
}

func commandsByName(commands []grokCommandSnapshot) map[string]grokCommandSnapshot {
	out := make(map[string]grokCommandSnapshot, len(commands))
	for _, command := range commands {
		out[command.Name] = command
	}
	return out
}

func sortedCommandNames(maps ...map[string]grokCommandSnapshot) []string {
	seen := make(map[string]bool)
	var names []string
	for _, m := range maps {
		for name := range m {
			if !seen[name] {
				names = append(names, name)
				seen[name] = true
			}
		}
	}
	sort.Strings(names)
	return names
}

func appendSetDiff(b *strings.Builder, label string, expected, actual []string) {
	added, removed := stringSetDelta(expected, actual)
	if len(added) > 0 {
		fmt.Fprintf(b, "%s added: %s\n", label, strings.Join(added, ", "))
	}
	if len(removed) > 0 {
		fmt.Fprintf(b, "%s removed: %s\n", label, strings.Join(removed, ", "))
	}
}

func stringSetDelta(expected, actual []string) ([]string, []string) {
	expectedSet := make(map[string]bool, len(expected))
	actualSet := make(map[string]bool, len(actual))
	for _, value := range expected {
		expectedSet[value] = true
	}
	for _, value := range actual {
		actualSet[value] = true
	}

	var added []string
	var removed []string
	for value := range actualSet {
		if !expectedSet[value] {
			added = append(added, value)
		}
	}
	for value := range expectedSet {
		if !actualSet[value] {
			removed = append(removed, value)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed
}

func equalStringSlices(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func scrubGrokHelpOutput(output string) string {
	output = strings.ReplaceAll(output, "\r\n", "\n")
	output = regexp.MustCompile(`/Users/[^\s"'`+"`"+`]+`).ReplaceAllString(output, "<redacted-user-path>")
	output = regexp.MustCompile(`/private/var/folders/[^\s"'`+"`"+`]+`).ReplaceAllString(output, "<redacted-temp-path>")
	output = regexp.MustCompile(`/var/folders/[^\s"'`+"`"+`]+`).ReplaceAllString(output, "<redacted-temp-path>")
	output = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*=(?:[^\s\]]+)`).ReplaceAllStringFunc(output, func(match string) string {
		if strings.HasPrefix(match, "GROK_SANDBOX=") {
			return "GROK_SANDBOX="
		}
		return "<redacted-env>"
	})
	return output
}
