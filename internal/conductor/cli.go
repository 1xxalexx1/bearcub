//go:build unix

// The `bearcub conductor` command line: setup, show, plan, run and status.
// This file wires the pure config, adapter and planner code to the real
// world (config files, git, agent detection) and prints. The run and status
// commands drive the runner in runner.go.

package conductor

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/safefile"
)

// Exit codes.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

const usageText = `usage: bearcub conductor <command> [args]

  setup [--project]
        The interactive wizard: for each role pick a harness from the
        detected agents, a model and a thinking level, then fallbacks and,
        for the reviewer, a panel. Anything can be skipped (role disabled).
        Writes the user config, or the project config with --project; never
        overwrites without showing a diff and asking (a changing file is
        backed up beside it as <file>.bak).
  show
        Print the effective merged configuration (user file, then the
        project file per key).
  plan <spec-name|path>
        Dry run: the run directory, branch and worktree, the role chain with
        fallbacks and panel, the exact argv of every step, and the adapter
        caveats. Starts nothing, creates nothing.
  run <spec-name|path> [--dry-run]
        Run the spec: create a worktree and branch conductor/<spec-name>
        (refusing a dirty or missing repo), run the primary with fallbacks,
        then the reviewer and its panel, and write the run directory
        (<project>/.bearcub/runs/<spec>-<timestamp>/): logs, review.md,
        opinions/, summary.md, state.json. Never pushes, never merges, never
        touches remotes. --dry-run prints the plan instead.
  status
        List the runs in this project and their state.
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
	// Harnesses describes the agents that may run as a harness: names,
	// missing binaries, start commands and limit families. nil means no
	// detection is available.
	Harnesses func(ctx context.Context) Harnesses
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
	case "setup":
		return runSetupCmd(ctx, args[1:], env)
	case "run":
		return runRunCmd(ctx, args[1:], env)
	case "status":
		return runStatusCmd(ctx, args[1:], env)
	default:
		fmt.Fprintf(env.Stderr, "bearcub conductor: unknown command %q\n", args[0])
		fmt.Fprint(env.Stderr, usageText)
		return exitUsage
	}
}

// root is the project root: the git root of the working directory, falling
// back to the working directory itself outside a repository.
func (env Env) root() string {
	root, err := env.Git.Root(env.Cwd)
	if err != nil {
		return env.Cwd
	}
	return root
}

// load reads the user and project config and returns the merged, effective
// configuration, with the project root it was read against.
func (env Env) load(ctx context.Context) (Config, string, error) {
	root := env.root()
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
		if err := cfg.Validate(env.Harnesses(ctx).Known); err != nil {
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
	h := env.Harnesses(ctx)
	plan, err := NewPlan(cfg, root, spec, prompts, h)
	if err != nil {
		fmt.Fprintln(env.Stderr, "bearcub conductor:", err)
		return exitError
	}
	plan.addHarnessWarnings(h.Missing)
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

// runSetupCmd runs `bearcub conductor setup [--project]`: the interactive
// wizard (plain prompts, no TUI). It writes the user config, or the project
// config with --project, and never overwrites without showing a diff and
// asking.
func runSetupCmd(ctx context.Context, args []string, env Env) int {
	fs := flag.NewFlagSet("bearcub conductor setup", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	fs.Usage = func() { fmt.Fprintln(env.Stderr, "usage: bearcub conductor setup [--project]") }
	project := fs.Bool("project", false, "write the project config (<project>/.bearcub/conductor.toml) instead of the user config")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(env.Stderr, "usage: bearcub conductor setup [--project]")
		return exitUsage
	}
	root := env.root()
	target := env.UserPath
	if *project {
		target = ProjectPath(root)
	}
	if target == "" {
		p, err := DefaultUserPath()
		if err != nil {
			fmt.Fprintln(env.Stderr, "bearcub conductor:", err)
			return exitError
		}
		target = p
	}
	existing := ""
	if data, err := safefile.ReadFile(target); err == nil {
		existing = string(data)
	} else if !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(env.Stderr, "bearcub conductor: cannot read %s: %v\n", target, err)
		return exitError
	}
	existingCfg := Defaults()
	if existing != "" {
		if cfg, err := Parse(existing); err == nil {
			existingCfg = cfg
		} else {
			fmt.Fprintf(env.Stderr, "bearcub conductor: the existing config does not parse (%v); its values are not offered as defaults\n", err)
		}
	}
	if env.Harnesses == nil {
		fmt.Fprintln(env.Stderr, "bearcub conductor: agent detection is not available")
		return exitError
	}
	h := env.Harnesses(ctx)
	w := Wizard{
		In:       bufio.NewReader(env.Stdin),
		Out:      env.Stdout,
		Detected: wizardDetected(h.Known, h.Missing),
		Existing: existingCfg,
	}
	err := w.Run(target, existing, func(content []byte) error {
		return writeConfigFile(target, existing, content)
	})
	if err != nil {
		fmt.Fprintln(env.Stderr, "bearcub conductor:", err)
		return exitError
	}
	return exitOK
}

// runRunCmd runs `bearcub conductor run <spec> [--dry-run]`. --dry-run prints
// the plan and starts nothing. A run refuses a dirty or missing repo, cuts a
// worktree and branch, runs the primary with fallbacks, then the reviewer
// and its panel, and writes the run directory. It never pushes, never
// merges, never touches remotes.
func runRunCmd(ctx context.Context, args []string, env Env) int {
	fs := flag.NewFlagSet("bearcub conductor run", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	fs.Usage = func() { fmt.Fprintln(env.Stderr, "usage: bearcub conductor run <spec-name|path> [--dry-run]") }
	dryRun := fs.Bool("dry-run", false, "print the plan and start nothing")
	if err := fs.Parse(flagFirst(args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(env.Stderr, "usage: bearcub conductor run <spec-name|path> [--dry-run]")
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
	if env.Harnesses == nil {
		fmt.Fprintln(env.Stderr, "bearcub conductor: agent detection is not available")
		return exitError
	}
	h := env.Harnesses(ctx)
	pattern := filepath.Join(RunsDir(root), spec.Name+"-<timestamp>")
	if *dryRun {
		prompts := BuildPrompts(cfg, spec, BranchName(spec.Name), WorktreeDir(root, spec.Name), pattern, "", string(content))
		plan, err := NewPlan(cfg, root, spec, prompts, h)
		if err != nil {
			fmt.Fprintln(env.Stderr, "bearcub conductor:", err)
			return exitError
		}
		plan.addHarnessWarnings(h.Missing)
		fmt.Fprint(env.Stdout, plan.Render())
		return exitOK
	}
	r := Runner{
		Git:         env.Git,
		Start:       ExecStarter{},
		DetectLimit: detectLimitFunc(h, resumeCfg()),
		Now:         env.Now,
		Out:         env.Stdout,
	}
	if err := r.Run(ctx, cfg, root, spec, string(content), h); err != nil {
		fmt.Fprintln(env.Stderr, "bearcub conductor:", err)
		return exitError
	}
	return exitOK
}

// flagFirst moves flag arguments before the positional ones, so
// `run <spec> --dry-run` parses like `run --dry-run <spec>`.
func flagFirst(args []string) []string {
	var flags, rest []string
	for _, a := range args {
		if len(a) > 1 && strings.HasPrefix(a, "-") {
			flags = append(flags, a)
		} else {
			rest = append(rest, a)
		}
	}
	return append(flags, rest...)
}

// runStatusCmd runs `bearcub conductor status`: the run directories of this
// project and their state.
func runStatusCmd(ctx context.Context, args []string, env Env) int {
	if len(args) != 0 {
		fmt.Fprintln(env.Stderr, "usage: bearcub conductor status")
		return exitUsage
	}
	runs, err := ListRuns(RunsDir(env.root()))
	if err != nil {
		fmt.Fprintln(env.Stderr, "bearcub conductor: cannot list runs:", err)
		return exitError
	}
	fmt.Fprint(env.Stdout, RenderRuns(runs))
	return exitOK
}

// resumeCfg reads the [resume] section for the limit detector. A broken or
// missing config falls back to the built-in detectors.
func resumeCfg() resume.Config {
	cfg, err := resume.LoadDefault()
	if err != nil {
		return resume.Defaults()
	}
	return cfg
}

// detectLimitFunc wires internal/resume's limit detection to the runner: the
// harness's family picks the built-in detectors (a custom agent's family, or
// its own name), and the harness name itself is offered to the config's
// extra patterns.
func detectLimitFunc(h Harnesses, cfg resume.Config) func(harness, text string, now time.Time) (string, bool) {
	return func(harness, text string, now time.Time) (string, bool) {
		family := h.Family[harness]
		if family == "" {
			family = harness
		}
		hit, ok := cfg.Detect(family, text, now, harness)
		if !ok {
			return "", false
		}
		return strings.TrimSpace(hit.Phrase), true
	}
}

// writeConfigFile backs up a changing existing file beside it (<path>.bak,
// the previous backup is replaced), creates parent directories and writes
// the new content atomically with mode 0600.
func writeConfigFile(path, existing string, content []byte) error {
	if existing != "" && existing != string(content) {
		if err := os.WriteFile(path+".bak", []byte(existing), 0o600); err != nil {
			return fmt.Errorf("conductor: could not back up %s: %w", path, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".bearcub-tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// DetectHarnesses describes the agents usable as a harness: every built-in
// (installed or not, so a name that is merely missing stays a valid fallback
// target) plus the [[agent]] custom names, each with its start command and
// its limit-detection family, with the missing binaries flagged. It never
// reads agent config beyond config.toml's [[agent]] tables.
func DetectHarnesses(ctx context.Context) Harnesses {
	h := Harnesses{
		Known:   map[string]bool{},
		Missing: map[string]bool{},
		Command: map[string]Command{},
		Family:  map[string]string{},
	}
	for _, a := range agents.NewDetector().Detect(ctx) {
		h.Known[a.Name] = true
		h.Family[a.Name] = a.Name
		bin := a.Path
		if bin == "" {
			bin = a.Binary
		}
		h.Command[a.Name] = Command{Binary: bin, Args: a.Args}
		if !a.Found {
			h.Missing[a.Name] = true
		}
	}
	custom, _ := agents.LoadCustomDefault()
	for _, spec := range custom {
		h.Known[spec.Name] = true
		h.Command[spec.Name] = Command{Binary: spec.Binary, Args: spec.Args}
		family := spec.Family
		if family == "" {
			family = spec.Name
		}
		h.Family[spec.Name] = family
		if _, err := exec.LookPath(spec.Binary); err != nil {
			h.Missing[spec.Name] = true
		}
	}
	return h
}

// execLookPath is exec.LookPath, kept as a variable seam for nothing at all:
// tests cover DetectHarnesses through its output only.
var execLookPath = exec.LookPath
