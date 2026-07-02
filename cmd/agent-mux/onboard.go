package main

import (
	"bytes"
	"flag"
	"io"
	"strings"

	"github.com/buildoak/agent-mux/internal/types"
)

const (
	onboardSkillURL       = "https://github.com/buildoak/agent-mux/tree/master/skill"
	onboardSkillMDURL     = "https://github.com/buildoak/agent-mux/blob/master/skill/SKILL.md"
	onboardFirstRunRefURL = "https://github.com/buildoak/agent-mux/blob/master/skill/references/first-run.md"
	onboardConfigRefURL   = "https://github.com/buildoak/agent-mux/blob/master/skill/references/config-and-profiles.md"
	onboardCliFlagsRefURL = "https://github.com/buildoak/agent-mux/blob/master/skill/references/cli-flags.md"
)

func runOnboardCommand(args []string, stdout io.Writer) int {
	var flagOutput bytes.Buffer
	fs := flag.NewFlagSet("agent-mux onboard", flag.ContinueOnError)
	fs.SetOutput(&flagOutput)

	dryRun := fs.Bool("dry-run", false, "Explain setup without changing files")

	if err := fs.Parse(normalizeArgs(args)); err != nil {
		if err == flag.ErrHelp {
			emitResult(stdout, map[string]any{
				"kind":  "help",
				"usage": strings.TrimSpace(flagOutput.String()),
			})
			return 0
		}
		emitResult(stdout, buildFailedResult(&types.DispatchSpec{}, "invalid_args", err.Error(), strings.TrimSpace(flagOutput.String())))
		return 2
	}
	if len(fs.Args()) != 0 {
		emitResult(stdout, buildFailedResult(&types.DispatchSpec{}, "invalid_args", "onboard does not accept positional arguments", "Use `agent-mux onboard --dry-run` or `agent-mux onboard`."))
		return 2
	}

	emitResult(stdout, map[string]any{
		"ok":      true,
		"kind":    "onboarding",
		"dry_run": *dryRun,
		"summary": "Package installation only puts agent-mux on PATH. The installing agent should fetch the latest agent-mux skill/reference from the repo, then inspect local profiles, skills, and engine readiness before dispatching.",
		"no_side_effects": []string{
			"does_not_write_profile_files",
			"does_not_write_skill_files",
			"does_not_dispatch_workers",
			"does_not_call_engine_clis",
			"does_not_install_engine_clis",
			"does_not_modify_auth",
		},
		"skill": map[string]any{
			"directory_url":           onboardSkillURL,
			"skill_md_url":            onboardSkillMDURL,
			"first_run_reference_url": onboardFirstRunRefURL,
			"config_reference_url":    onboardConfigRefURL,
			"cli_flags_url":           onboardCliFlagsRefURL,
			"instruction":             "Install or load the latest skill directory from the GitHub repo path supported by the active agent harness. If the harness has no skill installer, read SKILL.md plus the first-run reference into context before dispatching workers.",
		},
		"first_launch": map[string]any{
			"commands": []string{
				"agent-mux config prompts",
				"agent-mux config skills --json",
				"agent-mux config engines --json",
			},
			"safe_probe": "agent-mux preview --engine codex --cwd /repo \"List what you would inspect before dispatching.\"",
		},
		"approval_boundaries": []string{
			"Installing skill/reference material into Codex, Claude, or agent-mux folders is explicit.",
			"Installing or authenticating engine CLIs is explicit.",
			"Writing profile files under ~/.agent-mux/prompts is explicit.",
			"Real dispatch starts only after config inspection or a preview command.",
		},
		"profile_note": "~/.agent-mux/prompts/*.md defines worker identity. `config prompts` shows what is actually installed; an empty roster means profile dispatch will not work until prompt files are added intentionally.",
	})
	return 0
}
