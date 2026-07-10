# ax-eval CI Integration

## Running ax-eval

ax-eval uses a Go build tag to keep it out of normal `go test ./...` runs:

```bash
go test -tags axeval -timeout 600s ./tests/axeval/
```

The `-timeout 600s` is important — each case dispatches a real Codex worker and
waits for completion. Default Go test timeout (10m) is fine for the full suite,
but individual cases can take 30-90s depending on Codex queue depth.

To run a single case:

```bash
go test -tags axeval -timeout 300s -run TestAxEval/error-handling ./tests/axeval/
```

To run the deterministic Grok contract-lock tests:

```bash
go test -tags axeval -timeout 120s \
  -run 'TestGrokFake|TestGrokPrivate|TestGrokV15|TestGrokFuture' \
  ./tests/axeval/
```

These tests install a fake `grok` binary and do not call the live provider. They
are the deterministic Grok contract gate for the adapter, registry/config row,
resume path, private artifact exclusions, v1.5 worker-report mode, and future
native-surface rejection.

To run the deterministic GPT-5.6 fake-Codex contract (no credentials or network):

```bash
go test -tags axeval -timeout 120s -run '^TestCodexFake' ./tests/axeval/
```

This gate installs a fake `codex` on `PATH` and proves catalog provenance/matrix output, exact Max launch argv, current token/file/collaboration parsing, activity, and result metadata.

The Grok contract intentionally covers both dispatch transports:

- Sync cases invoke the outer caller contract through `agent-mux --stdin --yes`
  with a JSON dispatch spec.
- Async/resume cases invoke the outer caller contract through
  `agent-mux --async ...`, then `agent-mux steer ...` and `agent-mux wait`.

Inside those outer calls, the Grok adapter contract is different: it must launch
the fake `grok` binary with `--prompt-file <artifact_dir>/grok_prompt.md` for the
first turn and `--prompt-file <artifact_dir>/grok_resume_1.md` plus
`--resume <session-id>` for steering. The AX gate is asserting that separation;
it is not asking callers to pass Grok prompt files directly to `agent-mux`.

Set `AX_EVAL_REPORT_DIR` to write a JSON report per run:

```bash
AX_EVAL_REPORT_DIR=./eval-reports go test -tags axeval ./tests/axeval/
```

## Cost considerations

Each ax-eval run dispatches ~15+ real Codex workers. At current pricing this
costs roughly $0.50–$2.00 per full suite run depending on token usage and
model. Running on every PR commit adds up fast — treat it as a nightly or
weekly gate, not a per-commit check.

## Flakiness management

LLM behavioral variance means some cases are inherently flaky:

- **`cross-lang-read`** — depends on the model correctly reading and
  cross-referencing files in multiple languages. Passes ~80% of runs.
- **`freeze-stdin-nudge`** — tests stdin-based liveness recovery, which
  depends on timing. Passes ~85% of runs.

All other cases (error handling, streaming, async, lifecycle) are deterministic
at the harness level and should not flake.

When a flaky case fails, check the trace output before investigating — if the
model produced a reasonable but differently-worded response, it is likely
behavioral variance rather than a regression.

## Recommended CI strategy

| Trigger       | What to run                                            |
|---------------|--------------------------------------------------------|
| Every PR      | Deterministic Codex/Grok fake contracts plus selected non-provider cases |
| Nightly       | Full suite (`go test -tags axeval ./tests/axeval/`)    |
| Pre-release   | Full suite, 3 runs, all must pass                      |

Example PR-only CI step:

```bash
go test -tags axeval -timeout 300s \
  -run 'TestCodexFake|TestGrokFake|TestGrokPrivate|TestGrokV15|TestGrokFuture|TestTraceReportDoesNotLeakCanaries|TestTraceReportFormat' \
  ./tests/axeval/
```

## Environment requirements

- **`CODEX_API_KEY`** (or equivalent) must be set — ax-eval dispatches real
  Codex workers. Without it, all cases fail with `binary_not_found` or
  auth errors.
- The `codex` binary must be on `$PATH` (or installed via `npm i -g @openai/codex`).
- Go 1.22+ for the build tag syntax.
- Network access to the Codex API endpoint.

The deterministic Codex and Grok contract tests require no provider credentials because they prepend fake binaries to `PATH`. Live provider gates remain separate and deny-by-default.
