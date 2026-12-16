# Grok Build dispatch experiment

Codex remains the supported engine. These checks exercise the signed macOS Grok Build 1.0.112 CLI, build `87734434fd21`, with a local [custom model endpoint](https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-pager/docs/user-guide/11-custom-models.md). They require no subscription and make no claim about hosted model availability, authentication, billing or response quality.

## Verified behavior

The [headless protocol](https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-pager/docs/user-guide/14-headless-mode.md) can end with `stopReason=refusal` even when the process exits successfully and returns valid text or a schema-valid report. Inspect `status` and `error.code` in the dispatch JSON. A refused request produces `failed` and `provider_refusal`.

Structured reports stay in memory until the final process and output stream both succeed. A restart discards the previous candidate. Malformed trailers, refusal and nonzero exits leave the dispatch response empty and publish no new report. The adapter publishes `worker_report.json` with a no-overwrite hard link. Use a fresh writable artifact directory on a filesystem that supports hard links. A collision or failed write returns `report_publish_failed` with an empty response and leaves any existing file intact.

Successful streaming and JSON report envelopes supply `usage` and `num_turns` for the final invocation. Headless input already excludes cache reads and writes. The adapter keeps both separate and skips per-response breakdowns to avoid counting twice. `num_turns` counts model rounds. Missing or incomplete usage can leave zero counters. The counters cannot establish total session spend. Portable tool activity, dollar cost and hosted provider features remain unverified.

## Reproduce

Run from this repository. The tagged AX suite generates local test reports, so use a disposable checkout for that command.

```sh
go test -count=1 -run '^TestGrok' ./internal/engine ./internal/engine/adapter
go test -count=1 -tags=axeval -run '^TestGrok' ./tests/axeval
go test -count=1 -tags=grokdrift -run '^TestGrokCLISnapshot$' ./internal/engine/adapter
go build -o ./agent-mux ./cmd/agent-mux
python3 tests/axeval/grok_loopback.py --mux ./agent-mux
```

The first two commands use fixtures. The drift check reads CLI help from `grok` on `PATH` and compares it with a versioned snapshot. The 1.0.13 snapshot checks help compatibility only. An unrecognized version needs review. The streams and report envelopes under `tests/fixtures/grok-cli/1.0.112/` came from synthetic runs with paths and IDs replaced and capability lists omitted.

The opt-in Python 3.10+ check uses only the standard library. Supply `--grok /path/to/grok` for a specific CLI. Add `--gaal /path/to/gaal` to verify both session IDs against a fresh local index. The check creates a temporary home, invokes a fixed `printf` command through Grok, verifies cache accounting, resumes the same session with the native CLI and tests a zero-exit refusal. The local server checks that the prior exchange reached the resumed model request.

The check runs under macOS `sandbox-exec` with a loopback-only model endpoint. On Linux, provide an isolated container with only a loopback interface and no personal mounts. The Linux path still needs a real run. A missing Grok executable or unsuitable network isolation yields `status=skipped`. Require `status=passed` as evidence.
