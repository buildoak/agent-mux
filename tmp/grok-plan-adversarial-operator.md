# Grok Integration Adversarial Operator Review

## Done

- Reviewed the active Grok experiment docs:
  - `/Users/otonashi/thinking/pratchett-os/centerpiece/experiments/active/grok-agent-mux-integration.md`
  - `/Users/otonashi/thinking/pratchett-os/centerpiece/experiments/active/grok-gaal-integration.md`
  - prior Grok Build workbench reports from 2026-05-19 and 2026-06-17.
- Reviewed current `agent-mux` repo docs, skill, contracts, source contracts, and `agy` precedent:
  - `README.md`, `docs/engines.md`, `docs/config.md`, `docs/dispatch.md`, `docs/async.md`, `docs/steering.md`, `docs/lifecycle.md`, `docs/ax-eval.md`
  - `skill/SKILL.md`, `skill/references/output-contract.md`, `skill/references/cli-flags.md`, `skill/references/config-and-profiles.md`
  - `internal/types/types.go`, `internal/config/config.go`, `internal/engine/adapter/agy.go`, `cmd/agent-mux/preflight.go`, `internal/dispatch/dispatch.go`.
- Reviewed Gaal skill and Grok/Gaal experiment constraints:
  - Gaal is evidence-first, source-backed, and deliberately avoids live-process heuristics.
  - Grok Gaal support is not yet proven; local reconnaissance points to `~/.grok/grok.db`, `~/.grok/sessions`, `~/.grok/logs/unified.jsonl`, exports, and traces as candidate sources.
- Checked current public xAI docs/news as of 2026-07-03:
  - Headless mode: https://docs.x.ai/build/cli/headless-scripting
  - Getting started: https://docs.x.ai/build/overview
  - Modes and permissions: https://docs.x.ai/build/modes-and-commands
  - Settings/config scopes: https://docs.x.ai/build/settings
  - Skills/plugins/marketplaces: https://docs.x.ai/build/features/skills-plugins-marketplaces
  - Release notes: https://docs.x.ai/developers/release-notes
  - Grok Build 0.1 API model: https://x.ai/news/grok-build-0-1
- Repository state note: this checkout is on `feature/grok-build-engine`, but `HEAD` is the public `v1.0.0`/`main` commit and no Grok-specific implementation files exist in the checkout yet. The production plan currently lives in Pratchett-OS experiment docs, not in this repo tree.

## Top Operator/UX Risks

- A "working" Grok dispatch may import too much ambient Grok state. Public docs say Grok reads user config, project config, skills, plugins, hooks, MCP servers, Claude Code surfaces, and `AGENTS.md` family files. If agent-mux simply runs `grok` in the user environment, operators may unknowingly inherit `~/.grok/config.toml`, project `.grok/config.toml`, trusted hooks, plugins, MCPs, marketplace installs, and permission defaults.
- Headless automation can hang or silently require UI behavior if permission prompts are not handled. Official docs say default permission behavior is `ask`, while `always-approve` skips prompts. A production adapter must make the non-interactive behavior explicit; it cannot rely on the TUI default.
- `--always-approve`, broad sandbox modes, native Grok subagents, plugins, MCPs, memory, `--best-of-n`, and web/X search are separate blast-radius levers. Treating them as normal model selection makes the engine deceptively smooth and dangerous.
- Auto-update is a production trap. Official headless docs now tell scripted users to pass `--no-auto-update` or disable auto-update in config. Without this, the same installed `grok` command can change behavior between tests and production dispatches.
- The operator may confuse three different products:
  - Grok Build CLI model alias such as `grok-build`;
  - API model slug `grok-build-0.1`;
  - current default Composer model such as `grok-composer-2.5-fast` from local `grok models`.
  Those are not interchangeable in profile docs, allowlists, cost notes, or error hints.
- A Grok adapter can appear good if it returns text, while still being bad for operators because `activity`, `tokens`, `cost_usd`, `session_id`, and Gaal traceability are empty, stale, or misleading.
- If the adapter sets `SupportsResume=true` before proving headless `--resume` and stable `sessionId` behavior, `steer nudge`, `steer redirect`, and `--signal` will look supported but fail at the worst time.
- If `config engines --json` advertises optimistic capabilities, supervising agents will make bad routing decisions. This surface must be conservative: false until proven and fixture-backed.

## Engine/Model/Profile Semantics Risks

- Engine naming: `grok` should be a real engine only if its runtime contract is documented. Do not hide it behind `agy`, `codex`, or a generic shell profile.
- Binary identity: the adapter must call the official Grok Build binary, not an older community `grok` or arbitrary PATH collision. First-run docs should require `command -v grok`, `which -a grok agent`, and `grok --version` evidence.
- Prompt transport: the experiment plan correctly prefers `--prompt-file`. Passing large prompts as shell argv will create quoting bugs, process-list leakage, and length failures.
- Output mode: `streaming-json` should be preferred only after the event schema is captured and tested. If only final `json` is stable, the capability matrix should not claim structured event streaming. If plain stdout is used, copy the `agy` honesty: no structured activity/tokens/cost.
- Model allowlist: `grok models` was observed as human-output only. A static first pass is acceptable, but the docs must say whether `config engines --json` is static, cached, or live-refreshed. Do not silently call a provider command during normal config reads.
- Default profile: a Grok profile should not become the default `lifter`/write worker until permission, cost, trace, and resume behavior are proven. Start with an explicit `grok-scout` or `grok-probe` style profile.
- Effort semantics: agent-mux has `effort`, but Grok CLI/API may not expose an equivalent stable knob. If ignored, warn like Gemini. Do not let `-e high` imply higher Grok reasoning depth unless the adapter proves and documents the mapping.
- Cost/economics: API docs list `grok-build-0.1` at $1/M input and $2/M output with a 256k context, but CLI subscription use has different quota/economics. `metadata.cost_usd: 0` must mean "not measured", not "free".
- Actual model reporting: if the CLI defaults to Composer while the profile says `grok-build`, result metadata must not lie. The adapter needs either exact model echo from output/config inspection or a clear "requested model" vs "actual model unknown" posture.
- Search/tool semantics: if native X search or web search varies by model (`grok-build` vs Composer), profiles must state it. Do not imply that selecting the `grok` engine always grants X search or backend search.

## Permission Defaults Review

- Safe default should be fail-closed for production integration:
  - pass `--no-auto-update`;
  - avoid `--always-approve`;
  - avoid `--best-of-n`;
  - disable native subagents initially if the CLI supports a stable `--no-subagents`;
  - avoid plugin/MCP expansion unless explicitly enabled;
  - use explicit `--cwd`;
  - prefer a bounded `GROK_HOME` or at least inspect and record config sources before dispatch.
- The plan must decide whether agent-mux inherits the user's `~/.grok` state or creates an agent-mux-scoped `GROK_HOME`. Inheriting is convenient but imports unknown permissions, plugins, hooks, MCPs, memory, and model defaults. Isolating is safer but may require separate auth and setup.
- Project `.grok/config.toml` is a hazard because official settings docs say project configs can carry MCP, plugins, and permission rules. If agent-mux uses a repo cwd, it may pick up repo-shared Grok behavior outside agent-mux's own profile contract.
- `permission-mode` cannot reuse Gemini values blindly. Gemini validates `default|auto_edit|yolo|plan`; Grok public docs name `ask` and `always-approve`, while local help reportedly exposes `--permission-mode` and `--sandbox`. The adapter must validate Grok's actual accepted values and reject unknown or cross-engine values before launch.
- Headless `ask` may be unusable for write tasks. The UX must say which profiles are read/plan-only and which profiles can approve writes. Operators should never learn this by a 15-minute timeout.
- `grok trace` is an external-action risk unless `--local` is used. Any production doc or Gaal bridge must treat trace commands without `--local` as requiring explicit approval.

## Documentation/Skill Gaps

- The current repo docs and skill list valid engines as `agy`, `claude`, `codex`, and `gemini`. A Grok release must update every operator-facing list, including:
  - README engine table and auth section;
  - `docs/engines.md`;
  - `docs/config.md`;
  - `docs/cli-reference.md`;
  - `docs/dispatch.md`;
  - `docs/steering.md`;
  - `docs/ax-eval.md`;
  - `skill/SKILL.md`;
  - `skill/references/cli-flags.md`;
  - `skill/references/config-and-profiles.md`;
  - `skill/references/output-contract.md`;
  - `skill/references/first-run.md`;
  - AX rubrics and checklists that enumerate valid engines.
- Add a dedicated `docs/grok.md`, mirroring `docs/agy.md`, with:
  - binary identity and install expectations;
  - current tested `grok --version`;
  - headless invocation shape;
  - prompt-file behavior;
  - output mode choice and caveats;
  - model names vs API slugs;
  - permission/sandbox mapping;
  - config inheritance and `GROK_HOME` decision;
  - resume/steering semantics;
  - trace/export privacy rules;
  - live test opt-in variables.
- Skill docs must teach operators not to use Grok for sensitive repos or broad Pratchett access until the live gate passes.
- `config engines --json` docs must include a Grok capability note that distinguishes:
  - event stream exposed through agent-mux;
  - underlying CLI supports headless JSON;
  - activity tracking is proven or not;
  - token/cost telemetry is proven or not;
  - resume is proven or not;
  - multimodal/image generation/tooling is not implied.
- First-run docs must cover stale binary traps:
  - package/source `agent-mux` version;
  - installed `agent-mux` vs repo-local build;
  - official `grok` vs community binary;
  - `grok --version` and `agent-mux config engines --json` as release gates.
- Gaal docs must explicitly say that `metadata.session_id` from agent-mux is not automatically a `gaal inspect` target until Gaal supports Grok or a sidecar bridge.

## Error Message Requirements

- `engine_not_found`: valid-engine list and examples must include `grok` after release. Stale examples using `agent-mux -e codex` are already a minor trap; adding Grok should fix `-e` vs `-E` examples, not copy the old mistake.
- `binary_not_found`: must mention official Grok Build binary resolution and common collision:
  - expected command: `grok`;
  - inspect with `which -a grok agent`;
  - verify `grok --version`;
  - install/auth is owned by Grok, not agent-mux.
- Auth/subscription failure: needs a distinct, actionable class if observable. Message should distinguish missing binary, not logged in, expired subscription, missing `XAI_API_KEY`, and provider/quota/rate limit.
- Auto-update failure or unexpected update: if `--no-auto-update` is required for scripts, failure without it should say so. The adapter should not let background update output corrupt JSON parsing.
- `model_not_found`: must list valid Grok CLI model names and warn when the user supplied the API slug `grok-build-0.1` to the CLI engine if the CLI expects `grok-build`.
- Permission prompt/hang: if Grok waits for approval in headless mode, classify it separately from generic timeout where possible. Hint should say to use a plan/read-only profile or explicitly choose the approved write mode, not "retry".
- Unsupported options: reject cross-engine options before launch. Examples:
  - Gemini approval values passed to Grok;
  - Codex sandbox values passed to Grok;
  - `--always-approve` requested through an unclear alias;
  - native subagent/plugin/MCP enabling without an explicit flag.
- Output parse error: include output format, `grok --version`, and artifact path. Do not dump raw Grok trace/config/auth content into public result JSON.
- Resume errors:
  - `resume_session_missing` if no stable session ID was emitted;
  - `resume_unsupported` if headless resume is not proven;
  - `resume_start_failed` with sanitized Grok stderr tail only.
- Gaal trace errors: if no Gaal Grok parser exists, the message must say "Gaal trace unavailable for Grok engine" rather than implying trace confidence from agent-mux dispatch metadata.

## Release/Versioning Risks

- Current checkout risk: the branch name says Grok, but the repo tree has no Grok implementation and `HEAD` is still `v1.0.0`/`main`. Any release claim must be tied to actual code diff, not branch name.
- Installed binary risk: previous `agy` work found source support but installed behavior from a stale binary. Grok release must verify the installed `agent-mux` binary with `agent-mux --version` and `agent-mux config engines --json`, not only `go test` or repo-local `./agent-mux`.
- Grok CLI churn risk: local experiment docs record `grok 0.2.82 (6d0b07d2de0f)`, while official docs are updated frequently. Release notes already changed Build surfaces in May/June 2026 and headless docs now mention `--no-auto-update`. Version must be recorded per dispatch or at least in `meta.json`/diagnostics.
- Auto-update risk: unless disabled, Grok may update itself during scripted use. That can invalidate fake-binary tests and live smoke assumptions.
- Docs/source skew risk: public xAI docs expose capabilities not necessarily available in the installed CLI. The adapter must prefer local `grok --help`/live smoke for exact flags, while docs define expected product direction.
- API/CLI split risk: `grok-build-0.1` API availability does not prove Grok Build CLI entitlement, session storage, permission model, or headless trace behavior.
- Gaal privacy risk: `~/.grok/auth.json`, config, traces, and logs can contain token-bearing or private data. Parser/test fixtures must explicitly exclude or redact auth/config material.
- Capability matrix risk: once `grok` appears in `config engines --json`, supervising agents will route to it. Do not ship `grok` there until the operator-facing docs and AX tests are updated in the same release.

## Required Operator-Facing Decisions

- Adapter mode: first-class headless CLI adapter via `grok -p`/`--single`, or ACP via `grok agent stdio`. Headless is smaller; ACP may be cleaner later but is a different protocol.
- Output contract: parse `streaming-json`, final `json`, or plain stdout. This decision controls `event_stream`, `activity_tracking`, `token_usage`, `session_id`, and error classification.
- Runtime home/config: inherit normal `~/.grok` or run with an agent-mux-scoped `GROK_HOME`. This is the biggest operator safety decision.
- Permission default: read/plan-only first, or explicit write mode. Decide how `--permission-mode`, `--sandbox`, and `--always-approve` are exposed, validated, and documented.
- Native extensions: enable or disable Grok plugins, marketplace plugins, hooks, MCP servers, skills, memory, and subagents by default.
- Default model/profile: choose `grok-build` vs Composer for CLI profiles, and document why. Do not mix this with API slug `grok-build-0.1`.
- Model refresh: static allowlist, parsed `grok models`, or explicit refresh cache. Normal `config engines` should not call a provider command unless that is an intentional product decision.
- Economics: decide how operators see subscription/quota/API cost. If cost cannot be measured, say so in capability output.
- Trace contract: decide whether first release claims no Gaal support, dispatch-only linkage, streaming-json sidecar linkage, or native Gaal parser support. Do not conflate these.
- Live gate budget: decide which live tests are required before release and what env vars explicitly opt into real Grok calls, cost, and quota consumption.

## Red-Team Acceptance Checklist

- [ ] `agent-mux config engines --json` includes `grok` only after docs, tests, errors, and skill surfaces are updated.
- [ ] `config engines --json` marks Grok capabilities conservatively: `activity_tracking`, `token_usage`, `cost_usage`, `supports_resume`, and `event_stream` are true only when proven by tests and real output.
- [ ] `agent-mux --version`, `agent-mux config engines --json`, `command -v grok`, `which -a grok agent`, and `grok --version` are captured in release evidence.
- [ ] Grok invocation passes `--no-auto-update` for headless/ACP automation or documents why not.
- [ ] Prompt transport uses `--prompt-file` or equivalent, not fragile shell-quoted prompt text.
- [ ] Unsupported Grok options are rejected in preflight before artifact creation or process launch.
- [ ] Cross-engine permission values are rejected with clear hints.
- [ ] Default Grok profile does not auto-approve writes, spawn native subagents, enable broad plugins/MCPs, or use `--best-of-n` unless explicitly requested.
- [ ] The adapter either isolates `GROK_HOME` or records/inspects inherited config sources so operators know what Grok state was loaded.
- [ ] Fake-binary tests cover success, empty output, malformed JSON, auth/subscription failure, model rejection, permission rejection, missing binary, resume missing, and resume success if supported.
- [ ] Opt-in live tests prove sync dispatch, async dispatch, model selection, output parsing, session ID capture, resume/steer behavior, and sanitized failure handling.
- [ ] Result metadata distinguishes requested model from actual model when actual model is unknown or resolved late.
- [ ] `metadata.cost_usd` is not allowed to imply zero cost when Grok usage is unmeasured.
- [ ] `metadata.session_id` is present only when a stable Grok session ID is actually captured.
- [ ] `agent-mux steer nudge|redirect` fails clearly before session ID availability instead of pretending delivery.
- [ ] `agent-mux result`, `status`, `inspect`, `list --json`, and durable `meta.json`/`result.json` all surface Grok engine/model/session consistently.
- [ ] Gaal docs say exactly what works: no support, dispatch-only linkage, sidecar linkage, or native parser. No optimistic "gaal inspect" examples before support lands.
- [ ] Grok traces/exports use `--local` where relevant and never copy auth/config/token-bearing material into public result JSON.
- [ ] README, docs, skill, first-run, output-contract, AX docs, and error examples all include Grok consistently.
- [ ] Installed binary behavior is tested after build/install, not only source tests.
