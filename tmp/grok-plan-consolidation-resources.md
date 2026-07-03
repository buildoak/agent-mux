# Grok Integration Resource Allocation Plan

## Budget Principle

The budget is a ceiling, not a target. Do not spend 100 GPT-5.5 high workers unless a gate produces new uncertainty that parallel evidence can actually resolve.

Default worker class:
- Use GPT-5.5 high for bounded implementation, test writing, fixture work, docs, and ordinary verification.
- Use GPT-5.5 xhigh only for cross-cutting decisions where a wrong merge creates expensive rework: contract reconciliation, safety/privacy pre-mortem, Gaal source-priority choice, and final release acceptance.
- Count xhigh workers as part of the same worker budget. They are upgrades, not extra free capacity.

The allocation should buy coverage, precision, or faster stop decisions. It should not create multiple workers on the same files without an explicit merge owner.

## Total Recommended Worker Budget

Recommended planned spend: 56 worker slots.

- 48 GPT-5.5 high slots.
- 8 GPT-5.5 xhigh slots.
- 44 slots held unused unless scaling rules below trigger.

Target concurrency:
- Batch 1: 12 workers total, with at most 8 write workers.
- Normal implementation: at most 12 concurrent write workers across both repos.
- Verification fanout: up to 16 concurrent read-only/verifier workers after deterministic tests pass.
- Live Grok calls: max 1 live canary at a time until auth/quota/error handling is proven, then max 2.

Recommended stop posture:
- If Batch 1 cannot make the adapter API, Grok adapter, fake AX, and privacy scrub pass deterministic tests, do not scale to Gaal or docs release work.
- If Gaal source priority remains unresolved after fixture and one live-source scout, do not claim Gaal support. Ship agent-mux Grok without Gaal attribution claims.

## Phase-by-Phase Allocation

| Phase | Workers | Effort | Purpose | Gate Before Next Phase |
| --- | ---: | --- | --- | --- |
| 0. Contract lock | 4 | 2 high, 2 xhigh | Reconcile the four reports into one executable contract and confirm no source/layout surprise blocks the plan. | Signed contract: headless `grok`, streaming JSON, prompt file, UUID session, conservative capability matrix, private diagnostics policy. |
| 1. Agent-mux core and adapter | 16 | 14 high, 2 xhigh | Add adapter prepare hook, Grok adapter, preflight, model/cache plumbing, private artifact exclusions, and fake binary tests. | `go test ./...` plus focused Grok adapter/config/preflight tests pass with no existing engine regression. |
| 2. Agent-mux AX/docs/operator surface | 10 | 9 high, 1 xhigh | Add fake AX, live opt-in gates, docs, skill updates, first-run/error text, and fresh-agent contract checks. | Fake AX passes; docs do not claim unproven activity, token, cost, multimodal, Gaal, or live steering semantics. |
| 3. Gaal schema/discovery/parser | 14 | 13 high, 1 xhigh | Add `Engine::Grok`, schema migration, sanitized fixtures, native discovery, parser, transcript/activity/handoff support, and sidecar linkage. | `cargo test`, `tests/run-all.sh`, and Grok fixture integration pass without auth/config/log indexing. |
| 4. Cross-system candidate | 8 | 6 high, 2 xhigh | Build/install candidate binaries, run opt-in live Grok canaries, run Gaal backfill, verify dispatch-to-session linkage, and produce release evidence. | One live `agent-mux -E grok` dispatch has durable `engine=grok` and native `session_id`; Gaal indexes the same session or docs explicitly mark Gaal unavailable. |
| 5. Repair reserve | 4 | 4 high | One bounded repair pass for failed deterministic gates. | If the same gate fails after one repair pass, stop and shrink scope rather than adding workers. |

## Batch 1 Immediate Workers

Batch 1 should start with 12 workers. This is enough to parallelize the hard surfaces without creating merge chaos.

1. Contract reconciler, xhigh, read-only.
   - Scope: reconcile CLI-contract, implementation, runtime adversarial, and operator adversarial reports.
   - Output: final non-code contract decisions for adapter mode, permission default, session identity, error classes, and capability claims.
   - Gate: no unresolved blocker except explicitly deferred ACP/Gaal-rich support.

2. Agent-mux prepare hook worker, high.
   - Owns: `internal/types/types.go`, `internal/engine/loop.go`, `internal/engine/loop_test.go`.
   - Scope: add optional `AdapterPreparer`, call it after artifact dir creation and before `BuildArgs`, handle `adapter_prepare_failed`, preserve current engines.
   - Non-goals: no Grok adapter logic.
   - Gate: loop tests prove prepare ordering, prepare failure, and no behavior change for codex/claude/gemini/agy.

3. Grok adapter worker, high.
   - Owns: `internal/engine/adapter/grok.go`, `internal/engine/adapter/grok_test.go`, `internal/engine/adapter/registry.go`, `internal/engine/adapter/registry_test.go`.
   - Scope: implement `grok` binary, prompt-file args, UUID session sidecar, streaming JSON parser, resume args, session discovery, private diagnostics diagnosis.
   - Non-goals: config model cache, CLI preflight, docs.
   - Gate: adapter unit tests cover text/end/error/thought/unknown events, session mismatch, resume args, and runtime policy.

4. Agent-mux preflight/errors/privacy worker, high.
   - Owns: `cmd/agent-mux/preflight.go`, `cmd/agent-mux/preflight_test.go`, `internal/dispatch/dispatch.go`, `internal/dispatch/dispatch_test.go`, `internal/dispatch/recovery_test.go`.
   - Scope: Grok option validation, error catalog additions, private artifact exclusions for Grok debug/log/trace/session files, recovery prompt privacy.
   - Non-goals: adapter parser.
   - Gate: invalid cross-engine sandbox/permission/model options fail before launch; `ScanArtifacts` excludes Grok private diagnostics.

5. Agent-mux config/model worker, high.
   - Owns: `internal/config/grok_models.go`, `internal/config/config.go`, `internal/config/config_test.go`, `cmd/agent-mux/config_cmd.go`, `cmd/agent-mux/config_cmd_test.go`.
   - Scope: built-in Grok models, conservative capability matrix, optional refresh/cache path, no provider calls in normal config reads.
   - Non-goals: docs wording outside config references.
   - Gate: `config engines --json` reports Grok accurately and does not claim unproven cost/token/activity/multimodal support.

6. Steering/resume worker, high.
   - Owns: `cmd/agent-mux/steer.go`, `cmd/agent-mux/main_test.go` steering cases, focused loop tests only after worker 2 lands.
   - Scope: prove Grok uses inbox/resume semantics and never `--continue`; nudge before session availability fails clearly.
   - Non-goals: adapter `ResumeArgs` implementation, owned by worker 3.
   - Gate: fake resume tests pass for nudge/redirect and missing session failures.

7. Agent-mux fake AX worker, high.
   - Owns: `tests/axeval/grok_contract_test.go`, `tests/axeval/fixture/*` additions, `tests/axeval/CI.md`, `docs/ax-eval.md` AX-specific section.
   - Scope: fake `grok` binary success, streaming error, empty output, malformed JSON, auth prompt, permission prompt, resume, timeout, thought redaction, private artifact exclusions.
   - Non-goals: core adapter unit tests.
   - Gate: `go test -tags axeval -timeout 120s ./tests/axeval -run 'TestGrokFake|TestGrokContract'`.

8. Agent-mux docs/skill worker, high.
   - Owns: `README.md`, `docs/grok.md`, `docs/engines.md`, `docs/cli-reference.md`, `docs/dispatch.md`, `docs/steering.md`, `docs/async.md`, `docs/lifecycle.md`, `skill/SKILL.md`, `skill/references/cli-flags.md`, `skill/references/config-and-profiles.md`, `skill/references/output-contract.md`, `skill/references/first-run.md`.
   - Scope: operator-facing Grok docs, install/version evidence, model naming, permission/sandbox policy, capability caveats, live opt-in variables.
   - Non-goals: claiming Gaal support before Phase 3 passes.
   - Gate: docs grep shows no stale engine list excluding Grok and no optimistic claims.

9. Runtime adversarial verifier, high, read-only except `tmp/` report if needed.
   - Scope: attack process supervision, hanging prompts, max-turn partials, background tasks, private logs, env leakage, provider error classification, and retry/circuit-breaker risks.
   - Gate: produces a blocker list with exact failing tests or signs off.

10. Operator UX adversarial verifier, high, read-only except `tmp/` report if needed.
    - Scope: audit error messages, `config engines`, docs, stale binary traps, model slug confusion, `-e` vs `-E`, and capability wording.
    - Gate: signs off that a fresh operator will not be misled into unsafe or unsupported Grok behavior.

11. Gaal schema/routing worker, high.
    - Owns: `/Users/otonashi/thinking/building/gaal/src/parser/types.rs`, `src/db/schema.sql`, `src/db/schema.rs`, `src/main.rs`, `src/commands/ls.rs`.
    - Scope: add `Engine::Grok`, schema migration/check constraints, CLI engine filters, and minimal routing stubs guarded by tests.
    - Non-goals: parser body, discovery body, docs.
    - Gate: Gaal compiles and old-schema migration accepts `engine='grok'`.

12. Gaal source-priority scout, xhigh, mostly read-only.
    - Owns: no production files in Batch 1 unless explicitly promoted; may write `tests/fixtures/grok/README.md` if fixture policy is settled.
    - Scope: decide whether first production parser should prefer `~/.grok/grok.db` or `~/.grok/sessions/**/updates.jsonl`, using current reports and one bounded local-source inspection if authorized.
    - Gate: source-priority decision with privacy policy and fixture requirements.

Batch 1 sequencing:
- Workers 1, 2, 4, 5, 7, 9, 10, 11, and 12 can start immediately.
- Worker 3 can start against the agreed `AdapterPreparer` contract but must not merge before worker 2.
- Worker 6 can write tests early but should merge only after workers 2 and 3.
- Worker 8 can draft docs early but must merge only after code and capability output are real.

## Parallel Ownership Boundaries

Agent-mux write lanes:

- Core loop lane:
  - `internal/types/types.go`
  - `internal/engine/loop.go`
  - `internal/engine/loop_test.go`
  - Sole owner: prepare hook worker.

- Grok adapter lane:
  - `internal/engine/adapter/grok.go`
  - `internal/engine/adapter/grok_test.go`
  - `internal/engine/adapter/registry.go`
  - `internal/engine/adapter/registry_test.go`
  - Sole owner: Grok adapter worker.

- CLI validation and privacy lane:
  - `cmd/agent-mux/preflight.go`
  - `cmd/agent-mux/preflight_test.go`
  - `internal/dispatch/dispatch.go`
  - `internal/dispatch/dispatch_test.go`
  - `internal/dispatch/recovery_test.go`
  - Sole owner: preflight/errors/privacy worker.

- Config/model lane:
  - `internal/config/grok_models.go`
  - `internal/config/config.go`
  - `internal/config/config_test.go`
  - `cmd/agent-mux/config_cmd.go`
  - `cmd/agent-mux/config_cmd_test.go`
  - Sole owner: config/model worker.

- Steering lane:
  - `cmd/agent-mux/steer.go`
  - selected tests in `cmd/agent-mux/main_test.go`
  - no production loop changes unless routed back to the core loop lane.
  - Sole owner: steering/resume worker.

- AX lane:
  - `tests/axeval/grok_contract_test.go`
  - `tests/axeval/fixture/*` Grok additions
  - `tests/axeval/CI.md`
  - `docs/ax-eval.md` AX section
  - Sole owner: fake AX worker.

- Agent-mux public surface lane:
  - `README.md`
  - `docs/grok.md`
  - `docs/engines.md`
  - `docs/cli-reference.md`
  - `docs/dispatch.md`
  - `docs/steering.md`
  - `docs/async.md`
  - `docs/lifecycle.md`
  - `skill/SKILL.md`
  - `skill/references/*` Grok-relevant files
  - Sole owner: docs/skill worker.

Gaal write lanes:

- Gaal schema/engine lane:
  - `src/parser/types.rs`
  - `src/db/schema.sql`
  - `src/db/schema.rs`
  - `src/main.rs`
  - `src/commands/ls.rs`
  - Sole owner: schema/routing worker.

- Gaal discovery lane:
  - `src/discovery/grok.rs`
  - `src/discovery/discover.rs`
  - `src/discovery/mod.rs`
  - related discovery tests
  - Sole owner: discovery worker, after source-priority gate.

- Gaal parser lane:
  - `src/parser/grok.rs`
  - Grok parser tests
  - `src/parser/mod.rs` only through a small coordinator-owned integration patch after schema/routing lands.
  - Sole owner: parser worker.

- Gaal sidecar lane:
  - `src/discovery/agent_mux.rs`
  - `src/discovery/agy.rs` regression adjustments if sidecar API generalizes
  - `src/commands/activity.rs` dispatch-link display
  - Sole owner: sidecar/link worker.

- Gaal rendering/commands lane:
  - `src/commands/transcript.rs`
  - `src/commands/handoff.rs`
  - `src/render/session_md.rs`
  - `src/commands/find.rs` only if search/filter support is proven
  - Sole owner: render/commands worker.

- Gaal fixtures/integration lane:
  - `tests/fixtures/grok/**`
  - `tests/integration/grok.rs`
  - fixture privacy tests
  - Sole owner: fixture/integration worker.

- Gaal docs/skill lane:
  - `README.md`
  - `docs/architecture.md`
  - `docs/formats.md`
  - `docs/commands/*.md` Grok-relevant updates
  - `skill/SKILL.md`
  - `skill/references/verb-reference.md`
  - Sole owner: Gaal docs worker.

Conflict rule:
- If a worker needs a file outside its lane, it must report the need instead of editing it.
- Coordinator performs small integration patches only after reviewing both lane outputs.
- No worker reverts another lane. Conflicts are resolved by forward edits.

## Verifier/Adversarial Allocation

Planned verifier slots inside the 56-worker recommendation:

| Role | Count | Effort | Timing | Acceptance Signal |
| --- | ---: | --- | --- | --- |
| Contract judge | 1 | xhigh | Phase 0 | Confirms the first release is headless CLI, not ACP, and names all deferred capabilities. |
| Agent-mux unit verifier | 2 | high | Phase 1 | Runs focused adapter/loop/config/preflight tests and reports exact failures. |
| Agent-mux regression verifier | 2 | high | Phase 1/2 | Runs `go test ./...` and checks codex/claude/gemini/agy behavior did not regress. |
| Runtime adversary | 2 | high | Phase 1/2 | Exercises hangs, malformed output, private logs, max turns, process kill, and provider error cases. |
| Privacy/security adversary | 1 | xhigh | Phase 1/2 | Attempts to leak `auth.json`, debug logs, trace contents, env secrets, thought chunks, and private Grok session files. |
| Operator UX adversary | 1 | high | Phase 2 | Audits docs, errors, config output, model naming, install/version instructions. |
| Fresh-agent AX verifier | 2 | high | Phase 2 | Cold worker can use public docs/help to run fake Grok dispatch without hidden machine assumptions. |
| Gaal parser verifier | 2 | high | Phase 3 | Validates fixture indexing, search, transcript, facts, usage, and no private file ingestion. |
| Gaal source-priority judge | 1 | xhigh | Phase 3 | Decides SQLite vs session-dir priority from evidence, not preference. |
| Cross-system live verifier | 2 | high | Phase 4 | Opt-in live dispatch appears in agent-mux metadata and, if claimed, Gaal. |
| Final release board | 2 | xhigh | Phase 4 | One release judge and one adversarial judge sign off or shrink scope. |

Verifier non-goals:
- Verifiers do not edit implementation files.
- Verifiers do not run unbounded live Grok batches.
- Verifiers do not accept "completed" as success without checking result JSON, metadata, artifacts, and tests.

## Scaling Rules Up To 100

Start with 12 workers. Scale only at explicit gates.

Scale from 12 to 28 workers only if:
- Worker 2 lands the prepare hook without existing engine regressions.
- Worker 3 has a compileable Grok adapter branch or a concrete blocker.
- Fake output shapes are stable enough to test.
- Privacy artifact exclusions have tests.

Use the 28-worker tranche for:
- Completing Phase 1 implementation lanes.
- Adding fake AX breadth.
- Running runtime/operator adversaries.
- Preparing docs behind code reality.

Scale from 28 to 56 workers only if:
- `go test ./...` is green or failing only on known Grok tests assigned to active repair workers.
- Fake AX covers success, error, thought redaction, timeout, resume, and privacy.
- Capability matrix is conservative.
- Gaal source-priority decision is made.

Use the 56-worker tranche for:
- Gaal implementation lanes.
- Cross-system tests.
- Docs/skill completion.
- Final release board.

Use slots 57-100 only under these evidence-backed conditions:

- Up to 8 extra high workers for fake-binary red-team expansion if new Grok event types, auth prompts, or background-task behavior appear.
- Up to 8 extra high workers for existing-engine regression repair if codex/claude/gemini/agy tests fail because of shared loop/config changes.
- Up to 8 extra high workers for Gaal parser tournament if SQLite and `updates.jsonl` disagree and both sources look viable.
- Up to 6 extra high workers for fresh-agent AX if docs are confusing or cold workers misuse `grok`.
- Up to 6 extra high workers for live canary failure triage after one explicit operator-approved live run fails.
- Up to 4 extra xhigh workers for incident-level privacy, destructive-permission, or release-blocking architecture disputes.

Never scale because:
- "We still have budget."
- Multiple workers can make the same patch faster.
- The verifier is weak and more implementers might compensate.
- Live Grok calls are tempting as a substitute for fake deterministic coverage.

## Stop/Abort Conditions

Abort production integration and shrink scope to prototype if any of these hold:

- The installed `grok` no longer supports the required headless contract: `--prompt-file`, `--output-format streaming-json` or final JSON fallback, `--session-id <uuid>`, and exact `--resume <uuid>`.
- Grok cannot run noninteractively without either hanging on permission prompts or requiring unsafe unsandboxed approval.
- The adapter cannot prevent public exposure of thought chunks, auth/config files, debug logs, trace contents, private session files, or env secrets.
- `max_turns_reached`, JSON `error`, auth/subscription, model-not-found, and malformed output cannot be classified without misleading completed results.
- Existing agent-mux engines regress and the regression is not fixed within one repair pass.
- `config engines --json` cannot be made conservative enough for supervising agents to route safely.
- Gaal cannot index Grok from sanitized fixtures without reading auth/config/log files.
- Gaal source priority is unclear after the source-priority judge and one fixture/live-source scout.
- The implementation requires broad destructive permissions, trace upload, native Grok subagents, memory, plugins, MCPs, or `best-of-n` for the first release.
- Live canary failures indicate auth/quota/provider behavior that cannot be bounded by docs, preflight, or circuit-breaker policy.

Abort scale-up, not necessarily the whole project, if:
- A worker edits outside its lane.
- Two workers repeatedly conflict on the same file.
- A verifier cannot name concrete evidence.
- Marginal workers are producing duplicate summaries instead of new tests, patches, or decisions.

## Coordinator Merge Strategy

Merge order:

1. Merge contract lock.
   - Accept one final contract: headless `grok`, prompt-file, streaming JSON, generated UUID, exact resume, no Grok subagents/memory/web by default, private diagnostics.

2. Merge adapter API.
   - Land `AdapterPreparer` and loop ordering first.
   - Run focused loop tests and `go test ./internal/engine ./internal/types`.
   - This patch should be backward-compatible and worth keeping even if Grok is later hidden.

3. Merge Grok adapter behind explicit engine selection.
   - Land adapter, registry, parser tests, session sidecar, and runtime policy.
   - Do not update default profiles.
   - Do not claim activity tracking, token usage, cost usage, multimodal, or Gaal support.

4. Merge preflight/privacy/config.
   - Add Grok option validation, error catalog entries, private artifact exclusions, model cache/capability matrix.
   - Run `go test ./internal/dispatch ./internal/config ./cmd/agent-mux`.

5. Merge fake AX.
   - Run `go test -tags axeval -timeout 120s ./tests/axeval -run 'TestGrokFake|TestGrokContract'`.
   - Then run `go test ./...`.

6. Merge agent-mux docs/skill.
   - Docs must describe exactly what the code and tests prove.
   - Grok stays explicit opt-in.

7. Merge Gaal schema first.
   - Add engine enum/schema/check migration before parser/discovery.
   - Run `cargo test` focused on schema and engine filters.

8. Merge Gaal fixtures/discovery/parser.
   - Land sanitized fixture before broad parser claims.
   - Parser must tolerate unknown shapes and avoid private files.
   - Run `cargo test` and `tests/run-all.sh`.

9. Merge Gaal sidecar/render/docs.
   - Agent-mux sidecars are links, not transcript truth.
   - Full Grok UUID stays canonical.
   - Gaal docs must state source priority and privacy exclusions.

10. Run cross-system candidate.
    - Build/install local candidate binaries.
    - Capture `agent-mux --version`, `agent-mux config engines --json`, `command -v grok`, `which -a grok agent`, and `grok --version`.
    - Run opt-in live tests only after deterministic gates pass.

Rollback sequence:
- First rollback public routing: hide Grok from profiles/docs and stop advertising production support.
- If adapter is unsafe, remove or gate registry exposure. Keep `AdapterPreparer` if tests show it remains generally useful.
- If model cache misbehaves, disable Grok refresh and keep static built-ins.
- If Gaal parser is wrong, remove Grok from default backfill while preserving explicit guarded `--engine grok` only if safe.
- Do not destructively rewrite Gaal DBs to remove `grok`; forward-migrate or hide from defaults.

## Final Acceptance Board

Final release requires this board to sign off. Any "no" either blocks release or narrows the release claim.

| Seat | Effort | Must Verify |
| --- | --- | --- |
| Coordinator/release owner | xhigh | Scope matches first-pass headless adapter; deferred ACP/tool-attribution/Grok subagents/Gaal-rich features are explicit. |
| Agent-mux runtime verifier | high | `go test ./...`, focused Grok tests, fake AX, process supervision, resume, timeout, parse-error, and privacy tests pass. |
| Agent-mux operator verifier | high | Config output, errors, docs, skill, and first-run flow are accurate and conservative. |
| Privacy/security verifier | xhigh | No public result/artifact/recovery path exposes thought chunks, auth/config/log/trace/session private material, or env secrets. |
| Existing-engine regression verifier | high | codex, claude, gemini, and agy adapter/config/steering behavior still passes baseline tests. |
| Gaal verifier | high | Gaal schema, fixture, discovery, parser, transcript, search/activity/handoff, and sidecar linkage pass, or Gaal support is explicitly not claimed. |
| Fresh-agent AX verifier | high | A cold worker can use only public docs/help to run fake Grok dispatch and interpret failures correctly. |
| Live canary operator | high | Explicitly approved live Grok sync/async/resume canaries pass within quota and write sanitized evidence. |
| Final adversarial judge | xhigh | Attempts to invalidate the release through unsafe permissions, bad capability claims, stale binary, source skew, and rollback gaps. |

Minimum final acceptance commands:

```bash
cd /Users/otonashi/thinking/building/agent-mux-grok
go test ./...
go test ./internal/engine/adapter -run 'TestGrok'
go test ./internal/engine -run 'Test.*Prepare|Test.*Grok|Test.*Resume'
go test ./cmd/agent-mux -run 'Test.*Grok|Test.*ConfigEngines|Test.*Preflight'
go test ./internal/config -run 'Test.*Grok'
go test -tags axeval -timeout 120s ./tests/axeval -run 'TestGrokFake|TestGrokContract'
go build -o ./agent-mux ./cmd/agent-mux
./agent-mux config engines --json
```

If Gaal support is claimed:

```bash
cd /Users/otonashi/thinking/building/gaal
cargo test
./tests/run-all.sh
cargo test --test integration grok
```

Live opt-in gates, run only after deterministic gates and operator approval:

```bash
cd /Users/otonashi/thinking/building/agent-mux-grok
AX_EVAL_GROK_LIVE=1 go test -tags axeval -timeout 5m ./tests/axeval -run TestGrokLiveHeadless
AX_EVAL_GROK_LIVE_ASYNC=1 go test -tags axeval -timeout 5m ./tests/axeval -run TestGrokLiveAsync
AX_EVAL_GROK_LIVE_RESUME=1 go test -tags axeval -timeout 5m ./tests/axeval -run TestGrokLiveResume
```

Final board decision:
- Ship production-supported Grok only if all required seats are green.
- Ship experimental Grok if agent-mux deterministic gates pass but live/Gaal evidence is incomplete.
- Do not ship Grok if privacy, permission, process supervision, or existing-engine regression gates fail.
