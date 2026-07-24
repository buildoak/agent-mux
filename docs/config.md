# Configuration

agent-mux configuration is prompt-driven. Worker identity, engine defaults, and dispatch parameters live in markdown files with YAML frontmatter at `~/.agent-mux/prompts/`. There is no TOML config, no per-project config, no merge chain. One global directory, one file per worker.

The binary uses prompt files and environment variables. `~/.agent-mux/config.toml` is a coordinator-layer configuration consumed by R. Jenkins for role routing, variant selection, and pipeline definitions. The binary does not parse TOML.

## Prompt Files

Each prompt file is a markdown document at `~/.agent-mux/prompts/<name>.md`:

```markdown
---
engine: codex
model: gpt-5.4
effort: high
timeout: 1800
grace: 300
convergence_checkpoint: 1200
description: "Scoped implementation with built-in verification"
---

# Lifter

You are a lifter. You build what was specified, verify it works, and report back.

## How You Think

Read before you write. Understand the existing code, its conventions...
```

The YAML frontmatter sets dispatch defaults. The markdown body becomes the system prompt.

## Frontmatter Schema

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `engine` | string | no | `agy`, `claude`, `codex`, `gemini`, or `grok` |
| `model` | string | no | Model name for the engine |
| `effort` | string | no | Canonical depth field. `low`, `medium`, `high`, `xhigh`, plus model-dependent Codex `max`/`ultra`. Gemini ignores it; use model selection there |
| `timeout` | int | no | Timeout in seconds; must be > 0 when set |
| `grace` | int | no | Grace after the soft timeout, in seconds; must be > 0 when set |
| `convergence_checkpoint` | int | no | One-shot checkpoint after dispatch start, in seconds; must be > 0 and less than `timeout` after resolution |
| `description` | string | no | Human-readable purpose line for `config prompts` |
| `skills` | string[] | no | Skill names to inject automatically |

All fields are optional. A prompt file with no frontmatter at all is valid -- the markdown body is used as the system prompt, and all dispatch parameters must come from CLI flags or JSON fields.

## Resolution Order

CLI flags and JSON fields always win over frontmatter. Frontmatter wins over hardcoded defaults.

```text
hardcoded defaults
  |
  v
frontmatter (from prompt file)
  |
  v
CLI flags / --stdin JSON fields
```

Concretely for each field:

| Field | Hardcoded Default | Frontmatter | CLI / JSON |
| --- | --- | --- | --- |
| `engine` | *(none -- required)* | `engine:` | `--engine` / `-E` / `"engine"` |
| `model` | *(none)* | `model:` | `--model` / `-m` / `"model"` |
| `effort` | `high` | `effort:` | `--effort` / `-e` / `"effort"` |
| `timeout` | `900` | `timeout:` | `--timeout` / `-t` / `"timeout_sec"` |
| `grace` | `timeout / 2` | `grace:` | `--grace` / `"grace_sec"` |
| `convergence_checkpoint` | disabled | `convergence_checkpoint:` | `--convergence-checkpoint` / `"convergence_checkpoint_sec"` |
| `max_depth` | `2` | *(not in frontmatter)* | `--max-depth` / `"max_depth"` |
| `system_prompt` | *(none)* | markdown body | `--system-prompt` / `-s` |
| `skills` | *(none)* | `skills:` | `--skill` / `"skills"` |

Key behaviors:

- **Engine is required.** If no engine is set after resolution, the dispatch fails with `invalid_args`.
- **Frontmatter timing must be positive.** A zero or negative `timeout`, `grace`, or `convergence_checkpoint` is a validation error.
- **Grace remains backward compatible.** When omitted, `grace_sec = timeout_sec / 2` (minimum 1).
- **Checkpoint is opt-in and bounded.** When omitted it is disabled; when set it must resolve below `timeout_sec`.
- **Skills merge.** Frontmatter skills are prepended; request skills follow. Duplicates are removed.
- **System prompt from frontmatter is the default.** An explicit `--system-prompt` or `system_prompt` JSON field replaces it entirely.

### `--stdin` Mode Resolution

In `--stdin` mode, the same resolution applies but using JSON field presence instead of CLI flag tracking:

```json
{
  "profile": "lifter",
  "prompt": "Add retry logic to client.ts",
  "cwd": "/repo",
  "model": "gpt-5.4-mini"
}
```

Here `model` overrides the frontmatter value (`gpt-5.4`), while `engine`, `effort`, and timing come from the lifter profile's frontmatter. Explicit `grace_sec` and `convergence_checkpoint_sec` JSON fields override their profile values in the same way. `coordinator` is accepted as an alias for `profile`.

## Profile Discovery

`agent-mux config prompts` discovers all `.md` files in `~/.agent-mux/prompts/` and displays their metadata:

```bash
$ agent-mux config prompts
NAME                  ENGINE  MODEL             EFFORT  TIMEOUT  GRACE  CHECKPOINT  DESCRIPTION
architect             claude  claude-opus-4-6   high    900                         Strategic plans with verification gates -- tradeoffs, risks, step-by-step specs
lifter                codex   gpt-5.4           high    1800                         Scoped implementation -- code changes with built-in verification
sol-ultra             codex   gpt-5.6-sol       ultra   10800    1800   7200        Opt-in GPT-5.6 Sol worker at ultra reasoning
scout                 codex   gpt-5.4-mini      low     180                          Quick read-only probe -- existence checks, single-fact lookups, status reads
```

`agent-mux config prompts --json` emits a JSON array for programmatic use:

```json
[
  {
    "name": "lifter",
    "path": "/Users/you/.agent-mux/prompts/lifter.md",
    "source": "~/.agent-mux/prompts",
    "engine": "codex",
    "model": "gpt-5.4",
    "effort": "high",
    "timeout": 1800,
    "grace": 300,
    "convergence_checkpoint": 1200,
    "description": "Scoped implementation with built-in verification"
  }
]
```

## Hardcoded Defaults

When frontmatter and CLI leave a field unset, these hardcoded values apply:

| Parameter | Default | Source |
| --- | --- | --- |
| `effort` | `high` | hardcoded in `main.go` |
| `timeout_sec` | `900` | `config.DefaultTimeoutSec` |
| `grace_sec` | `timeout_sec / 2` | proportional, minimum 1 |
| `convergence_checkpoint_sec` | disabled (`0`) | opt-in only |
| `max_depth` | `2` | `config.MaxDepth()`, overridable via `AGENT_MUX_MAX_DEPTH` |
| `permission_mode` | *(engine-specific)* | `config.PermissionMode()`, overridable via `AGENT_MUX_PERMISSION_MODE` |

### Liveness Defaults

Liveness supervision uses hardcoded defaults overridable via environment variables:

| Parameter | Default | Env Override |
| --- | --- | --- |
| `heartbeat_interval_sec` | `15` | `AGENT_MUX_HEARTBEAT_INTERVAL_SEC` |

### Model Validation

Each engine has a fallback model allowlist. Codex uses this list only when CLI catalog discovery is unavailable:

| Engine | Fallback models |
| --- | --- |
| `codex` | `gpt-5.5`, `gpt-5.4`, `gpt-5.4-mini`, `gpt-5.3-codex-spark`, `gpt-5.2-codex` |
| `claude` | `claude-opus-4-6`, `claude-sonnet-4-6`, `claude-haiku-4-5` |
| `gemini` | `gemini-2.5-flash`, `gemini-2.5-pro`, `gemini-3-flash-preview`, `gemini-3.1-pro-preview` |
| `grok` | `grok-4.5`, `grok-composer-2.5-fast` |
| `agy` | `Gemini 3.1 Pro (High)`, `Gemini 3.1 Pro (Low)`, `Gemini 3.5 Flash (High)`, `Gemini 3.5 Flash (Medium)`, `Gemini 3.5 Flash (Low)`, `Claude Sonnet 4.6 (Thinking)`, `Claude Opus 4.6 (Thinking)`, `GPT-OSS 120B (Medium)` |

An unrecognized model produces a `model_not_found` error with fuzzy suggestions. Codex discovery runs once per resolved executable path and uses this order:

1. live `codex debug models` account catalog
2. bundled `codex debug models --bundled` catalog when live discovery fails, is malformed, or times out
3. conservative built-in legacy fallback

A successful catalog replaces the lower-priority catalog; model lists are never unioned. Hidden entries are excluded, while visible CLI models with `supported_in_api: false` remain allowed because agent-mux invokes the CLI. Max and Ultra require an explicit model plus live or bundled proof; the legacy fallback never proves those tiers.

Codex 0.144.1 reports:

| Model | Supported effort |
| --- | --- |
| `gpt-5.6-sol` | `low`, `medium`, `high`, `xhigh`, `max`, `ultra` |
| `gpt-5.6-terra` | `low`, `medium`, `high`, `xhigh`, `max`, `ultra` |
| `gpt-5.6-luna` | `low`, `medium`, `high`, `xhigh`, `max` |
| `gpt-5.5`, `gpt-5.4`, `gpt-5.4-mini` | `low`, `medium`, `high`, `xhigh` |
For Grok, dynamic model caches replace the built-in fallback list when present.
This prevents removed beta models from staying dispatch-valid after
`agent-mux config engines --refresh-models --engine grok --json`.

### Engine Capabilities

Use `agent-mux config engines` for the current engine capability matrix and active model allowlists. Add `--json` for machine-readable output.

The JSON entries include:

- `engine`
- `models`
- `model_source`
- `model_status`
- `model_cache_path`
- `codex_cli_path`
- `codex_cli_version`
- `catalog_scope`
- `catalog_fetched_at`
- `degradation_reason`
- `model_capabilities`
- `supports_resume`
- `steer_semantics`
- `event_stream`
- `activity_tracking`
- `token_usage`
- `cost_usage`
- `artifact_scan`
- `multimodal_input`
- `image_generation`
- `notes`

The built-in `agy` and `grok` fallbacks remain deterministic. To refresh one dynamic model cache explicitly:

```bash
agent-mux config engines --refresh-models --engine agy --json
agent-mux config engines --refresh-models --engine grok --json
```

Those refresh commands run `agy models` or `grok models` with a short timeout, parse model names, and write `~/.agent-mux/cache/agy-models.json` or `~/.agent-mux/cache/grok-models.json`. Normal agy/Grok validation uses those caches without calling their CLIs. Codex is different: normal `config engines` and explicit Codex model validation perform process-cached CLI catalog discovery and report its provenance.

`DispatchSpec.Effort` is canonical and defaults to `high`. `--reasoning` and stdin `engine_opts.reasoning` are deprecated one-release aliases: they populate `effort`, are removed before adapter invocation, and conflict with a differing explicit effort.

For `agy`, `supports_resume` means resume via Antigravity conversation IDs discovered from `agy.log`. `event_stream` remains false because agy still returns plain stdout; `activity_tracking`, `token_usage`, and `cost_usage` remain false because agent-mux does not receive structured tool/file/usage events from agy.

For `grok`, `supports_resume` means resume via an exact predeclared UUID session and inbox-backed `--resume`. `event_stream` is true for headless streaming JSON text/error/end events. Activity tracking, token usage, cost usage, multimodal input, image generation, web search, X search, native tool telemetry, and GAAL-native session indexing remain unclaimed.

See [agy.md](agy.md) for the full agy model-cache and steering contract.

## Hooks

Hooks are configured through `.agent-mux/hooks/` directories (project-local discovery) and operate on harness events. Hook scripts receive JSON on stdin and return exit codes to allow, block, or warn.

| Script | Trigger |
| --- | --- |
| `pre-dispatch.sh` | Before harness launch |
| `on-event.sh` | On each harness event |

Exit codes: `0` = allow, `1` = block, `2` = warn.

`event_deny_action` controls whether a denied event kills the dispatch or downgrades to a warning.

Hook environment variables:

- Pre-dispatch: `HOOK_PHASE`, `HOOK_PROMPT`, `HOOK_SYSTEM_PROMPT`
- Event: `HOOK_PHASE`, `HOOK_COMMAND`, `HOOK_FILE_PATH`, `HOOK_TOOL`, `HOOK_TEXT`

## Skill Injection

`LoadSkills()` resolves skill names in this order:

1. `<cwd>/.claude/skills/<name>/SKILL.md`
2. Each configured search path as `<search_path>/<name>/SKILL.md`

First readable match wins. Loaded content is wrapped as `<skill name="NAME"> ... </skill>`. If the resolved skill directory contains `scripts/`, that path is added to the dispatch.

Skills from profile frontmatter are prepended to request skills. Duplicates are removed.

## Config Inspection Commands

```bash
agent-mux config                    # summary of hardcoded defaults and env overrides
agent-mux config prompts            # list all profiles with metadata
agent-mux config prompts --json     # JSON array of profile catalog
agent-mux config engines            # active engine capability/model matrix
agent-mux config engines --json     # JSON array of engine capabilities and active models
agent-mux config engines --refresh-models --engine agy --json   # explicitly refresh agy model cache
agent-mux config engines --refresh-models --engine grok --json  # explicitly refresh Grok model cache
agent-mux config skills             # list discoverable skills
agent-mux config skills --json      # JSON array of skills
```

## Cross-References

- [Dispatch](./dispatch.md) for the `DispatchSpec` and `DispatchResult` contract
- [Engines](./engines.md) for adapter behavior and per-harness differences
- [CLI Reference](./cli-reference.md) for commands, flags, and stdin mode
- [Architecture](./architecture.md) for the system design and package map
