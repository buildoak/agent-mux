# Grok Production Architecture Plan

## Done

- Read the current `agent-mux-grok` source on branch `feature/grok-build-engine`, including the adapter registry, dispatch loop, persistence, CLI preflight/config paths, agy adapter/tests, docs, and AX tests.
- Read the current Gaal source and local Gaal project instructions, including parser/discovery architecture, database schema/migrations, command filters, transcript/activity renderers, agy and Hermes precedents, integration fixtures, and docs.
- Read the active Pratchett experiment notes:
  - `/Users/otonashi/thinking/pratchett-os/centerpiece/experiments/active/grok-agent-mux-integration.md`
  - `/Users/otonashi/thinking/pratchett-os/centerpiece/experiments/active/grok-gaal-integration.md`
- Verified local Grok Build surfaces read-only:
  - `grok --version` reports `grok 0.2.82 (6d0b07d2de0f)`.
  - CLI binary resolves to `/Users/otonashi/.local/bin/grok`; `agent` is also available.
  - `grok --help` exposes headless flags: `--single`, `--prompt-file`, `--prompt-json`, `--output-format plain|json|streaming-json`, `--session-id`, `--resume`, `--continue`, `--model`, `--max-turns`, `--effort`, `--reasoning-effort`, `--sandbox`, `--permission-mode`, `--allow`, `--deny`, `--no-subagents`, `--disable-web-search`, `--no-memory`, `--debug-file`.
  - Local Grok docs describe headless JSON/streaming JSON contracts, agent/ACP mode, sandbox profiles, permission modes, subagent controls, model cache, and session storage.
  - `~/.grok/grok.db` exists with tables `workspaces`, `sessions`, `messages`, `tool_calls`, `tool_results`, `usage_events`, and `compactions`.
  - `~/.grok/models_cache.json` lists `grok-build` and `grok-composer-2.5-fast`; `grok-build` is the default production model candidate.
- Primary architecture decision:
  - `agent-mux` should add a first-class built-in `grok` engine using Grok headless `streaming-json`, not ACP mode in the first production release.
  - Gaal should add a native `grok` engine and link it to `agent-mux` through the same native Grok session UUID persisted in `agent-mux` metadata.
  - ACP mode (`grok agent stdio`) is a later phase after the headless engine is stable, because the current `agent-mux` harness is process-per-dispatch and already has event-stream machinery.

## Target Architecture

### Runtime Flow

1. `agent-mux -E grok` creates a dispatch artifact directory under `~/.agent-mux/runtime/<dispatch-id>/` and a durable dispatch record under `~/.agent-mux/dispatches/<dispatch-id>/`.
2. The Grok adapter prepares a prompt file and a predeclared Grok session UUID before process start.
3. The adapter launches:

   ```text
   grok --cwd <cwd> --prompt-file <artifact-dir>/grok_prompt.md --output-format streaming-json --session-id <uuid> --model <model> --sandbox workspace --no-subagents --no-memory --debug-file <artifact-dir>/grok.debug.log
   ```

   Optional flags are added only from validated options: `--max-turns`, `--effort`, `--disable-web-search`, `--allow`, `--deny`.
4. `agent-mux` parses Grok NDJSON events:
   - `text`: accumulate assistant response chunks.
   - `thought`: do not include raw reasoning in final result; store only sanitized progress metadata unless explicitly changed by policy.
   - `end`: finalize response, capture `sessionId` and `requestId`, persist `session_id`.
   - `error`: map to cataloged dispatch errors without leaking private debug content.
   - unknown event types: ignore or preserve as sanitized raw event metadata, never fail the dispatch solely because Grok added a new event type.
5. `agent-mux` writes:
   - `~/.agent-mux/dispatches/<dispatch-id>/meta.json` with `engine=grok`, `model`, `cwd`, `artifact_dir`, and `session_id=<grok-uuid>`.
   - `~/.agent-mux/dispatches/<dispatch-id>/result.json`.
   - runtime artifacts: `grok_prompt.md`, `grok_session.json`, `grok.debug.log`, `events.jsonl`, `status.json`, `inbox.md`.
6. Gaal discovers native Grok sessions from Grok's local storage and enriches them with `agent-mux` dispatch links by matching `session_id`.
7. Gaal renders Grok transcripts, search, facts, activity, and handoffs from native Grok records, with `agent-mux` sidecars treated as linkage evidence rather than source of truth.

### Identity Contract

- Canonical Grok session identity is the full Grok UUID.
- `agent-mux` must predeclare and persist the UUID before process launch so async steering can resume even before Grok emits the terminal `end` event.
- `agent-mux` durable metadata field remains `session_id`.
- Runtime artifact `grok_session.json` stores:

  ```json
  {
    "session_id": "<uuid>",
    "request_id": "<latest-request-id-or-empty>",
    "created_by": "agent-mux",
    "dispatch_id": "<ulid>"
  }
  ```

- Gaal stores the full UUID as the native session id and may register a collision-checked short alias for UI lookup.

### Source Of Truth

- `agent-mux` owns dispatch lifecycle, prompt/result records, adapter status, and dispatch-to-session sidecars.
- Grok local storage owns native conversation truth:
  - Preferred if present and populated: `~/.grok/sessions/<encoded-cwd>/<session-id>/summary.json` plus `updates.jsonl`.
  - Observed and currently implementable fallback: `~/.grok/grok.db`.
- Gaal owns indexing, search, transcript rendering, facts, and durable aliases over native Grok sessions.
- `~/.grok/auth.json`, `~/.grok/config.toml`, and debug logs are private diagnostic inputs only. They must never be copied into fixtures, public reports, or normal Gaal output.

## Agent-Mux File-by-File Plan

### Core Adapter API

- `internal/types/types.go`
  - Add optional adapter interface:

    ```go
    type AdapterPreparer interface {
        Prepare(spec *DispatchSpec) error
    }
    ```

  - Purpose: allow adapters to create prompt/session artifacts after `ArtifactDir` is known and before `BuildArgs`.
  - Add optional structured event fields only if needed by implementation:
    - `HarnessEvent.RequestID string`
    - `HarnessEvent.RawType string`
  - Keep existing `HarnessAdapter` stable for current engines.

- `internal/engine/loop.go`
  - Before `BuildArgs`, detect `AdapterPreparer` and call `Prepare(spec)`.
  - If preparation fails, return a normal dispatch failure with catalog code `adapter_prepare_failed`.
  - Preserve existing agy/codex/claude/gemini behavior.
  - Ensure `DiscoverSessionID` runs after prepare, during finalization, and during resume-backed steering so the predeclared Grok UUID can be used before terminal output.
  - Confirm event-stream finalization accepts a final `EventResponse` with `SessionID` and updates persistent metadata through `UpdateDispatchSessionID`.

- `internal/engine/errors/catalog.go` or equivalent error catalog file
  - Add catalog codes if absent:
    - `adapter_prepare_failed`
    - `provider_auth_failed`
    - `session_not_found`
    - `unsupported_engine_option`
  - Reuse existing `provider_rate_limited`, `model_not_found`, and generic process failure codes where appropriate.

### Grok Adapter

- `internal/engine/adapter/grok.go`
  - New adapter implementing:
    - `HarnessAdapter`
    - `AdapterPreparer`
    - `AdapterSessionDiscoverer`
    - `AdapterFailureDiagnoser`
    - `AdapterRuntimePolicyProvider`
  - Binary name: `grok`.
  - Default model: `grok-build`.
  - `Prepare(spec)`:
    - Generate an RFC 4122 UUID using `github.com/google/uuid` or a small internal generator.
    - Write `grok_session.json`.
    - Write `grok_prompt.md`.
    - Store generated UUID in `spec.EngineOpts["grok-session-id"]` or another private adapter field so `BuildArgs` and `DiscoverSessionID` agree.
    - Compose prompt file as system prompt plus worker prompt using existing profile/system-prompt semantics.
  - `BuildArgs(spec)`:
    - Required:
      - `--cwd <spec.Cwd>`
      - `--prompt-file <artifact-dir>/grok_prompt.md`
      - `--output-format streaming-json`
      - `--session-id <uuid>`
      - `--model <spec.Model or grok-build>`
      - `--sandbox <validated sandbox, default workspace>`
      - `--no-subagents`
      - `--no-memory`
      - `--debug-file <artifact-dir>/grok.debug.log`
    - Optional:
      - `--max-turns <n>`
      - `--effort <low|medium|high|xhigh|max>` when provided.
      - `--disable-web-search` when requested.
      - `--allow <rule>` and `--deny <rule>` from explicit engine options.
    - Do not pass `--always-approve` or `--permission-mode bypassPermissions` by default.
    - Do not translate existing `FullAccess` defaults into Grok bypass behavior.
  - `ParseEvent(line)`:
    - Parse one JSON object per line.
    - Maintain adapter-local response buffer.
    - `type=text`: append text chunk and emit progress or chunk event.
    - `type=thought`: omit raw thought content from final response; optionally emit sanitized progress.
    - `type=end`: emit final `EventResponse` with accumulated text and `SessionID`.
    - `type=error`: emit `EventError` with sanitized message.
    - `type=max_turns_reached` and `auto_compact_*`: emit progress or warning metadata, not hard failure by default.
    - Unknown `type`: ignore with sanitized debug event.
  - `RuntimePolicy()`:
    - `StdinPolicy: AdapterStdinEOF`
    - event-stream mode, not plain stdout mode.
    - `RequireNonEmptyResponse: true`
    - `SoftTimeoutMode: AdapterSoftTimeoutInboxResume` after live resume contract is verified; otherwise start with `AdapterSoftTimeoutNoWrapup`.
    - `FailureContextMode: AdapterFailureContextPrivateDiagnostics`
  - `SupportsResume()`:
    - Return true only after the live contract proves `grok --resume <uuid> -p <message>` works in headless mode.
  - `ResumeArgs(spec, sessionID, message)`:
    - Use `grok --cwd <cwd> --resume <sessionID> --single <message> --output-format streaming-json --model <model> --sandbox <same sandbox> --no-subagents --no-memory`.
    - Do not use `--session-id` on resume.
    - If the resume message can exceed argv-safe size later, add a resume prompt-file API in a follow-up.
  - `DiscoverSessionID(spec)`:
    - Read `grok_session.json` first.
    - If missing, parse terminal `end.sessionId` from `events.jsonl` as recovery.
  - `DiagnoseFailure(ctx)`:
    - Read only adapter-owned artifacts first: `grok.debug.log`, `events.jsonl`, process stderr.
    - Optionally inspect `~/.grok/logs/unified.jsonl` by session/request id with strict sanitization.
    - Classify auth, model, rate limit, provider overload, session-not-found, and sandbox mismatch failures.
    - Never include auth tokens, prompts, raw private paths beyond artifact path, or full debug snippets in returned public messages.

- `internal/engine/adapter/registry.go`
  - Register `grok` as a built-in engine.
  - Keep aliases out of the first release unless there is a compatibility reason; do not register `agent` as an engine name.

- `internal/engine/adapter/grok_test.go`
  - Unit tests:
    - Builds expected args with prompt file, structured output, model, cwd, sandbox, no subagents, no memory, debug file.
    - Generates/persists valid UUID.
    - Rejects unsupported sandbox/permission combinations through preflight or adapter validation.
    - Parses streaming JSON `text` plus `end` into one final response with session id.
    - Handles `error` events.
    - Ignores unknown event types.
    - Keeps thought chunks out of final response.
    - Discovers session id from `grok_session.json`.
    - Builds resume args without `--session-id`.
    - Sanitizes private diagnostics.

### CLI Validation And Config

- `cmd/agent-mux/preflight.go`
  - Add Grok-specific validation:
    - `grok` binary exists and `grok --version` is callable for preflight checks that already inspect binaries.
    - Model must be known from static/default list or dynamic cache unless user opts into an unknown model in config.
    - Accepted sandbox values: `off`, `workspace`, `devbox`, `read-only`, `strict`, `custom`.
    - Reject `danger-full-access`, `workspace-write`, and other Codex-style sandbox names for Grok unless explicitly translated by a documented option.
    - Reject implicit or explicit full-access/bypass combinations unless a future unsafe flag explicitly allows them.
    - Reject `--reasoning` for models whose cache says `supports_reasoning_effort=false`.
    - Allow `--effort` for Grok if the CLI accepts it.
  - Error messages should name the equivalent Grok option and the accepted values.

- `cmd/agent-mux/main.go`
  - Ensure default model resolution includes cached Grok models.
  - Ensure async/sync dispatch paths use the same model/capability resolver.
  - Do not make Grok the default engine.

- `cmd/agent-mux/config_cmd.go`
  - Extend `config engines --json` to include Grok capabilities.
  - Extend model refresh:
    - Either add `--engine grok` as a refresh filter, or make `--refresh-models` refresh all installed dynamic engines with per-engine status.
    - Do not fail the entire refresh if one dynamic engine is not installed unless that engine was explicitly requested.

- `cmd/agent-mux/steer.go`
  - No special Grok branch should be needed after `SupportsResume()` is true.
  - Add tests proving Grok uses inbox/resume steering, not FIFO.

### Dynamic Model Cache

- `internal/config/config.go`
  - Add default `grok` model list:
    - `grok-build`
    - `grok-composer-2.5-fast`
  - Add Grok capability row:
    - `supports_resume: true` after live verification.
    - `event_stream: true`.
    - `activity_tracking: false` initially, because headless streaming does not expose full tool attribution in `agent-mux`.
    - `artifact_scan: true`.
    - `token_usage: false` in `agent-mux` until Grok streaming usage events are observed.
    - `multimodal: false` for first release unless CLI contract is proven.
    - Notes: "Headless streaming JSON; Gaal owns native session indexing."
  - Refactor `ModelsWithCachedAgy` into a generalized dynamic model overlay, or add `ModelsWithCachedGrok` and update every caller that currently uses only agy cache.

- `internal/config/grok_models.go`
  - New dynamic cache support:
    - Cache path: `~/.agent-mux/cache/grok-models.json`.
    - Prefer reading `~/.grok/models_cache.json` if present and current enough.
    - Explicit refresh can run `grok models` and parse model identifiers.
    - Store status with `cached_at`, `source`, `models`, `error`, `grok_version`.
    - Atomic write through temp file plus rename.
    - Do not read or copy auth/config files.

- `internal/config/grok_models_test.go`
  - Fixture tests for local `models_cache.json`.
  - Human-output parser tests for `grok models`.
  - Missing/uninstalled Grok behavior.
  - Stale cache behavior.

- `go.mod` and `go.sum`
  - Add `github.com/google/uuid` only if not implementing UUID generation internally.
  - Keep dependency set minimal.

### AX And Integration Tests

- `tests/axeval/grok_contract_test.go`
  - Fake binary tests:
    - successful streaming dispatch with `text` and `end`.
    - JSON final output fallback if implemented.
    - error event classification.
    - empty output failure.
    - generated session UUID appears in args and metadata.
    - resume/inbox steering passes `--resume`.
    - sandbox/permission validation rejects unsafe translations.
    - model cache from fake `~/.grok/models_cache.json`.
  - Live opt-in tests:
    - `AX_EVAL_GROK_LIVE=1`: one minimal headless dispatch.
    - `AX_EVAL_GROK_LIVE_ASYNC=1`: async dispatch reaches completed state and durable result.
    - `AX_EVAL_GROK_LIVE_RESUME=1`: inbox nudge resumes by session id.
    - `AX_EVAL_GROK_LIVE_GAAL=1`: after Gaal implementation, dispatch session appears in `gaal ls --engine grok`.
  - Live tests must never run without explicit environment variables.

- `internal/engine/loop_test.go`
  - Add tests for `AdapterPreparer` ordering and failure behavior.
  - Add tests that a predeclared session id can be discovered before terminal event for resume-capable adapters.

### Agent-Mux Docs And Skill Surface

- `README.md`
  - Add Grok to supported engines after full verification.
  - Show minimal command:

    ```bash
    agent-mux -E grok --yes "Inspect this repo and report the test command."
    ```

- `docs/engines.md`
  - Add Grok capability matrix and caveats.

- `docs/grok.md`
  - New engine page:
    - prerequisites and auth.
    - default model.
    - sandbox mapping.
    - permission behavior.
    - resume/steering behavior.
    - model cache.
    - private diagnostics policy.
    - Gaal linkage.

- `docs/steering.md`
  - Document Grok inbox/resume steering.

- `docs/async.md` and `docs/lifecycle.md`
  - Document `session_id` persistence and Grok dispatch metadata.

- `docs/cli-reference.md`
  - Add Grok-specific option notes and rejected option examples.

- `docs/ax-eval.md`
  - Add fake and live Grok AX gates.

- `skill/SKILL.md` and skill references
  - Add Grok as a supported production engine.
  - Document when to choose Grok, live opt-in gates, and the Gaal link.

## Gaal Linkage Plan

### Engine And Discovery

- `src/parser/types.rs`
  - Add `Engine::Grok`.
  - Update display/from-string/serialization helpers and tests.

- `src/parser/mod.rs`
  - Add Grok detection route.
  - Route file-backed Grok session directories to `parser::grok`.
  - Route SQLite-backed Grok sessions through a Grok SQLite parser, similar to Hermes.

- `src/discovery/discover.rs`
  - Add Grok to discovery.
  - Add Grok to default backfill engine set.
  - Preserve deterministic sorting.

- `src/discovery/grok.rs`
  - New native discovery module.
  - Discovery order:
    1. If `~/.grok/sessions/**/summary.json` and `updates.jsonl` exist, discover these as native session-dir records.
    2. Discover `~/.grok/grok.db` sessions as observed local source.
    3. Deduplicate by full Grok UUID, preferring session-dir `updates.jsonl` only if it is present and demonstrably complete; otherwise use `grok.db`.
  - Read-only SQL against `grok.db`:

    ```sql
    SELECT s.id, s.model, s.mode, s.cwd_at_start, s.cwd_last,
           s.status, s.created_at, s.updated_at,
           w.canonical_path, w.git_root
    FROM sessions s
    LEFT JOIN workspaces w ON w.id = s.workspace_id
    ```

  - For each session:
    - id: full UUID.
    - engine: `Grok`.
    - path: `updates.jsonl` when using session dir, otherwise `grok.db`.
    - cwd: `cwd_last`, then `cwd_at_start`, then workspace canonical path.
    - model: session model.
    - started/updated: created/updated timestamps.
  - Do not read `auth.json`, `config.toml`, or raw logs during discovery.

- `src/discovery/agent_mux.rs`
  - Generalize current agy-only sidecar lookup.
  - Rename conceptually from `AgentMuxSidecars` to `AgentMuxDispatchLinks` or keep type name but remove agy filter.
  - Include records for `engine in ('agy','grok')` initially, or all engines with `session_id`.
  - Retain:
    - `dispatch_id`
    - `engine`
    - `session_id`
    - `model`
    - `cwd`
    - `artifact_dir`
  - Lookup keys:
    - full `session_id`
    - normalized UUID without braces.
    - any registered alias.
  - Use this sidecar only for enrichment and activity links, not native content.

### Parser

- `src/parser/grok.rs`
  - New parser module.
  - SQLite parser path:
    - Open `grok.db` read-only.
    - Load session metadata by full UUID.
    - Load `messages` ordered by `seq`.
    - Load `tool_calls` and `tool_results` ordered by `message_seq`, `started_at`, `id`.
    - Load `usage_events` ordered by `message_seq`, `created_at`.
    - Map roles:
      - user/system/developer -> user/system canonical events as supported by Gaal.
      - assistant -> assistant response event.
    - Parse `message_json` defensively:
      - string content.
      - object content.
      - array content blocks.
      - unknown shape as compact JSON summary, not a parser panic.
    - Map tool calls:
      - command-like tools to command facts when actual execution status/result exists.
      - file read/write/list/search tools to file facts when arguments/results prove the path.
      - web/search/image tools to tool events without overclaiming file facts.
      - planned-but-not-executed calls do not count as facts.
    - Map `usage_events` to token/cost metadata where current Gaal model supports it; otherwise keep usage in transcript details.
  - Session-dir parser path if `updates.jsonl` is validated:
    - Parse `session/update` style records from Grok docs.
    - Map `agent_message_chunk`, `thought`, `tool_call`, `tool_call_update`, `plan`, and error/update records.
    - Treat `updates.jsonl` as append-only authoritative conversation log.
  - Privacy:
    - No auth/config/log scraping.
    - Fixtures must be synthetic or sanitized.
    - Do not store raw hidden reasoning unless Gaal already has an explicit event class and docs policy for it.

- `src/parser/grok_tests.rs` or inline tests
  - Parse message shapes.
  - Parse tool call/result pair.
  - Parse failed tool call.
  - Parse usage event.
  - Ensure private fields are not emitted.

### Database Schema And Migrations

- `src/db/schema.sql`
  - Add `grok` to `sessions.engine` CHECK.
  - Add `grok` to `session_aliases.engine` CHECK.

- `src/db/schema.rs`
  - Replace the current agy-specific CHECK migration probe with a versioned/all-engine migration helper.
  - Migration must update both `sessions` and `session_aliases` tables.
  - Add tests starting from an old schema and inserting `engine='grok'` after migration.

- Alias policy
  - Store full Grok UUID as canonical session id.
  - Add collision-checked short alias for display/search.
  - Do not use first-8 as canonical id.

### Commands And Rendering

- `src/commands/index/mod.rs`
  - Add Grok to `backfill_engines()`.
  - Add `grok` backfill cursor key.
  - Include Grok in help/docs examples.

- `src/main.rs`
  - Add `Grok` to CLI engine filters where the global `--engine` enum is defined.

- `src/commands/ls.rs`
  - Add Grok to `LsEngine`.

- `src/commands/find.rs`
  - Add Grok to supported engine filters.
  - Add `find-salt` support only after parser can reliably identify assistant text and user prompt text without indexing private state.

- `src/commands/transcript.rs`
  - If SQLite-backed path is used, add a Grok special case like Hermes:
    - Load by full UUID.
    - Render from `grok.db`.
  - If session-dir `updates.jsonl` is used, route through normal file-backed parser.

- `src/render/session_md.rs`
  - Add Grok transcript rendering.
  - Include model, cwd, status, usage if available, tool calls/results, and agent-mux dispatch ids.
  - Avoid dumping raw JSON blobs unless a field cannot be interpreted; even then compact and label it.

- `src/commands/activity.rs`
  - Ensure Grok sessions include `dispatch_ids` when an `agent-mux` sidecar matches.
  - Confirm normalized matching works for full UUID and short alias.

- `src/commands/handoff.rs`
  - Add Grok support for `create-handoff --dry-run`.
  - Handoff evidence should include native source path and any linked `agent-mux` dispatch id.

### Gaal Fixtures And Tests

- `tests/fixtures/grok/README.md`
  - Document fixture source, sanitization, and private-data exclusions.

- `tests/fixtures/grok/home/.grok/grok.db`
  - Synthetic or sanitized SQLite fixture with:
    - one workspace.
    - two sessions.
    - user and assistant messages.
    - one command tool call/result.
    - one file/search tool call/result.
    - one failed tool result.
    - one usage event.

- `tests/fixtures/grok/home/.grok/sessions/...`
  - Add only if current Grok version actually writes session-dir records during the contract-locking probe.

- `tests/integration/grok.rs`
  - Backfill indexes Grok fixture.
  - `gaal ls --engine grok` shows sessions.
  - `gaal inspect <grok-id>` shows model/cwd/source.
  - `gaal search --engine grok <term>` finds assistant/user content.
  - `gaal who --engine grok` or equivalent fact command shows command/file facts from executed tool results.
  - `gaal transcript <grok-id>` renders conversation and tool events.
  - `gaal activity --engine grok` includes linked `agent-mux` dispatch ids from a fake sidecar.
  - `gaal create-handoff --dry-run <grok-id>` succeeds.
  - `auth.json` and `config.toml` are ignored if present in fixture home.
  - Old-schema migration accepts `engine='grok'`.

### Gaal Docs And Skill Surface

- `README.md`
  - Add Grok to supported engines after fixture and live verification.

- `docs/architecture.md`
  - Add Grok source roots and source priority.

- `docs/formats.md`
  - Document Grok native formats:
    - session directories if validated.
    - `grok.db` tables and parser policy.
  - Document privacy exclusions.

- `docs/commands/index-tags.md`, `docs/commands/self-id.md`, and command reference pages
  - Add Grok engine examples where relevant.

- `skill/SKILL.md` and `skill/references/verb-reference.md`
  - Add Grok engine to discovery/index/render guidance.
  - Mention `agent-mux` sidecar linkage and full UUID identity.

## Public Docs/Skill/AX Plan

- Public docs must describe Grok as a production engine only after:
  - fake binary AX tests pass.
  - local live opt-in headless dispatch passes.
  - local live opt-in resume passes or docs mark resume disabled.
  - Gaal fixture indexing and transcript rendering pass.
  - one cross-system dispatch appears in Gaal through native session id plus `agent-mux` sidecar.
- `agent-mux` docs should make these points explicit:
  - Grok uses `grok`, not the `agent` symlink.
  - Default model is `grok-build`.
  - Default sandbox is `workspace`.
  - `--full`/Codex-style sandbox semantics are not translated into Grok bypass mode.
  - Grok subagents and memory are disabled by default for deterministic worker behavior.
  - Debug logs are private diagnostics.
- Gaal docs should make these points explicit:
  - Gaal indexes native Grok storage, not just `agent-mux` sidecars.
  - Full Grok UUID is canonical.
  - `agent-mux` dispatch ids are links, not transcript source.
  - `auth.json`, `config.toml`, and nonlocal traces are out of scope.
- AX should include:
  - deterministic fake binary tests in normal CI.
  - live opt-in tests behind explicit environment variables.
  - fresh-agent public contract test: a clean worker can read docs/help and run a fake Grok dispatch plus Gaal fixture indexing without private machine assumptions.

## Test Matrix

| Area | Test | Evidence |
| --- | --- | --- |
| Adapter args | Grok adapter builds prompt-file streaming command with model/cwd/sandbox/session/debug flags | `go test ./internal/engine/adapter -run TestGrokBuildArgs` |
| Session identity | Adapter generates valid UUID and persists it before launch | unit test plus artifact assertion |
| Streaming parser | `text` chunks plus `end` produce one final response and session id | adapter unit test |
| Error parser | `error` events map to sanitized dispatch failures | adapter unit test |
| Thought policy | `thought` content is not final response text | adapter unit test |
| Unknown events | unknown event types do not break dispatch | adapter unit test |
| Prepare API | dispatch loop calls `Prepare` before `BuildArgs` and handles failure | loop unit test |
| Resume | inbox steering uses `grok --resume <uuid>` | steer/AX fake test |
| Preflight | unsupported sandbox/permission/model combinations produce helpful errors | CLI unit tests |
| Model cache | local Grok model cache parsed and exposed in config engines | config unit tests |
| Fake dispatch | fake `grok` binary completes sync and async dispatch | AX fake tests |
| Live dispatch | real `grok` headless completes minimal dispatch | `AX_EVAL_GROK_LIVE=1` |
| Live async | real async dispatch completes and writes durable result | `AX_EVAL_GROK_LIVE_ASYNC=1` |
| Live resume | real resume/nudge works by session id | `AX_EVAL_GROK_LIVE_RESUME=1` |
| Gaal discovery | fixture Grok sessions are discovered | `cargo test --test integration grok_discovery` |
| Gaal parser | messages/tool calls/results/usage parse from fixture | parser/integration tests |
| Gaal migration | old DB schema migrates to allow `grok` in sessions and aliases | DB migration test |
| Gaal search | user/assistant/tool text searchable with engine filter | integration test |
| Gaal facts | command/file facts come only from executed tool results | integration test |
| Gaal transcript | markdown transcript renders Grok session | integration test |
| Gaal sidecar | fake `agent-mux` meta links dispatch id to Grok session | integration test |
| Privacy | auth/config/debug files are not indexed or rendered | fixture privacy test |
| Cross-system | live `agent-mux -E grok` session appears in `gaal ls --engine grok` with dispatch id | opt-in local verification |

## Commit/PR Sequence

1. `agent-mux: lock Grok CLI contract`
   - Add fake Grok binary helpers and contract fixtures.
   - Add documented live opt-in probes for headless streaming JSON, session id, resume, and model cache.
   - No production engine registration yet.
   - Dependency: local Grok auth for live opt-in only.

2. `agent-mux: add adapter prepare hook`
   - Add `AdapterPreparer`.
   - Add dispatch-loop preparation ordering and tests.
   - No Grok registration yet.

3. `agent-mux: implement Grok adapter`
   - Add `grok.go`, adapter unit tests, registry entry, preflight rules, error classifications.
   - Default to `grok-build`, `--sandbox workspace`, `--no-subagents`, `--no-memory`.
   - Resume support enabled only if commit 1 proved it.

4. `agent-mux: add Grok dynamic models and config docs`
   - Add Grok model cache.
   - Update `config engines`.
   - Add docs/grok page and engine matrix updates.

5. `agent-mux: add Grok AX and public-surface gates`
   - Add fake AX tests and live opt-in gates.
   - Update skill docs.
   - Build candidate binary.

6. `gaal: add Grok schema, engine enum, and fixtures`
   - Add `Engine::Grok`.
   - Add schema migration for `sessions` and `session_aliases`.
   - Add sanitized Grok fixture home.
   - Add discovery skeleton and parser tests.

7. `gaal: implement Grok discovery and parser`
   - Implement `src/discovery/grok.rs`.
   - Implement `src/parser/grok.rs`.
   - Add backfill/index/search/fact integration tests.

8. `gaal: link Grok to agent-mux dispatches`
   - Generalize `agent_mux` sidecar discovery.
   - Add activity/transcript/handoff dispatch id rendering.
   - Add fake sidecar fixture tests.

9. `gaal: publish Grok docs and skill updates`
   - Update README, architecture, formats, command docs, and Gaal skill.

10. `integration: production rollout candidate`
    - Install local `agent-mux` candidate.
    - Install local `gaal` candidate.
    - Run full verification commands below.
    - Record the candidate versions/commits in the release note.

## Verification Commands

### Agent-Mux Deterministic Verification

```bash
cd /Users/otonashi/thinking/building/agent-mux-grok
go test ./...
go test ./internal/engine/adapter -run 'TestGrok'
go test ./internal/engine -run 'Test.*Prepare|Test.*Grok|Test.*Resume'
go test ./cmd/agent-mux -run 'Test.*Grok|Test.*ConfigEngines'
go test ./internal/config -run 'Test.*Grok'
go test -tags axeval -timeout 120s ./tests/axeval -run 'TestGrokFake|TestGrokContract'
go build -o ./agent-mux ./cmd/agent-mux
./agent-mux config engines --json | jq -e '.engines[] | select(.name=="grok" and (.models | index("grok-build")))'
```

### Agent-Mux Live Opt-In Verification

```bash
cd /Users/otonashi/thinking/building/agent-mux-grok
AX_EVAL_GROK_LIVE=1 go test -tags axeval -timeout 5m ./tests/axeval -run TestGrokLiveHeadless
AX_EVAL_GROK_LIVE_ASYNC=1 go test -tags axeval -timeout 5m ./tests/axeval -run TestGrokLiveAsync
AX_EVAL_GROK_LIVE_RESUME=1 go test -tags axeval -timeout 5m ./tests/axeval -run TestGrokLiveResume
```

### Gaal Deterministic Verification

```bash
cd /Users/otonashi/thinking/building/gaal
cargo test
cargo test --test integration grok
./tests/run-all.sh
GAAL_HOME="$(mktemp -d)" HOME="/Users/otonashi/thinking/building/gaal/tests/fixtures/grok/home" cargo run -- index backfill --engine grok --force
GAAL_HOME="$(mktemp -d)" HOME="/Users/otonashi/thinking/building/gaal/tests/fixtures/grok/home" cargo run -- ls --engine grok --json
GAAL_HOME="$(mktemp -d)" HOME="/Users/otonashi/thinking/building/gaal/tests/fixtures/grok/home" cargo run -- search --engine grok "fixture"
GAAL_HOME="$(mktemp -d)" HOME="/Users/otonashi/thinking/building/gaal/tests/fixtures/grok/home" cargo run -- transcript <fixture-grok-session-id>
GAAL_HOME="$(mktemp -d)" HOME="/Users/otonashi/thinking/building/gaal/tests/fixtures/grok/home" cargo run -- create-handoff --dry-run <fixture-grok-session-id>
```

For the repeated `GAAL_HOME` fixture commands, the implementation team can wrap them in one temp directory during actual execution so index state is reused.

### Cross-System Live Verification

```bash
cd /Users/otonashi/thinking/building/agent-mux-grok
./agent-mux -E grok --yes --async "Reply with one sentence and do not modify files."
./agent-mux status <dispatch-id> --json | jq -e '.state=="completed" and .session_id != null'
jq -e '.engine=="grok" and .session_id != null' "$HOME/.agent-mux/dispatches/<dispatch-id>/meta.json"

cd /Users/otonashi/thinking/building/gaal
cargo run -- index backfill --engine grok --force
cargo run -- ls --engine grok --json | jq -e '.sessions[] | select(.id=="<grok-session-id>")'
cargo run -- activity --engine grok --json | jq -e '.. | objects | select(.dispatch_ids? and (.dispatch_ids | index("<dispatch-id>")))'
cargo run -- transcript <grok-session-id>
```

### Public Surface Verification

```bash
cd /Users/otonashi/thinking/building/agent-mux-grok
rg -n 'grok|Grok' README.md docs skill
./agent-mux --help | rg 'grok|engine'
./agent-mux config engines --json | jq -e '.engines[] | select(.name=="grok")'

cd /Users/otonashi/thinking/building/gaal
rg -n 'grok|Grok' README.md docs skill src tests
cargo package --list >/tmp/gaal-package-files.txt
rg -n 'grok|fixtures/grok' /tmp/gaal-package-files.txt
```

## Rollout/Backout Plan

### Rollout

1. Land `agent-mux` adapter API and Grok engine behind explicit engine selection only.
2. Keep Grok out of default profiles until fake AX, live opt-in headless, and live opt-in resume pass.
3. Publish docs that mark Grok as production-supported only after the candidate binary completes deterministic and live verification.
4. Land Gaal schema/parser/discovery with fixture tests before enabling routine Grok backfill in any scheduled workflow.
5. Run one cross-system live dispatch and verify:
   - `agent-mux` durable metadata has `engine=grok` and native `session_id`.
   - Gaal indexes the same native session.
   - Gaal activity/transcript show the linked dispatch id.
6. Update the agent-mux skill and Gaal skill only after the final candidate passes.
7. If profiles are added, add a dedicated `grok` profile first; do not silently switch existing profiles to Grok.

### Backout

- Agent-mux:
  - Remove or hide Grok from profile defaults and docs.
  - Revert the Grok registry entry if the adapter is unsafe; existing dispatch records remain readable JSON artifacts.
  - Keep `AdapterPreparer` if already used by tests or future adapters; it is backward-compatible.
  - If dynamic model cache causes issues, disable Grok refresh while leaving static model list.
- Gaal:
  - Do not delete indexed Grok rows automatically.
  - If parser behavior is wrong, disable Grok from default backfill and keep explicit `--engine grok` guarded until repaired.
  - Schema migration adding `grok` to CHECK constraints is forward-compatible and should not be rolled back by destructive DB surgery.
  - Sidecar generalization should remain if it is engine-neutral and covered by agy regression tests.
- Public surface:
  - Downgrade docs from production-supported to experimental if live behavior regresses.
  - Keep private diagnostic policy unchanged.

## Open Decisions

- Native Gaal source priority must be finalized after a contract-locking live run on the current Grok version:
  - If `~/.grok/sessions/**/updates.jsonl` is complete and current, prefer session dirs.
  - If this install continues to write complete records only to `~/.grok/grok.db`, use SQLite as the first production parser and keep session-dir support as a follow-up.
- Resume support should be enabled in the first `agent-mux` release only if `grok --resume <uuid> --single <message> --output-format streaming-json` is proven locally and in fake AX.
- Permission mapping needs one explicit product decision:
  - recommended default is `--sandbox workspace`, no subagents, no memory, no bypass.
  - decide whether to expose Grok `bypassPermissions` at all, and if so require an explicit unsafe flag distinct from existing `--full` defaults.
- Thought handling policy needs confirmation:
  - recommended: do not include `thought` chunks in final `agent-mux` result or public Gaal transcript.
  - if Gaal indexes thoughts, docs must label them and privacy tests must cover them.
- Dynamic model refresh UX needs final shape:
  - add `config engines --refresh-models --engine grok`, or refresh all installed dynamic engines opportunistically.
- `grok trace --local --json` should remain optional until proven useful for diagnostics or fixtures; never call `grok trace` without `--local`.
