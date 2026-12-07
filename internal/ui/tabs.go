//go:build unix

package ui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/sanitize"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// maxTabName is the longest name a tab can be given. Names from files are cut
// to it too (workspace.MaxTabName).
const maxTabName = workspace.MaxTabName

// tabRows is how many rows the tab bar takes: one, when there are two rows or
// more. With a single row only the status line is drawn.
func tabRows(h int) int {
	if h >= 2 {
		return 1
	}
	return 0
}

// tabName is the name shown for tab i: its own name; otherwise the base name
// of its directory when it has one of its own; otherwise "tab N".
func tabName(t *tab, i int) string {
	if t.name != "" {
		// The name may come from a file: it is sanitized wherever it is drawn.
		return sanitize.Chrome(t.name)
	}
	if t.dir != "" {
		return sanitize.Chrome(filepath.Base(t.dir))
	}
	return fmt.Sprintf("tab %d", i+1)
}

// tabBadge is the tab's aggregate: the highest badge among its panes.
func tabBadge(t *tab) badge {
	agg := badgeIdle
	for _, p := range t.panes {
		agg = max(agg, paneBadge(p))
	}
	return agg
}

// newTabCmd opens a new tab with one picker and makes it the active one.
func (m Model) newTabCmd() (tea.Model, tea.Cmd) {
	t := m.newTab()
	m.tabs = append(m.tabs, t)
	m.active = len(m.tabs) - 1
	return m, nil
}

// closeTab stops every session of the active tab and removes the tab. The tab
// before it becomes active, or the next one if it was the first. Closing the
// last tab leaves one empty picker tab.
func (m Model) closeTab() (tea.Model, tea.Cmd) {
	var stops []func()
	for _, p := range m.cur().panes {
		if f := p.release(); f != nil {
			stops = append(stops, f)
		}
		m.notifyLimit.Forget(p.id)
	}
	m.tabs = slices.Delete(m.tabs, m.active, m.active+1)
	if len(m.tabs) == 0 {
		m.tabs = []*tab{m.newTab()}
	}
	if m.active > 0 {
		m.active--
	}
	if len(stops) == 0 {
		return m, nil
	}
	return m, runCmd(func() { stopAllParallel(stops) })
}

// startRename opens the rename prompt for the active tab.
func (m Model) startRename() (tea.Model, tea.Cmd) {
	m.renaming = true
	m.renameBuf = []rune(sanitize.Short(m.cur().name, maxTabName))
	return m, nil
}

// renameKey edits the rename prompt. Enter sets the name (an empty name means
// the default), Esc cancels. Other keys go to the prompt and nowhere else.
func (m Model) renameKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEnter:
		m.cur().name = strings.TrimSpace(string(m.renameBuf))
		m.renaming = false
		m.renameBuf = nil
	case tea.KeyEsc, tea.KeyCtrlC:
		m.renaming = false
		m.renameBuf = nil
	case tea.KeyBackspace:
		if n := len(m.renameBuf); n > 0 {
			m.renameBuf = m.renameBuf[:n-1]
		}
	case tea.KeySpace:
		m.renameBuf = appendName(m.renameBuf, ' ')
	case tea.KeyRunes:
		for _, r := range msg.Runes {
			m.renameBuf = appendName(m.renameBuf, r)
		}
	}
	return m, nil
}

// appendName adds r to a tab name if it is printable and the name has room.
func appendName(buf []rune, r rune) []rune {
	if len(buf) >= maxTabName || r < ' ' || r == 0x7f {
		return buf
	}
	return append(buf, r)
}

// tabEntries renders each tab's entry for the bar: the label in its style,
// the badge dot and a space.
func tabEntries(m Model) []string {
	out := make([]string, len(m.tabs))
	for i, t := range m.tabs {
		label := fmt.Sprintf(" %d:%s ", i+1, tabName(t, i))
		ag := tabBadge(t)
		style := m.theme.TabInactive
		switch {
		case i == m.active:
			style = m.theme.TabActive
		case ag == badgeWaiting:
			style = m.theme.TabFlag
		case ag == badgeLimited:
			style = m.theme.TabLimit
		}
		if tabUnseen(t) {
			style = style.Underline(true)
		}
		out[i] = style.Render(label) + badgeDot(m.theme, ag) + " "
	}
	return out
}

// tabWindow picks the tabs shown in a bar w cells wide: a run [first, last]
// that always contains the active tab. The run grows from the active tab, one
// tab at a time, alternating right and left, while it fits together with a
// "‹" marker on each side that has hidden tabs. marks is true when such
// markers are drawn. If the active tab alone is wider than the bar, it is the
// only tab shown, cut to the bar, with no markers.
func tabWindow(widths []int, active, w int) (first, last int, marks bool) {
	n := len(widths)
	if n == 0 {
		return 0, -1, false
	}
	if widths[active] > w {
		return active, active, false
	}
	need := func(a, b int) int {
		c := 0
		for _, x := range widths[a : b+1] {
			c += x
		}
		if a > 0 {
			c++
		}
		if b < n-1 {
			c++
		}
		return c
	}
	first, last = active, active
	for {
		grew := false
		if last+1 < n && need(first, last+1) <= w {
			last++
			grew = true
		}
		if first > 0 && need(first-1, last) <= w {
			first--
			grew = true
		}
		if !grew {
			break
		}
	}
	return first, last, first > 0 || last < n-1
}

// tabLayout is what the bar shows: the entries, which of them are visible and
// whether the markers are drawn.
type tabLayout struct {
	entries     []string
	widths      []int
	first, last int
	marks       bool
}

func tabBarLayout(m Model, w int) tabLayout {
	entries := tabEntries(m)
	widths := make([]int, len(entries))
	for i, e := range entries {
		widths[i] = lipgloss.Width(e)
	}
	first, last, marks := tabWindow(widths, m.active, w)
	return tabLayout{entries: entries, widths: widths, first: first, last: last, marks: marks}
}

// tabAt returns the tab under column x of the tab bar, if a tab is drawn there.
// Markers and empty space are not tabs.
func tabAt(m Model, w, x int) (int, bool) {
	l := tabBarLayout(m, w)
	if len(l.entries) == 0 || l.last < l.first {
		return 0, false
	}
	pos := 0
	if l.marks && l.first > 0 {
		pos = 1
	}
	for i := l.first; i <= l.last; i++ {
		if x >= pos && x < pos+l.widths[i] {
			return i, true
		}
		pos += l.widths[i]
	}
	return 0, false
}

// markerStyle is the style of a "‹" or "›" marker. It takes the flag colour of
// the hidden tabs on that side: waiting first, then limited.
func markerStyle(m Model, hidden []*tab) lipgloss.Style {
	has := func(b badge) bool {
		for _, t := range hidden {
			if tabBadge(t) == b {
				return true
			}
		}
		return false
	}
	switch {
	case has(badgeWaiting):
		return m.theme.TabFlag
	case has(badgeLimited):
		return m.theme.TabLimit
	}
	return m.theme.TabInactive
}

// tabBar is the top line: one entry per tab, "N:name" and a dot in the tab's
// aggregate colour. The active tab is reversed; a background tab with a pane
// waiting for permission is bold and orange. When the tabs do not fit, the
// bar shows a run of them that includes the active tab, with "‹" and "›" on
// each side that has hidden tabs, coloured by the hidden tabs' flags. It is
// exactly w cells wide.
func tabBar(m Model, w int) string {
	l := tabBarLayout(m, w)
	var b strings.Builder
	if l.marks && l.first > 0 {
		b.WriteString(markerStyle(m, m.tabs[:l.first]).Render("‹"))
	}
	for i := l.first; i <= l.last; i++ {
		b.WriteString(l.entries[i])
	}
	if l.marks && l.last < len(m.tabs)-1 {
		b.WriteString(markerStyle(m, m.tabs[l.last+1:]).Render("›"))
	}
	text := ansi.Truncate(b.String(), w, "")
	if d := w - lipgloss.Width(text); d > 0 {
		text += strings.Repeat(" ", d)
	}
	return text
}
