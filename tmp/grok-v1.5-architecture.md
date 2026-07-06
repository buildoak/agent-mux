# Grok v1.5 Enhanced Contract Architecture

## Status

Target branch: `grok/v1.5-enhanced-contract`.

This architecture starts from the conservative v1 branch at `9396f38 Add Grok hard-tier test plan`. It does not change the v1 public claim set: Grok Build CLI text/code dispatch through headless top-level `grok`, no media, voice, video, web/X search, memory, subagents, plugin/MCP, native tool telemetry, token/cost usage, or Gaal-native indexing.

Local read-only Grok snapshot for this plan:

- `grok --version`: `grok 0.2.87 (0ae0bf47e53)`.
- `grok --help` exposes `--prompt-file`, `--prompt-json`, `--json-schema`, `--output-format plain|json|streaming-json`, `--session-id`, `--resume`, `--sandbox`, `--always-approve`, `--no-memory`, `--no-subagents`, `--disable-web-search`, `--tools`, `--disallowed-tools`, `--best-of-n`, `--check`, `--worktree`, `trace`, `export`, `mcp`, `plugin`, `memory`, and `agent`.
- `grok agent stdio --help` exists, but it is a separate persistent ACP/JSON-RPC surface, not a small extension of the headless adapter.
- Bundled `~/.grok/docs/user-guide/14-headless-mode.md` says `--prompt-json` accepts JSON content blocks and `--json-schema` implies `--output-format json`.
- Bundled `~/.grok/docs/user-guide/15-agent-mode.md` documents ACP `session/prompt` content blocks shaped like `[{ "type": "text", "text": "..." }]` and structured `session/update` events with tool calls.

## Objective

Build the next Grok contract in the smallest safe increment:

1. Keep current v1 Grok dispatch behavior stable by default.
2. Add an opt-in v1.5 structured worker-report path for text/code dispatches.
3. Add AgentMUX-owned prompt-json transport for text-only content blocks.
4. Add H3 read-only Grok CLI drift snapshots.
5. Add fake tests that lock rejection of future Grok surfaces.
6. Keep ACP/stdio, media/voice/video, search, memory, subagents, MCP/plugin, token/cost, and native tool telemetry out of the headless coding adapter until separate tracks prove them.

Done means a later consolidator can split the work into independent implementation tasks with clear file touchpoints, data contracts, fake gates, live gates, and compatibility risks.

## Core Decision

v1.5 should extend the existing `grok` engine, but only inside the headless text/code contract.

Default `grok` dispatch stays:

```text
--prompt-file <artifact_dir>/grok_prompt.md
--output-format streaming-json
--session-id <uuid>
--model <model>
--sandbox workspace
--always-approve
--no-subagents
--no-memory
--no-auto-update
--no-alt-screen
--disable-web-search
--max-turns <n>
--debug-file <artifact_dir>/grok.debug.log
```

The v1.5 path is explicit and narrow:

```text
EngineOpts["grok-prompt-transport"] = "prompt-json"
EngineOpts["grok-worker-report-schema"] = "agent-mux.worker-report.v1"
```

Those options are AgentMUX-owned. Raw native options named `prompt-json` or `json-schema` should remain rejected unless they are generated internally by the adapter from the typed v1.5 options. This preserves preflight control and avoids letting profiles pass arbitrary native JSON, schemas, media blocks, or hidden capability expansion.

## Current Ground Truth

Important v1 implementation anchors:

- `internal/engine/adapter/grok.go`
  - owns `grok_prompt.md`, `grok_resume_<n>.md`, `grok_session.json`, and private debug paths;
  - emits `--prompt-file` and `--output-format streaming-json`;
  - predeclares a UUID session and validates terminal `end.sessionId`;
  - drops `thought` events;
  - classifies provider/auth/model/resume/max-turns errors;
  - forces `--no-subagents`, `--no-memory`, `--disable-web-search`, `--no-auto-update`, and `--no-alt-screen`.
- `cmd/agent-mux/preflight.go`
  - rejects unsafe explicit Grok options and canonicalizes inherited Codex-like defaults through `OptionSources`.
- `internal/config/config.go`
  - capability matrix marks Grok `supports_resume=true`, `event_stream=true`, `artifact_scan=true`, and false for activity, token, cost, multimodal, and image generation.
- `internal/config/grok_models.go`
  - normal config reads never invoke `grok models`; explicit refresh writes AgentMUX model cache.
- `internal/dispatch/dispatch.go`
  - private artifact scanner excludes Grok prompt/session/debug/export/trace/auth/config/cache-like files.
- `tests/axeval/grok_contract_test.go`
  - fake binary covers success, error, privacy, resume, abort, permission hang, thought redaction, private artifact exclusion, and coding edit quality.
- `tmp/grok-hard-tier-test-plan.md`
  - owns the hard-tier ladder and future capability gates.

These are constraints, not suggestions. v1.5 should reuse them.

## Data Contract A: WorkerReportV1

Purpose: give coordinator callers a machine-checkable worker report without changing the default v1 text result.

Recommended Go type location:

- `internal/types/worker_report.go` or `internal/report/report.go`.

Recommended schema id:

```text
agent-mux.worker-report.v1
```

Recommended JSON shape:

```json
{
  "schema": "agent-mux.worker-report.v1",
  "status": "done",
  "summary": "One sentence summary.",
  "done": ["Concrete completed change or conclusion."],
  "found": ["Important fact, constraint, or surprise."],
  "evidence": [
    {
      "kind": "command",
      "value": "go test ./...",
      "result": "passed"
    }
  ],
  "blocked": [],
  "next": ["Useful next gate, if any."],
  "files_changed": ["relative/or/absolute/path"],
  "artifacts": ["path/to/public/artifact"],
  "verification": [
    {
      "command": "go test ./...",
      "status": "passed",
      "output_summary": "ok ./..."
    }
  ]
}
```

Validation rules:

- `schema` must equal `agent-mux.worker-report.v1`.
- `status` is one of `done`, `partial`, `blocked`, or `failed`.
- `summary` is required, non-empty, and bounded.
- `done`, `found`, `evidence`, `blocked`, and `next` are arrays; empty arrays are allowed.
- `evidence.kind` is one of `command`, `test`, `file`, `artifact`, `source`, `manual`, or `live`.
- Every string field is size-bounded before persistence and rendering.
- Absolute paths are allowed only when they point inside `cwd`, `artifact_dir`, or the durable dispatch store; otherwise render a redacted path.
- Token-like substrings, `PRIVATE_GROK_*` canaries, and `~/.grok` private file names must pass through existing sanitizer rules before public result rendering.

Backward-compatible result behavior:

- Keep `types.DispatchResult.Response` as a rendered Done/Found/Evidence/Blocked/Next markdown summary.
- Write the validated source JSON to a public artifact named `worker_report.json`.
- Let `ScanArtifacts` include `worker_report.json`; do not name it `grok_*`.
- Do not add a top-level `worker_report` field to `DispatchResult` in v1.5 unless all result consumers are audited. Treat a cross-engine `DispatchResult` schema v2 as a deferred decision.

Why sidecar first:

- Existing callers expect `response` to be text.
- Existing persistent store embeds `types.DispatchResult`.
- Sidecar gives machine consumers a stable artifact without forcing every engine to implement report mode immediately.

## Data Contract B: PromptJSON Text Blocks

Purpose: use Grok's `--prompt-json` only for AgentMUX-owned text/code prompts and future structured-output prompts, not for arbitrary media or native tool activation.

Recommended private payload file:

```text
<artifact_dir>/grok_prompt.json
<artifact_dir>/grok_resume_<n>.json
```

Recommended payload shape:

```json
[
  {
    "type": "text",
    "text": "system prompt, prompt preamble, and worker instructions"
  },
  {
    "type": "text",
    "text": "user task"
  }
]
```

Evidence caveat:

- Headless docs confirm `--prompt-json <JSON>` and "JSON content blocks".
- ACP docs show `session/prompt` using `[{ "type": "text", "text": "..." }]`.
- This shape must be fake-tested first and live-proved behind opt-in before public docs claim prompt-json support with real Grok.

Adapter invocation in v1.5 report mode:

```text
--prompt-json <compact-json-string>
--json-schema <compact-worker-report-json-schema>
--output-format json
```

Do not pass a shell command or command substitution. `exec.Command` argv must receive the compact JSON string directly.

Guardrails:

- Text-only blocks in v1.5. Reject `image`, `file`, `audio`, `video`, `pdf`, `url`, or `tool` block types.
- Enforce a size ceiling for the compact JSON argument. If the payload exceeds it, fail with `invalid_args` and tell the caller to use v1 prompt-file mode until a documented prompt-json-file equivalent exists.
- Store the pretty payload privately for diagnostics, but never include it in public artifacts, recovery prompts, or result JSON.
- Resume uses the same transport and report schema as the initial run.

## Data Contract C: Grok JSON Output Parsing

Default mode remains `streaming-json`.

v1.5 structured report mode uses `--output-format json` because Grok help says `--json-schema` implies JSON output. The engine loop can still use `AdapterOutputEventStream`: Grok's JSON mode is expected to emit one JSON object on stdout, and `GrokAdapter.ParseEvent` can translate that single line into a terminal `EventResponse`.

Parser should accept these shapes in report mode:

1. Direct report object:

```json
{"schema":"agent-mux.worker-report.v1","status":"done","summary":"..."}
```

2. Grok wrapper object with text:

```json
{
  "text": "{\"schema\":\"agent-mux.worker-report.v1\",\"status\":\"done\",\"summary\":\"...\"}",
  "stopReason": "EndTurn",
  "sessionId": "uuid",
  "requestId": "request"
}
```

3. Grok error object:

```json
{"type":"error","message":"..."}
```

Parser behavior:

- Direct report or wrapper report validates `WorkerReportV1`, writes `worker_report.json`, renders text into `EventResponse.Text`, and carries `SessionID` when available.
- Grok error object maps through existing `classifyGrokError` and sanitizer.
- Any `thought` field in a Grok JSON wrapper is ignored and never persisted publicly.
- Invalid report JSON is `output_parse_error` if no final trusted response exists.
- Session mismatch remains a hard failure.

Implementation issue:

- `ParseEvent(line string)` currently has no `spec` argument. `GrokAdapter.Prepare(spec)` should set adapter state for `promptTransport`, `reportSchema`, and `artifactDir` before process start. This matches the existing stateful response buffer and expected session ID pattern.

## Module Touchpoints

### `internal/engine/adapter/grok.go`

Add:

- `grokPromptTransport` enum: `prompt-file`, `prompt-json`.
- `grokReportSchema` enum: empty or `agent-mux.worker-report.v1`.
- sidecar constants: `grokPromptJSONFilename`, `workerReportFilename`.
- `composeGrokPromptBlocks(spec, prompt)` for text-only prompt-json.
- `buildWorkerReportJSONSchema()` returning compact JSON schema.
- report-mode state on `GrokAdapter`, set during `Prepare`.
- `parseGrokJSONResponse` alongside existing streaming parser.
- public rendered response from validated worker report.

Keep:

- `--prompt-file` as default.
- `--output-format streaming-json` as default.
- no memory/subagents/web search by default.
- resume without `--session-id` or `--sandbox`.

### `cmd/agent-mux/preflight.go`

Add explicit allowlist for the v1.5 owned options:

- `grok-prompt-transport=prompt-file|prompt-json`
- `grok-worker-report-schema=agent-mux.worker-report.v1`

Keep rejecting raw or broader native options:

- `prompt-json`
- `json-schema`
- `tools`
- `disallowed-tools`
- `check`
- `best-of-n`
- media/voice/video keys
- search/X keys
- memory/subagent/MCP/plugin/hook keys
- trace/export/debug override keys
- worktree/fork/continue keys
- native allow/deny rules

Canonicalization:

- If prompt transport is not explicit, force `prompt-file`.
- If report schema is not explicit, delete stale report schema options.
- If report schema is explicit, require prompt transport `prompt-json`.
- Reject prompt-json transport when the prompt includes non-text content blocks.

### `internal/types` or new `internal/report`

Add:

- `WorkerReportV1` type.
- manual validator.
- renderer to current Done/Found/Evidence/Blocked/Next text format.
- compact JSON schema builder.

Avoid a runtime dependency on a full JSON schema library unless the Go standard library validation becomes too fragile. Grok needs a schema string; AgentMUX can validate the returned report with typed unmarshal and explicit rules.

### `internal/dispatch/dispatch.go`

Add:

- ensure `worker_report.json` is public-scannable.
- keep `grok_prompt.json`, `grok_resume_<n>.json`, and any `grok_*` diagnostics private.
- add sanitizer tests for report-sidecar canaries.

### `tests/axeval/grok_contract_test.go`

Extend fake Grok:

- log `--prompt-json` argument and `--json-schema` argument.
- emit direct report JSON.
- emit wrapper report JSON.
- emit wrapper with `thought` canary and prove it does not leak.
- emit invalid report JSON and expect `output_parse_error`.
- reject prompt-json media blocks before fake binary launch.
- prove v1 default fake dispatch still uses `--prompt-file` and `streaming-json`.

### `cmd/agent-mux/preflight_test.go`

Add explicit no-spawn rejection tests for future keys:

- `tools`, `disallowed-tools`, `check`, `best-of-n`
- `voice`, `tts`, `audio`, `video`, `image-output`, `image-generation`
- `x-search`, `twitter-search`, `web-search`, `disable-web-search`
- `mcp`, `plugin`, `plugins`, `hooks`
- `memory`, `subagents`, `agents`
- `trace`, `trace-upload`, `export`
- raw `prompt-json`, raw `json-schema`

Add positive tests for only the narrow v1.5 pair:

- `grok-prompt-transport=prompt-json`
- `grok-worker-report-schema=agent-mux.worker-report.v1`

### `internal/config/config.go`

Do not flip existing media/activity/token/cost capabilities.

Optionally update Grok notes only after fake gates pass:

```text
Supports optional AgentMUX-owned prompt-json worker reports for text/code dispatches. Native media, web/X, memory, subagents, plugin/MCP, tool telemetry, token/cost, and Gaal indexing remain unclaimed.
```

Do not add capability booleans for structured reports unless there is a cross-engine need. If added, it should be an additive field such as `structured_reports` with default false for all engines except proven engines.

### `docs/engines.md`, `README.md`, `skill/SKILL.md`

Document:

- v1 default remains prompt-file/streaming-json.
- v1.5 structured reports are text/code only and AgentMUX-owned.
- raw Grok `--prompt-json` and `--json-schema` are not user-facing passthroughs.
- no claims for media/search/memory/subagents/MCP/tool telemetry/token/cost/Gaal.

Do not market this as "Grok supports JSON/media/tools" in AgentMUX.

## H3 CLI Drift Snapshot Architecture

Purpose: detect local Grok CLI surface drift without running provider-costing jobs or reading private config.

Recommended test/package:

- `internal/engine/adapter/grok_cli_snapshot_test.go`
- build tag: `grokdrift`

Read-only commands:

```text
grok --version
grok --help
grok agent --help
grok agent stdio --help
grok export --help
grok trace --help
grok sessions --help
grok models --help
grok mcp --help
grok plugin --help
grok memory --help
```

Do not run:

- `grok models`
- `grok inspect`
- `grok setup`
- `grok update`
- any prompt, trace export, login/logout, MCP mutation, plugin mutation, or memory mutation.

Snapshot format:

```json
{
  "schema": "agent-mux.grok-cli-snapshot.v1",
  "grok_version": "grok 0.2.87 (0ae0bf47e53)",
  "captured_at": "manual",
  "commands": [
    {
      "argv": ["grok", "--help"],
      "exit_code": 0,
      "stdout_sha256": "...",
      "normalized_flags": ["--prompt-file", "--prompt-json", "--json-schema"]
    }
  ]
}
```

Recommended fixture path:

```text
tests/fixtures/grok-cli/0.2.87/snapshot.json
```

Drift policy:

- Default `go test ./...` never shells out to local Grok.
- `go test -tags grokdrift ./internal/engine/adapter` compares current help to the committed fixture.
- A helper mode `GROK_DRIFT_UPDATE=1` may rewrite the fixture, but only in the repo checkout.
- The drift test reports added/removed flags and subcommands. It must not automatically update docs or expand capabilities.
- H3 pass means "reviewed drift"; it does not mean "feature supported."

## Phase Plan

### Phase 0 - Contract Lock

Files:

- `tmp/grok-v1.5-architecture.md`
- no runtime code.

Gate:

- Architecture committed alone.
- Branch starts from clean v1 tip.

### Phase 1 - Worker Report Contract

Files:

- `internal/types/worker_report.go` or `internal/report/report.go`
- unit tests beside it.

Gate:

- Typed validation accepts valid report and rejects missing schema, bad status, oversized strings, token canaries, invalid evidence kinds, and unsafe paths.
- Renderer produces compact Done/Found/Evidence/Blocked/Next text.
- No Grok adapter changes yet.

### Phase 2 - Prompt Transport Abstraction

Files:

- `internal/engine/adapter/grok.go`
- `internal/engine/adapter/grok_test.go`

Gate:

- Default args are byte-for-byte compatible with v1 prompt-file tests.
- Explicit v1.5 mode writes private `grok_prompt.json` and passes compact `--prompt-json` argv.
- Prompt-json blocks are text-only and bounded.
- Resume uses `grok_resume_<n>.json` only when initial transport was prompt-json.

### Phase 3 - Structured Report Parser

Files:

- `internal/engine/adapter/grok.go`
- report contract package
- dispatch artifact scanner tests

Gate:

- Fake direct report JSON becomes completed result with rendered text and public `worker_report.json`.
- Fake wrapper report JSON does the same and preserves session ID.
- Fake thought canary in wrapper does not appear in stdout, result, worker report, recovery prompt, or public artifacts.
- Invalid report fails as `output_parse_error`.
- Existing streaming-json fake suite still passes.

### Phase 4 - Preflight and Rejection Expansion

Files:

- `cmd/agent-mux/preflight.go`
- `cmd/agent-mux/preflight_test.go`
- `tests/axeval/grok_contract_test.go`

Gate:

- Explicit future feature keys fail before Grok spawn.
- Raw `prompt-json` and raw `json-schema` fail before spawn.
- Only AgentMUX-owned v1.5 options pass.
- Stale inherited defaults are still canonicalized away when not explicit.

### Phase 5 - H3 Drift Snapshot Tooling

Files:

- `internal/engine/adapter/grok_cli_snapshot_test.go`
- `tests/fixtures/grok-cli/0.2.87/snapshot.json`
- docs note in `tmp/grok-hard-tier-test-plan.md` or `docs/engines.md`.

Gate:

- Default tests unaffected.
- `go test -tags grokdrift ./internal/engine/adapter` runs read-only help commands and reports drift.
- Snapshot output contains no auth/config/cache paths or local private values beyond Grok version.

### Phase 6 - Docs and Skill Surface

Files:

- `docs/engines.md`
- `README.md`
- `skill/SKILL.md`
- possibly `skill/references/output-contract.md`

Gate:

- Docs explain the v1.5 worker report contract without broadening native Grok claims.
- Capability matrix notes remain conservative.
- Fresh-agent fake dispatch instructions use the AgentMUX-owned options, not raw native passthrough.

## Separate ACP/STDIO Spike

Branch: `grok/acp-stdio-spike`.

Do not implement ACP inside v1.5.

Why separate:

- ACP is persistent JSON-RPC over stdio, not one spawned headless process per prompt.
- It exposes structured `session/update` events, tool calls, plans, permission prompts, filesystem/git/terminal/search extension methods, plugin dirs, and MCP surfaces.
- It changes process lifecycle, permission handling, event mapping, and possibly steering semantics.

Spike files if pursued:

- `internal/engine/adapter/grok_acp.go` or a separate engine name such as `grok-acp`.
- `internal/acp` protocol structs.
- fake ACP server fixture implementing `initialize`, `session/new`, `session/prompt`, `session/update`, permission request, and shutdown.

Spike gates:

- fake JSON-RPC handshake and prompt stream;
- text response chunks mapped to progress/response;
- thought chunks redacted;
- tool calls mapped to AgentMUX activity only when IDs and paths are attributable;
- permission prompts fail closed or map to explicit AgentMUX policy;
- no plugin/MCP directories unless provided by a local test fixture;
- live opt-in only after fake proof.

ACP adoption decision:

- If ACP reliably exposes tool activity, session IDs, and permission prompts, it may become `grok-acp` or a v2 Grok adapter.
- Do not silently replace the headless `grok` engine. Its simpler prompt-file/streaming-json path is still valuable for robust text/code dispatch.

## Separate Media Track

Media/voice/video should not be added to the coding dispatch adapter.

Recommended future track names:

- `xai-media` if implemented through xAI API/media models.
- `grok-media` only if Grok Build CLI proves named local media outputs in disposable cwd with stable file contracts.

Media gates:

- explicit provider-cost env var;
- manual confirmation env var;
- generated outputs must be named, under cwd/artifact dir, non-empty, magic-byte checked, and bounded by size/duration;
- no claim of structured tool telemetry unless output path and generation event are attributable without private trace parsing.

## Migration and Compatibility Risks

| Risk | Why it matters | Mitigation |
| --- | --- | --- |
| Default behavior regression | v1 is mergeable and hardened. | Default remains prompt-file plus streaming-json; tests assert argv compatibility. |
| JSON output removes progress stream | `--json-schema` implies `--output-format json`. | Only report mode uses JSON; default stays streaming. |
| Prompt-json block shape is inferred | Headless docs omit a concrete example; ACP docs show text blocks. | Fake first, live opt-in before public real-Grok claim. |
| Arg length limit for `--prompt-json` | JSON prompt is passed as argv, not a file. | Enforce size ceiling and fail with clear fallback. |
| Result schema churn | Existing callers consume text `response`. | Render report to text and write `worker_report.json` sidecar; defer DispatchResult v2. |
| Thought/private leak | JSON wrapper may include `thought`; debug files may contain tokens. | Ignore thought fields, reuse sanitizer, add canary tests. |
| Hidden feature expansion | Raw native options could enable media/search/memory/tools. | Reject raw passthrough keys; generate only typed safe options internally. |
| H3 snapshots become false authority | Help exposing a flag does not prove AgentMUX support. | Snapshot is drift evidence only; capability changes require fake/live gates. |
| ACP work bleeds into v1.5 | ACP has different lifecycle and tool model. | Separate branch and engine decision. |
| Media output pollutes coding contract | Media is costly, slow, and artifact-heavy. | Separate media engine/capability track. |

## Deferred Decisions

- Whether to add `structured_reports` to `EngineCapabilities`.
- Whether to add a top-level `worker_report` field and bump/result-schema semantics.
- Whether live prompt-json/json-schema proof is required before merging v1.5 or only before documenting it for users.
- Whether prompt-json should ever support non-text blocks in the coding engine.
- Whether report schema should become cross-engine and prompt-injected for Codex/Claude/Gemini.
- Whether Gaal should consume `worker_report.json` sidecars before native Grok session parsing exists.
- Whether ACP becomes a separate engine name (`grok-acp`) or a major-version replacement for `grok`.

## Worker Task Split

Suggested independent GPT-5.5-high worker tasks:

1. `worker-report-contract`
   - Scope: report type, validator, renderer, schema builder.
   - Write set: `internal/types` or `internal/report`, tests.
   - Gate: unit tests only.

2. `grok-prompt-json-transport`
   - Scope: prompt transport enum, private JSON sidecars, args, resume args.
   - Write set: `internal/engine/adapter/grok.go`, `internal/engine/adapter/grok_test.go`.
   - Gate: v1 default argv unchanged; v1.5 prompt-json fake args pass.

3. `grok-structured-report-parser`
   - Scope: JSON output parsing, report sidecar, rendered response, privacy canaries.
   - Write set: Grok adapter plus report package tests.
   - Gate: fake direct/wrapper/error/invalid report tests.

4. `grok-preflight-future-rejections`
   - Scope: explicit allowed v1.5 options and future-key rejection.
   - Write set: `cmd/agent-mux/preflight.go`, `cmd/agent-mux/preflight_test.go`.
   - Gate: no-spawn rejection tests.

5. `grok-h3-drift-snapshot`
   - Scope: read-only help snapshot under build tag.
   - Write set: snapshot test and fixture.
   - Gate: default tests unaffected; tagged test reports local 0.2.87 surface.

6. `grok-v1.5-docs`
   - Scope: README/docs/skill language after code gates pass.
   - Write set: docs only.
   - Gate: no broadened media/search/memory/tool telemetry claims.

7. `grok-acp-stdio-spike`
   - Scope: separate branch, fake ACP handshake, no integration into headless adapter.
   - Write set: spike-only files.
   - Gate: fake JSON-RPC transcript and explicit adoption/non-adoption recommendation.

## Acceptance Gate For v1.5 Merge

Minimum merge gate:

```text
go test ./... -count=1 -timeout 120s
go test -tags axeval -run 'TestGrokFake|TestGrokPrivate' ./tests/axeval/ -count=1 -timeout 120s
go test -tags grokdrift ./internal/engine/adapter -count=1 -timeout 120s
```

The `grokdrift` gate is manual/local because it shells out to `grok --help`. It must not run in default CI unless the runner intentionally installs Grok.

Optional live gate before public docs claim real prompt-json/json-schema support:

```text
AX_EVAL_GROK_LIVE_PROMPT_JSON=1
AX_EVAL_ALLOW_PROVIDER_COST=1
```

Live gate requirements:

- disposable `HOME`, cwd, and artifact dir;
- text-only prompt-json;
- worker-report schema response validates;
- no web/media/memory/subagents/MCP/plugin/trace/export enabled;
- no private prompt/debug/thought/config canary in public result.

## Evidence Read For This Plan

- `internal/engine/adapter/grok.go`
- `internal/engine/adapter/grok_test.go`
- `cmd/agent-mux/preflight.go`
- `cmd/agent-mux/preflight_test.go`
- `internal/config/config.go`
- `internal/config/grok_models.go`
- `internal/dispatch/dispatch.go`
- `internal/engine/loop.go`
- `tests/axeval/grok_contract_test.go`
- `docs/engines.md`
- `README.md`
- `tmp/grok-hard-tier-test-plan.md`
- `tmp/grok-plan-architect-cli-contract.md`
- local read-only commands: `grok --version`, `grok --help`, `grok agent --help`, `grok agent stdio --help`, `grok export --help`, `grok trace --help`
- local bundled docs: `~/.grok/docs/user-guide/14-headless-mode.md`, `~/.grok/docs/user-guide/15-agent-mode.md`
