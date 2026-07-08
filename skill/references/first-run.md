# First-Run Reference

Use this when agent-mux is new on a machine, in a checkout, or in an
agent's working environment. The goal is not just to put a binary on `PATH`.
The goal is to teach the installing agent where worker identity, skills,
dispatch evidence, and engine readiness live before it launches anything.

## What Agent-Mux Is

agent-mux is a local dispatch layer for coding-agent CLIs. It normalizes a
request into one dispatch contract, resolves a profile and optional skills,
launches one selected engine, and writes durable evidence for the caller to
inspect.

```text
caller prompt
  -> profile/frontmatter/default resolution
  -> optional skill references
  -> engine CLI invocation
  -> durable dispatch record plus runtime artifacts
```

agent-mux is not a model provider, not a package manager for engines, not a
profile installer, and not a silent home-directory migrator. Codex, Claude,
Gemini, and agy must be installed and authenticated separately.

## Agent-First Philosophy

Package installation should only put the `agent-mux` binary on `PATH`.
Onboarding is a separate inspection step for agents. It tells the agent what
skill/reference material to load, which local profiles and skills are present,
which engine/model allowlists are active, and what must be previewed before a
real dispatch.

No package install or first-run command should automatically write profiles,
write skills, install engine CLIs, authenticate engine CLIs, relocate existing
config, or dispatch workers. Those are explicit approval boundaries.

## Onboarding Command

After any binary/package install, start with the non-mutating contract:

```bash
agent-mux onboard --dry-run
```

This emits JSON. It does not write profile files, write skill files, dispatch
workers, call engine CLIs, install engine CLIs, or modify auth. It points the
installing agent at the latest agent-mux skill and references and gives the
minimum safe inspection commands.

`agent-mux onboard` is also agent-facing, but `--dry-run` is the preferred
first command because it makes the no-side-effect boundary explicit.

## Local State Map

By convention, agent-mux uses `~/.agent-mux/` for global user state:

```text
~/.agent-mux/
  prompts/       profile prompt files, one <name>.md per worker identity
  skills/        optional global agent-mux skill roots
  dispatches/    durable dispatch records
  cache/         optional caches such as agy model discovery
```

There is no required TOML config file for the binary to initialize. If
`~/.agent-mux/config.toml` exists in a local coordinator setup, treat it as a
coordinator-layer artifact unless current code/docs say otherwise; the binary
profile path is `~/.agent-mux/prompts/`.

Do not silently normalize, move, overwrite, or backfill existing user config.
If profile or skill material needs to be installed, make that an explicit
operation and say exactly which path will be written.

## Profile Discovery

Profiles are worker identities. A profile is a markdown file with optional
YAML frontmatter:

```text
~/.agent-mux/prompts/<profile>.md
```

Discovery is intentionally simple:

```bash
agent-mux config prompts
```

Profile search order is a single global directory:

```text
~/.agent-mux/prompts/<name>.md
```

There is no cwd-local profile directory and no profile TOML merge chain in the
current binary. `-P=scout` only works if `~/.agent-mux/prompts/scout.md`
exists.

An empty profile roster is valid first-launch state. `agent-mux config
prompts` may print `No prompt files found.` and exit successfully. That means
profile-based dispatch is incomplete until prompt files are intentionally
added, but explicit dispatch or preview with `--engine` can still resolve.

## Skill Discovery

Skills are optional runbook references that profiles or dispatch requests can
name. First inspect what this machine can see:

```bash
agent-mux config skills --json
```

Skill resolution uses this first-readable-wins order:

```text
1. each AGENT_MUX_SKILL_PATH entry, as <entry>/<name>/SKILL.md
2. <cwd>/.agent-mux/skills/<name>/SKILL.md
3. <cwd>/.claude/skills/<name>/SKILL.md
4. ~/.agent-mux/skills/<name>/SKILL.md
5. ~/.claude/skills/<name>/SKILL.md
```

`AGENT_MUX_SKILL_PATH` is colon-separated. It is prepended ahead of cwd and
home conventions.

An empty skill roster is also valid first-launch state. `config skills
--json` may return `[]`. That means `--skill <name>` or profile-frontmatter
skills will fail until matching `SKILL.md` files are intentionally installed,
but dispatches that do not request skills can still run.

agent-mux does not inline full skill bodies automatically. It prepends a
compact "Available skills" reference block naming each resolved skill and its
`SKILL.md` path. The worker must read the referenced `SKILL.md` when the skill
instructions are needed.

## Engine Readiness

Inspect the active engine capability and model allowlist:

```bash
agent-mux config engines --json
```

This command reports the engines agent-mux knows how to adapt, their model
allowlists, and capability metadata. It is not proof that the underlying engine
CLI is installed or authenticated.

Before real dispatch, verify the selected engine outside agent-mux:

| Engine | CLI/auth boundary |
| --- | --- |
| `codex` | Local `codex` CLI must be installed. Auth is owned by Codex (`codex auth` or `OPENAI_API_KEY`). |
| `claude` | Local `claude` CLI must be installed. Auth is owned by Claude Code/OAuth or `ANTHROPIC_API_KEY`. |
| `gemini` | Local Gemini CLI must be installed. Auth is owned by Gemini/gcloud application-default credentials or `GEMINI_API_KEY`. |
| `agy` | Local `agy` CLI and its local configuration own provider/auth readiness. |

Do not install or authenticate any engine CLI automatically from an agent-mux
package install or onboarding pass. That is a separate user-approved action.

## Preview Before Dispatch

Before the first real launch, resolve a dispatch without executing it:

```bash
agent-mux preview --engine codex --cwd /repo "List what you would inspect before dispatching."
```

Use the real repository path instead of `/repo`. Preview resolves the dispatch
spec, selected engine/model/defaults, artifact directory, prompt preamble, and
confirmation state without starting the worker. If a profile exists and you
intend to use it, preview that too:

```bash
agent-mux preview -P=scout --cwd /repo "List what you would inspect before dispatching."
```

Only run a real dispatch after the local profile/skill state is understood,
the selected engine CLI/auth path is ready, and the preview matches the
intended scope.

## Dispatch Evidence

Every real dispatch has two storage surfaces.

Durable records live under the user home:

```text
~/.agent-mux/dispatches/<dispatch_id>/meta.json
~/.agent-mux/dispatches/<dispatch_id>/result.json
```

Runtime artifacts live under a private per-user runtime directory:

```text
$XDG_RUNTIME_DIR/agent-mux/<dispatch_id>/
```

If `XDG_RUNTIME_DIR` is unset or unusable, agent-mux falls back to:

```text
/tmp/agent-mux-$UID/<dispatch_id>/
```

Runtime artifact directories hold live/status material such as `status.json`,
`events.jsonl`, `host.pid`, `control.json`, `inbox.md`, `_dispatch_ref.json`,
and worker-created artifacts. Treat `~/.agent-mux/dispatches/<id>/` as the
durable lifecycle source of truth and the runtime directory as live working
evidence that may be temporary.

## Minimal First-Launch Sequence

```bash
agent-mux onboard --dry-run
agent-mux config prompts
agent-mux config skills --json
agent-mux config engines --json
agent-mux preview --engine codex --cwd /repo "List what you would inspect before dispatching."
```

Interpretation:

1. If profiles are empty, profile dispatch is not ready; add prompt files only
   by explicit action.
2. If skills are empty, skill injection is not ready; install skill roots only
   by explicit action.
3. If engine CLI/auth is missing, fix that in the engine's own setup flow, not
   by mutating agent-mux state.
4. If preview is wrong, fix flags/profile/model/cwd before dispatch.
5. If preview is right and the user has authorized execution, then run the real
   dispatch.

## Source Install

For a source checkout, keep installation mechanical and inspectable:

```bash
git clone https://github.com/buildoak/agent-mux.git
cd agent-mux
go build -o agent-mux ./cmd/agent-mux
./agent-mux --version
./agent-mux onboard --dry-run
```

`--version` emits JSON with the human version string and a `provenance` object
for the installed binary: resolved executable path, Go version, module/build
settings when Go build info is present, and VCS revision/time/modified fields
when the binary was built with that metadata.

Do not claim Homebrew, package-manager, or managed profile-install behavior
until that release path exists and has been verified.

For command flags and resolution details, continue with
[CLI flags](./cli-flags.md) and
[configuration and profiles](./config-and-profiles.md).
