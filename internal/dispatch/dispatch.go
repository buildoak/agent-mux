package dispatch

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/buildoak/agent-mux/internal/types"
)

func EnsureArtifactDir(dir string) error {
	return os.MkdirAll(dir, 0755)
}

type DispatchMeta struct {
	DispatchID         string   `json:"dispatch_id"`
	SessionID          string   `json:"session_id,omitempty"`
	StartedAt          string   `json:"started_at"`
	Engine             string   `json:"engine"`
	Model              string   `json:"model"`
	PromptHash         string   `json:"prompt_hash"`
	Cwd                string   `json:"cwd"`
	EndedAt            string   `json:"ended_at,omitempty"`
	Status             string   `json:"status,omitempty"`
	Artifacts          []string `json:"artifacts,omitempty"`
	ArtifactsTotal     int      `json:"artifacts_total,omitempty"`
	ArtifactsTruncated bool     `json:"artifacts_truncated,omitempty"`
}

func WriteDispatchRef(artifactDir, dispatchID string) error {
	ref := struct {
		DispatchID string `json:"dispatch_id"`
		StoreDir   string `json:"store_dir"`
	}{
		DispatchID: dispatchID,
		StoreDir:   filepath.Join(DispatchesDir(), dispatchID),
	}
	data, err := json.Marshal(ref)
	if err != nil {
		return fmt.Errorf("marshal dispatch ref: %w", err)
	}
	return os.WriteFile(filepath.Join(artifactDir, "_dispatch_ref.json"), data, 0644)
}

func UpdateDispatchSessionID(artifactDir string, sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	refData, err := os.ReadFile(filepath.Join(artifactDir, "_dispatch_ref.json"))
	if err != nil {
		meta, metaErr := ReadDispatchMeta(artifactDir)
		if metaErr != nil {
			return fmt.Errorf("read dispatch ref: %w", err)
		}
		return UpdatePersistentMetaSessionID(meta.DispatchID, sessionID)
	}
	var ref struct {
		DispatchID string `json:"dispatch_id"`
	}
	if err := json.Unmarshal(refData, &ref); err != nil {
		return fmt.Errorf("parse dispatch ref: %w", err)
	}
	return UpdatePersistentMetaSessionID(ref.DispatchID, sessionID)
}

func ReadDispatchMeta(artifactDir string) (*DispatchMeta, error) {
	refData, err := os.ReadFile(filepath.Join(artifactDir, "_dispatch_ref.json"))
	if err == nil {
		var ref struct {
			DispatchID string `json:"dispatch_id"`
		}
		if err := json.Unmarshal(refData, &ref); err != nil {
			return nil, fmt.Errorf("parse dispatch ref: %w", err)
		}
		pm, pmErr := ReadPersistentMeta(ref.DispatchID)
		if pmErr != nil {
			return nil, pmErr
		}
		dm := &DispatchMeta{
			DispatchID: pm.DispatchID,
			SessionID:  pm.SessionID,
			StartedAt:  pm.StartedAt,
			Engine:     pm.Engine,
			Model:      pm.Model,
			Cwd:        pm.Cwd,
			PromptHash: pm.PromptHash,
		}
		if result, err := ReadPersistentResult(ref.DispatchID); err == nil {
			dm.Status = string(result.Status)
			dm.EndedAt = result.EndedAt
			dm.Artifacts = result.Artifacts
			dm.ArtifactsTotal = result.ArtifactsTotal
			dm.ArtifactsTruncated = result.ArtifactsTruncated
		}
		return dm, nil
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("read dispatch ref: %w", err)
	}

	data, err := os.ReadFile(filepath.Join(artifactDir, "_dispatch_meta.json"))
	if err != nil {
		return nil, fmt.Errorf("read meta: %w", err)
	}
	var meta DispatchMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("unmarshal meta: %w", err)
	}
	return &meta, nil
}

type terminalResponseShape struct {
	Response       string
	HandoffSummary string
}

func ExtractHandoffSummary(response string, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 2000
	}
	for _, header := range []string{"## Summary", "## Handoff"} {
		idx := strings.Index(response, header)
		if idx >= 0 {
			section := response[idx+len(header):]
			nextHeader := strings.Index(section, "\n## ")
			if nextHeader >= 0 {
				section = section[:nextHeader]
			}
			section = strings.TrimSpace(section)
			if utf8.RuneCountInString(section) > maxChars {
				section = truncateAtBoundary(section, maxChars)
			}
			return section
		}
	}
	if utf8.RuneCountInString(response) <= maxChars {
		return response
	}

	return truncateAtBoundary(response, maxChars)
}

func PromptPreamble(spec *types.DispatchSpec) []string {
	if spec == nil {
		return nil
	}
	lines := make([]string, 0, 2)
	if spec.ContextFile != "" {
		lines = append(lines, "Relevant context from the coordinator is at $AGENT_MUX_CONTEXT. Read it before starting.")
	}
	if spec.ArtifactDir != "" {
		lines = append(lines, "$AGENT_MUX_ARTIFACT_DIR is for durable deliverables worth recovering. Use mktemp -d for large scratch data, caches, indexes, mirrors, and downloads unless they are themselves requested deliverables.")
	}
	return lines
}

func WithPromptPreamble(prompt string, spec *types.DispatchSpec) string {
	lines := PromptPreamble(spec)
	if len(lines) == 0 {
		return prompt
	}
	if strings.TrimSpace(prompt) == "" {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines, "\n") + "\n\n" + prompt
}

type ErrorInfo struct {
	Message   string
	Hint      string
	Example   string
	Retryable bool
}

var ErrorCatalog = map[string]ErrorInfo{
	"model_not_found": {
		Message:   "Unknown model for engine.",
		Hint:      "The selected model is not available for the current engine.",
		Example:   "Retry with a supported model. Example: agent-mux -E codex -m gpt-5.4 --cwd /repo \"<prompt>\".",
		Retryable: true,
	},
	"engine_not_found": {
		Message:   "Unknown engine name.",
		Hint:      "agent-mux only supports the built-in engines agy, claude, codex, gemini, and grok.",
		Example:   "Retry with a valid engine. Example: agent-mux -E codex --cwd /repo \"<prompt>\".",
		Retryable: true,
	},
	"binary_not_found": {
		Hint:      "The requested harness binary is not installed or is not on PATH for this shell.",
		Example:   "Install the harness, confirm `agy`, `claude`, `codex`, `gemini`, or `grok` resolves on PATH, then retry the same agent-mux command.",
		Retryable: false,
	},
	"adapter_prepare_failed": {
		Message:   "Adapter preparation failed.",
		Hint:      "The adapter could not prepare required sidecar files, private diagnostics, or predeclared session metadata before launch.",
		Example:   "Inspect artifact directory permissions and adapter private diagnostics, fix the preparation issue, then retry the same dispatch.",
		Retryable: true,
	},
	"provider_auth_failed": {
		Message:   "Provider authentication failed.",
		Hint:      "The provider rejected authentication or no usable local login/API credential was available.",
		Example:   "Refresh the provider login or credential for the selected engine, then retry. Do not paste tokens into prompts.",
		Retryable: false,
	},
	"provider_unavailable": {
		Message:   "Provider unavailable.",
		Hint:      "The provider service or local provider CLI reported a transient availability failure.",
		Example:   "Retry after a short backoff. If it repeats, inspect private provider diagnostics and provider status before retrying.",
		Retryable: true,
	},
	"killed_by_user": {
		Message:   "Process was terminated by an external signal.",
		Hint:      "Process was terminated by an external signal (SIGTERM/SIGKILL). This is not a worker failure — the process was killed by the operator or the OS.",
		Example:   "If you still need the work, rerun the dispatch. Check system logs if the kill was unexpected.",
		Retryable: false,
	},
	"invalid_args": {
		Message:   "Invalid dispatch arguments.",
		Hint:      "The dispatch request is missing required fields or contains invalid flag combinations.",
		Example:   "Provide a valid engine, prompt, and working directory. Example: agent-mux -E codex --cwd /repo \"Fix failing test\".",
		Retryable: true,
	},
	"unsafe_engine_option": {
		Message:   "Unsafe engine option.",
		Hint:      "The selected engine does not support one of the requested cross-engine options safely.",
		Example:   "Remove portable sandbox, permission, debug, trace, memory, or native autonomy options and retry. Example: agent-mux -E grok -m grok-4.5 --cwd /repo \"<prompt>\".",
		Retryable: false,
	},
	"unsafe_config": {
		Message:   "Provider configuration is unsafe for agent-mux.",
		Hint:      "The selected engine has local or project configuration that enables unsupported provider surfaces such as plugins, MCP, hooks, memory, subagents, traces, exports, worktrees, or unsafe permissions.",
		Example:   "Disable unsupported provider config surfaces or use a clean profile, then retry the dispatch.",
		Retryable: false,
	},
	"invalid_input": {
		Message:   "Input validation failed.",
		Hint:      "One of the provided values failed validation, usually a dispatch ID, basename, path fragment, or duration.",
		Example:   "Remove path separators or traversal segments and retry. Example: `--signal 01ABC...`, not `../01ABC`.",
		Retryable: true,
	},
	"config_error": {
		Message:   "Configuration is invalid.",
		Hint:      "agent-mux could not load or validate the referenced profile or control path.",
		Example:   "Fix the profile name, then retry. Example: agent-mux -P=lifter --cwd /repo \"<prompt>\".",
		Retryable: true,
	},
	"parse_error": {
		Message:   "Malformed final harness output.",
		Hint:      "The final harness output was malformed enough that no trustworthy terminal result could be built.",
		Example:   "Retry once. If it repeats, inspect the raw harness output in the artifact directory before retrying.",
		Retryable: false,
	},
	"startup_failed": {
		Message:   "Harness process failed to start.",
		Hint:      "The harness process failed before a working session started. Verify the engine binary is installed and runnable from the same shell before retrying the dispatch.",
		Example:   "Diagnostic first: `gemini --version`. After that succeeds, retry: `agent-mux -E gemini --cwd /repo \"<prompt>\"`.",
		Retryable: true,
	},
	"signal_killed": {
		Message:   "Harness terminated by OS signal.",
		Hint:      "The harness process was terminated by the OS or another external actor, commonly SIGKILL, SIGTERM, or an OOM kill.",
		Example:   "Check exit status, system logs, and memory pressure, then retry once the host is stable.",
		Retryable: true,
	},
	"process_killed": {
		Message:   "Harness process exited unexpectedly.",
		Hint:      "The harness process exited unexpectedly and agent-mux could not classify the kill more precisely.",
		Example:   "Inspect stderr and recent events in the artifact directory, fix the underlying process issue, then retry.",
		Retryable: true,
	},
	"recovery_failed": {
		Message:   "No artifacts found for the given dispatch ID.",
		Hint:      "agent-mux could not find the prior dispatch state needed for this recovery or signal operation.",
		Example:   "Verify the dispatch ID and artifact directory, then retry. Example: agent-mux ps --root /artifacts.",
		Retryable: false,
	},
	"output_parse_error": {
		Message:   "Failed to parse streaming harness output.",
		Hint:      "The streaming harness event output could not be parsed cleanly.",
		Example:   "Retry once. If it repeats, inspect `events.jsonl` or raw harness output in the artifact directory.",
		Retryable: false,
	},
	"harness_empty_output": {
		Message:   "Harness produced no terminal output.",
		Hint:      "The harness exited without a usable final response. This usually means the provider process failed before agent-mux could capture a public worker result.",
		Example:   "Inspect provider diagnostics such as `agy.log`, fix the harness startup or capture issue, then retry once.",
		Retryable: true,
	},
	"missing_final_response": {
		Message:   "Harness exited before a final response event.",
		Hint:      "The provider emitted progress but did not emit the terminal response event agent-mux requires for a successful result.",
		Example:   "Retry once. If it repeats, inspect private provider diagnostics and the raw event stream in the artifact directory.",
		Retryable: true,
	},
	"harness_failed": {
		Message:   "Harness process failed.",
		Hint:      "The provider harness returned a non-zero exit or equivalent failure before agent-mux received a completed worker result.",
		Example:   "Inspect the private provider log and stderr capture, fix the underlying harness error, then retry the same dispatch.",
		Retryable: true,
	},
	"provider_rate_limited": {
		Message:   "Provider rate limit or overload was reported.",
		Hint:      "The provider reported HTTP 429, rate limiting, or overload in private diagnostics. Wait for cooldown, reduce agy concurrency, or switch model/provider before retrying.",
		Example:   "Retry after backoff with lower concurrency. Example: run agy batches sequentially or with max concurrency 1-2, then increase only after canaries succeed.",
		Retryable: true,
	},
	"output_capture_failed": {
		Message:   "Failed to capture harness output.",
		Hint:      "agent-mux could not persist or read the provider output stream, so the final worker response may be incomplete or unavailable.",
		Example:   "Check artifact directory permissions and disk space, then retry after output capture is writable.",
		Retryable: false,
	},
	"artifact_dir_unwritable": {
		Message:   "Artifact directory is not writable.",
		Hint:      "agent-mux could not create or write files in the artifact directory.",
		Example:   "Choose a writable path or fix permissions. Example: agent-mux --artifact-dir /tmp/agent-mux --cwd /repo \"<prompt>\".",
		Retryable: false,
	},
	"interrupted": {
		Message:   "Dispatch interrupted by caller cancellation.",
		Hint:      "The dispatch stopped because the caller context ended or an external cancellation signal arrived.",
		Example:   "Retry the dispatch if the work is still needed, or resume manually from preserved artifacts.",
		Retryable: false,
	},
	"abort_requested": {
		Message:   "Abort requested via steer or control file.",
		Hint:      "A steer or control-file abort explicitly requested that this dispatch stop early.",
		Example:   "If you still want the work, rerun the dispatch with a narrower prompt or without issuing `ax steer abort`.",
		Retryable: false,
	},
	"max_depth_exceeded": {
		Message:   "Max dispatch depth reached.",
		Hint:      "This task tried to spawn more nested dispatches than the configured safety limit allows.",
		Example:   "Complete the work in the current agent, or raise the depth limit only if the nesting is intentional.",
		Retryable: false,
	},
	"cancelled": {
		Message:   "Dispatch cancelled before launch.",
		Hint:      "The run was cancelled at the confirmation step, so no harness work started.",
		Example:   "Rerun with confirmation accepted, or skip the prompt entirely: agent-mux --yes --cwd /repo \"<prompt>\".",
		Retryable: false,
	},
	"prompt_denied": {
		Message:   "Prompt blocked by hooks policy.",
		Hint:      "A hooks policy blocked the prompt before the harness was allowed to start.",
		Example:   "Remove the matched content from the prompt or adjust the hook policy, then retry the same agent-mux command.",
		Retryable: false,
	},
	"event_denied": {
		Message:   "Event blocked by hooks policy.",
		Hint:      "A hooks policy blocked a harness event during execution, so the dispatch was stopped.",
		Example:   "Inspect the matched rule in the hook configuration, adjust the policy or task, then rerun the dispatch.",
		Retryable: false,
	},
	"internal_error": {
		Message:   "agent-mux hit an internal error.",
		Hint:      "agent-mux hit an internal invariant failure while building the result or command response.",
		Example:   "Retry once. If it repeats, capture the full JSON result and artifact directory for debugging.",
		Retryable: false,
	},
	"steer_unsupported": {
		Message:   "Steering unsupported by harness adapter.",
		Hint:      "The selected harness adapter does not support live steering for this dispatch.",
		Example:   "Let the current dispatch finish, then rerun with the updated instruction or choose an adapter with steering support.",
		Retryable: false,
	},
	"resume_unsupported": {
		Message:   "Resume unsupported by harness adapter.",
		Hint:      "The selected harness adapter does not support resuming an existing session, so inbox steering cannot restart it.",
		Example:   "Use an engine or adapter with resume support, or rerun the task without mid-flight coordinator injection.",
		Retryable: false,
	},
	"resume_session_missing": {
		Message:   "No resumable session ID available.",
		Hint:      "A resume was requested before the harness reported a resumable session or thread ID.",
		Example:   "Wait until the run emits a session-start event before steering, then retry the injection.",
		Retryable: false,
	},
	"resume_session_not_found": {
		Message:   "Resumable session was not found by provider.",
		Hint:      "The provider could not find the saved session/thread ID that agent-mux attempted to resume.",
		Example:   "Verify the session still exists in the provider's native store, then rerun the task or recover from public artifacts.",
		Retryable: false,
	},
	"resume_start_failed": {
		Message:   "Failed to start resumed harness process.",
		Hint:      "agent-mux attempted to resume the harness session, but the restart command failed.",
		Example:   "Check the adapter resume arguments and harness installation, then retry from the preserved artifact directory.",
		Retryable: false,
	},
	"max_turns_reached": {
		Message:   "Harness reached its maximum turn limit.",
		Hint:      "The provider stopped because the configured turn limit was exhausted before the task completed.",
		Example:   "Recover the dispatch with a narrower continuation prompt or raise the engine turn limit for this profile after reviewing partial artifacts.",
		Retryable: true,
	},
}

func NewDispatchError(code string, message string, suggestion string) *types.DispatchError {
	info, ok := ErrorCatalog[code]
	if !ok {
		info = ErrorInfo{Retryable: false}
	}

	if message == "" {
		message = info.Message
	}

	hint := info.Hint
	example := info.Example
	if suggestion != "" {
		hint = suggestion
		example = ""
	}
	return &types.DispatchError{
		Code:      code,
		Message:   message,
		Hint:      hint,
		Example:   example,
		Retryable: info.Retryable,
	}
}
func FuzzyMatchModel(input string, validModels []string) string {
	if len(validModels) == 0 {
		return ""
	}

	bestMatch := ""
	bestDist := len(input) + 10

	for _, model := range validModels {
		d := levenshtein(strings.ToLower(input), strings.ToLower(model))
		if d < bestDist {
			bestDist = d
			bestMatch = model
		}
	}
	if bestDist <= 3 {
		return bestMatch
	}
	return ""
}
func levenshtein(a, b string) int {
	la, lb := len(a), len(b)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}

	prev := make([]int, lb+1)
	curr := make([]int, lb+1)

	for j := 0; j <= lb; j++ {
		prev[j] = j
	}

	for i := 1; i <= la; i++ {
		curr[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			curr[j] = min(curr[j-1]+1, min(prev[j]+1, prev[j-1]+cost))
		}
		prev, curr = curr, prev
	}

	return prev[lb]
}
func BuildCompletedResult(spec *types.DispatchSpec, response string, activity *types.DispatchActivity, metadata *types.DispatchMetadata, durationMS int64) *types.DispatchResult {
	result := baseResult(spec, types.StatusCompleted, shapeTerminalResponse(response), activity, metadata, durationMS)

	applyArtifactInventory(result, ScanArtifactInventory(spec.ArtifactDir))
	return result
}
func BuildTimedOutResult(spec *types.DispatchSpec, response, reason string, activity *types.DispatchActivity, metadata *types.DispatchMetadata, durationMS int64) *types.DispatchResult {
	result := baseResult(spec, types.StatusTimedOut, shapeTerminalResponse(response), activity, metadata, durationMS)
	result.Partial = true
	result.Recoverable = true
	result.Reason = reason
	applyArtifactInventory(result, ScanArtifactInventory(spec.ArtifactDir))
	return result
}
func BuildFailedResult(spec *types.DispatchSpec, response string, dispatchErr *types.DispatchError, activity *types.DispatchActivity, metadata *types.DispatchMetadata, durationMS int64) *types.DispatchResult {
	// FM-9: Include accumulated partial response so callers can see what the
	// worker accomplished before failure.
	result := baseResult(spec, types.StatusFailed, shapeTerminalResponse(response), activity, metadata, durationMS)
	if response == "" {
		result.HandoffSummary = dispatchErr.Message
	}
	result.Error = dispatchErr
	applyArtifactInventory(result, ScanArtifactInventory(spec.ArtifactDir))
	if response != "" && dispatchErr != nil && dispatchErr.Retryable {
		result.Partial = true
		result.Recoverable = true
	}
	return result
}

const MaxReportedArtifacts = 100

const (
	artifactShallowSelection = 49
	artifactEdgeSelection    = 25
)

// ArtifactInventory is the bounded public view of a dispatch artifact
// directory. Total counts only files that pass the public artifact filter.
type ArtifactInventory struct {
	Artifacts []string
	Total     int
	Truncated bool
}

type artifactCandidate struct {
	path  string
	rel   string
	depth int
	order int
}

// ScanArtifactInventory recursively inventories public artifacts. Small
// inventories preserve filepath.WalkDir's exact path order. Large inventories
// retain a deterministic mix of shallow paths and lexical head/tail coverage
// so deep cache trees cannot crowd every likely deliverable out of the public
// result.
func ScanArtifactInventory(dir string) ArtifactInventory {
	empty := ArtifactInventory{Artifacts: []string{}}
	if dir == "" {
		return empty
	}

	candidates := make([]artifactCandidate, 0, MaxReportedArtifacts+1)
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if isPrivateArtifactFile(d.Name()) {
			return nil
		}

		rel, relErr := filepath.Rel(dir, path)
		if relErr != nil {
			rel = path
		}
		candidates = append(candidates, artifactCandidate{
			path:  path,
			rel:   rel,
			depth: artifactPathDepth(rel),
			order: len(candidates),
		})
		return nil
	})
	if err != nil || len(candidates) == 0 {
		return empty
	}

	inventory := ArtifactInventory{
		Total:     len(candidates),
		Truncated: len(candidates) > MaxReportedArtifacts,
	}
	if !inventory.Truncated {
		inventory.Artifacts = make([]string, 0, len(candidates))
		for _, candidate := range candidates {
			inventory.Artifacts = append(inventory.Artifacts, candidate.path)
		}
		return inventory
	}

	selected := selectArtifactCandidates(candidates)
	inventory.Artifacts = make([]string, 0, len(selected))
	for _, candidate := range selected {
		inventory.Artifacts = append(inventory.Artifacts, candidate.path)
	}
	return inventory
}

// ScanArtifacts preserves the existing slice-returning API while bounding its
// public result. Call ScanArtifactInventory when total/truncation metadata is
// needed.
func ScanArtifacts(dir string) []string {
	return ScanArtifactInventory(dir).Artifacts
}

func artifactInventoryFromPaths(paths []string) ArtifactInventory {
	candidates := make([]artifactCandidate, 0, len(paths))
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" || isPrivateArtifactFile(filepath.Base(path)) {
			continue
		}
		candidates = append(candidates, artifactCandidate{
			path:  path,
			rel:   path,
			depth: artifactPathDepth(path),
			order: len(candidates),
		})
	}
	inventory := ArtifactInventory{
		Total:     len(candidates),
		Truncated: len(candidates) > MaxReportedArtifacts,
	}
	if !inventory.Truncated {
		inventory.Artifacts = make([]string, 0, len(candidates))
		for _, candidate := range candidates {
			inventory.Artifacts = append(inventory.Artifacts, candidate.path)
		}
		return inventory
	}
	selected := selectArtifactCandidates(candidates)
	inventory.Artifacts = make([]string, 0, len(selected))
	for _, candidate := range selected {
		inventory.Artifacts = append(inventory.Artifacts, candidate.path)
	}
	return inventory
}

func applyArtifactInventory(result *types.DispatchResult, inventory ArtifactInventory) {
	if result == nil {
		return
	}
	result.Artifacts = inventory.Artifacts
	result.ArtifactsTotal = 0
	result.ArtifactsTruncated = false
	if inventory.Truncated {
		result.ArtifactsTotal = inventory.Total
		result.ArtifactsTruncated = true
	}
}

func selectArtifactCandidates(candidates []artifactCandidate) []artifactCandidate {
	selected := make(map[int]struct{}, MaxReportedArtifacts)
	add := func(index int) {
		if index < 0 || index >= len(candidates) || len(selected) >= MaxReportedArtifacts {
			return
		}
		selected[index] = struct{}{}
	}

	// The canonical Grok worker report is a real public deliverable even though
	// its sibling prompt/session/debug files remain private.
	workerReport := -1
	for i := range candidates {
		if !strings.EqualFold(filepath.Base(candidates[i].path), "worker_report.json") {
			continue
		}
		if workerReport < 0 || artifactCandidateLess(candidates[i], candidates[workerReport]) {
			workerReport = i
		}
	}
	add(workerReport)

	shallow := append([]artifactCandidate(nil), candidates...)
	sort.SliceStable(shallow, func(i, j int) bool {
		return artifactCandidateLess(shallow[i], shallow[j])
	})
	addedShallow := 0
	for _, candidate := range shallow {
		if addedShallow >= artifactShallowSelection {
			break
		}
		before := len(selected)
		add(candidate.order)
		if len(selected) > before {
			addedShallow++
		}
	}

	for i := 0; i < len(candidates) && i < artifactEdgeSelection; i++ {
		add(i)
	}
	for i, addedTail := len(candidates)-1, 0; i >= 0 && addedTail < artifactEdgeSelection; i-- {
		before := len(selected)
		add(i)
		if len(selected) > before {
			addedTail++
		}
	}

	// Overlap between shallow and edge selections can leave spare capacity.
	// Fill it in the original deterministic walk order.
	for i := range candidates {
		add(i)
	}

	result := make([]artifactCandidate, 0, len(selected))
	for index := range selected {
		result = append(result, candidates[index])
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].order < result[j].order
	})
	return result
}

func artifactCandidateLess(a, b artifactCandidate) bool {
	if a.depth != b.depth {
		return a.depth < b.depth
	}
	if a.rel != b.rel {
		return a.rel < b.rel
	}
	return a.order < b.order
}

func artifactPathDepth(path string) int {
	cleaned := filepath.Clean(path)
	if cleaned == "." || cleaned == "" {
		return 0
	}
	return strings.Count(cleaned, string(filepath.Separator)) + 1
}

func isPrivateArtifactFile(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return true
	}
	if lower == "worker_report.json" {
		return false
	}

	switch lower {
	case "_dispatch_meta.json",
		"_dispatch_ref.json",
		"events.jsonl",
		"inbox.md",
		"status.json",
		"host.pid",
		"control.json",
		"agy.log",
		"agy.stdout",
		"agy.stderr",
		"agy.stdout.log",
		"agy.stderr.log",
		"stdout",
		"stderr",
		"stdout.log",
		"stderr.log",
		"stdout.txt",
		"stderr.txt",
		"raw_stdout",
		"raw_stderr",
		"raw_stdout.log",
		"raw_stderr.log",
		"raw_stdout.txt",
		"raw_stderr.txt",
		"harness.stdout",
		"harness.stderr",
		"harness.stdout.log",
		"harness.stderr.log",
		"provider.stdout",
		"provider.stderr",
		"provider.stdout.log",
		"provider.stderr.log",
		"grok_prompt.md",
		"grok_prompt.json",
		"grok_session.json",
		"grok.debug.log",
		"grok_private_inspect.json",
		"grok.stderr",
		"grok.stdout",
		"grok-export.md",
		"grok-trace.tar.gz",
		"auth.json",
		"cache.json",
		"config.json",
		"config.toml",
		"user-settings.json",
		"models_cache.json":
		return true
	}

	return strings.HasPrefix(lower, "raw-stdout.") ||
		strings.HasPrefix(lower, "raw-stderr.") ||
		strings.HasPrefix(lower, "provider-internal.") ||
		strings.HasPrefix(lower, "provider_diagnostic.") ||
		strings.HasPrefix(lower, "provider-diagnostic.") ||
		strings.HasPrefix(lower, "harness-debug.") ||
		strings.HasPrefix(lower, "harness-private.") ||
		strings.HasPrefix(lower, "grok_resume_") ||
		(strings.HasPrefix(lower, "grok_private") && strings.HasSuffix(lower, ".json")) ||
		strings.HasPrefix(lower, "grok.") ||
		strings.HasPrefix(lower, "grok-") ||
		strings.HasPrefix(lower, "trace") ||
		strings.HasPrefix(lower, "export") ||
		strings.HasPrefix(lower, "grok-private") ||
		strings.HasPrefix(lower, "provider_diagnostic") ||
		strings.HasPrefix(lower, "harness-private") ||
		strings.Contains(lower, "token") ||
		strings.Contains(lower, "auth") ||
		strings.Contains(lower, "secret") ||
		lower == "session.json" ||
		lower == "session.jsonl" ||
		lower == "updates.jsonl" ||
		lower == "summary.json" ||
		lower == "signals.json"
}

func truncateAtBoundary(s string, maxChars int) string {
	if maxChars <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	truncated := string(runes[:maxChars])
	lastBoundary := strings.LastIndexAny(truncated, ".!?\n")
	if lastBoundary > maxChars/2 {
		return truncated[:lastBoundary+1]
	}
	return truncated
}

func shapeTerminalResponse(response string) terminalResponseShape {
	return terminalResponseShape{
		Response:       response,
		HandoffSummary: ExtractHandoffSummary(response, 2000),
	}
}

func baseResult(spec *types.DispatchSpec, status types.DispatchStatus, shaped terminalResponseShape, activity *types.DispatchActivity, metadata *types.DispatchMetadata, durationMS int64) *types.DispatchResult {
	return &types.DispatchResult{
		SchemaVersion:  1,
		Status:         status,
		DispatchID:     spec.DispatchID,
		Response:       shaped.Response,
		HandoffSummary: shaped.HandoffSummary,
		Activity:       activity,
		Metadata:       metadata,
		DurationMS:     durationMS,
	}
}
