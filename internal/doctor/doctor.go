//go:build unix

// Package doctor runs the read-only checks behind `bearcub doctor`: which agent
// CLIs are installed, the terminal settings bearcub reads, whether the OS keyring
// answers, whether the config files parse, and whether the notify and
// workspace paths are usable.
//
// Nothing here writes to disk or reads a secret. The keyring is asked for a
// dedicated probe item that is never created. Of the environment, only TERM
// and COLORTERM values are shown. Every dependency is injected through Env, so
// tests run with fakes.
package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/term"

	"github.com/zalando/go-keyring"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/canon"
	"github.com/1xxalexx1/bearcub/internal/conductor"
	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/safefile"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// Status is the outcome of one check. Info is neither a problem nor a
// success: an optional thing that is absent or not needed.
type Status string

const (
	OK   Status = "ok"
	Warn Status = "warn"
	Fail Status = "fail"
	Info Status = "info"
)

// ProbeService and ProbeUser name the keyring item Run asks for. The item is
// dedicated to doctor and is never created, so a preset's secret is not read.
const (
	ProbeService = "bearcub-doctor"
	ProbeUser    = "probe"
)

// Check is one line of the checklist.
type Check struct {
	Group  string `json:"group"`
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

// Report is the full checklist, in the order the checks ran.
type Report struct {
	Version string // shown in the header line; empty prints "bearcub doctor"
	Checks  []Check
}

// Failed reports whether any check failed.
func (r Report) Failed() bool {
	for _, c := range r.Checks {
		if c.Status == Fail {
			return true
		}
	}
	return false
}

// ExitCode is 1 when a check failed, else 0. Warnings and info do not fail.
func (r Report) ExitCode() int {
	if r.Failed() {
		return 1
	}
	return 0
}

// Counts returns how many checks have each status. All four keys are present.
func (r Report) Counts() map[Status]int {
	n := map[Status]int{OK: 0, Warn: 0, Fail: 0, Info: 0}
	for _, c := range r.Checks {
		n[c.Status]++
	}
	return n
}

// Paths are the files and directories the checks look at. An empty path means
// its location could not be worked out (no home directory).
type Paths struct {
	Config     string // config.toml
	Presets    string // presets.toml
	CanonRoot  string // canonical store; mcp.toml lives inside it
	Workspaces string // directory of the saved layouts
	// ConductorUser and ConductorProject are the conductor.toml files
	// (user under XDG_CONFIG_HOME, project under the project's .bearcub).
	ConductorUser    string
	ConductorProject string
}

// Env is everything Run reads from the outside world.
type Env struct {
	// Version is the one-line bearcub version for the report header.
	Version   string
	Detector  agents.Detector
	Getenv    func(name string) string
	StdoutTTY bool
	// TermSize is only called when StdoutTTY is true.
	TermSize func() (cols, rows int, err error)
	// GOOS is the OS name the desktop notifier is chosen for (runtime.GOOS).
	GOOS       string
	LookPath   func(file string) (string, error)
	KeyringGet func(service, user string) (string, error)
	Stat       func(name string) (fs.FileInfo, error)
	ReadFile   func(name string) ([]byte, error)
	LoadCanon  func(root string) (canon.Store, error)
	Paths      Paths
}

// Run performs every check and returns the report. It does not print.
func Run(ctx context.Context, env Env) Report {
	r := Report{Version: env.Version}
	r.Checks = append(r.Checks, agentChecks(ctx, env)...)
	r.Checks = append(r.Checks, terminalChecks(env)...)
	r.Checks = append(r.Checks, keyringCheck(env))
	cfg, nc := configChecks(env)
	r.Checks = append(r.Checks, cfg...)
	r.Checks = append(r.Checks, conductorChecks(ctx, env)...)
	r.Checks = append(r.Checks, notifyCheck(env, nc))
	r.Checks = append(r.Checks, workspaceCheck(env))
	return r
}

// Render writes the checklist for a terminal.
func (r Report) Render(w io.Writer) error {
	var b strings.Builder
	if r.Version != "" {
		fmt.Fprintf(&b, "bearcub %s\n", r.Version)
	} else {
		b.WriteString("bearcub doctor\n")
	}
	group := ""
	for _, c := range r.Checks {
		if c.Group != group {
			group = c.Group
			fmt.Fprintf(&b, "\n%s\n", group)
		}
		fmt.Fprintf(&b, "  [%-4s] %-22s %s\n", c.Status, c.Name, c.Detail)
		if c.Hint != "" && c.Status != OK {
			fmt.Fprintf(&b, "           fix: %s\n", c.Hint)
		}
	}
	n := r.Counts()
	fmt.Fprintf(&b, "\n%d ok, %d warn, %d fail, %d info\n", n[OK], n[Warn], n[Fail], n[Info])
	_, err := io.WriteString(w, b.String())
	return err
}

// jsonReport is the --json shape.
type jsonReport struct {
	OK     bool           `json:"ok"`
	Counts map[Status]int `json:"counts"`
	Checks []Check        `json:"checks"`
}

// WriteJSON writes the report as indented JSON. ok is false when a check failed.
func (r Report) WriteJSON(w io.Writer) error {
	checks := r.Checks
	if checks == nil {
		checks = []Check{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(jsonReport{OK: !r.Failed(), Counts: r.Counts(), Checks: checks})
}

// DefaultEnv wires Run to the real PATH, process runner, keyring, terminal and
// file system. stdout decides whether the terminal size is checked, and cwd
// picks the saved-layout directory the way the TUI does.
func DefaultEnv(stdout io.Writer, cwd string) Env {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	var paths Paths
	if p, err := resume.DefaultPath(); err == nil {
		paths.Config = p
	}
	if p, err := presets.DefaultPath(); err == nil {
		paths.Presets = p
	}
	paths.CanonRoot = canon.DefaultRoot(home)
	if p, err := workspace.DefaultPath(cwd); err == nil {
		paths.Workspaces = filepath.Dir(p)
	}
	if p, err := conductor.DefaultUserPath(); err == nil {
		paths.ConductorUser = p
	}
	// The project file lives under the git root of the working directory,
	// falling back to the directory itself outside a repository.
	root, err := conductor.RealGit{}.Root(cwd)
	if err != nil {
		root = cwd
	}
	paths.ConductorProject = conductor.ProjectPath(root)
	env := Env{
		Detector:   agents.NewDetector(),
		Getenv:     os.Getenv,
		GOOS:       runtime.GOOS,
		LookPath:   exec.LookPath,
		KeyringGet: keyring.Get,
		Stat:       os.Stat,
		ReadFile:   safefile.ReadFile,
		LoadCanon:  canon.Load,
		Paths:      paths,
	}
	if f, ok := stdout.(*os.File); ok {
		fd := int(f.Fd())
		if term.IsTerminal(fd) {
			env.StdoutTTY = true
			env.TermSize = func() (int, int, error) { return term.GetSize(fd) }
		}
	}
	return env
}
