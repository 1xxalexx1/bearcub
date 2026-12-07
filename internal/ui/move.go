//go:build unix

package ui

import (
	"slices"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/layout"
)

// moveTab swaps the active tab with its neighbour d (-1 or +1) in the tab
// order. It does nothing at the ends: tabs do not wrap when moved. The moved
// tab stays active, so its number is its new position.
func (m Model) moveTab(d int) (Model, tea.Cmd) {
	to := m.active + d
	if to < 0 || to >= len(m.tabs) {
		return m, nil
	}
	tabs := slices.Clone(m.tabs)
	tabs[m.active], tabs[to] = tabs[to], tabs[m.active]
	m.tabs = tabs
	m.active = to
	return m, nil
}

// swapPane exchanges the focused pane with its neighbour d (-1 or +1) in the
// tab's layout order. Focus stays on the moved pane, and the split ratios and
// zoom stay as they are. Nothing happens at the ends of the order.
func (m Model) swapPane(d int) (Model, tea.Cmd) {
	t := m.cur()
	ids := layout.Leaves(t.root)
	pos := slices.Index(ids, t.focus)
	to := pos + d
	if pos < 0 || to < 0 || to >= len(ids) {
		return m, nil
	}
	root, ok := layout.Swap(t.root, t.focus, ids[to])
	if !ok {
		return m, nil
	}
	t.root = root
	cmd := m.syncSizes()
	return m, cmd
}

// breakPane moves the focused pane, with its live child, out of the tab into a
// new tab placed right after this one, which becomes active. Nothing is
// restarted. The new tab is named after the agent, as a launch names an unnamed
// tab. The tab it left keeps focus on a neighbouring pane, as close does.
// A tab with one pane has nothing to break out, so that is refused.
func (m Model) breakPane() (Model, tea.Cmd) {
	t := m.cur()
	i := t.index(t.focus)
	if i < 0 {
		return m, nil
	}
	ids := layout.Leaves(t.root)
	if len(ids) < 2 {
		m.notice = "nothing to break out: the tab has one pane"
		return m, nil
	}
	p := t.panes[i]
	root, ok := layout.Remove(t.root, p.id)
	if !ok {
		return m, nil
	}
	pos := slices.Index(ids, p.id)
	if pos > 0 {
		t.focus = ids[pos-1]
	} else {
		t.focus = ids[pos+1]
	}
	t.root = root
	t.panes = slices.Delete(t.panes, i, i+1)
	t.zoom = false

	// The new tab takes the agent's name, as a launch names an unnamed tab.
	nt := &tab{name: p.name, dir: t.dir, root: layout.Leaf(p.id), panes: []pane{p}, focus: p.id}
	at := m.active + 1
	m.tabs = slices.Insert(slices.Clone(m.tabs), at, nt)
	m.active = at
	cmd := m.syncSizes()
	return m, cmd
}
