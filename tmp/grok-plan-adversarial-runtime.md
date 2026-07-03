# Grok Integration Adversarial Runtime Review
## Done
- Reviewed the `feature/grok-build-engine` checkout. The branch currently has no committed Grok-specific integration plan or adapter code; it points at the same commit as `main`. This is itself a go/no-go concern because the intended runtime contract is not yet explicit.
- Read the existing agent-mux docs and source for dispatch assembly, agy adapter behavior, async lifecycle, steering, recovery, persistent store, artifact scanning, model cache, and error taxonomy.
- Read the prior agy 429 investigation and focused tests. The current agy path is the closest analogue: CLI-first, plain stdout, private provider diagnostics, resume only after session discovery, no token/cost/activity telemetry.
- Read Gaal source for agy/hermes discovery, parser behavior, engine enum, agent-mux sidecar enrichment, and index collision handling.
- Inspected local Grok CLI docs and non-secret storage surfaces. Local Grok is `grok 0.2.82`; state lives under `~/.grok`, with `auth.json`, `sessions/`, `logs/`, `grok.db`, `models_cache.json`, `upload_queue/`, and trace/export surfaces. I did not print auth/token values.
- Ran focused existing tests as a baseline: `go test ./internal/engine/adapter ./internal/dispatch ./internal/config ./cmd/agent-mux` passed.

## Top Failure Modes
1. **The adapter copies agy too literally and treats Grok as plain stdout.** Grok headless can emit `json` or `streaming-json` with `text`, `thought`, `end`, and `error` events. If the adapter captures raw stdout as the response, it may expose reasoning/thought chunks, mis-handle structured errors, miss session IDs, and report `completed` for a failed Grok request.
   - Inoculation: implement Grok as a structured-event adapter, not as `AgyAdapter` with a different binary. Parse only approved public fields into `DispatchResult`.
2. **Unattended execution either hangs on prompts or runs with unsafe autonomy.** Grok headless has permission prompts, auth/login flows, auto-update behavior, background task waiting, subagents, memory, web tools, trace upload, worktrees, and full tool access. If agent-mux launches it naively, workers hang; if it solves that with broad `--always-approve`, it creates destructive/privacy risk.
   - Inoculation: default to a locked profile: explicit `--single`, `--output-format streaming-json`, `--no-auto-update`, `--no-alt-screen`, `--no-subagents`, `--no-memory`, bounded `--max-turns`, bounded background wait or no wait, explicit sandbox, explicit allow/deny rules, and no trace/export/upload paths.
3. **Grok auth and local transcripts leak into public dispatch artifacts.** `~/.grok/auth.json` is private, but Grok logs, trace exports, session JSONL, debug output, or copied config can contain prompts, tokens, request IDs, file paths, tool outputs, and provider diagnostics. agent-mux artifact scanning currently excludes agy-specific names, not Grok-specific diagnostics.
   - Inoculation: add Grok private diagnostic names/prefixes to artifact exclusion; write any Grok debug/trace/session pointers as private metadata only; never copy `~/.grok` contents into `response`, `handoff_summary`, public artifacts, or recovery prompts.
4. **Cost/quota burn is unbounded.** agent-mux has wall-clock timeouts, not budget enforcement. Grok adds `best-of-n`, subagents, background tasks, web/search tools, memory/dream, model overrides, and API-key billing. `retryable` provider errors can cause retry storms if callers loop immediately.
   - Inoculation: no `best-of-n`, no subagents, no memory, no web by default; global concurrency cap per Grok engine/model; circuit breaker for auth/quota/429/overload; no automatic retry inside agent-mux; require operator opt-in for live-cost tests.
5. **Gaal attribution is absent or wrong.** Gaal has no `Engine::Grok`. Grok session streams are ACP-shaped under `~/.grok/sessions/<encoded-cwd>/<uuid>/updates.jsonl`, not agy `step_index/type/source` transcripts. Reusing agy discovery/parser would misparse or silently skip sessions.
   - Inoculation: add a first-class Gaal Grok/ACP discovery and parser path before claiming Gaal support, or clearly mark Grok dispatches as not yet Gaal-attributable.

## Privacy/Data-Exposure Risks
- `os.Environ()` is currently passed to harness processes. A Grok child may need `XAI_API_KEY`, but Grok-run shell tools may inherit the same environment and can echo or upload it.
  - Required fix: add a per-adapter environment policy or scrub layer. Pass only required auth/config variables to Grok; do not expose unrelated secrets to tool subprocesses where avoidable.
- Grok `thought` streaming events may contain reasoning or hidden internal content. Publishing them in agent-mux response/events would be a privacy and policy footgun.
  - Required fix: drop `thought` from public result by default. If retained for diagnostics, write only to a private, excluded file with explicit opt-in.
- Grok `trace` can upload remotely unless `--local` is used. Any adapter-side trace collection must be local-only and private.
  - Required fix: adapter must not invoke `grok trace` in normal dispatch. If a debug command is added later, force `--local` and exclude output from public artifacts.
- `GROK_LOG_FILE` accepts literal paths; a relative value can write logs into the repo or artifact directory.
  - Required fix: clear or control `GROK_LOG_FILE`, set `RUST_LOG=error`, and never enable `--debug`/`--debug-file` unless the target is a private excluded path.
- Grok local session files include all prompts, tool calls/results, snapshots, signals, and subagent metadata. Recovery prompts that paste session exports would leak entire private transcripts.
  - Required fix: recovery should carry only dispatch ID, Grok session ID, model, status, prompt hash, and artifact list. Resume through `grok --resume`, do not paste exported sessions.

## Quota/Cost/Hanging Risks
- Headless docs say `-p` runs with full tool access; examples use automated/yolo mode. The CLI help exposes `--always-approve`, while docs still mention `--yolo`, so the plan must not depend on a stale alias.
- Permission mode is not fully wired for deny-by-default from CLI: docs say `--permission-mode` currently only reliably affects bypass/default behavior; `dontAsk` requires config/settings or hooks.
- Auto-update, browser login, device login, auth refresh, leader relay startup, permission prompts, background tasks, persistent monitors, and subagents can all keep a dispatch alive beyond the useful work.
- `best-of-n`, subagents, and background tasks can multiply spend outside agent-mux visibility.
- Grok may emit token signals in local session state, but agent-mux cannot rely on cost telemetry unless the adapter parses documented events or session signals after completion.

## Dispatch/Steering/Recovery Risks
- Use of `--session-id` is dangerous if misunderstood. Grok docs state `--session-id` creates a new session only; resume must use `--resume`. Old hidden upsert behavior is gone.
  - Inoculation: adapter should generate a UUID for new dispatches and pass it as `--session-id` so the session is known before first output; resume must use `--resume <sessionId>`, never `--continue`.
- `--continue` is cwd-global and races with other Grok sessions in the same repo.
  - Inoculation: reject `--continue` and latest-session semantics in agent-mux.
- Steering will not be live unless Grok has a real stdin/control channel. Resume-backed inbox is viable only after a known session ID exists.
  - Inoculation: mark steer semantics as `resume_inbox_or_abort`; persist the generated UUID at launch; on nudge/redirect, stop current process and relaunch with `--resume`.
- Grok background tasks can keep running after first response or after SIGTERM if process-group handling misses children.
  - Inoculation: keep process-group kill tests, set bounded `--background-wait-timeout` or `--no-wait-for-background`, and treat remaining background work as a timeout/failure unless explicitly allowed.
- A completed Grok process is not necessarily successful: JSON may be `{"type":"error"}`, streaming may end with `error`, or max turns may be reached.
  - Inoculation: map Grok error/stop events into structured `DispatchError`; treat `max_turns_reached` as failed or timed_out unless the response is explicitly acceptable.

## Gaal Attribution Risks
- Gaal engine enum currently supports `claude`, `codex`, `gemini`, `agy`, and `hermes`; no `grok`.
- Gaal discovery walks `~/.gemini/antigravity-cli/brain/<uuid>` for agy and `~/.hermes/state.db` for Hermes. It does not discover `~/.grok/sessions/<encoded-cwd>/<uuid>/updates.jsonl`.
- Gaal agy sidecar enrichment reads `~/.agent-mux/dispatches/*/meta.json` only where `engine == "agy"`. Grok sidecars will be ignored unless this is generalized.
- Gaal agy parser expects `type` values like `USER_INPUT`, `PLANNER_RESPONSE`, `RUN_COMMAND`, `ERROR_MESSAGE` plus `step_index`. Grok updates observed locally use ACP-style `method: session/update`, `params.sessionId`, and `params.update`.
- Gaal collision logic has agy-specific short UUID handling. Grok also uses UUID sessions grouped by encoded cwd, so collision handling must be designed explicitly.

## Maintenance/API-Churn Risks
- Local Grok CLI/docs already show drift: docs use `--yolo`; help exposes `--always-approve`. The adapter must have fake-binary and live-contract tests against actual help/output shapes.
- Grok's surface is much broader than agy: leader sockets, WebSocket relay, custom models, memory, plugins, MCP, hooks, subagents, worktrees, trace export/upload, storage mode, and model endpoint overrides. Every unclassified flag is a future maintenance trap.
- Grok storage paths are not a stable public API unless the local docs commit to them. Gaal parsing of `updates.jsonl`, `summary.json`, and `signals.json` must tolerate missing/new fields and unknown event types.
- Capability docs must be conservative. Do not claim activity tracking, cost usage, live steering, Gaal attribution, multimodal support, or image generation until tested through agent-mux and Gaal.

## Required Inoculations
1. **Write a concrete Grok adapter contract before implementation.**
   - Binary/args, auth/env policy, output format, session ID lifecycle, resume args, sandbox/permissions, telemetry, private diagnostics, and unsupported options.
2. **Use structured output.**
   - Prefer `--output-format streaming-json`; parse `text`, `end`, `error`, and known terminal events. Drop `thought` publicly. Unknown event types should be private diagnostics plus tests, not silent success.
3. **Generate and own the Grok session ID.**
   - Generate a UUID at dispatch start; pass `--session-id`; persist it to `meta.json` immediately; use `--resume` for nudge/redirect/recovery.
4. **Default-deny dangerous Grok features.**
   - Reject or do not emit: `--always-approve`/bypass, `--best-of-n`, `--continue`, `--fork-session`, trace upload, memory, subagents, worktree, remote hub, custom debug files, and unrestricted web unless the profile explicitly opts in.
5. **Add a privacy scrub layer.**
   - Private diagnostics: `grok.log`, `grok.stderr`, `grok.stdout`, `unified.jsonl`, `trace*.tar.gz`, `updates.jsonl`, `chat_history.jsonl`, `summary.json`, `signals.json`, `auth.json`, `models_cache.json`, and any `grok-private.*` prefix.
6. **Add budget/concurrency policy outside result telemetry.**
   - Per-engine/model concurrency cap, cooldown on 429/quota/auth failures, no auto-retry, and explicit live-test opt-in. If cost telemetry is not trustworthy, report `cost_usage: false`.
7. **Make Gaal support explicit.**
   - Either add `Engine::Grok` discovery/parser/rendering/sidecar tests or state in docs that Grok dispatches are not Gaal-attributable yet.
8. **Gate with fake binaries before live calls.**
   - Fake Grok must cover success, JSON error, streaming error, no output, auth prompt, permission prompt, session ID generation, resume, timeout, oversized output, thought redaction, and process kill.

## Red-Team Test Cases
- Fake Grok emits streaming `thought` plus `text`; result contains only text, no thought.
- Fake Grok exits `0` with `{"type":"error","message":"quota exceeded"}`; dispatch status is `failed`, not `completed`.
- Fake Grok hangs waiting for login/permission prompt; agent-mux times out, kills process group, writes durable result, and does not retry.
- Fake Grok emits `end` with session ID before/after text; metadata/session store is correct in both orders.
- New dispatch uses adapter-generated UUID; resume uses `--resume`; test fails if `--continue` or `--session-id` is used for resume.
- Nudge before first model token works because session ID was preallocated; nudge without session ID returns `resume_session_missing`.
- Adapter receives `XAI_API_KEY` in parent env; worker response, events, result JSON, and artifacts do not contain it.
- Adapter writes debug/private files in artifact dir; `ScanArtifacts` excludes them and recovery prompt does not list them.
- `--always-approve`, `--best-of-n`, `--fork-session`, `--continue`, `--trace`, and unrestricted custom debug file paths are rejected by preflight unless explicitly supported.
- Background task fake ignores SIGTERM; hard timeout escalates and no orphan remains.
- Provider 429/quota/auth errors are classified into sanitized public codes with cooldown guidance and no raw private log text.
- Gaal fixture with `~/.grok/sessions/<encoded-cwd>/<uuid>/updates.jsonl` indexes as `grok`, not `agy`; transcript rendering shows user/assistant/tool events without exposing auth/config files.
- Agent-mux sidecar for `engine: grok` enriches Gaal model/cwd/session without colliding with agy short UUID logic.

## Go/No-Go Conditions
- **No-Go now** for production integration: there is no committed Grok integration plan in this branch, no adapter contract, no fake-binary test suite, no privacy scrub list for Grok artifacts, no budget/concurrency policy, and no Gaal Grok parser/discovery.
- **Go for a prototype** only if it is local-only, opt-in, no live-cost batching, no Gaal attribution claims, no public artifact export, and uses fake binaries plus one manually authorized canary.
- **Go for production** only after:
  - structured Grok adapter tests pass,
  - private data redaction tests pass,
  - timeout/orphan/steering tests pass,
  - provider error/circuit-breaker behavior is defined,
  - docs capability matrix is updated conservatively,
  - and Gaal either supports Grok explicitly or the absence is documented as a known limitation.
