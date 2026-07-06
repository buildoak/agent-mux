# Grok v1.5 Adversarial Architecture Audit

Audit date: 2026-07-06

Branch/head checked: `grok/v1.5-enhanced-contract` at `08484a8 Add Grok v1.5 architecture plan`.

Artifact audited: `tmp/grok-v1.5-architecture.md`.

Scope note: I did not run live/provider-costing Grok jobs, install/update binaries, or mutate Grok config. This audit is source/artifact inspection only.

## Bottom Line

The architecture is directionally sound: it keeps v1 prompt-file/streaming-json behavior as the default, correctly separates ACP/stdio and media into other tracks, and avoids broad public claims for search, memory, MCP, tool telemetry, cost, token, media, and Gaal-native indexing.

The plan is not ready for high-parallel worker execution as written. Two privacy issues need to be fixed before implementation workers touch runtime code: public `worker_report.json` must not persist unsanitized model output, and `grok_prompt.json` is not private under the current artifact scanner. The worker split also overlaps on `grok.go` and sequences a private-artifact scanner update too late.

## Blockers

### B1. Public `worker_report.json` can leak unsanitized model output

The architecture says to write "validated source JSON" to public `worker_report.json` and let `ScanArtifacts` include it (`tmp/grok-v1.5-architecture.md:144-146`). The sanitizer requirement is phrased only for public result rendering (`tmp/grok-v1.5-architecture.md:138-140`), not for the public sidecar itself. Current artifact scanning includes any file not classified private (`internal/dispatch/dispatch.go:502-520`), and `worker_report.json` is intentionally not private.

Why this blocks merge: a valid worker report can still contain token-like strings, `PRIVATE_GROK_*` canaries, private Grok filenames, or private artifact paths inside `summary`, `evidence`, `verification.output_summary`, `files_changed`, or `artifacts`. If the raw validated JSON is persisted, the public artifact leaks even when the rendered `response` is clean.

Required change:

- Persist only a sanitized canonical `WorkerReportV1`, not raw model JSON.
- Apply the same redaction to every string field before sidecar write, rendered response, persistent result, and recovery exposure.
- Reject or redact `artifacts` and `files_changed` entries that point at private artifact names, including private files under `artifact_dir`.
- Add canary tests proving no canary appears in stdout, `result.json`, `worker_report.json`, recovery prompt, or scanned public artifacts.

Suggested owner: `worker-report-contract` plus `grok-structured-report-parser`; do not let the parser write a sidecar until report sanitization is in place.

### B2. `grok_prompt.json` is currently public-scannable, and Phase 2 writes it before scanner protection

The architecture recommends private prompt-json payload files named `grok_prompt.json` and `grok_resume_<n>.json` (`tmp/grok-v1.5-architecture.md:159-164`) and says they must never appear in public artifacts (`tmp/grok-v1.5-architecture.md:197-202`). Current scanner excludes `grok_prompt.md`, `grok_session.json`, `grok.debug.log`, `grok_resume_`, `grok.`, and `grok-`, but not `grok_prompt.json` (`internal/dispatch/dispatch.go:571-596`). The plan does mention adding scanner protection (`tmp/grok-v1.5-architecture.md:309-315`), but Phase 2 writes `grok_prompt.json` while scanner tests are deferred to Phase 3 (`tmp/grok-v1.5-architecture.md:461-481`).

Why this blocks merge: landing Phase 2 independently can expose the full prompt payload, including system prompt, task prompt, context preamble, and any private task details, as a public artifact.

Required change:

- Move scanner exclusion and recovery-prompt tests for `grok_prompt.json` into the prompt-json transport task or make it a prerequisite task.
- Explicitly test `grok_prompt.json`, `grok_resume_1.json`, and future `grok_*` diagnostics.
- Keep `worker_report.json` public by exact allow behavior, not by broad `grok_*` logic.

Suggested owner: prompt-json transport worker owns this gate if it writes the files.

## Major Findings

### M1. Preflight should be an explicit Grok allowlist, not an expanding denylist

`--stdin` marks every supplied `engine_opts` key as explicit (`cmd/agent-mux/main.go:877-879`). Current Grok preflight rejects known unsafe keys by denylist (`cmd/agent-mux/preflight.go:104-130`), and the v1.5 plan extends that denylist (`tmp/grok-v1.5-architecture.md:276-289`, `tmp/grok-v1.5-architecture.md:331-340`).

This is brittle. Any newly discovered key, typo, native alias, or adapter-private key can be silently accepted and then ignored or interpreted later. For Grok, explicit user-supplied `engine_opts` should be accepted only when they are in a small allowlist: safe public options, owned v1.5 options, and known liveness defaults. Adapter-private keys such as `grok-session-id` and `grok-prompt-path` should not be user-settable.

Required change:

- Replace Grok explicit-option validation with an allowlist-first check.
- Allow `grok-prompt-transport` and `grok-worker-report-schema` only with exact values and source-aware canonicalization.
- Reject unknown explicit Grok keys before artifact creation and before Grok spawn.

### M2. Prompt-json oversize errors cannot currently become `invalid_args`

The architecture requires oversized `--prompt-json` payloads to fail with `invalid_args` (`tmp/grok-v1.5-architecture.md:197-200`). The current loop maps any adapter `Prepare` failure to `adapter_prepare_failed` (`internal/engine/loop.go:268-275`). Since compact prompt-json size is naturally known during prompt composition/preparation, an implementation that follows the architecture literally will return the wrong public error code.

Required change:

- Either calculate the compact prompt-json size in preflight and return `invalid_args`, or add typed adapter preparation errors that preserve public error codes.
- Add a no-spawn test for oversize prompt-json that asserts `invalid_args`, not `adapter_prepare_failed`.

### M3. Worker report semantic status conflicts with transport status unless explicitly defined

`WorkerReportV1.status` allows `done`, `partial`, `blocked`, and `failed` (`tmp/grok-v1.5-architecture.md:131-135`). The parser plan says valid reports become an `EventResponse` (`tmp/grok-v1.5-architecture.md:235-240`). The current `DispatchResult.status` is transport-level (`completed`, `timed_out`, `failed`) (`internal/types/types.go:16-32`), and a normal final `EventResponse` becomes a completed dispatch in the loop (`internal/engine/loop.go:1086-1091` onward).

Risk: a worker report with `"status":"failed"` can produce a top-level `"status":"completed"` result unless the architecture defines this as intentional. That is not necessarily wrong, but it is a machine-consumer trap.

Required change:

- Decide whether `WorkerReportV1.status` is task-semantic while `DispatchResult.status` remains transport-semantic, or whether report `failed`/`blocked` maps to a failed dispatch.
- Test the chosen behavior.
- If top-level status remains completed, docs must tell machine consumers to inspect `worker_report.json` for task-level status.

### M4. Report-mode JSON parsing assumes one stdout line

The architecture relies on `AdapterOutputEventStream` and expects Grok JSON mode to emit one JSON object on stdout (`tmp/grok-v1.5-architecture.md:204-209`). The current engine scanner is line-oriented with a 4 MB per-line buffer and calls `ParseEvent` once per line (`internal/engine/loop.go:90-106`). If Grok emits pretty-printed JSON or a large single-line wrapper, report mode fails as parse/scan error.

Required change:

- Fake-test both compact one-line JSON and a multiline JSON failure mode.
- Either prove live Grok `--output-format json --json-schema` emits compact one-line JSON before claiming support, or add a report-mode output policy that captures full stdout and parses once after process exit.
- Keep the default v1 streaming-json path unchanged.

### M5. Current worker split is not independent

The architecture says the plan should allow independent implementation tasks (`tmp/grok-v1.5-architecture.md:28`) and then proposes independent GPT-5.5-high tasks (`tmp/grok-v1.5-architecture.md:609-646`). But `grok-prompt-json-transport` and `grok-structured-report-parser` both own `internal/engine/adapter/grok.go` and `internal/engine/adapter/grok_test.go` (`tmp/grok-v1.5-architecture.md:618-626`). The prompt-json task also depends on scanner privacy from the later parser task.

Required change:

- Do not run prompt transport and structured parser as parallel write workers.
- Make artifact privacy a prerequisite or part of the prompt transport task.
- Sequence adapter work as: preflight/report primitives first, prompt transport second, parser/report integration third.

### M6. H3 drift snapshot gate is environment-dependent and should be split from merge CI

The H3 plan is good as a drift sensor, but the acceptance gate lists `go test -tags grokdrift` as part of the minimum merge gate (`tmp/grok-v1.5-architecture.md:648-658`). That test intentionally shells out to local `grok --help` (`tmp/grok-v1.5-architecture.md:426-432`) and depends on a local Grok install/version.

Required change:

- Default CI/merge gate should be fake/unit tests plus committed fixture validation.
- The tagged `grokdrift` run should be a manual/local evidence gate, not a universal merge requirement.
- Add timeouts and a scrubbed environment to the drift runner so help commands cannot hang or write local private paths into fixtures.

### M7. Public docs must distinguish fake-gated support from live-proven support

The architecture correctly says prompt-json block shape is inferred and must be live-proved before public docs claim real Grok support (`tmp/grok-v1.5-architecture.md:181-185`). Later it makes the live prompt-json/json-schema gate optional before public docs (`tmp/grok-v1.5-architecture.md:660-673`) while also planning README/docs/skill language for v1.5 (`tmp/grok-v1.5-architecture.md:358-367`, `tmp/grok-v1.5-architecture.md:520-533`).

Required change:

- If live proof is not run before merge, docs should say the option is fake-gated/experimental and should not be advertised as stable real-Grok prompt-json support.
- Capability matrix notes should remain conservative unless fake and live gates both pass, or should explicitly say "AgentMUX-owned structured reports are experimental."

## Minor Findings

### m1. Choose `internal/report` over `internal/types` unless there is a cross-engine result-schema change

The architecture leaves report package placement open (`tmp/grok-v1.5-architecture.md:91-94`, `tmp/grok-v1.5-architecture.md:298-307`). Since v1.5 explicitly avoids adding a top-level `DispatchResult.worker_report` (`tmp/grok-v1.5-architecture.md:144-147`), a dedicated `internal/report` package keeps validation/rendering/schemas isolated from core transport types.

### m2. The non-text prompt block rejection is currently a future guardrail, not an input-surface test

`DispatchSpec` currently has string `Prompt` and `SystemPrompt` fields (`internal/types/types.go:75-84`), not a structured content-block input surface. For v1.5, "text-only" should be enforced by construction. Rejection tests for image/audio/video blocks need a defined place those blocks can enter, otherwise they are fake-only tests of a non-existent API.

### m3. JSON schema and manual validator can drift

The plan intentionally avoids a full schema dependency and uses manual validation (`tmp/grok-v1.5-architecture.md:302-307`). That is reasonable, but the JSON schema sent to Grok and the Go validator must be tested from the same cases. Add golden tests that prove every validator rejection has a corresponding schema constraint where practical.

### m4. Reusable sanitizer is not currently a shared primitive

The existing Grok sanitizer is adapter-local (`internal/engine/adapter/grok.go:149-153` and surrounding `sanitizeGrokDiagnostic`). A report package cannot reuse it cleanly without creating awkward coupling. Move report/public-output redaction into a shared package or give the report package its own tested sanitizer.

## Deferred / Accepted Risks

- ACP/stdio remains correctly split to `grok/acp-stdio-spike`; do not merge it into v1.5.
- Media/voice/video remains correctly split to `xai-media`/`grok-media`; do not add it to coding dispatch.
- `structured_reports` in `EngineCapabilities` can remain deferred until there is a cross-engine consumer.
- Gaal-native indexing remains out of scope. If Gaal later consumes `worker_report.json`, that should be a separate importer/contract.
- Inherited Grok environment/config state remains a v1 baseline risk. v1.5 should not worsen it, and H3 drift tooling should avoid reading or persisting private config details.

## Recommended Consolidator Split

Use sequential gates where files overlap. A safer split:

1. `report-contract-and-sanitizer`
   - Owns `internal/report/*` and tests.
   - Produces sanitized canonical report output, renderer, schema builder, and path/string validation.
   - Gate: canary strings rejected/redacted before sidecar write.

2. `grok-artifact-privacy`
   - Owns `internal/dispatch/dispatch.go` scanner tests.
   - Adds private handling for `grok_prompt.json`, `grok_resume_*.json`, and private Grok JSON diagnostics while keeping `worker_report.json` public.
   - Gate: scan/recovery prompt excludes prompt-json sidecars.

3. `grok-preflight-allowlist`
   - Owns `cmd/agent-mux/preflight.go` and tests.
   - Converts Grok explicit option handling to allowlist-first validation.
   - Gate: no-spawn tests for raw/future/native keys and positive tests for the owned v1.5 pair.

4. `grok-prompt-json-transport`
   - Owns `internal/engine/adapter/grok.go` and `grok_test.go`.
   - Depends on artifact privacy and preflight semantics.
   - Gate: v1 argv unchanged; prompt-json sidecar private; compact argv bounded; resume transport consistent.

5. `grok-structured-report-parser`
   - Same adapter owner, after prompt transport.
   - Depends on report contract.
   - Gate: direct/wrapper/error/invalid report fake tests, no thought/report canary leaks.

6. `grok-h3-drift-snapshot`
   - Owns tagged snapshot test and fixture only.
   - Gate: default tests unaffected; manual local run reports drift without capability expansion.

7. `grok-v1.5-docs`
   - Docs/skill only, after fake gates and with live-proof wording handled explicitly.

Do not run tasks 4 and 5 as parallel write workers.

## Evidence Checked

- `tmp/grok-v1.5-architecture.md`
- `internal/engine/adapter/grok.go`
- `cmd/agent-mux/preflight.go`
- `internal/dispatch/dispatch.go`
- `internal/engine/loop.go`
- `internal/types/types.go`
- `internal/config/config.go`
- `docs/engines.md`
- `README.md`
- `tests/axeval/grok_contract_test.go`
- `tmp/grok-hard-tier-test-plan.md`
- Prior planning artifacts under `tmp/grok-plan-*.md`

No runtime tests were run because this is an audit-only artifact and no code changed.
