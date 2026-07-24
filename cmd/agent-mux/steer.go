package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/buildoak/agent-mux/internal/config"
	"github.com/buildoak/agent-mux/internal/dispatch"
	"github.com/buildoak/agent-mux/internal/engine/adapter"
	"github.com/buildoak/agent-mux/internal/sanitize"
	"github.com/buildoak/agent-mux/internal/steer"
	"github.com/buildoak/agent-mux/internal/types"
)

const defaultNudgeMessage = "Please wrap up your current work and provide a final summary."

type terminalDispatchState struct {
	Status     string
	DispatchID string
	Profile    string
	Cwd        string
}

func runSteerCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		return emitSteerError(stdout, 2, "invalid_args",
			"steer requires: <dispatch_id> <action> [message/value]",
			"Actions: abort, nudge, redirect")
	}

	ref := strings.TrimSpace(args[0])
	action := strings.TrimSpace(args[1])

	// Detect reversed argument order: "steer status <id>" → swap to canonical form.
	if isSteerAction(ref) && !isSteerAction(action) {
		ref, action = action, ref
	}

	rest := args[2:]

	resolved, err := resolveDispatchReference(ref)
	if err != nil {
		if validateErr := sanitize.ValidateDispatchID(ref); validateErr != nil {
			return emitSteerError(stdout, 1, "invalid_input",
				fmt.Sprintf("invalid dispatch_id %q: %v", ref, validateErr), "")
		}
		return emitSteerError(stdout, 1, "not_found", err.Error(),
			"Use `agent-mux list` to find a valid dispatch ID.")
	}

	if err := sanitize.ValidateDispatchID(ref); err != nil {
		return emitSteerError(stdout, 1, "invalid_input",
			fmt.Sprintf("invalid dispatch_id %q: %v", ref, err), "")
	}

	if !isSteerAction(action) {
		return emitSteerError(stdout, 2, "invalid_args",
			fmt.Sprintf("unknown steer action %q", action),
			"Actions: abort, nudge, redirect")
	}
	if terminal := freshTerminalDispatchState(resolved); terminal != nil {
		return emitTerminalSteerError(stdout, resolved, terminal, action)
	}

	switch action {
	case "abort":
		return steerAbort(resolved, stdout)
	case "nudge":
		return steerNudge(resolved, rest, stdout)
	case "redirect":
		return steerRedirect(resolved, rest, stdout)
	}
	return emitSteerError(stdout, 2, "invalid_args",
		fmt.Sprintf("unknown steer action %q", action),
		"Actions: abort, nudge, redirect")
}

func steerAbort(resolved *dispatchRefResolution, stdout io.Writer) int {
	if terminal := freshTerminalDispatchState(resolved); terminal != nil {
		return emitTerminalSteerError(stdout, resolved, terminal, "abort")
	}
	return steerAbortAfterInitialCheckWithHook(resolved, stdout, nil, signalHostProcess)
}

func steerAbortAfterInitialCheckWithHook(resolved *dispatchRefResolution, stdout io.Writer, beforeLockedAction func(), signalHost func(int) error) int {
	dispatchID := resolved.DispatchID
	artifactDir := resolved.ArtifactDir

	if beforeLockedAction != nil {
		beforeLockedAction()
	}

	var (
		terminal  *terminalDispatchState
		mechanism string
		pid       int
	)
	err := dispatch.WithDispatchLifecycleLock(dispatchID, func() error {
		terminal = freshTerminalDispatchState(resolved)
		if terminal != nil {
			return nil
		}

		// Async SIGTERM and foreground control fallback share the lifecycle
		// critical section with terminal persistence/finalization.
		hostPID, pidErr := dispatch.ReadHostPID(artifactDir)
		if pidErr == nil && dispatch.IsProcessAlive(hostPID) && signalHost != nil {
			if err := signalHost(hostPID); err == nil {
				pid = hostPID
				mechanism = "sigterm"
				return nil
			}
		}

		cf := ControlFile{
			Abort:     true,
			UpdatedAt: time.Now().UTC(),
		}
		if err := writeControlFile(artifactDir, &cf); err != nil {
			return err
		}
		mechanism = "control_file"
		return nil
	})
	if terminal != nil {
		return emitTerminalSteerError(stdout, resolved, terminal, "abort")
	}
	if err != nil {
		return emitSteerError(stdout, 1, "write_failed",
			fmt.Sprintf("deliver abort: %v", err), "")
	}

	payload := map[string]any{
		"action":      "abort",
		"dispatch_id": dispatchID,
		"mechanism":   mechanism,
		"delivered":   true,
	}
	if mechanism == "sigterm" {
		payload["pid"] = pid
	}
	writeCompactJSON(stdout, payload)
	return 0
}

func signalHostProcess(pid int) error {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return proc.Signal(syscall.SIGTERM)
}

func steerNudge(resolved *dispatchRefResolution, rest []string, stdout io.Writer) int {
	message := defaultNudgeMessage
	if len(rest) > 0 {
		message = strings.Join(rest, " ")
	}
	return deliverSteer(resolved, "nudge", message, stdout)
}

func steerRedirect(resolved *dispatchRefResolution, rest []string, stdout io.Writer) int {
	if len(rest) == 0 {
		return emitSteerError(stdout, 2, "invalid_args",
			"redirect requires instructions",
			"Usage: ax steer <id> redirect \"focus on the tests, skip the refactor\"")
	}

	message := strings.Join(rest, " ")
	return deliverSteer(resolved, "redirect", message, stdout)
}

// --- control file types and I/O ---

// ControlFile is the steering control structure written to control.json
// in the artifact directory. Read by the watchdog on each tick.
type ControlFile struct {
	Abort     bool      `json:"abort,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

const controlFileName = "control.json"

func writeControlFile(artifactDir string, cf *ControlFile) error {
	data, err := json.Marshal(cf)
	if err != nil {
		return fmt.Errorf("marshal control file: %w", err)
	}

	path := filepath.Join(artifactDir, controlFileName)
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return fmt.Errorf("write control temp: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename control temp: %w", err)
	}
	return nil
}

// ReadControlFile reads control.json from the artifact directory.
// Returns nil if the file doesn't exist or is unreadable (cheap on miss).
func ReadControlFile(artifactDir string) *ControlFile {
	data, err := os.ReadFile(filepath.Join(artifactDir, controlFileName))
	if err != nil {
		return nil
	}
	var cf ControlFile
	if err := json.Unmarshal(data, &cf); err != nil {
		return nil
	}
	return &cf
}

func emitSteerError(stdout io.Writer, exitCode int, code, message, suggestion string) int {
	writeCompactJSON(stdout, map[string]any{
		"kind":  "error",
		"error": dispatch.NewDispatchError(code, message, suggestion),
	})
	return exitCode
}

func emitTerminalSteerError(stdout io.Writer, resolved *dispatchRefResolution, terminal *terminalDispatchState, action string) int {
	writeCompactJSON(stdout, map[string]any{
		"kind":            "error",
		"action":          action,
		"dispatch_id":     terminalDispatchID(resolved, terminal),
		"dispatch_status": terminal.Status,
		"error":           newTerminalDispatchError(resolved, terminal, action),
	})
	return 1
}

func newTerminalDispatchError(resolved *dispatchRefResolution, terminal *terminalDispatchState, action string) *types.DispatchError {
	dispatchID := terminalDispatchID(resolved, terminal)
	status := ""
	if terminal != nil {
		status = strings.TrimSpace(terminal.Status)
	}
	message := fmt.Sprintf("Dispatch %q is already terminal with status %q; %s cannot affect it.", dispatchID, status, action)

	hint := "The dispatch is already terminal. Inspect its stored result before deciding whether to rerun."
	example := fmt.Sprintf("agent-mux inspect %s --json", commandArgument(dispatchID, "<dispatch_id>"))
	switch status {
	case string(types.StatusTimedOut):
		hint = "Recover the timed-out work in a new dispatch; terminal dispatches cannot be steered."
		example = terminalRecoveryCommand(resolved, terminal)
	case string(types.StatusCompleted):
		hint = "The dispatch already completed. Read its result, then launch a new dispatch if additional work is needed."
		example = fmt.Sprintf("agent-mux result %s --json", commandArgument(dispatchID, "<dispatch_id>"))
	case string(types.StatusFailed):
		hint = "The dispatch already failed. Inspect the stored error, fix the cause, then rerun; recover only when preserved edits or artifacts should be continued."
		example = fmt.Sprintf("agent-mux inspect %s --json", commandArgument(dispatchID, "<dispatch_id>"))
	case "orphaned":
		hint = "The dispatch host is gone. Inspect preserved state, then recover useful edits or launch a fresh dispatch."
	}

	return &types.DispatchError{
		Code:      "dispatch_terminal",
		Message:   message,
		Hint:      hint,
		Example:   example,
		Retryable: false,
	}
}

func terminalRecoveryCommand(resolved *dispatchRefResolution, terminal *terminalDispatchState) string {
	dispatchID := terminalDispatchID(resolved, terminal)
	profile := ""
	cwd := ""
	if terminal != nil {
		profile = terminal.Profile
		cwd = terminal.Cwd
	}
	return fmt.Sprintf(
		`agent-mux -P=%s --recover=%s --cwd %s "Continue from the existing edits..."`,
		commandArgument(profile, "<profile>"),
		commandArgument(dispatchID, "<dispatch_id>"),
		commandArgument(cwd, "<cwd>"),
	)
}

func terminalDispatchID(resolved *dispatchRefResolution, terminal *terminalDispatchState) string {
	if terminal != nil && strings.TrimSpace(terminal.DispatchID) != "" {
		return strings.TrimSpace(terminal.DispatchID)
	}
	if resolved != nil && strings.TrimSpace(resolved.DispatchID) != "" {
		return strings.TrimSpace(resolved.DispatchID)
	}
	return "<dispatch_id>"
}

func commandArgument(value, placeholder string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return placeholder
	}
	if strings.IndexFunc(value, func(r rune) bool {
		switch {
		case r >= 'a' && r <= 'z':
			return false
		case r >= 'A' && r <= 'Z':
			return false
		case r >= '0' && r <= '9':
			return false
		case strings.ContainsRune("/._-:=@+", r):
			return false
		default:
			return true
		}
	}) == -1 {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func freshTerminalDispatchState(resolved *dispatchRefResolution) *terminalDispatchState {
	if resolved == nil {
		return nil
	}

	state := terminalDispatchState{
		DispatchID: strings.TrimSpace(resolved.DispatchID),
	}
	if resolved.Record != nil {
		state.DispatchID = firstNonEmptyString(strings.TrimSpace(resolved.Record.ID), state.DispatchID)
		state.Profile = strings.TrimSpace(resolved.Record.Profile)
		state.Cwd = strings.TrimSpace(resolved.Record.Cwd)
	}

	// result.json is the durable completion signal and is written before the
	// terminal status.json update. Consult it first to catch that transition.
	if state.DispatchID != "" {
		if result, err := dispatch.ReadPersistentResult(state.DispatchID); err == nil && result != nil {
			metadataProfile := ""
			if result.Metadata != nil {
				metadataProfile = strings.TrimSpace(result.Metadata.Profile)
			}
			state.DispatchID = firstNonEmptyString(strings.TrimSpace(result.DispatchID), state.DispatchID)
			state.Profile = firstNonEmptyString(strings.TrimSpace(result.Profile), metadataProfile, state.Profile)
			state.Cwd = firstNonEmptyString(strings.TrimSpace(result.Cwd), state.Cwd)
			if status := strings.TrimSpace(string(result.Status)); isTerminalSteerStatus(status) {
				state.Status = status
				return &state
			}
		}
		if finalizing, err := dispatch.ReadDispatchFinalizing(state.DispatchID); err == nil && finalizing != nil {
			state.Status = strings.TrimSpace(finalizing.Status)
			if state.Status == "" {
				state.Status = "finalizing"
			}
			return &state
		}
	}

	if resolved.Record != nil {
		if status := strings.TrimSpace(resolved.Record.Status); isTerminalSteerStatus(status) {
			state.Status = status
			return &state
		}
	}

	// Missing or unreadable live files are not evidence of terminality. This
	// preserves foreground/startup steering where status.json may not exist yet.
	if strings.TrimSpace(resolved.ArtifactDir) != "" {
		if live, err := dispatch.ReadStatusJSON(resolved.ArtifactDir); err == nil && live != nil {
			status := strings.TrimSpace(live.State)
			if isTerminalSteerStatus(status) {
				state.Status = status
				return &state
			}
			// A running status paired with a positively identified dead host is
			// the durable orphan signal used by `agent-mux status`. Missing or
			// unreadable host.pid remains inconclusive so foreground/startup
			// steering continues to work.
			if status == "running" {
				if pid, pidErr := dispatch.ReadHostPID(resolved.ArtifactDir); pidErr == nil && !dispatch.IsProcessAlive(pid) {
					state.Status = "orphaned"
					return &state
				}
			}
		}
	}
	return nil
}

func isTerminalSteerStatus(status string) bool {
	switch strings.TrimSpace(status) {
	case string(types.StatusCompleted), string(types.StatusFailed), string(types.StatusTimedOut), "orphaned":
		return true
	default:
		return false
	}
}

func deliverSteer(resolved *dispatchRefResolution, action, message string, stdout io.Writer) int {
	if terminal := freshTerminalDispatchState(resolved); terminal != nil {
		return emitTerminalSteerError(stdout, resolved, terminal, action)
	}
	return deliverSteerAfterInitialCheck(resolved, action, message, stdout)
}

func deliverSteerAfterInitialCheck(resolved *dispatchRefResolution, action, message string, stdout io.Writer) int {
	return deliverSteerAfterInitialCheckWithHook(resolved, action, message, stdout, nil)
}

func deliverSteerAfterInitialCheckWithHook(resolved *dispatchRefResolution, action, message string, stdout io.Writer, beforeLockedFallback func()) int {
	dispatchID := resolved.DispatchID
	artifactDir := resolved.ArtifactDir
	mechanism, delivered, err := tryFIFOInject(artifactDir, action, message)
	if err == nil && delivered {
		writeCompactJSON(stdout, map[string]any{
			"action":      action,
			"dispatch_id": dispatchID,
			"mechanism":   mechanism,
			"delivered":   true,
		})
		return 0
	}

	supported, engineName, supportErr := supportsInboxSteer(artifactDir)
	if supportErr != nil {
		return emitSteerError(stdout, 1, "steer_unsupported",
			supportErr.Error(),
			"Use `agent-mux steer <id> abort` to stop it, or wait for completion and rerun with updated instructions.")
	}
	if !supported {
		return emitSteerError(stdout, 1, "steer_unsupported",
			fmt.Sprintf("engine %q has no live steering channel and does not support resume-based inbox delivery", engineName),
			"Use `agent-mux steer <id> abort` to stop it, or wait for completion and rerun with updated instructions.")
	}

	// A dispatch can complete after reference resolution or a failed FIFO
	// attempt. Re-read durable state immediately before the inbox fallback.
	if terminal := freshTerminalDispatchState(resolved); terminal != nil {
		return emitTerminalSteerError(stdout, resolved, terminal, action)
	}

	terminal, err := writeSteerFallbackIfLive(resolved, beforeLockedFallback, func() error {
		return writeInboxSteer(artifactDir, action, message)
	})
	if terminal != nil {
		return emitTerminalSteerError(stdout, resolved, terminal, action)
	}
	if err != nil {
		return emitSteerError(stdout, 1, "write_failed",
			fmt.Sprintf("write inbox: %v", err), "")
	}
	writeCompactJSON(stdout, map[string]any{
		"action":      action,
		"dispatch_id": dispatchID,
		"mechanism":   "inbox",
		"delivered":   true,
	})
	return 0
}

func writeSteerFallbackIfLive(resolved *dispatchRefResolution, beforeLock func(), writeFallback func() error) (*terminalDispatchState, error) {
	if beforeLock != nil {
		beforeLock()
	}

	var terminal *terminalDispatchState
	err := dispatch.WithDispatchLifecycleLock(resolved.DispatchID, func() error {
		terminal = freshTerminalDispatchState(resolved)
		if terminal != nil {
			return nil
		}
		return writeFallback()
	})
	return terminal, err
}

func tryFIFOInject(artifactDir, action, message string) (mechanism string, delivered bool, err error) {
	meta, err := dispatch.ReadDispatchMeta(artifactDir)
	if err != nil || meta == nil || meta.Engine != "codex" {
		return "", false, err
	}
	status, err := dispatch.ReadStatusJSON(artifactDir)
	if err != nil || status == nil || status.State != "running" || !status.StdinPipeReady {
		return "", false, err
	}
	pid, err := dispatch.ReadHostPID(artifactDir)
	if err != nil || !dispatch.IsProcessAlive(pid) {
		return "", false, err
	}
	payload, err := adapter.EncodeSoftSteerEnvelope(action, message)
	if err != nil {
		return "", false, err
	}
	pipe, err := steer.OpenWriteNonblock(steer.Path(artifactDir))
	if err != nil {
		if errors.Is(err, steer.ErrUnsupported) || errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENXIO) {
			return "", false, nil
		}
		return "", false, err
	}
	defer pipe.Close()
	if _, err := pipe.Write(payload); err != nil {
		if errors.Is(err, syscall.EPIPE) || errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	return "stdin_fifo", true, nil
}

func supportsInboxSteer(artifactDir string) (supported bool, engineName string, err error) {
	meta, err := dispatch.ReadDispatchMeta(artifactDir)
	if err != nil {
		return false, "", fmt.Errorf("read dispatch metadata: %w", err)
	}
	if meta == nil || strings.TrimSpace(meta.Engine) == "" {
		return false, "", fmt.Errorf("dispatch metadata does not identify an engine")
	}
	engineName = strings.TrimSpace(meta.Engine)

	reg := adapter.NewRegistry(config.DefaultModels())
	adp, err := reg.Get(engineName)
	if err != nil {
		return false, engineName, err
	}
	return adp.SupportsResume(), engineName, nil
}

func writeInboxSteer(artifactDir, action, message string) error {
	switch action {
	case "redirect":
		return steer.WriteInbox(artifactDir, "[REDIRECT] "+message)
	case "nudge":
		return steer.WriteInbox(artifactDir, "[NUDGE] "+message)
	default:
		return steer.WriteInbox(artifactDir, message)
	}
}

// isSteerAction returns true if s is one of the valid steer action verbs.
func isSteerAction(s string) bool {
	switch s {
	case "abort", "nudge", "redirect":
		return true
	}
	return false
}
