# Prompting Guide

agent-mux dispatch quality is a direct function of prompt specificity. This guide covers how to write prompts that produce clean results across Codex, Claude, Gemini, experimental agy, and Grok.

The core rule: prompt the task, not the tool. The worker already has the harness, the artifact directory, and any injected skills. Your prompt should specify what to do, with what scope, and how to prove it worked.

## General Rules

Every dispatch prompt should provide:

1. **One job** — a single deliverable, not a compound task
2. **Explicit scope** — files, directories, boundaries
3. **A verification gate** — how the worker proves it is done
4. **A clear output shape** — what to report back

Default prompt frame:

```text
Goal:
Scope:
Constraints:
Verification gate:
Expected output:
```

Do not spend tokens explaining agent-mux to the worker. Do not include giant context blobs that should be a `--context-file`.

## Codex Prompting

Codex is the implementation engine. It executes precision. Give it surgical scope and it delivers clean work. Give it ambiguity and it either hallucinates scope or stalls.

### What works

- Exact file paths (never "explore src/")
- Concrete edits with clear boundaries
- Specific commands to run after the edit
- A hard verification gate
- One deliverable per dispatch

### What fails

- "Explore the repo and tell me what you find"
- Multi-goal prompts with fuzzy priorities
- Hidden verification expectations
- Prompts that require the worker to discover its own scope

### Recommended shape

```text
Implement X in these files:
- src/parser.go
- internal/parser/types.go

Constraints:
- do not change public API names
- keep changes under 150 LOC if possible

Verification gate:
- go test ./internal/parser ./cmd/tool passes
- malformed input now returns ErrInvalidToken

Report:
- what changed
- which tests ran
- any follow-up risk
```

### Model guidance

Check `agent-mux config engines --json` before choosing a model. Start with `--effort high`. For a small read-only task, preview a visible lightweight model such as `gpt-6-luna` with `--sandbox read-only --codex-leaf`. Omit `--codex-leaf` when the worker needs native collaboration.

For extended work, give the worker a concrete verification step and an explicit timeout. `gpt-6.3-astra` is one example with `max`, `ultra` and `persistent` in the [observed catalogs](./config.md#codex-model-selection). Check the actual model and effort pair with `agent-mux preview`. Native collaboration remains optional at every effort.

### The pre-extraction pattern

For complex tasks, scout first:

1. Use a `scout` or `explorer` to extract: file paths, function signatures, error traces, type definitions
2. Inline the extracted context into the Codex prompt
3. Codex executes with zero exploration overhead

This turns an ambiguous prompt into a surgical one.

## Claude Prompting

Claude resolves ambiguity. It handles planning, synthesis, review, and open-ended analysis.

### What works

- Open-ended analysis and tradeoff evaluation
- Review framing and assumption challenging
- Prompt crafting for downstream workers
- Writing, restructuring, and documentation

### Recommended shape

```text
Task:
Pressure-test the migration plan for the auth subsystem.

Scope:
- read the plan
- identify the top 3 failure modes
- propose a safer rollout sequence

Output:
- verdict first
- then the revised sequence
- then open questions
```

For read-only work, use `--permission-mode=plan` or an appropriate profile.

If the job is implementation at its core, plan in Claude and hand the coding to Codex via a second dispatch.

## Gemini Prompting

Gemini is a contrast probe, not the primary implementation engine.

### Best uses

- Second opinion on a patch or plan
- Quick challenge of assumptions
- Fast comparison against Codex or Claude output

### Recommended shape

```text
Review this patch for hidden risks.

Focus on:
- backwards compatibility
- deployment hazards
- missing tests

Keep the answer to 5 bullets max.
```

Keep Gemini prompts narrower than Claude prompts.

### Limitations

Gemini CLI supports tool calls (`read_file`, `write_file`, `replace`, `shell`), but tool reliability varies by task type. For implementation work, prefer Codex. For analysis and review, Gemini can read files and run commands.

Gemini does not support the `--effort` / `--reasoning` flag. Setting it on a Gemini dispatch logs a warning and the value is ignored. To control thinking depth on Gemini, select an appropriate model (`gemini-3.1-pro-preview` for deeper reasoning, `gemini-3-flash-preview` for speed).

## Agy Prompting

Agy is CLI-first model access through Antigravity. Treat it as a plain-stdout worker with local file access, not as a structured event stream.

### Best uses

- Access to the local agy model roster, including non-Gemini models exposed by `agy models`
- Multimodal or image-generation smoke tasks where the local agy provider/model supports them
- Contrast checks through an engine that differs from Codex/Claude/Gemini CLI

### Recommended shape

```text
Read sample.pdf and inspect red.png in the current working directory.
Create generated-banana.png in the current working directory.
Reply exactly:
AGY_DONE <short finding>
```

Use exact model names from `agent-mux config engines --json`. If image generation matters, ask for a named output file and verify that file exists. If the task needs files outside cwd, use `--add-dir` or set an appropriate cwd.

### Limitations

Agy output is captured as plain stdout. Do not expect structured tool calls, file-read/file-write events, token usage, cache usage, or cost telemetry. Agy does not support portable `--permission-mode`, `--reasoning`, `--max-turns`, full-access toggles, or operator-supplied sandbox values through agent-mux. Steering is resume-backed inbox delivery after a conversation ID appears in `agy.log`, not live stdin.

## Grok Prompting

Grok is available through the local Grok Build CLI. Treat it as a conservative coding/text worker with headless JSON output, exact UUID resume, private prompt/session/debug sidecars, and artifact scanning. It is not the xAI API and does not expose the `xai` skill's web/X/search surfaces.

### Best uses

- Text/code worker dispatches where the local Grok Build CLI is installed and authenticated
- Contrast checks against Codex/Claude/Gemini on coding tasks
- Opt-in structured worker reports when a machine-readable Done/Found/Evidence/Blocked/Next sidecar is more useful than free text

### Recommended shape

```bash
agent-mux -E grok -C /repo --timeout 600 \
  "Inspect internal/parser and report the smallest safe fix. Do not edit files."
```

Default Grok dispatch uses adapter-owned `grok_prompt.md` plus `--output-format streaming-json`, model `grok-4.5`, and no native sandbox flag. Use exact model names from `agent-mux config engines --json`; refresh with `agent-mux config engines --refresh-models --engine grok --json` after Grok CLI updates.

### Opt-in v1.5 report mode

```json
{
  "engine": "grok",
  "cwd": "/repo",
  "prompt": "Audit the parser and return a worker report.",
  "engine_opts": {
    "grok-worker-report-schema": "agent-mux.worker-report.v1"
  }
}
```

`worker_report.json` is the public sanitized report. Prompt, resume, session, and debug sidecars remain private diagnostics.

### Limitations

Grok does not expose structured tool calls, file-change telemetry, token usage, cost usage, image input/output, native X/web search, ACP/stdio, plugins, MCP, memory, native subagents, native `best-of-n`, native `max-turns`, or Gaal-native session indexing through agent-mux. Do not pass `--reasoning`, `--permission-mode`, `--add-dir`, `--full`, `--no-full`, raw `prompt-json`, raw `json-schema`, native `max-turns`, web/X/image controls, native allow/deny rules, plugins/MCP/hooks, trace/export/debug controls, subagents, or memory controls. Use `--effort`, supported Grok `--sandbox` values, AgentMUX `--timeout`, and the AgentMUX-owned v1.5 report schema option only.

## Context-Loading Tools

### --skill (JSON: "skills")

Reusable runbooks from a named skill directory. Keeps prompts short and composable.

```bash
agent-mux -P=lifter --skill react --skill test-writer -C /repo "Implement error boundary"
```

### --context-file (JSON: "context_file")

For large briefs the coordinator wrote to disk. agent-mux injects a preamble telling the worker to read `$AGENT_MUX_CONTEXT` before starting.

Good uses: bulky handoff notes, long specs, structured research dumps.

### system_prompt (JSON field)

Run-level framing, not giant project manuals:

```json
{"profile":"auditor","system_prompt":"Prioritize regressions over style","prompt":"...","cwd":"/repo"}
```

### -P / --profile / "profile" (JSON)

Persistent personas with default engine/model settings. Put stable persona text in `~/.agent-mux/prompts/<name>.md` using frontmatter; keep dynamic task details in the prompt.

## Recovery Prompting

`--recover` continues a prior dispatch from persisted dispatch metadata and artifact discovery. It is the recovery path for timed-out or interrupted work: agent-mux resolves the old artifact directory, lists the prior artifacts, and prepends a continuation prompt. Your extra prompt should be the delta, not a re-brief.

Good:

```text
Continue by finishing test coverage for the parser and summarize what remains.
```

Bad:

```text
Re-explain the entire project and restate the old run from scratch.
```

## Signal Phrasing

`--signal` writes to the steering inbox only for resume-capable engines. Keep the message to one crisp sentence.

The ack confirms the inbox write, not delivery. Consumption waits for an event boundary or inbox poll tick, and on resume-capable adapters the next injection becomes a resumed turn.

For stronger mid-flight steering, use `steer redirect`. On live Codex runs on FIFO-capable platforms it prefers `stdin.pipe`; otherwise it falls back to the same inbox/resume path when the engine supports resume.

Good:

- `Focus on auth paths only; skip docs.`
- `Stop after green tests and summarize remaining edge cases.`
- `Do not touch migrations; stay inside src/parser/.`

Bad:

- Multi-paragraph redesigns
- Contradictory instructions
- Giant specs that should have been written to disk

## Sequential Dispatch Patterns

Multi-step work is expressed as a sequence of dispatches connected by the coordinator — not by pipelines. The coordinator reads each result and decides what to dispatch next.

### The plan-then-implement pattern

1. **Scout/architect dispatch** (Claude, read-only) — produces a plan or analysis
2. **Coordinator reads** the result via `agent-mux result <id>`
3. **Lifter dispatch** (Codex) — implements from the plan; the plan is injected via `--context-file` or inlined into the prompt
4. **Auditor dispatch** (Claude or Gemini) — verifies the implementation

Each dispatch is independent: one `DispatchSpec`, one `DispatchResult`. Handoff context is explicit — the coordinator decides what to pass and how.

### Async sequential pattern

For long steps, use `--async` and `wait`:

```bash
# Fire the planning step
agent-mux --async --engine claude -P=architect -C /repo "Produce a migration plan" \
  > /tmp/plan-ack.json
ID=$(jq -r .dispatch_id < /tmp/plan-ack.json)

# Wait for it
agent-mux wait "$ID" --poll 30s

# Read the result and dispatch the next step
PLAN=$(agent-mux result "$ID")
agent-mux --engine codex -P=lifter --context-file <(echo "$PLAN") -C /repo "Implement the plan"
```

### Fan-out pattern

Dispatch independent workers in parallel; collect results after all complete:

```bash
agent-mux --async --engine codex -C /repo "Audit src/auth/" > /tmp/auth-ack.json &
agent-mux --async --engine codex -C /repo "Audit src/payments/" > /tmp/payments-ack.json &
wait

ID1=$(jq -r .dispatch_id < /tmp/auth-ack.json)
ID2=$(jq -r .dispatch_id < /tmp/payments-ack.json)

agent-mux wait "$ID1"
agent-mux wait "$ID2"

agent-mux result "$ID1"
agent-mux result "$ID2"
```

Use fan-out only when workers are truly independent (separate files, separate review slices, independent research threads). Dependent work must be sequential.

## Cross-References

- [Dispatch](./dispatch.md) for prompt composition order and DispatchSpec fields
- [Engines](./engines.md) for per-engine system prompt handling
- [Config](./config.md) for skill injection and profile loading
- [Async](./async.md) for `--async` dispatch, `wait`, and `result`
- [Steering](./steering.md) for signal delivery mechanics
- [Recovery](./recovery.md) for recovery continuation prompts
