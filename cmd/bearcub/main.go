//go:build unix

// Command bearcub is a terminal UI for the coding agents installed on this machine.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/canon"
	"github.com/1xxalexx1/bearcub/internal/conductor"
	"github.com/1xxalexx1/bearcub/internal/configcli"
	"github.com/1xxalexx1/bearcub/internal/doctor"
	"github.com/1xxalexx1/bearcub/internal/keycli"
	"github.com/1xxalexx1/bearcub/internal/limitcli"
	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/secrets"
	"github.com/1xxalexx1/bearcub/internal/ui"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

const usageText = `usage: bearcub [flags]
       bearcub config <command> [args]
       bearcub key <command> [args]
       bearcub doctor [--json]
       bearcub layout list|show NAME|delete NAME
       bearcub limit-check --agent NAME [--mode pty|message|error] [FILE]
       bearcub version

Flags:
  --fresh     ignore the saved layout for this directory; the saved file is
              then not overwritten on quit
  --layout NAME  start with the named layout instead of this directory's saved
              one (not with --fresh); the directory's file is still saved on quit
  --version   print the bearcub version and the Go version, then exit
              (same as bearcub version)
  -h, --help  show this help

Config (the canonical store in $XDG_CONFIG_HOME/bearcub, default ~/.config/bearcub):
  bearcub config import [--agents claude,codex,vibe,hermes] [--force] [--verbose]
  bearcub config show [agent] [--verbose]
  bearcub config plan [agent...]
  bearcub config apply [agent...] [--yes]
  bearcub config restore --list | <timestamp> [--yes]
  bearcub config drift [agent...]
  bearcub config help

API keys for provider presets (values are never printed in full):
  bearcub key list
  bearcub key set <preset>            (key read from stdin: bearcub key set openrouter < keyfile)
  bearcub key delete <preset> [--yes]
  bearcub key test <preset>
  bearcub key help

Setup check (read-only; exits 1 when a check fails):
  bearcub doctor [--json]   agents, terminal, keyring, config files, notify, layouts

Limit test (reads captured text, launches nothing, types nothing):
  bearcub limit-check --agent NAME [--mode pty|message|error] [--now RFC3339]
                    [--verbose] [--exit-code] [FILE]   (stdin when FILE is omitted)

Agent orchestration (one spec through primary, reviewer and panel):
  bearcub conductor setup [--project]
  bearcub conductor show
  bearcub conductor plan <spec-name|path>
  bearcub conductor run <spec-name|path> [--dry-run]
  bearcub conductor status

Run "bearcub config help" or "bearcub key help" for details.
`

func main() {
	if code, handled := dispatch(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	os.Exit(runTUI(os.Args[1:]))
}

// dispatch handles the non-TUI entry points: `config ...`, `key ...` and help.
// It reports handled false for anything else, which means the TUI should start.
func dispatch(args []string, in io.Reader, out, errw io.Writer) (code int, handled bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "config":
		return configMain(args[1:], in, out, errw), true
	case "key":
		return keyMain(args[1:], in, out, errw), true
	case "doctor":
		return doctorMain(args[1:], out, errw), true
	case "layout":
		return layoutMain(args[1:], out, errw), true
	case "limit-check":
		return limitCheckMain(args[1:], in, out, errw), true
	case "conductor":
		return conductorMain(args[1:], in, out, errw), true
	case "version", "-version", "--version":
		if err := printVersion(out); err != nil {
			fmt.Fprintln(errw, "bearcub:", err)
			return 1, true
		}
		return 0, true
	case "-h", "-help", "--help":
		fmt.Fprint(out, usageText)
		return 0, true
	}
	return 0, false
}

// configMain runs `bearcub config ...`. It fills the environment from the real
// home, working directory and XDG_CONFIG_HOME, and never starts the TUI.
func configMain(args []string, in io.Reader, out, errw io.Writer) int {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "" // configcli reports this for the commands that need it
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(errw, "bearcub:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return configcli.Run(ctx, args, configcli.Env{
		Stdin:      in,
		Stdout:     out,
		Stderr:     errw,
		Home:       home,
		ProjectDir: cwd,
		CanonRoot:  canonRoot(home),
		Now:        time.Now,
		IsTTY:      isTerminal(in),
	})
}

// keyMain runs `bearcub key ...`. It uses the real OS keyring and the presets
// file under XDG_CONFIG_HOME, and never starts the TUI.
func keyMain(args []string, in io.Reader, out, errw io.Writer) int {
	path, err := presets.DefaultPath()
	if err != nil {
		fmt.Fprintln(errw, "bearcub:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	env := keycli.Env{
		Stdin:       in,
		Stdout:      out,
		Stderr:      errw,
		PresetsPath: path,
		Store:       secrets.Keyring{},
		Environ:     os.Environ(),
	}
	if fd, ok := terminalFd(in); ok {
		env.IsTTY = true
		env.ReadHidden = func() ([]byte, error) { return keycli.ReadHidden(fd) }
	}
	return keycli.Run(ctx, args, env)
}

// doctorMain runs `bearcub doctor [--json]`. It only reads: no file is written
// and no secret is read (see internal/doctor). It never starts the TUI.
func doctorMain(args []string, out, errw io.Writer) int {
	fs := flag.NewFlagSet("bearcub doctor", flag.ContinueOnError)
	fs.SetOutput(errw)
	fs.Usage = func() { fmt.Fprint(errw, "usage: bearcub doctor [--json]\n") }
	asJSON := fs.Bool("json", false, "print the checks as JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(errw, "bearcub doctor: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(errw, "bearcub:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	denv := doctor.DefaultEnv(out, cwd)
	denv.Version = versionString()
	rep := doctor.Run(ctx, denv)
	var werr error
	if *asJSON {
		werr = rep.WriteJSON(out)
	} else {
		werr = rep.Render(out)
	}
	if werr != nil {
		fmt.Fprintln(errw, "bearcub:", werr)
		return 1
	}
	return rep.ExitCode()
}

// limitCheckMain runs `bearcub limit-check ...`. It reads the [resume] section and
// the [[agent]] entries of the real config.toml, and never starts an agent or the TUI.
func limitCheckMain(args []string, in io.Reader, out, errw io.Writer) int {
	cfg, cfgErr := resume.LoadDefault()
	custom, customErr := agents.LoadCustomDefault()
	return limitcli.Run(args, limitcli.Env{
		Stdin:     in,
		Stdout:    out,
		Stderr:    errw,
		Config:    cfg,
		ConfigErr: cfgErr,
		Custom:    custom,
		CustomErr: customErr,
		Now:       time.Now,
	})
}

// conductorMain runs `bearcub conductor ...`. It reads the user and project
// conductor.toml, resolves the project root through git, and never starts the
// TUI. show and plan start no agent; run starts the configured CLIs.
func conductorMain(args []string, in io.Reader, out, errw io.Writer) int {
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(errw, "bearcub:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return conductor.Run(ctx, args, conductor.Env{
		Stdin:     in,
		Stdout:    out,
		Stderr:    errw,
		Cwd:       cwd,
		Git:       conductor.RealGit{},
		Harnesses: conductor.DetectHarnesses,
		Now:       time.Now,
	})
}

// canonRoot is $XDG_CONFIG_HOME/bearcub when XDG_CONFIG_HOME is absolute, else
// ~/.config/bearcub. An empty home yields "", which configcli rejects.
func canonRoot(home string) string { return canon.DefaultRoot(home) }

// terminalFd returns the file descriptor of in and whether it is a terminal.
// A pipe, a redirected file or a non-file reader is not a terminal.
func terminalFd(in io.Reader) (int, bool) {
	f, ok := in.(*os.File)
	if !ok {
		return 0, false
	}
	fd := int(f.Fd())
	return fd, term.IsTerminal(fd)
}

// isTerminal reports whether in is a terminal.
func isTerminal(in io.Reader) bool {
	_, ok := terminalFd(in)
	return ok
}

// runTUI starts the terminal UI. args are the words after the program name.
func runTUI(args []string) int {
	fs := flag.NewFlagSet("bearcub", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usageText) }
	fresh := fs.Bool("fresh", false, "ignore the saved layout for this directory; the saved file is then not overwritten on quit")
	layoutName := fs.String("layout", "", "start with the named layout (see bearcub layout list) instead of this directory's saved one")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "bearcub:", err)
		return 1
	}
	var lay []workspace.Tab
	layoutGiven := false
	fs.Visit(func(f *flag.Flag) { layoutGiven = layoutGiven || f.Name == "layout" })
	if layoutGiven {
		lay, err = startLayout(*layoutName, *fresh)
		if err != nil {
			return reportStartErr(err)
		}
	}
	var m ui.Model
	var warn error
	if lay != nil {
		m, warn = buildLayoutModel(agents.NewDetector(), cwd, lay)
		if warn != nil {
			fmt.Fprintln(os.Stderr, "bearcub: the layout is not saved on quit:", printable(warn))
		}
	} else {
		m, warn = buildModel(agents.NewDetector(), *fresh, cwd)
	}
	if warn != nil && lay == nil {
		fmt.Fprintln(os.Stderr, "bearcub: starting with one picker tab:", printable(warn))
	}
	p := tea.NewProgram(m, programOptions(m.MouseOn(), m.FocusTrackingOn())...)
	stopSignals := forwardSignals(p)
	final, err := p.Run()
	stopSignals()
	if err != nil {
		fmt.Fprintln(os.Stderr, "bearcub:", err)
		return 1
	}
	fm, ok := final.(ui.Model)
	if ok && fm.SaveErr() != nil {
		fmt.Fprintln(os.Stderr, "bearcub: could not save the layout:", printable(fm.SaveErr()))
		return 1
	}
	if ok && fm.TermSignal() != 0 {
		// A signal quit exits with the shell's status for that signal.
		return 128 + int(fm.TermSignal())
	}
	return 0
}

// programOptions returns the Bubble Tea options for the TUI. Bubble Tea's own
// signal handler is off: forwardSignals (signals.go) gets SIGINT, SIGTERM and
// SIGHUP instead. Mouse selects cell
// motion: clicks, wheel and drags with a button held. Turning it on stops the
// terminal's own selection; shift-drag still selects. Focus asks the terminal
// for focus reports (tea.FocusMsg, tea.BlurMsg); a terminal without them never
// sends any.
func programOptions(mouse, focus bool) []tea.ProgramOption {
	opts := []tea.ProgramOption{tea.WithAltScreen(), tea.WithoutSignalHandler()}
	if mouse {
		opts = append(opts, tea.WithMouseCellMotion())
	}
	if focus {
		opts = append(opts, tea.WithReportFocus())
	}
	return opts
}

// buildModel returns the model for the directory cwd. Unless fresh is set, it
// restores the saved layout and saves the layout again on quit. A file that
// cannot be read (malformed) is replaced on quit; a file that belongs to
// another directory is left alone. The returned error says why the saved
// layout was not used.
func buildModel(d ui.Detector, fresh bool, cwd string) (ui.Model, error) {
	m := ui.New(d)
	if fresh {
		return m.WithWorkspace("", cwd, nil), nil
	}
	file, err := workspace.DefaultPath(cwd)
	if err != nil {
		return m, err
	}
	ws, err := workspace.Load(file, cwd)
	switch {
	case errors.Is(err, workspace.ErrMismatch):
		return m.WithWorkspace("", cwd, nil), err
	case err != nil:
		return m.WithWorkspace(file, cwd, nil), err
	}
	return m.WithWorkspace(file, cwd, ws), nil
}
