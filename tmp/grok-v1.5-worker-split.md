# Grok v1.5 Worker Split

Date: 2026-07-06
Target branch: `grok/v1.5-enhanced-contract`
Base artifacts: `tmp/grok-v1.5-architecture.md` at `08484a8`, `tmp/grok-v1.5-adversarial-audit.md` at `b0445074`

## Objective

Turn the Grok v1.5 architecture and adversarial audit into isolated GPT-5.5-high worker tasks that can be dispatched with minimal merge conflict risk and clear acceptance gates.

The implementation target remains narrow:

- JSON-schema worker reports for text/code dispatches.
- AgentMUX-owned prompt-json transport for text-only blocks.
- H3 read-only CLI drift snapshots.
- Fake/no-spawn tests that keep rejected future Grok features rejected.
- No ACP/stdio, media, voice, video, web/X search, memory, subagents, plugin/MCP, native tool telemetry, token/cost, or Gaal-native indexing in this branch.

## Resolved Architecture vs Audit Decisions

1. Public `worker_report.json` must be sanitized canonical JSON, never raw model JSON. The report package owns validation, redaction, path filtering, and rendering before any parser writes the sidecar.
2. `grok_prompt.json` and `grok_resume_*.json` must be private scanner exclusions before any prompt-json transport task writes them. `worker_report.json` stays public by exact filename behavior, not by broad `grok_*` behavior.
3. Grok explicit `engine_opts` should become allowlist-first. User-supplied raw/native keys such as `prompt-json`, `json-schema`, `tools`, `disallowed-tools`, `check`, media/search/memory/subagent/plugin/MCP/trace/export keys, and adapter-private keys are rejected before artifact creation or Grok spawn.
4. Prompt-json oversize must surface as `invalid_args`, not `adapter_prepare_failed`. Use a typed adapter-prepare error bridge before the prompt-json worker relies on size validation inside `Prepare`.
5. `DispatchResult.status` remains transport-level in v1.5. `WorkerReportV1.status` is task-semantic. A valid report with `"status":"blocked"` or `"failed"` can still produce a completed dispatch if Grok transport succeeded; machine consumers inspect `worker_report.json`.
6. Report-mode JSON output is fake-gated as compact one-line JSON. Multiline JSON must have an explicit test and outcome. Do not publicly claim stable real-Grok prompt-json/json-schema support until a separate live opt-in proof runs.
7. H3 drift snapshots are manual/local evidence, not default CI or universal merge requirements.
8. ACP/stdio is a separate `grok/acp-stdio-spike` branch. Media/voice/video belongs to a separate `xai-media` or `grok-media` engine track.

## Common Worker Contract

Use GPT-5.5 with high reasoning. Workers are not alone in the codebase: do not revert unrelated edits, keep writes inside the assigned ownership set, and adapt to earlier accepted worker commits.

Every implementation worker must:

- Read `tmp/grok-v1.5-architecture.md` and `tmp/grok-v1.5-adversarial-audit.md`.
- Preserve v1 default Grok behavior unless the task explicitly changes an opt-in v1.5 path.
- Avoid live/provider-costing Grok jobs.
- Avoid installing/updating binaries.
- Avoid mutating global Grok config.
- Commit only its scoped changes on its task branch.
- Report `Done / Found / Evidence / Blocked / Next`, plus changed files and commit hash.

Suggested dispatch shape:

```bash
agent-mux -P=lifter -m gpt-5.5 -e high --async \
  --cwd /Users/otonashi/thinking/building/agent-mux-grok-premerge-validation \
  --prompt-file <task-prompt.md>
```

## Sequencing Overview

Privacy blockers first:

- `T1 report-contract-and-sanitizer` and `T2 grok-artifact-privacy` may run in parallel with each other.
- No adapter task may write `worker_report.json`, `grok_prompt.json`, or `grok_resume_*.json` until T1 and T2 are accepted.

Independent foundation:

- `T3 grok-preflight-allowlist` and `T4 typed-adapter-prepare-errors` can run in parallel with T1/T2 if coordinator capacity allows, because their write sets are disjoint.
- Adapter work waits for T1, T2, T3, and T4.

Adapter bottleneck:

- `T5 grok-prompt-json-transport` and `T6 grok-structured-report-parser` both touch `internal/engine/adapter/grok.go` and must be sequenced. Run T5 first, T6 second.

Test/docs/snapshot:

- `T7 grok-v1.5-ax-fake-contract-tests` runs after T3, T5, and T6.
- `T8 grok-h3-drift-snapshot` is independent and may run after privacy blockers, but it must stay build-tagged and non-default.
- `T9 grok-v1.5-docs-and-skill` runs last, after fake gates. If no live proof ran, docs must say experimental/fake-gated.
- `T10 grok-acp-stdio-spike` and `T11 grok-media-track` are not part of the v1.5 merge branch.

## T1 - report-contract-and-sanitizer

WHAT:

Create the cross-engine worker report contract and privacy-safe renderer/schema primitives.

SCOPE:

- Add `WorkerReportV1`, validation, canonical sanitization, renderer, and compact JSON schema builder.
- Prefer `internal/report` over `internal/types` because v1.5 does not add a `DispatchResult.worker_report` field.
- Enforce schema id `agent-mux.worker-report.v1`.
- Enforce status enum `done|partial|blocked|failed`.
- Enforce bounded strings and evidence kinds `command|test|file|artifact|source|manual|live`.
- Redact token-like substrings, `PRIVATE_GROK_*` canaries, private Grok filenames, and unsafe absolute paths before any public use.
- Return sanitized canonical report JSON bytes for sidecar persistence.

NON-GOALS:

- Do not touch Grok adapter, preflight, dispatch scanner, docs, or AX tests.
- Do not add top-level fields to `types.DispatchResult`.
- Do not introduce a JSON schema dependency unless manual schema generation is proven too fragile.

FILES/OWNERSHIP:

- Own: `internal/report/*`
- Own tests: `internal/report/*_test.go`
- Avoid: `internal/engine/adapter/grok.go`, `internal/dispatch/dispatch.go`, `cmd/agent-mux/preflight.go`

GATE:

- Raw valid model report cannot become public until sanitized.
- Unsafe paths outside cwd/artifact dir/durable dispatch store are rejected or redacted.
- Private artifact names in `files_changed` and `artifacts` are rejected or redacted.
- Renderer emits compact Done/Found/Evidence/Blocked/Next text.
- Schema builder and validator are tested against the same golden cases where practical.

TESTS:

```bash
go test ./internal/report -count=1
```

REPORT:

Return changed files, commit hash, validator behavior summary, and exact test command output summary.

## T2 - grok-artifact-privacy

WHAT:

Close the prompt-json public-scanning blocker before any prompt-json transport lands.

SCOPE:

- Update artifact scanning privacy rules for `grok_prompt.json`, `grok_resume_*.json`, and future private Grok JSON diagnostics.
- Keep `worker_report.json` public by exact filename behavior.
- Extend recovery-prompt tests so prompt-json files never appear in public artifact lists or recovery prompts.
- Add canary filenames/content to prove prompt-json sidecars remain private.

NON-GOALS:

- Do not write prompt-json sidecars in the adapter.
- Do not implement worker reports.
- Do not broaden the scanner so all JSON files become private.

FILES/OWNERSHIP:

- Own: `internal/dispatch/dispatch.go`
- Own tests: `internal/dispatch/dispatch_test.go`
- May touch: `tests/axeval/grok_contract_test.go` only for the existing private-artifact exclusion list if needed; coordinate with T7 if both are active.

GATE:

- `ScanArtifacts` includes a public `worker_report.json`.
- `ScanArtifacts` excludes `grok_prompt.json`, `grok_resume_1.json`, `grok_resume_1.debug.log`, `grok_private*.json`, `grok.*`, `grok-*`, auth/config/cache/session-like files.
- `BuildRecoveryPrompt` lists only public artifacts.

TESTS:

```bash
go test ./internal/dispatch -run 'TestScanArtifacts|TestNewDispatchErrorGrokSafetyCodesArePublic' -count=1
```

REPORT:

Return changed files, commit hash, exact scanner behavior for `worker_report.json` vs prompt-json files, and test output summary.

## T3 - grok-preflight-allowlist

WHAT:

Replace Grok explicit-option handling with allowlist-first validation and add v1.5 owned options.

SCOPE:

- Allow explicit safe Grok controls only: `sandbox`, positive `max-turns`/`max_turns`, `effort` if already supported, `grok-prompt-transport`, and `grok-worker-report-schema`.
- Allow `grok-prompt-transport=prompt-file|prompt-json`.
- Allow `grok-worker-report-schema=agent-mux.worker-report.v1` only when prompt transport is `prompt-json`.
- Canonicalize missing prompt transport to `prompt-file`.
- Delete stale inherited report-schema options when not explicit.
- Reject explicit adapter-private keys such as `grok-session-id` and `grok-prompt-path`.
- Reject unknown explicit Grok `engine_opts` before artifact creation or Grok spawn.
- Keep inherited default cleanup behavior for Codex-like defaults.

NON-GOALS:

- Do not implement prompt-json args or report parsing.
- Do not touch Grok adapter.
- Do not add media/search/ACP support.

FILES/OWNERSHIP:

- Own: `cmd/agent-mux/preflight.go`
- Own tests: `cmd/agent-mux/preflight_test.go`

GATE:

- Raw/native keys are rejected: `prompt-json`, `json-schema`, `tools`, `disallowed-tools`, `check`, `best-of-n`, media/voice/video/image keys, `x-search`, `twitter-search`, `web-search`, `disable-web-search`, `memory`, `subagents`, `agents`, `mcp`, `plugin`, `plugins`, `hooks`, `trace`, `trace-upload`, `export`, `debug-file`, `worktree`, `fork-session`, `continue`, `allow`, `deny`.
- Owned v1.5 option pair passes only with exact values.
- `grok-worker-report-schema` without `prompt-json` transport fails with `invalid_args`.
- Unknown explicit Grok keys fail.
- Existing inherited default canonicalization tests still pass.

TESTS:

```bash
go test ./cmd/agent-mux -run 'TestPreflightGrok' -count=1
```

REPORT:

Return changed files, commit hash, list of accepted explicit keys, list of rejected future feature groups, and test output summary.

## T4 - typed-adapter-prepare-errors

WHAT:

Add a narrow typed prepare-error bridge so adapter `Prepare` can surface public error codes such as `invalid_args`.

SCOPE:

- Add a small typed error carrier in `internal/types` or another non-cycling package.
- Teach `internal/engine/loop.go` to convert that typed prepare error into the requested `DispatchError` code/message/hint.
- Keep ordinary prepare errors mapped to `adapter_prepare_failed`.
- Add loop tests proving typed prepare `invalid_args` survives and untyped prepare errors still become `adapter_prepare_failed`.

NON-GOALS:

- Do not implement Grok prompt-json oversize itself.
- Do not alter adapter interface shape unless unavoidable.
- Do not change non-prepare error behavior.

FILES/OWNERSHIP:

- Own: `internal/types/types.go` or a small new internal package for prepare errors.
- Own: `internal/engine/loop.go`
- Own tests: `internal/engine/loop_test.go`, possibly `internal/types/types_test.go`

GATE:

- Fake adapter prepare returns typed `invalid_args`; dispatch result error code is `invalid_args`.
- Existing prepare failure test still returns `adapter_prepare_failed`.
- No import cycle between `adapter`, `types`, `dispatch`, and `engine`.

TESTS:

```bash
go test ./internal/engine ./internal/types -run 'Prepare|AdapterPrepare' -count=1
```

REPORT:

Return changed files, commit hash, public error-code mapping evidence, and test output summary.

## T5 - grok-prompt-json-transport

WHAT:

Implement opt-in AgentMUX-owned prompt-json transport without changing default v1 dispatch behavior.

SCOPE:

- Add Grok prompt transport enum/state: `prompt-file` default, `prompt-json` opt-in.
- Write pretty private sidecars `grok_prompt.json` and `grok_resume_<n>.json` only in prompt-json mode.
- Pass compact JSON directly as `--prompt-json <json-string>` argv; do not pass shell substitutions.
- Use text-only blocks built from `SystemPrompt` and `Prompt`.
- Add compact JSON size ceiling and return typed `invalid_args` if exceeded.
- Keep prompt-file default byte-for-byte compatible with current tests.
- Resume uses the same prompt transport selected by the initial run.
- Keep report schema options inert except for including `--json-schema` only when the report-parser integration is ready, or leave a guarded placeholder for T6. Prefer no `--json-schema` until T6 to avoid half-enabled report mode.

NON-GOALS:

- Do not parse JSON reports.
- Do not write `worker_report.json`.
- Do not support image/file/audio/video/pdf/url/tool blocks.
- Do not touch docs or AX tests beyond adapter unit tests.

FILES/OWNERSHIP:

- Own: `internal/engine/adapter/grok.go`
- Own tests: `internal/engine/adapter/grok_test.go`
- Depends on accepted T2, T3, T4.

GATE:

- Default args still use `--prompt-file`, `--output-format streaming-json`, and private `grok_prompt.md`.
- Prompt-json mode uses `--prompt-json`, no `--prompt-file`, private `grok_prompt.json`, and compact text-only JSON.
- Prompt-json sidecars are not public artifacts because T2 is already accepted.
- Oversize prompt-json fails before spawn with `invalid_args`.
- Resume prompt-json uses `grok_resume_1.json` and `--resume <uuid>` without `--session-id` or `--sandbox`.

TESTS:

```bash
go test ./internal/engine/adapter -run 'TestGrok' -count=1
go test ./cmd/agent-mux -run 'TestPreflightGrok' -count=1
go test ./internal/dispatch -run 'TestScanArtifacts' -count=1
```

REPORT:

Return changed files, commit hash, default argv compatibility evidence, prompt-json argv/sidecar evidence, oversize error evidence, and test output summary.

## T6 - grok-structured-report-parser

WHAT:

Wire opt-in Grok JSON-schema report mode through the adapter and sanitized `worker_report.json`.

SCOPE:

- When `grok-worker-report-schema=agent-mux.worker-report.v1`, pass compact schema through `--json-schema` and use `--output-format json`.
- Parse compact one-line direct report objects.
- Parse compact one-line Grok wrapper objects containing report JSON text.
- Map Grok JSON error objects through existing error classification/sanitization.
- Drop/ignore `thought` fields in wrappers.
- Validate and sanitize through `internal/report` before rendering or sidecar write.
- Write only sanitized canonical `worker_report.json`.
- Render report to Done/Found/Evidence/Blocked/Next response text.
- Preserve session mismatch as hard failure.
- Define status semantics in tests: top-level dispatch status is transport-level; report status is task-semantic.
- Add explicit multiline JSON behavior test. If full stdout-after-exit parsing is not implemented, multiline JSON must fail as `output_parse_error` and docs must stay conservative.

NON-GOALS:

- Do not add `DispatchResult.worker_report`.
- Do not implement full ACP events or native tool telemetry.
- Do not claim live Grok prompt-json support.
- Do not broaden report mode to other engines.

FILES/OWNERSHIP:

- Own: `internal/engine/adapter/grok.go`
- Own tests: `internal/engine/adapter/grok_test.go`
- May use: `internal/report/*` only via public APIs from T1.
- Depends on accepted T1 and T5.

GATE:

- Direct report JSON validates, writes sanitized `worker_report.json`, and renders text.
- Wrapper text report validates and preserves session ID.
- Wrapper `thought` canary never appears in event text, response, sidecar, or scanner result.
- Invalid report JSON fails as `output_parse_error` when no trusted final response exists.
- Report status `failed`/`blocked` remains task-semantic and is visible in rendered report/sidecar.
- Existing streaming-json fake/unit tests still pass.

TESTS:

```bash
go test ./internal/engine/adapter -run 'TestGrok' -count=1
go test ./internal/report -count=1
```

REPORT:

Return changed files, commit hash, direct/wrapper/error/invalid report evidence, canary redaction evidence, and test output summary.

## T7 - grok-v1.5-ax-fake-contract-tests

WHAT:

Add system-level fake Grok tests for v1.5 report mode and future-feature rejection.

SCOPE:

- Extend fake Grok to log `--prompt-json` and `--json-schema`.
- Add fake modes for direct report JSON, wrapper report JSON, wrapper thought canary, invalid report JSON, and multiline JSON behavior.
- Add no-spawn tests for raw/native rejected keys and future surfaces.
- Prove v1 default fake dispatch still uses prompt-file/streaming-json.
- Prove `worker_report.json` is public, sanitized, and does not include canaries.
- Prove `grok_prompt.json` and `grok_resume_*.json` stay out of public artifacts and recovery prompts.

NON-GOALS:

- Do not implement runtime code.
- Do not run live Grok.
- Do not update docs.

FILES/OWNERSHIP:

- Own: `tests/axeval/grok_contract_test.go`
- May touch: `docs/ax-eval.md` only if test names or contracts need documentation.
- Avoid: `internal/engine/adapter/grok.go`, `cmd/agent-mux/preflight.go`
- Depends on accepted T2, T3, T5, T6.

GATE:

- Fake v1.5 report mode passes through the real `agent-mux --stdin --yes` path.
- Rejected future feature tests fail before fake Grok invocation.
- No `PRIVATE_GROK_*`, token-like string, `~/.grok` private path, `grok_prompt.json`, or raw prompt content appears in stdout, result JSON, `worker_report.json`, recovery prompt, or public artifact list.

TESTS:

```bash
go test -tags axeval -run 'TestGrokFake|TestGrokPrivate|TestGrokV15|TestGrokFuture' ./tests/axeval/ -count=1 -timeout 120s
```

If exact names differ, report the actual test regex used.

REPORT:

Return changed files, commit hash, fake mode list, no-spawn rejection evidence, privacy canary evidence, and test output summary.

## T8 - grok-h3-drift-snapshot

WHAT:

Add read-only, build-tagged H3 Grok CLI drift snapshots.

SCOPE:

- Add `internal/engine/adapter/grok_cli_snapshot_test.go` under build tag `grokdrift`.
- Add fixture under `tests/fixtures/grok-cli/0.2.87/snapshot.json` or equivalent stable fixture path.
- Run only read-only help/version commands.
- Add update mode only with explicit env such as `GROK_DRIFT_UPDATE=1`.
- Normalize flags/subcommands and scrub private paths/env.
- Default `go test ./...` must not shell out to Grok.

NON-GOALS:

- Do not run prompts, `grok models`, `grok inspect`, setup/update/login/logout, exports, traces, MCP/plugin/memory mutations, or provider-costing jobs.
- Do not expand capability matrix or docs based only on help output.

FILES/OWNERSHIP:

- Own: `internal/engine/adapter/grok_cli_snapshot_test.go`
- Own: `tests/fixtures/grok-cli/**`
- May touch docs only if a short non-claiming note is needed; avoid earlier `tmp/grok-*` artifacts.

GATE:

- `go test ./...` does not execute the drift test.
- Tagged test runs read-only commands with timeout and scrubbed environment.
- Snapshot reports added/removed flags but does not auto-expand support.

TESTS:

```bash
go test ./internal/engine/adapter -count=1
go test -tags grokdrift ./internal/engine/adapter -run TestGrokCLISnapshot -count=1 -timeout 120s
```

REPORT:

Return changed files, commit hash, fixture path, command list, default-test non-execution evidence, tagged-test evidence or a clear local-environment blocker.

## T9 - grok-v1.5-docs-and-skill

WHAT:

Update public docs and skill language after fake gates without broadening Grok claims.

SCOPE:

- Document v1 default remains prompt-file/streaming-json.
- Document v1.5 structured reports as AgentMUX-owned, text/code only, opt-in, and task-semantic.
- Document raw `prompt-json` and `json-schema` are not user-facing passthroughs.
- Document `worker_report.json` is sanitized canonical public artifact.
- Document `grok_prompt.json` sidecars are private.
- If live prompt-json/json-schema proof did not run, say fake-gated/experimental rather than stable real-Grok support.
- Keep media/search/memory/subagents/plugin/MCP/tool telemetry/token/cost/Gaal claims negative.

NON-GOALS:

- Do not implement runtime code.
- Do not edit architecture/audit artifacts.
- Do not claim ACP or media support.

FILES/OWNERSHIP:

- Own: `README.md`
- Own: `docs/engines.md`
- Own: `docs/cli-reference.md` if option/result contract changes need CLI docs.
- Own: `docs/ax-eval.md` if fake gates are documented.
- Own: `skill/SKILL.md`
- Own: `skill/references/output-contract.md` if report sidecar belongs there.
- Optional small code-doc note: `internal/config/config.go` Grok notes string only, if accepted by coordinator.
- Depends on T7.

GATE:

- Docs do not market native Grok media/search/tools/ACP or stable prompt-json support without live proof.
- Capability matrix remains conservative.
- Fresh-agent instructions use AgentMUX-owned options, not raw Grok native passthrough.

TESTS:

```bash
go test ./internal/config ./cmd/agent-mux -run 'Test.*Config|Test.*Help|Test.*Engines' -count=1
```

Also run a grep check:

```bash
rg -n 'Grok.*(media|image generation|web search|X search|MCP|plugin|subagent|token|cost|tool telemetry)' README.md docs skill
```

Review matches manually to confirm they remain negative/conservative.

REPORT:

Return changed files, commit hash, doc claim summary, grep-review summary, and test output summary.

## T10 - grok-acp-stdio-spike

WHAT:

Explore ACP/stdio separately from v1.5.

SCOPE:

- Create/work on separate branch `grok/acp-stdio-spike`.
- Fake ACP JSON-RPC server only.
- Investigate `initialize`, `session/new`, `session/prompt`, `session/update`, permission request, and shutdown.
- Produce adoption/non-adoption recommendation.

NON-GOALS:

- Do not merge ACP into `grok/v1.5-enhanced-contract`.
- Do not replace the headless `grok` engine.
- Do not enable plugin/MCP dirs or live provider-costing ACP runs without explicit later authorization.

FILES/OWNERSHIP:

- Own only spike branch files, likely `internal/acp/*`, `internal/engine/adapter/grok_acp.go`, and fake fixtures.
- No writes on v1.5 branch.

GATE:

- Fake JSON-RPC transcript proves lifecycle feasibility or documents blockers.
- Thought chunks redacted.
- Permission prompts fail closed or map to explicit AgentMUX policy.
- Recommendation names whether this should become `grok-acp` or remain deferred.

TESTS:

Spike-local fake tests only; exact command decided by spike branch.

REPORT:

Return branch name, commit hash, fake transcript evidence, blockers, and adoption recommendation.

## T11 - grok-media-track

WHAT:

Keep media/voice/video out of coding dispatch and route it to a future media engine track.

SCOPE:

- Future branch/initiative only: `xai-media` if using xAI API/media models, or `grok-media` only if Grok Build CLI proves named local media outputs.
- Define explicit provider-cost and manual confirmation gates before any live work.
- Outputs must be named, under cwd/artifact dir, non-empty, magic-byte checked, and bounded by size/duration.

NON-GOALS:

- No work on `grok/v1.5-enhanced-contract`.
- No image/audio/video flags in the coding adapter.
- No public claims until fake plus live gates pass.

FILES/OWNERSHIP:

- None for v1.5.

GATE:

- v1.5 rejection tests continue to reject media/voice/video options.

TESTS:

Covered by T3/T7 rejection tests for this branch.

REPORT:

No v1.5 worker dispatch required.

## Parallelization Map

Can run together after this plan lands:

- T1 and T2.
- T3 and T4.
- T8, as long as it does not touch docs being edited elsewhere.

Must be sequenced:

- T5 after T1/T2/T3/T4.
- T6 after T5.
- T7 after T3/T5/T6.
- T9 after T7.

Must stay separate:

- T10 is separate branch `grok/acp-stdio-spike`.
- T11 is separate media track, not a v1.5 implementation task.

## Coordinator Acceptance Gate

After each worker:

1. Check branch/worktree state:

```bash
git status --short
git show --stat --oneline HEAD
```

2. Confirm changed files are within the task ownership set.
3. Read the worker report and inspect the relevant diff.
4. Run the task tests listed above.
5. Do not accept adapter workers until privacy prerequisites are committed.
6. Do not accept docs that claim stable real-Grok prompt-json/json-schema unless the optional live gate has explicit evidence.

Final v1.5 acceptance gate before merge:

```bash
go test ./... -count=1 -timeout 120s
go test -tags axeval -run 'TestGrokFake|TestGrokPrivate|TestGrokV15|TestGrokFuture' ./tests/axeval/ -count=1 -timeout 120s
```

Manual/local H3 evidence, not default CI:

```bash
go test -tags grokdrift ./internal/engine/adapter -count=1 -timeout 120s
```

Optional live proof before stable public prompt-json/json-schema docs:

```text
AX_EVAL_GROK_LIVE_PROMPT_JSON=1
AX_EVAL_ALLOW_PROVIDER_COST=1
```

Live proof also needs disposable `HOME`, cwd, artifact dir, no web/media/memory/subagents/MCP/plugin/trace/export, and a privacy-canary check. Without this, docs must call v1.5 prompt-json/report mode fake-gated or experimental.

## Minimal Branch and Commit Strategy

1. Keep this plan as a standalone commit on `grok/v1.5-enhanced-contract`.
2. For parallel work, branch each worker from that plan commit:
   - `grok/v1.5-report-contract`
   - `grok/v1.5-artifact-privacy`
   - `grok/v1.5-preflight-allowlist`
   - `grok/v1.5-prepare-errors`
   - `grok/v1.5-h3-drift`
3. Merge or cherry-pick accepted foundational commits back into `grok/v1.5-enhanced-contract` after their gates pass.
4. Branch T5 from the integrated foundation branch, then T6 from T5, then T7 from T6, then T9 from accepted fake gates.
5. Each worker should produce one focused commit unless a task naturally needs a test-only follow-up commit.
6. Do not squash away useful task boundaries until final PR preparation.
7. `grok/acp-stdio-spike` and media tracks are separate branches and should not be merged into v1.5.

## Evidence Read

- `tmp/grok-v1.5-architecture.md`
- `tmp/grok-v1.5-adversarial-audit.md`
- `tmp/grok-hard-tier-test-plan.md`
- `internal/engine/adapter/grok.go`
- `internal/engine/adapter/grok_test.go`
- `internal/engine/loop.go`
- `internal/types/types.go`
- `internal/dispatch/dispatch.go`
- `internal/dispatch/dispatch_test.go`
- `internal/dispatch/recovery.go`
- `internal/sanitize/sanitize.go`
- `cmd/agent-mux/preflight.go`
- `cmd/agent-mux/preflight_test.go`
- `internal/config/config.go`
- `tests/axeval/grok_contract_test.go`
- `docs/engines.md`
- `README.md`
- `skill/SKILL.md`
