//go:build unix

package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/1xxalexx1/bearcub/internal/layouts"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
	"github.com/1xxalexx1/bearcub/internal/ui"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// printable is err's text as it is printed to the terminal. Errors can carry
// text read from a layout or workspace file, so escape sequences and other
// control characters are stripped and the text is cut to a line.
func printable(err error) string {
	return sanitize.Short(err.Error(), 400)
}

const layoutUsage = `usage: bearcub layout list
       bearcub layout show NAME
       bearcub layout delete NAME
       bearcub --layout NAME        (start the TUI with that layout)

Named layouts live in $XDG_CONFIG_HOME/bearcub/layouts (default ~/.config/bearcub/layouts).
`

// layoutMain runs `bearcub layout ...`. It never starts the TUI. Usage and
// unknown-name errors exit 2; a failed file operation exits 1.
func layoutMain(args []string, out, errw io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		if len(args) == 0 {
			fmt.Fprint(errw, layoutUsage)
			return 2
		}
		fmt.Fprint(out, layoutUsage)
		return 0
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "list":
		if len(rest) != 0 {
			return layoutUsageErr(errw, "bearcub layout list takes no arguments")
		}
		names, err := layouts.List()
		if err != nil {
			fmt.Fprintln(errw, "bearcub layout:", err)
			return 1
		}
		if len(names) == 0 {
			fmt.Fprintln(out, "no saved layouts")
		}
		for _, n := range names {
			fmt.Fprintln(out, n)
		}
		return 0
	case "show", "delete":
		if len(rest) != 1 {
			return layoutUsageErr(errw, "usage: bearcub layout "+cmd+" NAME")
		}
		name := rest[0]
		if cmd == "show" {
			tabs, err := loadLayout(name)
			if err != nil {
				return layoutLoadErr(errw, err)
			}
			fmt.Fprint(out, layouts.Describe(name, tabs))
			return 0
		}
		if _, err := loadLayout(name); err != nil {
			return layoutLoadErr(errw, err)
		}
		if err := layouts.Delete(name); err != nil {
			return layoutLoadErr(errw, err)
		}
		fmt.Fprintln(out, "deleted layout", name)
		return 0
	}
	return layoutUsageErr(errw, fmt.Sprintf("unknown layout command %q", cmd))
}

// loadLayout reads the layout called name, checking the name first.
func loadLayout(name string) ([]workspace.Tab, error) {
	return layouts.Load(name)
}

// layoutUsageErr prints msg and the usage, and returns exit status 2.
func layoutUsageErr(errw io.Writer, msg string) int {
	fmt.Fprintln(errw, "bearcub layout:", msg)
	fmt.Fprint(errw, layoutUsage)
	return 2
}

// layoutLoadErr reports a layout that cannot be used. An unknown or invalid
// name exits 2; anything else exits 1.
func layoutLoadErr(errw io.Writer, err error) int {
	switch {
	case errors.Is(err, layouts.ErrNotFound):
		fmt.Fprintln(errw, "bearcub: no saved layout with that name (bearcub layout list shows them)")
		return 2
	case errors.Is(err, layouts.ErrName):
		fmt.Fprintln(errw, "bearcub:", printable(err))
		return 2
	}
	fmt.Fprintln(errw, "bearcub:", printable(err))
	return 1
}

// startLayout is the layout `--layout NAME` starts with. An unknown name or
// an invalid one is a usage error (exit 2) and so is --layout with --fresh.
func startLayout(name string, fresh bool) ([]workspace.Tab, error) {
	if fresh {
		return nil, usageError{errors.New("--layout and --fresh cannot be used together")}
	}
	tabs, err := layouts.Load(name)
	if err != nil {
		if errors.Is(err, layouts.ErrNotFound) {
			return nil, usageError{fmt.Errorf("no saved layout named %q (bearcub layout list shows them)", name)}
		}
		if errors.Is(err, layouts.ErrName) {
			return nil, usageError{err}
		}
		return nil, err
	}
	// A layout file is already within the session limits; this keeps the rule
	// at the start as well as at open.
	if np := workspace.Leaves(tabs); !layouts.SessionFits(len(tabs), np) {
		return nil, usageError{fmt.Errorf("layout %s would make %d tabs / %d panes; the limit is %d / %d",
			sanitize.Chrome(name), len(tabs), np, layouts.MaxSessionTabs, layouts.MaxSessionPanes)}
	}
	return tabs, nil
}

// usageError marks a bad command line: exit status 2.
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

// buildLayoutModel returns the model that starts with the layout lay in cwd.
// The directory's autosave file is not loaded, but it is written on quit as
// usual. A file for another directory is left alone and not written.
func buildLayoutModel(d ui.Detector, cwd string, lay []workspace.Tab) (ui.Model, error) {
	m := ui.New(d)
	file, err := workspace.DefaultPath(cwd)
	if err != nil {
		return m.WithLayout("", cwd, lay), err
	}
	if _, lerr := workspace.Load(file, cwd); errors.Is(lerr, workspace.ErrMismatch) {
		file = ""
	}
	return m.WithLayout(file, cwd, lay), nil
}

// reportStartErr prints a start-up error and returns the exit status for it.
func reportStartErr(err error) int {
	fmt.Fprintln(os.Stderr, "bearcub:", printable(err))
	var ue usageError
	if errors.As(err, &ue) {
		return 2
	}
	return 1
}
