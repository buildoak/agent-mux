package adapter

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/buildoak/agent-mux/internal/report"
	"github.com/buildoak/agent-mux/internal/types"
)

const (
	defaultGrokModel            = "grok-build"
	defaultGrokSandbox          = "workspace"
	defaultGrokMaxTurns         = 20
	grokPromptJSONMaxBytes      = 128 * 1024
	grokSessionFilename         = "grok_session.json"
	grokPromptFilename          = "grok_prompt.md"
	grokPromptJSONFilename      = "grok_prompt.json"
	workerReportFilename        = "worker_report.json"
	grokDebugFilename           = "grok.debug.log"
	grokResumePromptPrefix      = "grok_resume_"
	grokPromptTransportFile     = grokPromptTransport("prompt-file")
	grokPromptTransportJSON     = grokPromptTransport("prompt-json")
	grokWorkerReportSchemaV1    = "agent-mux.worker-report.v1"
	grokPromptJSONOversizeHint  = "Use prompt-file transport until a prompt-json-file transport is available."
	grokPromptJSONOversizeError = "prompt-json payload exceeds argv limit"
)

var grokUUIDExactPattern = regexp.MustCompile(`^` + uuidPatternText + `$`)

type grokPromptTransport string

type GrokAdapter struct {
	mu                sync.Mutex
	responseBuffer    strings.Builder
	expectedSessionID string
	resumeCount       int
	promptTransport   grokPromptTransport
	initialPromptJSON string
	reportSchema      string
	reportContext     report.SanitizeContext
	reportJSONBuffer  strings.Builder
}

type grokStreamEvent struct {
	Type       string `json:"type"`
	Data       string `json:"data"`
	Message    string `json:"message"`
	SessionID  string `json:"sessionId"`
	RequestID  string `json:"requestId"`
	StopReason string `json:"stopReason"`
}

type grokSessionSidecar struct {
	SessionID       string    `json:"session_id"`
	DispatchID      string    `json:"dispatch_id,omitempty"`
	Model           string    `json:"model,omitempty"`
	Cwd             string    `json:"cwd,omitempty"`
	PromptPath      string    `json:"prompt_path,omitempty"`
	PromptTransport string    `json:"prompt_transport"`
	CreatedAt       time.Time `json:"created_at"`
}

type grokPromptBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func (a *GrokAdapter) Binary() string {
	return "grok"
}

func (a *GrokAdapter) Prepare(spec *types.DispatchSpec) (*types.AdapterPrepareResult, error) {
	sessionID := a.ensureSessionID(spec)
	a.setExpectedSessionID(sessionID)

	transport := selectedGrokPromptTransport(spec)
	if err := validateGrokPromptTransport(transport); err != nil {
		return nil, err
	}
	a.setPromptTransport(transport)
	if err := a.setReportState(selectedGrokWorkerReportSchema(spec), transport, spec); err != nil {
		return nil, err
	}
	a.resetReportJSONBuffer()

	switch transport {
	case grokPromptTransportJSON:
		compact, promptPath, err := writeGrokPromptJSONFile(spec, grokPromptJSONFilename, composeGrokPromptBlocks(spec, spec.Prompt))
		if err != nil {
			return nil, err
		}
		a.setInitialPromptJSON(compact)
		if err := writeSessionSidecar(spec, sessionID, promptPath, string(transport)); err != nil {
			return nil, err
		}
	default:
		prompt := composeGrokPrompt(spec, spec.Prompt)
		promptPath, err := writeGrokPromptFile(spec, grokPromptFilename, prompt)
		if err != nil {
			return nil, err
		}
		a.setInitialPromptJSON("")
		if err := writeSessionSidecar(spec, sessionID, promptPath, string(grokPromptTransportFile)); err != nil {
			return nil, err
		}
	}
	return &types.AdapterPrepareResult{SessionID: sessionID}, nil
}

func (a *GrokAdapter) BuildArgs(spec *types.DispatchSpec) []string {
	sessionID := a.ensureSessionID(spec)
	a.setExpectedSessionID(sessionID)

	args := grokBaseArgs(spec, a.initialPromptArgs(spec))
	outputFormat := "streaming-json"
	reportSchema := a.currentReportSchema()
	if reportSchema == grokWorkerReportSchemaV1 {
		outputFormat = "json"
	}
	args = append(args,
		"--output-format", outputFormat,
		"--session-id", sessionID,
		"--model", grokModel(spec),
	)
	args = appendGrokReportSchemaArgs(args, reportSchema)
	args = appendGrokInitialRuntimeArgs(args, spec)
	args = appendGrokCommonRuntimeArgs(args, spec, grokDebugFilename)
	return args
}

func (a *GrokAdapter) EnvVars(spec *types.DispatchSpec) ([]string, error) {
	return nil, nil
}

func (a *GrokAdapter) EnvironmentPolicy() types.AdapterEnvironmentPolicy {
	return types.RestrictedAdapterEnvironmentPolicy("GROK_*", "XAI_API_KEY", "XAI_*")
}

func DefaultGrokModel() string {
	return defaultGrokModel
}

func (a *GrokAdapter) ParseEvent(line string) (*types.HarnessEvent, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil, nil
	}
	if a.currentReportSchema() == grokWorkerReportSchemaV1 {
		return a.parseGrokJSONResponse(line)
	}

	var raw grokStreamEvent
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return nil, err
	}

	evt := &types.HarnessEvent{
		Timestamp: time.Now(),
		Raw:       []byte(line),
	}

	switch raw.Type {
	case "text":
		if raw.Data == "" {
			return nil, nil
		}
		a.mu.Lock()
		a.responseBuffer.WriteString(raw.Data)
		a.mu.Unlock()
		evt.Kind = types.EventProgress
		evt.Text = raw.Data
		return evt, nil

	case "thought":
		// Grok exposes chain-of-thought-like chunks in streaming-json. Never
		// surface them as progress, raw passthrough, or final response text.
		return nil, nil

	case "end":
		if raw.SessionID != "" {
			if expected := a.getExpectedSessionID(); expected != "" && raw.SessionID != expected {
				return nil, fmt.Errorf("grok session mismatch: expected %s, got %s", expected, raw.SessionID)
			}
		}
		a.mu.Lock()
		response := a.responseBuffer.String()
		a.responseBuffer.Reset()
		a.mu.Unlock()
		evt.Kind = types.EventResponse
		evt.Text = response
		evt.SessionID = raw.SessionID
		return evt, nil

	case "error":
		evt.Kind = types.EventError
		evt.ErrorCode = classifyGrokError(raw.Message)
		evt.Text = sanitizeGrokDiagnostic(raw.Message)
		return evt, nil

	case "max_turns_reached":
		evt.Kind = types.EventTurnFailed
		evt.ErrorCode = "max_turns_reached"
		evt.Text = "Grok reached the configured max-turns limit."
		return evt, nil

	default:
		if strings.HasPrefix(raw.Type, "auto_compact_") {
			evt.Kind = types.EventProgress
			evt.Text = "Grok compacted context."
			return evt, nil
		}
		evt.Kind = types.EventRawPassthrough
		return evt, nil
	}
}

func (a *GrokAdapter) SupportsResume() bool {
	return true
}

func (a *GrokAdapter) ResumeArgs(spec *types.DispatchSpec, sessionID string, message string) []string {
	a.setExpectedSessionID(sessionID)
	a.resetReportJSONBuffer()

	transport := a.currentPromptTransport(spec)
	a.mu.Lock()
	a.responseBuffer.Reset()
	a.resumeCount++
	resumePromptExt := ".md"
	if transport == grokPromptTransportJSON {
		resumePromptExt = ".json"
	}
	resumePromptName := fmt.Sprintf("%s%d%s", grokResumePromptPrefix, a.resumeCount, resumePromptExt)
	resumeDebugName := fmt.Sprintf("%s%d.debug.log", grokResumePromptPrefix, a.resumeCount)
	a.mu.Unlock()

	resumePromptPath := filepath.Join(".", resumePromptName)
	var promptArg grokPromptArg
	switch transport {
	case grokPromptTransportJSON:
		compact, path, err := writeGrokPromptJSONFile(spec, resumePromptName, composeGrokPromptBlocks(spec, message))
		if err == nil && path != "" {
			resumePromptPath = path
		} else if spec != nil && spec.ArtifactDir != "" {
			resumePromptPath = filepath.Join(spec.ArtifactDir, resumePromptName)
		}
		promptArg = grokPromptArg{transport: grokPromptTransportJSON, value: compact}
	default:
		prompt := composeGrokPrompt(spec, message)
		if path, err := writeGrokPromptFile(spec, resumePromptName, prompt); err == nil && path != "" {
			resumePromptPath = path
		} else if spec != nil && spec.ArtifactDir != "" {
			resumePromptPath = filepath.Join(spec.ArtifactDir, resumePromptName)
		}
		promptArg = grokPromptArg{transport: grokPromptTransportFile, value: resumePromptPath}
	}
	args := grokBaseArgs(spec, promptArg)
	outputFormat := "streaming-json"
	reportSchema := a.currentReportSchema()
	if reportSchema == grokWorkerReportSchemaV1 {
		outputFormat = "json"
	}
	args = append(args,
		"--output-format", outputFormat,
		"--resume", sessionID,
		"--model", grokModel(spec),
	)
	args = appendGrokReportSchemaArgs(args, reportSchema)
	args = appendGrokCommonRuntimeArgs(args, spec, resumeDebugName)
	return args
}

func (a *GrokAdapter) DiscoverSessionID(spec *types.DispatchSpec) (string, error) {
	if spec == nil || spec.ArtifactDir == "" {
		return "", nil
	}
	data, err := os.ReadFile(filepath.Join(spec.ArtifactDir, grokSessionFilename))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	var sidecar grokSessionSidecar
	if err := json.Unmarshal(data, &sidecar); err != nil {
		return "", err
	}
	return strings.TrimSpace(sidecar.SessionID), nil
}

func (a *GrokAdapter) DiagnoseFailure(ctx types.AdapterFailureDiagnosticContext) *types.AdapterFailureDiagnosis {
	text := strings.Join([]string{
		ctx.Stderr,
		readGrokDebugTail(ctx.Spec),
	}, "\n")
	code := classifyGrokError(text)
	if code == "" || code == "provider_error" {
		return nil
	}
	return &types.AdapterFailureDiagnosis{
		Code:       code,
		Message:    grokDiagnosticMessage(code),
		Suggestion: grokDiagnosticSuggestion(code),
	}
}

func (a *GrokAdapter) RuntimePolicy() types.AdapterRuntimePolicy {
	return types.AdapterRuntimePolicy{
		StdinMode:               types.AdapterStdinEOF,
		OutputMode:              types.AdapterOutputEventStream,
		RequireNonEmptyResponse: true,
		SoftTimeoutWrapupMode:   types.AdapterSoftTimeoutInboxResume,
		FailureContextMode:      types.AdapterFailureContextPrivateDiagnostics,
	}
}

func (a *GrokAdapter) ensureSessionID(spec *types.DispatchSpec) string {
	if spec.EngineOpts == nil {
		spec.EngineOpts = map[string]any{}
	}
	if value, ok := spec.EngineOpts["grok-session-id"].(string); ok && strings.TrimSpace(value) != "" {
		return strings.TrimSpace(value)
	}
	sessionID := newGrokUUID()
	spec.EngineOpts["grok-session-id"] = sessionID
	return sessionID
}

func (a *GrokAdapter) setExpectedSessionID(sessionID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expectedSessionID = strings.TrimSpace(sessionID)
}

func (a *GrokAdapter) getExpectedSessionID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.expectedSessionID
}

func (a *GrokAdapter) setPromptTransport(transport grokPromptTransport) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.promptTransport = transport
}

func (a *GrokAdapter) currentPromptTransport(spec *types.DispatchSpec) grokPromptTransport {
	a.mu.Lock()
	transport := a.promptTransport
	a.mu.Unlock()
	if transport == "" {
		return selectedGrokPromptTransport(spec)
	}
	return transport
}

func (a *GrokAdapter) setInitialPromptJSON(compact string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.initialPromptJSON = compact
}

func (a *GrokAdapter) setReportState(schema string, transport grokPromptTransport, spec *types.DispatchSpec) error {
	schema = strings.TrimSpace(schema)
	switch schema {
	case "", grokWorkerReportSchemaV1:
	default:
		return types.NewAdapterPrepareError("invalid_args", fmt.Sprintf("Unsupported Grok worker report schema %q.", schema), "Use grok-worker-report-schema=agent-mux.worker-report.v1 or omit it.")
	}
	if schema == grokWorkerReportSchemaV1 && transport != grokPromptTransportJSON {
		return types.NewAdapterPrepareError(
			"invalid_args",
			"grok-worker-report-schema requires grok-prompt-transport=prompt-json.",
			"Set both grok-prompt-transport=prompt-json and grok-worker-report-schema=agent-mux.worker-report.v1, or omit the report schema.",
		)
	}

	ctx := report.SanitizeContext{}
	if spec != nil {
		ctx.Cwd = spec.Cwd
		ctx.ArtifactDir = spec.ArtifactDir
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.reportSchema = schema
	a.reportContext = ctx
	return nil
}

func (a *GrokAdapter) currentReportSchema() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reportSchema
}

func (a *GrokAdapter) currentReportContext() report.SanitizeContext {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reportContext
}

func (a *GrokAdapter) resetReportJSONBuffer() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reportJSONBuffer.Reset()
}

func (a *GrokAdapter) initialPromptArgs(spec *types.DispatchSpec) grokPromptArg {
	transport := a.currentPromptTransport(spec)
	if transport == grokPromptTransportJSON {
		a.mu.Lock()
		compact := a.initialPromptJSON
		a.mu.Unlock()
		if compact == "" {
			compact, _ = compactGrokPromptJSON(composeGrokPromptBlocks(spec, spec.Prompt))
		}
		return grokPromptArg{transport: grokPromptTransportJSON, value: compact}
	}
	return grokPromptArg{transport: grokPromptTransportFile, value: grokPromptPath(spec, grokPromptFilename)}
}

func (a *GrokAdapter) parseGrokJSONResponse(line string) (*types.HarnessEvent, error) {
	payload := strings.TrimSpace(line)
	if payload == "" {
		return nil, nil
	}
	a.mu.Lock()
	if a.reportJSONBuffer.Len() > 0 {
		a.reportJSONBuffer.WriteByte('\n')
	}
	a.reportJSONBuffer.WriteString(payload)
	buffered := a.reportJSONBuffer.String()
	a.mu.Unlock()

	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(buffered), &raw); err != nil {
		if isIncompleteJSONError(err) {
			return nil, nil
		}
		a.resetReportJSONBuffer()
		return nil, err
	}
	a.resetReportJSONBuffer()

	evt := &types.HarnessEvent{
		Timestamp: time.Now(),
		Raw:       []byte(buffered),
	}

	if rawType := jsonStringField(raw, "type"); rawType == "error" {
		message := jsonStringField(raw, "message")
		evt.Kind = types.EventError
		evt.ErrorCode = classifyGrokError(message)
		evt.Text = sanitizeGrokDiagnostic(message)
		evt.Raw = []byte(evt.Text)
		return evt, nil
	}

	sessionID := jsonStringField(raw, "sessionId")
	if sessionID != "" {
		if expected := a.getExpectedSessionID(); expected != "" && sessionID != expected {
			return nil, fmt.Errorf("grok session mismatch: expected %s, got %s", expected, sessionID)
		}
	}

	reportJSON := []byte(buffered)
	if text := jsonStringField(raw, "text"); strings.TrimSpace(text) != "" {
		reportJSON = []byte(text)
	} else if _, ok := raw["schema"]; !ok {
		return nil, fmt.Errorf("grok JSON response did not contain a worker report")
	}

	workerReport, canonical, err := report.ParseAndSanitizeJSON(reportJSON, a.currentReportContext())
	if err != nil {
		return nil, fmt.Errorf("parse worker report: %w", err)
	}
	if err := a.writeWorkerReportSidecar(canonical); err != nil {
		return nil, err
	}

	evt.Kind = types.EventResponse
	evt.Text = renderGrokWorkerReport(*workerReport)
	evt.SessionID = sessionID
	evt.Raw = canonical
	return evt, nil
}

func isIncompleteJSONError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var syntaxErr *json.SyntaxError
	return errors.As(err, &syntaxErr) && strings.Contains(strings.ToLower(err.Error()), "unexpected end of json input")
}

func (a *GrokAdapter) writeWorkerReportSidecar(canonical []byte) error {
	ctx := a.currentReportContext()
	if strings.TrimSpace(ctx.ArtifactDir) == "" {
		return fmt.Errorf("missing artifact dir for worker report")
	}
	return os.WriteFile(filepath.Join(ctx.ArtifactDir, workerReportFilename), canonical, 0o644)
}

func renderGrokWorkerReport(workerReport report.WorkerReportV1) string {
	rendered := report.Render(workerReport)
	status := strings.TrimSpace(string(workerReport.Status))
	if status == "" {
		return rendered
	}
	if rendered == "" {
		return "Status: " + status
	}
	return "Status: " + status + "\n\n" + rendered
}

func jsonStringField(raw map[string]json.RawMessage, key string) string {
	value, ok := raw[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(value, &s); err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

func writeSessionSidecar(spec *types.DispatchSpec, sessionID, promptPath, transport string) error {
	if spec == nil {
		return fmt.Errorf("missing dispatch spec")
	}
	if strings.TrimSpace(spec.ArtifactDir) == "" {
		return fmt.Errorf("missing artifact dir")
	}
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("missing Grok session ID")
	}
	if strings.TrimSpace(promptPath) == "" {
		return fmt.Errorf("missing Grok prompt path")
	}
	sidecar := grokSessionSidecar{
		SessionID:       sessionID,
		DispatchID:      spec.DispatchID,
		Model:           grokModel(spec),
		Cwd:             spec.Cwd,
		PromptPath:      promptPath,
		PromptTransport: transport,
		CreatedAt:       time.Now().UTC(),
	}
	data, err := json.MarshalIndent(sidecar, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(spec.ArtifactDir, grokSessionFilename), append(data, '\n'), 0o644)
}

type grokPromptArg struct {
	transport grokPromptTransport
	value     string
}

func grokBaseArgs(spec *types.DispatchSpec, prompt grokPromptArg) []string {
	args := []string{}
	if spec != nil && spec.Cwd != "" {
		args = append(args, "--cwd", spec.Cwd)
	}
	switch prompt.transport {
	case grokPromptTransportJSON:
		args = append(args, "--prompt-json", prompt.value)
	default:
		args = append(args, "--prompt-file", prompt.value)
	}
	return args
}

func appendGrokInitialRuntimeArgs(args []string, spec *types.DispatchSpec) []string {
	sandbox := grokSandbox(spec)
	if sandbox != "" {
		args = append(args, "--sandbox", sandbox)
	}
	if grokAlwaysApprove(spec, sandbox) {
		args = append(args, "--always-approve")
	}
	return args
}

func appendGrokCommonRuntimeArgs(args []string, spec *types.DispatchSpec, debugFilename string) []string {
	args = append(args, "--no-subagents", "--no-memory", "--no-auto-update", "--no-alt-screen")
	if grokDisableWebSearch(spec) {
		args = append(args, "--disable-web-search")
	}
	if maxTurns := grokMaxTurns(spec); maxTurns > 0 {
		args = append(args, "--max-turns", strconv.Itoa(maxTurns))
	}
	if effort := grokEffort(spec); effort != "" {
		args = append(args, "--effort", effort)
	}
	if spec != nil && spec.ArtifactDir != "" && debugFilename != "" {
		args = append(args, "--debug-file", filepath.Join(spec.ArtifactDir, debugFilename))
	}
	return args
}

func appendGrokReportSchemaArgs(args []string, schema string) []string {
	if schema != grokWorkerReportSchemaV1 {
		return args
	}
	schemaBytes, err := report.SchemaJSON()
	if err != nil {
		return args
	}
	return append(args, "--json-schema", string(schemaBytes))
}

func composeGrokPrompt(spec *types.DispatchSpec, prompt string) string {
	if spec != nil && spec.SystemPrompt != "" {
		return spec.SystemPrompt + "\n\n" + prompt
	}
	return prompt
}

func composeGrokPromptBlocks(spec *types.DispatchSpec, prompt string) []grokPromptBlock {
	blocks := make([]grokPromptBlock, 0, 2)
	if spec != nil && spec.SystemPrompt != "" {
		blocks = append(blocks, grokPromptBlock{Type: "text", Text: spec.SystemPrompt})
	}
	blocks = append(blocks, grokPromptBlock{Type: "text", Text: prompt})
	return blocks
}

func selectedGrokPromptTransport(spec *types.DispatchSpec) grokPromptTransport {
	if spec != nil && spec.EngineOpts != nil {
		if value, ok := spec.EngineOpts["grok-prompt-transport"].(string); ok {
			candidate := strings.TrimSpace(value)
			if candidate != "" {
				return grokPromptTransport(candidate)
			}
		}
	}
	return grokPromptTransportFile
}

func selectedGrokWorkerReportSchema(spec *types.DispatchSpec) string {
	if spec != nil && spec.EngineOpts != nil {
		if value, ok := spec.EngineOpts["grok-worker-report-schema"].(string); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func validateGrokPromptTransport(transport grokPromptTransport) error {
	switch transport {
	case grokPromptTransportFile, grokPromptTransportJSON:
		return nil
	default:
		return types.NewAdapterPrepareError("invalid_args", fmt.Sprintf("Unsupported Grok prompt transport %q.", transport), "Use grok-prompt-transport=prompt-file or grok-prompt-transport=prompt-json.")
	}
}

func grokModel(spec *types.DispatchSpec) string {
	if spec != nil && strings.TrimSpace(spec.Model) != "" {
		return strings.TrimSpace(spec.Model)
	}
	return defaultGrokModel
}

func grokSandbox(spec *types.DispatchSpec) string {
	sandbox := defaultGrokSandbox
	if spec != nil {
		if s, ok := spec.EngineOpts["sandbox"].(string); ok && strings.TrimSpace(s) != "" {
			candidate := strings.TrimSpace(s)
			if isAllowedGrokSandbox(candidate) {
				sandbox = candidate
			}
		}
	}
	return sandbox
}

func grokAlwaysApprove(spec *types.DispatchSpec, sandbox string) bool {
	if sandbox == "" || !isAllowedGrokSandbox(sandbox) {
		return false
	}
	return true
}

func grokDisableWebSearch(spec *types.DispatchSpec) bool {
	return true
}

func grokMaxTurns(spec *types.DispatchSpec) int {
	if spec == nil {
		return defaultGrokMaxTurns
	}
	for _, key := range []string{"max-turns", "max_turns"} {
		if value, ok := spec.EngineOpts[key]; ok {
			switch v := value.(type) {
			case int:
				return v
			case int64:
				return int(v)
			case float64:
				return int(v)
			case string:
				if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
					return n
				}
			}
		}
	}
	return defaultGrokMaxTurns
}

func grokEffort(spec *types.DispatchSpec) string {
	if spec == nil {
		return ""
	}
	for _, key := range []string{"effort"} {
		if value, ok := spec.EngineOpts[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return strings.TrimSpace(spec.Effort)
}

func grokPromptPath(spec *types.DispatchSpec, filename string) string {
	if spec != nil && spec.EngineOpts != nil {
		if path, ok := spec.EngineOpts["grok-prompt-path"].(string); ok && strings.TrimSpace(path) != "" {
			return strings.TrimSpace(path)
		}
	}
	if spec != nil && spec.ArtifactDir != "" && filename != "" {
		return filepath.Join(spec.ArtifactDir, filename)
	}
	return filename
}

func writeGrokPromptFile(spec *types.DispatchSpec, filename, prompt string) (string, error) {
	if spec == nil {
		return "", fmt.Errorf("missing dispatch spec")
	}
	if strings.TrimSpace(spec.ArtifactDir) == "" {
		return "", fmt.Errorf("missing artifact dir")
	}
	if strings.TrimSpace(filename) == "" {
		return "", fmt.Errorf("missing prompt filename")
	}
	if spec.EngineOpts == nil {
		spec.EngineOpts = map[string]any{}
	}
	path := filepath.Join(spec.ArtifactDir, filename)
	if err := os.WriteFile(path, []byte(prompt), 0o644); err != nil {
		return "", err
	}
	spec.EngineOpts["grok-prompt-path"] = path
	return path, nil
}

func writeGrokPromptJSONFile(spec *types.DispatchSpec, filename string, blocks []grokPromptBlock) (string, string, error) {
	compact, err := compactGrokPromptJSON(blocks)
	if err != nil {
		return "", "", err
	}
	if spec == nil {
		return compact, "", fmt.Errorf("missing dispatch spec")
	}
	if strings.TrimSpace(spec.ArtifactDir) == "" {
		return compact, "", fmt.Errorf("missing artifact dir")
	}
	if strings.TrimSpace(filename) == "" {
		return compact, "", fmt.Errorf("missing prompt filename")
	}
	if spec.EngineOpts == nil {
		spec.EngineOpts = map[string]any{}
	}
	pretty, err := json.MarshalIndent(blocks, "", "  ")
	if err != nil {
		return compact, "", err
	}
	path := filepath.Join(spec.ArtifactDir, filename)
	if err := os.WriteFile(path, append(pretty, '\n'), 0o644); err != nil {
		return compact, path, err
	}
	spec.EngineOpts["grok-prompt-path"] = path
	return compact, path, nil
}

func compactGrokPromptJSON(blocks []grokPromptBlock) (string, error) {
	data, err := json.Marshal(blocks)
	if err != nil {
		return "", err
	}
	if len(data) > grokPromptJSONMaxBytes {
		return "", types.NewAdapterPrepareError(
			"invalid_args",
			fmt.Sprintf("%s: compact prompt-json is %d bytes; limit is %d bytes.", grokPromptJSONOversizeError, len(data), grokPromptJSONMaxBytes),
			grokPromptJSONOversizeHint,
		)
	}
	return string(data), nil
}

func isAllowedGrokSandbox(sandbox string) bool {
	switch strings.TrimSpace(sandbox) {
	case "workspace", "read-only", "strict", "devbox":
		return true
	default:
		return false
	}
}

func newGrokUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		now := time.Now().UnixNano()
		return fmt.Sprintf("00000000-0000-4000-8000-%012x", now&0xffffffffffff)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func classifyGrokError(text string) string {
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "max turns reached"):
		return "max_turns_reached"
	case strings.Contains(lower, "rate limit") || strings.Contains(lower, "429"):
		return "provider_rate_limited"
	case strings.Contains(lower, "temporarily unavailable") ||
		strings.Contains(lower, "provider unavailable") ||
		strings.Contains(lower, "service unavailable") ||
		strings.Contains(lower, "overloaded") ||
		strings.Contains(lower, "try again later"):
		return "provider_unavailable"
	case strings.Contains(lower, "not logged in") ||
		strings.Contains(lower, "login required") ||
		strings.Contains(lower, "authentication failed") ||
		strings.Contains(lower, "unauthorized"):
		return "provider_auth_failed"
	case strings.Contains(lower, "unknown model") || strings.Contains(lower, "model") && strings.Contains(lower, "not found"):
		return "model_not_found"
	case strings.Contains(lower, "session") && (strings.Contains(lower, "not found") || strings.Contains(lower, "missing")):
		return "resume_session_not_found"
	case strings.Contains(lower, "sandbox") && (strings.Contains(lower, "invalid") || strings.Contains(lower, "refused")):
		return "invalid_args"
	case strings.TrimSpace(text) != "":
		return "provider_error"
	default:
		return ""
	}
}

func grokDiagnosticMessage(code string) string {
	switch code {
	case "provider_auth_failed":
		return "Grok authentication failed."
	case "provider_rate_limited":
		return "Grok provider rate limit or overload was detected."
	case "provider_unavailable":
		return "Grok provider is temporarily unavailable."
	case "model_not_found":
		return "Grok rejected the requested model."
	case "resume_session_not_found":
		return "Grok could not resume the requested session."
	case "max_turns_reached":
		return "Grok reached the configured max-turns limit."
	case "invalid_args":
		return "Grok rejected the adapter arguments."
	default:
		return "Grok reported a provider error."
	}
}

func grokDiagnosticSuggestion(code string) string {
	switch code {
	case "provider_auth_failed":
		return "Run `grok login` or verify the local Grok CLI auth before retrying."
	case "provider_rate_limited":
		return "Retry later or choose a lower-concurrency Grok profile."
	case "provider_unavailable":
		return "Retry later or use another engine while the Grok provider is unavailable."
	case "model_not_found":
		return "Run `grok models` and choose a supported Grok CLI model such as grok-build."
	case "resume_session_not_found":
		return "Retry without resume or verify that the Grok session UUID still exists locally."
	case "max_turns_reached":
		return "Raise the Grok max-turns setting for write-capable tasks."
	case "invalid_args":
		return "Check Grok sandbox and permission options for this profile."
	default:
		return "Inspect private Grok diagnostics in the dispatch artifact directory."
	}
}

func sanitizeGrokDiagnostic(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	text = regexp.MustCompile(`(?i)(authorization)\s*[:=]\s*(?:bearer\s+)?\S+`).ReplaceAllString(text, "$1=<redacted>")
	text = regexp.MustCompile(`(?i)(bearer|token|api[_-]?key)\s*[:=]\s*\S+`).ReplaceAllString(text, "$1=<redacted>")
	text = regexp.MustCompile(`(?i)(sk-[a-z0-9_-]+|xox-[a-z0-9_-]+)`).ReplaceAllString(text, "<redacted-token>")
	text = regexp.MustCompile(`PRIVATE_GROK_[A-Z0-9_]+`).ReplaceAllString(text, "<redacted-grok-private>")
	text = regexp.MustCompile(`(?i)(~/.grok/(?:auth\.json|user-settings\.json|config\.toml|models_cache\.json))`).ReplaceAllString(text, "~/.grok/<private>")
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 500 {
		text = text[:500] + "..."
	}
	return text
}

func readGrokDebugTail(spec *types.DispatchSpec) string {
	if spec == nil || spec.ArtifactDir == "" {
		return ""
	}
	data, err := readTail(filepath.Join(spec.ArtifactDir, grokDebugFilename), 64*1024)
	if err != nil {
		return ""
	}
	return string(data)
}
