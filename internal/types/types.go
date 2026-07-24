package types

import (
	"encoding/json"
	"time"
)

type DispatchStatus string

const (
	StatusCompleted DispatchStatus = "completed"
	StatusTimedOut  DispatchStatus = "timed_out"
	StatusFailed    DispatchStatus = "failed"
)

type DispatchResult struct {
	SchemaVersion      int               `json:"schema_version"`
	Status             DispatchStatus    `json:"status"`
	DispatchID         string            `json:"dispatch_id"`
	Response           string            `json:"response"`
	ResponseTruncated  bool              `json:"response_truncated"`
	FullOutput         *string           `json:"full_output"`
	FullOutputPath     *string           `json:"full_output_path,omitempty"`
	HandoffSummary     string            `json:"handoff_summary"`
	Artifacts          []string          `json:"artifacts"`
	ArtifactsTotal     int               `json:"artifacts_total,omitempty"`
	ArtifactsTruncated bool              `json:"artifacts_truncated,omitempty"`
	Partial            bool              `json:"partial,omitempty"`
	Recoverable        bool              `json:"recoverable,omitempty"`
	Reason             string            `json:"reason,omitempty"`
	Error              *DispatchError    `json:"error,omitempty"`
	Activity           *DispatchActivity `json:"activity"`
	Metadata           *DispatchMetadata `json:"metadata"`
	DurationMS         int64             `json:"duration_ms"`
}

type DispatchError struct {
	Code             string   `json:"code"`
	Message          string   `json:"message"`
	Hint             string   `json:"hint"`
	Example          string   `json:"example"`
	Retryable        bool     `json:"retryable"`
	PartialArtifacts []string `json:"partial_artifacts,omitempty"`
}

type DispatchActivity struct {
	FilesChanged []string `json:"files_changed"`
	FilesRead    []string `json:"files_read"`
	CommandsRun  []string `json:"commands_run"`
	ToolCalls    []string `json:"tool_calls"`
}

type DispatchMetadata struct {
	Engine    string      `json:"engine"`
	Model     string      `json:"model"`
	Effort    string      `json:"effort,omitempty"`
	Profile   string      `json:"profile,omitempty"`
	Skills    []string    `json:"skills,omitempty"`
	Tokens    *TokenUsage `json:"tokens"`
	Turns     int         `json:"turns"`
	CostUSD   float64     `json:"cost_usd"`
	SessionID string      `json:"session_id,omitempty"`
}

type DispatchAnnotations struct {
	Profile string
	Skills  []string
}

type TokenUsage struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	Reasoning  int `json:"reasoning,omitempty"`
	CacheRead  int `json:"cache_read,omitempty"`
	CacheWrite int `json:"cache_write,omitempty"`
}

type DispatchSpec struct {
	DispatchID               string `json:"dispatch_id"`
	Engine                   string `json:"engine"`
	Model                    string `json:"model,omitempty"`
	Effort                   string `json:"effort"`
	Prompt                   string `json:"prompt"`
	SystemPrompt             string `json:"system_prompt,omitempty"`
	Cwd                      string `json:"cwd"`
	ArtifactDir              string `json:"artifact_dir"`
	ContextFile              string `json:"context_file,omitempty"`
	TimeoutSec               int    `json:"timeout_sec,omitempty"`
	GraceSec                 int    `json:"grace_sec,omitempty"`
	ConvergenceCheckpointSec int    `json:"convergence_checkpoint_sec,omitempty"`
	MaxDepth                 int    `json:"max_depth"`
	Depth                    int    `json:"depth"`
	// FullAccess only changes Codex sandbox resolution. Claude and Gemini use
	// EngineOpts["permission-mode"] for their permission/approval flags.
	FullAccess bool           `json:"full_access"`
	EngineOpts map[string]any `json:"engine_opts,omitempty"`
	// OptionSources records where resolved fields/options came from so engine
	// preflight can distinguish explicit user intent from harmless defaults.
	// It is runtime-only and intentionally omitted from JSON persistence.
	OptionSources map[string]string `json:"-"`
}

type dispatchSpecJSON struct {
	DispatchID               string         `json:"dispatch_id"`
	Engine                   string         `json:"engine"`
	Model                    string         `json:"model,omitempty"`
	Effort                   string         `json:"effort"`
	Prompt                   string         `json:"prompt"`
	SystemPrompt             string         `json:"system_prompt,omitempty"`
	Cwd                      string         `json:"cwd"`
	ContextFile              string         `json:"context_file,omitempty"`
	ArtifactDir              string         `json:"artifact_dir"`
	TimeoutSec               int            `json:"timeout_sec,omitempty"`
	GraceSec                 int            `json:"grace_sec,omitempty"`
	ConvergenceCheckpointSec int            `json:"convergence_checkpoint_sec,omitempty"`
	MaxDepth                 int            `json:"max_depth"`
	Depth                    int            `json:"depth"`
	EngineOpts               map[string]any `json:"engine_opts,omitempty"`
	FullAccess               bool           `json:"full_access"`
}

func (s DispatchSpec) MarshalJSON() ([]byte, error) {
	wire := dispatchSpecJSON{
		DispatchID:               s.DispatchID,
		Engine:                   s.Engine,
		Model:                    s.Model,
		Effort:                   s.Effort,
		Prompt:                   s.Prompt,
		SystemPrompt:             s.SystemPrompt,
		Cwd:                      s.Cwd,
		ContextFile:              s.ContextFile,
		ArtifactDir:              s.ArtifactDir,
		TimeoutSec:               s.TimeoutSec,
		GraceSec:                 s.GraceSec,
		ConvergenceCheckpointSec: s.ConvergenceCheckpointSec,
		MaxDepth:                 s.MaxDepth,
		Depth:                    s.Depth,
		EngineOpts:               s.EngineOpts,
		FullAccess:               s.FullAccess,
	}
	return json.Marshal(wire)
}

func (s *DispatchSpec) UnmarshalJSON(data []byte) error {
	var wire dispatchSpecJSON
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}

	*s = DispatchSpec{
		DispatchID:               wire.DispatchID,
		Engine:                   wire.Engine,
		Model:                    wire.Model,
		Effort:                   wire.Effort,
		Prompt:                   wire.Prompt,
		SystemPrompt:             wire.SystemPrompt,
		Cwd:                      wire.Cwd,
		ContextFile:              wire.ContextFile,
		ArtifactDir:              wire.ArtifactDir,
		TimeoutSec:               wire.TimeoutSec,
		GraceSec:                 wire.GraceSec,
		ConvergenceCheckpointSec: wire.ConvergenceCheckpointSec,
		MaxDepth:                 wire.MaxDepth,
		Depth:                    wire.Depth,
		EngineOpts:               wire.EngineOpts,
		FullAccess:               wire.FullAccess,
	}
	return nil
}

type EventKind int

const (
	EventUnknown EventKind = iota
	EventToolStart
	EventToolEnd        // Harness finished a tool call
	EventFileWrite      // Harness wrote a file
	EventFileRead       // Harness read a file
	EventCommandRun     // Harness ran a shell command
	EventProgress       // Free-form progress
	EventResponse       // Final or partial response text
	EventError          // Harness-reported error
	EventSessionStart   // Session initialized (carries session ID)
	EventTurnComplete   // Turn finished (carries token counts)
	EventTurnFailed     // Turn failed
	EventRawPassthrough // Unclassifiable line
)

type HarnessEvent struct {
	Kind          EventKind
	SecondaryKind EventKind
	Timestamp     time.Time
	Tool          string      // Set for ToolStart/ToolEnd
	FilePath      string      // Set for FileWrite/FileRead
	FilePaths     []string    // Set when one harness event reports multiple file writes
	Command       string      // Set for CommandRun
	Text          string      // Set for Progress/Response/Error
	SessionID     string      // Set for SessionStart
	DurationMS    int64       // Set for ToolEnd/TurnComplete
	Tokens        *TokenUsage // Set for TurnComplete
	Turns         int         // Set for Response
	ErrorCode     string      // Set for Error
	ActualModel   string      // Set for Response when adapter resolves the real model (e.g. Gemini auto-routing)
	Raw           []byte      // Always set (original harness line)
}

type HarnessAdapter interface {
	Binary() string
	BuildArgs(spec *DispatchSpec) []string
	EnvVars(spec *DispatchSpec) ([]string, error)
	ParseEvent(line string) (*HarnessEvent, error)
	SupportsResume() bool
	ResumeArgs(spec *DispatchSpec, sessionID string, message string) []string
}

type AdapterPrepareResult struct {
	SessionID string
}

// AdapterPrepareError lets adapters surface public dispatch errors detected
// during Prepare without changing the adapter interface.
type AdapterPrepareError struct {
	Code    string
	Message string
	Hint    string
	Err     error
}

func NewAdapterPrepareError(code, message, hint string) *AdapterPrepareError {
	return &AdapterPrepareError{Code: code, Message: message, Hint: hint}
}

func (e *AdapterPrepareError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	if e.Code != "" {
		return e.Code
	}
	return "adapter prepare failed"
}

func (e *AdapterPrepareError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

type AdapterPreparer interface {
	Prepare(spec *DispatchSpec) (*AdapterPrepareResult, error)
}

type AdapterSessionDiscoverer interface {
	DiscoverSessionID(spec *DispatchSpec) (string, error)
}

// AdapterFailureDiagnosticContext is passed to optional adapters that can
// classify private provider diagnostics after the harness process ends.
// Implementations must return only sanitized public error metadata.
type AdapterFailureDiagnosticContext struct {
	Spec                  *DispatchSpec
	TerminalState         string
	Response              string
	Stderr                string
	ExitCode              int
	ProcessFailed         bool
	EmptyRequiredResponse bool
}

type AdapterFailureDiagnosis struct {
	Code       string
	Message    string
	Suggestion string
}

type AdapterFailureDiagnoser interface {
	DiagnoseFailure(ctx AdapterFailureDiagnosticContext) *AdapterFailureDiagnosis
}

type AdapterStdinMode string

const (
	AdapterStdinWritablePipe AdapterStdinMode = "writable_pipe"
	AdapterStdinEOF          AdapterStdinMode = "eof"
)

type AdapterOutputMode string

const (
	AdapterOutputEventStream AdapterOutputMode = "event_stream"
	AdapterOutputPlainStdout AdapterOutputMode = "plain_stdout"
)

type AdapterSoftTimeoutWrapupMode string

const (
	AdapterSoftTimeoutNoWrapup    AdapterSoftTimeoutWrapupMode = "none"
	AdapterSoftTimeoutInboxResume AdapterSoftTimeoutWrapupMode = "inbox_resume"
)

type AdapterFailureContextMode string

const (
	AdapterFailureContextStderrTail         AdapterFailureContextMode = "stderr_tail"
	AdapterFailureContextPrivateDiagnostics AdapterFailureContextMode = "private_diagnostics"
)

type AdapterEnvironmentMode string

const (
	AdapterEnvironmentInheritParent AdapterEnvironmentMode = "inherit_parent"
	AdapterEnvironmentAllowlist     AdapterEnvironmentMode = "allowlist"
)

type AdapterEnvironmentPolicy struct {
	Mode      AdapterEnvironmentMode
	Allowlist []string
	Unset     []string
}

type AdapterEnvironmentPolicyProvider interface {
	EnvironmentPolicy() AdapterEnvironmentPolicy
}

func ResolveAdapterEnvironmentPolicy(adapter HarnessAdapter) AdapterEnvironmentPolicy {
	policy := AdapterEnvironmentPolicy{Mode: AdapterEnvironmentInheritParent}
	if provider, ok := adapter.(AdapterEnvironmentPolicyProvider); ok {
		policy = provider.EnvironmentPolicy()
	}
	if policy.Mode == "" {
		policy.Mode = AdapterEnvironmentInheritParent
	}
	return policy
}

func RestrictedAdapterEnvironmentPolicy(extraAllowed ...string) AdapterEnvironmentPolicy {
	allowlist := append([]string{"HOME", "PATH", "TMPDIR", "LANG", "LC_*", "XDG_RUNTIME_DIR"}, extraAllowed...)
	return AdapterEnvironmentPolicy{
		Mode:      AdapterEnvironmentAllowlist,
		Allowlist: allowlist,
		Unset:     CommonSecretEnvironmentPatterns(),
	}
}

func CommonSecretEnvironmentPatterns() []string {
	return []string{
		"OPENAI_*",
		"ANTHROPIC_*",
		"GOOGLE_*",
		"GEMINI_*",
		"GITHUB_*",
		"GH_*",
		"TELEGRAM_*",
		"TG_*",
		"SLACK_*",
		"DATABASE_*",
		"DB_*",
		"PG*",
		"MYSQL_*",
	}
}

type AdapterRuntimePolicy struct {
	StdinMode               AdapterStdinMode
	OutputMode              AdapterOutputMode
	RequireNonEmptyResponse bool
	SoftTimeoutWrapupMode   AdapterSoftTimeoutWrapupMode
	FailureContextMode      AdapterFailureContextMode
}

type AdapterRuntimePolicyProvider interface {
	RuntimePolicy() AdapterRuntimePolicy
}

func ResolveAdapterRuntimePolicy(engine string, adapter HarnessAdapter) AdapterRuntimePolicy {
	policy := AdapterRuntimePolicy{}
	if provider, ok := adapter.(AdapterRuntimePolicyProvider); ok {
		policy = provider.RuntimePolicy()
	}
	return policy.WithDefaults(engine, adapter != nil && adapter.SupportsResume())
}

func (p AdapterRuntimePolicy) WithDefaults(engine string, supportsResume bool) AdapterRuntimePolicy {
	if p.StdinMode == "" {
		if engine == "codex" {
			p.StdinMode = AdapterStdinEOF
		} else {
			p.StdinMode = AdapterStdinWritablePipe
		}
	}
	if p.OutputMode == "" {
		p.OutputMode = AdapterOutputEventStream
	}
	if p.SoftTimeoutWrapupMode == "" {
		if supportsResume {
			p.SoftTimeoutWrapupMode = AdapterSoftTimeoutInboxResume
		} else {
			p.SoftTimeoutWrapupMode = AdapterSoftTimeoutNoWrapup
		}
	}
	if p.FailureContextMode == "" {
		p.FailureContextMode = AdapterFailureContextStderrTail
	}
	return p
}

func (p AdapterRuntimePolicy) HasWritableStdin() bool {
	return p.StdinMode == AdapterStdinWritablePipe
}

func (p AdapterRuntimePolicy) UsesPlainStdout() bool {
	return p.OutputMode == AdapterOutputPlainStdout
}

func (p AdapterRuntimePolicy) SupportsSoftTimeoutWrapup() bool {
	return p.SoftTimeoutWrapupMode != AdapterSoftTimeoutNoWrapup
}
