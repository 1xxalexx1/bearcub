//go:build unix

package ui

import (
	"fmt"
	"os"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/layout"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// isDirPath reports whether p is an existing directory.
func isDirPath(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// quitGrace caps how long quit waits for launches that are still starting.
const quitGrace = 3 * time.Second

// quitCapMsg ends the quit wait when the grace period is over.
type quitCapMsg struct{}

// quitDoneMsg reports that the final stops and the save are done.
type quitDoneMsg struct{ err error }

// saveState is the result of a quit's save. The quit command writes it from its
// own goroutine and the model reads it, so a signal quit can tell a save that
// has finished from one that has not, whatever order the messages arrive in.
// err is written before done is set.
type saveState struct {
	done atomic.Bool
	err  error
}

// quitSaved reports whether the quit's save has been written, and its error.
// A quit whose command has not run yet has not saved.
func (m Model) quitSaved() (bool, error) {
	if m.quitSave == nil || !m.quitSave.done.Load() {
		return false, nil
	}
	return true, m.quitSave.err
}

// quitLateGrace bounds how long the program stays up after the quit cap, for
// a launch that reports late. Its child is stopped by lateStop, and the
// program exits once that stop has run and no launch is still starting.
const quitLateGrace = 2 * time.Second

// quitLateCapMsg ends the late wait after quitLateGrace.
type quitLateCapMsg struct{}

// quitIdleMsg re-checks whether quit can end: nothing is starting and no late stop runs.
type quitIdleMsg struct{}

// lateStopDoneMsg reports that a child which reported after quit had finished was stopped.
type lateStopDoneMsg struct{}

// WithWorkspace sets the file the layout is saved to on quit (file) for the
// working directory cwd. When restore is not nil, the tabs and split trees are
// rebuilt from it. Agents named in it are relaunched later, once detection has
// run. It returns the updated model.
func (m Model) WithWorkspace(file, cwd string, restore *workspace.Workspace) Model {
	m.workspace, m.cwd = file, cwd
	if restore == nil || len(restore.Tabs) == 0 {
		return m
	}
	m.tabs = nil
	var gone []string
	for _, wt := range restore.Tabs {
		t := &tab{name: wt.Name, dir: wt.Dir}
		if t.dir != "" && !isDirPath(t.dir) {
			// The directory was removed since the save: the tab starts in the
			// directory bearcub started in.
			gone = append(gone, t.dir)
			t.dir = ""
		}
		t.root = m.buildNode(t, wt.Root)
		t.focus = layout.Leaves(t.root)[0]
		m.tabs = append(m.tabs, t)
	}
	m.active = min(max(0, restore.Active), len(m.tabs)-1)
	if len(gone) > 0 {
		m.notice = fmt.Sprintf("%d saved tab directory is gone (%s): that tab starts in %s",
			len(gone), sanitize.ShortPath(gone[0], noticePathMax), sanitize.ShortPath(m.startDir(), noticePathMax))
	}
	return m
}

// buildNode turns a saved node into a layout node, giving each pane a new ID.
// A saved agent becomes the pane's relaunch target.
func (m *Model) buildNode(t *tab, n *workspace.Node) *layout.Node {
	if !n.IsLeaf() {
		dir := layout.Vertical
		if n.Split == workspace.SplitHorizontal {
			dir = layout.Horizontal
		}
		return &layout.Node{Dir: dir, Ratio: n.Ratio, A: m.buildNode(t, n.First), B: m.buildNode(t, n.Second)}
	}
	m.nextPane++
	p := pane{id: m.nextPane, kind: kindPicker}
	switch n.Kind {
	case workspace.KindPTY:
		p.want = &restoreSpec{agent: n.Agent, auto: n.AutoResume, billing: n.Billing, preset: n.Preset, custom: n.Custom}
	case workspace.KindChat:
		p.want = &restoreSpec{agent: n.Agent, chat: true, stream: n.Transport == workspace.TransportStream, auto: n.AutoResume, custom: n.Custom}
	}
	t.panes = append(t.panes, p)
	return layout.Leaf(p.id)
}

// relaunchPending starts the agents that restored panes name. It runs once
// detection has produced its list. An agent that is no longer found leaves the
// pane as a picker with a notice.
func (m *Model) relaunchPending() tea.Cmd {
	if m.loading {
		// Detection has not finished: the agents are not known yet.
		return nil
	}
	var cmds []tea.Cmd
	for ti, t := range m.tabs {
		for i := range t.panes {
			w := t.panes[i].want
			if w == nil {
				continue
			}
			if w.preset != "" {
				if !m.presetsReady {
					// presets.toml has not been read yet; the pane keeps its target.
					continue
				}
				t.panes[i].want = nil
				cmds = append(cmds, m.relaunchPreset(ti, i, w))
				continue
			}
			t.panes[i].want = nil
			r, why := m.restoreRow(w)
			if why != "" {
				t.panes[i].err = why
				continue
			}
			cmds = append(cmds, m.launchRow(ti, i, r))
			t.panes[i].autoResume = w.auto
			t.panes[i].billing = w.billing
		}
	}
	return tea.Batch(cmds...)
}

// restoreRow is the picker line a saved pane relaunches: the agent it names
// (restoredAgent) in the row kind it was saved with. A reason is returned when
// the line cannot start now; the pane shows it and stays a picker.
func (m Model) restoreRow(w *restoreSpec) (pickRow, string) {
	if w.custom && w.chat {
		// Custom agents are PTY rows only (features/custom-agents.md): no
		// chat row can name one, whatever is in config.toml now.
		return pickRow{}, "could not restart " + w.agent + ": custom agents run in PTY panes only"
	}
	ag, ok := restoredAgent(m.agents, w.agent, w.custom)
	if !ok {
		if w.custom {
			if _, builtin := findAgentKind(m.agents, w.agent, false); builtin {
				return pickRow{}, "could not restart " + w.agent + ": the custom agent is gone (a built-in now uses that name?)"
			}
			return pickRow{}, "could not restart " + w.agent + ": no custom agent with that name in config.toml"
		}
		return pickRow{}, "could not restart " + w.agent + ": not found"
	}
	r := pickRow{agent: ag, kind: w.rowKind()}
	if !r.found() {
		return pickRow{}, "could not restart " + w.agent + ": not found"
	}
	return r, ""
}

// snapshot is the layout as it should be saved: tab names, split trees and,
// per pane, the agent it runs. Exited panes and pickers are saved as pickers.
// A pane still waiting to be relaunched keeps its agent.
func (m Model) snapshot() *workspace.Workspace {
	ws := &workspace.Workspace{Path: m.cwd, Active: m.active}
	for _, t := range m.tabs {
		ws.Tabs = append(ws.Tabs, workspace.Tab{Name: t.name, Dir: t.dir, Root: snapNode(t, t.root)})
	}
	return ws
}

// snapNode converts one layout node of tab t.
func snapNode(t *tab, n *layout.Node) *workspace.Node {
	if !n.IsLeaf() {
		dir := workspace.SplitVertical
		if n.Dir == layout.Horizontal {
			dir = workspace.SplitHorizontal
		}
		ratio := n.Ratio
		if !(ratio > 0 && ratio < 1) { // NaN and Inf are reset too
			ratio = 0.5
		}
		return &workspace.Node{Split: dir, Ratio: ratio, First: snapNode(t, n.A), Second: snapNode(t, n.B)}
	}
	i := t.index(n.ID)
	if i < 0 {
		return &workspace.Node{Kind: workspace.KindPicker}
	}
	return snapPane(t.panes[i])
}

// snapPane is the saved form of one pane.
func snapPane(p pane) *workspace.Node {
	if p.want != nil {
		kind := workspace.KindPTY
		transport := ""
		if p.want.chat {
			kind = workspace.KindChat
			if p.want.stream {
				transport = workspace.TransportStream
			}
		}
		return &workspace.Node{Kind: kind, Agent: p.want.agent, AutoResume: p.want.auto, Billing: p.want.billing, Transport: transport, Preset: p.want.preset, Custom: p.want.custom}
	}
	if !p.exited && p.name != "" {
		switch p.kind {
		case kindSession:
			// Only the preset's name is saved, never its key.
			return &workspace.Node{Kind: workspace.KindPTY, Agent: p.name, AutoResume: p.autoResume, Billing: p.billing, Preset: p.preset, Custom: p.custom()}
		case kindChat:
			transport := ""
			if p.chat != nil && p.chat.claude != nil {
				transport = workspace.TransportStream
			}
			return &workspace.Node{Kind: workspace.KindChat, Agent: p.name, AutoResume: p.autoResume, Transport: transport, Custom: p.custom()}
		}
	}
	return &workspace.Node{Kind: workspace.KindPicker}
}

// pending counts the launches that have not reported back yet, in all tabs.
func (m Model) pending() int {
	n := 0
	for _, t := range m.tabs {
		for _, p := range t.panes {
			if p.starting {
				n++
			}
		}
	}
	return n
}

// quit stops every running child and agent, then saves and quits. A launch
// that is still starting is waited for, up to quitGrace; it is stopped as soon
// as it reports. Keys are ignored from here on.
func (m Model) quit() (tea.Model, tea.Cmd) {
	if m.quitting {
		return m, nil
	}
	m.quitting = true
	for _, t := range m.tabs {
		for _, p := range t.panes {
			if f := p.release(); f != nil {
				m.quitStops = append(m.quitStops, f)
			}
		}
	}
	if m.pending() == 0 {
		cmd := m.finish()
		return m, cmd
	}
	return m, tea.Tick(quitGrace, func(time.Time) tea.Msg { return quitCapMsg{} })
}

// retire stops a child that is no longer wanted. During quit the stop joins the
// final command; after quit has finished it runs as a late stop; otherwise it
// runs now.
func (m *Model) retire(stop func()) tea.Cmd {
	if m.finished {
		return m.lateStop(stop)
	}
	if m.quitting {
		m.quitStops = append(m.quitStops, stop)
		return nil
	}
	return runCmd(stop)
}

// lateStop stops a child that reported after quit had already finished, since
// the final command has run. The stop is its own command and counts in
// lateStops, so the program stays up until it has run (see quitWhenIdle).
func (m *Model) lateStop(stop func()) tea.Cmd {
	m.lateStops++
	return func() tea.Msg {
		stop()
		return lateStopDoneMsg{}
	}
}

// maybeFinish starts the final command once quit is waiting for nothing. After
// quit has finished it asks quitWhenIdle to re-check.
func (m *Model) maybeFinish() tea.Cmd {
	if !m.quitting {
		return nil
	}
	if m.finished {
		return func() tea.Msg { return quitIdleMsg{} }
	}
	if m.pending() > 0 {
		return nil
	}
	return m.finish()
}

// quitWhenIdle ends the program once quit has finished and no launch is still
// starting and no late stop is running.
func (m Model) quitWhenIdle() (tea.Model, tea.Cmd) {
	if m.finished && m.pending() == 0 && m.lateStops == 0 {
		return m, m.exitCmd()
	}
	return m, nil
}

// finish marks quit as done and returns the command that stops the collected
// children, saves the layout and reports quitDoneMsg.
func (m *Model) finish() tea.Cmd {
	m.finished = true
	var ws *workspace.Workspace
	if m.workspace != "" {
		ws = m.snapshot()
	}
	m.quitSave = &saveState{}
	stop := finishCmd(m.quitStops, m.workspace, ws, m.quitSave)
	if m.windowTitle != "" {
		// Clear the window title (windowtitle.go). finished keeps it cleared.
		m.windowTitle = ""
		return tea.Batch(tea.SetWindowTitle(""), stop)
	}
	return stop
}

// finishCmd saves ws to file when it is not nil, then stops every child in
// parallel. The save comes first: the snapshot is already taken, and a child
// that hangs must not keep the layout from being written (see termCap). The
// save's result goes to st as soon as it is written, before the stops run.
func finishCmd(stops []func(), file string, ws *workspace.Workspace, st *saveState) tea.Cmd {
	return func() tea.Msg {
		var err error
		if ws != nil {
			err = workspace.Save(file, *ws)
		}
		st.err = err
		st.done.Store(true)
		stopAllParallel(stops)
		return quitDoneMsg{err: err}
	}
}

// SaveErr is the error from saving the workspace on quit, or nil. main reports
// it after the program has exited.
func (m Model) SaveErr() error { return m.saveErr }
