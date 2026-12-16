package adapter

import (
	"encoding/json"
	"os/exec"
	"strings"
	"time"

	"github.com/buildoak/agent-mux/internal/types"
)

type CodexAdapter struct {
	BinaryPath string
	// Codex 0.178 changed turn.completed.usage from cumulative to per-turn.
	TurnUsageDeltas bool
}

var validCodexSandboxValues = map[string]bool{
	"danger-full-access": true,
	"workspace-write":    true,
	"read-only":          true,
}

// ValidateCodexSandbox checks that the sandbox value in EngineOpts is one of the
// values accepted by the Codex CLI. Call before BuildArgs to catch invalid values
// early with a structured error instead of a silent Codex crash.
func ValidateCodexSandbox(spec *types.DispatchSpec) (string, bool) {
	for _, key := range []string{"permission-mode", "sandbox"} {
		if value, ok := spec.EngineOpts[key]; ok {
			if _, ok := value.(string); !ok {
				return key + " must be a string", false
			}
		}
	}
	sandbox, _ := CodexSandbox(spec)
	if validCodexSandboxValues[sandbox] {
		return "", true
	}
	return sandbox, false
}

// CodexSandbox resolves the exact sandbox mode and whether the CLI's
// full-access switch will be emitted. Share this calculation with preview.
func CodexSandbox(spec *types.DispatchSpec) (sandbox string, bypass bool) {
	// The legacy permission-mode override is passed to -s too.
	if mode, _ := spec.EngineOpts["permission-mode"].(string); mode != "" {
		return mode, false
	}
	sandbox, _ = spec.EngineOpts["sandbox"].(string)
	if sandbox == "" {
		sandbox = "danger-full-access"
	}
	return sandbox, spec.FullAccess && sandbox == "danger-full-access"
}

// CodexLeaf disables Codex's native collaboration tools only. An independent
// process started by a shell tool is outside the Codex agent tree.
func CodexLeaf(spec *types.DispatchSpec) bool {
	if spec == nil {
		return false
	}
	leaf, _ := spec.EngineOpts["codex-leaf"].(bool)
	return leaf
}

func appendCodexSettings(args []string, spec *types.DispatchSpec) []string {
	if spec == nil {
		return args
	}
	if effort := strings.TrimSpace(spec.Effort); effort != "" {
		args = append(args, "-c", "model_reasoning_effort="+effort)
	}
	if CodexLeaf(spec) {
		args = append(args, "-c", "agents.enabled=false")
	}
	return args
}

type CodexSoftSteerEnvelope struct {
	Action  string `json:"action"`
	Message string `json:"message"`
}

func (a *CodexAdapter) Binary() string {
	if a != nil && strings.TrimSpace(a.BinaryPath) != "" {
		return strings.TrimSpace(a.BinaryPath)
	}
	if path, err := exec.LookPath("codex"); err == nil && strings.TrimSpace(path) != "" {
		return path
	}
	return "codex"
}

// InitialInput builds the one-shot input to "codex exec ... -". Sending
// the prompt through a finite reader avoids argv size limits. The subprocess
// sees EOF after this value, so inbox steering still uses exec resume.
func (a *CodexAdapter) InitialInput(spec *types.DispatchSpec) string {
	if spec.SystemPrompt != "" {
		return spec.SystemPrompt + "\n\n" + spec.Prompt
	}
	return spec.Prompt
}

func (a *CodexAdapter) BuildArgs(spec *types.DispatchSpec) []string {
	args := []string{"exec", "--json"}

	if spec.Model != "" {
		args = append(args, "-m", spec.Model)
	}
	if sandbox, bypass := CodexSandbox(spec); bypass {
		args = append(args, "--dangerously-bypass-approvals-and-sandbox")
	} else {
		args = append(args, "-s", sandbox)
	}
	if spec.Cwd != "" {
		args = append(args, "-C", spec.Cwd)
	}
	args = appendCodexSettings(args, spec)

	for _, dir := range addDirs(spec) {
		args = append(args, "--add-dir", dir)
	}
	return append(args, "-")
}

func (a *CodexAdapter) EnvVars(spec *types.DispatchSpec) ([]string, error) {
	return nil, nil
}

type codexEvent struct {
	Type         string            `json:"type"`
	ThreadID     string            `json:"thread_id,omitempty"`
	ItemID       string            `json:"item_id,omitempty"`
	ItemType     string            `json:"item_type,omitempty"`
	Tool         string            `json:"tool,omitempty"`
	Phase        string            `json:"phase,omitempty"`
	Command      string            `json:"command,omitempty"`
	Content      string            `json:"content,omitempty"`
	ContentDelta string            `json:"content_delta,omitempty"`
	FilePath     string            `json:"file_path,omitempty"`
	Changes      []codexFileChange `json:"changes,omitempty"`
	ChangeType   string            `json:"change_type,omitempty"`
	ExitCode     int               `json:"exit_code,omitempty"`
	DurationMS   int64             `json:"duration_ms,omitempty"`
	Usage        *codexUsage       `json:"usage,omitempty"`
	Error        *codexError       `json:"error,omitempty"`
	Code         string            `json:"code,omitempty"`
	Message      string            `json:"message,omitempty"`
	Model        string            `json:"model,omitempty"`
	Item         *codexItem        `json:"item,omitempty"`
}

type codexItem struct {
	ID       string            `json:"id"`
	Type     string            `json:"type"`
	Tool     string            `json:"tool"`
	Phase    string            `json:"phase"`
	Status   string            `json:"status"`
	Text     string            `json:"text"`
	Command  string            `json:"command"`
	FilePath string            `json:"file_path"`
	Changes  []codexFileChange `json:"changes,omitempty"`
}

type codexFileChange struct {
	Path string `json:"path"`
	Kind string `json:"kind,omitempty"`
}

type codexUsage struct {
	InputTokens           int `json:"input_tokens"`
	CachedInputTokens     int `json:"cached_input_tokens,omitempty"`
	CacheWriteInputTokens int `json:"cache_write_input_tokens,omitempty"`
	OutputTokens          int `json:"output_tokens"`
	ReasoningTokens       int `json:"reasoning_tokens,omitempty"`
	ReasoningOutputTokens int `json:"reasoning_output_tokens,omitempty"`
}

type codexError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func EncodeSoftSteerEnvelope(action, message string) ([]byte, error) {
	payload := CodexSoftSteerEnvelope{
		Action:  strings.TrimSpace(action),
		Message: message,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func DecodeSoftSteerEnvelope(line []byte) (CodexSoftSteerEnvelope, error) {
	var env CodexSoftSteerEnvelope
	if err := json.Unmarshal(line, &env); err != nil {
		return CodexSoftSteerEnvelope{}, err
	}
	env.Action = strings.TrimSpace(env.Action)
	return env, nil
}

func FormatSoftSteerInput(action, message string) []byte {
	switch strings.TrimSpace(action) {
	case "redirect":
		return []byte("IMPORTANT: The coordinator has redirected your task. Stop your current approach and follow these new instructions instead:\n" + message + "\n")
	case "nudge":
		return []byte("Note from coordinator: " + message + "\n")
	default:
		return []byte(message + "\n")
	}
}

func (a *CodexAdapter) ParseEvent(line string) (*types.HarnessEvent, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil, nil
	}

	var raw codexEvent
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return &types.HarnessEvent{
			Kind:      types.EventRawPassthrough,
			Timestamp: time.Now(),
			Raw:       []byte(line),
		}, nil
	}

	evt := &types.HarnessEvent{
		Timestamp: time.Now(),
		Raw:       []byte(line),
	}
	if raw.ItemType == "" && raw.Item != nil {
		raw.ItemType = raw.Item.Type
	}
	if raw.ItemType == "agent_message" {
		evt.Phase = raw.Phase
		if raw.Item != nil && raw.Item.Phase != "" {
			evt.Phase = raw.Item.Phase
		}
	}

	switch raw.Type {
	case "thread.started":
		if strings.TrimSpace(raw.ThreadID) == "" {
			return nil, nil
		}
		evt.Kind = types.EventSessionStart
		evt.SessionID = raw.ThreadID
	case "turn.started":
		evt.Kind = types.EventTurnStart
	case "item.started":
		return parseItemStarted(&raw, evt), nil
	case "item.updated":
		if raw.ItemType != "agent_message" {
			return nil, nil
		}
		text := raw.ContentDelta
		if text == "" && raw.Item != nil {
			text = raw.Item.Text
		}
		if text == "" {
			if evt.Phase != "" {
				evt.Kind = types.EventRawPassthrough
				return evt, nil
			}
			return nil, nil
		}
		evt.Kind = types.EventProgress
		evt.Text = text
	case "item.completed":
		return parseItemCompleted(&raw, evt), nil
	case "turn.completed":
		evt.Kind = types.EventTurnComplete
		evt.DurationMS = raw.DurationMS
		evt.Tokens = usageToTokens(raw.Usage)
	case "turn.failed":
		evt.Kind = types.EventTurnFailed
		if raw.Error != nil {
			evt.ErrorCode = raw.Error.Code
			evt.Text = raw.Error.Message
		}
		if evt.ErrorCode == "" {
			evt.ErrorCode = "harness_failed"
		}
	case "error":
		evt.Kind = types.EventError
		evt.ErrorCode = raw.Code
		if evt.ErrorCode == "" {
			evt.ErrorCode = "harness_failed"
		}
		evt.Text = raw.Message
	default:
		evt.Kind = types.EventRawPassthrough
	}

	return evt, nil
}

func codexTool(raw *codexEvent, evt *types.HarnessEvent, itemType string) {
	evt.Tool = itemType
	evt.ToolCallID = raw.ItemID
	if itemType == "tool_call" && raw.Tool != "" {
		evt.Tool = raw.Tool
	}
	if raw.Item != nil {
		if raw.Item.ID != "" {
			evt.ToolCallID = raw.Item.ID
		}
		if itemType == "tool_call" && raw.Item.Tool != "" {
			evt.Tool = raw.Item.Tool
		}
	}
}

func parseItemStarted(raw *codexEvent, evt *types.HarnessEvent) *types.HarnessEvent {
	itemType := raw.ItemType
	command := raw.Command
	if raw.Item != nil && command == "" {
		command = raw.Item.Command
	}

	switch itemType {
	case "command_execution":
		if raw.Item != nil && raw.Item.Status == "declined" {
			return nil
		}
		evt.Kind = types.EventCommandRun
		evt.SecondaryKind = types.EventToolStart
		codexTool(raw, evt, itemType)
		evt.Command = command
	case "file_change":
		evt.Kind = types.EventToolStart
		evt.Tool = "file_change"
	case "tool_call", "web_search", "mcp_tool_call", "collab_tool_call":
		evt.Kind = types.EventToolStart
		codexTool(raw, evt, itemType)
	case "agent_message":
		if evt.Phase == "" {
			return nil
		}
		// A message can establish a phased turn before it supplies text.
		evt.Kind = types.EventRawPassthrough
	case "reasoning", "error", "todo_list", "hook_prompt", "function_call_output", "sub_agent_activity":
		return nil
	default:
		evt.Kind = types.EventToolStart
		evt.Tool = itemType
	}
	return evt
}

func anySliceToStrings(value any) []string {
	switch v := value.(type) {
	case []string:
		return append([]string(nil), v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func parseItemCompleted(raw *codexEvent, evt *types.HarnessEvent) *types.HarnessEvent {
	itemType := raw.ItemType
	text := raw.Content
	command := raw.Command
	filePath := raw.FilePath
	changes := raw.Changes
	if raw.Item != nil {
		if text == "" {
			text = raw.Item.Text
		}
		if command == "" {
			command = raw.Item.Command
		}
		if filePath == "" {
			filePath = raw.Item.FilePath
		}
		if len(changes) == 0 {
			changes = raw.Item.Changes
		}
	}

	switch itemType {
	case "agent_message":
		evt.Kind = types.EventResponse
		// Older models omit phase. Only an explicitly final phase or the
		// legacy unphased form can supply the dispatch response.
		if evt.Phase != "" && evt.Phase != "final_answer" {
			evt.Kind = types.EventProgress
		}
		evt.Text = text
	case "command_execution":
		if raw.Item != nil && raw.Item.Status == "declined" {
			return nil
		}
		evt.Kind = types.EventToolEnd
		codexTool(raw, evt, itemType)
		evt.Command = command
		evt.DurationMS = raw.DurationMS
	case "tool_call", "web_search", "mcp_tool_call", "collab_tool_call":
		evt.Kind = types.EventToolEnd
		codexTool(raw, evt, itemType)
		evt.DurationMS = raw.DurationMS
	case "file_change":
		if raw.Item != nil && raw.Item.Status != "" && raw.Item.Status != "completed" {
			evt.Kind = types.EventToolEnd
			evt.Tool = "file_change"
			return evt
		}
		evt.Kind = types.EventFileWrite
		evt.FilePaths = codexChangedPaths(changes)
		if filePath != "" {
			evt.FilePath = filePath
		} else if len(evt.FilePaths) > 0 {
			evt.FilePath = evt.FilePaths[0]
		}
		evt.DurationMS = raw.DurationMS
	case "reasoning":
		evt.Kind = types.EventProgress
		evt.Text = text
	case "error", "todo_list", "function_call_output", "hook_prompt", "sub_agent_activity":
		// These are notifications. Even an error item (including a warning)
		// differs from the stream-level error and turn.failed events.
		evt.Kind = types.EventRawPassthrough
	default:
		evt.Kind = types.EventToolEnd
		evt.Tool = itemType
		evt.DurationMS = raw.DurationMS
	}
	return evt
}
func (a *CodexAdapter) SupportsResume() bool {
	return true
}

func (a *CodexAdapter) ResumeArgs(spec *types.DispatchSpec, sessionID string, _ string) []string {
	args := []string{"exec", "resume"}
	if spec != nil && spec.Model != "" {
		args = append(args, "-m", spec.Model)
	}
	args = appendCodexSettings(args, spec)
	// exec resume has no -s flag. Restate a restricted policy so an
	// account's default cannot silently replace the original selection.
	if spec != nil {
		if mode, _ := CodexSandbox(spec); mode == "read-only" || mode == "workspace-write" {
			args = append(args, "-c", "sandbox_mode="+mode)
		}
	}
	args = append(args, "--json", sessionID, "-")
	return args
}

func addDirs(spec *types.DispatchSpec) []string {
	out := make([]string, 0)
	if opts, ok := spec.EngineOpts["add-dir"]; ok {
		out = append(out, anySliceToStrings(opts)...)
	}
	return out
}

func usageToTokens(usage *codexUsage) *types.TokenUsage {
	if usage == nil {
		return nil
	}
	reasoning := usage.ReasoningOutputTokens
	if reasoning == 0 {
		reasoning = usage.ReasoningTokens
	}
	return &types.TokenUsage{
		Input:      usage.InputTokens,
		Output:     usage.OutputTokens,
		Reasoning:  reasoning,
		CacheRead:  usage.CachedInputTokens,
		CacheWrite: usage.CacheWriteInputTokens,
	}
}

// AccumulateUsage accepts both historical thread totals and current per-turn
// counts. Multi-turn goal runs can emit multiple turn.completed events.
func (a *CodexAdapter) AccumulateUsage(previous, turn *types.TokenUsage) *types.TokenUsage {
	if turn == nil {
		return previous
	}
	if !a.TurnUsageDeltas || previous == nil {
		return turn
	}
	return &types.TokenUsage{
		Input:      previous.Input + turn.Input,
		Output:     previous.Output + turn.Output,
		Reasoning:  previous.Reasoning + turn.Reasoning,
		CacheRead:  previous.CacheRead + turn.CacheRead,
		CacheWrite: previous.CacheWrite + turn.CacheWrite,
	}
}

func codexChangedPaths(changes []codexFileChange) []string {
	paths := make([]string, 0, len(changes))
	seen := make(map[string]struct{}, len(changes))
	for _, change := range changes {
		path := strings.TrimSpace(change.Path)
		if path == "" {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		paths = append(paths, path)
	}
	return paths
}
