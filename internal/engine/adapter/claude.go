package adapter

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/buildoak/agent-mux/internal/types"
)

type ClaudeAdapter struct {
	mu         sync.Mutex
	toolInputs map[string]claudeToolMeta
}

func (a *ClaudeAdapter) Binary() string {
	return "claude"
}

func (a *ClaudeAdapter) RuntimePolicy() types.AdapterRuntimePolicy {
	// We send one positional prompt. Leaving stdin open delays every -p run.
	return types.AdapterRuntimePolicy{
		StdinMode:               types.AdapterStdinEOF,
		OutputMode:              types.AdapterOutputEventStream,
		RequireNonEmptyResponse: true,
		FailureContextMode:      types.AdapterFailureContextPrivateDiagnostics,
	}
}

func (a *ClaudeAdapter) BuildArgs(spec *types.DispatchSpec) []string {
	return a.printArgs(spec, "", spec.Prompt)
}

func (a *ClaudeAdapter) ResumeArgs(spec *types.DispatchSpec, sessionID, message string) []string {
	return a.printArgs(spec, sessionID, message)
}

func (a *ClaudeAdapter) printArgs(spec *types.DispatchSpec, sessionID, prompt string) []string {
	a.mu.Lock()
	clear(a.toolInputs)
	a.mu.Unlock()
	if spec == nil {
		spec = &types.DispatchSpec{}
	}
	args := []string{"-p", "--output-format", "stream-json", "--verbose"}
	if sessionID != "" {
		// --continue selects the most recent session, even when --resume
		// names another one. Always address the original session alone.
		args = append(args, "--resume", sessionID)
	}

	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	if maxTurns := claudeMaxTurns(spec); maxTurns > 0 {
		args = append(args, "--max-turns", strconv.Itoa(maxTurns))
	}
	if mode, ok := spec.EngineOpts["permission-mode"].(string); ok && mode != "" {
		args = append(args, "--permission-mode", mode)
	}
	if spec.SystemPrompt != "" {
		args = append(args, "--system-prompt", spec.SystemPrompt)
	}
	for _, dir := range addDirs(spec) {
		args = append(args, "--add-dir", dir)
	}

	return append(args, "--", prompt)
}

func (a *ClaudeAdapter) EnvVars(spec *types.DispatchSpec) ([]string, error) {
	return nil, nil
}

type claudeEvent struct {
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	SessionID string          `json:"session_id"`
	Model     string          `json:"model"`
	Message   json.RawMessage `json:"message"`
	Error     json.RawMessage `json:"error"`
}

type claudeResult struct {
	IsError        bool         `json:"is_error"`
	Result         string       `json:"result"`
	TerminalReason string       `json:"terminal_reason"`
	StopReason     string       `json:"stop_reason"`
	APIErrorStatus int          `json:"api_error_status"`
	Usage          *claudeUsage `json:"usage"`
	NumTurns       *int         `json:"num_turns"`
}

type claudeContent struct {
	Type      string          `json:"type"`
	Name      string          `json:"name"`
	ID        string          `json:"id"`
	Input     json.RawMessage `json:"input"`
	Text      string          `json:"text"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
}

type claudeUsage struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CacheReadTokens  int `json:"cache_read_input_tokens"`
	CacheWriteTokens int `json:"cache_creation_input_tokens"`
}

type claudeToolMeta struct {
	Name     string
	FilePath string
}

func (a *ClaudeAdapter) ParseEvent(line string) (*types.HarnessEvent, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil, nil
	}

	var raw claudeEvent
	if err := json.Unmarshal([]byte(line), &raw); err != nil || raw.Type == "" {
		return nil, errors.New("invalid Claude stream event")
	}
	evt := &types.HarnessEvent{
		Kind:      types.EventRawPassthrough,
		Timestamp: time.Now(),
		Raw:       []byte(line),
		SessionID: raw.SessionID,
	}

	switch raw.Type {
	case "system":
		if raw.Subtype == "init" {
			if strings.TrimSpace(raw.SessionID) == "" {
				return nil, errors.New("Claude init missing session ID")
			}
			evt.Kind = types.EventSessionStart
			evt.ActualModel = raw.Model
		}
	case "assistant", "user":
		// An API failure may be echoed as synthetic assistant text before
		// the authoritative result. Keep the provider body out of progress.
		if raw.Type == "assistant" && len(raw.Error) > 0 && string(raw.Error) != "null" {
			return evt, nil
		}
		var msg struct {
			Content json.RawMessage `json:"content"`
		}
		if err := json.Unmarshal(raw.Message, &msg); err != nil {
			return nil, errors.New("invalid Claude message")
		}
		// User text can be echoed by the CLI. Only its tool results count.
		if raw.Type == "user" && len(msg.Content) > 0 && msg.Content[0] == '"' {
			return evt, nil
		}
		var blocks []claudeContent
		if err := json.Unmarshal(msg.Content, &blocks); err != nil {
			return nil, errors.New("invalid Claude content blocks")
		}
		return a.parseMessage(blocks, raw.Type == "assistant", evt), nil
	case "result":
		var result claudeResult
		if err := json.Unmarshal([]byte(line), &result); err != nil {
			return nil, errors.New("invalid Claude terminal result")
		}
		evt.Tokens = claudeUsageToTokens(result.Usage)
		if result.NumTurns != nil {
			evt.Turns = *result.NumTurns
		}
		// The SDK can emit subtype=success with is_error=true for an API
		// rejection. A zero-turn success can also describe a blocked prompt.
		// A paused turn can report "completed" with only a partial answer.
		if raw.Subtype == "success" && !result.IsError && result.APIErrorStatus == 0 &&
			(result.TerminalReason == "" || result.TerminalReason == "completed") &&
			(result.StopReason == "" || result.StopReason == "end_turn" || result.StopReason == "stop_sequence") &&
			(result.NumTurns == nil || *result.NumTurns > 0) {
			evt.Kind = types.EventResponse
			evt.Text = result.Result
		} else {
			evt.Kind = types.EventTurnFailed
			evt.ErrorCode, evt.Text = claudeFailure(raw, result)
		}
	}
	return evt, nil
}

func claudeFailure(raw claudeEvent, result claudeResult) (string, string) {
	switch {
	case result.APIErrorStatus == 429 || result.APIErrorStatus == 529:
		return "provider_rate_limited", "Claude API reported a rate limit or overload."
	case result.APIErrorStatus == 401 || result.APIErrorStatus == 403:
		return "provider_auth_failed", "Claude API refused access."
	case result.APIErrorStatus != 0:
		return "provider_error", fmt.Sprintf("Claude API request failed (HTTP %d).", result.APIErrorStatus)
	case result.TerminalReason == "max_turns" || raw.Subtype == "error_max_turns":
		return "max_turns_reached", "Claude Code reached its turn limit."
	}
	return "result_error", "Claude Code ended without a completed turn."
}

func (a *ClaudeAdapter) SupportsResume() bool {
	return true
}

func (a *ClaudeAdapter) parseMessage(blocks []claudeContent, assistant bool, evt *types.HarnessEvent) *types.HarnessEvent {
	var textParts []string
	var firstToolEvent *types.HarnessEvent

	for _, item := range blocks {
		if !assistant && item.Type != "tool_result" {
			continue
		}
		switch item.Type {
		case "text":
			if item.Text != "" {
				textParts = append(textParts, item.Text)
			}
		case "tool_use":
			ev := *evt
			var inputFields struct {
				FilePath string `json:"file_path"`
				Command  string `json:"command"`
			}
			if len(item.Input) > 0 {
				_ = json.Unmarshal(item.Input, &inputFields)
			}
			a.storeToolInput(item.ID, item.Name, inputFields.FilePath)
			if firstToolEvent != nil {
				continue
			}
			switch item.Name {
			case "Read", "Glob", "Grep":
				ev.Kind = types.EventFileRead
				if item.Name == "Read" {
					ev.SecondaryKind = types.EventToolStart
					ev.Tool = item.Name
				}
				ev.FilePath = inputFields.FilePath
			case "Edit", "Write":
				ev.Kind = types.EventToolStart
				ev.Tool = item.Name
				ev.FilePath = inputFields.FilePath
			case "Bash":
				ev.Kind = types.EventCommandRun
				ev.Tool = item.Name
				ev.Command = inputFields.Command
			default:
				ev.Kind = types.EventToolStart
				ev.Tool = item.Name
			}
			firstToolEvent = &ev
		case "tool_result":
			ev := *evt
			toolName := item.Name
			toolID := item.ToolUseID
			if toolID == "" {
				toolID = item.ID
			}
			meta := a.takeToolInput(toolID)
			if toolName == "" {
				toolName = meta.Name
			}
			switch {
			case (toolName == "Edit" || toolName == "Write") && !item.IsError && meta.FilePath != "":
				if firstToolEvent != nil && firstToolEvent.Kind == types.EventFileWrite {
					firstToolEvent.FilePaths = append(firstToolEvent.FilePaths, meta.FilePath)
					continue
				}
				ev.Kind = types.EventFileWrite
				ev.SecondaryKind = types.EventToolEnd
				ev.Tool = toolName
				ev.FilePath = meta.FilePath
				ev.FilePaths = []string{meta.FilePath}
			default:
				if firstToolEvent != nil {
					continue
				}
				ev.Kind = types.EventToolEnd
				ev.Tool = toolName
			}
			firstToolEvent = &ev
		}
	}

	if firstToolEvent != nil {
		return firstToolEvent
	}
	if len(textParts) > 0 {
		evt.Kind = types.EventProgress
		evt.Text = strings.Join(textParts, "")
		return evt
	}
	evt.Kind = types.EventRawPassthrough
	return evt
}

func (a *ClaudeAdapter) storeToolInput(id string, name string, filePath string) {
	if id == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.toolInputs == nil {
		a.toolInputs = make(map[string]claudeToolMeta)
	}
	a.toolInputs[id] = claudeToolMeta{Name: name, FilePath: filePath}
}

func (a *ClaudeAdapter) takeToolInput(id string) claudeToolMeta {
	if id == "" {
		return claudeToolMeta{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.toolInputs == nil {
		return claudeToolMeta{}
	}
	meta := a.toolInputs[id]
	delete(a.toolInputs, id)
	return meta
}

func claudeMaxTurns(spec *types.DispatchSpec) int {
	if spec == nil || spec.EngineOpts == nil {
		return 0
	}
	switch v := spec.EngineOpts["max-turns"].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}

func claudeUsageToTokens(usage *claudeUsage) *types.TokenUsage {
	if usage == nil {
		return nil
	}
	return &types.TokenUsage{
		Input:      usage.InputTokens,
		Output:     usage.OutputTokens,
		CacheRead:  usage.CacheReadTokens,
		CacheWrite: usage.CacheWriteTokens,
	}
}
