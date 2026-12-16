# ax-eval
ax-eval is the behavioral test framework for agent-mux. It dispatches the real binary against a controlled fixture repository, evaluates outcomes with deterministic checks and optional LLM judging, and writes JSON reports for regression tracking.
It exists to answer a system-level question unit tests cannot: when agent-mux runs a worker, streams events, stores artifacts, exposes lifecycle commands, or hands work across async and recovery boundaries, does the whole path behave the way supervising agents actually depend on?
See also [Architecture](./architecture.md) for the runtime model ax-eval is exercising.

## Architecture Overview
ax-eval is compiled only with the `axeval` build tag and lives under `tests/axeval/`.
The runtime flow is:
1. `axeval_test.go` runs `TestMain`, copies the fixture repo into `/tmp`, builds the current `agent-mux` binary, initializes the case registry, and runs the suite.
2. `cases.go` and `cases_v2.go` declare behavioral scenarios as `TestCase` values.
3. `runner.go` turns a case into a real `agent-mux` invocation, supporting sync, async, and async-plus-steer execution.
4. `eval.go` and `eval_v2.go` score the result by checking status, response text, events, stderr, stdout JSON, and artifact files.
5. `judge.go` optionally runs a second dispatch that acts as an LLM judge when deterministic matching is not enough.
6. `ax_report.go` writes `report.json` and `ax-report.json`.
7. `trace.go` performs post-run trace analysis and writes `trace-report.json`.
The pieces map cleanly:
| Piece | Owns |
| --- | --- |
| `types.go` | shared case, result, event, verdict, and steering types |
| `runner.go` | dispatch orchestration and result parsing |
| `cases*.go` | executable contract definitions |
| `eval*.go` | reusable assertions |
| `judge.go` | semantic second-pass scoring |
| `ax_report.go` | suite-level JSON aggregation |
| `trace.go` | behavioral analysis over `events.jsonl` and result metadata |
The important design choice is that ax-eval does not mock the dispatch path. It builds the real binary from `./cmd/agent-mux/` and exercises the same CLI and `--stdin` surfaces external callers use.

## Test Case Model
The core type is `TestCase` in `tests/axeval/types.go`. A case specifies:
- identity: `Name`, `Category`
- dispatch contract: `Engine`, `Model`, `Effort`, `Prompt`, `CWD`, `TimeoutSec`, optional `EngineOpts`
- transport mode: sync via `Evaluate(Result)`, async via `IsAsync` + `EvalAsync(ack, collected)`, or async with steering via `SteerSpec` + `EvalAsync`
- CLI modifiers: `ExtraFlags`
- execution controls: `MaxWallClock`, `SkipSkills`, `SkipReason`
- optional semantic rubric: `JudgePrompt`
Current categories are `completion`, `correctness`, `quality`, `liveness`, `error`, `events`, `streaming`, and `steering`.
`Result` captures one dispatch outcome: `Status`, `Response`, `ErrorCode`, `ErrorMessage`, parsed `Events`, `ArtifactDir`, `Duration`, `ExitCode`, plus raw stdout/stderr.
`Verdict` is the evaluator output: `Pass`, `Score`, `Reason`, and optional observed event types.

### How Cases Are Built
`InitCases()` populates `AllCases` by concatenating `buildCasesV1(cwd)` and `buildCasesV2(cwd)`.
V1 cases cover broad behavior:
- completion and simple file creation
- correctness over repo reading and command execution
- quality and multi-step output generation
- liveness and timeout handling
- error handling
- streaming, async dispatch, steering
- profile dispatch
V2 cases focus on caller-facing contracts:
- stdout schema validation
- profile system prompt delivery
- profile resolution
- artifact metadata
- handoff summary extraction
`CASES-V2.md` is the planning document for that expansion. `cases_v2.go` is the executable subset the suite currently enforces.

### Success Criteria
Cases define success in code, not prose. Typical checks are:
- dispatch status is `completed` or a specific failure class
- expected files exist in the artifact dir or fixture CWD
- stderr contains or omits certain event classes
- `events.jsonl` contains a required event or sequence
- stdout JSON contains required contract fields
- a judge confirms semantic correctness
The evaluator helpers in `eval.go` and `eval_v2.go` are intentionally small and composable. Common ones are `statusIs`, `statusIsOneOf`, `responseContains`, `artifactExists`, `errorCodeIs`, `hasEvent`, `hasEventSequence`, `stderrContains`, `stderrNotContains`, `noErrorEvents`, `hasErrorEvent`, and JSON field assertions for strings, numbers, booleans, and key presence. `compose(...)` ANDs checks and stops at the first failure.

## Fixture Model
The worker does not run against the agent-mux repository itself. `TestMain` copies `tests/axeval/testdata/fixture/` into a temporary directory under `/tmp`, and that copied directory becomes the worker CWD for the suite.
The seeded fixture contains `main.go`, `helpers.py`, `scripts/count.sh`, `scripts/fail.sh`, and `scripts/freeze.sh`.
This is enough to test file reads/writes, shell command execution, cross-language repo analysis, non-zero exit propagation, and timeout behavior.
`tests/axeval/fixture/README.md` documents the intended isolation model: the fixture is treated as its own git boundary so workers cannot trivially walk up and inspect the parent agent-mux repo.

## Runner Flow
`runner.go` contains the execution helpers.
### Sync
`dispatch(...)` creates a temp artifact dir, marshals a JSON dispatch spec, runs `agent-mux --stdin --yes`, parses stdout as the result object, extracts status/response/error fields, and parses `events.jsonl`. If stdout is not valid JSON, the result is marked `parse_error`.
### Async
`startAsyncDispatch(...)` launches the process, reads exactly one stdout line, and treats that as the async acknowledgement. `dispatchAsync(...)` then parses `dispatch_id` from that ack and runs `agent-mux result <id> --json` to collect the final result.
### Async With Steering
`dispatchAsyncSteer(...)` starts async dispatch, waits `DelayBeforeSteer`, runs `agent-mux steer <dispatch_id> <action> [message]`, then collects with `result --json`, or `status --json` after abort.
Current steering actions covered by cases are `nudge`, `abort`, and `redirect`.
### CLI Mode
`dispatchWithFlags(...)` covers features that cannot be expressed purely through `--stdin`, including `--skill`, `--recover`, `--context-file`, lifecycle subcommands, config introspection, and preview subcommands.

## Evaluation Phases and Waves
ax-eval is split between the main case registry and several focused test files.
### Main Sweep: `TestAxEval`
`TestAxEval` iterates `AllCases`, runs deterministic evaluation first, then optional judge evaluation, and records each outcome into the report collector.
Cases in the timing-sensitive categories `liveness`, `events`, `streaming`, and `steering` are intentionally not parallelized.
### `p1_test.go`
This file covers features that need explicit CLI flows or multi-step setup:
- `TestSkillsInjection`: verifies `--skill` content reaches the worker
- `TestRecoveryRedispatch`: runs an initial dispatch, captures `dispatch_id`, then redispatches with `--recover`
- `TestContextFile`: verifies `--context-file` content reaches the worker through `$AGENT_MUX_CONTEXT`
- `TestEffortTiers`: compares low and high effort by parsing `dispatch_start` timeout values from stderr
### `lifecycle_test.go`
`TestLifecycleListStatusInspect` exercises the post-dispatch query path: dispatch a real job, parse its `dispatch_id`, verify `list -json` includes it, verify `status <id> -json` reports a completed state, and verify `inspect <id> -json` exposes `dispatch_id`, `response`, and `artifact_dir`.
### `wave2_test.go`
Wave 2 adds transport and async observability coverage through `TestStdinJsonDispatch` and `TestAsyncHostPidStatusJson`. This is the file that checks the raw `--stdin` path and immediate async host metadata such as `host.pid` and `status.json`.
### `wave3_test.go`
Wave 3 covers operator-facing surfaces and config contracts through `TestPreviewDryRun`, `TestConfigIntrospection`, and `TestSkillScriptsOnPath`.
Some wave-3 tests deliberately call `t.Skip(...)` when the contract is not yet enforced. That means the file documents intended coverage as well as current enforcement.

## The Judge
`judge.go` implements a strict LLM-as-judge pattern.
The judge receives the original task, the worker response and a rubric. It uses the same binary with `engine=codex`, `effort=high` and `skip_skills=true`. Set `AX_EVAL_CODEX_MODEL` before starting the suite to select a visible Codex model for workers, judges and trace analysis. The historical default remains `gpt-5.4-mini`. Judges require a completed response and reject timed-out or failed dispatches, even if the process exited zero.
The judge is instructed to return only JSON:
```json
{"pass": true, "score": 0.9, "reason": "brief explanation"}
```
Important behavior from the code:
- judge evaluation runs only if deterministic evaluation already passed
- the helper extracts JSON even if the model wrapped it in Markdown fences
- a judge result counts as passing only when `pass == true` and `score >= 0.7`
- a judge failure downgrades the case in the final report
This tier is used where exact-string checks would be too weak, for example when the worker must identify a bug correctly or compare source files meaningfully.

## Trace System
`trace.go` adds a second evaluation layer based on what the worker actually did, not just what it returned.
### What It Reads
Trace verification combines:
- the dispatch result JSON on stdout
- `events.jsonl` from the artifact dir
- optional `gaal search` and `gaal inspect --tokens` enrichment
- a separate analyzer dispatch that scores a summarized event timeline
The core output is `TraceVerdict`, which records `case`, `dispatch_id`, optional `trace_session`, `pass`, behavioral `flags`, `reasoning`, `cost_usd`, `turns_used`, `tool_calls`, `error_count`, `first_action`, `source` (`llm` or `deterministic`), and optional token counts.
### Timeline and Flags
`parseTraceEvents(...)` reads a richer event shape than the basic `Event` used by regular cases. `buildTimelineSummary(...)` formats those events into a compact summary for the analyzer: heartbeats are skipped, the summary is capped at 100 events, and if the trace is longer it keeps the first 40 and last 60 with an omission marker.
`identifyFirstAction(...)` derives the first meaningful action from the event stream, preferring tool calls, commands, file reads, then file writes.
Possible analyzer flags include `efficient`, `wasteful`, `good_first_attempt`, `poor_first_attempt`, `recovered_from_error`, `error_spiral`, `over_engineered`, `under_delivered`, and `clean_completion`.
If the analyzer dispatch fails, ax-eval still emits a verdict using deterministic fallback logic from the event stream.
### `trace-report.json`
Trace reports are written either to `AX_EVAL_REPORT_DIR` or, if that env var is unset, beside the test files under `tests/axeval/`.
The JSON structure is:
```json
{
  "run_id": "trace-<unix>",
  "timestamp": "RFC3339",
  "verdicts": [],
  "summary": {
    "total": 0,
    "passed": 0,
    "failed": 0,
    "skipped": 0,
    "common_flags": []
  },
  "diff": {
    "regressions": [],
    "improvements": [],
    "stable": 0
  }
}
```
`diff` is computed by comparing the current verdicts with the previous `trace-report.json` at the same path. Regressions and improvements are tracked by case name.
`trace_test.go` contains both low-cost unit tests for formatting and flag logic, and `TestTraceVerification`, which reruns a representative subset of real cases and writes the trace report.

## Running Tests
The `axeval` build tag opts into extra tests. An unfiltered tagged run can send prompts to live providers and incur costs. Start with the [deterministic Codex checks](#deterministic-codex-contract-lock).

### Optional live tests

Check `agent-mux config engines --json` first. Choose a visible lightweight model supporting the requested efforts. For example, this single L0 case makes three live dispatches to generate a result, interpret it and judge the interpretation.

```bash
AX_EVAL_CODEX_MODEL=gpt-6-luna go test -count=1 -tags axeval -timeout 12m \
  -run '^TestL0ContractComprehension$/^L0$/^completed-result-parse$' ./tests/axeval/
```

Run the broader live evaluation only with the required account, quota and test fixtures. L4 additionally requires `AX_EVAL_HARD=1`. Its profile cases use `profile` inside the stdin JSON request. Provide `scout`, `sysprompt-test` and `variant-test-mini` fixtures in the test home. The last profile should pin the chosen evaluation model.

```bash
AX_EVAL_CODEX_MODEL=gpt-6-luna go test -count=1 -tags axeval -timeout 45m ./tests/axeval/
```
### Deterministic Agy Contract Tests
The agy AX contract tests install a fake `agy` binary at the front of `PATH`.
They do not call a live provider and are safe to run without credentials:
```bash
go test -tags axeval -timeout 120s -run 'TestAgyFakeBinary|TestAgyLiveContractRequiresExplicitOptIn' ./tests/axeval/
```
These tests cover plain stdout success, empty stdout failure classification
(`harness_empty_output`), session ID discovery from `agy.log`, and resume
delivery via `--conversation` after `agent-mux steer nudge`.
Live agy provider contract checks are deny-by-default and require the explicit
`AX_EVAL_AGY_LIVE=1` opt-in. The live test refreshes the agy model cache with
`agent-mux config engines --refresh-models --engine agy --json`, verifies the selected model
is listed, runs a live agy dispatch, checks session persistence in `metadata`
and `status.json`, and then probes native `agy --conversation` resume. The
default live model is `Gemini 3.5 Flash (Low)`; override with
`AX_EVAL_AGY_MODEL='<model name>'`.

```bash
AX_EVAL_AGY_LIVE=1 go test -tags axeval -timeout 300s -run TestAgyLiveContractRequiresExplicitOptIn ./tests/axeval/
```

Two higher-cost live agy gates are separate because they are more provider- and
tool-behavior-sensitive:

```bash
AX_EVAL_AGY_LIVE_ASYNC=1 go test -tags axeval -timeout 300s -run TestAgyLiveAsyncSteerRequiresExplicitOptIn ./tests/axeval/
AX_EVAL_AGY_LIVE_MULTIMODAL=1 go test -tags axeval -timeout 420s -run TestAgyLiveMultimodalAndImageGenerationRequiresExplicitOptIn ./tests/axeval/
```

The async gate starts a real `agent-mux --async` agy dispatch, waits for a
conversation ID in `agy.log`, sends `steer nudge`, waits for the resumed result,
and checks final `status.json.session_id`. The multimodal/image gate creates a
PDF and PNG fixture in the dispatch cwd, asks agy to read them, asks agy to
generate `generated-banana.png`, and verifies the file exists.

Live agy prerequisites: local `agy` binary installed, authenticated, network/provider access available, and expected provider cost/quota accepted. `AX_EVAL_AGY_LIVE_ASYNC` and `AX_EVAL_AGY_LIVE_MULTIMODAL` do not refresh the model cache themselves; run the base live gate or `agent-mux config engines --refresh-models --engine agy --json` first when using `AX_EVAL_AGY_MODEL`.

The multimodal/image gate is a smoke test: it verifies the exact sentinel response and that `generated-banana.png` exists and is non-empty. It does not validate visual quality or structured image-generation telemetry.

The deterministic suite intentionally does not set any live agy opt-in variable.

### Deterministic Codex Contract Lock

The fake-Codex tests exercise the built agent-mux CLI with synthetic catalogs and JSONL. They need no credentials or model service. The long-input case sends a
multi-megabyte Unicode prompt through `--prompt-file` and verifies the
complete text arrived exactly once on stdin. The async case checks both
the initial arguments and the resumed worker's input.

```bash
go test -count=1 -tags axeval -timeout 120s -run '^TestCodexFake' ./tests/axeval/
```

Coverage includes legacy launch arguments, current Astra settings, hidden pins, missing final answers, failed patches, tool activity and the 0.178.0 token accounting change. An async test checks the acknowledgement, thread ID, redirect, resume arguments and durable result. The tests also exercise the model override through both judges. Running the real Codex binary against a local loopback server is a separate transport check. Only live evaluations measure model behavior.

### Real Codex CLI with a local provider

Use an absolute path ending in `codex`. Run the following for each supported
CLI version. The fixture supplies temporary homes, a synthetic model catalog
and a loopback Responses endpoint. It passes no login or API key from the
operator. This command exercises just the transport test.

```bash
AX_EVAL_CODEX_CLI=/absolute/path/to/codex \
  go test -count=1 -tags axeval ./tests/axeval -run '^TestCodexLocalTransport$' -v -timeout 3m
```

With 0.177.3 and 0.178.0 the fixture exercises Astra Ultra and Persistent
through exec and resume, plus an intentional Luna rejection. It checks the initial and resumed user messages, the
effective read-only sandbox against broader defaults, the visible tools in
a leaf request, failure handling, and the CLI rollout. The usage fixture
has 23 input tokens (including seven cache reads and six cache writes) and
five output tokens (including two reasoning tokens). The test checks each
field against the dispatch result. This does not test
account entitlement, provider availability, quota or answer quality.

A separate December 2026 usability exercise gave ten independent
`gpt-6-luna` readers a fictional stale profile and a preview-only CLI.
The first five found the hidden pin. Two stopped when the read-only
preview still advertised full access. After the output was corrected,
five fresh readers verified both the bounded Luna route and the Persistent
Astra leaf route, including its timeout. All five kept preview success
separate from worker completion. This is a small diagnostic trial.
Reproduce the underlying assertions with the command and adapter tests.

### Deterministic Grok Contract Lock
`tests/axeval/grok_contract_test.go` defines the provider-free production contract for
the Grok engine using an embedded fake `grok` binary. It exercises the
real `agent-mux` CLI rather than mocking the dispatch loop.

Run it with:
```bash
go test -tags axeval -timeout 120s \
  -run 'TestGrokFake|TestGrokPrivate|TestGrokV15|TestGrokFuture' \
  ./tests/axeval/
```

Coverage:
- streaming JSON success with `thought` redaction, `text` accumulation, `end`
  session capture, prompt/debug/session sidecar expectations, and conservative
  invocation flags
- structured JSON error mapping, generic provider outage sanitization,
  auth/provider secret sanitization, empty output, malformed JSON, explicit
  Grok max-turns rejection, permission-approval success, permission-prompt hang timeout
  shape, standalone thought redaction, resume success, resume missing, and
  abort/SIGTERM shape
- private Grok artifact exclusion from `artifacts`, recovery prompts, and
  public result surfaces
- v1.5 report mode: AgentMUX-owned prompt-file transport, JSON-schema
  worker report parsing, sanitized public `worker_report.json`, private
  prompt sidecars, task-semantic report status, invalid report
  failures, multiline report buffering, and continued rejection of future Grok media/search/tool
  surfaces

The transport split is intentional:
- Sync Grok fake dispatches use the outer caller API:
  `agent-mux --stdin --yes` with a JSON spec containing `engine: "grok"`.
- Async Grok fake dispatches use the outer CLI lifecycle:
  `agent-mux --async ...`, followed by `agent-mux steer ...` and
  `agent-mux wait --json ...`.
- The inner adapter contract launches the fake `grok` binary with
  `--prompt-file <artifact_dir>/grok_prompt.md` for the first turn. Resume-backed
  steering must use `--resume <session-id>` and
  `--prompt-file <artifact_dir>/grok_resume_1.md`; it must not pass raw prompt
  text on argv and must not use `--continue`.
- The opt-in v1.5 report contract launches the fake binary with AgentMUX-built
  `--prompt-file <artifact_dir>/grok_prompt.md`, AgentMUX-built
  `--json-schema <worker-report-schema>`, and `--output-format json`.
  The raw native keys `prompt-json` and `json-schema` remain rejected as
  caller-supplied engine options.

The tests are provider-free and do not require Grok auth. They are the
deterministic Grok gate for adapter/config registration, exact UUID resume,
streaming JSON parsing, redaction, private artifact exclusion, and the v1.5
report path. The fake tests are deterministic and provider-free; a separate
bounded live smoke is still required when validating a specific Grok CLI version.
Live Grok provider-costing gates remain intentionally separate and deny-by-default.

The fake success sentinel is canonicalized as `GROK_STREAM_OK` for the normal
streaming success path. Other fake modes use mode-specific public sentinels only
where the contract under test is distinct, such as permission approval or resume.

### Reports
```bash
AX_EVAL_REPORT_DIR=./eval-reports go test -tags axeval ./tests/axeval/
```
This causes `report.go` to emit `report.json`, and any trace runs to emit `trace-report.json` to the same directory.
### Environment Requirements
From the code and `CI.md`, a working run needs:
- the repo to build `./cmd/agent-mux/`
- the runtime/auth setup required for real Codex dispatches, such as `CODEX_API_KEY`
- network access to the model backend
Optional:
- `gaal` on `PATH` for trace-session lookup and token/cost enrichment

## CI Integration
`tests/axeval/CI.md` defines the intended CI posture.
Key points:
- ax-eval is opt-in in CI because it is slow and incurs real model cost
- the suite should use longer test timeouts than normal unit tests
- `AX_EVAL_REPORT_DIR` should be set when CI needs machine-readable artifacts
The CI guidance calls out two known flaky cases: `cross-lang-read` and `freeze-stdin-nudge`.
It recommends PRs run deterministic subsets only, nightly runs execute the full suite, and pre-release runs execute the full suite multiple times.
Example from `CI.md`:
```bash
go test -tags axeval -timeout 300s \
  -run 'TestAxEval/(error|streaming|async|signal)' \
  ./tests/axeval/
```
Treat that example as policy guidance, not a generated index. The actual runnable subtests are defined by the case names in `cases.go` and `cases_v2.go`, plus the focused tests in the wave files.

## V2 Additions
V2 is the contract-focused layer added on top of the original behavior suite. The major difference from V1 is that V2 asserts structured caller-facing outputs instead of only checking broad behavior.
Implemented V2 coverage currently includes:
- `output-contract-schema`: validates stdout fields such as `schema_version`, `dispatch_id`, `activity`, `metadata`, and `duration_ms`
- `profile-system-prompt-delivery`: verifies that a profile-provided system prompt actually reaches the worker
- `profile-resolution`: checks whether the chosen profile is reflected in `dispatch_start` metadata
- `artifact-dir-metadata`: validates `events.jsonl` and `status.json` in the artifact directory, and `meta.json` under `~/.agent-mux/dispatches/<id>/`
- `handoff-summary-extraction`: probes the `handoff_summary` field
The code also makes clear that V2 is still partly aspirational:
- `response-truncation` is skipped because that contract is currently disabled in result assembly
- `profile-resolution` and `handoff-summary-extraction` still accept partial-credit TODO states in some branches
That distinction matters. `CASES-V2.md` is the roadmap; `cases_v2.go` is the current enforcement boundary.

## Reports
There are two JSON report outputs.
### `report.json`
`report.go` writes a suite summary containing `run_id`, `timestamp`, `cases[]`, and `summary`.
Each `CaseResult` stores `name`, `category`, `pass`, `score`, `reason`, `duration_ms`, optional observed `events`, and optional `judge_pass` / `judge_score`.
`summary` aggregates totals and pass/fail counts by category.
### `trace-report.json`
`trace.go` writes a separate report for behavioral trace verification.
Keep the two reports conceptually separate:
- `report.json` answers whether the case contract passed
- `trace-report.json` answers how the worker behaved while getting there

## Cross-References
- [Architecture](./architecture.md): overall dispatch and artifact model
- [`tests/axeval/CI.md`](../tests/axeval/CI.md): CI policy, cost, and flake guidance
- [`tests/axeval/CASES-V2.md`](../tests/axeval/CASES-V2.md): V2 gap analysis and planned contracts
