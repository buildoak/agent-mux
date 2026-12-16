# Engines

**Codex is the only supported engine.** The remaining adapter descriptions
record legacy behavior for maintainers and users of earlier CLIs.

agent-mux runs one supervision loop against multiple harness CLIs.
This document covers the adapter boundary that makes that possible: how each engine is invoked, how its events are parsed, and where behavior intentionally differs.
The scope here is only the engine layer. For dispatch assembly, config merge rules, and the broader system shape, use the cross-references at the end.

## HarnessAdapter Interface
Every engine adapter implements the same Go interface:
```go
type HarnessAdapter interface {
	Binary() string
	BuildArgs(spec *DispatchSpec) []string
	EnvVars(spec *DispatchSpec) ([]string, error)
	ParseEvent(line string) (*HarnessEvent, error)
	SupportsResume() bool
	ResumeArgs(spec *DispatchSpec, sessionID string, message string) []string
}
```
Each method has a narrow responsibility:
| Method | What it does |
| --- | --- |
| `Binary()` | Returns the executable name expected on `PATH`. |
| `BuildArgs()` | Builds `argv[1:]` for the initial harness invocation from a resolved `DispatchSpec`. |
| `EnvVars()` | Returns additional `KEY=VALUE` entries needed by the harness for this dispatch. |
| `ParseEvent()` | Parses one stdout line into a normalized `HarnessEvent`. This is the main translation boundary between engine-native streams and agent-mux event types. |
| `SupportsResume()` | Declares whether the adapter can restart from a prior session with `ResumeArgs()`. |
| `ResumeArgs()` | Builds the engine-specific argv for resuming a known session and passing an inbox message back into the harness. |
Implementation notes:
- `CodexAdapter` is effectively stateless.
- `ClaudeAdapter` keeps a `sync.Mutex`-protected `toolInputs` map so `tool_result` events can be correlated back to the earlier `tool_use`.
- `GeminiAdapter` keeps a `pendingFiles` map so a later `write_file` result can be attributed to the original path.
- `AgyAdapter` is intentionally minimal for events: plain stdout in, final text out. Resume uses agy conversation IDs discovered from `agy.log`.
- `GrokAdapter` uses adapter-owned prompt files, exact predeclared UUID sessions, headless streaming JSON, and private diagnostics sidecars.

## Side-by-Side Summary
| Engine | Binary | Best for | Key flags | Resume support | Tool calling | Event streaming format |
| --- | --- | --- | --- | --- | --- | --- |
| Codex | `codex` | Implementation, debugging, edits | `--json`, `-s` / `--dangerously-bypass-approvals-and-sandbox`, `-c model_reasoning_effort=...`, `--add-dir` | Yes, after `thread.started` | Full | `codex exec --json` NDJSON |
| Claude | `claude` | Planning, synthesis, review | `-p`, `--output-format stream-json`, `--verbose`, `--permission-mode`, `--system-prompt`, `--max-turns` | Yes, after `system` `init` | Full | `stream-json` |
| Gemini | `gemini` | Second opinion, contrast check | `-p`, `-o stream-json`, `-m`, `--approval-mode`, `--include-directories` | Yes, after `init` | Functional; `read_file`, `write_file`, `replace`, `shell` tracked | `stream-json`, with non-JSON stdout surfaced as raw passthrough |
| Agy | `agy` | Experimental CLI-first model access | `--sandbox`, `--print-timeout`, `--log-file`, `--model`, `--add-dir`, `--conversation`, `-p` | Yes, after conversation ID discovery from `agy.log` | Not surfaced as structured tool events | Plain stdout |
| Grok | `grok` | Grok Build coding sessions | `--prompt-file`, `--output-format streaming-json`, `--session-id`, `--resume`, `--sandbox`, `--model` | Yes, with exact predeclared UUID | Not surfaced as structured tool events | `streaming-json` text/error/end events |

For the current user-facing capability matrix and built-in model allowlists, run:

```bash
agent-mux config engines
agent-mux config engines --json
```

That surface is conservative. It reports only capabilities agent-mux exposes through its stable dispatch contract, not every feature the underlying provider or local CLI might support.
All adapters plug into the same supervision loop:
- process spawn and process-group shutdown
- stdout event parsing into normalized harness events
- artifact-first result assembly
- timeout, liveness, and inbox handling
- recovery and resume wiring

## Codex Adapter
`CodexAdapter` maps agent-mux dispatch state onto `codex exec`.
### Binary
`Binary()` uses the PATH-resolved executable recorded during capability discovery when available; otherwise it resolves `codex` directly from `PATH`:
```text
/resolved/path/to/codex
```
### Command Construction
Initial invocation shape:
```bash
codex exec --json [-m <model>] <sandbox-flag> [-C <cwd>] \
  [-c model_reasoning_effort=<level>] [-c agents.enabled=false] [--add-dir <dir> ...] -
```
The adapter builds this in `BuildArgs()` with these rules:
- always starts with `exec --json`
- adds `-m <model>` only when `spec.Model` is non-empty
- resolves sandbox flags from `permission-mode`, `sandbox`, and `FullAccess`
- adds `-C <cwd>` when `spec.Cwd` is set
- maps canonical `spec.Effort` to `-c model_reasoning_effort=<level>`
- adds `-c agents.enabled=false` only when `--codex-leaf` is requested
- forwards additional directories as repeated `--add-dir`
- prepends the system prompt directly into the final prompt text
- sends that input once over stdin and closes the stream

The literal `-` keeps long prompts off the Codex child command line.
This also prevents an initial dash in the text from being parsed as a flag.
Use `--prompt-file` or the JSON stdin interface to avoid putting the prompt
on the agent-mux command line too. Dispatch metadata and native rollouts
can still contain private content.

System prompt handling is not a dedicated Codex CLI flag. The adapter does:
```text
finalPrompt = SystemPrompt + "\n\n" + Prompt
```
That matters for prompt composition order: by the time the adapter sees `spec.SystemPrompt`, the higher-level dispatch path has already merged role, profile, and CLI prompt layers.
### Sandbox Resolution
Codex does not use `--permission-mode` directly. The adapter resolves the sandbox flag with four conditions:
| Condition | Flag emitted |
| --- | --- |
| `EngineOpts["permission-mode"]` is set | `-s <permission-mode>` |
| sandbox is `danger-full-access` and `spec.FullAccess == true` | `--dangerously-bypass-approvals-and-sandbox` |
| sandbox is `danger-full-access` and `spec.FullAccess == false` | `-s danger-full-access` |
| any other sandbox value | `-s <sandbox>` |
If no sandbox option is present, the default base value is `danger-full-access`. The Codex preview reports that effective mode in `dispatch_spec.sandbox`. Its `full_access` field reports whether the full-access switch would be used. For restricted work select `--sandbox read-only` or `--sandbox workspace-write` explicitly. The adapter repeats the selected restriction on resume using `-c sandbox_mode=...`.

An explicit Codex `--sandbox` or JSON `engine_opts.sandbox` overrides the inherited `AGENT_MUX_PERMISSION_MODE` default. An explicit legacy `permission-mode` still takes precedence. Preflight validates the effective `-s` value, including a legacy `permission-mode` override. Use `--sandbox read-only`, `--sandbox workspace-write` or `--sandbox danger-full-access`. Other engines' permission names such as `plan` fail before launch.

### Native collaboration

On Codex CLI 0.177.3 or newer, `--codex-leaf` or `"engine_opts":{"codex-leaf":true}` disables native Codex collaboration tools through [`agents.enabled`](https://developers.openai.com/codex/config-reference/). The flag fails preflight for older or unknown CLI versions. Without it, Codex chooses its native collaboration policy. Separately launched processes, including shell invocations of agent-mux, have independent controls. Agent-mux `--max-depth` applies to nested agent-mux dispatches. A worker that delegates through native Codex tools should omit `--codex-leaf`.
### Event Parsing
Codex emits NDJSON under `--json`. The adapter recognizes these main event families:
- `thread.started` -> session start
- `item.started` / `item.completed` -> command runs, tool starts, file writes, or agent messages
- `item.updated` for `agent_message` -> progress text
- `turn.completed` -> turn-complete with token usage
- `turn.failed` and `error` -> failure and error events
Unknown or non-matching JSON is passed through as raw events instead of failing the run.

The adapter reads [`codex exec --json` items](https://github.com/openai/codex/blob/rust-v0.178.0/codex-rs/exec/src/exec_events.rs). The `thread.started.thread_id` value becomes `metadata.session_id`. An answer must come from the last turn's `agent_message` with `phase: final_answer` or the legacy unphased form. Commentary, partial answers and reasoning are progress. An opened turn must complete. Failed turns and missing final answers fail the dispatch.

`command_execution.command` supplies the command string. A generic `tool_call` such as `exec` supplies only a tool name. Paired events and completion-only tools count once by item ID. Hook prompts, function outputs, subagent notifications and nonfatal error items do not create extra invocations. A successful `file_change` records all paths in `changes[]` or the legacy `file_path`. Failed patches record no writes.

Usage includes `reasoning_output_tokens` (legacy `reasoning_tokens`), `cached_input_tokens` and `cache_write_input_tokens`. The [0.177.3 processor](https://github.com/openai/codex/blob/rust-v0.177.3/codex-rs/exec/src/event_processor_with_jsonl_output.rs) reports cumulative thread counts, so agent-mux uses the last total. The [0.178.0 processor](https://github.com/openai/codex/blob/rust-v0.178.0/codex-rs/exec/src/event_processor_with_jsonl_output.rs) reports per-turn usage, so agent-mux sums completed turns on that release and newer versions. Unknown versions keep the legacy behavior.
### Resume
Codex resume is supported.
Resume command shape:
```bash
codex exec resume [-m <model>] [-c model_reasoning_effort=<level>] [-c agents.enabled=false] [-c sandbox_mode=<mode>] --json <session_id> -
```
Behavior details:
- `-m <model>` is included only when `spec.Model` is set
- canonical `spec.Effort` and any opt-in native agent restriction are reasserted on every resume
- `session_id` is positional, not a named flag
- the formatted inbox message goes through a new finite stdin stream
- an explicit read-only or workspace-write policy is reasserted on resume

## Claude Adapter
`ClaudeAdapter` maps agent-mux dispatch state onto `claude` with streamed JSON output.
### Binary
`Binary()` returns:
```text
claude
```
### Command Construction
Initial invocation shape:
```bash
claude -p --output-format stream-json --verbose [--model <model>] \
  [--max-turns <n>] [--permission-mode <mode>] \
  [--system-prompt <text>] [--add-dir <dir> ...] "<prompt>"
```
`BuildArgs()` applies these rules:
- always starts with `-p --output-format stream-json --verbose`
- forwards `--model` when `spec.Model` is set
- forwards `--max-turns` when `EngineOpts["max-turns"]` resolves to a positive integer
- forwards `--permission-mode` when present
- forwards the system prompt via a dedicated `--system-prompt` flag
- forwards additional directories as repeated `--add-dir`
- appends `spec.Prompt` as the final argument without merging in the system prompt
Claude is the only adapter here with a dedicated system prompt flag. Unlike Codex, it does not prepend the system prompt into the user prompt body.
### Event Parsing and Tool Correlation
Claude emits `stream-json` messages. The adapter recognizes three main top-level event classes:
- `system` with subtype `init` -> session start
- `assistant` -> progress text or tool activity
- `result` -> final response or result-level error
The non-obvious implementation detail is tool correlation. Claude emits `tool_use` and `tool_result` as separate content items. To map a later `tool_result` back to the originating file path or tool name, `ClaudeAdapter` stores tool metadata in a `sync.Mutex`-protected `toolInputs` map keyed by tool ID.
- file path for `Edit` and `Write`
- tool name when the result event omits it
- correct write attribution when a `tool_result` arrives after the original `tool_use`
Without that correlation layer, file-write events would lose path context.
### Resume
Claude resume is supported.
Resume command shape:
```bash
claude --resume <session_id> --continue "<message>"
```
The adapter does not add model or prompt flags to the resume invocation.

## Gemini Adapter
`GeminiAdapter` maps agent-mux dispatch state onto the Gemini CLI. It is the thinnest adapter operationally and the most constrained behaviorally.
### Binary
`Binary()` returns:
```text
gemini
```
### Command Construction
Initial invocation shape:
```bash
gemini -p "<prompt>" -o stream-json [-m <model>] \
  --approval-mode <mode> [--include-directories <dir1,dir2,...>]
```
`BuildArgs()` applies these rules:
- always starts with `-p <prompt> -o stream-json`
- forwards `-m <model>` when `spec.Model` is set
- maps `EngineOpts["permission-mode"]` to Gemini `--approval-mode`
- `--approval-mode` defaults to `yolo` when no `permission-mode` engine opt is configured. Valid values: `default`, `auto_edit`, `yolo`, `plan`.
- joins additional directories into a single comma-separated `--include-directories` value

### Effort / Reasoning

Gemini CLI does not support an effort or reasoning-effort flag. AgentMUX does not forward canonical `DispatchSpec.Effort` to Gemini; use model selection to control depth. The deprecated `--reasoning` alias is a Codex compatibility surface and should not be used for Gemini.

### System Prompt Handling
Gemini does not get a direct system prompt flag. The adapter uses an environment-file path instead:
- writes `spec.SystemPrompt` to `<artifact_dir>/system_prompt.md`
- returns `GEMINI_SYSTEM_MD=<artifact_dir>/system_prompt.md` from `EnvVars()`
This has an important edge condition: if `spec.ArtifactDir` is empty, the system prompt is dropped. The adapter returns no env var and does not fail the dispatch.
### Event Parsing and Limitations
Gemini parsing is intentionally defensive:
- empty lines are ignored
- non-JSON stdout lines are surfaced as `raw_passthrough` events
- JSON parse failures are returned as adapter errors

**Dual event schema:** The adapter handles both v0.34.0+ schema (`tool_name`/`parameters`) and legacy schema (`name`/`input`). `resolvedName()` and `resolvedParams()` abstract this. Error detection: `Status == "error"` (new) vs `IsError` (legacy).

**Tool tracking:** `write_file` and `replace` are both tracked through `pendingFiles` for path attribution on `tool_result`. `shell` and `run_shell_command` are both recognized as command-run events.

**Delta buffer:** Streaming assistant messages are accumulated in `deltaBuffer` and flushed as response text on `result` events. Falls back to `raw.Result` when no deltas have accumulated.

**Actual model resolution:** `resolveActualModel()` extracts the model that actually served the request from the per-model stats map. Relevant for auto-routing profiles.

Known limitations:

- Resume session IDs silently degrade to `"latest"` for UUID inputs
- System prompt depends on `ArtifactDir`; without it, silently dropped
- Tool support present but less battle-tested than Codex/Claude adapters

### Resume
Gemini resume is supported.
Resume command shape:
```bash
gemini --resume <session_id> -p "<message>"
```
When `sessionID` matches a UUID pattern, the adapter logs a warning and uses `"latest"` instead — Gemini CLI `--resume` only accepts numeric indices or `"latest"`.

## Agy Adapter
`AgyAdapter` maps agent-mux dispatch state onto the `agy` CLI. This support is experimental and CLI-first. It does not imply access to plugins, MCP servers, browser automation, Google services, or any provider-specific service actions beyond what the local `agy` binary itself supports.

See [agy.md](agy.md) for the operator-facing agy contract, model cache behavior, steering examples, and live AX gates.

### Binary
`Binary()` returns:
```text
agy
```
### Command Construction
Initial invocation shape:
```bash
agy --sandbox --print-timeout <seconds>s [--log-file <artifact_dir>/agy.log] \
  [--model <model>] [--add-dir <dir> ...] [--conversation <id>] -p "<prompt>"
```
`BuildArgs()` applies these rules:
- always passes `--sandbox`; the local `agy` CLI owns the exact isolation semantics
- never emits a dangerous sandbox-skip or approval-bypass flag
- sets `--print-timeout` to `spec.TimeoutSec + spec.GraceSec + 5s` when a dispatch timeout is set, so agent-mux owns the user-visible timeout; falls back to 300s when unset
- writes provider diagnostics to `<artifact_dir>/agy.log` when an artifact directory exists
- forwards `--model` when `spec.Model` is set
- forwards additional directories as repeated `--add-dir`
- forwards `--conversation` on resume when a prior agy conversation ID has been discovered
- prepends `spec.SystemPrompt` into the prompt body because there is no dedicated system prompt flag

Preflight rejects explicit portable sandbox/permission/reasoning/max-turn/full-access options for agy dispatches. Implicit CLI defaults are ignored by the adapter; supported agy arguments are limited to the local CLI sandbox flag, print-timeout backstop, diagnostics log path, model, add-dir, resume conversation ID, and prompt.

### Output and Artifacts
Agy output is plain stdout, not an event stream. The supervision loop captures stdout verbatim and assembles the final response from that captured stream. A clean exit with empty stdout fails with `harness_empty_output` unless private Antigravity diagnostics classify a provider 429/overload as `provider_rate_limited`. Provider diagnostics in `agy.log` and Antigravity transcripts remain private runtime diagnostics and are not appended to user-visible structured errors.

### Resume and Steering
Agy supports resume through conversation IDs discovered in `<artifact_dir>/agy.log`. `SupportsResume()` returns true and `ResumeArgs()` rebuilds a print invocation with `--conversation <id>`. Because agy does not expose structured activity events, nudge and redirect delivery uses resume-based inbox semantics rather than live FIFO injection. `agent-mux steer <id> abort` remains supported through SIGTERM or `control.json`.

### Multimodal and Image Generation
The current capability matrix marks agy multimodal input and image generation as supported because local live smoke tests verified PDF/PNG consumption and creation of a generated PNG through the local agy setup. This is not a universal guarantee for every agy provider, model, account, or quota state. agent-mux still treats agy output as plain stdout: image or multimodal activity is not surfaced as structured tool events, file events, token usage, or cost usage. Ask agy for named file outputs when generated artifacts matter, then verify those files.

### Model Discovery
Agy model discovery is deterministic on normal paths and explicit when refreshed. `agent-mux config engines` reports the active agy allowlist from `~/.agent-mux/cache/agy-models.json` when a valid cache exists, otherwise it reports the built-in fallback. Normal config reads and dispatch validation do not invoke `agy`.

To refresh the cache, run:

```bash
agent-mux config engines --refresh-models --engine agy
agent-mux config engines --refresh-models --engine agy --json
```

The refresh path runs `agy models` with a short timeout, parses the returned model names, writes `~/.agent-mux/cache/agy-models.json`, and reports `model_source`, `model_status`, and `model_cache_path` in the capability matrix. If refresh fails, the command exits non-zero and reports fallback status without changing normal dispatch semantics.

## Grok Adapter
Grok support targets the local Grok Build CLI, not the xAI API and not the `xai` skill search surface.

Initial invocation shape:
```bash
grok --cwd <cwd> --prompt-file <artifact_dir>/grok_prompt.md \
  --output-format streaming-json --session-id <uuid> --model <model> \
  --no-subagents --no-memory --no-auto-update --no-alt-screen \
  --disable-web-search --debug-file <artifact_dir>/grok.debug.log
```

The built-in Grok model default is `grok-4.5`, verified against Grok CLI `0.2.93 (f00f96316d4b)`. AgentMUX omits native sandbox flags by default; live 0.2.93 smoke tests showed `--sandbox workspace` and `--sandbox read-only` can hang in headless dispatch, while omitted sandbox and explicit `--sandbox off` complete. Refresh the dynamic allowlist after Grok CLI updates:

```bash
agent-mux config engines --refresh-models --engine grok --json
```

That v1 prompt-file/streaming-json path is still the default. v1.5 adds an opt-in structured report mode using AgentMUX-owned engine options, not raw Grok native passthrough flags:

```json
{
  "grok-worker-report-schema": "agent-mux.worker-report.v1"
}
```

In that mode, agent-mux keeps the prompt in the private `--prompt-file` sidecar, passes the AgentMUX worker-report schema as `--json-schema`, and uses `--output-format json`. The mode is for coding/text worker reports only. `DispatchResult.status` remains transport-level; task-level `done`, `partial`, `blocked`, or `failed` status lives in the rendered response and public `worker_report.json` artifact. `worker_report.json` is sanitized canonical JSON. `grok_prompt.md` and `grok_resume_*.md` are private diagnostics and are excluded from public artifact scans and recovery prompts. This path is fake-covered for bounded text-only worker reports, but it remains opt-in and does not expand the conservative Grok capability matrix. Native `--prompt-json` is intentionally not used in the production dispatch path.

Grok preflight rejects native surfaces that are not part of the stable agent-mux contract: custom sandbox aliases, permission/reasoning/full-access/add-dir/max-turns overrides, raw `prompt-json` and `json-schema` passthrough, subagents, memory, plugins, MCP, hooks, best-of-n, trace/export/debug-file controls, worktree/fork/continue, image or multimodal options, web/X search toggles, native allow/deny rules, and explicit approval overrides. Although Grok CLI exposes native `--best-of-n`, AgentMUX intentionally rejects it until candidate isolation, winner selection, per-candidate artifacts, file-write attribution, timeout/cost accounting, privacy, and selected-session resume semantics are owned by AgentMUX. AgentMUX bounds Grok runs with dispatch timeout/grace, not Grok's native `--max-turns`; live smoke showed native max-turn cancellation can complete internally without terminating the CLI process promptly. The adapter also does not forward allow/deny or web-search options if preflight is bypassed.

Resume uses `--resume <uuid>` plus an adapter-owned resume prompt file; resume invocations do not pass `--session-id`. Grok diagnostic files, prompt files, session sidecars, local auth/config/model caches, raw stdout/stderr, exports, and traces are private runtime artifacts and are excluded from public artifact scans and recovery prompts.

Grok does not currently expose structured tool calls, file-change telemetry, token usage, cost usage, image input, image output, native X search, native web search, ACP/stdio, plugins, MCP, memory, native subagents, or GAAL-native session indexing through agent-mux. Use `agent-mux config engines --json` as the authoritative capability matrix.

## Model Validation
Model validation happens before dispatch, after profile/CLI resolution. Codex first resolves the executable from `PATH`, then tries live `codex debug models`, bundled `codex debug models --bundled`, and finally the conservative fallback below. Discovery is bounded and reused per resolved executable path. A successful higher-priority catalog replaces lower-priority catalogs; it is never unioned with them.

Codex validates visible model membership and effort against the active catalog. See [Codex model selection](./config.md#codex-model-selection) for fallback behavior, example effort levels and recovery from a stale profile pin.

`DispatchSpec.Effort` is canonical and defaults to high. Deprecated `--reasoning` only maps into that field; a differing explicit pair fails preflight.

Fallback model sets are currently:
| Engine | Fallback models |
| --- | --- |
| `codex` | `gpt-5.5`, `gpt-5.4`, `gpt-5.4-mini`, `gpt-5.3-codex-spark`, `gpt-5.2-codex` |
| `claude` | `claude-opus-4-6`, `claude-sonnet-4-6`, `claude-haiku-4-5` |
| `gemini` | `gemini-2.5-flash`, `gemini-2.5-pro`, `gemini-3-flash-preview`, `gemini-3.1-pro-preview` |
| `grok` | `grok-4.5`, `grok-composer-2.5-fast` |
| `agy` | `Gemini 3.1 Pro (High)`, `Gemini 3.1 Pro (Low)`, `Gemini 3.5 Flash (High)`, `Gemini 3.5 Flash (Medium)`, `Gemini 3.5 Flash (Low)`, `Claude Sonnet 4.6 (Thinking)`, `Claude Opus 4.6 (Thinking)`, `GPT-OSS 120B (Medium)` |
On a miss, the error path uses `dispatch.FuzzyMatchModel()`. That function runs a case-insensitive Levenshtein comparison across the valid models for the chosen engine and returns the best match when distance is `<= 3`.
The resulting error message includes:
- the requested engine
- the rejected model
- the valid model list
- a `Did you mean "<model>"?` suggestion when fuzzy matching finds one
Validation is engine-specific because each engine gets its own allowed list from config or fallback defaults.

## Authentication
Authentication is owned by the underlying harness CLIs, but agent-mux documents the expected environment and known fallbacks.
| Engine | Primary env var | Fallback |
| --- | --- | --- |
| Codex | `OPENAI_API_KEY` | OAuth device auth via `codex auth` using `~/.codex/auth.json` |
| Claude | `ANTHROPIC_API_KEY` | Device OAuth subscription login exists, but should not be used for automation |
| Gemini | `GEMINI_API_KEY` | No documented fallback in this repo |
| Agy | Owned by local `agy` CLI configuration | No agent-mux-managed fallback |
| Grok | Owned by local `grok` CLI login/configuration | No agent-mux-managed fallback |
Operational notes:
- agent-mux does not inject provider credentials itself; it expects the harness environment to already be usable
- Codex and Claude can still dispatch when their CLI has a valid non-key auth path available
- Gemini is documented here with `GEMINI_API_KEY` only
Anthropic ToS compliance matters here: for the `claude` engine, automated use should go through `ANTHROPIC_API_KEY`. Device OAuth subscription login falls under Anthropic consumer terms and is not the compliant path for scripted workflows.
## Cross-References
- [dispatch.md](dispatch.md) for dispatch assembly and lifecycle outside the adapter boundary
- [config.md](config.md) for model lists, engine defaults, profile frontmatter, and engine option sources
- [architecture.md](architecture.md) for the wider supervision loop, package map, and system rationale
