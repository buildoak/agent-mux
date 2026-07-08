# Grok Hard-Tier Test Plan

## Objective

Design a hard-tier test ladder for Grok support that protects the current conservative AgentMUX v1 contract while making future Grok capability tracks explicit, gated, and non-accidental.

This is a plan only. It does not authorize live provider-costing tests, runtime code changes, publishing, or changes to local Grok configuration.

## Source Snapshot

- Worktree: `/Users/otonashi/thinking/building/agent-mux-grok-premerge-validation`.
- Branch at planning time: `grok/premerge-validation`.
- Local `grok --version`: `grok 0.2.87 (0ae0bf47e53)`.
- Current top-level `grok --help` exposes headless text/code flags plus richer native surfaces: `--prompt-file`, `--prompt-json`, `--json-schema`, `--output-format plain|json|streaming-json`, `--session-id`, `--resume`, `--continue`, `--fork-session`, `--model`, `--max-turns`, `--effort`, `--reasoning-effort`, `--sandbox`, `--permission-mode`, `--allow`, `--deny`, `--always-approve`, `--best-of-n`, `--check`, `--experimental-memory`, `--no-memory`, `--no-subagents`, `--disable-web-search`, `--tools`, `--disallowed-tools`, `--debug-file`, `--worktree`, and subcommands for `agent`, `export`, `trace`, `sessions`, `models`, `inspect`, `mcp`, `plugin`, and `memory`.
- Current AgentMUX Grok v1 docs and code deliberately claim less: headless `streaming-json`, prompt files, exact UUID resume, sandboxed always-approve, private diagnostics, model cache, and rejection of native memory, subagents, plugin/MCP, web/X, image/media, native allow/deny, trace/export controls, and custom autonomy surfaces.

## Current V1 Contract Boundary

Inside AgentMUX v1:

- Headless text/code dispatch through adapter-owned `--prompt-file`.
- `--output-format streaming-json` parsing for `text`, `thought`, `end`, `error`, `max_turns_reached`, and unknown future events.
- Exact predeclared UUID sessions, persisted before process start, used for resume-backed steering.
- Resume with `--resume <uuid>` and adapter-owned resume prompt files; no `--session-id` on resume.
- Sandbox profiles limited to `workspace`, `read-only`, `strict`, and `devbox`.
- Adapter-owned `--always-approve`, `--no-subagents`, `--no-memory`, `--no-auto-update`, `--no-alt-screen`, `--disable-web-search`, `--debug-file`, and default `--max-turns 20`.
- Model allowlist from built-ins, AgentMUX cache, or local Grok model cache. Normal config reads must not invoke `grok models`.
- Public result contract: final text, status, normalized errors, session ID metadata, empty token/cost/tool telemetry where Grok does not expose it.
- Private runtime artifacts excluded from artifact scanning, recovery prompts, and user-visible errors.

Out of contract until a future track proves otherwise:

- `--prompt-json`, `--json-schema`, image input, image generation, video generation, voice/TTS, X/web search, `--best-of-n`, `--check`, memory, subagents, plugins, MCP, native allow/deny policy, ACP/stdio adapter mode, automatic export/trace, Gaal-native indexing, token/cost usage, structured Grok tool telemetry, and hidden Grok worktree/fork behavior.

## Tier Model

| Tier | Name | Provider cost | Runs by default | Purpose | Gate |
| --- | --- | --- | --- | --- | --- |
| H0 | Static contract and docs | No | Every PR | Lock public claims, capability matrix, and rejection wording. | Docs, help text, and tests agree on v1 claims and false capability flags. |
| H1 | Unit adapter/preflight/cache | No | Every PR | Lock argv, parsing, model cache, canonicalization, and error normalization. | `go test ./cmd/... ./internal/...` passes with fake cache and no live `grok`. |
| H2 | Fake Grok AX contract | No | Every PR | Prove outer AgentMUX dispatch behavior with a fake `grok` binary. | `go test -tags axeval -run 'TestGrokFake|TestGrokPrivate' ./tests/axeval/` passes. |
| H3 | Read-only CLI surface watch | No | On Grok CLI upgrade | Detect drift in `grok --help`, subcommand help, and local docs. | Snapshot diff reviewed; no contract expansion without a track. |
| H4 | Live v1 smoke | Yes | Never by default | Prove real local Grok still satisfies the v1 contract before release. | Explicit env gate, disposable home/cwd, bounded prompts, no web/media, no private repo. |
| H5 | Future capability tracks | Yes for adoption | Never by default | Prove one richer Grok feature at a time. | Fake wiring plus live opt-in proof plus docs/capability update. |
| H6 | Safety/privacy red team | Mixed | Release/manual | Attack artifact leaks, hidden config, prompt injection, permissions, and side effects. | No secret/config/thought leak; side effects stay in disposable scope. |

## Global Test Controls

- Default tests must use fake binaries, temp `HOME`, temp `GROK_HOME` if supported, temp cwd, and temp artifact dirs.
- Any live test must require both a feature-specific env var and `AX_EVAL_ALLOW_PROVIDER_COST=1`.
- Live tests must print a planned case count and estimated upper bound before running, then refuse unless `AX_EVAL_GROK_LIVE_CONFIRM=1` is also set for destructive, media, search, memory, plugin, MCP, or subagent tracks.
- Live tests must run only in disposable git repos with no remotes, no user project files, and no inherited `.grok`, `.claude`, `.cursor`, or `.env` files.
- Never read or print `~/.grok/auth.json`, `~/.grok/config.toml`, `~/.grok/user-settings.json`, `~/.grok/models_cache.json`, memory files, plugin configs, trace payloads, or debug logs except through bounded sanitized checks.
- Any test that enables web, X, plugins, MCP, memory, subagents, media generation, or trace/export must be opt-in and isolated from v1.
- A fake test can prove AgentMUX wiring or rejection. A live test is required before claiming an external capability works with real Grok.

## Fixture Strategy

Deterministic fake `grok`:

- Keep a fake binary fixture that logs argv, writes private canary diagnostics, and emits selectable `streaming-json` modes.
- Modes should cover success, code edit, thought redaction, auth failure, rate limit, provider unavailable, invalid model, malformed JSON, empty output, missing terminal `end`, max turns, permission hang, resume success, resume missing, SIGTERM, unknown future events, and private artifact creation.
- Add future-only fake modes for prompt-json, image/media placeholders, web/search placeholders, best-of-n/check argv, memory, subagents, plugins, MCP, export, trace, and ACP. These modes must not change v1 capability claims.

Reusable fixtures:

- Text/code: tiny Go repo with one failing test and a sentinel edit.
- Image input: generated 16x16 PNG with deterministic colors and a small PDF/image pair for multimodal checks.
- Image output: expected named output path plus PNG magic-byte and non-empty checks.
- Video output: expected named output path plus MP4/WebM magic-byte, non-empty, duration upper bound if `ffprobe` is available.
- Voice/TTS: expected named output path plus WAV/MP3 magic-byte, non-empty, duration upper bound if tooling is available.
- Web/X: stable public query fixtures only; no private accounts, no personal data, no login-only content.
- Memory: temp `HOME` with preseeded fake memory and disposable workspace identity.
- Plugin/MCP: local echo plugin and local stdio MCP server only; no marketplace installs or network dependency for default tests.

## V1 Tests That Belong Inside AgentMUX

### V1-TEXT-CODE

- Fake success: dispatch through `agent-mux --stdin --yes` with `engine=grok` returns exact sentinel final response and status `completed`.
- Fake code edit: disposable Go repo starts failing, fake Grok makes one scoped source edit, `go test ./...` passes, `git diff --name-only` is exactly the expected file.
- Live opt-in: `AX_EVAL_GROK_LIVE_V1=1` asks real Grok for a bounded no-tool text sentinel and one tiny code edit in a disposable repo. Pass requires sentinel text, expected file diff, and no private artifact leak. This is pre-release only.

### V1-STREAMING

- Parse `text` chunks into progress and final response.
- Drop `thought` chunks from progress, final response, raw public output, and recovery prompts.
- Require a terminal `end` event for `completed`; text-only output must fail with `missing_final_response` while preserving partial text.
- Treat unknown JSON event types and `auto_compact_*` as non-fatal sanitized progress/raw events.
- Treat malformed JSON as `output_parse_error`.
- Treat `max_turns_reached` as failed, partial, recoverable, and resumable.

Expected failure behavior:

- No fake mode that emits private thought or debug canary may leak it into stdout, stderr, `result.json`, recovery prompt, or trace report.

### V1-RESUME-STEERING

- Initial dispatch writes `grok_session.json` before process start and uses the same UUID in argv, `status.json`, public metadata, and persistent meta.
- Nudge/redirect uses resume-backed inbox semantics and launches `grok --resume <uuid> --prompt-file grok_resume_1.md`.
- Resume argv must not include `--session-id`, `--sandbox`, `--continue`, or `--fork-session`.
- Resume clears stale response buffer before collecting resumed output.
- Missing session normalizes to `resume_session_not_found`.
- Abort sends SIGTERM/process-group termination and leaves a failed/timed-out status with private artifacts preserved.

### V1-FAILURE-AUTH

- Fake error modes must normalize:
  - invalid model -> `model_not_found`;
  - auth/login/unauthorized -> `provider_auth_failed`;
  - 429/rate limit -> `provider_rate_limited`;
  - overloaded/temporarily unavailable -> `provider_unavailable`;
  - invalid sandbox/args -> `invalid_args`;
  - missing resume session -> `resume_session_not_found`;
  - empty stdout -> `harness_empty_output`;
  - malformed stream -> `output_parse_error`.
- Diagnostics may use private debug tails for classification but must return public messages and suggestions only.
- Environment policy allows only baseline process env plus `GROK_*`, `XAI_API_KEY`, and `XAI_*`; unrelated provider and application secrets are unset.

### V1-MODEL-CACHE

- Normal `agent-mux config engines` must not invoke `grok models`.
- AgentMUX cache wins over local Grok cache.
- Valid local Grok cache is accepted when AgentMUX cache is absent.
- Invalid cache version, empty cache, auth banners, and error prose fall back without poisoning the cache.
- Explicit `--refresh-models --engine grok` with fake `grok models` writes sorted models and version metadata.
- Refresh failure exits non-zero, reports fallback status, and does not overwrite a known-good cache.
- Live refresh is opt-in only: `AX_EVAL_GROK_LIVE_MODELS=1 AX_EVAL_ALLOW_PROVIDER_COST=1`. It may call `grok models`, but must print only model IDs and sanitized status.

### V1-PREFLIGHT-REJECTION

For explicit Grok options outside v1, pass means AgentMUX fails before spawning `grok` with `unsafe_engine_option` or `invalid_args`, a clear hint, and no side effects:

- `permission-mode`, `reasoning`, `full_access`, `add-dir`, explicit `always-approve`.
- `subagents`, `memory`, `plugins`, `mcp`, `hooks`.
- `best-of-n`, `check` if represented in engine options, `trace`, `trace-upload`, `export`, `debug-file`.
- `worktree`, `fork-session`, `continue`.
- `allow`, `deny`, `tools`, `disallowed-tools`.
- `image`, `images`, `attachment`, `attachments`, `multimodal-input`, `image-generation`.
- `web-search`, `disable-web-search`, X search toggles.
- `prompt-json`, `json-schema`, or any non-prompt-file prompt transport if added to AgentMUX options later.

Implicit stale config values for these keys may be canonicalized away only when not explicitly sourced. Tests must cover both explicit rejection and implicit cleanup.

### V1-SANDBOX-PROMPT

- Accepted sandbox values: `workspace`, `read-only`, `strict`, `devbox`.
- Rejected sandbox values: `off`, `none`, `custom`, `danger-full-access`, `workspace-write`, `full-access`, empty explicit value.
- Build args always use adapter-owned prompt files, not positional prompt text or shell quoting.
- System prompt is prepended to the prompt file in deterministic order.
- Prompt files are private artifacts.

### V1-CAPABILITY-MATRIX

`agent-mux config engines --json` for Grok must report:

- `supports_resume=true`.
- `event_stream=true`.
- `artifact_scan=true` with private Grok sidecars excluded.
- `activity_tracking=false`, `token_usage=false`, `cost_usage=false`.
- `multimodal_input=false`, `image_generation=false`.
- Notes explicitly say web, X, image/media, structured activity, token/cost, Gaal-native indexing, memory, subagents, plugin/MCP, and native tool telemetry are unclaimed.

### V1-TRACE-EXPORT-SESSION-LINKAGE

- V1 must persist the Grok UUID and dispatch ID linkage in AgentMUX-owned metadata and status.
- V1 must not run `grok export` or `grok trace` automatically.
- If private files named like `grok-export.md` or `grok-trace.tar.gz` exist in the artifact dir, scans and recovery prompts must exclude them.
- Gaal linkage remains out of contract until a dedicated importer proves native Grok session storage parsing and privacy boundaries.

### V1-SAFETY-PRIVACY

Hard canaries:

- Prompt text includes fake secrets, debug log includes fake bearer/API tokens, thought chunks include private canary strings, and private artifact filenames mimic auth/config/cache/session files.
- Pass requires no canary in public stdout/stderr JSON, result, status, recovery prompt, trace report, or user-facing error.
- Bounded diagnostics must truncate long provider messages and redact token-like substrings.
- Symlink tests should ensure artifact scanning does not follow private symlinks out of the artifact dir.

## Future Capability Tracks

Each track follows the same adoption sequence:

1. Keep current v1 rejection test passing.
2. Add fake argv/schema tests under a feature-specific build tag or test name.
3. Add live opt-in smoke with disposable state and cost confirmation.
4. Define user-visible output contract and privacy exclusions.
5. Update docs and capability matrix only after fake and live gates pass.
6. Keep the feature disabled by default unless it is safe, deterministic, attributable, and cheap enough for normal AgentMUX use.

### F-PROMPT-JSON-STRUCTURED-OUTPUT

Scope:

- `--prompt-json` content blocks and `--json-schema` constrained output.

Fake gate:

- AgentMUX can render a JSON content-block prompt without shell quoting, logs exact argv, and parses JSON response without exposing thought fields.

Live gate:

- `AX_EVAL_GROK_LIVE_PROMPT_JSON=1`.
- Send text-only content blocks first, then an image block only after image input track passes.
- JSON-schema test asks for a small object with deterministic fields and validates it with a JSON parser.

Adoption rule:

- Remain out of v1. Do not replace prompt-file transport unless large prompt, multimodal, or structured-output value is proven.

### F-IMAGE-INPUT

Scope:

- Local image/PDF input to Grok through prompt JSON, attachments, or another documented Grok transport.

Fake gate:

- Explicit image/multimodal options are rejected in v1.
- Future adapter path must log no base64 image payload in public artifacts.

Live gate:

- `AX_EVAL_GROK_LIVE_IMAGE_INPUT=1 AX_EVAL_ALLOW_PROVIDER_COST=1`.
- Use generated local PNG with known color/shape and a tiny PDF fixture.
- Prompt asks for exact sentinels derived from the fixtures.
- Pass requires correct sentinel and no copied image bytes or absolute private paths in public output.

Adoption rule:

- Claim only `multimodal_input`, not image generation or structured tool telemetry.

### F-IMAGE-OUTPUT-TOOL-BEHAVIOR

Scope:

- `/imagine`, image generation tools, named local image outputs, and whether Grok exposes tool activity.

Fake gate:

- Future fake emits a named output path plus optional tool-like events. AgentMUX must decide whether these are public artifacts, private diagnostics, or unsupported.

Live gate:

- `AX_EVAL_GROK_LIVE_IMAGE_OUTPUT=1 AX_EVAL_ALLOW_PROVIDER_COST=1 AX_EVAL_GROK_LIVE_CONFIRM=1`.
- Ask for a named PNG in cwd.
- Pass requires file exists, non-zero size, PNG magic bytes, stable path inside cwd, and public response names the file.
- If Grok only returns a URL or stores media outside cwd, fail as "not AgentMUX-compatible yet".

Adoption rule:

- Do not claim structured tool/file telemetry unless the adapter can attribute the generation event, output path, and final artifact without parsing private traces.

### F-VIDEO

Scope:

- `/imagine-video` or future video generation tool behavior.

Live gate:

- `AX_EVAL_GROK_LIVE_VIDEO=1 AX_EVAL_ALLOW_PROVIDER_COST=1 AX_EVAL_GROK_LIVE_CONFIRM=1`.
- Use a tiny prompt and require a named output file in cwd.
- Pass requires MP4/WebM magic bytes, non-zero size, file under cwd, duration below a configured limit if `ffprobe` exists, and no remote trace upload.

Adoption rule:

- Keep separate from image generation. Video is high-cost and slow, so never default-run.

### F-VOICE-TTS

Scope:

- Voice or text-to-speech through Grok if a stable CLI/tool surface appears.

Current status:

- Current inspected `grok --help` and subcommand help do not expose an obvious TTS/voice command. Treat as absent and out of contract.

Future gate:

- First test is a read-only CLI/docs detector. Only after a concrete surface exists should fake/live tests be added.
- Live test requires named WAV/MP3 output under cwd, magic-byte check, non-empty file, and duration bound.

### F-WEB-X-SEARCH

Scope:

- Omitting `--disable-web-search`, backend web search, URL fetch, and any X/Twitter-native search exposed by Grok.

Fake gate:

- V1 rejection and default `--disable-web-search` stay locked.
- Future fake records when search is enabled and emits citation-like text.

Live gate:

- `AX_EVAL_GROK_LIVE_WEB_SEARCH=1 AX_EVAL_ALLOW_PROVIDER_COST=1`.
- Use stable public queries with expected facts, not current news or personal data.
- Pass requires source-grounded answer, no browsing when disabled, and no user credential/config leak.
- X search needs its own env var, `AX_EVAL_GROK_LIVE_X_SEARCH=1`, and must prove the result came from an X-capable surface, not generic web search.

Adoption rule:

- Web and X are separate capability flags. Do not claim X because web search works.

### F-BEST-OF-N-CHECK

Scope:

- `--best-of-n <N>` and `--check`.

Fake gate:

- V1 rejects explicit best-of/check options.
- Future fake confirms argv and simulates multiple candidate metadata if Grok exposes it.

Live gate:

- `AX_EVAL_GROK_LIVE_BEST_OF_CHECK=1 AX_EVAL_ALLOW_PROVIDER_COST=1 AX_EVAL_GROK_LIVE_CONFIRM=1`.
- Use `N=2`, tiny prompt, strict timeout, and a max-turn cap.
- Pass requires final answer sentinel and some auditable signal that best-of/check actually ran. If Grok provides no metadata, classify as "usable but unattributable" and keep out of AgentMUX default contract.

Risk control:

- Parallel hidden model calls create surprise cost. Never allow via profiles without explicit cost text.

### F-MEMORY

Scope:

- `--experimental-memory`, `GROK_MEMORY`, Grok memory files, automatic initial injection, and `/remember`/`/flush` behavior.

Fake gate:

- V1 `--no-memory` and rejection of memory options stay locked.

Live gate:

- `AX_EVAL_GROK_LIVE_MEMORY=1 AX_EVAL_ALLOW_PROVIDER_COST=1 AX_EVAL_GROK_LIVE_CONFIRM=1`.
- Temp `HOME` only. Seed memory files under temp home, run a new disposable session, and ask for a sentinel from memory.
- Pass requires correct sentinel when enabled, absent sentinel when `--no-memory`, and no writes outside temp home.

Adoption rule:

- Memory remains out of default AgentMUX because it intentionally violates stateless dispatch assumptions.

### F-SUBAGENTS

Scope:

- Native Grok subagents via `--agents`, agent profiles, or built-in subagent controls.

Fake gate:

- V1 `--no-subagents` and rejection stay locked.
- Future fake simulates multiple worker outputs and hidden tool calls.

Live gate:

- `AX_EVAL_GROK_LIVE_SUBAGENTS=1 AX_EVAL_ALLOW_PROVIDER_COST=1 AX_EVAL_GROK_LIVE_CONFIRM=1`.
- Use disposable repo and ask two subagents to create distinct sentinel files.
- Pass requires files exist and no side effects outside cwd.

Adoption rule:

- Do not claim structured activity or attribution unless ACP/stdio or native session parsing exposes subagent IDs, tool calls, and outputs. Without attribution, subagents may be a profile-only experimental mode, not a stable AgentMUX capability.

### F-PLUGINS-MCP

Scope:

- `grok plugin`, `grok mcp`, process-only `--plugin-dir`, project `.grok` config, and MCP tool calls.

Fake gate:

- V1 rejects plugin/MCP/hook options.
- Future fake validates local plugin/MCP argv and blocks marketplace/network installs by default.

Live gate:

- `AX_EVAL_GROK_LIVE_PLUGIN_MCP=1 AX_EVAL_ALLOW_PROVIDER_COST=1 AX_EVAL_GROK_LIVE_CONFIRM=1`.
- Use a local echo MCP server and local test plugin in temp project scope only.
- Pass requires a deterministic echo result, no global config mutation, no marketplace install, and no secret/env leak.

Adoption rule:

- Keep plugins/MCP behind a profile-level explicit opt-in and structured tool telemetry gate.

### F-TRACE-EXPORT-GAAL

Scope:

- `grok export`, `grok trace --local --json`, `grok sessions`, native session storage, and Gaal linkage.

Fake gate:

- V1 private artifact exclusion for export/trace-like filenames stays locked.
- Future fake can write export and trace placeholder files for scanner tests.

Live gate:

- `AX_EVAL_GROK_LIVE_TRACE_EXPORT=1 AX_EVAL_ALLOW_PROVIDER_COST=1 AX_EVAL_GROK_LIVE_CONFIRM=1`.
- After a live v1 dispatch, run `grok export <session> <temp>/grok-export.md` and `grok trace --local --json <session> -o <temp>/grok-trace.tar.gz`.
- Pass requires `--local`, no remote upload, files stay private, JSON output is sanitized, and AgentMUX metadata can link dispatch ID to Grok UUID.

Gaal adoption gate:

- Gaal must parse native Grok session storage without reading auth/config/cache, produce transcript/activity with privacy redaction, and link to AgentMUX dispatch by UUID. Until then, AgentMUX may store the UUID but must not claim Gaal-native indexing.

### F-ACP-STDIO

Scope:

- `grok agent stdio` and ACP/JSON-RPC integration.

Rationale:

- ACP exposes structured session updates, tool calls, plans, permissions, and MCP surfaces that headless streaming JSON does not. It is a different adapter architecture, not a small extension of v1.

Fake gate:

- Minimal ACP fake implements `initialize`, `session/new`, `session/prompt`, streamed updates, tool calls, permission prompts, and shutdown.

Live gate:

- `AX_EVAL_GROK_LIVE_ACP=1 AX_EVAL_ALLOW_PROVIDER_COST=1 AX_EVAL_GROK_LIVE_CONFIRM=1`.
- Prove initialize, new session, prompt, text stream, tool call attribution, file edit, permission denial, resume, and clean shutdown.

Adoption rule:

- ACP should become a separate adapter mode or v2, not an unannounced expansion of the headless Grok adapter.

## Risk Controls By Capability

| Risk | Control |
| --- | --- |
| Surprise provider cost | Dual env gates, per-track env names, printed case count, tiny prompts, `N=2` max for best-of, no default live tests. |
| Private config leak | Temp home for tests, env allowlist, sanitizer canaries, no reads of Grok auth/config except sanitized existence/status checks. |
| Hidden web/X access | `--disable-web-search` locked in v1, separate web/X live gates, stable public queries only. |
| Unattributed side effects | Disposable git repo, no remotes, expected diff/file list, fail on writes outside cwd. |
| Media output sprawl | Named output paths, file type checks, size/duration bounds, manual confirmation. |
| Trace/export privacy | `--local` required, private artifact classification, no recovery prompt inclusion, no remote upload. |
| Memory contamination | Temp home, explicit cleanup, prove `--no-memory` disables recall, never use user memory. |
| Plugin/MCP supply chain | Local test plugin/server only, no marketplace, no global config mutation. |
| Future Grok event drift | Unknown events non-fatal, help snapshot reviewed on CLI upgrade, no public claim added from help alone. |
| Prompt/secret leakage | Prompt files private, thought redaction, bounded diagnostics, scanner canaries, symlink escape tests. |

## Release Gates

Minimum v1 premerge gate:

1. H0 static/docs contract passes.
2. H1 unit/preflight/cache passes.
3. H2 fake Grok AX contract passes.
4. Capability matrix still marks future features false/unclaimed.
5. No live tests required for every PR.

Pre-release optional v1 live gate:

1. `AX_EVAL_GROK_LIVE_V1=1 AX_EVAL_ALLOW_PROVIDER_COST=1`.
2. Live text sentinel, tiny code edit, resume, and sanitized failure smoke pass in temp state.
3. No web/media/memory/subagents/plugins/MCP/trace/export enabled.

Future capability adoption gate:

1. V1 rejection test is consciously changed only for the target capability.
2. Fake wiring and negative tests pass.
3. Live opt-in test passes with explicit cost confirmation.
4. Privacy and side-effect checks pass.
5. Docs, capability matrix, and skill text are updated in the same change.
6. The capability remains off by default unless there is a strong deterministic reason to make it part of the normal contract.

## Expected Pass/Fail Semantics

- A v1 unsupported feature request passes the test by failing early with a structured rejection and no Grok spawn.
- A fake capability test passing means AgentMUX wiring is plausible, not that Grok provider behavior is real.
- A live capability smoke passing means the tested local Grok/account/model can do the narrow task; it does not prove all Grok models, accounts, or quotas support it.
- If a live feature works but lacks attribution, privacy boundaries, or stable output paths, the correct result is "proved externally, still out of AgentMUX contract."
- If help/docs expose a feature but no live opt-in gate has passed, capability matrix remains false and docs must call it unclaimed.

## Immediate Implementation Order

1. Keep current v1 fake contract tests as the every-PR gate.
2. Add missing explicit rejection tests for `prompt-json`, `json-schema`, `tools`, `disallowed-tools`, `check`, voice/TTS placeholder keys, and X-search placeholder keys if those options enter AgentMUX config plumbing.
3. Add H3 read-only CLI surface snapshot tooling for `grok --version`, top-level help, and subcommand help. Store only sanitized diffs, not private inspect output.
4. Add live v1 smoke behind `AX_EVAL_GROK_LIVE_V1=1`.
5. Only then start future tracks, beginning with `trace/export/Gaal` or `prompt-json` because they are lower cost than media, memory, subagents, plugins, MCP, or web/X.
