# Opt-in Codex profiles

These examples are opt-in. Copy the desired file to `~/.agent-mux/prompts/` after checking the selected executable's catalog with `agent-mux config engines --json`.

The Sol examples use `gpt-6.2-sol` with `max` or `ultra`. The Astra example uses `gpt-6.3-astra` with `persistent` and an explicit timeout. Each requested effort must appear in the model's `model_capabilities` entry. Adjust the copy to match your account, then check it with `agent-mux preview -P astra-persistent -C . "Check settings"`. Add `--codex-leaf` for a worker that should have no native collaboration tools.
