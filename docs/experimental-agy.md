# Experimental Antigravity CLI dispatch

Current support remains limited to Codex. This branch adds an opt-in path
for the [Antigravity CLI 1.5.32](https://antigravity.google/docs/changelog/?tab=cli)
headless protocol. Existing deployments retain the [plain stdout
adapter](agy.md). Set `AGENT_MUX_AGY_STREAM_JSON=1` for an individual
dispatch to use the structured protocol. Both initial and resumed calls
keep `--sandbox` and add `--output-format stream-json`. The adapter never
retries a failed structured dispatch in plain mode.

## What counts as success

- The native stream supplies the conversation UUID. A private log cannot
  override it. Nudge and redirect restart with `--conversation` and that
  same UUID.
- Only a successful terminal result with a usable answer can complete the
  dispatch. A text delta is provisional.
- [Headless permissions](https://antigravity.google/docs/cli/headless/)
  can produce a zero process exit and a `SUCCESS` result while denying an
  action. A nonempty `denied_actions` list fails the dispatch with
  `permission_denied`. Provider failures return a short public error.
- Tool starts are attempts. Confirmed `read_file`, `write_file` and
  `run_command` completions populate activity. A failed attempt alone
  cannot establish a file change or command. Activity can include paths
  and commands. Private tool output and raw provider errors stay out of
  public responses.
- The result's turn and token counters are cumulative for the conversation,
  including prior turns on resume. Output includes thinking. Use provider
  statements for per-dispatch billing.

## Reproduce without a subscription

```sh
go test ./internal/engine/adapter -run Agy
go test -tags axeval ./tests/axeval -run '^TestAgyFakeBinary'
```

The deterministic tests use shortened synthetic captures from the signed
macOS arm64 executable. Paths and IDs were replaced. They cover legacy
stdout, structured results, steering, invalid identity, malformed or
missing final output, soft denials and provider failures.

For an optional real-executable check on a POSIX host with Python 3 and a
trusted CLI, build a local agent-mux and run the following.

```sh
go build -o ./agent-mux ./cmd/agent-mux
python3 tests/axeval/agy_loopback.py --agy /path/to/agy --agent-mux ./agent-mux
```

Add `--gaal /path/to/gaal` to verify native transcripts and a disposable
index against the matching Gaal experiment. An absent CLI or version
before 1.5.32 prints `SKIP`. The probe installs nothing. It uses a
temporary CLI copy, home, workspace and configuration, an empty inherited
environment and a [custom Gemini endpoint](https://antigravity.google/docs/install/)
on loopback. The API value is a dummy. The stub reads a synthetic file,
allows one line-count command and tests a blocked action. Ordinary HTTP
and HTTPS proxy routes point at a closed loopback port. For OS-level
network isolation, run the test on a host with only loopback enabled.

Account access, hosted model availability, billing, provider authentication,
plugins, remote agents and real model responses remain unverified.
