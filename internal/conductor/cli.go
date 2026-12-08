//go:build unix

// The `bearcub conductor` command line: setup, show, plan, run and status.
// This file wires the pure config, adapter and planner code to the real
// world (config files, git, agent detection) and prints. The run and status
// commands drive the runner in runner.go.

package conductor

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/safefile"
)

// Exit codes.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

const usageText = `usage: bearcub conductor <command> [args]

  show
        Print the effective merged configuration (user file, then the
        project file per key).
  plan <spec-name|path>
        Dry run: the run directory, branch and worktree, the role chain with
        fallbacks and panel, the exact argv of every step, and the adapter
        caveats. Starts nothing, creates nothing.
  help
        Show this text.

Specs live in <project>/specs/<name>/spec.md (specs_dir in the config
changes that). The user config is ~/.config/bearcub/conductor.toml; the
project config is <project>/.bearcub/conductor.toml and overrides per key.
`

// Env is everything the command line touches from the outside world. Tests
// fill every field; cmd/bearcub fills them from the real home, cwd and PATH.
type Env struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Cwd is the working directory.
	Cwd string
	// UserPath is the user config file (empty: DefaultUserPath).
	UserPath string
	// Git runs git. The conductor never pushes, merges or touches remotes.
	Git Git
	// Harnesses returns the agent names that may run as a harness (detected
	// built-ins and [[agent]] custom names) and the subset whose binary is
	// not installed. nil means no detection is available.
	Harnesses func(ctx context.Context) (known, missing map[string]bool)
	// Now is the clock.
	Now func() time.Time
}

// Run executes one `bearcub conductor` command. args are the words after
// `bearcub conductor`. It returns the process exit code.
func Run(ctx context.Context, args []string, env Env) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(env.Stdout, usageText)
		if len(args) == 0 {
			return exitUsage
		}
		return exitOK
	}
	switch args[0] {
	case "show":
		return runShow(ctx, args[1:], env)
	case "plan":
		return runPlan(ctx, args[1:], env)
	default:
		fmt.Fprintf(env.Stderr, "bearcub conductor: unknown command %q\n", args[0])
		fmt.Fprint(env.Stderr, usageText)
		return exitUsage
	}
}

// load reads the user and project config and returns the merged, effective
// configuration. The project file lives under the project root, which is the
// git root of the working directory, falling back to the directory itself.
func (env Env) load(ctx context.Context) (Config, string, error) {
	root, repoErr := env.Git.Root(env.Cwd)
	if repoErr != nil {
		root = env.Cwd
	}
	userPath := env.UserPath
	if userPath == "" {
		p, err := DefaultUserPath()
		if err != nil {
			return Defaults(), root, err
		}
		userPath = p
	}
	cfg, err := Load(userPath, ProjectPath(root))
	if err != nil {
		return Defaults(), root, err
	}
	return cfg, root, nil
}

// runShow prints the effective merged configuration and its validation
// problems (an invalid config still prints, so the user can see what is set).
func runShow(ctx context.Context, args []string, env Env) int {
	if len(args) != 0 {
		fmt.Fprintln(env.Stderr, "usage: bearcub conductor show")
		return exitUsage
	}
	cfg, _, err := env.load(ctx)
	if err != nil {
		fmt.Fprintln(env.Stderr, "bearcub conductor:", err)
		return exitError
	}
	if env.Harnesses != nil {
		known, _ := env.Harnesses(ctx)
		if err := cfg.Validate(known); err != nil {
			fmt.Fprintln(env.Stderr, "bearcub conductor:", err)
			fmt.Fprint(env.Stdout, cfg.TOML())
			return exitError
		}
	}
	fmt.Fprint(env.Stdout, cfg.TOML())
	return exitOK
}

// runPlan prints the dry run for one spec. It starts nothing and creates
// nothing: no worktree, no run directory, no process.
func runPlan(ctx context.Context, args []string, env Env) int {
	fs := flag.NewFlagSet("bearcub conductor plan", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	fs.Usage = func() { fmt.Fprintln(env.Stderr, "usage: bearcub conductor plan <spec-name|path>") }
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(env.Stderr, "usage: bearcub conductor plan <spec-name|path>")
		return exitUsage
	}
	cfg, root, err := env.load(ctx)
	if err != nil {
		fmt.Fprintln(env.Stderr, "bearcub conductor:", err)
		return exitError
	}
	spec, err := ResolveSpec(cfg, root, fs.Arg(0))
	if err != nil {
		fmt.Fprintln(env.Stderr, "bearcub conductor:", err)
		return exitError
	}
	content, err := safefile.ReadFile(spec.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(env.Stderr, "bearcub conductor: no spec at %s\n", spec.Path)
		} else {
			fmt.Fprintf(env.Stderr, "bearcub conductor: cannot read the spec: %v\n", err)
		}
		return exitError
	}
	prompts := BuildPrompts(cfg, spec, BranchName(spec.Name), WorktreeDir(root, spec.Name),
		filepath.Join(RunsDir(root), spec.Name+"-<timestamp>"), "", string(content))
	if env.Harnesses == nil {
		fmt.Fprintln(env.Stderr, "bearcub conductor: agent detection is not available")
		return exitError
	}
	known, missing := env.Harnesses(ctx)
	plan, err := NewPlan(cfg, root, spec, prompts, known)
	if err != nil {
		fmt.Fprintln(env.Stderr, "bearcub conductor:", err)
		return exitError
	}
	plan.addHarnessWarnings(missing)
	fmt.Fprint(env.Stdout, plan.Render())
	return exitOK
}

// addHarnessWarnings notes every step whose harness binary is not installed
// (still valid as a fallback target: the run moves on to the next entry).
func (p *Plan) addHarnessWarnings(missing map[string]bool) {
	seen := map[string]bool{}
	for _, s := range p.Steps {
		if missing[s.Entry.Harness] && !seen[s.Entry.Harness] {
			seen[s.Entry.Harness] = true
			p.Warnings = append(p.Warnings, fmt.Sprintf("harness %q is not installed; a step using it cannot start and falls through to the next entry", s.Entry.Harness))
		}
	}
	for _, e := range p.Subagent {
		if missing[e.Harness] && !seen[e.Harness] {
			seen[e.Harness] = true
			p.Warnings = append(p.Warnings, fmt.Sprintf("harness %q is not installed", e.Harness))
		}
	}
}

// DetectHarnesses returns the agent names usable as a harness: every detected
// built-in (installed or not, so a name that is merely missing stays a valid
// fallback target) plus the [[agent]] custom names, with the missing ones
// flagged. It never reads agent config beyond config.toml's [[agent]] tables.
func DetectHarnesses(ctx context.Context) (known, missing map[string]bool) {
	known = map[string]bool{}
	missing = map[string]bool{}
	for _, spec := range agents.Registry {
		known[spec.Name] = true
	}
	for _, a := range agents.NewDetector().Detect(ctx) {
		if !a.Found {
			missing[a.Name] = true
		}
	}
	custom, _ := agents.LoadCustomDefault()
	for _, spec := range custom {
		known[spec.Name] = true
		if _, err := exec.LookPath(spec.Binary); err != nil {
			missing[spec.Name] = true
		}
	}
	return known, missing
}

// execLookPath is exec.LookPath, kept as a variable seam for nothing at all:
// tests cover DetectHarnesses through its output only.
var execLookPath = exec.LookPath
