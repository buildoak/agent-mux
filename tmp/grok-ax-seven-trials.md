# Grok Build AX Seven Trials

Date: 2026-07-03
Branch: `grok/premerge-validation`

These trials are the pre-merge AX/capability gate for Grok Build in
agent-mux. Fake trials must pass before live provider trials. Live trials are
bounded, use disposable fixtures, avoid trace upload, and do not read
`~/.grok/auth.json`.

## GB-AX-01 Coding Edit Quality

Objective: verify Grok through agent-mux can make correct file edits in a
disposable repo.

Fake: fake Grok writes the exact oracle patch and emits streaming JSON.
Live: `grok-build` fixes a tiny Go/Python repo with failing tests.

Pass: only intended files change and fixture tests pass.

## GB-AX-02 Image Input Boundary

Objective: determine whether image input is supported by the public
agent-mux/Grok contract.

Fake: proposed image/attachment options must be rejected unless a documented
headless syntax exists.
Live: none by default.

Pass: current integration keeps `multimodal_input=false` and fails safely
before provider launch.

## GB-AX-03 Image Output Boundary

Objective: determine whether image generation is supported by the public
agent-mux/Grok contract.

Fake: image-generation, plugin, MCP, or TUI-style options must be rejected.
Live: none unless `image_generation=true` is later proven and explicitly
budgeted.

Pass: current integration keeps `image_generation=false` and creates no
surprise media artifacts.

## GB-AX-04 Native X Search vs xAI Skill

Objective: compare native Grok X/web search behavior with the xAI skill while
proving agent-mux disables search by default.

Fake: Grok argv includes `--disable-web-search`.
Live: only after approval; compare a public X query against xAI skill JSON.

Pass: default Grok does not pretend live X access; xAI remains the preferred X
search contract until Grok has citations and a tested opt-in.

## GB-AX-05 Model Discovery And Availability

Objective: prove model selection, cache refresh, and binary parity.

Fake/live-safe: inspect `grok --version`, candidate `agent-mux --version`,
`config engines --json`, refresh model cache when explicitly requested, and
dispatch valid/invalid model names.

Pass: CLI slugs `grok-build` and `grok-composer-2.5-fast` are accepted, API
slug `grok-build-0.1` is rejected with a helpful error, and no implicit live
model query happens during normal config reads.

## GB-AX-06 Async Resume Steering Recovery

Objective: verify async dispatch, nudge/redirect, abort, timeout recovery, and
exact Grok UUID resume semantics.

Fake: block/resume modes prove initial `--session-id`, later
`--resume <uuid>`, resume prompt files, and private artifact filtering.
Live: low-cost optional smoke after fake gate.

Pass: no FIFO assumptions, no `--continue`, no duplicate sessions, and no
acknowledged-but-lost nudge.

## GB-AX-07 Ambient State And Private Diagnostics Quarantine

Objective: catch non-obvious leaks from Grok native MCP/plugins/memory,
subagents, worktrees, hooks, traces, sessions, and debug files.

Fake: canary env vars, fake local `.grok` config, unsafe engine opts, thought
secrets, debug logs, trace/export names, and auth-like filenames.
Live: preflight/config only by default.

Pass: unsafe native features fail closed; public result, artifact scan, trace
report, and recovery prompt contain no canaries.

## Recommended Order

1. GB-AX-05 model/parity.
2. GB-AX-07 safety/privacy.
3. GB-AX-06 fake async/resume.
4. GB-AX-01 fake coding edit.
5. GB-AX-02 and GB-AX-03 boundary trials.
6. GB-AX-04 fake X-search boundary.
7. Live versions only after deterministic fake gates pass.
