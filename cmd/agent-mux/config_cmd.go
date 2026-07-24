package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/buildoak/agent-mux/internal/config"
)

// runConfigCommand is the entry point for `agent-mux config [subcommand]`.
func runConfigCommand(args []string, stdout io.Writer) int {
	sub, rest := splitConfigSub(args)
	switch sub {
	case "engines":
		return runConfigEngines(rest, stdout)
	case "skills":
		return runConfigSkills(rest, stdout)
	case "prompts":
		return runConfigPrompts(rest, stdout)
	default:
		return runConfigRoot(args, stdout)
	}
}

// splitConfigSub extracts the first positional arg if it matches a known
// config subcommand, otherwise returns "" and the original args.
func splitConfigSub(args []string) (string, []string) {
	if len(args) == 0 {
		return "", nil
	}
	switch args[0] {
	case "engines", "skills", "prompts":
		return args[0], args[1:]
	default:
		return "", args
	}
}

// --- agent-mux config (root) ---

func runConfigRoot(args []string, stdout io.Writer) int {
	var flagOutput bytes.Buffer
	fs := flag.NewFlagSet("agent-mux config", flag.ContinueOnError)
	fs.SetOutput(&flagOutput)

	var cwd string
	fs.StringVar(&cwd, "cwd", "", "Working directory for discovery")

	if err := fs.Parse(normalizeArgs(args)); err != nil {
		return handleLifecycleParseError(stdout, &flagOutput, err)
	}

	effectiveCwd := cwd
	if effectiveCwd == "" {
		effectiveCwd, _ = os.Getwd()
	}

	// Emit a summary of hardcoded defaults + env overrides.
	writeCompactJSON(stdout, map[string]any{
		"kind": "config_summary",
		"defaults": map[string]any{
			"effort":                     "high",
			"timeout_sec":                config.DefaultTimeoutSec,
			"grace_sec":                  "timeout_sec * 0.5 (proportional)",
			"convergence_checkpoint_sec": 0,
			"max_depth":                  config.MaxDepth(),
			"permission_mode":            config.PermissionMode(),
		},
		"liveness": map[string]any{
			"heartbeat_interval_sec": config.HeartbeatIntervalSec(),
		},
		"engines": config.RuntimeEngineCapabilityMatrix(),
		"models":  config.ModelsWithCodexState(config.CodexModels()),
	})
	return 0
}

// --- agent-mux config engines ---

func runConfigEngines(args []string, stdout io.Writer) int {
	var flagOutput bytes.Buffer
	fs := flag.NewFlagSet("agent-mux config engines", flag.ContinueOnError)
	fs.SetOutput(&flagOutput)

	var jsonOutput bool
	var refreshModels bool
	var refreshEngine string
	fs.BoolVar(&jsonOutput, "json", false, "Emit JSON array")
	fs.BoolVar(&refreshModels, "refresh-models", false, "Refresh model cache for a dynamic engine")
	fs.StringVar(&refreshEngine, "engine", "", "Engine to refresh with --refresh-models: agy or grok")

	if err := fs.Parse(normalizeArgs(args)); err != nil {
		return handleLifecycleParseError(stdout, &flagOutput, err)
	}

	engines := config.RuntimeEngineCapabilityMatrix()
	exitCode := 0
	if refreshModels {
		agyState := config.CachedAgyModelState()
		grokState := config.CachedGrokModelState()
		switch refreshEngine {
		case "", "agy":
			state, err := config.RefreshAgyModelCache()
			if err != nil {
				exitCode = 1
			}
			agyState = state
		case "grok":
			state, err := config.RefreshGrokModelCache()
			if err != nil {
				exitCode = 1
			}
			grokState = state
		default:
			fmt.Fprintf(stdout, "Unknown refresh engine %q. Use agy or grok.\n", refreshEngine)
			return 1
		}
		engines = config.RuntimeEngineCapabilityMatrixWithModelStates(agyState, grokState)
	}
	if jsonOutput {
		writeCompactJSON(stdout, engines)
		return exitCode
	}

	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ENGINE\tMODELS\tMODEL_SOURCE\tMODEL_STATUS\tRESUME\tSTEER\tEVENTS\tACTIVITY\tTOKENS\tCOST\tARTIFACTS\tMULTIMODAL\tIMAGE\tNOTES")
	for _, e := range engines {
		fmt.Fprintf(
			tw,
			"%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			e.Engine,
			strings.Join(e.Models, ", "),
			e.ModelSource,
			e.ModelStatus,
			yesNo(e.SupportsResume),
			e.SteerSemantics,
			yesNo(e.EventStream),
			yesNo(e.ActivityTracking),
			yesNo(e.TokenUsage),
			yesNo(e.CostUsage),
			yesNo(e.ArtifactScan),
			yesNo(e.MultimodalInput),
			yesNo(e.ImageGeneration),
			e.Notes,
		)
	}
	_ = tw.Flush()
	return exitCode
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

// --- agent-mux config skills ---

func runConfigSkills(args []string, stdout io.Writer) int {
	var flagOutput bytes.Buffer
	fs := flag.NewFlagSet("agent-mux config skills", flag.ContinueOnError)
	fs.SetOutput(&flagOutput)

	var cwd string
	var jsonOutput bool
	fs.StringVar(&cwd, "cwd", "", "Working directory for skill discovery")
	fs.BoolVar(&jsonOutput, "json", false, "Emit JSON array")

	if err := fs.Parse(normalizeArgs(args)); err != nil {
		return handleLifecycleParseError(stdout, &flagOutput, err)
	}

	effectiveCwd := cwd
	if effectiveCwd == "" {
		effectiveCwd, _ = os.Getwd()
	}

	skills := config.DiscoverSkills(effectiveCwd)

	if jsonOutput {
		writeCompactJSON(stdout, skills)
		return 0
	}

	if len(skills) == 0 {
		fmt.Fprintln(stdout, "No skills found.")
		return 0
	}

	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tPATH\tSOURCE")
	for _, s := range skills {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", s.Name, s.Path, s.Source)
	}
	_ = tw.Flush()
	return 0
}

// --- agent-mux config prompts ---

func runConfigPrompts(args []string, stdout io.Writer) int {
	var flagOutput bytes.Buffer
	fs := flag.NewFlagSet("agent-mux config prompts", flag.ContinueOnError)
	fs.SetOutput(&flagOutput)

	var jsonOutput bool
	fs.BoolVar(&jsonOutput, "json", false, "Emit JSON array")

	if err := fs.Parse(normalizeArgs(args)); err != nil {
		return handleLifecycleParseError(stdout, &flagOutput, err)
	}

	prompts := config.DiscoverPromptFiles()

	if jsonOutput {
		writeCompactJSON(stdout, prompts)
		return 0
	}

	if len(prompts) == 0 {
		fmt.Fprintln(stdout, "No prompt files found.")
		return 0
	}

	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tENGINE\tMODEL\tEFFORT\tTIMEOUT\tGRACE\tCHECKPOINT\tDESCRIPTION")
	for _, p := range prompts {
		timeout := ""
		if p.Timeout > 0 {
			timeout = fmt.Sprintf("%d", p.Timeout)
		}
		grace := ""
		if p.Grace > 0 {
			grace = fmt.Sprintf("%d", p.Grace)
		}
		checkpoint := ""
		if p.ConvergenceCheckpoint > 0 {
			checkpoint = fmt.Sprintf("%d", p.ConvergenceCheckpoint)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", p.Name, p.Engine, p.Model, p.Effort, timeout, grace, checkpoint, p.Description)
	}
	_ = tw.Flush()
	return 0
}
