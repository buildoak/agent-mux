# CLI Reference

This page is the command and flag reference for the current CLI surface.

## Valid Commands

The top-level command set is:

- `dispatch` (default when no explicit command is given)
- `preview`
- `help`
- `list`
- `status`
- `result`
- `inspect`
- `wait`
- `steer`
- `config`
- `onboard`

`--signal`, `--stdin`, and `--version` are control flags on the default dispatch path, not standalone commands.

## Dispatch Flags

These flags are registered in normal dispatch mode.

| Flag | Short | Type | Default | Notes |
| --- | --- | --- | --- | --- |
| `--profile` | `-P` | string | empty | Profile name -- loads `~/.agent-mux/prompts/<name>.md` |
| `--engine` | `-E` | string | from profile | `agy`, `claude`, `codex`, `gemini`, `grok` |
| `--cwd` | `-C` | string | current dir | Working directory |
| `--model` | `-m` | string | from profile | Model override |
| `--effort` | `-e` | string | resolved later | `low`, `medium`, `high`, `xhigh`, plus model-dependent Codex `max`, `ultra` and `persistent`. Default is `high` |
| `--timeout` | `-t` | int | resolved later | Timeout seconds |
| `--system-prompt` | `-s` | string | empty | Inline system prompt (overrides profile body) |
| `--system-prompt-file` | | string | empty | System prompt file |
| `--prompt-file` | | string | empty | Prompt file instead of positional prompt |
| `--skill` | | string[] | empty | Repeatable skill name |
| `--context-file` | | string | empty | Context file path |
| `--artifact-dir` | | string | auto | Runtime artifact directory |
| `--recover` | | string | empty | Previous dispatch ID to continue |
| `--signal` | | string | empty | Deliver a message to a running resume-capable dispatch |
| `--full` | `-f` | bool | `true` | Full access mode |
| `--no-full` | | bool | `false` | Disable the full-access switch. For Codex select a restricted `--sandbox` explicitly. |
| `--max-depth` | | int | `2` | Recursive dispatch limit |
| `--skip-skills` | | bool | `false` | Skip skill injection |
| `--stdin` | | bool | `false` | Read dispatch JSON from stdin; implies `--yes` unless `--yes`/`-y` is explicitly set |
| `--yes` | | bool | `false` | Skip interactive confirmation |
| `--version` | | bool | `false` | Print version and installed-binary provenance JSON |
| `--verbose` | `-v` | bool | `false` | Raw harness lines plus events on stderr |
| `--stream` | `-S` | bool | `false` | All structured events on stderr |
| `--async` | | bool | `false` | Ack-first async flow; does not daemonize |

`-P` is the primary dispatch flag. It loads a profile from `~/.agent-mux/prompts/`, applying frontmatter defaults for engine, model, effort, timeout, and skills, and injecting the markdown body as the system prompt. CLI flags override any frontmatter value.

## Engine-Specific Flags

| Flag | Short | Engine | Type | Default | Notes |
| --- | --- | --- | --- | --- | --- |
| `--sandbox` | | Codex | string | `danger-full-access` | `danger-full-access`, `workspace-write`, or `read-only` |
| `--codex-leaf` | | Codex | bool | `false` | Disable native agent tools on launch and resume with Codex CLI 0.177.3+. Shell processes remain independent |
| `--reasoning` | `-r` | Codex | string | empty | Deprecated one-release alias for `--effort`; a differing explicit pair is rejected |
| `--add-dir` | | Codex/Claude/agy/Gemini | string[] | empty | Codex/Claude/agy forward repeated `--add-dir`; Gemini joins directories; explicit values are rejected for Grok |
| `--permission-mode` | | Codex/Claude/Gemini | string | empty | Adapter-specific permission or approval mode; explicit values are rejected for agy and Grok |
| `--sandbox` | | Grok | string | `workspace` | Only `workspace`, `read-only`, `strict`, or `devbox`; `custom` and Codex sandbox aliases are rejected |
| `--max-turns` | | Claude | int | `0` | Claude turn cap; explicit values are rejected for Grok, which is bounded by AgentMUX timeout/grace |

Grok also accepts the opt-in `engine_opts` key `grok-worker-report-schema=agent-mux.worker-report.v1` through JSON/stdin dispatches. Report mode keeps the prompt in the private prompt-file sidecar, passes the worker-report schema through `--json-schema`, and uses `--output-format json`; otherwise Grok defaults to prompt-file with streaming JSON. `grok-prompt-transport=prompt-file` may be set explicitly but is normally unnecessary. Raw `prompt-json`, raw `json-schema`, and `grok-prompt-transport=prompt-json` are rejected and are not user-facing native Grok passthroughs. The v1.5 report path is fake-covered for text-only worker reports, but remains opt-in.

For Grok, accepted caller controls are limited to model, effort, supported Grok sandbox values, and the AgentMUX-owned v1.5 report schema option. Explicit `--reasoning`, `--permission-mode`, `--add-dir`, `--max-turns`, `--full`, `--no-full`, stdin `full_access`, raw native `prompt-json`, raw native `json-schema`, native `best-of-n`, and media/search/tool/plugin/debug/export controls are rejected before spawn.

## `--stdin` Mode

When `--stdin` is enabled, the CLI uses a reduced flag set:

| Flag | Short | Notes |
| --- | --- | --- |
| `--stdin` | | Required to enter stdin mode; implies `--yes` unless `--yes`/`-y` is explicitly set |
| `--yes` | `-y` | Skip confirmation |
| `--verbose` | `-v` | Verbose stderr |
| `--stream` | | Stream structured events |
| `--async` | | Async ack-first execution |

`--stdin` mode does not register the normal dispatch flag set. The dispatch payload itself carries the execution fields. Because stdin JSON is the canonical machine invocation, `--stdin` skips the interactive preview confirmation by default.

### Core JSON Fields

These keys map to `types.DispatchSpec`:

- `dispatch_id`
- `engine`
- `model`
- `effort`
- `prompt`
- `system_prompt`
- `cwd`
- `artifact_dir`
- `context_file`
- `timeout_sec`
- `grace_sec`
- `max_depth`
- `depth`
- `full_access`
- `engine_opts`

### Additional JSON Keys Consumed by `main.go`

- `profile`
- `coordinator`
- `skills`
- `skip_skills`
- `recover`

Defaults when omitted:

- `dispatch_id`: generated ULID
- `cwd`: current working directory
- `artifact_dir`: `dispatch.DefaultArtifactDir(dispatch_id) + "/"`
- `full_access`: `true`
- `grace_sec`: `timeout_sec / 2`

`prompt` is required. `coordinator` is accepted as an alias for `profile`; conflicting values are rejected.

## Examples

**Profile-based dispatch:**

```bash
agent-mux -P=lifter -C /repo "Add retry logic to client.ts"
```

**Override profile defaults:**

```bash
agent-mux -P=lifter -m gpt-6-luna -t 300 -C /repo "Quick fix for off-by-one in parser.go"
```

**Async with profile:**

```bash
agent-mux -P=architect --async -C /repo "Design the cache invalidation strategy"
```

**Stdin dispatch with profile:**

```bash
printf '{"profile":"scout","prompt":"Find all TODO comments","cwd":"/repo"}' \
  | agent-mux --stdin
```

**Minimal dispatch without a profile:**

```bash
agent-mux -E codex -C /repo "List all exported functions in internal/config/"
```

**Checking model-dependent Codex efforts**

```bash
agent-mux config engines --json
agent-mux preview -E codex -m gpt-6.3-astra -e ultra --codex-leaf -C . "Review the change"
agent-mux preview -E codex -m gpt-6.3-astra -e persistent -t 3600 -C . "Finish the migration and verify it"
```

`max`, `ultra` and `persistent` require an explicit model and a live or bundled catalog listing the effort. A hidden profile pin fails with `model_not_found`. Preview a replacement with `-P <profile> -m <model> -e <effort>`.

For `--stdin` requests put `"codex-leaf": true` inside `engine_opts`. A successful preview includes `dispatch_spec.codex_leaf` when enabled. See [native collaboration](./engines.md#native-collaboration) for scope.

## `preview`

```bash
agent-mux preview [dispatch flags] <prompt>
```

`preview` resolves the dispatch without executing it and emits:

- `dispatch_spec`
- `result_metadata`
- `prompt`
- `control`
- `prompt_preamble`
- `warnings`
- `confirmation_required`

`result_metadata` currently contains `profile` and `skills`.

## `config`

```bash
agent-mux config [--cwd <dir>]
agent-mux config engines [--json] [--refresh-models] [--engine agy|grok]
agent-mux config prompts [--json]
agent-mux config skills [--cwd <dir>] [--json]
```

Implemented subcommands are exactly:

- `config`
- `config engines`
- `config prompts`
- `config skills`

`config engines` reports one entry per engine, including model source/status and conservative capability flags. The Codex row additionally reports CLI path/version, catalog scope/fetch time/degradation, and `model_capabilities` reasoning matrices while retaining the flat `models` list.

`config engines --refresh-models --engine agy` refreshes the agy model cache. `--engine grok` refreshes the Grok model cache. Codex discovery is automatic and process-cached: live catalog, bundled catalog, then conservative legacy fallback.

`config prompts` reports one entry per prompt file in `~/.agent-mux/prompts/`, including engine, model, effort, timeout, and description from frontmatter.

## `onboard`

```bash
agent-mux onboard [--dry-run]
```

`onboard` emits a non-mutating JSON onboarding guide for newly installed binaries. It points agents at the current skill/reference URLs, lists safe first-launch inspection commands, and states the approval boundaries. It does not write profiles or skills, dispatch workers, call engine CLIs, install engine CLIs, or modify auth. `--dry-run` makes that no-side-effect contract explicit and is the recommended first command after installation.

## `--version`

```bash
agent-mux --version
```

Version output is JSON with the top-level `version` string plus `provenance`: the running binary path, Go version, module information from `debug.ReadBuildInfo`, raw build settings when available, and VCS revision/time/modified fields when the binary was built with that metadata.

## Mode Detection

| Invocation | Behavior |
| --- | --- |
| `agent-mux` | top-level help |
| `agent-mux help` | top-level help |
| `agent-mux [flags] <prompt>` | dispatch |
| `agent-mux dispatch [flags] <prompt>` | dispatch |
| `agent-mux preview [flags] <prompt>` | preview |
| `agent-mux list ...` | lifecycle list |
| `agent-mux status <id>` | lifecycle status |
| `agent-mux result <id>` | lifecycle result |
| `agent-mux inspect <id>` | lifecycle inspect |
| `agent-mux wait <id>` | lifecycle wait |
| `agent-mux steer <id> <action> ...` | steering |
| `agent-mux config ...` | config introspection |
| `agent-mux onboard [--dry-run]` | non-mutating first-launch guide |
| `agent-mux --signal <id> "<message>"` | inbox signal path for resume-capable engines |
| `agent-mux --stdin < spec.json` | stdin dispatch |
| `agent-mux --version` | version and provenance JSON |
| `agent-mux -- help` | literal prompt `help` |

## Exit Codes

| Code | Meaning |
| --- | --- |
| `0` | Success |
| `1` | Runtime, config, lifecycle, signal, or recovery failure |
| `2` | Usage error |
| `130` | Cancelled at the interactive confirmation prompt |

## Cross-References

- [dispatch.md](./dispatch.md) for `DispatchSpec` and `DispatchResult`
- [async.md](./async.md) for `--async` semantics
- [lifecycle.md](./lifecycle.md) for lifecycle behavior
- [recovery.md](./recovery.md) for persistence and recovery
- [config.md](./config.md) for profile discovery and frontmatter schema


### Verifying a Codex preview

A successful `preview` has `kind: "preview"`, an effective `dispatch_spec.sandbox` and a Boolean `dispatch_spec.full_access`. Read-only previews report `read-only` and `false`. Check both fields. The separate `codex_leaf` flag controls native collaboration tools. A failed preflight can carry a dispatch ID with `status: "failed"`. Neither response proves a worker was started.
