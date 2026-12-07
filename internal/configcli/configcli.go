// Package configcli is the `bearcub config` command line. It drives the
// backend packages (agentconfig, canon, configwrite) and prints results. It
// does not read or write anything itself beyond what those packages do, and
// it never prints file contents from denylisted paths or env var values.
//
// The entrypoint is Run; cmd/bearcub is expected to dispatch `bearcub config ...`
// to it.
package configcli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/1xxalexx1/bearcub/internal/canon"
	"github.com/1xxalexx1/bearcub/internal/configwrite"
)

// Exit codes. Plan and drift use 2 for "changes pending" so scripts can tell
// it apart from an error.
const (
	exitOK      = 0
	exitError   = 1
	exitPending = 2
)

// Env is everything the command touches from the outside. Tests fill it with
// temp directories; the real caller fills it from the user's home and cwd.
type Env struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Home is the user's home directory (absolute).
	Home string
	// ProjectDir is the project root for project-scope files (Claude's
	// .mcp.json). May be empty.
	ProjectDir string
	// CanonRoot is the canonical store, normally $XDG_CONFIG_HOME/bearcub.
	CanonRoot string
	// Now is the clock. configwrite.Apply stamps its own backups, so this is
	// currently unused and kept for callers that need a stable clock.
	Now func() time.Time
	// IsTTY reports whether Stdin is a terminal. Confirmation prompts are
	// refused without --yes when it is false.
	IsTTY bool

	// in is one buffered reader over Stdin for the whole command, so two
	// questions in one run both get their answer.
	in *bufio.Reader
}

const usageText = `usage: bearcub config <command> [args]

  import [--agents claude,codex,vibe,hermes] [--project] [--yes] [--force] [--verbose]
        Read existing agent config into the canonical store. Home files only,
        unless --project also reads the project directory's files (a cloned
        repo: its servers stay project-scoped). Shows what it read and what it
        would save, then asks y/N; --yes saves without asking.
        Refuses to overwrite an existing store unless --force. A forced
        import for some agents keeps the rest of the store; a full forced
        import lists the servers it would remove before the save.
  show [agent] [--verbose]
        Print the canonical store, or the resolved profile for one agent.
  plan [agent...] [--full]
        Show the changes that apply would make. Writes nothing.
        Each diff is capped at 400 lines; --full shows every line.
        Exit 0: no changes. Exit 2: changes pending. Exit 1: error.
  apply [agent...] [--yes]
        Show the changes, ask for confirmation, back up and write them.
  restore --list
        List backups.
  restore <timestamp> [--yes] [--force]
        Put a backup back. A file changed since the apply is refused;
        --force puts back only the lines bearcub wrote, if they are still there.
  drift [agent...]
        Report whether each agent's managed config differs from the store.
        Exit 0: in sync. Exit 2: drift. Exit 1: error.
  trust <name>... [--yes] | trust --all [--yes]
        Trust MCP servers of unknown origin (a store written before scopes
        were recorded). --all trusts every one of them. Names are checked
        first. Shows each server's command, args, URL and env names, then
        asks y/N; --yes trusts without asking. A trusted server is
        user-scoped, so its profiles decide where it is written.
  help
        Show this text.

Agents: claude, codex, vibe, hermes. With no agent names, plan, apply and
drift use all of them.
`

// Run executes one `bearcub config` command. args are the words after
// `bearcub config`. It returns the process exit code.
func Run(ctx context.Context, args []string, env Env) int {
	env = normalize(env)
	if len(args) == 0 {
		fmt.Fprint(env.Stdout, usageText)
		return exitOK
	}
	cmd, rest := args[0], args[1:]
	var code int
	switch cmd {
	case "help", "-h", "--help":
		fmt.Fprint(env.Stdout, usageText)
		return exitOK
	case "import":
		code = cmdImport(ctx, rest, env)
	case "show":
		code = cmdShow(rest, env)
	case "plan":
		code = cmdPlan(rest, env)
	case "apply":
		code = cmdApply(rest, env)
	case "restore":
		code = cmdRestore(rest, env)
	case "drift":
		code = cmdDrift(rest, env)
	case "trust":
		code = cmdTrust(rest, env)
	default:
		fmt.Fprintf(env.Stderr, "bearcub config: unknown command %q\n\n%s", cmd, usageText)
		return exitError
	}
	return code
}

func normalize(env Env) Env {
	if env.Stdin == nil {
		env.Stdin = strings.NewReader("")
	}
	if env.Stdout == nil {
		env.Stdout = io.Discard
	}
	if env.Stderr == nil {
		env.Stderr = io.Discard
	}
	if env.Now == nil {
		env.Now = time.Now
	}
	env.in = bufio.NewReader(env.Stdin)
	return env
}

// newFlagSet makes a FlagSet whose errors go to Stderr and never exit.
func newFlagSet(name string, env Env) *flag.FlagSet {
	fs := flag.NewFlagSet("bearcub config "+name, flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	return fs
}

// parseArgs parses flags that may appear anywhere, so `apply claude --yes`
// works as well as `apply --yes claude`. It returns the positional words.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

// checkPaths makes sure the paths the backend needs are absolute before any
// work starts. The backend checks too, but a clear message is better here.
func checkPaths(env Env, needCanon bool) error {
	if env.Home == "" || !filepath.IsAbs(env.Home) {
		return errors.New("home directory is not set to an absolute path")
	}
	if env.ProjectDir != "" && !filepath.IsAbs(env.ProjectDir) {
		return errors.New("project directory must be absolute")
	}
	if needCanon && (env.CanonRoot == "" || !filepath.IsAbs(env.CanonRoot)) {
		return errors.New("canonical store path is not set to an absolute path")
	}
	return nil
}

// loadStore reads the canonical store. The second result is true when the
// store holds nothing at all (no store has been imported yet).
func loadStore(env Env) (canon.Store, bool, error) {
	if err := checkPaths(env, true); err != nil {
		return canon.Store{}, false, err
	}
	s, err := canon.Load(env.CanonRoot)
	if err != nil {
		return canon.Store{}, false, err
	}
	return s, s.Empty(), nil
}

// requireStore fails with a hint when there is nothing to plan against.
// Planning against an empty store would mean "remove everything bearcub owns".
func requireStore(env Env) (canon.Store, error) {
	s, empty, err := loadStore(env)
	if err != nil {
		return canon.Store{}, err
	}
	if empty {
		return canon.Store{}, fmt.Errorf("no canonical store in %s; run `bearcub config import` first", env.CanonRoot)
	}
	return s, nil
}

// printChanges writes the diffs, conflicts and unsupported notes.
// It returns how many diff lines masking changed in the view.
func printChanges(w io.Writer, cs []configwrite.Change, full bool) int {
	masked := 0
	for _, c := range cs {
		switch c.Kind {
		case configwrite.KindConflict:
			d, n := configwrite.DiffView(c, full)
			masked += n
			fmt.Fprintf(w, "[%s] %s", c.Agent, d)
		case configwrite.KindUnsupported:
			fmt.Fprintf(w, "[%s] note: %s\n", c.Agent, c.Reason)
		default:
			fmt.Fprintf(w, "[%s] %s: %s (%s)\n", c.Agent, c.Kind, displayPath(c), c.Owned)
			d, n := configwrite.DiffView(c, full)
			masked += n
			if d != "" {
				io.WriteString(w, d)
				if !strings.HasSuffix(d, "\n") {
					io.WriteString(w, "\n")
				}
			}
		}
	}
	return masked
}

// printMaskedNote says how many lines the view masked. Masking hides lines by
// key name and token shape. Lines with secret-shaped text are refused at
// apply, so the masked lines can be written as they are; the note says so.
func printMaskedNote(w io.Writer, n int) {
	if n > 0 {
		fmt.Fprintf(w, "%d lines masked in this view; the written content is unmasked.\n", n)
	}
}

// displayPath shows a path, but never a home-relative one as an absolute
// path, since the output is pasted around.
func displayPath(c configwrite.Change) string {
	if c.Path == "" {
		return "(no path)"
	}
	return c.Path
}

// confirm asks a yes/no question on Stdin. Only "y" or "yes" is a yes.
func confirm(env Env, question string) bool {
	fmt.Fprint(env.Stdout, question+" [y/N] ")
	reader := env.in
	if reader == nil {
		reader = bufio.NewReader(env.Stdin)
	}
	line, _ := reader.ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

func fail(env Env, format string, a ...any) int {
	fmt.Fprintf(env.Stderr, "bearcub config: "+format+"\n", a...)
	return exitError
}

// resolveAgents validates agent names. An empty list means all agents.
func resolveAgents(names []string) ([]string, error) { return configwrite.ParseAgents(names) }

// buildPlan runs configwrite.Plan for each agent, after checking the paths.
func buildPlan(env Env, store canon.Store, agents []string) ([]configwrite.Change, error) {
	if err := checkPaths(env, false); err != nil {
		return nil, err
	}
	return configwrite.PlanAgents(store, agents, env.Home, env.ProjectDir)
}

// backupRoot is where configwrite keeps backups.
func backupRoot(env Env) string { return configwrite.BackupRoot(env.CanonRoot) }

// listBackups returns the backup timestamps, sorted oldest first.
func listBackups(env Env) ([]string, error) { return configwrite.ListBackups(backupRoot(env)) }

func splitChanges(cs []configwrite.Change) (act, conflicts, notes []configwrite.Change) {
	return configwrite.SplitChanges(cs)
}

func countFiles(cs []configwrite.Change) int { return configwrite.CountFiles(cs) }
