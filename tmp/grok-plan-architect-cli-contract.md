# Grok CLI Contract Report

## Done

Produced an execution-ready CLI contract for adding Grok Build as a production `agent-mux` engine.

The first viable integration should use the top-level `grok` headless CLI, not `agent` and not `grok agent stdio`. ACP/stdio is real and richer, but it is a larger persistent-client integration. The first production adapter can preserve the existing `HarnessAdapter` shape with one spawned process per turn.

Verified on 2026-07-03 against local Grok Build:

- binary: `grok` on PATH at `/Users/otonashi/.local/bin/grok`, official install under `/Users/otonashi/.grok/bin/grok`;
- version: `grok 0.2.82 (6d0b07d2de0f)`;
- available models from `grok models`: `grok-build`, `grok-composer-2.5-fast`;
- headless JSON output works;
- headless `streaming-json` output works;
- client-supplied `--session-id <uuid>` works for new sessions;
- exact `--resume <session-id>` works in headless mode;
- `grok export <session-id> <file>` works and writes Markdown;
- `grok trace --local --json <session-id> -o <tar.gz>` works and does not upload remotely;
- `--sandbox workspace` plus `--always-approve` can perform noninteractive file writes inside a disposable cwd;
- `streaming-json` stdout does not expose tool-call events even when a file-write tool runs.

## Commands/Probes Run

Context reads:

```bash
sed -n '1,260p' /Users/otonashi/thinking/pratchett-os/centerpiece/experiments/active/grok-agent-mux-integration.md
sed -n '1,260p' /Users/otonashi/thinking/pratchett-os/centerpiece/experiments/active/grok-gaal-integration.md
sed -n '1,260p' internal/engine/adapter/agy.go
sed -n '1,260p' internal/engine/adapter/claude.go
sed -n '1,260p' internal/engine/adapter/codex.go
sed -n '1,1320p' internal/engine/loop.go
sed -n '1,260p' internal/types/types.go
sed -n '1,240p' docs/engines.md
sed -n '1,220p' docs/agy.md
```

Grok docs/help reads:

```bash
grok --help
grok agent --help
grok agent stdio --help
grok sessions --help
grok sessions list --help
grok sessions search --help
grok export --help
grok trace --help
grok models --help
grok inspect --help
grok --version
grok models
grok inspect --json | jq '{grokVersion, cwd, projectRoot, projectTrusted, bridgeTrusted, channel, loginPolicy, configSources, permission_keys: (.permissions | keys // [])}'
sed -n '1,220p' ~/.grok/docs/user-guide/14-headless-mode.md
sed -n '1,220p' ~/.grok/docs/user-guide/15-agent-mode.md
sed -n '1,220p' ~/.grok/docs/user-guide/17-sessions.md
sed -n '1,260p' ~/.grok/docs/user-guide/18-sandbox.md
sed -n '1,280p' ~/.grok/docs/user-guide/22-permissions-and-safety.md
sed -n '1,220p' ~/.grok/docs/user-guide/05-configuration.md
sed -n '1,200p' ~/.grok/docs/user-guide/11-custom-models.md
```

Live bounded probes, all in disposable `/tmp` directories:

```bash
grok --cwd /tmp/grok-contract.xORZXP \
  --prompt-file /tmp/grok-contract.xORZXP/prompt-json.md \
  --output-format json \
  --session-id c6bdccea-b82c-4558-b9c5-f68e70670b2e \
  --model grok-build \
  --disable-web-search --no-subagents --no-memory --max-turns 1 \
  --no-auto-update \
  --debug-file /tmp/grok-contract.xORZXP/json.debug.log

grok --cwd /tmp/grok-contract.xORZXP \
  --prompt-file /tmp/grok-contract.xORZXP/prompt-resume.md \
  --output-format json \
  --resume c6bdccea-b82c-4558-b9c5-f68e70670b2e \
  --model grok-build \
  --disable-web-search --no-subagents --no-memory --max-turns 1 \
  --no-auto-update \
  --debug-file /tmp/grok-contract.xORZXP/resume.debug.log

grok --cwd /tmp/grok-contract.xORZXP \
  --prompt-file /tmp/grok-contract.xORZXP/prompt-stream.md \
  --output-format streaming-json \
  --session-id 0b60523b-43f1-433b-8bef-1cd216b86a68 \
  --model grok-build \
  --disable-web-search --no-subagents --no-memory --max-turns 1 \
  --no-auto-update \
  --debug-file /tmp/grok-contract.xORZXP/stream.debug.log

grok export c6bdccea-b82c-4558-b9c5-f68e70670b2e /tmp/grok-contract.xORZXP/export.md
grok trace --local --json c6bdccea-b82c-4558-b9c5-f68e70670b2e -o /tmp/grok-contract.xORZXP/trace.tar.gz

grok --cwd /tmp/grok-contract-write2.F5Uiru \
  --prompt-file /tmp/grok-contract-write2.F5Uiru/prompt.md \
  --output-format json \
  --model grok-build \
  --sandbox workspace --always-approve \
  --disable-web-search --no-subagents --no-memory --max-turns 6 \
  --no-auto-update \
  --debug-file /tmp/grok-contract-write2.F5Uiru/write.debug.log

grok --cwd /tmp/grok-contract-streamwrite.Uhacwr \
  --prompt-file /tmp/grok-contract-streamwrite.Uhacwr/prompt.md \
  --output-format streaming-json \
  --model grok-build \
  --sandbox workspace --always-approve \
  --disable-web-search --no-subagents --no-memory --max-turns 6 \
  --no-auto-update \
  --debug-file /tmp/grok-contract-streamwrite.Uhacwr/streamwrite.debug.log
```

Failure probes:

```bash
grok --cwd /tmp/grok-contract-errors.za1aPR --prompt-file prompt.md --output-format json --session-id not-a-uuid
grok --cwd /tmp/grok-contract-errors.za1aPR --prompt-file prompt.md --output-format json --resume 00000000-0000-4000-8000-000000000001
grok --cwd /tmp/grok-contract-errors.za1aPR --prompt-file prompt.md --output-format json --model not-a-real-grok-model
grok --cwd /tmp/grok-contract-errors.za1aPR --prompt-file prompt.md --output-format json --sandbox not-a-profile
```

## Proposed Production CLI Contract

Use the top-level binary:

```text
grok
```

Do not use the sibling `agent` symlink for first pass. It points to the same binary locally, but `grok` is the documented command and exposes all inspected subcommands.

Initial production invocation shape:

```bash
grok \
  --cwd <dispatch-cwd> \
  --prompt-file <artifact_dir>/grok-prompt.md \
  --output-format streaming-json \
  --session-id <generated-uuid> \
  --model <model> \
  --sandbox <sandbox-profile> \
  --always-approve \
  --no-subagents \
  --no-memory \
  --no-auto-update \
  --max-turns <turn-limit> \
  --debug-file <artifact_dir>/grok.debug.log \
  [--disable-web-search]
```

Recommended defaults:

- `--model grok-build`.
- `--output-format streaming-json`.
- `--session-id <uuidv4>` generated by `agent-mux`, because dispatch IDs are ULIDs and Grok requires UUIDs.
- `--sandbox workspace` for normal coding workers.
- `--always-approve` only together with a sandbox profile, so headless tool calls do not hang on permission prompts.
- `--no-subagents` initially. `agent-mux` owns worker orchestration; hidden Grok subagents add cost and attribution ambiguity.
- `--no-memory` initially. Cross-session memory should be opt-in, not inherited silently by an engine adapter.
- `--disable-web-search` by default for deterministic local coding profiles. Expose an engine option to omit this flag when a Grok profile explicitly wants web/X search.
- `--max-turns` must be profile dependent. Use a low cap such as `1` only for no-tool probes. Use at least `6` for tiny tool-writing tasks; production coding profiles should start higher, for example `20`, and rely on the outer `agent-mux` timeout as the real wall clock guard.
- `--debug-file <artifact_dir>/grok.debug.log` should be private diagnostics only.

Prompt transport:

- Preferred Grok transport is `--prompt-file <path>`.
- `agent-mux` must write the final prompt, including any system/profile preamble, to `<artifact_dir>/grok-prompt.md` before spawning Grok.
- Current `HarnessAdapter.BuildArgs()` is called before `EnvVars()`, so implementing prompt-file cleanly likely needs a small pre-launch prepare hook or equivalent code in the dispatch path. If that change is not accepted for the first patch, fall back to `--single <prompt>` using `exec.Command` argv, not shell quoting. `--single` is safe from shell quoting issues but weaker for very large prompts.

Resume invocation shape:

```bash
grok \
  --cwd <dispatch-cwd> \
  --prompt-file <artifact_dir>/grok-resume-<n>.md \
  --output-format streaming-json \
  --resume <session-id> \
  --model <model> \
  --always-approve \
  --no-subagents \
  --no-memory \
  --no-auto-update \
  --max-turns <turn-limit> \
  --debug-file <artifact_dir>/grok-resume-<n>.debug.log \
  [--disable-web-search]
```

Do not use `--continue`; it means "most recent session for cwd" and is ambiguous under concurrent dispatches. Do not pass `--session-id` on resume unless using `--fork-session`, which is out of scope for first pass.

Export/trace are diagnostic or Gaal follow-up surfaces, not part of the core dispatch hot path:

```bash
grok export <session-id> <artifact_dir>/grok-export.md
grok trace --local --json <session-id> -o <artifact_dir>/grok-trace.tar.gz
```

Never run `grok trace` without `--local` from an automated adapter.

## Output Parsing Contract

Primary parser target: `--output-format streaming-json`.

Line contract:

```json
{"type":"thought","data":"..."}
{"type":"text","data":"..."}
{"type":"end","stopReason":"EndTurn","sessionId":"...","requestId":"..."}
{"type":"error","message":"..."}
```

Observed on no-tool run:

- event count: 15;
- event types: `thought`, `text`, `end`;
- final text assembled from `text.data`: `STREAM_OK`;
- final `end.sessionId`: `0b60523b-43f1-433b-8bef-1cd216b86a68`;
- final `end.requestId`: `b5c5d1a8-e9b0-4a0b-b9b8-f2775c20357f`.

Observed on a real file-write run:

- event count: 73;
- event types: `thought`, `text`, `end`;
- no stdout tool-call events appeared;
- final text assembled from `text.data`: `STREAM_WROTE_OK`;
- file `stream_probe.txt` was created with content `STREAM_WRITE_OK`.

Parser rules for `GrokAdapter.ParseEvent`:

- `type == "text"`: append `data` to a response buffer and emit progress if desired.
- `type == "thought"`: do not append to final response. Prefer ignoring or emitting a generic progress marker; do not expose raw thought text in `result.json`.
- `type == "end"`: emit final `EventResponse` with accumulated text, `SessionID`, and optional internal request ID metadata if agent-mux adds a place to store it.
- `type == "error"`: emit `EventTurnFailed` or `EventError` with sanitized `message`.
- unknown JSON event types: raw passthrough, non-fatal. Bundled docs explicitly say event types are non-exhaustive and may include `max_turns_reached` and `auto_compact_*`.
- malformed JSON line: adapter parse error; if no final response is trusted, normalize to `parse_error`/`output_parse_error`.
- stderr is not the normal data stream. Use only bounded stderr tail in public errors, except when private diagnostics mode is chosen.

Do not claim event-stream activity tracking in the first pass. `streaming-json` did not expose tool calls even when a write tool ran. Set capability matrix:

```json
{
  "event_stream": true,
  "activity_tracking": false,
  "token_usage": false,
  "artifact_scan": true
}
```

Optional `--output-format json` parser:

Success object:

```json
{
  "text": "CONTRACT_OK",
  "stopReason": "EndTurn",
  "sessionId": "c6bdccea-b82c-4558-b9c5-f68e70670b2e",
  "requestId": "cc29b552-d431-45ca-a278-3e92612b23f2",
  "thought": "..."
}
```

Error object:

```json
{"type":"error","message":"Couldn't set model 'not-a-real-grok-model': Invalid params: \"unknown model id\". Run 'grok models' to see available models."}
```

`json` is useful for deterministic tests and fallback, but `streaming-json` fits the existing agent-mux event loop better.

## Session/Resume Contract

Session ID strategy:

- Generate a fresh UUID for every initial Grok dispatch.
- Pass it with `--session-id <uuid>`.
- Store it immediately in an adapter sidecar such as `<artifact_dir>/grok-session.json`.
- Implement `AdapterSessionDiscoverer` so agent-mux can recover the predeclared session ID before Grok emits the final `end` event.
- Parse and verify `end.sessionId`; if it differs from the predeclared UUID, fail with a session mismatch diagnostic.

Live proof:

- `--session-id c6bdccea-b82c-4558-b9c5-f68e70670b2e` returned the same `sessionId` in JSON output.
- `--resume c6bdccea-b82c-4558-b9c5-f68e70670b2e` returned the same `sessionId` and responded `RESUME_OK`.

Resume strategy:

- `SupportsResume() == true` for first pass.
- `ResumeArgs()` must use `--resume <session-id>`, never `--continue`.
- Resume prompt should also use prompt-file transport.
- Keep the same model, tool filters, memory/subagent settings, and turn limit policy.
- Preserve sandbox semantics. Grok docs say resumed sessions restore the original sandbox; passing a different `--sandbox` is refused. Store the original profile and either omit `--sandbox` on resume or pass the exact same value only.

Steering semantics:

- `steer abort`: supported through existing process termination/control file.
- `steer nudge` / `steer redirect`: resume-backed restart, not live stdin interruption.
- Because the adapter predeclares the UUID and exposes it through `AdapterSessionDiscoverer`, restart can use the session ID even if the final `end` event has not arrived yet, once the loop considers the run restart-ready.

Local session artifacts:

- Grok created per-session directories under `~/.grok/sessions/<encoded-cwd>/<session-id>/`.
- Observed files: `summary.json`, `updates.jsonl`, `chat_history.jsonl`, `events.jsonl`, `rewind_points.jsonl`, `signals.json`, `prompt_context.json`, `system_prompt.txt`.
- For the two-turn JSON/resume probe, `updates.jsonl` had methods `_x.ai/session/update` and `session/update`; update types included `user_message_chunk`, `agent_thought_chunk`, `agent_message_chunk`, and `turn_completed`.
- `summary.json` recorded `current_model_id: grok-build`, `sandbox_profile`, timestamps, and `info.cwd`.
- `signals.json` recorded `primaryModelId`, `modelsUsed`, `toolCallCount`, `toolsUsed`, `turnCount`, and context token counters.

Gaal link strategy:

- Store `metadata.session_id = <grok-session-id>` in agent-mux result.
- Store `grok_version`, `request_id`, `debug_file`, optional `export_path`, optional `trace_path`, and local session path if discovered in adapter-private metadata or artifacts.
- Do not parse `~/.grok/auth.json` or user settings.

## Permission/Sandbox Contract

Grok sandbox is off by default. The adapter should not inherit that default silently.

Recommended first-pass policy:

- normal coding: `--sandbox workspace --always-approve`;
- read-only/review profile: `--sandbox read-only`, and do not promise edits;
- untrusted code: `--sandbox strict`;
- full unrestricted mode: only if the user/profile explicitly requests it; map to `--sandbox off` or omit sandbox only with clear capability notes.

Why `--always-approve` is needed:

- Headless coding tasks must not block on an interactive approval prompt.
- Grok docs say `--permission-mode` currently only reliably takes effect for `bypassPermissions`/always-approve from the CLI; `dontAsk` requires settings or hooks.
- Therefore, first pass should use `--always-approve` only inside a sandbox, not as a standalone permission strategy.

Live proof:

- With `--sandbox workspace --always-approve --max-turns 6`, Grok created `/tmp/grok-contract-write2.F5Uiru/grok_contract_probe.txt` containing `WRITE_OK` and returned `WROTE_OK`.
- The session `summary.json` recorded `sandbox_profile: workspace`.
- The session `signals.json` recorded `toolCallCount: 1` and `toolsUsed: ["write"]`.

Turn-limit caveat:

- The same write prompt with `--max-turns 3` created the file but exited status 1 with stderr `Error: max turns reached`, JSON `stopReason: Cancelled`, and empty `text`.
- Do not use tiny max-turn caps for production writing profiles. Treat `max turns reached` as a recoverable/partial failure because useful artifacts may exist.

Tool/web/subagent policy:

- Pass `--no-subagents` by default.
- Pass `--no-memory` by default.
- Pass `--disable-web-search` by default unless a Grok profile explicitly opts into web/X search.
- If exposing `--allow`/`--deny`, pass repeated CLI flags exactly as Grok expects. Deny rules win over allow rules.
- Do not rely on macOS sandbox profiles to block child process network; Grok docs say network blocking is Linux-only for child processes, and built-in model/web tools need network regardless.

## Model/Auth Contract

Model strategy:

- Built-in first-pass allowlist: `grok-build`, `grok-composer-2.5-fast`.
- Default production model: `grok-build`.
- `grok models` is human-readable, not JSON. It printed:
  - `Default model: grok-composer-2.5-fast`
  - `Available models: grok-build`, `grok-composer-2.5-fast`
- Add an explicit refresh path later, analogous to `agy` model cache, that parses `grok models` output and writes `~/.agent-mux/cache/grok-models.json`.
- Normal dispatch must not call `grok models`; use built-ins or cache.

Auth strategy:

- Local Grok owns auth via `grok login`, signed-in session token, model config, or API key fallback.
- `grok models` is a cheap auth smoke: local output started with `You are logged in with grok.com.`
- Do not read or print `~/.grok/auth.json`.
- Do not read or print API key values from `~/.grok/user-settings.json` or `~/.grok/config.toml`.
- `grok inspect --json` is useful for diagnostics, but it exposes local config/project surfaces. Use only selected sanitized fields in user-visible errors.

Observed sanitized `inspect` fields:

```json
{
  "grokVersion": "0.2.82",
  "projectRoot": "/Users/otonashi/thinking/building/agent-mux-grok/",
  "projectTrusted": true,
  "bridgeTrusted": true,
  "loginPolicy": {
    "disableApiKeyAuth": null,
    "forceLoginTeamUuid": null,
    "apiKeyAuthDisabled": false
  }
}
```

## Failure/Error Contract

Normalize these cases:

- `binary_not_found`: `exec.LookPath("grok")` fails.
- `model_not_found`: stdout JSON has `{"type":"error","message":"Couldn't set model ... unknown model id ..."}` or stderr contains the same bad-model message.
- `invalid_args`: invalid `--session-id`, invalid sandbox profile, unsupported adapter option, or malformed prompt-file path.
- `resume_session_not_found`: resume exits 1 and stderr says session not found or remote restore 404.
- `max_turns_reached`: stderr contains `Error: max turns reached`, or a future streaming event reports `max_turns_reached`.
- `harness_empty_output`: process exits 0 with no `text` chunks and no successful `end`.
- `output_parse_error`: malformed JSON line in `streaming-json` mode and no trusted final response.
- `provider_auth_failed`: not live-tested. Classify from stderr/stdout messages about login, subscription, auth, or entitlement, but only after inspecting real failures.
- `provider_rate_limited` / `provider_unavailable`: not live-tested. Add only after real Grok diagnostics are observed.
- `process_killed` / `timed_out`: use existing agent-mux process supervision and timeout handling.

Observed failure shapes:

Invalid UUID:

```text
exit status: 1
stdout: empty
stderr: Error: Error: --session-id must be a valid UUID (got 'not-a-uuid').
```

Missing resume session:

```text
exit status: 1
stdout: empty
stderr includes:
Session 00000000-0000-4000-8000-000000000001 not found locally, restoring from remote...
Error: Failed to restore session from remote: fetching session record: session get failed: 404 Not Found
```

Bad model:

```json
{"type":"error","message":"Couldn't set model 'not-a-real-grok-model': Invalid params: \"unknown model id\". Run 'grok models' to see available models."}
```

Bad sandbox:

```text
exit status: 1
stdout: empty
stderr includes:
error: could not apply the 'not-a-profile' sandbox profile; refusing to start rather than run unsandboxed.
```

Debug/log strategy:

- Always write `--debug-file <artifact_dir>/grok.debug.log`.
- Treat debug logs as private diagnostics. A filename-only scan found auth/token-related terms in the debug logs, so do not append their contents to public `result.json`.
- It is safe to record the debug log path as an artifact/private diagnostic pointer.
- For public errors, include at most a bounded stderr tail after sanitizer rules, never auth file contents, tokens, prompts from private logs, or trace internals.

Trace/export strategy:

- `grok export` writes Markdown transcript and reports completion on stderr.
- `grok trace --local --json` emits:

```json
{
  "session_id": "c6bdccea-b82c-4558-b9c5-f68e70670b2e",
  "status": "exported",
  "local_path": "/tmp/grok-contract.xORZXP/trace.tar.gz"
}
```

- The local trace tar contained session files such as `summary.json`, `updates.jsonl`, `chat_history.jsonl`, `signals.json`, `trace_config.json`, and `export_metadata.json`.
- Do not run trace without `--local` in automation.

## Evidence

Version and binary:

```text
command -v grok -> /Users/otonashi/.local/bin/grok
/Users/otonashi/.grok/bin/grok -> ../downloads/grok-macos-aarch64
grok --version -> grok 0.2.82 (6d0b07d2de0f)
```

Models:

```text
You are logged in with grok.com.
Default model: grok-composer-2.5-fast
Available models:
  - grok-build
  * grok-composer-2.5-fast (default)
```

JSON new session:

```json
{
  "text": "CONTRACT_OK",
  "stopReason": "EndTurn",
  "sessionId": "c6bdccea-b82c-4558-b9c5-f68e70670b2e",
  "requestId": "cc29b552-d431-45ca-a278-3e92612b23f2"
}
```

JSON resume:

```json
{
  "text": "RESUME_OK",
  "stopReason": "EndTurn",
  "sessionId": "c6bdccea-b82c-4558-b9c5-f68e70670b2e",
  "requestId": "947ae277-91f3-4f9a-900a-8eb0f14bba7c"
}
```

Streaming no-tool summary:

```json
{
  "count": 15,
  "types": ["end", "text", "thought"],
  "text": "STREAM_OK",
  "end": {
    "type": "end",
    "stopReason": "EndTurn",
    "sessionId": "0b60523b-43f1-433b-8bef-1cd216b86a68",
    "requestId": "b5c5d1a8-e9b0-4a0b-b9b8-f2775c20357f"
  }
}
```

Streaming write summary:

```json
{
  "count": 73,
  "types": ["end", "text", "thought"],
  "text": "STREAM_WROTE_OK",
  "end": {
    "type": "end",
    "stopReason": "EndTurn",
    "sessionId": "019f284b-9607-7b33-b331-94ae02991ee6",
    "requestId": "71fd3988-6fa2-43d4-8008-068eca0fc5c2"
  },
  "nonstandard": []
}
```

Sandboxed write:

```text
write_status=0
response text=WROTE_OK
file_exists=yes
file_content=WRITE_OK
summary.sandbox_profile=workspace
signals.toolCallCount=1
signals.toolsUsed=["write"]
```

Export:

```text
export_status=0
export_size=122 bytes
stderr: Conversation exported to /tmp/grok-contract.xORZXP/export.md
```

Trace:

```text
trace_status=0
trace_size=9481 bytes
trace members:
c6bdccea-b82c-4558-b9c5-f68e70670b2e/summary.json
c6bdccea-b82c-4558-b9c5-f68e70670b2e/updates.jsonl
c6bdccea-b82c-4558-b9c5-f68e70670b2e/chat_history.jsonl
c6bdccea-b82c-4558-b9c5-f68e70670b2e/signals.json
c6bdccea-b82c-4558-b9c5-f68e70670b2e/trace_config.json
c6bdccea-b82c-4558-b9c5-f68e70670b2e/export_metadata.json
```

## Open Questions Blocking Implementation

No CLI-contract blocker remains for a first-pass headless adapter.

Implementation choices to settle before coding:

- Prompt-file integration needs either a small pre-launch prepare hook in the engine loop or a first-pass fallback to `--single <prompt>`.
- Decide whether production Grok profiles default to `--disable-web-search` or leave search enabled. Recommendation: default disabled, explicit opt-in.
- Decide the default production `--max-turns` per profile. Recommendation: no-tool probes can use `1`; coding profiles should start at `20` and rely on agent-mux timeout for wall-clock control.
- Decide whether automatic `grok export` or `grok trace --local` should run after every dispatch. Recommendation: no for hot path; make it opt-in or Gaal-side follow-up because traces can contain private prompt/tool material.
- Auth/subscription/rate-limit failures were not destructively tested. First implementation should include generic classifiers and improve them after real failures are observed.

Deferred, not blocking first pass:

- ACP `grok agent stdio` integration for full tool-call visibility.
- Native Gaal parser over `~/.grok/sessions/.../updates.jsonl`.
- Dynamic `grok models` cache refresh.
- Cross-session memory, Grok subagents, best-of-n, worktrees, and plan/check modes.

## Ready/Not Ready Verdict

Ready for first-pass production `agent-mux` implementation using headless `grok --output-format streaming-json`.

The ready contract is:

- `Binary()`: `grok`.
- initial args: `--cwd`, `--prompt-file`, `--output-format streaming-json`, `--session-id <uuid>`, `--model grok-build`, `--sandbox workspace`, `--always-approve`, `--no-subagents`, `--no-memory`, `--no-auto-update`, `--max-turns <profile value>`, `--debug-file`, optional `--disable-web-search`.
- parse: stdout NDJSON `text` chunks into response, `end` into final response/session/request metadata, `error` into structured failure, ignore/private-handle `thought`.
- resume: `--resume <session-id>` with prompt-file and same policy; never `--continue`.
- activity tracking: false from stdout, rely on artifact scan and future Gaal/session parsing.
- diagnostics: debug/trace/export private by default; never read or print auth token files.

Not ready for a richer ACP-backed adapter or first-class Grok tool-event attribution. Those require a separate protocol integration or a Gaal parser over local session artifacts.
