# WP5 Config/Models Report

## Capability row

`config engines --json` now includes a conservative `grok` row:

- models: `grok-build`, `grok-composer-2.5-fast`
- model source: built-in fallback, agent-mux cache, or local Grok cache
- supports_resume: `false`
- steer_semantics: `adapter_pending`
- event_stream: `false`
- activity_tracking: `false`
- token_usage: `false`
- cost_usage: `false`
- artifact_scan: `false`
- multimodal_input: `false`
- image_generation: `false`

The row intentionally does not claim dispatch/runtime capabilities until the
Grok adapter is registered and verified in its own work package.

## Model strategy

Normal config reads never invoke `grok`.

Model resolution order for Grok:

1. valid `~/.agent-mux/cache/grok-models.json`
2. valid local Grok CLI cache at `~/.grok/models_cache.json`
3. built-in fallback: `grok-build`, `grok-composer-2.5-fast`

Explicit refresh is available with:

```bash
agent-mux config engines --refresh-models --engine grok --json
```

That command runs `grok models`, parses JSON or text output, and writes
`~/.agent-mux/cache/grok-models.json`. Existing
`--refresh-models` behavior without `--engine` remains agy-only for backward
compatibility.

## Dependencies

- Grok dispatch still depends on the adapter/registry/preflight work packages.
- Runtime capability flags should be upgraded only after adapter tests and live
  gates prove the stable agent-mux behavior.
- No docs, adapter, or preflight files were changed in this slice.

## Verification

```bash
go test ./internal/config ./cmd/agent-mux
go run ./cmd/agent-mux config engines --json
```
