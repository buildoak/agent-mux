# Lifecycle

Lifecycle commands are the read and control surfaces around stored dispatches:

- `list`
- `status`
- `result`
- `inspect`
- `wait`

They resolve dispatches primarily through `~/.agent-mux/dispatches/<dispatch_id>/` and use artifact directories for live status, artifact listing, and compatibility fallbacks.

Successful output is human-readable by default. Failures are emitted as JSON envelopes of the form `{"kind":"error","error":{...}}`.

## Runtime Timing

`timeout_sec` establishes the original soft-timeout deadline for the run. The
subsequent `grace_sec` window ends at the hard timeout. Resume generations do
not reset either deadline. When grace is omitted, it remains backward
compatible at half the resolved timeout (minimum one second).

Resolved timeout and grace are persisted. `wait` uses their sum as its hard
deadline, so it continues polling during the legitimate grace window. Legacy
records without `grace_sec` use the proportional fallback.

`convergence_checkpoint_sec` is optional and must be earlier than the soft
timeout. It is an absolute one-shot deadline: resume generations do not reset
it, and firing it does not shorten or replace timeout/grace. Supported
resume-based wrap-up engines receive the convergence instruction once.
Unsupported engines continue normally and record an `unsupported` checkpoint
event rather than claiming delivery.

`events.jsonl` reports checkpoint status as `queued`, `delivered`,
`unsupported`, or `failure`. The checkpoint firing itself never assigns a
terminal dispatch status. If a supported engine's process has already been
stopped for resume and the replacement process cannot start, the dispatch
fails with the existing `resume_start_failed` runtime error; that is a harness
restart failure, not checkpoint timeout classification.

## `list`

```bash
agent-mux list [--limit N] [--status completed|failed|timed_out] [--engine agy|claude|codex|gemini|grok] [--json]
```

- Reads dispatch records from `DispatchesDir()`, which resolves to `~/.agent-mux/dispatches/`.
- Sorts records newest-first.
- Defaults to `--limit 20`; `--limit 0` means all.
- `--json` emits NDJSON, one `DispatchRecord` per line.

Default table columns are `ID`, `STATUS`, `ENGINE`, `MODEL`, `DURATION`, and `CWD`.

## `status`

```bash
agent-mux status [--json] <dispatch_id_or_unique_prefix>
```

Behavior:

- If a durable `DispatchRecord` already has a terminal status, `status` reports that record.
- Otherwise it reads `<artifact_dir>/status.json`.
- For live async runs it also checks `host.pid`; if the PID is gone while the state is still running, it reports `orphaned`.

Human output shows either:

- durable fields: status, engine/model, duration, started, truncated, artifact dir
- or live fields: state, elapsed, last activity, tools used, files changed, artifact dir

## `result`

```bash
agent-mux result [--json] [--artifacts] [--no-wait] <dispatch_id_or_unique_prefix>
```

Default behavior:

- read `~/.agent-mux/dispatches/<dispatch_id>/result.json`
- print the stored `response`

If no durable result exists yet:

- `--no-wait` returns a small JSON object with `error: "dispatch_running"` when the run is still live
- otherwise `result` polls every second until the dispatch reaches a terminal state

`--artifacts` switches the command to artifact listing mode and prints files from the resolved artifact directory instead of the response.

Small artifact sets are returned unchanged. Inventories larger than 100 public files are bounded and include `artifacts_total` plus `artifacts_truncated: true` in JSON; human output states how many paths are shown and preserves the artifact root where the rest remain. Private provider diagnostics are excluded before counting.

If there is still no durable result for an older dispatch, `result` falls back to legacy `full_output.md` under the default artifact path.

`--json` on `result` does not emit the full stored `DispatchResult`; it emits a thinner object containing at least `dispatch_id` and `response`, plus `status`, `session_id`, and sometimes `kill_reason` when those can be resolved.

## `inspect`

```bash
agent-mux inspect [--json] <dispatch_id_or_unique_prefix>
```

`inspect` requires a dispatch that resolves to a durable record.

It combines:

- the dispatch record
- the stored response when present
- the resolved artifact directory
- the scanned artifact list
- `meta` from `_dispatch_ref.json` and the durable store when available

The human-readable form prints the main record fields first, then artifacts, then the response body.

## `wait`

```bash
agent-mux wait [--json] [--poll <duration>] [--config <path>] [--cwd <dir>] <dispatch_id_or_unique_prefix>
```

`wait` blocks on the durable result path:

```text
~/.agent-mux/dispatches/<dispatch_id>/result.json
```

Poll interval precedence is:

1. CLI `--poll`
2. config `[async].poll_interval`
3. built-in default `60s`

Intervals shorter than `1s` are clamped to `1s`.

During polling, `wait` writes progress lines to stderr such as:

```text
[42s] running | 7 tools | 3 files changed
```

Failure cases before `result.json` appears:

- dispatch deadline passed
- `host.pid` exists but the process is dead
- live `status.json` reports `timed_out`
- live `status.json` reports `orphaned`

On success, stdout matches `result`; with `--json`, stdout matches `result --json`.

## Cross-References

- [async.md](./async.md) for async ack and live status semantics
- [recovery.md](./recovery.md) for `_dispatch_ref.json`, `meta.json`, and `result.json`
- [cli-reference.md](./cli-reference.md) for the full command and flag surface
