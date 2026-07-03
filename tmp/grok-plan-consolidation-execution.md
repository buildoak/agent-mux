# Grok Agent-Mux Production Execution Plan

## Executive Decision

Ship Grok as a first-class `agent-mux` engine named `grok`, implemented through the documented top-level `grok` headless CLI with `--output-format streaming-json`. Do not use the `agent` symlink, do not hide Grok behind `agy`, and do not use `grok agent stdio`/ACP in the first production release.

Production means the engine is reliable enough for coordinator-dispatched workers, not just a local canary. The release is blocked until deterministic fake-binary tests, opt-in live tests, installed-binary verification, privacy redaction, docs/skill updates, and a cross-system Gaal attribution gate pass.

The implementation must be conservative at operator surfaces:

- Grok is explicit selection only: `-E grok` or a dedicated Grok profile. It must not become the default `lifter`, `scout`, or write worker until after the production gates pass.
- Default model is the Grok CLI model name `grok-build`, not the API slug `grok-build-0.1`.
- Default write-capable invocation uses `--sandbox workspace --always-approve` together, because headless write tasks must not hang on permission prompts. `--always-approve` is rejected when sandbox is `off` or omitted.
- Read-only/review profiles use `--sandbox read-only` and must not claim write ability.
- Native Grok memory, subagents, plugins/MCP expansion, best-of-n, worktrees, trace upload, and web/X search are disabled or rejected by default unless a future explicit profile adds a separately tested contract.
- Public capability output must say `activity_tracking=false`, `token_usage=false`, and `cost_usage=false` until agent-mux can prove those signals itself.

The current checkout is `feature/grok-build-engine` at `4b6c96c`, the same commit as `main`/`v1.0.0`, with the four Grok reports untracked under `tmp/`. No production Grok code exists yet. The plan below is the execution plan to create it.

## Production Contract

**Engine identity**

- Engine name: `grok`.
- Binary: `grok`.
- Binary preflight evidence: `command -v grok`, `which -a grok agent`, and `grok --version`.
- Tested local version from reports: `grok 0.2.82 (6d0b07d2de0f)`.
- Do not call the `agent` symlink from agent-mux.

**Initial invocation**

```bash
grok \
  --cwd <dispatch-cwd> \
  --prompt-file <artifact-dir>/grok_prompt.md \
  --output-format streaming-json \
  --session-id <generated-uuid> \
  --model <model-or-grok-build> \
  --sandbox <workspace|read-only|strict|devbox|custom> \
  --always-approve \
  --no-subagents \
  --no-memory \
  --no-auto-update \
  --no-alt-screen \
  --max-turns <profile-turn-limit> \
  --debug-file <artifact-dir>/grok.debug.log \
  [--disable-web-search]
```

Rules:

- Generate a fresh RFC 4122 UUID before launch. Dispatch IDs are ULIDs; Grok requires UUIDs.
- Persist the UUID before launch in `grok_session.json` and durable dispatch metadata.
- Use `--prompt-file`, not shell-quoted prompt text.
- Use `--disable-web-search` by default for deterministic local coding profiles. A future search profile may omit it only after separate tests and docs.
- Set profile turn limits high enough for tool work. No-tool probes may use `1`; production coding starts at `20` and relies on the outer agent-mux timeout for wall-clock control.
- Pass `--always-approve` only with a non-off sandbox profile. It is a noninteractive permission mechanism, not a bypass mode.
- Reject `--continue`, `--fork-session`, `--best-of-n`, unrestricted `--debug-file`, trace upload, memory, native subagents, and unsafe permission aliases in preflight.

**Resume and steering**

```bash
grok \
  --cwd <dispatch-cwd> \
  --prompt-file <artifact-dir>/grok_resume_<n>.md \
  --output-format streaming-json \
  --resume <grok-session-uuid> \
  --model <same-requested-model> \
  --no-subagents \
  --no-memory \
  --no-auto-update \
  --no-alt-screen \
  --max-turns <profile-turn-limit> \
  --debug-file <artifact-dir>/grok_resume_<n>.debug.log \
  [--disable-web-search]
```

Rules:

- Resume uses `--resume <uuid>`, never `--continue`.
- Resume never passes `--session-id`.
- Resume does not pass a different sandbox. Prefer omitting `--sandbox` on resume so Grok restores the session sandbox; if the live gate proves same-value sandbox is accepted, passing the same value is allowed.
- `steer abort` uses existing process/control-file behavior.
- `steer nudge` and `steer redirect` use resume-backed inbox delivery. They are supported only after the predeclared UUID is persisted and live/fake tests prove restart behavior.

**Output parsing**

- Parse stdout as NDJSON.
- `type=text`: append `data` to the public response buffer.
- `type=thought`: never append to final response, result JSON, recovery prompt, or public events.
- `type=end`: finalize response, capture `sessionId` and `requestId`, and verify `sessionId` equals the predeclared UUID.
- `type=error`: fail the dispatch with a sanitized `DispatchError`.
- `type=max_turns_reached`: fail as `max_turns_reached` or `timed_out` with partial artifacts preserved.
- Unknown event types are non-fatal private diagnostics unless they are terminal errors.
- Malformed NDJSON with no trusted final response is `output_parse_error`.

**Artifacts and metadata**

Adapter-owned private artifacts:

- `grok_prompt.md`
- `grok_resume_<n>.md`
- `grok_session.json`
- `grok.debug.log`
- `grok_resume_<n>.debug.log`
- `grok_private_inspect.json`
- `grok.stderr`
- `grok.stdout`
- `grok-export.md` and `grok-trace.tar.gz` only when explicitly requested for diagnostics

Public result metadata:

- `engine=grok`
- requested `model`
- stable `session_id`
- `tokens` empty/zero under existing schema
- `cost_usd=0` only as "not measured"; capability matrix must set `cost_usage=false`
- `activity` from artifact scan only; no claimed tool-event attribution from Grok stdout

Private artifact exclusion must prevent Grok prompts, debug logs, traces, exports, session JSONL, `auth.json`, config, `models_cache.json`, and token-bearing logs from entering `result.json`, artifact lists, recovery prompts, or handoff summaries.

**Environment and config inheritance**

The production adapter must not hand the full parent environment to Grok tool subprocesses. Add an adapter environment policy before enabling Grok:

- allowlist baseline: `HOME`, `PATH`, `TMPDIR`, `LANG`, `LC_*`, `XDG_RUNTIME_DIR`, and explicit Grok/XAI auth variables if present;
- unset common unrelated provider secrets by default, including OpenAI, Anthropic, Google, GitHub, Telegram, Slack, and database tokens;
- expose additional env only through explicit future engine options.

First release may inherit normal `~/.grok` auth because local Grok login owns authentication. To make that safe, the adapter must write a sanitized private `grok_private_inspect.json` containing only version/config-source booleans and must fail closed if local/project config enables unsupported plugins, MCP, hooks, memory, subagents, worktrees, or unsafe permission defaults that the CLI flags cannot disable.

**Error classes**

Add or verify these dispatch error codes in `internal/dispatch/dispatch.go`:

- `adapter_prepare_failed`
- `provider_auth_failed`
- `provider_rate_limited`
- `provider_unavailable`
- `model_not_found`
- `invalid_args`
- `resume_session_missing`
- `resume_session_not_found`
- `resume_unsupported`
- `resume_start_failed`
- `max_turns_reached`
- `harness_empty_output`
- `output_parse_error`
- `binary_not_found`
- `grok_config_unsafe`

Errors must include operator-actionable hints and sanitized stderr tails only. Private debug logs remain private.

**Gaal contract**

Agent-mux production can persist Grok session IDs immediately, but it may not claim Gaal observability until Gaal has native Grok support or the docs explicitly state "Gaal unavailable for Grok." Because this plan targets production rather than a half-release, final done includes native Gaal discovery/parser/linkage as a release gate.

Gaal source truth:

- Native Grok storage owns transcript truth: `~/.grok/sessions/...` when complete, otherwise read-only `~/.grok/grok.db`.
- Agent-mux sidecars own dispatch linkage only.
- Full Grok UUID is canonical; short aliases must be collision-checked.

## Phase Plan

**Phase 0 - Contract Lock**

Purpose: turn the observed Grok CLI behavior into executable tests before production registration.

Tasks:

- Add fake Grok binary helpers and fixtures for streaming success, JSON error, malformed output, no output, auth failure, permission prompt/hang, max turns, resume success/failure, and thought redaction.
- Add opt-in live contract tests behind environment variables only.
- Record expected local CLI evidence in docs/test comments: binary path, `grok --version`, `grok models`, session ID, resume, export, and `trace --local`.
- Keep production registry unchanged until fake tests pass.

Acceptance:

- Fake tests fail against missing implementation and pass after Phase 2.
- Live tests never run unless env vars are set.
- No docs or capability matrix claim production Grok support yet.

**Phase 1 - Adapter Infrastructure**

Purpose: add the engine-loop support Grok needs without changing existing engines.

Tasks:

- Add `AdapterPreparer` so adapters can write prompt/session artifacts after `ArtifactDir` exists and before `BuildArgs`.
- Add adapter environment policy/scrub support.
- Add private artifact exclusions for Grok diagnostics.
- Add dispatch error catalog entries.
- Add predeclared session ID persistence before process start.
- Add tests proving existing Codex/Claude/Gemini/agy behavior is unchanged.

Acceptance:

- Existing `go test ./...` passes.
- Loop tests prove `Prepare` ordering, prepare failure, env scrub, predeclared session discovery, and private artifact exclusion.
- Agy/codex/gemini regression tests are unchanged except for expected engine lists.

**Phase 2 - Grok Adapter**

Purpose: implement the built-in `grok` adapter with structured output, session identity, and resume.

Tasks:

- Implement `internal/engine/adapter/grok.go`.
- Register `grok` in the adapter registry only after adapter unit tests pass.
- Implement prompt/session sidecars, streaming parser, failure diagnoser, runtime policy, resume args, session discovery, version capture, and sandbox/permission validation.
- Ensure `thought` chunks are omitted from public result data.
- Ensure `end.sessionId` mismatch is a hard failure.

Acceptance:

- Adapter unit tests cover args, UUID persistence, parser, error mapping, unknown events, thought redaction, resume args, diagnostics, and session mismatch.
- Fake dispatch tests prove sync and async Grok dispatches complete with durable metadata and `session_id`.
- `steer nudge|redirect` uses inbox/resume and never FIFO.

**Phase 3 - Config, Preflight, Models, Runtime Guards**

Purpose: make Grok operator-facing behavior explicit and safe.

Tasks:

- Add default Grok model list: `grok-build`, `grok-composer-2.5-fast`.
- Generalize dynamic model cache from agy-only to dynamic engines or add Grok-specific cache without changing normal config reads into provider calls.
- Add `config engines --refresh-models --engine grok` or equivalent explicit refresh.
- Add Grok capability matrix row with conservative values.
- Add preflight rejection for cross-engine sandbox/permission/reasoning values and unsupported Grok native features.
- Add cross-process Grok concurrency/cooldown guard if live tests show provider quota/rate behavior; default policy is no automatic retry and explicit live-test opt-in.

Acceptance:

- `agent-mux config engines --json` includes Grok only after adapter tests pass.
- Capability row says `event_stream=true`, `artifact_scan=true`, `supports_resume=true` only if fake and live resume gates pass; `activity_tracking=false`, `token_usage=false`, `cost_usage=false`.
- Bad model, bad sandbox, missing binary, auth failure, unsafe config, and unsupported options fail before uncontrolled process launch where possible.

**Phase 4 - Docs, Skill, AX, Public Surface**

Purpose: make the release usable by fresh operators and supervising agents.

Tasks:

- Add `docs/grok.md`.
- Update every engine list, CLI example, skill reference, first-run doc, output contract, recovery doc, steering doc, and AX doc.
- Add fake AX tests to normal CI and live AX tests behind env vars.
- Fix stale `-e` vs `-E` examples while touching docs.
- Document model-name split: CLI `grok-build` vs API `grok-build-0.1`.
- Document that debug logs, traces, exports, config, and auth files are private.

Acceptance:

- Fresh-agent AX can read docs/help and run a fake Grok dispatch without private machine assumptions.
- Docs do not overclaim activity, token, cost, multimodal, image, native X search, or Gaal support.
- Installed binary behavior is checked, not only `go test` or `go run`.

**Phase 5 - Gaal Native Attribution**

Purpose: make Grok sessions observable and linkable, not just dispatchable.

Tasks:

- Add `Engine::Grok` to Gaal.
- Implement native discovery over current Grok session directories and/or read-only `grok.db`.
- Parse user/assistant messages, executed tool calls/results, usage events where safe, timestamps, model, cwd, and status.
- Generalize agent-mux sidecar linkage beyond agy.
- Add transcript, search, activity, inspect, and dry-run handoff support.
- Add synthetic or sanitized fixtures that exclude auth/config/log secrets.

Acceptance:

- Gaal fixture tests index Grok sessions, render transcripts, search content, show executed facts only, and link fake agent-mux dispatch IDs.
- Privacy tests prove `auth.json`, config, debug logs, and token-bearing files are ignored.
- Live cross-system test shows an `agent-mux -E grok` dispatch in `gaal ls --engine grok` and activity includes the dispatch ID.

**Phase 6 - Release Candidate and Rollout**

Purpose: promote only after source, installed binary, live behavior, and docs agree.

Tasks:

- Build candidate `agent-mux`.
- Verify repo-local and installed binary surfaces.
- Run deterministic tests, fake AX, live opt-in tests, and cross-system Gaal verification.
- Record exact commits, Grok version, agent-mux version, Gaal version, and verification output in a release note.
- Add a dedicated user-local Grok profile only after explicit operator approval; do not silently reroute existing profiles.

Acceptance:

- All acceptance gates below pass.
- No public docs or skills claim features that failed verification.
- Rollback path is documented and tested enough to hide Grok from routing without deleting historical dispatch records.

## Work Packages

**WP1 - Contract and Fake Binary Gate**

- Owner: test/contract worker.
- Files:
  - `tests/axeval/grok_contract_test.go`
  - `tests/axeval/runner.go`
  - `tests/axeval/types.go`
  - `tests/axeval/CI.md`
  - `docs/ax-eval.md`
- Dependencies: none.
- Non-goals: production adapter registration, live calls by default.
- Gate: fake binary covers success, error, empty output, malformed JSON, thought redaction, prompt/permission hang, max turns, resume success, resume missing, and SIGTERM/orphan behavior.

**WP2 - Adapter Infrastructure and Privacy**

- Owner: engine-loop worker.
- Files:
  - `internal/types/types.go`
  - `internal/engine/loop.go`
  - `internal/engine/loop_test.go`
  - `internal/dispatch/dispatch.go`
  - `internal/dispatch/dispatch_test.go`
  - `internal/dispatch/persistence.go`
  - `internal/dispatch/persistence_test.go`
  - `internal/sanitize/sanitize.go`
  - `internal/sanitize/sanitize_test.go`
- Dependencies: WP1 fixtures can be in progress but not required.
- Non-goals: Grok-specific parser logic beyond generic hooks/exclusions.
- Gate: prepare hook, env scrub, private artifact exclusion, error catalog, and predeclared session persistence all have unit tests; existing engines still pass.

**WP3 - Grok Adapter Implementation**

- Owner: adapter worker.
- Files:
  - `internal/engine/adapter/grok.go`
  - `internal/engine/adapter/grok_test.go`
  - `internal/engine/adapter/registry.go`
  - `internal/engine/adapter/registry_test.go`
  - `go.mod`
  - `go.sum`
- Dependencies: WP2 `AdapterPreparer` and env policy.
- Non-goals: docs, model cache, Gaal.
- Gate: unit tests prove exact args, valid UUID, prompt/session sidecars, streaming parser, failure mapping, thought redaction, resume args, session mismatch failure, and private diagnostics.

**WP4 - CLI Preflight, Config, Model Cache, Runtime Guards**

- Owner: CLI/config worker.
- Files:
  - `cmd/agent-mux/main.go`
  - `cmd/agent-mux/main_test.go`
  - `cmd/agent-mux/preflight.go`
  - `cmd/agent-mux/preflight_test.go`
  - `cmd/agent-mux/config_cmd.go`
  - `cmd/agent-mux/config_cmd_test.go`
  - `cmd/agent-mux/steer.go`
  - `cmd/agent-mux/async.go`
  - `cmd/agent-mux/lifecycle.go`
  - `internal/config/config.go`
  - `internal/config/config_test.go`
  - `internal/config/grok_models.go`
  - `internal/config/grok_models_test.go`
  - `internal/config/agy_models.go`
  - `internal/config/agy_models_test.go`
  - `internal/engine/provider_guard.go`
  - `internal/engine/provider_guard_test.go`
- Dependencies: WP3 registry and adapter.
- Non-goals: Gaal native parser.
- Gate: `config engines`, model validation, explicit refresh, unsupported option rejection, steering support, and live-test opt-in all work for Grok without regressing agy dynamic models.

**WP5 - Agent-Mux Docs, Skill, and AX Public Surface**

- Owner: docs/AX worker.
- Files:
  - `README.md`
  - `docs/engines.md`
  - `docs/grok.md`
  - `docs/config.md`
  - `docs/cli-reference.md`
  - `docs/dispatch.md`
  - `docs/async.md`
  - `docs/steering.md`
  - `docs/lifecycle.md`
  - `docs/architecture.md`
  - `docs/recovery.md`
  - `docs/ax-eval.md`
  - `skill/SKILL.md`
  - `skill/references/cli-flags.md`
  - `skill/references/config-and-profiles.md`
  - `skill/references/output-contract.md`
  - `skill/references/first-run.md`
  - `skill/references/async-and-steering.md`
  - `skill/references/recovery-guide.md`
  - `ax-eval/PROTOCOL.md`
  - `ax-eval/MANIFEST.md`
- Dependencies: WP3/WP4 capability decisions.
- Non-goals: changing adapter code except doc-test fixes agreed with owners.
- Gate: docs and skill expose Grok consistently and conservatively; AX docs list fake/live gates and prerequisites.

**WP6 - Live Agent-Mux Verification**

- Owner: release-verification worker.
- Files:
  - no source edits unless fixing failed gates through the owning package
  - release evidence may be written to a coordinator-approved release note path after authorization
- Dependencies: WP1-WP5 merged.
- Non-goals: broad live batching or cost-heavy experiments.
- Gate: live opt-in headless, async, resume, and sanitized failure tests pass on the installed candidate binary.

**WP7 - Gaal Native Grok Engine**

- Owner: Gaal parser worker in `/Users/otonashi/thinking/building/gaal`.
- Files:
  - `src/parser/types.rs`
  - `src/parser/mod.rs`
  - `src/parser/grok.rs`
  - `src/discovery/mod.rs`
  - `src/discovery/discover.rs`
  - `src/discovery/grok.rs`
  - `src/commands/index/mod.rs`
  - `src/db/schema.sql`
  - `src/db/schema.rs`
  - `src/main.rs`
  - `src/commands/ls.rs`
  - `src/commands/inspect.rs`
  - `src/commands/find.rs`
  - `src/commands/transcript.rs`
  - `src/commands/activity.rs`
  - `src/commands/handoff.rs`
  - `src/render/session_md.rs`
  - `tests/fixtures/grok/README.md`
  - `tests/fixtures/grok/home/.grok/grok.db`
  - `tests/integration/grok.rs`
  - `tests/integration.rs`
- Dependencies: stable Grok session source from WP6; sanitized fixtures.
- Non-goals: indexing `auth.json`, config files, raw debug logs, nonlocal traces, or hidden reasoning by default.
- Gate: fixture-backed Gaal discovery/parser/render/search/handoff tests pass.

**WP8 - Gaal Sidecar Linkage, Docs, Skill**

- Owner: Gaal linkage/docs worker.
- Files:
  - `src/discovery/agent_mux.rs`
  - `src/commands/activity.rs`
  - `src/render/session_md.rs`
  - `README.md`
  - `docs/architecture.md`
  - `docs/formats.md`
  - `docs/commands/index-tags.md`
  - `docs/commands/self-id.md`
  - `skill/SKILL.md`
  - `skill/references/verb-reference.md`
  - `tests/integration/grok.rs`
- Dependencies: WP7 engine enum/schema.
- Non-goals: treating agent-mux sidecars as transcript truth.
- Gate: fake sidecar fixture links `dispatch_id` to native Grok UUID; agy linkage still passes.

## File Ownership Matrix

| Area | Worker | Write set | Must not touch |
| --- | --- | --- | --- |
| Contract tests | WP1 | `tests/axeval/grok_contract_test.go`, AX runner/types only as needed, `docs/ax-eval.md` | adapter implementation files |
| Engine infrastructure | WP2 | `internal/types/types.go`, `internal/engine/loop.go`, loop tests, dispatch/sanitize privacy files | `internal/engine/adapter/grok.go` |
| Grok adapter | WP3 | `internal/engine/adapter/grok.go`, `grok_test.go`, registry files, `go.mod`, `go.sum` | CLI docs/config except registry-driven test fixes |
| CLI/config | WP4 | `cmd/agent-mux/*`, `internal/config/*`, `internal/engine/provider_guard.*` | adapter parser internals except agreed interface use |
| Agent-mux docs/skill | WP5 | README, `docs/*`, `skill/*`, `ax-eval/*` | Go implementation files except typo/test fixture references |
| Live verification | WP6 | no default source write set | any source file without routing failure back to owner |
| Gaal parser | WP7 | Gaal parser/discovery/schema/command/test fixture files listed above | agent-mux repo |
| Gaal sidecar/docs | WP8 | Gaal sidecar, render/activity/docs/skill files listed above | agent-mux repo and WP7 parser internals except integration points |

Branch/worktree policy:

- Use an integration branch rooted at current `feature/grok-build-engine`: `grok/prod-integration`.
- Use separate worktrees for parallel workers, e.g. `../agent-mux-grok-wp1-contract`, `../agent-mux-grok-wp2-engine`, `../agent-mux-grok-wp3-adapter`, `../agent-mux-grok-wp4-config`, `../agent-mux-grok-wp5-docs`.
- Branch names: `grok/wp1-contract`, `grok/wp2-engine-infra`, `grok/wp3-adapter`, `grok/wp4-config-preflight`, `grok/wp5-docs-ax`.
- Gaal work uses separate worktrees under `/Users/otonashi/thinking/building/gaal`, e.g. `grok/wp7-native` and `grok/wp8-sidecar-docs`.
- Each worker runs `git status --short` before editing and reports unexpected dirty files in its write set. Do not revert or overwrite unrelated changes.
- Merge order is WP1 -> WP2 -> WP3 -> WP4 -> WP5 -> WP6 -> WP7 -> WP8 -> Phase 6 rollout. WP5 may draft docs in parallel but final capability text waits for WP3/WP4 test results.
- No push, install, profile mutation under `~/.agent-mux/prompts`, or production routing change without explicit operator authorization.

## Acceptance Gates

**Gate A - Source Contract**

- Fake Grok binary tests cover all red-team cases.
- Live tests are opt-in only.
- Test fixtures contain no real Grok auth/config/debug secrets.

**Gate B - Adapter Infrastructure**

- `AdapterPreparer` runs after artifact dir creation and before `BuildArgs`.
- Prepare failure returns `adapter_prepare_failed`.
- Adapter env policy can scrub parent env.
- Grok private artifacts are excluded from public artifact scans and recovery prompts.

**Gate C - Grok Adapter Correctness**

- Args match the production contract.
- UUID is generated and persisted before launch.
- `streaming-json` text is assembled into response.
- `thought` is redacted.
- `end.sessionId` is captured and mismatch fails.
- `error` event produces sanitized failure.
- Unknown event types do not break successful runs.
- Resume uses `--resume`, not `--continue` or `--session-id`.

**Gate D - Operator Safety**

- Missing binary, bad model, invalid sandbox, unsafe config, permission prompt/hang, auth/subscription failure, provider 429/quota, max turns, parse error, and empty output have distinct tested behavior where observable.
- `--always-approve` is allowed only with a non-off sandbox.
- Native subagents, memory, worktrees, best-of-n, trace upload, and unrestricted debug paths are rejected or disabled.
- Grok config inheritance is inspected/sanitized or isolated.

**Gate E - Config and Capability Honesty**

- `config engines --json` includes Grok only after adapter gates pass.
- Capability row is conservative and matches tests.
- Requested vs actual model is not misrepresented.
- `cost_usd=0` is documented as unmeasured for Grok while `cost_usage=false`.

**Gate F - Sync/Async/Steering**

- Sync dispatch writes durable `meta.json` and `result.json`.
- Async dispatch writes `host.pid`, `status.json`, final durable result, and `session_id`.
- `steer nudge`/`redirect` deliver through inbox/resume after session availability.
- `steer abort` terminates or writes control file as expected.
- Timeouts kill process groups and leave no known orphan in tests.

**Gate G - Docs, Skill, AX**

- README, docs, skill, first-run, CLI flags, output contract, recovery, steering, and AX surfaces include Grok consistently.
- No doc claims activity tracking, token usage, cost usage, multimodal/image support, X search, or Gaal support before matching gates pass.
- Fresh-agent AX can use docs to run a fake Grok dispatch.

**Gate H - Gaal Attribution**

- Gaal has `Engine::Grok`, schema migration, discovery, parser, transcript, search, activity, and handoff support.
- Full UUID is canonical.
- Agent-mux sidecar links enrich native Grok sessions.
- Privacy fixture proves auth/config/debug files are ignored.

**Gate I - Release Candidate**

- Repo-local and installed `agent-mux` binaries agree.
- Installed binary exposes Grok in `config engines --json`.
- One live Grok sync dispatch, one live async dispatch, and one live resume/steer dispatch pass.
- One live cross-system dispatch appears in Gaal with the same Grok session UUID and dispatch ID.

## Verification Commands

**Baseline before work**

```bash
cd /Users/otonashi/thinking/building/agent-mux-grok
git status --short
git branch --show-current
git log -1 --decorate --oneline
go test ./internal/engine/adapter ./internal/dispatch ./internal/config ./cmd/agent-mux
```

**Deterministic agent-mux verification**

```bash
cd /Users/otonashi/thinking/building/agent-mux-grok
go test ./...
go test ./internal/engine/adapter -run 'TestGrok'
go test ./internal/engine -run 'Test.*Prepare|Test.*Grok|Test.*Resume|Test.*Env'
go test ./cmd/agent-mux -run 'Test.*Grok|Test.*ConfigEngines|Test.*Steer'
go test ./internal/config -run 'Test.*Grok|Test.*Dynamic'
go test ./internal/dispatch -run 'Test.*Private|Test.*Grok|TestNewDispatchError'
go test -tags axeval -timeout 120s ./tests/axeval -run 'TestGrokFake|TestGrokContract'
go build -o ./agent-mux ./cmd/agent-mux
./agent-mux config engines --json | jq -e '.[] | select(.engine=="grok" and (.models | index("grok-build")) and .activity_tracking==false and .token_usage==false and .cost_usage==false)'
```

**Live opt-in Grok verification**

```bash
cd /Users/otonashi/thinking/building/agent-mux-grok
command -v grok
which -a grok agent
grok --version
grok models
AX_EVAL_GROK_LIVE=1 go test -tags axeval -timeout 5m ./tests/axeval -run TestGrokLiveHeadless
AX_EVAL_GROK_LIVE_ASYNC=1 go test -tags axeval -timeout 5m ./tests/axeval -run TestGrokLiveAsync
AX_EVAL_GROK_LIVE_RESUME=1 go test -tags axeval -timeout 5m ./tests/axeval -run TestGrokLiveResume
```

**Installed binary verification**

```bash
cd /Users/otonashi/thinking/building/agent-mux-grok
./agent-mux --version
./agent-mux config engines --json | jq -e '.[] | select(.engine=="grok")'
agent-mux --version
agent-mux config engines --json | jq -e '.[] | select(.engine=="grok")'
```

**Manual live dispatch verification**

```bash
cd /Users/otonashi/thinking/building/agent-mux-grok
./agent-mux -E grok --yes -C "$PWD" "Reply with GROK_SYNC_OK and do not modify files."
./agent-mux -E grok --yes --async -C "$PWD" "Reply with GROK_ASYNC_OK and do not modify files."
./agent-mux status <dispatch-id> --json | jq -e '.status=="completed" or .state=="completed"'
jq -e '.engine=="grok" and .session_id != null' "$HOME/.agent-mux/dispatches/<dispatch-id>/meta.json"
./agent-mux steer <dispatch-id> nudge "Finish with GROK_STEER_OK."
./agent-mux result <dispatch-id> --json | jq -e '.metadata.engine=="grok" and .metadata.session_id != null'
```

**Gaal deterministic verification**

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

**Cross-system live verification**

```bash
cd /Users/otonashi/thinking/building/agent-mux-grok
./agent-mux -E grok --yes --async -C "$PWD" "Reply with one sentence and do not modify files."
./agent-mux status <dispatch-id> --json | jq -e '.state=="completed" or .status=="completed"'
jq -e '.engine=="grok" and .session_id != null' "$HOME/.agent-mux/dispatches/<dispatch-id>/meta.json"

cd /Users/otonashi/thinking/building/gaal
cargo run -- index backfill --engine grok --force
cargo run -- ls --engine grok --json | jq -e '.sessions[] | select(.id=="<grok-session-id>")'
cargo run -- activity --engine grok --json | jq -e '.. | objects | select(.dispatch_ids? and (.dispatch_ids | index("<dispatch-id>")))'
cargo run -- transcript <grok-session-id>
```

**Public surface verification**

```bash
cd /Users/otonashi/thinking/building/agent-mux-grok
rg -n 'grok|Grok' README.md docs skill ax-eval tests/axeval
./agent-mux --help | rg 'grok|engine'
./agent-mux config engines --json | jq -e '.[] | select(.engine=="grok")'

cd /Users/otonashi/thinking/building/gaal
rg -n 'grok|Grok' README.md docs skill src tests
cargo package --list >/tmp/gaal-package-files.txt
rg -n 'grok|fixtures/grok' /tmp/gaal-package-files.txt
```

## Risk Mitigations Included

- Structured `streaming-json` parsing prevents raw thought/error JSON from becoming public response text.
- `thought` redaction is tested.
- Prompt-file transport prevents argv quoting and large-prompt failures.
- Predeclared UUID makes async steering and Gaal linkage possible before terminal output.
- `--resume` only, never `--continue`, avoids cwd-global race conditions.
- `--no-auto-update` prevents scripted behavior drift during dispatches.
- `--no-subagents`, `--no-memory`, and default `--disable-web-search` keep hidden fanout and state out of the first release.
- `--always-approve` is constrained to sandboxed write profiles; no unrestricted bypass is mapped from `FullAccess`.
- Env scrub prevents unrelated secrets from leaking to Grok-run subprocesses by default.
- Private artifact exclusion blocks Grok prompts, debug logs, session exports, traces, auth/config, and token-bearing logs from public result surfaces.
- Provider failure classification is sanitized; raw debug logs remain private.
- No automatic retry prevents provider quota storms.
- Fake-binary tests run in CI; live tests require explicit env vars and accepted cost/quota exposure.
- Capability matrix is conservative and blocks bad routing by supervising agents.
- Installed-binary verification catches source/install skew.
- Gaal native parser/linkage gate prevents false traceability claims.
- Branch/worktree policy keeps worker edits isolated and protects untracked reports/user changes.

## Done Definition

This work is done only when all of the following are true:

- `agent-mux` has a built-in `grok` engine using the top-level Grok CLI and headless `streaming-json`.
- Sync, async, timeout, abort, nudge, redirect, result, status, inspect/list, and recovery surfaces behave consistently for Grok.
- Durable `meta.json` and `result.json` include stable Grok `session_id`.
- Fake and live opt-in tests pass for initial dispatch, async dispatch, resume/steer, structured errors, auth/model/sandbox failures, thought redaction, and private artifact exclusion.
- Docs, skill, config output, help, and AX checklists include Grok with conservative capability claims.
- Installed `agent-mux` behavior matches the repo-local candidate.
- Gaal can index native Grok sessions and link them to agent-mux dispatch IDs, or the release is explicitly blocked from claiming production Grok observability. For this production plan, native Gaal support is required before final done.
- A release evidence note records agent-mux commit, Gaal commit, Grok CLI version, exact verification commands, and pass/fail outputs.
- Existing engines still pass their regression tests.

## Immediate Next Dispatches

Dispatch these in order. WP1 and WP2 can run in parallel after the coordinator creates separate worktrees; WP3 waits for WP2; WP4 waits for WP3; WP5 drafts in parallel but finalizes after WP4; WP7/WP8 start after WP6 identifies the stable native Grok source.

**Dispatch 1 - WP1 Contract Tests**

WHAT: Add fake Grok contract tests and opt-in live test skeletons.

SCOPE: `tests/axeval/grok_contract_test.go`, minimal AX runner/type changes, `docs/ax-eval.md`.

GATE: Fake binary covers success, error, malformed output, thought redaction, empty output, permission hang, max turns, resume, and process kill. Live tests are skipped unless env vars are set.

**Dispatch 2 - WP2 Engine Infrastructure**

WHAT: Add `AdapterPreparer`, env scrub policy, Grok private artifact exclusions, and error catalog support.

SCOPE: `internal/types`, `internal/engine/loop*`, `internal/dispatch`, `internal/sanitize`.

GATE: Existing engine tests pass; new tests prove prepare ordering, scrubbed env, private artifact exclusion, and predeclared session ID persistence.

**Dispatch 3 - WP3 Grok Adapter**

WHAT: Implement `GrokAdapter` against the production contract.

SCOPE: `internal/engine/adapter/grok.go`, `grok_test.go`, registry files, `go.mod`, `go.sum`.

GATE: Adapter tests prove exact args, UUID sidecars, streaming parser, thought redaction, error mapping, session mismatch failure, resume args, and private diagnostics.

**Dispatch 4 - WP4 CLI/Config**

WHAT: Add Grok model config, preflight validation, capability matrix, refresh path, and steering/config tests.

SCOPE: `cmd/agent-mux/*`, `internal/config/*`, `internal/engine/provider_guard.*`.

GATE: `config engines --json` is conservative and accurate; bad inputs fail before uncontrolled launch; fake AX passes with Grok registered.

**Dispatch 5 - WP5 Docs/Skill/AX Surface**

WHAT: Update public and agent-facing docs for production Grok support.

SCOPE: README, `docs/*`, `skill/*`, `ax-eval/*`, AX docs.

GATE: Fresh-agent public contract can run fake Grok dispatch from docs alone; no feature is overclaimed.

**Dispatch 6 - WP6 Live Verification**

WHAT: Run local live opt-in verification on candidate source and installed binary.

SCOPE: no default code edits; failures route back to owning worker.

GATE: live headless, async, resume/steer, sanitized failure, and installed-binary checks pass.

**Dispatch 7 - WP7 Gaal Native**

WHAT: Add native Grok discovery/parser/schema/command support in Gaal.

SCOPE: Gaal files listed in WP7.

GATE: Gaal fixture and integration tests pass with no auth/config/debug leakage.

**Dispatch 8 - WP8 Gaal Linkage and Docs**

WHAT: Link native Grok sessions to agent-mux dispatch sidecars and update Gaal docs/skill.

SCOPE: Gaal sidecar/render/activity/docs/skill files listed in WP8.

GATE: live cross-system dispatch appears in Gaal with matching Grok UUID and dispatch ID; agy sidecar regressions pass.
