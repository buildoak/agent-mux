package adapter

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/buildoak/agent-mux/internal/types"
)

type agyStreamEvent struct {
	Event          string `json:"event"`
	ConversationID string `json:"conversation_id"`
	Step           *struct {
		ID    string `json:"conversation_id"`
		Index *int   `json:"step_index"`
		Kind  string `json:"step_type"`
		State string `json:"state"`
		Tool  string `json:"tool_name"`
		Info  struct {
			Name   string `json:"name"`
			Params struct {
				Path        string
				CommandLine string
			} `json:"parameters"`
			Error  json.RawMessage `json:"error"`
			Output json.RawMessage `json:"output"`
		} `json:"tool_info"`
	} `json:"step_update"`
	Result *struct {
		ID       string            `json:"conversation_id"`
		Status   string            `json:"status"`
		Response string            `json:"response"`
		Error    string            `json:"error"`
		Reason   string            `json:"finished_reason"`
		Denied   []json.RawMessage `json:"denied_actions"`
		Turns    int               `json:"num_turns"`
		Usage    struct {
			Input     int `json:"input_tokens"`
			Output    int `json:"output_tokens"`
			CacheRead int `json:"cache_read_tokens"`
			Reasoning int `json:"thinking_tokens"`
		} `json:"usage"`
	} `json:"result"`
}

var errAgyStream = errors.New("invalid Antigravity stream event")

func (a *AgyAdapter) parseAgyStream(line string) (*types.HarnessEvent, error) {
	var event agyStreamEvent
	if json.Unmarshal([]byte(line), &event) != nil || event.Event == "" {
		return nil, errAgyStream
	}
	// Raw step output can contain entire documents and provider diagnostics.
	// Only forward the confirmed activity and the terminal public reply.
	a.mu.Lock()
	defer a.mu.Unlock()
	e := &types.HarnessEvent{Timestamp: time.Now()}
	switch event.Event {
	case "init":
		if !agyConversationIDExactPattern.MatchString(event.ConversationID) {
			return nil, errAgyStream
		}
		e.Kind, e.SessionID = types.EventSessionStart, event.ConversationID
		delete(a.pendingWrites, event.ConversationID)
	case "step_update":
		step := event.Step
		if step == nil || !agyConversationIDExactPattern.MatchString(step.ID) {
			return nil, errAgyStream
		}
		if step.Kind != "tool" {
			return nil, nil
		}
		if step.Tool == "" || (step.Info.Name != "" && step.Info.Name != step.Tool) {
			return nil, errAgyStream
		}
		e.Tool, e.SessionID = step.Tool, step.ID
		// Pair attempts by step. Command text stays private until DONE
		// supplies evidence that the command actually ran.
		if step.Index != nil {
			e.ToolCallID = strconv.Itoa(*step.Index)
		}
		switch step.State {
		case "ACTIVE":
			e.Kind = types.EventToolStart
		case "ERROR", "CANCELED":
			e.Kind = types.EventToolEnd
		case "DONE":
			e.Kind = types.EventToolEnd
			if len(step.Info.Error) > 0 && string(step.Info.Error) != "null" {
				break
			}
			params := step.Info.Params
			// 1.5.32 sometimes labels a canceled step DONE, with no
			// output, before reporting the denial in the final result.
			var output string
			_ = json.Unmarshal(step.Info.Output, &output)
			switch step.Tool {
			case "read_file":
				if strings.TrimSpace(params.Path) != "" && output != "" {
					e.Kind, e.SecondaryKind, e.FilePath = types.EventFileRead, types.EventToolEnd, params.Path
				}
			case "write_file":
				// Successful writes also omit output. Hold these paths
				// until a terminal result confirms no soft denials.
				if strings.TrimSpace(params.Path) != "" {
					if a.pendingWrites == nil {
						a.pendingWrites = make(map[string][]string)
					}
					a.pendingWrites[step.ID] = append(a.pendingWrites[step.ID], params.Path)
				}
			case "run_command":
				if strings.TrimSpace(params.CommandLine) != "" && strings.HasPrefix(output, "Command exited with code ") {
					e.Kind, e.SecondaryKind, e.Command = types.EventCommandRun, types.EventToolEnd, params.CommandLine
				}
			}
		default:
			return nil, nil
		}
	case "result":
		r := event.Result
		// A model-selection failure precedes conversation creation.
		if r == nil || (r.ID == "" && r.Status != "ERROR") ||
			(r.ID != "" && !agyConversationIDExactPattern.MatchString(r.ID)) {
			return nil, errAgyStream
		}
		e.SessionID = r.ID
		pending := a.pendingWrites[r.ID]
		delete(a.pendingWrites, r.ID)
		// A soft denial exits 0 and can report SUCCESS. It is not a successful
		// job, even when a provider also returned some text.
		if len(r.Denied) > 0 {
			e.Kind, e.ErrorCode, e.Text = types.EventError, "permission_denied", "Antigravity denied a required tool action."
			break
		}
		if r.Status != "SUCCESS" || r.Error != "" || r.Reason == "error" || r.Reason == "print_timeout" {
			e.Kind, e.ErrorCode, e.Text = types.EventError, "provider_error", "Antigravity reported a failed turn."
			switch {
			case agyRateLimited(r.Error):
				e.ErrorCode, e.Text = "provider_rate_limited", "Antigravity reported a provider rate limit."
			case strings.HasPrefix(r.Error, "invalid model selection"):
				e.ErrorCode, e.Text = "model_not_found", "Antigravity rejected the selected model."
			case r.ID != "" && r.Error == `conversation "`+r.ID+`" not found`:
				e.ErrorCode, e.Text = "resume_session_not_found", "Antigravity could not find the requested conversation."
			}
			break
		}
		u := r.Usage
		if r.Turns < 0 || u.Input < 0 || u.Output < 0 || u.CacheRead < 0 || u.Reasoning < 0 {
			return nil, errAgyStream
		}
		// These values cover the conversation through this response, including
		// earlier turns on resume. The engine replaces the snapshot.
		e.Kind, e.Text, e.Turns = types.EventResponse, r.Response, r.Turns
		e.Tokens = &types.TokenUsage{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, Reasoning: u.Reasoning}
		if len(pending) > 0 && strings.TrimSpace(r.Response) != "" {
			e.SecondaryKind, e.FilePaths = types.EventFileWrite, pending
		}
	default:
		return nil, nil
	}
	return e, nil
}

func agyRateLimited(message string) bool {
	lower := strings.ToLower(message)
	return strings.Contains(lower, "error 429,") ||
		strings.Contains(lower, "status: resource_exhausted") ||
		strings.Contains(lower, agyProviderOverloadedText)
}

// Handle startup failures and the legacy plain-text adapter without copying
// provider stderr into a dispatch result.
func agyStderrDiagnosis(stderr string) *types.AdapterFailureDiagnosis {
	for _, line := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(line, "jetski: no output produced") && strings.Contains(line, "auto-denied") {
			return &types.AdapterFailureDiagnosis{Code: "permission_denied", Message: "Antigravity denied a required tool action."}
		}
		if raw, ok := strings.CutPrefix(line, "AGY_ERROR: "); ok {
			var detail struct {
				Status string `json:"status"`
				Code   int    `json:"error_code"`
			}
			if json.Unmarshal([]byte(raw), &detail) != nil {
				continue
			}
			if detail.Status == "RESOURCE_EXHAUSTED" || detail.Code == 429 {
				return &types.AdapterFailureDiagnosis{Code: "provider_rate_limited"}
			}
			if detail.Code >= 400 {
				return &types.AdapterFailureDiagnosis{Code: "provider_error", Message: "Antigravity reported a provider error."}
			}
		}
	}
	return nil
}
