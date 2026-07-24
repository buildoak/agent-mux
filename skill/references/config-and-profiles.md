# Configuration and Profiles

Profile discovery, frontmatter schema, resolution order, hooks, and skills.

---

## Prompt Files

Worker identity lives in `~/.agent-mux/prompts/<name>.md`. Single global
directory. No per-project config, no TOML, no merge chain.

```markdown
---
engine: codex
model: gpt-5.4
effort: high
timeout: 900
grace: 180
convergence_checkpoint: 600
description: "Scoped implementation with built-in verification"
---

# Lifter

You are a lifter. You build what was specified, verify it works, and report back.
```

The YAML frontmatter sets dispatch defaults. The markdown body becomes the
system prompt when no explicit system prompt is supplied.

---

## Frontmatter Schema

| Field | Type | Required | Notes |
|-------|------|----------|-------|
| `engine` | string | no | `agy`, `claude`, `codex`, `gemini`, or `grok` |
| `model` | string | no | Model name for the engine |
| `effort` | string | no | Canonical depth: `low`, `medium`, `high`, `xhigh`, plus model-dependent Codex `max`/`ultra`. Gemini ignores it |
| `timeout` | int | no | Timeout in seconds; must be > 0 when set |
| `grace` | int | no | Grace after the soft timeout, in seconds; must be > 0 when set |
| `convergence_checkpoint` | int | no | One-shot checkpoint after dispatch start; must be > 0 and resolve below `timeout` |
| `description` | string | no | Human-readable purpose line for `config prompts` |
| `skills` | string[] | no | Skill names to inject automatically |

All fields are optional. A file with no frontmatter is valid -- the body is
used as the system prompt and all dispatch parameters must come from CLI
flags or JSON fields.

---

## Resolution Order

CLI flags and JSON fields always win. Frontmatter wins over hardcoded
defaults. In standard CLI mode this is based on flag presence; in `--stdin`
mode it is based on JSON field presence.

```text
hardcoded defaults
  |
  v
frontmatter (from prompt file)
  |
  v
CLI flags / --stdin JSON fields
```

| Field | Hardcoded Default | Frontmatter | CLI / JSON |
|-------|-------------------|-------------|------------|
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

- **Engine is required.** If no engine is set after resolution, the dispatch
  fails with `invalid_args`.
- **Frontmatter timing must be positive.** Zero or negative `timeout`,
  `grace`, or `convergence_checkpoint` values are validation errors.
- **Grace stays proportional when omitted.** `grace_sec = timeout_sec / 2`
  (minimum 1).
- **Checkpoint is opt-in.** Omission disables it; a configured checkpoint
  must resolve below `timeout_sec`.
- **Skills merge.** Profile/frontmatter skills are prepended before request
  skills. Duplicate skill names are skipped by `LoadSkills`.
- **System prompt from frontmatter is the default.** An explicit
  `--system-prompt` or `system_prompt` JSON field replaces it entirely.

---

## Profile Discovery

```bash
agent-mux config prompts           # human table
agent-mux config prompts --json    # JSON array for programmatic use
```

Example output:

```
NAME              ENGINE  MODEL             EFFORT  TIMEOUT  GRACE  CHECKPOINT  DESCRIPTION
architect         claude  claude-opus-4-6   high    900                         Strategic plans with verification gates
lifter            codex   gpt-5.4           high    900                         Scoped implementation with built-in verification
sol-ultra         codex   gpt-5.6-sol       ultra   10800    1800   7200        Opt-in GPT-5.6 Sol worker at ultra reasoning
```

JSON shape:

```json
[
  {
    "name": "lifter",
    "path": "/Users/you/.agent-mux/prompts/lifter.md",
    "source": "~/.agent-mux/prompts",
    "engine": "codex",
    "model": "gpt-5.4",
    "effort": "high",
    "timeout": 900,
    "grace": 180,
    "convergence_checkpoint": 600,
    "description": "Scoped implementation with built-in verification"
  }
]
```

---

## Hardcoded Defaults

When frontmatter and CLI leave a field unset:

| Parameter | Default | Source |
|-----------|---------|-------|
| `effort` | `high` | hardcoded in `main.go` |
| `timeout_sec` | `900` | `config.DefaultTimeoutSec` |
| `grace_sec` | `timeout_sec / 2` | proportional, minimum 1 |
| `convergence_checkpoint_sec` | disabled (`0`) | opt-in only |
| `max_depth` | `2` | `config.MaxDepth()`, overridable via `AGENT_MUX_MAX_DEPTH` |

### Liveness Defaults

| Parameter | Default | Env Override |
|-----------|---------|-------------|
| `heartbeat_interval_sec` | `15` | `AGENT_MUX_HEARTBEAT_INTERVAL_SEC` |

### Model Validation

Codex resolves its executable from `PATH` and discovers models once per process: live `codex debug models`, bundled `--bundled` after failure/timeout/malformed output, then the conservative fallback below. Successful catalogs replace lower-priority catalogs. Config JSON reports the flat `models` list and per-model reasoning matrix with source/status/scope/fetch time and CLI path/version.

Codex Max/Ultra require an explicit model and live/bundled proof. Sol/Terra support Ultra, Luna stops at Max, and GPT-5.5/5.4/5.4-mini stop at xhigh on Codex 0.144.1. `--reasoning` is deprecated and only aliases canonical `effort`; conflicting explicit values fail preflight.

| Engine | Fallback models |
|--------|----------------|
| `codex` | `gpt-5.5`, `gpt-5.4`, `gpt-5.4-mini`, `gpt-5.3-codex-spark`, `gpt-5.2-codex` |
| `claude` | `claude-opus-4-6`, `claude-sonnet-4-6`, `claude-haiku-4-5` |
| `gemini` | `gemini-2.5-flash`, `gemini-2.5-pro`, `gemini-3-flash-preview`, `gemini-3.1-pro-preview` |
| `grok` | `grok-4.5`, `grok-composer-2.5-fast` |
| `agy` | `Gemini 3.1 Pro (High)`, `Gemini 3.1 Pro (Low)`, `Gemini 3.5 Flash (High)`, `Gemini 3.5 Flash (Medium)`, `Gemini 3.5 Flash (Low)`, `Claude Sonnet 4.6 (Thinking)`, `Claude Opus 4.6 (Thinking)`, `GPT-OSS 120B (Medium)` |

### Engine capabilities

Discover the current engine matrix:

```bash
agent-mux config engines
agent-mux config engines --json
agent-mux config engines --refresh-models --engine agy --json
agent-mux config engines --refresh-models --engine grok --json
```

The JSON entries include active `models`, `model_source`, `model_status`, optional `model_cache_path`, and conservative capability fields. Codex adds `codex_cli_path`, `codex_cli_version`, `catalog_scope`, `catalog_fetched_at`, `degradation_reason`, and `model_capabilities`.

For agy and Grok, built-in model lists remain deterministic. `--refresh-models --engine agy` runs `agy models`; `--engine grok` runs `grok models`. Normal agy/Grok validation reads valid caches; Codex discovery is automatic and process-cached.

Operational rule: treat `agent-mux config engines --json` as the active allowlist. Valid agy and Grok caches replace built-in fallbacks for validation; for Grok this prevents removed beta models from remaining dispatch-valid. If an agy or Grok dispatch fails with `model_not_found`, run `agent-mux config engines --refresh-models --engine <agy|grok> --json`, inspect `model_source`, `model_status`, and `model_cache_path`, then retry with a listed model.

---

## Hooks

Hooks live in `.agent-mux/hooks/` directories (project-local discovery).

| Script | Trigger |
|--------|---------|
| `pre-dispatch.sh` | Before harness launch |
| `on-event.sh` | On each harness event |

### pre_dispatch

Receives JSON on stdin:

```json
{
  "phase": "pre_dispatch",
  "prompt": "...",
  "system_prompt": "..."
}
```

Environment: `HOOK_PHASE`, `HOOK_PROMPT`, `HOOK_SYSTEM_PROMPT`.

### on_event

Receives JSON on stdin:

```json
{
  "phase": "event",
  "text": "...",
  "command": "...",
  "tool": "...",
  "file_path": "/absolute/path"
}
```

Environment: `HOOK_PHASE`, `HOOK_COMMAND`, `HOOK_FILE_PATH`, `HOOK_TOOL`,
`HOOK_TEXT`.

### Exit codes

| Exit code | Meaning |
|-----------|---------|
| `0` | allow |
| `1` | block |
| `2` | warn |

stderr becomes the reason string. `event_deny_action` controls whether a
blocked event kills the dispatch (`kill`) or downgrades to a warning (`warn`).

---

## Skill Injection

### Resolution order

1. `AGENT_MUX_SKILL_PATH` entries
2. `<cwd>/.agent-mux/skills`
3. `<cwd>/.claude/skills`
4. `~/.agent-mux/skills`
5. `~/.claude/skills`

First readable match wins.

### Behavior

- agent-mux prepends a compact `Available skills...` reference block containing
  skill name, description, and `SKILL.md` path. It does not inline full skill
  bodies.
- `scripts/` directories from resolved skills are prepended to
  `EngineOpts["add-dir"]`
- Duplicate skill names are skipped
- `--skip-skills` disables skill injection but does not disable profile
  resolution

Discover skills:

```bash
agent-mux config skills
agent-mux config skills --json
```
