# Experimental Claude Code dispatch

Current support is limited to Codex. This branch tests the local process
contract of [Claude Code 2.1.349](https://github.com/anthropics/claude-code/releases/tag/v2.1.349)
on macOS arm64. A second check used the older 2.1.199 CLI. Both clients
were official signed executables. All model responses came from a local
HTTP fixture. No provider subscription or live inference was involved.

## Behavior

- A [headless run](https://code.claude.com/docs/en/headless) and a redirected
  run both use print mode, verbose streaming JSON and a closed standard input.
  The positional prompt follows `--`. A redirect preserves the configured
  model, system prompt, directories, turn limit and permissions. It passes
  `--resume` with the original session ID. Combining that option with
  `--continue` sent a test prompt to a newer conversation.
- Claude reports tool completions inside user messages. An edit counts as a
  changed file after a successful completion matches its tool ID. Read and
  command activity describes attempted actions. A failed tool can be followed
  by a successful assistant turn.
- The [SDK result](https://code.claude.com/docs/en/agent-sdk/typescript#sdkresultmessage)
  must contain a usable answer. A provider rejection can have
  `subtype=success` and `is_error=true`. A paused turn can even report
  `terminal_reason=completed` with a partial answer. When supplied, the stop
  reason must be `end_turn` or `stop_sequence`. A stopped turn, blocked zero-turn
  prompt, conflicting session ID, malformed stream or missing final answer
  fails the dispatch. Callers should inspect the JSON `status` and `error`.
  The mux process can exit zero after recording a failed dispatch.
- A terminal error is authoritative. The dispatcher allows up to one second
  for the CLI to exit naturally and finish writing its local transcript before
  initiating shutdown. Raw API error bodies are omitted from failure messages.

## Reproduce

The Go tests replay reduced CLI events from
`internal/engine/adapter/testdata/claude-2.1.349/`. The fixture conversations,
paths and API responses are synthetic. Machine-specific fields, provider
metadata and variable IDs were omitted or normalized.

```sh
go test -count=1 -run Claude ./internal/engine/adapter ./internal/engine
```

For an optional real-client check, select trusted local binaries on a POSIX
host with Python 3.10 or later. An unavailable executable prints `SKIP`.

```sh
go build -o ./agent-mux ./cmd/agent-mux
python3 tests/axeval/claude_loopback.py --agent-mux ./agent-mux --claude /path/to/claude
```

The verifier uses a temporary home and workspace, an isolated environment,
`--bare`, a dummy API value and a [loopback endpoint](https://code.claude.com/docs/en/llm-gateway).
It reads and edits a test file, requests a fixed print command, simulates
HTTP 400, a paused reply and turn exhaustion, then redirects a worker after starting a second
conversation. The fixture checks the conversation history on the resumed request.
Add `--gaal /path/to/gaal` to check the matching experimental Gaal build
against the resulting transcripts in a disposable index.

The test disables optional traffic and points ordinary HTTP proxies at
loopback. For enforced isolation, run it with outbound network access restricted
to loopback. The test launcher supplies bare mode and tool limits only for this
probe. Ordinary dispatch still uses the installed client's settings. Provider
authentication, hosted model availability, billing, plugins, live answer quality
and other releases remain unverified.
