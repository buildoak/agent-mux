# ax-eval CI Integration

## Running ax-eval

Ordinary `go test ./...` excludes the `axeval` build tag. Use a precise selector for the deterministic fake-Codex tests. They require no provider credentials.

```bash
go test -count=1 -tags axeval -timeout 120s -run '^TestCodexFake' ./tests/axeval/
```

These tests build agent-mux and install a temporary fake `codex`. Coverage includes visible models and efforts, legacy and current JSONL, terminal-answer checks, token usage, async startup and resume, stale-pin correction, and judge model selection. Real Codex with an isolated loopback server is a separate transport check.

**Local transport** runs the selected real Codex executable under an empty temporary home. It uses a local HTTP Responses fixture and an isolated Git directory. No login, live model or existing workspace is needed. Select the executable explicitly. Omitting the variable skips this test.

```bash
AX_EVAL_CODEX_CLI="$(command -v codex)" go test -count=1 -tags axeval -timeout 3m -run '^TestCodexLocalTransport$' -v ./tests/axeval/
```

Use a CLI whose catalog offers Astra 6.3 Ultra and Persistent and Luna high. The check reads back both Astra turn settings from the CLI's own rollout, verifies final text and usage, and tests rejection as a failed result even when the mux process exits zero. The selected effort describes the native Codex mode. A provider may encode a mode differently on the wire. This check cannot establish account entitlement or output quality.

**Optional live evaluation** uses provider quota. Before opting in, inspect `agent-mux config engines --json`. Select a visible model such as `gpt-6-luna` with `high` effort support. This L0 case makes three provider calls.

```bash
AX_EVAL_CODEX_MODEL=gpt-6-luna go test -count=1 -tags axeval -timeout 12m \
  -run '^TestL0ContractComprehension$/^L0$/^completed-result-parse$' ./tests/axeval/
```

`AX_EVAL_CODEX_MODEL` overrides the historical `gpt-5.4-mini` pin for live Codex workers, judges and trace analysis. An unfiltered tagged run exercises live models even when this variable is unset. L4 additionally requires `AX_EVAL_HARD=1` and the [test fixtures](../../docs/ax-eval.md#optional-live-tests).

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

The cost of a live run depends on the selected model, number of cases, retries and token usage. Run the deterministic checks on every change. Budget live runs separately.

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
