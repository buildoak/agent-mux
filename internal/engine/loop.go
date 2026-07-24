package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/buildoak/agent-mux/internal/dispatch"
	"github.com/buildoak/agent-mux/internal/engine/adapter"
	"github.com/buildoak/agent-mux/internal/event"
	"github.com/buildoak/agent-mux/internal/hooks"
	"github.com/buildoak/agent-mux/internal/steer"
	"github.com/buildoak/agent-mux/internal/supervisor"
	"github.com/buildoak/agent-mux/internal/types"
)

type LoopEngine struct {
	adapter     types.HarnessAdapter
	eventWriter io.Writer
	verbose     bool
	streamMode  event.StreamMode
	hookEval    *hooks.Evaluator
	annotations types.DispatchAnnotations
	// detached is set when the caller (e.g. --async) has committed to not
	// being around for the lifetime of the dispatch. In that case the
	// parent-death reaper must be skipped: arming it against a short-lived
	// caller would SIGKILL the worker's process group the moment the caller
	// exits. See docs/async.md "Lifecycle".
	detached bool
}

// watchParentDeathFn is an indirection over supervisor.WatchParentDeath so
// tests can observe and override the reaper install without resorting to
// per-platform build tags. Production code never reassigns this.
var watchParentDeathFn = supervisor.WatchParentDeath

// ErrSoftSteerUnsupported is returned by deliverSoftSteer when the running
// adapter has no stdin channel (e.g. codex ≥0.121, which drains stdin to EOF
// before processing — see upstream PR openai/codex#15917). Callers should
// surface this via the normal inbox/resume steering path instead of the
// FIFO → stdin bridge.
var ErrSoftSteerUnsupported = errors.New("soft-steer via stdin is not supported by this engine run")

const convergenceCheckpointMessage = "Convergence checkpoint reached. Stop discovery and launch no new scouts. Produce the requested artifact, verify it, complete any requested terminal action such as commit, and report remaining uncertainty."

type runHandle struct {
	proc       *supervisor.Process
	stdout     io.ReadCloser
	stdinPipe  io.WriteCloser
	rawStdout  *bytes.Buffer
	streamDone chan struct{}
	procDone   chan error
}

type loopSignalKind int

const (
	loopSignalEvent loopSignalKind = iota
	loopSignalInbox
	loopSignalSoftSteer
	loopSignalParseError
	loopSignalScanError
)

type loopSignal struct {
	kind    loopSignalKind
	runGen  uint64
	event   *types.HarnessEvent
	message string
	steer   adapter.CodexSoftSteerEnvelope
	err     error
}

type pendingResumeOrigin string

const (
	pendingResumeCoordinator pendingResumeOrigin = "coordinator"
	pendingResumeCheckpoint  pendingResumeOrigin = "convergence_checkpoint"
)

type pendingResumeMessage struct {
	text   string
	origin pendingResumeOrigin
}

type softStdinBridge struct {
	path          string
	readFile      *os.File
	keepaliveFile *os.File
}

func (e *LoopEngine) scanHarnessOutput(stdout io.Reader, runGen uint64, artifactDir string, signals chan<- loopSignal) {
	const scanBufMax = 4 * 1024 * 1024 // 4MB — large tool outputs (base64 images, grep on big dirs)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, scanBufMax), scanBufMax)
	for scanner.Scan() {
		line := scanner.Text()
		if e.verbose && !isGrokAdapter(e.adapter) {
			fmt.Fprintf(e.eventWriter, "[engine] %s\n", line)
		}
		evt, err := e.adapter.ParseEvent(line)
		if err != nil {
			signals <- loopSignal{kind: loopSignalParseError, runGen: runGen, err: err}
		} else if evt != nil {
			if e.verbose && isGrokAdapter(e.adapter) {
				fmt.Fprintf(e.eventWriter, "[engine] %s\n", summarizePrivateAdapterEvent(evt))
			}
			signals <- loopSignal{kind: loopSignalEvent, runGen: runGen, event: evt}
		}

		if steer.HasMessages(artifactDir) {
			messages, err := steer.ReadInbox(artifactDir)
			if err != nil {
				signals <- loopSignal{kind: loopSignalScanError, runGen: runGen, err: fmt.Errorf("read coordinator inbox: %w", err)}
				continue
			}
			for _, msg := range messages {
				signals <- loopSignal{kind: loopSignalInbox, runGen: runGen, message: msg.Message}
			}
		}
	}
	if err := scanner.Err(); err != nil && !isIgnorableStreamScanErr(err) {
		if errors.Is(err, bufio.ErrTooLong) {
			signals <- loopSignal{
				kind:   loopSignalScanError,
				runGen: runGen,
				err:    fmt.Errorf("harness output line exceeded %dMB buffer limit — a tool likely produced oversized output: %w", scanBufMax/(1024*1024), err),
			}
		} else {
			signals <- loopSignal{kind: loopSignalScanError, runGen: runGen, err: err}
		}
	}
}

func (e *LoopEngine) captureRawStdout(stdout io.Reader, rawStdout *bytes.Buffer, runGen uint64, signals chan<- loopSignal) {
	if rawStdout == nil {
		rawStdout = &bytes.Buffer{}
	}
	if _, err := io.Copy(rawStdout, stdout); err != nil && !isIgnorableStreamScanErr(err) {
		signals <- loopSignal{kind: loopSignalScanError, runGen: runGen, err: err}
	}
}

func isIgnorableStreamScanErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrClosed) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "file already closed")
}

func isGrokAdapter(adp types.HarnessAdapter) bool {
	_, ok := adp.(*adapter.GrokAdapter)
	return ok
}

func grokTerminalFailureEvent(adp types.HarnessAdapter, evt *types.HarnessEvent) bool {
	if !isGrokAdapter(adp) || evt == nil {
		return false
	}
	return evt.Kind == types.EventError || evt.Kind == types.EventTurnFailed
}

func summarizePrivateAdapterEvent(evt *types.HarnessEvent) string {
	if evt == nil {
		return "event"
	}
	switch evt.Kind {
	case types.EventProgress:
		if evt.Text == "" {
			return "progress"
		}
		return "progress: " + truncate(evt.Text, 120)
	case types.EventResponse:
		return "response"
	case types.EventError:
		return "error: " + strings.TrimSpace(evt.ErrorCode)
	case types.EventTurnFailed:
		return "turn_failed: " + strings.TrimSpace(evt.ErrorCode)
	case types.EventRawPassthrough:
		return "raw_event"
	default:
		return "event"
	}
}

func NewLoopEngine(adapter types.HarnessAdapter, eventWriter io.Writer, hookEval *hooks.Evaluator) *LoopEngine {
	return &LoopEngine{
		adapter:     adapter,
		eventWriter: eventWriter,
		hookEval:    hookEval,
	}
}

func (e *LoopEngine) SetAnnotations(annotations types.DispatchAnnotations) {
	e.annotations = annotations
}

func (e *LoopEngine) SetVerbose(v bool) {
	e.verbose = v
}

func (e *LoopEngine) SetStreamMode(m event.StreamMode) {
	e.streamMode = m
}

// SetDetached marks this engine as running under a caller that will not
// outlive the dispatch (e.g. `agent-mux --async` invoked from a short-lived
// scheduler). When true, the parent-death reaper is not armed — otherwise
// the caller's imminent exit would SIGKILL the worker's process group.
// See docs/async.md "Lifecycle".
func (e *LoopEngine) SetDetached(d bool) {
	e.detached = d
}

func (e *LoopEngine) Dispatch(ctx context.Context, spec *types.DispatchSpec) (*types.DispatchResult, error) {
	startTime := time.Now()
	if spec.MaxDepth > 0 && spec.Depth >= spec.MaxDepth {
		metadata := &types.DispatchMetadata{Engine: spec.Engine, Model: spec.Model, Effort: spec.Effort, Profile: e.annotations.Profile, Skills: append([]string(nil), e.annotations.Skills...), Tokens: &types.TokenUsage{}}
		return buildFailureResult(spec, e.annotations, metadata, startTime, nil, "max_depth_exceeded", fmt.Sprintf("Max dispatch depth %d reached. Complete work directly.", spec.MaxDepth), ""), nil
	}
	dispatchSpec := *spec
	dispatchSpec.Prompt = dispatch.WithPromptPreamble(dispatchSpec.Prompt, &dispatchSpec)
	runtimePolicy := types.ResolveAdapterRuntimePolicy(spec.Engine, e.adapter)

	metadata := &types.DispatchMetadata{Engine: spec.Engine, Model: spec.Model, Effort: spec.Effort, Profile: e.annotations.Profile, Skills: append([]string(nil), e.annotations.Skills...), Tokens: &types.TokenUsage{}}
	if err := dispatch.EnsureArtifactDir(spec.ArtifactDir); err != nil {
		return buildFailureResult(spec, e.annotations, metadata, startTime, nil, "artifact_dir_unwritable", fmt.Sprintf("Create artifact dir %q: %v", spec.ArtifactDir, err), "Choose a writable --artifact-dir path."), nil
	}
	if err := dispatch.WritePersistentMeta(spec, e.annotations); err != nil {
		return buildFailureResult(spec, e.annotations, metadata, startTime, nil, "artifact_dir_unwritable", fmt.Sprintf("Write persistent dispatch metadata for %q: %v", spec.DispatchID, err), "Ensure ~/.agent-mux/dispatches is writable."), nil
	}
	if err := dispatch.WriteDispatchRef(spec.ArtifactDir, spec.DispatchID); err != nil {
		return buildFailureResult(spec, e.annotations, metadata, startTime, nil, "artifact_dir_unwritable", fmt.Sprintf("Write dispatch reference in %q: %v", spec.ArtifactDir, err), "Ensure the artifact directory is writable."), nil
	}
	inboxCreateErr := steer.CreateInbox(spec.ArtifactDir)
	if inboxCreateErr != nil {
		if e.verbose && e.eventWriter != nil {
			fmt.Fprintf(e.eventWriter, "[engine] create inbox: %v\n", inboxCreateErr)
		}
	}
	eventLogPath := filepath.Join(spec.ArtifactDir, "events.jsonl")
	emitter, err := event.NewEmitter(spec.DispatchID, e.eventWriter, eventLogPath)
	if err != nil {
		return buildFailureResult(spec, e.annotations, metadata, startTime, nil, "artifact_dir_unwritable", fmt.Sprintf("Create event log %q: %v", eventLogPath, err), "Ensure the artifact directory is writable."), nil
	}
	defer emitter.Close()
	emitter.SetStreamMode(e.streamMode)
	if inboxCreateErr != nil {
		_ = emitter.Emit(event.Event{
			Type:      "warning",
			ErrorCode: "coordinator_inbox_create_failed",
			Message:   fmt.Sprintf("Create coordinator inbox failed: %v", inboxCreateErr),
		})
	}

	_ = emitter.EmitDispatchStart(spec)
	if _, ok := e.adapter.(*adapter.CodexAdapter); ok {
		if badVal, valid := adapter.ValidateCodexSandbox(&dispatchSpec); !valid {
			return buildFailureResult(
				spec, e.annotations, metadata, startTime, emitter,
				"invalid_args",
				fmt.Sprintf("Invalid sandbox value %q for codex engine.", badVal),
				"Valid sandbox values: danger-full-access, workspace-write, read-only. Example: agent-mux -E codex --sandbox workspace-write --cwd /repo \"<prompt>\".",
			), nil
		}
	}
	predeclaredSessionID, err := prepareAdapter(e.adapter, &dispatchSpec)
	if err != nil {
		code, message, hint := adapterPrepareFailureDispatchError(spec.Engine, err)
		return buildFailureResult(
			spec, e.annotations, metadata, startTime, emitter,
			code,
			message,
			hint,
		), nil
	}
	if predeclaredSessionID != "" {
		metadata.SessionID = predeclaredSessionID
		_ = dispatch.UpdateDispatchSessionID(spec.ArtifactDir, predeclaredSessionID)
	}
	args := e.adapter.BuildArgs(&dispatchSpec)
	binary := e.adapter.Binary()
	if _, err := exec.LookPath(binary); err != nil {
		return buildFailureResult(
			spec, e.annotations, metadata, startTime, emitter,
			"binary_not_found",
			fmt.Sprintf("Binary %q not found on PATH.", binary),
			fmt.Sprintf("Install %s: see the engine documentation for installation instructions.", binary),
		), nil
	}
	adapterEnv, err := e.adapter.EnvVars(&dispatchSpec)
	if err != nil {
		return buildFailureResult(
			spec, e.annotations, metadata, startTime, emitter,
			"artifact_dir_unwritable",
			fmt.Sprintf("Set up %s adapter environment: %v", binary, err),
			"Ensure the artifact directory is writable before retrying.",
		), nil
	}
	baseEnv := []string{
		fmt.Sprintf("AGENT_MUX_DISPATCH_ID=%s", spec.DispatchID),
		fmt.Sprintf("AGENT_MUX_ARTIFACT_DIR=%s", spec.ArtifactDir),
		fmt.Sprintf("AGENT_MUX_DEPTH=%d", spec.Depth),
	}
	if spec.ContextFile != "" {
		baseEnv = append(baseEnv, fmt.Sprintf("AGENT_MUX_CONTEXT=%s", spec.ContextFile))
	}
	env := buildAdapterEnvironment(os.Environ(), types.ResolveAdapterEnvironmentPolicy(e.adapter), baseEnv, adapterEnv)
	softTimeout := time.Duration(spec.TimeoutSec) * time.Second
	gracePeriod := time.Duration(spec.GraceSec) * time.Second
	convergenceCheckpoint := time.Duration(spec.ConvergenceCheckpointSec) * time.Second
	activity := &types.DispatchActivity{
		FilesChanged: []string{},
		FilesRead:    []string{},
		CommandsRun:  []string{},
		ToolCalls:    []string{},
	}
	var (
		mu                sync.Mutex
		lastResponse      string
		lastProgressText  string
		sessionID         = predeclaredSessionID
		totalTokens       *types.TokenUsage
		actualModel       string
		turnCount         int
		lastError         *types.HarnessEvent
		lastActivity      = time.Now()
		terminalState     string // "", "timed_out", "failed", "interrupted"
		softTimedOut      bool
		streamScanErr     error
		dispatchErr       *types.DispatchError
		sawResponse       bool
		toolsUsedCount    int
		filesChangedCount int
	)
	parseErrorCount := 0

	resetGenerationResultState := func() {
		mu.Lock()
		lastResponse = ""
		lastProgressText = ""
		lastError = nil
		streamScanErr = nil
		sawResponse = false
		mu.Unlock()
		parseErrorCount = 0
	}

	setTerminal := func(state string) bool {
		if terminalState != "" {
			return false
		}
		terminalState = state
		markDispatchFinalizing(spec, state, emitter)
		return true
	}

	maxSteerWait := intEngineOpt(spec, "max_steer_wait_seconds", 120)
	var (
		activeCommand     string
		steerPendingSince time.Time // when pendingMessages first became non-empty
	)
	stopHeartbeat, updateActivity := emitter.HeartbeatTicker(intEngineOpt(spec, "heartbeat_interval_sec", 15))
	defer stopHeartbeat()
	signals := make(chan loopSignal, 512)
	var procErr error
	forceBuildResult := false
	runReadyForRestart := false
	restartReadyFromPredeclared := false
	pendingMessages := make([]pendingResumeMessage, 0)
	pendingSoftSteer := make([]adapter.CodexSoftSteerEnvelope, 0)
	restarting := false
	checkpointQueued := false
	checkpointFinal := false
	var currentGen uint64 = 1
	var currentRun *runHandle
	var currentStderr *strings.Builder
	var stdinBridge *softStdinBridge
	stdinPipeReady := false

	handleHarnessEvent := func(evt *types.HarnessEvent) {
		var observedSessionID string
		statusLastActivity := ""
		statusToolsUsed := 0
		statusFilesChanged := 0
		mu.Lock()
		lastActivity = time.Now()
		runReadyForRestart = true
		restartReadyFromPredeclared = false
		switch evt.Kind {
		case types.EventSessionStart:
			sessionID = evt.SessionID
			observedSessionID = evt.SessionID
			updateActivity("session started")
			statusLastActivity = "session started"

		case types.EventToolStart:
			if evt.Tool != "" {
				activity.ToolCalls = append(activity.ToolCalls, evt.Tool)
				toolsUsedCount++
			}
			if evt.Command != "" {
				activeCommand = evt.Command
				_ = emitter.EmitToolStart(evt.Tool, evt.Command)
				updateActivity(fmt.Sprintf("running: %s", truncate(evt.Command, 60)))
			} else {
				_ = emitter.EmitToolStart(evt.Tool, "")
				updateActivity(fmt.Sprintf("tool: %s", evt.Tool))
			}

		case types.EventToolEnd:
			activeCommand = ""
			_ = emitter.EmitToolEnd(evt.Tool, evt.DurationMS)

		case types.EventFileWrite:
			paths := evt.FilePaths
			if len(paths) == 0 && evt.FilePath != "" {
				paths = []string{evt.FilePath}
			}
			for _, path := range paths {
				activity.FilesChanged = appendUnique(activity.FilesChanged, path)
				filesChangedCount++
				_ = emitter.EmitFileWrite(path)
				updateActivity(fmt.Sprintf("wrote: %s", path))
			}

		case types.EventFileRead:
			activity.FilesRead = appendUnique(activity.FilesRead, evt.FilePath)
			_ = emitter.EmitFileRead(evt.FilePath)

		case types.EventCommandRun:
			activity.ToolCalls = appendUnique(activity.ToolCalls, evt.Tool)
			activity.CommandsRun = appendUnique(activity.CommandsRun, evt.Command)
			if evt.Command != "" {
				activeCommand = evt.Command
			}
			_ = emitter.EmitCommandRun(evt.Command)
			updateActivity(fmt.Sprintf("running: %s", truncate(evt.Command, 60)))

		case types.EventProgress:
			if evt.Text != "" {
				lastProgressText += evt.Text
				updateActivity("generating...")
			}
			_ = emitter.EmitProgress(truncate(evt.Text, 200))

		case types.EventResponse:
			lastResponse = evt.Text
			sawResponse = true
			// A response implies any in-flight tool has completed.
			activeCommand = ""
			if evt.Tokens != nil {
				totalTokens = evt.Tokens
			}
			if evt.ActualModel != "" {
				actualModel = evt.ActualModel
			}
			if evt.Turns > 0 {
				turnCount = evt.Turns
			}
			if evt.SessionID != "" {
				sessionID = evt.SessionID
				observedSessionID = evt.SessionID
			}
			updateActivity("received response")
			statusLastActivity = "received response"

		case types.EventTurnComplete:
			turnCount++
			// A turn completing implies any in-flight tool has also finished.
			activeCommand = ""
			if evt.Tokens != nil {
				totalTokens = evt.Tokens
			}
			updateActivity("turn completed")
			statusLastActivity = "turn completed"

		case types.EventTurnFailed:
			lastError = evt
			updateActivity("turn failed")
			statusLastActivity = "turn failed"

		case types.EventError:
			lastError = evt
			_ = emitter.EmitError(evt.ErrorCode, evt.Text)
			updateActivity(fmt.Sprintf("error: %s", evt.ErrorCode))
			statusLastActivity = fmt.Sprintf("error: %s", evt.ErrorCode)

		case types.EventRawPassthrough:
		}
		statusToolsUsed = toolsUsedCount
		statusFilesChanged = filesChangedCount
		mu.Unlock()
		if observedSessionID != "" {
			persistObservedSession(spec.ArtifactDir, spec.DispatchID, startTime, observedSessionID, statusLastActivity, statusToolsUsed, statusFilesChanged, stdinPipeReady)
		}
	}

	emitHarnessEvent := func(evt *types.HarnessEvent) {
		if evt == nil {
			return
		}
		handleHarnessEvent(evt)
		if evt.SecondaryKind == types.EventUnknown {
			return
		}
		secondary := *evt
		secondary.Kind = evt.SecondaryKind
		secondary.SecondaryKind = types.EventUnknown
		handleHarnessEvent(&secondary)
	}

	startRun := func(runGen uint64, runArgs []string) (*runHandle, *strings.Builder, error) {
		runBinary := e.adapter.Binary()
		proc := supervisor.NewProcessWithOpts(runBinary, runArgs, spec.Cwd, env, supervisor.ProcessOpts{
			Setsid: e.detached, // Create new session so async workers survive caller exit
		})
		cmd := proc.Cmd()
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return nil, nil, fmt.Errorf("set up stdout pipe for %s: %w", runBinary, err)
		}
		var stdinPipe io.WriteCloser
		if runtimePolicy.HasWritableStdin() {
			stdinPipe, err = cmd.StdinPipe()
			if err != nil {
				_ = stdout.Close()
				return nil, nil, fmt.Errorf("set up stdin pipe for %s: %w", runBinary, err)
			}
		} else {
			cmd.Stdin = strings.NewReader("")
			stdinPipe = nil
		}
		var stderrBuf strings.Builder
		cmd.Stderr = &stderrBuf
		if err := proc.Start(); err != nil {
			_ = stdout.Close()
			if stdinPipe != nil {
				_ = stdinPipe.Close()
			}
			return nil, &stderrBuf, fmt.Errorf("failed to start %s: %w", runBinary, err)
		}

		run := &runHandle{
			proc:       proc,
			stdout:     stdout,
			stdinPipe:  stdinPipe,
			rawStdout:  &bytes.Buffer{},
			streamDone: make(chan struct{}),
			procDone:   make(chan error, 1),
		}
		// Best-effort orphan guard: kill child process group if coordinator dies.
		// Skipped in detached mode (--async) because the caller has committed
		// to exiting before the worker; arming the reaper would kill the
		// worker the moment the caller exits. See docs/async.md "Lifecycle".
		if !e.detached {
			go watchParentDeathFn(proc.Cmd().Process.Pid)
		}
		go func(run *runHandle) {
			defer close(run.streamDone)
			if runtimePolicy.UsesPlainStdout() {
				e.captureRawStdout(run.stdout, run.rawStdout, runGen, signals)
				return
			}
			e.scanHarnessOutput(run.stdout, runGen, spec.ArtifactDir, signals)
		}(run)
		go func() {
			run.procDone <- proc.Wait()
		}()
		return run, &stderrBuf, nil
	}

	enqueueInboxMessages := func() {
		if !steer.HasMessages(spec.ArtifactDir) {
			return
		}
		messages, err := steer.ReadInbox(spec.ArtifactDir)
		if err != nil {
			_ = emitter.EmitError("coordinator_inbox_read_failed", fmt.Sprintf("Read coordinator inbox: %v", err))
			return
		}
		for _, msg := range messages {
			_ = emitter.Emit(event.Event{Type: "coordinator_inject", Message: msg.Message})
			if len(pendingMessages) == 0 {
				steerPendingSince = time.Now()
			}
			pendingMessages = append(pendingMessages, pendingResumeMessage{
				text:   msg.Message,
				origin: pendingResumeCoordinator,
			})
		}
	}

	startRestartFailure := func(code, message, suggestion string) {
		if setTerminal("failed") {
			dispatchErr = dispatch.NewDispatchError(code, message, suggestion)
			_ = emitter.EmitError(code, message)
		}
	}

	stopCurrentRun := func() {
		if currentRun == nil {
			return
		}
		if currentRun.stdinPipe != nil {
			_ = currentRun.stdinPipe.Close()
		}
		_ = currentRun.proc.GracefulStop(spec.GraceSec)
		<-currentRun.streamDone
		select {
		case procErr = <-currentRun.procDone:
		default:
		}
	}

	processSignal := func(sig loopSignal) {
		switch sig.kind {
		case loopSignalEvent:
			if e.hookEval != nil {
				action, matched := e.hookEval.CheckEvent(sig.event)
				if action == "deny" {
					setTerminal("failed")
					dispatchErr = dispatch.NewDispatchError("event_denied",
						fmt.Sprintf("event blocked by hooks policy (matched: %q)", matched),
						"Remove the matching content from your prompt or adjust hook configuration.")
					_ = emitter.EmitError("event_denied", fmt.Sprintf("hooks policy violation: matched %q", matched))
					stopCurrentRun()
					forceBuildResult = true
					return
				} else if action == "warn" {
					_ = emitter.Emit(event.Event{
						Type:      "warning",
						ErrorCode: "hook_warning",
						Message:   fmt.Sprintf("hooks warning: matched pattern %q", matched),
					})
				}
			}
			emitHarnessEvent(sig.event)
			if grokTerminalFailureEvent(e.adapter, sig.event) {
				if setTerminal("failed") {
					stopCurrentRun()
					forceBuildResult = true
				}
			}

		case loopSignalInbox:
			_ = emitter.Emit(event.Event{Type: "coordinator_inject", Message: sig.message})
			if len(pendingMessages) == 0 {
				steerPendingSince = time.Now()
			}
			pendingMessages = append(pendingMessages, pendingResumeMessage{
				text:   sig.message,
				origin: pendingResumeCoordinator,
			})

		case loopSignalSoftSteer:
			formatted := string(adapter.FormatSoftSteerInput(sig.steer.Action, sig.steer.Message))
			_ = emitter.Emit(event.Event{Type: "coordinator_inject", Message: strings.TrimRight(formatted, "\n")})
			if len(pendingSoftSteer) == 0 {
				steerPendingSince = time.Now()
			}
			pendingSoftSteer = append(pendingSoftSteer, sig.steer)

		case loopSignalParseError:
			parseErrorCount++
			_ = emitter.EmitError("output_parse_error", fmt.Sprintf("Parse harness event: %v", sig.err))

		case loopSignalScanError:
			streamScanErr = sig.err
			if strings.Contains(strings.ToLower(sig.err.Error()), "coordinator inbox") {
				_ = emitter.EmitError("coordinator_inbox_read_failed", fmt.Sprintf("Read coordinator inbox: %v", sig.err))
			} else {
				_ = emitter.EmitError("output_parse_error", fmt.Sprintf("Read harness event stream: %v", sig.err))
			}
		}
	}

	drainCurrentSignals := func(runGen uint64) {
		for {
			select {
			case sig := <-signals:
				if sig.runGen != 0 && sig.runGen != runGen {
					continue
				}
				processSignal(sig)
			default:
				return
			}
		}
	}

	restartRun := func(alreadyExited bool) bool {
		if restarting || terminalState != "" || len(pendingMessages) == 0 {
			return false
		}
		pending := pendingMessages[0]
		if !e.adapter.SupportsResume() {
			if pending.origin == pendingResumeCheckpoint {
				pendingMessages = pendingMessages[1:]
				if len(pendingMessages) == 0 {
					steerPendingSince = time.Time{}
				}
				checkpointFinal = true
				_ = emitter.EmitConvergenceCheckpoint(
					"unsupported",
					fmt.Sprintf("Convergence checkpoint reached, but engine %q does not support resume-based wrap-up; no message was delivered.", spec.Engine),
				)
				return false
			}
			startRestartFailure("resume_unsupported", "Coordinator injection requires resume support from the harness adapter.", "Use an adapter that implements session resume.")
			stopCurrentRun()
			forceBuildResult = true
			return false
		}
		if !runReadyForRestart {
			return false
		}
		if softTimedOut && restartReadyFromPredeclared {
			return false
		}

		// If a tool is currently executing and the process hasn't exited,
		// defer the restart until the tool completes (next EventToolEnd clears activeCommand).
		// The event loop retries restartRun() on every event and inbox tick,
		// so when EventToolEnd fires, the next iteration will proceed.
		mu.Lock()
		cmd := activeCommand
		mu.Unlock()
		if cmd != "" && !alreadyExited {
			exceeded := !steerPendingSince.IsZero() && time.Since(steerPendingSince).Seconds() >= float64(maxSteerWait)
			if exceeded {
				_ = emitter.Emit(event.Event{
					Type:    "steer_forced",
					Message: fmt.Sprintf("max_steer_wait_exceeded: waited %ds, force-proceeding with restart", int(time.Since(steerPendingSince).Seconds())),
					Command: cmd,
				})
			} else {
				_ = emitter.Emit(event.Event{
					Type:    "steer_deferred",
					Message: fmt.Sprintf("tool_active: deferring restart while %q is running", cmd),
					Command: cmd,
				})
				return false
			}
		}

		mu.Lock()
		sid := sessionID
		statusToolsUsed := toolsUsedCount
		statusFilesChanged := filesChangedCount
		mu.Unlock()
		if sid == "" {
			discoveredSessionID, err := discoverAdapterSessionID(e.adapter, spec)
			if err != nil {
				_ = emitter.EmitError("session_discovery_failed", fmt.Sprintf("Discover resumable session ID: %v", err))
			} else if discoveredSessionID != "" {
				sid = discoveredSessionID
				mu.Lock()
				sessionID = discoveredSessionID
				mu.Unlock()
				persistObservedSession(spec.ArtifactDir, spec.DispatchID, startTime, discoveredSessionID, "session discovered", statusToolsUsed, statusFilesChanged, stdinPipeReady)
			}
		}
		if sid == "" {
			if alreadyExited {
				if pending.origin == pendingResumeCheckpoint {
					pendingMessages = pendingMessages[1:]
					if len(pendingMessages) == 0 {
						steerPendingSince = time.Time{}
					}
					checkpointFinal = true
					_ = emitter.EmitConvergenceCheckpoint(
						"failure",
						"Dispatch ended before a resumable session became available; the convergence checkpoint message was not delivered.",
					)
					return false
				}
				startRestartFailure("resume_session_missing", "Coordinator injection arrived before the harness reported a resumable session ID.", "Ensure the harness emits a session start event before becoming idle or exiting.")
				forceBuildResult = true
			}
			return false
		}

		message := pending.text
		pendingMessages = pendingMessages[1:]
		if len(pendingMessages) == 0 {
			steerPendingSince = time.Time{}
		}
		restarting = true
		runReadyForRestart = false
		restartReadyFromPredeclared = false

		// Differentiate nudge vs redirect via inbox prefix.
		message = formatSteerMessage(message)

		_ = emitter.EmitProgress("Coordinator injection received; restarting harness session.")

		if !alreadyExited {
			_ = currentRun.proc.GracefulStop(spec.GraceSec)
			<-currentRun.streamDone
			<-currentRun.procDone
		} else {
			<-currentRun.streamDone
		}

		resumeArgs := e.adapter.ResumeArgs(spec, sid, message)
		resetGenerationResultState()
		currentGen++
		nextRun, nextStderr, err := startRun(currentGen, resumeArgs)
		if err != nil {
			stderrText := ""
			if nextStderr != nil {
				stderrText = strings.TrimSpace(nextStderr.String())
			}
			errMessage := err.Error()
			if stderrText != "" {
				errMessage += ". stderr: " + stderrText
			}
			restarting = false
			if pending.origin == pendingResumeCheckpoint {
				checkpointFinal = true
				_ = emitter.EmitConvergenceCheckpoint(
					"failure",
					fmt.Sprintf("Start resumed harness for convergence checkpoint: %s", errMessage),
				)
			}
			startRestartFailure("resume_start_failed", errMessage, "Check the adapter resume arguments and harness installation.")
			forceBuildResult = true
			return false
		}

		currentRun = nextRun
		currentStderr = nextStderr
		streamScanErr = nil
		restarting = false
		mu.Lock()
		lastActivity = time.Now()
		if runtimePolicy.UsesPlainStdout() {
			runReadyForRestart = true
		}
		mu.Unlock()
		updateActivity("resumed session")
		if pending.origin == pendingResumeCheckpoint {
			checkpointFinal = true
			_ = emitter.EmitConvergenceCheckpoint("delivered", convergenceCheckpointMessage)
		}
		return true
	}

	deliverSoftSteer := func() bool {
		if terminalState != "" || len(pendingSoftSteer) == 0 || currentRun == nil {
			return false
		}
		if currentRun.stdinPipe == nil {
			// Engine has no writable child stdin (codex ≥0.121). Drain any
			// queued envelopes with a warning so we don't spin, and reset
			// the steer-pending deadline.
			for _, req := range pendingSoftSteer {
				_ = emitter.EmitError("soft_steer_unsupported",
					fmt.Sprintf("Dropping queued stdin steer envelope (%s): %v", req.Action, ErrSoftSteerUnsupported))
			}
			pendingSoftSteer = pendingSoftSteer[:0]
			if len(pendingMessages) == 0 {
				steerPendingSince = time.Time{}
			}
			return false
		}

		mu.Lock()
		cmd := activeCommand
		mu.Unlock()
		if cmd != "" {
			exceeded := !steerPendingSince.IsZero() && time.Since(steerPendingSince).Seconds() >= float64(maxSteerWait)
			if !exceeded {
				_ = emitter.Emit(event.Event{
					Type:    "steer_deferred",
					Message: fmt.Sprintf("tool_active: deferring stdin steer while %q is running", cmd),
					Command: cmd,
				})
				return false
			}
			_ = emitter.Emit(event.Event{
				Type:    "steer_forced",
				Message: fmt.Sprintf("max_steer_wait_exceeded: waited %ds, force-proceeding with stdin steer", int(time.Since(steerPendingSince).Seconds())),
				Command: cmd,
			})
		}

		req := pendingSoftSteer[0]
		if err := deliverSoftSteer(currentRun, req); err != nil {
			_ = emitter.EmitError("stdin_steer_failed", fmt.Sprintf("Deliver stdin steer: %v", err))
			return false
		}
		pendingSoftSteer = pendingSoftSteer[1:]
		if len(pendingSoftSteer) == 0 && len(pendingMessages) == 0 {
			steerPendingSince = time.Time{}
		}
		return true
	}

	closeSoftBridge := func() {
		if stdinBridge == nil {
			return
		}
		_ = stdinBridge.close()
		stdinBridge = nil
		stdinPipeReady = false
	}

	if runtimePolicy.HasWritableStdin() {
		if bridge, err := startSoftStdinBridge(spec.ArtifactDir, signals); err == nil {
			stdinBridge = bridge
			stdinPipeReady = true
		} else if !errors.Is(err, steer.ErrUnsupported) {
			return buildFailureResult(
				spec, e.annotations, metadata, startTime, emitter,
				"startup_failed",
				fmt.Sprintf("start stdin fifo bridge: %v", err),
				"Check that the artifact directory is writable and supports FIFOs.",
			), nil
		}
	}

	currentRun, currentStderr, err = startRun(currentGen, args)
	if err != nil {
		closeSoftBridge()
		return buildFailureResult(
			spec, e.annotations, metadata, startTime, emitter,
			"startup_failed",
			err.Error(),
			"Check that the binary is installed and accessible.",
		), nil
	}
	if runtimePolicy.UsesPlainStdout() {
		runReadyForRestart = true
	}
	if runtimePolicy.SupportsSoftTimeoutWrapup() && sessionID != "" {
		runReadyForRestart = true
		restartReadyFromPredeclared = true
	}

	watchdogTicker := time.NewTicker(5 * time.Second)
	defer watchdogTicker.Stop()
	inboxTicker := time.NewTicker(250 * time.Millisecond)
	defer inboxTicker.Stop()
	var softTimer, hardTimer, checkpointTimer <-chan time.Time
	if softTimeout > 0 {
		softTimer = time.After(softTimeout)
	}
	if convergenceCheckpoint > 0 {
		checkpointDelay := time.Until(startTime.Add(convergenceCheckpoint))
		if checkpointDelay < 0 {
			checkpointDelay = 0
		}
		checkpointTimer = time.After(checkpointDelay)
	}
	for {
		select {
		case sig := <-signals:
			if sig.runGen != 0 && sig.runGen != currentGen {
				continue
			}
			processSignal(sig)
			if deliverSoftSteer() {
				continue
			}
			if restartRun(false) {
				continue
			}
			if forceBuildResult {
				goto buildResult
			}

		case procErr = <-currentRun.procDone:
			drainCurrentSignals(currentGen)
			if deliverSoftSteer() {
				continue
			}
			if forceBuildResult {
				closeSoftBridge()
				goto buildResult
			}
			<-currentRun.streamDone
			// FM-7: The scanner goroutine may have sent final signals (e.g. the
			// last EventResponse) AFTER drainCurrentSignals returned but before
			// streamDone closed.  Now that streamDone is closed the scanner is
			// guaranteed finished, so drain one more time to capture every signal.
			drainCurrentSignals(currentGen)
			enqueueInboxMessages()
			if len(pendingMessages) > 0 && restartRun(true) {
				continue
			}
			marked, abortPending, markErr := markDispatchFinalizingAfterSteerDrain(
				spec.DispatchID,
				enqueueInboxMessages,
				func() bool { return len(pendingMessages) > 0 },
				func() bool {
					cf := readControlFile(spec.ArtifactDir)
					return cf != nil && cf.Abort
				},
			)
			if markErr != nil {
				emitFinalizingWarning(emitter, markErr)
			}
			if abortPending {
				if setTerminal("failed") {
					_ = emitter.EmitError("abort_requested", "Abort requested via control file.")
					dispatchErr = dispatch.NewDispatchError("abort_requested", "Abort requested via ax steer abort.", "")
				}
				closeSoftBridge()
				goto buildResult
			}
			if !marked && len(pendingMessages) > 0 && restartRun(true) {
				continue
			}
			if !marked {
				markDispatchFinalizing(spec, "finalizing", emitter)
			}
			closeSoftBridge()
			goto buildResult

		case <-softTimer:
			softTimedOut = true
			_ = emitter.EmitTimeoutWarning(fmt.Sprintf("Soft timeout reached. Grace period: %ds.", spec.GraceSec))
			if runtimePolicy.SupportsSoftTimeoutWrapup() {
				_ = steer.WriteInbox(spec.ArtifactDir, "Soft timeout reached. Wrap up your current work, write any final artifacts to $AGENT_MUX_ARTIFACT_DIR, and return a summary of what you completed and what remains.")
			}
			if gracePeriod > 0 {
				softTimer = nil
				hardTimer = time.After(gracePeriod)
			} else {
				hardTimer = time.After(0)
			}

		case <-checkpointTimer:
			checkpointTimer = nil
			if !runtimePolicy.SupportsSoftTimeoutWrapup() || !e.adapter.SupportsResume() {
				checkpointFinal = true
				_ = emitter.EmitConvergenceCheckpoint(
					"unsupported",
					fmt.Sprintf("Convergence checkpoint reached, but engine %q has no supported resume-based wrap-up path; no message was delivered.", spec.Engine),
				)
				continue
			}
			checkpointQueued = true
			if len(pendingMessages) == 0 {
				steerPendingSince = time.Now()
			}
			pendingMessages = append(pendingMessages, pendingResumeMessage{
				text:   convergenceCheckpointMessage,
				origin: pendingResumeCheckpoint,
			})
			_ = emitter.EmitConvergenceCheckpoint("queued", convergenceCheckpointMessage)
			if restartRun(false) {
				continue
			}
			if forceBuildResult {
				goto buildResult
			}

		case <-hardTimer:
			setTerminal("timed_out")
			// FM-4: Use configured grace period instead of hardcoded 5s.
			// Floor at 10s so workers have time to flush final result events.
			hardGrace := spec.GraceSec
			if hardGrace < 10 {
				hardGrace = 10
			}
			_ = currentRun.proc.GracefulStop(hardGrace)
			<-currentRun.streamDone
			closeSoftBridge()
			goto buildResult

		case <-watchdogTicker.C:
			enqueueInboxMessages()
			if deliverSoftSteer() {
				continue
			}
			if restartRun(false) {
				continue
			}
			if forceBuildResult {
				goto buildResult
			}
			// Read control.json for mid-flight abort signals.
			if cf := readControlFile(spec.ArtifactDir); cf != nil {
				if cf.Abort && setTerminal("failed") {
					_ = emitter.EmitError("abort_requested", "Abort requested via control file.")
					dispatchErr = dispatch.NewDispatchError("abort_requested", "Abort requested via ax steer abort.", "")
					_ = currentRun.proc.GracefulStop(5)
					<-currentRun.streamDone
					goto buildResult
				}
			}

			mu.Lock()
			statusActivity := fmt.Sprintf("last activity %ds ago", int(time.Since(lastActivity).Seconds()))
			if activeCommand != "" {
				statusActivity = fmt.Sprintf("running: %s", truncate(activeCommand, 60))
			}
			statusToolsUsed := toolsUsedCount
			statusFilesChanged := filesChangedCount
			mu.Unlock()
			// Atomic status.json write for pull-based status.
			_ = writeRunningStatus(spec.ArtifactDir, spec.DispatchID, sessionID, startTime, statusActivity, statusToolsUsed, statusFilesChanged, stdinPipeReady)

		case <-inboxTicker.C:
			enqueueInboxMessages()
			if deliverSoftSteer() {
				continue
			}
			if restartRun(false) {
				continue
			}
			if forceBuildResult {
				goto buildResult
			}

		case <-ctx.Done():
			if setTerminal("interrupted") {
				_ = emitter.EmitError("interrupted", "Dispatch interrupted by caller cancellation.")
				_ = currentRun.proc.GracefulStop(5)
				<-currentRun.streamDone
				closeSoftBridge()
				goto buildResult
			}
		}
	}

buildResult:
	markDispatchFinalizing(spec, "finalizing", emitter)
	closeSoftBridge()
	stopHeartbeat()
	if checkpointQueued && !checkpointFinal {
		checkpointFinal = true
		_ = emitter.EmitConvergenceCheckpoint(
			"failure",
			"Dispatch ended before the queued convergence checkpoint message could be delivered.",
		)
	}

	durationMS := time.Since(startTime).Milliseconds()

	mu.Lock()
	state := terminalState
	response := lastResponse
	if response == "" {
		response = lastProgressText
	}
	if runtimePolicy.UsesPlainStdout() && currentRun != nil && currentRun.rawStdout != nil {
		response = currentRun.rawStdout.String()
	}
	errEvt := lastError
	tokens := totalTokens
	resolvedModel := actualModel
	turns := turnCount
	sid := sessionID
	act := activity
	haveFinalResponse := sawResponse
	mu.Unlock()

	if sid == "" {
		discoveredSessionID, err := discoverAdapterSessionID(e.adapter, spec)
		if err != nil {
			if emitter != nil {
				_ = emitter.EmitError("session_discovery_failed", fmt.Sprintf("Discover completed session ID: %v", err))
			}
		} else if discoveredSessionID != "" {
			sid = discoveredSessionID
			_ = dispatch.UpdateDispatchSessionID(spec.ArtifactDir, discoveredSessionID)
		}
	}

	if tokens == nil {
		tokens = &types.TokenUsage{}
	}
	// Use the adapter-resolved actual model when available (e.g. Gemini auto-routing
	// resolves "auto-gemini-3" to the real model from per-model stats). Fall back
	// to the spec model otherwise.
	model := spec.Model
	if resolvedModel != "" {
		model = resolvedModel
	}
	metadata = &types.DispatchMetadata{Engine: spec.Engine, Model: model, Effort: spec.Effort, Profile: e.annotations.Profile, Skills: append([]string(nil), e.annotations.Skills...), Tokens: tokens, Turns: turns}
	metadata.SessionID = sid

	switch state {
	case "timed_out":
		return finalizeTimedOut(spec, e.annotations, emitter, response, act, metadata, durationMS), nil

	case "failed":
		if dispatchErr != nil {
			return finalizeFailed(spec, e.annotations, emitter, response, act, metadata, durationMS, dispatchErr), nil
		}
		if errEvt == nil {
			if diagnosticErr := adapterFailureDiagnosis(e.adapter, adapterFailureContext(spec, state, response, currentStderr, currentRun, true, false)); diagnosticErr != nil {
				return finalizeFailed(spec, e.annotations, emitter, response, act, metadata, durationMS, diagnosticErr), nil
			}
		}
		return finalizeFailed(spec, e.annotations, emitter, response, act, metadata, durationMS, failureFromEventOrProcess(errEvt, currentRun.proc, currentStderr.String(), false, runtimePolicy.FailureContextMode)), nil

	case "interrupted":
		return finalizeFailed(spec, e.annotations, emitter, response, act, metadata, durationMS, dispatch.NewDispatchError("interrupted", "Dispatch interrupted by caller cancellation.", "")), nil

	default:
		if dispatchErr != nil {
			return finalizeFailed(spec, e.annotations, emitter, response, act, metadata, durationMS, dispatchErr), nil
		}
		emptyRequiredResponse := runtimePolicy.RequireNonEmptyResponse && strings.TrimSpace(response) == ""
		processFailed := procErr != nil
		if parseErrorCount > 0 && missingFinalResponse(response, haveFinalResponse) {
			code := "parse_error"
			if isGrokAdapter(e.adapter) {
				code = "output_parse_error"
			}
			return finalizeFailed(spec, e.annotations, emitter, response, act, metadata, durationMS, dispatch.NewDispatchError(
				code,
				fmt.Sprintf("Harness output contained %d parse error(s) and no final response could be trusted.", parseErrorCount),
				"",
			)), nil
		}
		if emptyRequiredResponse {
			if diagnosticErr := adapterFailureDiagnosis(e.adapter, adapterFailureContext(spec, state, response, currentStderr, currentRun, processFailed, true)); diagnosticErr != nil {
				return finalizeFailed(spec, e.annotations, emitter, response, act, metadata, durationMS, diagnosticErr), nil
			}
			return finalizeFailed(spec, e.annotations, emitter, response, act, metadata, durationMS, dispatch.NewDispatchError(
				"harness_empty_output",
				"Harness exited successfully but produced no stdout response.",
				"Ensure the adapter writes the final response to stdout, or disable the non-empty response policy for this engine.",
			)), nil
		}
		if isGrokAdapter(e.adapter) && !haveFinalResponse {
			return finalizeFailed(spec, e.annotations, emitter, response, act, metadata, durationMS, dispatch.NewDispatchError(
				"missing_final_response",
				"Grok exited without a terminal end event; progress text is not a final response.",
				"Retry the dispatch. If this repeats, inspect Grok private diagnostics and the raw event stream.",
			)), nil
		}
		if softTimedOut {
			if !runtimePolicy.SupportsSoftTimeoutWrapup() {
				return finalizeTimedOut(spec, e.annotations, emitter, response, act, metadata, durationMS), nil
			}
			return finalizeCompleted(spec, e.annotations, emitter, response, act, metadata, durationMS), nil
		}

		if streamScanErr != nil && procErr == nil {
			return finalizeFailed(spec, e.annotations, emitter, response, act, metadata, durationMS, dispatch.NewDispatchError("output_parse_error", fmt.Sprintf("Read harness event stream: %v", streamScanErr), "")), nil
		}

		if procErr != nil {
			if errEvt == nil {
				if diagnosticErr := adapterFailureDiagnosis(e.adapter, adapterFailureContext(spec, state, response, currentStderr, currentRun, true, false)); diagnosticErr != nil {
					return finalizeFailed(spec, e.annotations, emitter, response, act, metadata, durationMS, diagnosticErr), nil
				}
			}
			return finalizeFailed(spec, e.annotations, emitter, response, act, metadata, durationMS, failureFromEventOrProcess(errEvt, currentRun.proc, currentStderr.String(), true, runtimePolicy.FailureContextMode)), nil
		}
		return finalizeCompleted(spec, e.annotations, emitter, response, act, metadata, durationMS), nil
	}
}

func buildFailureResult(spec *types.DispatchSpec, annotations types.DispatchAnnotations, metadata *types.DispatchMetadata, startTime time.Time, emitter *event.Emitter, code, message, suggestion string) *types.DispatchResult {
	durationMS := time.Since(startTime).Milliseconds()
	markDispatchFinalizing(spec, "failed", emitter)
	if emitter != nil {
		_ = emitter.EmitDispatchEnd("failed", durationMS)
	}
	result := dispatch.BuildFailedResult(spec, "", dispatch.NewDispatchError(code, message, suggestion), emptyActivity(), metadata, durationMS)
	persistDispatchRecord(spec, annotations, result, "", emitter)
	return result
}

func markDispatchFinalizing(spec *types.DispatchSpec, status string, emitter *event.Emitter) {
	if spec == nil || strings.TrimSpace(spec.DispatchID) == "" {
		return
	}
	if err := dispatch.MarkDispatchFinalizing(spec.DispatchID, status); err != nil {
		emitFinalizingWarning(emitter, err)
	}
}

func markDispatchFinalizingAfterSteerDrain(dispatchID string, drainInbox func(), hasPendingInbox func() bool, hasAbortControl func() bool) (marked, abortPending bool, err error) {
	marked, err = dispatch.MarkDispatchFinalizingIf(dispatchID, "finalizing", func() bool {
		if drainInbox != nil {
			drainInbox()
		}
		if hasAbortControl != nil {
			abortPending = hasAbortControl()
		}
		if abortPending {
			return true
		}
		return hasPendingInbox == nil || !hasPendingInbox()
	})
	return marked, abortPending, err
}

func emitFinalizingWarning(emitter *event.Emitter, err error) {
	if emitter == nil || err == nil {
		return
	}
	_ = emitter.Emit(event.Event{
		Type:      "warning",
		ErrorCode: "persist_finalizing_failed",
		Message:   fmt.Sprintf("Persist dispatch finalizing state: %v", err),
	})
}

func emptyActivity() *types.DispatchActivity {
	return &types.DispatchActivity{FilesChanged: []string{}, FilesRead: []string{}, CommandsRun: []string{}, ToolCalls: []string{}}
}

func finalizeCompleted(spec *types.DispatchSpec, annotations types.DispatchAnnotations, emitter *event.Emitter, response string, activity *types.DispatchActivity, metadata *types.DispatchMetadata, durationMS int64) *types.DispatchResult {
	result := dispatch.BuildCompletedResult(spec, response, activity, metadata, durationMS)
	// FM-15: Write status.json AFTER persistDispatchRecord so pollers
	// never see "completed" before the store record exists.
	persistDispatchRecord(spec, annotations, result, response, emitter)
	_ = dispatch.WriteStatusJSON(spec.ArtifactDir, dispatch.LiveStatus{
		State:          "completed",
		ElapsedS:       int(durationMS / 1000),
		LastActivity:   "done",
		ToolsUsed:      len(activity.ToolCalls),
		FilesChanged:   len(activity.FilesChanged),
		StdinPipeReady: false,
		DispatchID:     spec.DispatchID,
		SessionID:      metadataSessionID(metadata),
	})
	emitResponseTruncated(emitter, result)
	if emitter != nil {
		_ = emitter.EmitDispatchEnd("completed", durationMS)
	}
	return result
}

func finalizeTimedOut(spec *types.DispatchSpec, annotations types.DispatchAnnotations, emitter *event.Emitter, response string, activity *types.DispatchActivity, metadata *types.DispatchMetadata, durationMS int64) *types.DispatchResult {
	result := dispatch.BuildTimedOutResult(spec, response, fmt.Sprintf("Soft timeout at %ds, hard kill after %ds grace.", spec.TimeoutSec, spec.GraceSec), activity, metadata, durationMS)
	// FM-15: Write status.json AFTER persistDispatchRecord.
	persistDispatchRecord(spec, annotations, result, response, emitter)
	_ = dispatch.WriteStatusJSON(spec.ArtifactDir, dispatch.LiveStatus{
		State:          "timed_out",
		ElapsedS:       int(durationMS / 1000),
		LastActivity:   "timed_out",
		ToolsUsed:      len(activity.ToolCalls),
		FilesChanged:   len(activity.FilesChanged),
		StdinPipeReady: false,
		DispatchID:     spec.DispatchID,
		SessionID:      metadataSessionID(metadata),
	})
	emitResponseTruncated(emitter, result)
	if emitter != nil {
		_ = emitter.EmitDispatchEnd("timed_out", durationMS)
	}
	return result
}

func finalizeFailed(spec *types.DispatchSpec, annotations types.DispatchAnnotations, emitter *event.Emitter, response string, activity *types.DispatchActivity, metadata *types.DispatchMetadata, durationMS int64, dispErr *types.DispatchError) *types.DispatchResult {
	// FM-9: Pass accumulated response to BuildFailedResult so partial work is preserved.
	result := dispatch.BuildFailedResult(spec, response, dispErr, activity, metadata, durationMS)
	dispErr.PartialArtifacts = result.Artifacts
	// FM-15: Write status.json AFTER persistDispatchRecord.
	persistDispatchRecord(spec, annotations, result, response, emitter)
	_ = dispatch.WriteStatusJSON(spec.ArtifactDir, dispatch.LiveStatus{
		State:          "failed",
		ElapsedS:       int(durationMS / 1000),
		LastActivity:   "failed",
		ToolsUsed:      len(activity.ToolCalls),
		FilesChanged:   len(activity.FilesChanged),
		StdinPipeReady: false,
		DispatchID:     spec.DispatchID,
		SessionID:      metadataSessionID(metadata),
	})
	emitResponseTruncated(emitter, result)
	if emitter != nil {
		_ = emitter.EmitDispatchEnd("failed", durationMS)
	}
	return result
}

func emitResponseTruncated(emitter *event.Emitter, result *types.DispatchResult) {
	if emitter == nil || result == nil || !result.ResponseTruncated || result.FullOutputPath == nil {
		return
	}
	_ = emitter.EmitResponseTruncated(*result.FullOutputPath)
}

func persistDispatchRecord(spec *types.DispatchSpec, annotations types.DispatchAnnotations, result *types.DispatchResult, responseText string, emitter *event.Emitter) {
	if spec == nil || result == nil {
		return
	}

	startedAt, endedAt := dispatchWindow(spec.ArtifactDir, result.DurationMS)
	if err := dispatch.WritePersistentResult(spec, annotations, result, responseText, startedAt, endedAt); err != nil {
		if emitter != nil {
			_ = emitter.Emit(event.Event{
				Type:      "warning",
				ErrorCode: "persist_result_failed",
				Message:   fmt.Sprintf("Persist dispatch result: %v", err),
			})
		}
	}
}

func dispatchWindow(artifactDir string, durationMS int64) (string, string) {
	meta, err := dispatch.ReadDispatchMeta(artifactDir)
	if err == nil && meta != nil {
		startedAt := strings.TrimSpace(meta.StartedAt)
		endedAt := strings.TrimSpace(meta.EndedAt)
		if startedAt != "" || endedAt != "" {
			if startedAt == "" && endedAt != "" {
				startedAt = backfillStartedAt(endedAt, durationMS)
			}
			if endedAt == "" && startedAt != "" {
				if started, parseErr := time.Parse(time.RFC3339, startedAt); parseErr == nil {
					endedAt = started.Add(time.Duration(durationMS) * time.Millisecond).Format(time.RFC3339)
				}
			}
			return startedAt, endedAt
		}
	}

	ended := time.Now().UTC()
	return ended.Add(-time.Duration(durationMS) * time.Millisecond).Format(time.RFC3339), ended.Format(time.RFC3339)
}

func backfillStartedAt(endedAt string, durationMS int64) string {
	ended, err := time.Parse(time.RFC3339, endedAt)
	if err != nil {
		return ""
	}
	return ended.Add(-time.Duration(durationMS) * time.Millisecond).Format(time.RFC3339)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			return value
		}
	}
	return ""
}

func failureFromEventOrProcess(errEvt *types.HarnessEvent, proc *supervisor.Process, stderr string, includeExitPrefix bool, failureContext types.AdapterFailureContextMode) *types.DispatchError {
	if errEvt != nil {
		return dispatch.NewDispatchError(errEvt.ErrorCode, errEvt.Text, "")
	}
	exitCode := proc.ExitCode()
	base := "Process failed."
	if includeExitPrefix {
		base = fmt.Sprintf("Exit code %d.", exitCode)
	}
	tail := ""
	if failureContext != types.AdapterFailureContextPrivateDiagnostics && strings.TrimSpace(stderr) != "" {
		lines := strings.Split(stderr, "\n")
		if len(lines) > 5 {
			lines = lines[len(lines)-5:]
		}
		tail = strings.Join(lines, "\n")
	}
	if tail != "" {
		if includeExitPrefix {
			base += " stderr: " + tail
		} else {
			base = fmt.Sprintf("Exit code %d. stderr: %s", exitCode, tail)
		}
	}
	code := "process_killed"
	// Primary: use WaitStatus to detect signal termination (Go returns -1 for
	// ExitCode on signaled processes, so the exit code alone is unreliable).
	if signaled, sig := proc.WasSignaled(); signaled {
		if sig == 9 || sig == 15 { // SIGKILL or SIGTERM
			code = "killed_by_user"
		}
	} else if exitCode == 137 || exitCode == 143 {
		// Fallback: shell wrappers may translate signals to 128+signal exit codes.
		code = "killed_by_user"
	}
	return dispatch.NewDispatchError(code, base, "")
}

func adapterFailureContext(spec *types.DispatchSpec, terminalState string, response string, stderr *strings.Builder, run *runHandle, processFailed bool, emptyRequiredResponse bool) types.AdapterFailureDiagnosticContext {
	stderrText := ""
	if stderr != nil {
		stderrText = stderr.String()
	}
	exitCode := 0
	if run != nil && run.proc != nil {
		exitCode = run.proc.ExitCode()
	}
	return types.AdapterFailureDiagnosticContext{
		Spec:                  spec,
		TerminalState:         terminalState,
		Response:              response,
		Stderr:                stderrText,
		ExitCode:              exitCode,
		ProcessFailed:         processFailed,
		EmptyRequiredResponse: emptyRequiredResponse,
	}
}

func adapterFailureDiagnosis(adapter types.HarnessAdapter, ctx types.AdapterFailureDiagnosticContext) *types.DispatchError {
	diagnoser, ok := adapter.(types.AdapterFailureDiagnoser)
	if !ok {
		return nil
	}
	diagnosis := diagnoser.DiagnoseFailure(ctx)
	if diagnosis == nil || strings.TrimSpace(diagnosis.Code) == "" {
		return nil
	}
	return dispatch.NewDispatchError(strings.TrimSpace(diagnosis.Code), diagnosis.Message, diagnosis.Suggestion)
}

func appendUnique(slice []string, item string) []string {
	if item == "" {
		return slice
	}
	for _, s := range slice {
		if s == item {
			return slice
		}
	}
	return append(slice, item)
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

func missingFinalResponse(response string, sawResponse bool) bool {
	if !sawResponse {
		return true
	}
	return strings.TrimSpace(response) == ""
}

// controlFile is the steering control structure read from control.json.
type controlFile struct {
	Abort     bool      `json:"abort,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// readControlFile reads control.json from artifact dir. Returns nil on miss (no alloc).
func readControlFile(artifactDir string) *controlFile {
	data, err := os.ReadFile(filepath.Join(artifactDir, "control.json"))
	if err != nil {
		return nil
	}
	var cf controlFile
	if err := json.Unmarshal(data, &cf); err != nil {
		return nil
	}
	return &cf
}

func intEngineOpt(spec *types.DispatchSpec, key string, fallback int) int {
	if spec == nil || spec.EngineOpts == nil {
		return fallback
	}
	switch v := spec.EngineOpts[key].(type) {
	case int:
		if v > 0 {
			return v
		}
	case float64:
		if v > 0 {
			return int(v)
		}
	case string:
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

// formatSteerMessage detects [NUDGE] or [REDIRECT] prefixes on inbox messages
// and reformats them with appropriate framing for the resume cycle.
// Messages without a recognized prefix pass through unchanged.
func formatSteerMessage(message string) string {
	if strings.HasPrefix(message, "[REDIRECT] ") {
		body := strings.TrimPrefix(message, "[REDIRECT] ")
		return strings.TrimRight(string(adapter.FormatSoftSteerInput("redirect", body)), "\n")
	}
	if strings.HasPrefix(message, "[NUDGE] ") {
		body := strings.TrimPrefix(message, "[NUDGE] ")
		return strings.TrimRight(string(adapter.FormatSoftSteerInput("nudge", body)), "\n")
	}
	return message
}

func startSoftStdinBridge(artifactDir string, signals chan<- loopSignal) (*softStdinBridge, error) {
	path := steer.Path(artifactDir)
	if err := steer.Create(path); err != nil {
		return nil, err
	}
	readFile, err := steer.OpenReadNonblock(path)
	if err != nil {
		_ = steer.Remove(path)
		return nil, err
	}
	keepaliveFile, err := steer.OpenWriteNonblock(path)
	if err != nil {
		_ = readFile.Close()
		_ = steer.Remove(path)
		return nil, err
	}
	bridge := &softStdinBridge{
		path:          path,
		readFile:      readFile,
		keepaliveFile: keepaliveFile,
	}
	go scanSoftStdinFIFO(readFile, signals)
	return bridge, nil
}

func (b *softStdinBridge) close() error {
	if b == nil {
		return nil
	}
	var errs []error
	if b.readFile != nil {
		if err := b.readFile.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			errs = append(errs, err)
		}
	}
	if b.keepaliveFile != nil {
		if err := b.keepaliveFile.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			errs = append(errs, err)
		}
	}
	if err := steer.Remove(b.path); err != nil && !errors.Is(err, steer.ErrUnsupported) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func scanSoftStdinFIFO(r io.Reader, signals chan<- loopSignal) {
	reader := bufio.NewReader(r)
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			if errors.Is(err, os.ErrClosed) {
				return
			}
			var pathErr *os.PathError
			if errors.As(err, &pathErr) && errors.Is(pathErr.Err, syscall.EAGAIN) {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			if errors.Is(err, syscall.EAGAIN) {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			if len(line) == 0 {
				signals <- loopSignal{kind: loopSignalScanError, err: err}
				return
			}
		}
		line = bytesTrimSpace(line)
		if len(line) == 0 {
			continue
		}
		req, decodeErr := adapter.DecodeSoftSteerEnvelope(line)
		if decodeErr != nil {
			signals <- loopSignal{kind: loopSignalParseError, err: decodeErr}
			continue
		}
		signals <- loopSignal{kind: loopSignalSoftSteer, steer: req}
	}
}

func deliverSoftSteer(run *runHandle, req adapter.CodexSoftSteerEnvelope) error {
	if run == nil || run.stdinPipe == nil {
		// codex ≥0.121 has no writable child stdin — see ErrSoftSteerUnsupported.
		return ErrSoftSteerUnsupported
	}
	_, err := run.stdinPipe.Write(adapter.FormatSoftSteerInput(req.Action, req.Message))
	return err
}

func writeRunningStatus(artifactDir, dispatchID, sessionID string, startTime time.Time, lastActivity string, toolsUsed, filesChanged int, stdinPipeReady bool) error {
	return dispatch.WriteStatusJSON(artifactDir, dispatch.LiveStatus{
		State:          "running",
		ElapsedS:       int(time.Since(startTime).Seconds()),
		LastActivity:   lastActivity,
		ToolsUsed:      toolsUsed,
		FilesChanged:   filesChanged,
		StdinPipeReady: stdinPipeReady,
		DispatchID:     dispatchID,
		SessionID:      sessionID,
	})
}

func persistObservedSession(artifactDir, dispatchID string, startTime time.Time, sessionID, lastActivity string, toolsUsed, filesChanged int, stdinPipeReady bool) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	_ = dispatch.UpdateDispatchSessionID(artifactDir, sessionID)
	_ = writeRunningStatus(artifactDir, dispatchID, sessionID, startTime, lastActivity, toolsUsed, filesChanged, stdinPipeReady)
}

func discoverAdapterSessionID(adapter types.HarnessAdapter, spec *types.DispatchSpec) (string, error) {
	discoverer, ok := adapter.(types.AdapterSessionDiscoverer)
	if !ok {
		return "", nil
	}
	sessionID, err := discoverer.DiscoverSessionID(spec)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(sessionID), nil
}

func prepareAdapter(adapter types.HarnessAdapter, spec *types.DispatchSpec) (string, error) {
	preparer, ok := adapter.(types.AdapterPreparer)
	if !ok {
		return "", nil
	}
	result, err := preparer.Prepare(spec)
	if err != nil {
		return "", err
	}
	if result == nil {
		return "", nil
	}
	return strings.TrimSpace(result.SessionID), nil
}

func adapterPrepareFailureDispatchError(engine string, err error) (code, message, hint string) {
	var prepareErr *types.AdapterPrepareError
	if errors.As(err, &prepareErr) && prepareErr != nil && strings.TrimSpace(prepareErr.Code) != "" {
		message = strings.TrimSpace(prepareErr.Message)
		if message == "" && prepareErr.Err != nil {
			message = strings.TrimSpace(prepareErr.Err.Error())
		}
		return strings.TrimSpace(prepareErr.Code), message, strings.TrimSpace(prepareErr.Hint)
	}
	return "adapter_prepare_failed",
		fmt.Sprintf("Prepare %s adapter artifacts: %v", engine, err),
		"Inspect adapter-owned private diagnostics in the artifact directory, fix the preparation failure, then retry."
}

func buildAdapterEnvironment(parent []string, policy types.AdapterEnvironmentPolicy, base []string, adapterEnv []string) []string {
	env := make([]string, 0, len(parent)+len(base)+len(adapterEnv))
	switch policy.Mode {
	case types.AdapterEnvironmentAllowlist:
		for _, entry := range parent {
			name, ok := envEntryName(entry)
			if !ok || !envNameMatchesAny(name, policy.Allowlist) || envNameMatchesAny(name, policy.Unset) {
				continue
			}
			env = append(env, entry)
		}
	default:
		for _, entry := range parent {
			name, ok := envEntryName(entry)
			if ok && envNameMatchesAny(name, policy.Unset) {
				continue
			}
			env = append(env, entry)
		}
	}
	env = append(env, base...)
	env = append(env, adapterEnv...)
	return env
}

func envEntryName(entry string) (string, bool) {
	if entry == "" {
		return "", false
	}
	idx := strings.IndexByte(entry, '=')
	if idx <= 0 {
		return "", false
	}
	return entry[:idx], true
}

func envNameMatchesAny(name string, patterns []string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		if strings.HasSuffix(pattern, "*") {
			if strings.HasPrefix(name, strings.TrimSuffix(pattern, "*")) {
				return true
			}
			continue
		}
		if name == pattern {
			return true
		}
	}
	return false
}

func metadataSessionID(metadata *types.DispatchMetadata) string {
	if metadata == nil {
		return ""
	}
	return strings.TrimSpace(metadata.SessionID)
}

func bytesTrimSpace(line []byte) []byte {
	return []byte(strings.TrimSpace(string(line)))
}
