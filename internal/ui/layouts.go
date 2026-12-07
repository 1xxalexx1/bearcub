//go:build unix

package ui

// Named layouts (see internal/layouts). "save layout as…" asks for a name in a
// status-line prompt and writes the current tabs; an existing name asks y/n
// first. "open layout…" and "delete layout…" list the saved names in the
// palette. Opening appends the layout's tabs after the current ones and starts
// its agents the way a restore does.

import (
	"errors"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/layout"
	"github.com/1xxalexx1/bearcub/internal/layouts"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// layoutAction is what the palette's name list does with the name picked.
type layoutAction int

const (
	actNone layoutAction = iota
	actOpen
	actDelete
)

// layoutInput is the save-name prompt. msg is the last error, shown above the hint.
type layoutInput struct {
	open bool
	buf  []rune
	msg  string
}

// layoutAskKind is the question a y/n layout prompt asks.
type layoutAskKind int

const (
	askNone layoutAskKind = iota
	askOverwrite
	askDelete
)

// layoutAsk is an open y/n prompt about the layout called name.
type layoutAsk struct {
	kind layoutAskKind
	name string
}

// layoutCommands lists the saved names of the palette's layout action. Each
// name runs that action; the names were read when the palette opened.
func (m Model) layoutCommands() []command {
	var cmds []command
	act := m.pal.layoutAct
	for _, name := range m.pal.names {
		name := name
		cmds = append(cmds, command{
			name: name,
			run: func(m Model) (Model, tea.Cmd) {
				return m.layoutPicked(act, name)
			},
		})
	}
	return cmds
}

// openLayoutList opens the palette on the saved layout names for act. With no
// layouts saved it only says so.
func (m Model) openLayoutList(act layoutAction) Model {
	names, err := layouts.List()
	if err != nil {
		m.notice = "layouts: " + sanitize.Chrome(err.Error())
		return m
	}
	if len(names) == 0 {
		m.notice = "no saved layouts yet: save one with \"save layout as…\""
		return m
	}
	m.pal = palette{open: true, layoutAct: act, names: names}
	return m
}

// layoutPicked runs act on the layout called name, picked in the palette.
func (m Model) layoutPicked(act layoutAction, name string) (Model, tea.Cmd) {
	switch act {
	case actOpen:
		return m.openLayout(name)
	case actDelete:
		m.layoutAsk = layoutAsk{kind: askDelete, name: name}
	}
	return m, nil
}

// openLayoutNamePrompt opens the save-name prompt.
func (m Model) openLayoutNamePrompt() Model {
	m.layoutIn = layoutInput{open: true}
	return m
}

// layoutKey edits the save-name prompt. Enter saves (asking first when the name
// exists), Esc cancels. Other keys go to the prompt only.
func (m Model) layoutKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEnter:
		return m.layoutSubmit()
	case tea.KeyEsc, tea.KeyCtrlC:
		m.layoutIn = layoutInput{}
		m.notice = "save layout cancelled"
	case tea.KeyBackspace:
		if n := len(m.layoutIn.buf); n > 0 {
			m.layoutIn.buf = m.layoutIn.buf[:n-1]
		}
		m.layoutIn.msg = ""
	case tea.KeySpace:
		m.layoutIn.buf = append(m.layoutIn.buf, ' ')
		m.layoutIn.msg = ""
	case tea.KeyRunes:
		for _, r := range msg.Runes {
			m.layoutIn.buf = append(m.layoutIn.buf, r)
		}
		m.layoutIn.msg = ""
	}
	return m, nil
}

// layoutSubmit checks the typed name. A bad name keeps the prompt open with the
// reason; an existing name asks y/n; a new name is saved.
func (m Model) layoutSubmit() (tea.Model, tea.Cmd) {
	name := string(m.layoutIn.buf)
	if err := layouts.ValidName(name); err != nil {
		m.layoutIn.msg = err.Error()
		return m, nil
	}
	real, exists, err := layouts.Existing(name)
	if err != nil {
		m.layoutIn.msg = sanitize.Chrome(err.Error())
		return m, nil
	}
	m.layoutIn = layoutInput{}
	if exists {
		// The question names the layout as it is on disk (case may differ).
		m.layoutAsk = layoutAsk{kind: askOverwrite, name: real}
		m.notice = ""
		return m, nil
	}
	return m.saveLayout(name, false), nil
}

// layoutAskKey answers the open y/n layout prompt. y does the action; any other
// key cancels. The key is never sent to a pane.
func (m Model) layoutAskKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	ask := m.layoutAsk
	m.layoutAsk = layoutAsk{}
	if msg.Type != tea.KeyRunes || string(msg.Runes) != "y" || msg.Paste {
		m.notice = "layout " + sanitize.Chrome(ask.name) + " not changed"
		return m, nil
	}
	switch ask.kind {
	case askOverwrite:
		return m.saveLayout(ask.name, true), nil
	case askDelete:
		if err := layouts.Delete(ask.name); err != nil {
			m.notice = "delete layout " + sanitize.Chrome(ask.name) + ": " + sanitize.Chrome(err.Error())
			return m, nil
		}
		m.notice = "deleted layout " + sanitize.Chrome(ask.name)
	}
	return m, nil
}

// saveLayout writes the current tabs as the layout called name. Tab directories
// outside the start directory are dropped, and the notice says how many. Without
// overwrite, a layout that appeared since the check makes the y/n prompt ask again.
func (m Model) saveLayout(name string, overwrite bool) Model {
	ws := m.snapshot()
	tabs, dropped := layouts.FromTabs(ws.Tabs, m.startDir())
	if err := layouts.Save(name, tabs, overwrite); err != nil {
		if errors.Is(err, layouts.ErrExists) {
			real, _, _ := layouts.Existing(name)
			if real == "" {
				real = name
			}
			// The question is the status line: a stale notice would hide it.
			m.layoutAsk = layoutAsk{kind: askOverwrite, name: real}
			m.notice = ""
			return m
		}
		m.notice = "save layout " + sanitize.Chrome(name) + ": " + sanitize.Chrome(err.Error())
		return m
	}
	m.notice = fmt.Sprintf("saved layout %s (%d %s)", sanitize.Chrome(name), len(tabs), plural(len(tabs), "tab", "tabs"))
	if dropped > 0 {
		m.notice += fmt.Sprintf("; %d tab %s outside %s dropped its directory",
			dropped, plural(dropped, "has", "have"), sanitize.ShortPath(m.startDir(), noticePathMax))
	}
	return m
}

// openLayout opens the layout called name as new tabs.
func (m Model) openLayout(name string) (Model, tea.Cmd) {
	tabs, err := layouts.Load(name)
	if err != nil {
		m.notice = "open layout " + sanitize.Chrome(name) + ": " + sanitize.Chrome(err.Error())
		return m, nil
	}
	return m.appendLayout(name, tabs)
}

// appendLayout adds tabs after the current ones, makes the first of them the
// active tab and starts their agents. Relative directories are taken from the
// start directory. A directory that is gone falls back to the start directory.
// An open that would take the session past the tab or pane limit is refused.
func (m Model) appendLayout(name string, tabs []workspace.Tab) (Model, tea.Cmd) {
	nt := len(m.tabs) + len(tabs)
	np := m.paneCount() + workspace.Leaves(tabs)
	if !layouts.SessionFits(nt, np) {
		m.notice = fmt.Sprintf("layout %s would make %d tabs / %d panes; the limit is %d / %d",
			sanitize.Chrome(name), nt, np, layouts.MaxSessionTabs, layouts.MaxSessionPanes)
		return m, nil
	}
	first := len(m.tabs)
	gone := 0
	for _, wt := range layouts.Resolve(tabs, m.startDir()) {
		t := &tab{name: wt.Name, dir: wt.Dir}
		if t.dir != "" && !isDirPath(t.dir) {
			gone++
			t.dir = ""
		}
		t.root = m.buildNode(t, wt.Root)
		t.focus = layout.Leaves(t.root)[0]
		m.tabs = append(m.tabs, t)
	}
	m.active = first
	cmd := m.relaunchPending()
	m.notice = fmt.Sprintf("opened layout %s: %d new %s", sanitize.Chrome(name), len(tabs), plural(len(tabs), "tab", "tabs"))
	if gone > 0 {
		m.notice += fmt.Sprintf("; %d tab %s gone: started in %s", gone, plural(gone, "directory is", "directories are"), sanitize.ShortPath(m.startDir(), noticePathMax))
	}
	return m, cmd
}

// WithLayout starts with the layout tabs instead of the saved ones: the
// layout's directories are taken from cwd. The autosave file (file) is still
// written on quit. It is WithWorkspace with a workspace built from the layout.
func (m Model) WithLayout(file, cwd string, tabs []workspace.Tab) Model {
	return m.WithWorkspace(file, cwd, &workspace.Workspace{Path: cwd, Tabs: layouts.Resolve(tabs, cwd)})
}

// layoutStatusText is the status line while the save-name prompt or a layout
// y/n prompt is open. ok is false when neither is.
func layoutStatusText(m Model) (string, bool) {
	switch {
	case m.layoutIn.open:
		s := " save layout as: " + string(m.layoutIn.buf) + "▏ · enter ok · esc cancel"
		if m.layoutIn.msg != "" {
			s = " " + m.layoutIn.msg + " ·" + s
		}
		return s, true
	case m.layoutAsk.kind == askOverwrite:
		return " overwrite layout " + sanitize.Chrome(m.layoutAsk.name) + "? y/n", true
	case m.layoutAsk.kind == askDelete:
		return " delete layout " + sanitize.Chrome(m.layoutAsk.name) + "? y/n", true
	}
	return "", false
}

// paneCount is the number of panes in all tabs of the session.
func (m Model) paneCount() int {
	n := 0
	for _, t := range m.tabs {
		n += len(layout.Leaves(t.root))
	}
	return n
}
