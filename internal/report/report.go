package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	SchemaID  = "agent-mux.worker-report.v1"
	SchemaURI = "urn:agent-mux:worker-report:v1"

	MaxSummaryLen      = 500
	MaxStringLen       = 2000
	MaxPathLen         = 1024
	MaxArrayItems      = 100
	MaxEvidenceItems   = 100
	MaxVerificationLen = 100
)

type Status string

const (
	StatusDone    Status = "done"
	StatusPartial Status = "partial"
	StatusBlocked Status = "blocked"
	StatusFailed  Status = "failed"
)

type EvidenceKind string

const (
	EvidenceCommand  EvidenceKind = "command"
	EvidenceTest     EvidenceKind = "test"
	EvidenceFile     EvidenceKind = "file"
	EvidenceArtifact EvidenceKind = "artifact"
	EvidenceSource   EvidenceKind = "source"
	EvidenceManual   EvidenceKind = "manual"
	EvidenceLive     EvidenceKind = "live"
)

type WorkerReportV1 struct {
	Schema       string             `json:"schema"`
	Status       Status             `json:"status"`
	Summary      string             `json:"summary"`
	Done         []string           `json:"done"`
	Found        []string           `json:"found"`
	Evidence     []Evidence         `json:"evidence"`
	Blocked      []string           `json:"blocked"`
	Next         []string           `json:"next"`
	FilesChanged []string           `json:"files_changed"`
	Artifacts    []string           `json:"artifacts"`
	Verification []VerificationStep `json:"verification"`
}

type Evidence struct {
	Kind   EvidenceKind `json:"kind"`
	Value  string       `json:"value"`
	Result string       `json:"result"`
}

type VerificationStep struct {
	Command       string `json:"command"`
	Status        string `json:"status"`
	OutputSummary string `json:"output_summary"`
}

type SanitizeContext struct {
	Cwd              string
	ArtifactDir      string
	DispatchStoreDir string
}

func ParseAndSanitizeJSON(data []byte, ctx SanitizeContext) (*WorkerReportV1, []byte, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var raw WorkerReportV1
	if err := dec.Decode(&raw); err != nil {
		return nil, nil, fmt.Errorf("decode worker report: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, nil, errors.New("decode worker report: trailing JSON value")
	}
	if err := Validate(raw); err != nil {
		return nil, nil, err
	}

	sanitized := Sanitize(raw, ctx)
	if err := Validate(sanitized); err != nil {
		return nil, nil, fmt.Errorf("sanitized report invalid: %w", err)
	}

	canonical, err := CanonicalJSON(sanitized)
	if err != nil {
		return nil, nil, err
	}
	return &sanitized, canonical, nil
}

func CanonicalJSON(r WorkerReportV1) ([]byte, error) {
	if err := Validate(r); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}

func Validate(r WorkerReportV1) error {
	var problems []string
	if r.Schema != SchemaID {
		problems = append(problems, fmt.Sprintf("schema must be %q", SchemaID))
	}
	if !validStatus(r.Status) {
		problems = append(problems, "status must be one of done, partial, blocked, failed")
	}
	if strings.TrimSpace(r.Summary) == "" {
		problems = append(problems, "summary is required")
	}
	checkString("summary", r.Summary, MaxSummaryLen, &problems)
	checkStringSlice("done", r.Done, true, MaxStringLen, &problems)
	checkStringSlice("found", r.Found, true, MaxStringLen, &problems)
	checkEvidence(r.Evidence, &problems)
	checkStringSlice("blocked", r.Blocked, true, MaxStringLen, &problems)
	checkStringSlice("next", r.Next, true, MaxStringLen, &problems)
	checkStringSlice("files_changed", r.FilesChanged, false, MaxPathLen, &problems)
	checkStringSlice("artifacts", r.Artifacts, false, MaxPathLen, &problems)
	checkVerification(r.Verification, &problems)
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

func Sanitize(r WorkerReportV1, ctx SanitizeContext) WorkerReportV1 {
	r.Schema = SchemaID
	r.Status = sanitizeStatus(r.Status)
	r.Summary = sanitizeText(r.Summary, ctx, MaxSummaryLen)
	r.Done = sanitizeTextSlice(r.Done, ctx, MaxStringLen)
	r.Found = sanitizeTextSlice(r.Found, ctx, MaxStringLen)
	r.Blocked = sanitizeTextSlice(r.Blocked, ctx, MaxStringLen)
	r.Next = sanitizeTextSlice(r.Next, ctx, MaxStringLen)
	r.FilesChanged = sanitizePathSlice(r.FilesChanged, ctx)
	r.Artifacts = sanitizePathSlice(r.Artifacts, ctx)
	for i := range r.Evidence {
		if !validEvidenceKind(r.Evidence[i].Kind) {
			r.Evidence[i].Kind = EvidenceManual
		}
		r.Evidence[i].Value = sanitizeText(r.Evidence[i].Value, ctx, MaxStringLen)
		r.Evidence[i].Result = sanitizeText(r.Evidence[i].Result, ctx, MaxStringLen)
	}
	if r.Evidence == nil {
		r.Evidence = []Evidence{}
	}
	for i := range r.Verification {
		r.Verification[i].Command = sanitizeText(r.Verification[i].Command, ctx, MaxStringLen)
		r.Verification[i].Status = sanitizeText(r.Verification[i].Status, ctx, MaxStringLen)
		r.Verification[i].OutputSummary = sanitizeText(r.Verification[i].OutputSummary, ctx, MaxStringLen)
	}
	if r.Verification == nil {
		r.Verification = []VerificationStep{}
	}
	return r
}

func Render(r WorkerReportV1) string {
	var b strings.Builder
	if summary := strings.TrimSpace(r.Summary); summary != "" {
		b.WriteString(summary)
		b.WriteString("\n\n")
	}
	writeStringSection(&b, "Done", r.Done)
	writeStringSection(&b, "Found", r.Found)
	writeEvidenceSection(&b, r.Evidence)
	writeStringSection(&b, "Blocked", r.Blocked)
	writeStringSection(&b, "Next", r.Next)
	return strings.TrimSpace(b.String())
}

func SchemaJSON() ([]byte, error) {
	schema := map[string]any{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"$id":                  SchemaURI,
		"type":                 "object",
		"additionalProperties": false,
		"required": []string{
			"schema",
			"status",
			"summary",
			"done",
			"found",
			"evidence",
			"blocked",
			"next",
		},
		"properties": map[string]any{
			"schema": map[string]any{
				"const": SchemaID,
			},
			"status": map[string]any{
				"type": "string",
				"enum": []string{string(StatusDone), string(StatusPartial), string(StatusBlocked), string(StatusFailed)},
			},
			"summary": stringSchema(1, MaxSummaryLen),
			"done":    stringArraySchema(MaxArrayItems, MaxStringLen),
			"found":   stringArraySchema(MaxArrayItems, MaxStringLen),
			"evidence": map[string]any{
				"type":     "array",
				"maxItems": MaxEvidenceItems,
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"kind", "value", "result"},
					"properties": map[string]any{
						"kind": map[string]any{
							"type": "string",
							"enum": []string{string(EvidenceCommand), string(EvidenceTest), string(EvidenceFile), string(EvidenceArtifact), string(EvidenceSource), string(EvidenceManual), string(EvidenceLive)},
						},
						"value":  stringSchema(0, MaxStringLen),
						"result": stringSchema(0, MaxStringLen),
					},
				},
			},
			"blocked":       stringArraySchema(MaxArrayItems, MaxStringLen),
			"next":          stringArraySchema(MaxArrayItems, MaxStringLen),
			"files_changed": stringArraySchema(MaxArrayItems, MaxPathLen),
			"artifacts":     stringArraySchema(MaxArrayItems, MaxPathLen),
			"verification": map[string]any{
				"type":     "array",
				"maxItems": MaxVerificationLen,
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"command", "status", "output_summary"},
					"properties": map[string]any{
						"command":        stringSchema(0, MaxStringLen),
						"status":         stringSchema(0, MaxStringLen),
						"output_summary": stringSchema(0, MaxStringLen),
					},
				},
			},
		},
	}
	return json.Marshal(schema)
}

func checkStringSlice(name string, values []string, required bool, limit int, problems *[]string) {
	if required && values == nil {
		*problems = append(*problems, name+" must be an array")
		return
	}
	if len(values) > MaxArrayItems {
		*problems = append(*problems, fmt.Sprintf("%s has too many items", name))
	}
	for i, value := range values {
		checkString(fmt.Sprintf("%s[%d]", name, i), value, limit, problems)
	}
}

func checkEvidence(items []Evidence, problems *[]string) {
	if items == nil {
		*problems = append(*problems, "evidence must be an array")
		return
	}
	if len(items) > MaxEvidenceItems {
		*problems = append(*problems, "evidence has too many items")
	}
	for i, item := range items {
		if !validEvidenceKind(item.Kind) {
			*problems = append(*problems, fmt.Sprintf("evidence[%d].kind is invalid", i))
		}
		checkString(fmt.Sprintf("evidence[%d].value", i), item.Value, MaxStringLen, problems)
		checkString(fmt.Sprintf("evidence[%d].result", i), item.Result, MaxStringLen, problems)
	}
}

func checkVerification(items []VerificationStep, problems *[]string) {
	if len(items) > MaxVerificationLen {
		*problems = append(*problems, "verification has too many items")
	}
	for i, item := range items {
		checkString(fmt.Sprintf("verification[%d].command", i), item.Command, MaxStringLen, problems)
		checkString(fmt.Sprintf("verification[%d].status", i), item.Status, MaxStringLen, problems)
		checkString(fmt.Sprintf("verification[%d].output_summary", i), item.OutputSummary, MaxStringLen, problems)
	}
}

func checkString(name, value string, limit int, problems *[]string) {
	if len([]rune(value)) > limit {
		*problems = append(*problems, fmt.Sprintf("%s exceeds %d characters", name, limit))
	}
}

func validStatus(status Status) bool {
	switch status {
	case StatusDone, StatusPartial, StatusBlocked, StatusFailed:
		return true
	default:
		return false
	}
}

func sanitizeStatus(status Status) Status {
	if validStatus(status) {
		return status
	}
	return StatusFailed
}

func validEvidenceKind(kind EvidenceKind) bool {
	switch kind {
	case EvidenceCommand, EvidenceTest, EvidenceFile, EvidenceArtifact, EvidenceSource, EvidenceManual, EvidenceLive:
		return true
	default:
		return false
	}
}

var (
	authHeaderPattern       = regexp.MustCompile(`(?i)(authorization)\s*[:=]\s*(?:bearer\s+)?\S+`)
	credentialAssignPattern = regexp.MustCompile(`(?i)(bearer|token|api[_-]?key)\s*[:=]\s*\S+`)
	tokenPattern            = regexp.MustCompile(`(?i)\b(sk-[a-z0-9_-]{8,}|xox-[a-z0-9_-]{8,}|ghp_[a-z0-9_]{16,}|github_pat_[a-z0-9_]+|glpat-[a-z0-9_-]{8,})\b`)
	privateGrokPattern      = regexp.MustCompile(`PRIVATE_GROK_[A-Z0-9_]+`)
	grokHomePattern         = regexp.MustCompile(`(?i)~/.grok/(?:auth\.json|user-settings\.json|config\.toml|models_cache\.json|[^[:space:]]*token[^[:space:]]*)`)
	absolutePathPattern     = regexp.MustCompile(`(^|[\s([{<])(/[A-Za-z0-9._~@%+=:,/-]+)`)
)

func sanitizeText(value string, ctx SanitizeContext, limit int) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	value = authHeaderPattern.ReplaceAllString(value, "$1=<redacted>")
	value = credentialAssignPattern.ReplaceAllString(value, "$1=<redacted>")
	value = tokenPattern.ReplaceAllString(value, "<redacted-token>")
	value = privateGrokPattern.ReplaceAllString(value, "<redacted-grok-private>")
	value = grokHomePattern.ReplaceAllString(value, "~/.grok/<private>")
	value = replacePrivateGrokFilenames(value)
	value = redactUnsafeAbsolutePaths(value, ctx)
	value = strings.Join(strings.Fields(value), " ")
	return truncateRunes(value, limit)
}

func sanitizeTextSlice(values []string, ctx SanitizeContext, limit int) []string {
	if values == nil {
		return []string{}
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, sanitizeText(value, ctx, limit))
	}
	return out
}

func sanitizePathSlice(paths []string, ctx SanitizeContext) []string {
	if paths == nil {
		return []string{}
	}
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		out = append(out, sanitizePath(path, ctx))
	}
	return out
}

func sanitizePath(path string, ctx SanitizeContext) string {
	path = sanitizeText(path, ctx, MaxPathLen)
	if path == "" {
		return ""
	}
	if strings.Contains(path, "<redacted") || strings.Contains(path, "~/.grok/<private>") {
		return path
	}

	path = filepath.Clean(path)
	base := filepath.Base(path)
	if isPrivateReportPathName(base) || isSensitivePathName(base) {
		return "<redacted-private-artifact>"
	}
	if filepath.IsAbs(path) {
		if isAllowedAbsolutePath(path, ctx) {
			return filepath.Clean(path)
		}
		return "<redacted-path>"
	}
	if path == "." || path == ".." || strings.HasPrefix(path, ".."+string(filepath.Separator)) || strings.HasPrefix(path, "../") {
		return "<redacted-path>"
	}
	return filepath.ToSlash(path)
}

func replacePrivateGrokFilenames(value string) string {
	fields := strings.Fields(value)
	for i, field := range fields {
		trimmed := strings.Trim(field, `"'.,;:()[]{}<>`)
		if trimmed == "" {
			continue
		}
		if isPrivateGrokPathName(filepath.Base(trimmed)) {
			fields[i] = strings.Replace(field, trimmed, "<redacted-private-artifact>", 1)
		}
	}
	return strings.Join(fields, " ")
}

func redactUnsafeAbsolutePaths(value string, ctx SanitizeContext) string {
	return absolutePathPattern.ReplaceAllStringFunc(value, func(match string) string {
		prefix := ""
		candidate := match
		if !strings.HasPrefix(candidate, "/") {
			prefix = candidate[:1]
			candidate = candidate[1:]
		}

		trimmed := strings.TrimRight(candidate, `"'.,;:)]}>`)
		suffix := strings.TrimPrefix(candidate, trimmed)
		if trimmed == "" || !filepath.IsAbs(trimmed) {
			return match
		}
		if isAllowedAbsolutePath(trimmed, ctx) {
			return prefix + trimmed + suffix
		}
		return prefix + "<redacted-path>" + suffix
	})
}

func isAllowedAbsolutePath(path string, ctx SanitizeContext) bool {
	for _, root := range []string{ctx.Cwd, ctx.ArtifactDir, ctx.DispatchStoreDir} {
		if root == "" {
			continue
		}
		if pathWithinRoot(path, root) {
			return true
		}
	}
	return false
}

func pathWithinRoot(path, root string) bool {
	pathAbs, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return false
	}
	rootAbs, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rootAbs, pathAbs)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func isPrivateReportPathName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" || lower == "worker_report.json" {
		return false
	}
	return isPrivateGrokPathName(lower) || isSensitivePathName(lower)
}

func isPrivateGrokPathName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" || lower == "worker_report.json" {
		return false
	}
	switch lower {
	case "grok_prompt.md",
		"grok_prompt.json",
		"grok_session.json",
		"grok.debug.log",
		"grok_private_inspect.json",
		"grok.stderr",
		"grok.stdout",
		"grok-export.md",
		"grok-trace.tar.gz",
		"auth.json",
		"config.json",
		"config.toml",
		"user-settings.json",
		"models_cache.json":
		return true
	}
	return strings.HasPrefix(lower, "grok_resume_") ||
		strings.HasPrefix(lower, "grok_private") ||
		strings.HasPrefix(lower, "grok-private") ||
		strings.HasPrefix(lower, "provider_diagnostic") ||
		strings.HasPrefix(lower, "provider-diagnostic")
}

func isSensitivePathName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	if strings.HasPrefix(lower, "provider_diagnostic") || strings.HasPrefix(lower, "provider-diagnostic") {
		return true
	}
	ext := filepath.Ext(lower)
	switch ext {
	case "", ".env", ".json", ".key", ".log", ".pem", ".toml", ".txt", ".yaml", ".yml":
		return strings.Contains(lower, "token") ||
			strings.Contains(lower, "auth") ||
			strings.Contains(lower, "secret")
	default:
		return false
	}
}

func truncateRunes(value string, limit int) string {
	if limit <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	if limit <= 3 {
		return string(runes[:limit])
	}
	return string(runes[:limit-3]) + "..."
}

func writeStringSection(b *strings.Builder, heading string, values []string) {
	b.WriteString(heading)
	b.WriteString(":\n")
	if len(values) == 0 {
		b.WriteString("- None.\n")
		return
	}
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			continue
		}
		b.WriteString("- ")
		b.WriteString(value)
		b.WriteString("\n")
	}
}

func writeEvidenceSection(b *strings.Builder, evidence []Evidence) {
	b.WriteString("Evidence:\n")
	if len(evidence) == 0 {
		b.WriteString("- None.\n")
		return
	}
	for _, item := range evidence {
		b.WriteString("- [")
		b.WriteString(string(item.Kind))
		b.WriteString("] ")
		b.WriteString(item.Value)
		if strings.TrimSpace(item.Result) != "" {
			b.WriteString(" -> ")
			b.WriteString(item.Result)
		}
		b.WriteString("\n")
	}
}

func stringArraySchema(maxItems, maxLength int) map[string]any {
	return map[string]any{
		"type":     "array",
		"maxItems": maxItems,
		"items":    stringSchema(0, maxLength),
	}
}

func stringSchema(minLength, maxLength int) map[string]any {
	schema := map[string]any{
		"type":      "string",
		"maxLength": maxLength,
	}
	if minLength > 0 {
		schema["minLength"] = minLength
	}
	return schema
}

func StatusValues() []Status {
	values := []Status{StatusDone, StatusPartial, StatusBlocked, StatusFailed}
	return append([]Status(nil), values...)
}

func EvidenceKindValues() []EvidenceKind {
	values := []EvidenceKind{EvidenceCommand, EvidenceTest, EvidenceFile, EvidenceArtifact, EvidenceSource, EvidenceManual, EvidenceLive}
	return append([]EvidenceKind(nil), values...)
}
