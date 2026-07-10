# Opt-in Codex profiles

These tracked examples do not modify `~/.agent-mux/prompts/`. Copy one into that directory only when you intentionally want an explicit GPT-5.6 Sol Max or Ultra worker.

Before using either profile, run `agent-mux config engines --json` and confirm that `gpt-5.6-sol` lists the requested effort under `model_capabilities`. Max and Ultra are rejected when the local Codex catalog cannot prove support.
