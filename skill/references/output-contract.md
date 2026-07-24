# Output Contract

JSON schemas for dispatch results, preview, async ack, lifecycle commands, and
structured errors.

---

## DispatchResult JSON

Normal dispatch writes one `DispatchResult` object to `stdout`.

```json
{
  "schema_version": 1,
  "status": "completed",
  "dispatch_id": "01KM...",
  "response": "Worker response text",
  "response_truncated": false,
  "full_output": null,
  "handoff_summary": "Short summary for handoff",
  "artifacts": ["/tmp/agent-mux-501/01KM.../notes.md"],
  "activity": {
    "files_changed": ["src/parser.go"],
    "files_read": ["src/types.go"],
    "commands_run": ["go test ./..."],
    "tool_calls": ["Edit", "Bash"]
  },
  "metadata": {
    "engine": "codex",
    "model": "gpt-5.4",
    "effort": "high",
    "profile": "planner",
    "skills": ["agent-mux"],
    "tokens": {
      "input": 1234,
      "output": 567,
      "reasoning": 89
    },
    "turns": 3,
    "cost_usd": 0,
    "session_id": "thread_..."
  },
  "duration_ms": 84231
}
```

### Status values

| `status` | Meaning |
|----------|---------|
| `completed` | Worker exited cleanly |
| `timed_out` | Soft timeout fired, grace expired, worker was stopped |
| `failed` | Validation error, startup problem, hook denial, signal kill, or adapter failure |

### Top-level fields

| Field | Type | Notes |
|-------|------|-------|
| `schema_version` | int | Always `1` |
| `status` | string | `completed`, `timed_out`, `failed` |
| `dispatch_id` | string | Dispatch ID |
| `response` | string | Final response text |
| `response_truncated` | bool | Compatibility field; current result path keeps the full response inline |
| `full_output` | string/null | Compatibility field; currently `null` in normal results |
| `full_output_path` | string/null | Deprecated compatibility stub; omitted or `null` |
| `handoff_summary` | string | Extracted from `## Summary` or `## Handoff`, else truncated response text |
| `artifacts` | string[] | Bounded paths to non-internal files from the artifact dir |
| `artifacts_total` | int | Present only when the public inventory exceeds the path cap |
| `artifacts_truncated` | bool | Present as `true` when additional public files remain under the artifact root |
| `partial` | bool | Present on timed-out runs |
| `recoverable` | bool | Present on timed-out runs |
| `reason` | string | Reason for non-completed status |
| `error` | object/null | Present on failed runs |
| `activity` | object | Files, commands, and tools observed |
| `metadata` | object | Engine, requested model, canonical requested effort, tokens, session info |
| `duration_ms` | int64 | End-to-end duration |

For 100 or fewer public files, `artifacts` keeps its existing complete array and the two inventory metadata keys are omitted. Larger inventories contain at most 100 deterministic paths, `artifacts_total`, and `artifacts_truncated: true`. Private provider files are excluded before counting, and recovery retains the artifact root even when a path is not in the bounded view.

### DispatchError

Present when `status` is `failed`.

```json
{
  "code": "engine_not_found",
  "message": "Engine \"bogus\" not found.",
  "hint": "Valid engines: [agy, claude, codex, gemini, grok]",
  "example": "",
  "retryable": true,
  "partial_artifacts": []
}
```

| Field | Type | Notes |
|-------|------|-------|
| `code` | string | Machine-readable error code |
| `message` | string | Human-readable message |
| `hint` | string | Suggested corrective action |
| `example` | string | Example invocation when available |
| `retryable` | bool | Whether retry may succeed |
| `partial_artifacts` | string[] | Bounded public artifact paths observed before failure; top-level count/truncation metadata indicates omitted paths |

### DispatchActivity

| Field | Type |
|-------|------|
| `files_changed` | string[] |
| `files_read` | string[] |
| `commands_run` | string[] |
| `tool_calls` | string[] |

### DispatchMetadata

| Field | Type | Notes |
|-------|------|-------|
| `engine` | string | Engine used |
| `model` | string | Model used |
| `effort` | string | Canonical requested effort forwarded by agent-mux |
| `profile` | string | Profile name (from `DispatchAnnotations`) |
| `skills` | string[] | Injected skill names |

| `tokens` | object | Token usage |
| `turns` | int | Conversation turns |
| `cost_usd` | float | Estimated cost |
| `session_id` | string | Harness session ID |

Engine caveat: agy and Grok do not expose structured activity, token, cache, or cost telemetry through agent-mux. For those engines, expect empty activity arrays, zero/omitted token fields, and `cost_usd: 0`. Agy multimodal/image outputs are verified through final artifact scanning or named files, not through tool/file events. Grok session IDs are exact UUIDs for agent-mux resume, but agent-mux does not claim GAAL-native Grok session indexing.

### Grok Worker Report Sidecar

Grok's default result contract remains text in `response` from headless streaming JSON. The v1.5 structured report path is opt-in: callers set AgentMUX-owned `engine_opts` value `grok-worker-report-schema=agent-mux.worker-report.v1`; AgentMUX keeps the prompt in a private prompt-file sidecar and passes the worker-report schema through `--json-schema`. Raw native `prompt-json` and `json-schema` options are rejected as caller input. The path is fake-covered and live-smoke-proven on Grok CLI 0.2.93 for bounded text-only worker reports, but it does not imply media, search, tools, ACP, MCP, plugins, memory, or native subagents.

When v1.5 report mode succeeds, `response` is a rendered Done/Found/Evidence/Blocked/Next summary and public artifacts include sanitized canonical `worker_report.json`:

```json
{
  "schema": "agent-mux.worker-report.v1",
  "status": "done",
  "summary": "One sentence summary.",
  "done": ["Concrete completed change or conclusion."],
  "found": ["Important fact, constraint, or surprise."],
  "evidence": [{"kind": "command", "value": "go test ./...", "result": "passed"}],
  "blocked": [],
  "next": ["Useful next gate, if any."],
  "files_changed": ["src/parser.go"],
  "artifacts": ["worker_report.json"],
  "verification": [{"command": "go test ./...", "status": "passed", "output_summary": "ok"}]
}
```

`worker_report.json` is an AgentMUX-owned public artifact after validation and redaction. It is not raw model output. Token-like strings, private Grok filenames, and unsafe paths are removed or redacted before the sidecar is written. `grok_prompt.md`, `grok_resume_*.md`, Grok debug/session files, traces, exports, auth/config, and model caches remain private and should not appear in `artifacts` or recovery prompts.

`WorkerReportV1.status` is task-semantic (`done`, `partial`, `blocked`, or `failed`). It does not replace top-level `DispatchResult.status`, which remains transport-semantic (`completed`, `timed_out`, or `failed`). A completed Grok transport can therefore contain a worker report whose task status is `blocked` or `failed`; machine consumers that opt into report mode should inspect `worker_report.json`.

### TokenUsage

| Field | Type | Notes |
|-------|------|-------|
| `input` | int | Input tokens |
| `output` | int | Output tokens |
| `reasoning` | int | Codex reasoning tokens when available |
| `cache_read` | int | Claude cache-read or Codex cached-input tokens when available |
| `cache_write` | int | Claude cache-write tokens when available |

---

## Async Ack

When `--async` is set, stdout receives:

```json
{
  "schema_version": 1,
  "kind": "async_started",
  "dispatch_id": "01KMY...",
  "artifact_dir": "/tmp/agent-mux-501/01KMY.../"
}
```

By the time this ack is emitted:

- `~/.agent-mux/dispatches/<id>/meta.json` already exists (via `RegisterDispatchSpec`)
- `host.pid` is on disk and fsynced
- `status.json` is on disk (state `running`, last_activity `initializing`)

NOT guaranteed before ack:

- `_dispatch_ref.json` — written later during engine startup

Consumers that run immediately after ack should use durable `meta.json` or the
ack fields rather than assuming `_dispatch_ref.json` exists.

---

## Preview Output

`agent-mux preview` returns the resolved dispatch shape without executing.

```json
{
  "schema_version": 1,
  "kind": "preview",
  "dispatch_spec": {
    "dispatch_id": "01KM...",
    "engine": "codex",
    "model": "gpt-5.4",
    "effort": "high",
    "cwd": "/repo",
    "context_file": "/tmp/brief.md",
    "artifact_dir": "/tmp/agent-mux-501/01KM.../",
    "timeout_sec": 900,
    "grace_sec": 450,
    "convergence_checkpoint_sec": 600,
    "max_depth": 2,
    "depth": 0,
    "full_access": true
  },
  "result_metadata": {
    "profile": "planner",
    "skills": ["agent-mux"]
  },
  "prompt": {
    "excerpt": "First 280 chars of prompt...",
    "chars": 1500,
    "truncated": true,
    "system_prompt_chars": 200
  },
  "control": {
    "control_record": "/Users/alice/.agent-mux/dispatches/01KM.../meta.json",
    "artifact_dir": "/tmp/agent-mux-501/01KM.../"
  },
  "prompt_preamble": [
    "Relevant context from the coordinator is at $AGENT_MUX_CONTEXT. Read it before starting.",
    "$AGENT_MUX_ARTIFACT_DIR is for durable deliverables worth recovering. Use mktemp -d for large scratch data, caches, indexes, mirrors, and downloads unless they are themselves requested deliverables."
  ],
  "warnings": [],
  "confirmation_required": false
}
```

Notes:

- `control.control_record` points at the durable `meta.json`
- `prompt_preamble` is derived from `context_file` and `artifact_dir`
- `warnings` is currently emitted as an empty array

---

## Persistent Store Shapes

All durable records live in `~/.agent-mux/dispatches/<id>/`.

Do not conflate this durable store with the runtime artifact directory.
The durable store contains `meta.json` and, after terminal completion,
`result.json`. Runtime/live files such as `status.json`, `events.jsonl`,
`host.pid`, `inbox.md`, and `_dispatch_ref.json` live under the dispatch
artifact directory, not as primary durable records in
`~/.agent-mux/dispatches/<id>/`. `meta.json` records the artifact directory
path so callers can bridge from the durable store to runtime artifacts.

### meta.json

Persistent dispatch metadata is written to `meta.json`.

```json
{
  "dispatch_id": "01KM...",
  "session_id": "thread_...",
  "engine": "codex",
  "model": "gpt-5.4",
  "effort": "high",
  "profile": "planner",
  "cwd": "/repo",
  "artifact_dir": "/tmp/agent-mux-501/01KM.../",
  "started_at": "2026-04-03T10:30:00Z",
  "timeout_sec": 900,
  "grace_sec": 450,
  "convergence_checkpoint_sec": 600,
  "prompt_hash": "sha256:deadbeefcafebabe"
}
```

### result.json

`result.json` stores the `DispatchResult` plus a small persistence envelope:

| Field | Type |
|-------|------|
| `started_at` | string |
| `ended_at` | string |
| `artifact_dir` | string |
| `cwd` | string |
| `engine` | string |
| `model` | string |
| `profile` | string |
| `effort` | string |
| `session_id` | string |
| `response_chars` | int |
| `timeout_sec` | int |
| `grace_sec` | int |
| `convergence_checkpoint_sec` | int |

---

## Lifecycle JSON

### DispatchRecord

`list --json` emits one `DispatchRecord` per line. `status --json` returns a
`DispatchRecord` for completed records and `LiveStatus` for live records. A dead
live host can be synthesized as `orphaned`.

```json
{
  "id": "01KM...",
  "session_id": "thread_...",
  "status": "completed",
  "engine": "codex",
  "model": "gpt-5.4",
  "started": "2026-04-03T10:30:00Z",
  "ended": "2026-04-03T10:45:00Z",
  "duration_ms": 900000,
  "cwd": "/repo",
  "truncated": false,
  "response_chars": 1234,
  "artifact_dir": "/tmp/agent-mux-501/01KM.../",
  "effort": "high",
  "profile": "planner",
  "timeout_sec": 900,
  "grace_sec": 450,
  "convergence_checkpoint_sec": 600
}
```

`truncated` currently mirrors the compatibility truncation field and is
normally `false`.

### result --json and wait --json

`result --json` emits compact lifecycle JSON:

```json
{
  "dispatch_id": "01KM...",
  "session_id": "thread_...",
  "response": "Worker response text",
  "status": "completed"
}
```

`wait --json` emits that same shape only after `result.json` exists. If no
result appears and timeout or dead-host checks fire, `wait` emits
`{"kind":"error","error":{...}}`. If live status is explicitly `orphaned`, it
emits raw `LiveStatus` and exits 1.

Possible extra fields:

- `kill_reason`: added for failed runs when agent-mux can identify a
  kill-related event (killed_by_user, signal_killed, etc.) from `events.jsonl`
  or status metadata. Present only when `status` is `failed`.
- `session_id`: harness session ID when available

### result --json --artifacts

```json
{
  "dispatch_id": "01KM...",
  "artifact_dir": "/tmp/agent-mux-501/01KM.../",
  "artifacts": ["/tmp/agent-mux-501/01KM.../notes.md"]
}
```

### inspect --json

```json
{
  "dispatch_id": "01KM...",
  "session_id": "thread_...",
  "record": { "...": "DispatchRecord" },
  "response": "Worker response text",
  "artifact_dir": "/tmp/agent-mux-501/01KM.../",
  "artifacts": ["/tmp/agent-mux-501/01KM.../notes.md"],
  "meta": { "...": "DispatchMeta" }
}
```

`meta` is included when agent-mux can resolve dispatch metadata from the
artifact dir via `_dispatch_ref.json`.

---

## Live Status

`<artifact_dir>/status.json` is the pull-based live status file.

```json
{
  "state": "running",
  "elapsed_s": 45,
  "last_activity": "tool:Edit",
  "tools_used": 12,
  "files_changed": 3,
  "stdin_pipe_ready": false,
  "ts": "2026-04-03T10:30:45Z",
  "dispatch_id": "01KMY...",
  "session_id": "thread_..."
}
```

| Field | Type | Notes |
|-------|------|-------|
| `state` | string | `running`, `completed`, `failed`, `timed_out` |
| `elapsed_s` | int | Seconds since start |
| `last_activity` | string | Most recent activity summary |
| `tools_used` | int | Tool-call count |
| `files_changed` | int | File-write count |
| `stdin_pipe_ready` | bool | true only when a soft-stdin bridge is active; current Codex and agy runs keep it false |
| `ts` | string | Timestamp of this status snapshot |
| `dispatch_id` | string | Dispatch ID |
| `session_id` | string | Harness session ID |

`status` may report `orphaned` when it reads `status.json` and finds a dead
`host.pid`.

---

## Signal Ack

`agent-mux --signal <id> "message"` returns this acknowledgement when the target engine supports resume-based inbox delivery:

```json
{
  "status": "ok",
  "dispatch_id": "01KM...",
  "artifact_dir": "/tmp/agent-mux-501/01KM.../",
  "message": "Signal delivered to inbox"
}
```

Failure shape:

```json
{
  "status": "error",
  "dispatch_id": "01KM...",
  "message": "...",
  "error": {
    "code": "recovery_failed",
    "message": "...",
    "hint": "...",
    "example": "",
    "retryable": false
  }
}
```

Terminal steering and signal attempts use the shared structured error shape:

```json
{
  "kind": "error",
  "action": "signal",
  "dispatch_id": "01KM...",
  "dispatch_status": "timed_out",
  "error": {
    "code": "dispatch_terminal",
    "message": "Dispatch \"01KM...\" is already terminal with status \"timed_out\"; signal cannot affect it.",
    "hint": "Recover the timed-out work in a new dispatch; terminal dispatches cannot be steered.",
    "example": "agent-mux -P=<profile> --recover=01KM... --cwd <cwd> \"Continue from the existing edits...\"",
    "retryable": false
  }
}
```

Known profile and cwd metadata replace the placeholders. Completed dispatches point to `result`; failed and orphaned dispatches point to inspection/rerun guidance.

---

## Events

`events.jsonl` is NDJSON. Event records always include:

- `schema_version`
- `type`
- `dispatch_id`
- `ts`

Common event types:

| Type | Key fields |
|------|------------|
| `dispatch_start` | `engine`, `model`, `effort`, `timeout_sec`, `grace_sec`, `convergence_checkpoint_sec`, `cwd` |
| `dispatch_end` | `status`, `duration_ms` |
| `heartbeat` | `elapsed_s`, `interval_s`, `last_activity` |
| `tool_start` / `tool_end` | `tool`, `args`, `duration_ms` |
| `file_write` / `file_read` | `path` |
| `command_run` | `command` |
| `progress` | `message` |
| `timeout_warning` | `message` |
| `convergence_checkpoint` | `status` (`queued`, `delivered`, `unsupported`, or `failure`), `message` |
| `error` | `error_code`, `message` |
| `info` | `error_code`, `message` |
| `coordinator_inject` | `message` |
| `warning` | `error_code`, `message` |
| `steer_deferred` / `steer_forced` | `message`, `command` |

`response_truncated` remains in the event schema for compatibility but is
currently inactive because response truncation is a deprecated stub.

Default stderr mode is quiet; use `--stream` for the full event stream.

---

## Error Codes

| Code | Retryable | Meaning |
|------|-----------|---------|
| `abort_requested` | no | Dispatch aborted via steer or `control.json` |
| `artifact_dir_unwritable` | no | Cannot create or write artifact/persistence paths |
| `binary_not_found` | no | Harness binary not found on PATH |
| `cancelled` | no | Dispatch cancelled at confirmation |
| `config_error` | yes | Config, profile, or control-path problem |
| `engine_not_found` | yes | Unknown engine |
| `event_denied` | no | Hook denied a harness event |
| `internal_error` | no | Internal invariant failure |
| `interrupted` | no | Context cancelled or signal received |
| `invalid_args` | yes | Invalid arguments |
| `invalid_input` | yes | Input validation failed |
| `killed_by_user` | no | Process terminated by external signal classified as operator/user kill |
| `max_depth_exceeded` | no | Recursive dispatch limit reached |
| `model_not_found` | yes | Unknown model for engine |
| `not_found` | no | Lifecycle or steer target was not found |
| `output_parse_error` | no | Failed to parse streaming harness output |
| `parse_error` | no | Malformed final harness output |
| `process_killed` | yes | Generic killed-process fallback |
| `provider_rate_limited` | yes | Provider reported HTTP 429/rate limiting/overload in private diagnostics |
| `prompt_denied` | no | `pre_dispatch` hook blocked launch |
| `recovery_failed` | no | Previous dispatch state could not be recovered |
| `resume_session_missing` | no | No resumable session ID available |
| `resume_start_failed` | no | Resume process failed to start |
| `resume_unsupported` | no | Adapter does not support resume |
| `signal_killed` | yes | Harness killed by OS signal |
| `startup_failed` | yes | Harness process failed to start |
| `store_error` | no | Lifecycle persistence read/write failure |
| `timed_out` | no | Lifecycle wait timed out |
| `unknown_command` | no | Top-level anti-pattern command rejected before dispatch |
| `write_failed` | no | Steer/signal write failed |
