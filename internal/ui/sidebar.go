//go:build unix

package ui

// The session sidebar: a column on the left with the workspace, then each tab
// and its panes. prefix s shows or hides it (config `sidebar`, palette toggle);
// prefix S focuses it, and then j/k move, enter jumps to the row, x closes the
// pane (y confirms when it runs), r renames the tab, esc returns to the panes.
// The column is sidebar_width cells wide, border included, and is hidden while
// the window is under sideMinWindow columns. Rendering reads state only; the
// content lines are cached per state (sideCache), like the pane bodies.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/safefile"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

const (
	sideWidthDefault = 24
	sideWidthMin     = 16
	sideWidthMax     = 40
	// sideMinWindow is the narrowest window that shows the sidebar.
	sideMinWindow = 70
	// sideWheelLines is how many lines one wheel notch scrolls the sidebar.
	sideWheelLines = 3
	// sidePathMax caps a directory kept for the sidebar, in runes. It is far
	// above any column width, so the tail survives; sanitize.Chrome's cut would
	// keep the start of a long path instead.
	sidePathMax = 1024
)

// loadSidebarSetting reads the sidebar keys. Tests replace it so they never
// read the real file.
var loadSidebarSetting = readSidebarSetting

// readSidebarSetting returns sidebar and sidebar_width from config.toml. A
// missing file gives the defaults (hidden, 24 columns).
func readSidebarSetting() (bool, int, error) {
	path, err := resume.DefaultPath()
	if err != nil {
		return false, sideWidthDefault, err
	}
	data, err := safefile.ReadFile(path)
	if os.IsNotExist(err) {
		return false, sideWidthDefault, nil
	}
	if err != nil {
		return false, sideWidthDefault, err
	}
	return SidebarFromTOML(string(data))
}

// SidebarFromTOML reads the top-level `sidebar` (true or false, default false)
// and `sidebar_width` (a whole number, clamped to 16..40, default 24) keys.
// Errors leave both at their defaults; the message does not echo the file.
func SidebarFromTOML(src string) (bool, int, error) {
	on, width := false, sideWidthDefault
	v, ok, err := topLevel(src, "sidebar")
	if err != nil {
		return on, width, err
	}
	if ok {
		b, isBool := v.(bool)
		if !isBool {
			return false, width, errors.New("config: sidebar must be true or false")
		}
		on = b
	}
	v, ok, err = topLevel(src, "sidebar_width")
	if err != nil {
		return false, sideWidthDefault, err
	}
	if ok {
		n, isInt := v.(int64)
		if !isInt {
			return false, sideWidthDefault, errors.New("config: sidebar_width must be a whole number")
		}
		width = clampSideWidth(int(n))
	}
	return on, width, nil
}

// clampSideWidth keeps a sidebar width in 16..40 columns.
func clampSideWidth(n int) int {
	return max(sideWidthMin, min(n, sideWidthMax))
}

// sideCols is the width the sidebar takes now, border included: 0 when it is
// off or the window is too narrow for it.
func (m Model) sideCols() int {
	if !m.sidebar {
		return 0
	}
	if w, _ := m.size(); w < sideMinWindow {
		return 0
	}
	return clampSideWidth(m.sideWidth)
}

// sideWidthChanged runs after a window size change. A narrow window hides the
// sidebar and drops its focus; the notice comes once per narrow spell.
func (m Model) sideWidthChanged() Model {
	if !m.sidebar {
		m.sideFocus = false
		return m
	}
	if w, _ := m.size(); w < sideMinWindow {
		m.sideFocus = false
		if !m.sideNotice {
			m.notice = fmt.Sprintf("sidebar hidden: the window is under %d columns", sideMinWindow)
			m.sideNotice = true
		}
		return m
	}
	m.sideNotice = false
	return m
}

// toggleSidebar shows or hides the sidebar (prefix s). Hiding it drops focus.
func (m Model) toggleSidebar() (Model, tea.Cmd) {
	m.sidebar = !m.sidebar
	switch {
	case !m.sidebar:
		m.sideFocus = false
		m.notice = "sidebar off"
	case m.sideCols() == 0:
		m.notice = fmt.Sprintf("sidebar on, but it shows only in %d+ columns", sideMinWindow)
	default:
		m.notice = "sidebar on"
	}
	cmd := m.syncSizes()
	return m, cmd
}

// focusSidebar shows the sidebar if needed and moves keys to it (prefix S). The
// cursor starts on the focused pane.
func (m Model) focusSidebar() (Model, tea.Cmd) {
	m.sidebar = true
	m.sideNotice = false
	cmd := m.syncSizes()
	if m.sideCols() == 0 {
		m.notice = fmt.Sprintf("sidebar needs %d+ columns", sideMinWindow)
		return m, cmd
	}
	m.sideFocus = true
	_, targets := sideRows(m)
	for i, t := range targets {
		if t.tab == m.active && t.pane == m.cur().focus {
			m.sideCur = i
		}
	}
	return m.sideFollow(), cmd
}

// sideTarget is what a selectable sidebar row names: a tab (pane 0) or a pane.
type sideTarget struct{ tab, pane int }

type sideKind int

const (
	sideHead   sideKind = iota // the workspace name
	sideDim                    // the workspace path and the blank line
	sideTab                    // a tab
	sideTabDir                 // a tab's directory, under its tab row
	sidePane                   // a pane: two lines
)

// sideRow is one row of the sidebar, as state. It is comparable, so the cache
// can tell when it changed. text is the name (tab or pane) or the header text;
// detail is the transport and state of a pane.
type sideRow struct {
	kind    sideKind
	text    string
	path    bool // text is a path: shortened from the left to the column width
	detail  string
	dot     badge
	tab     int
	pane    int // pane id; 0 on a tab row
	target  int // index into the selectable targets, -1 for header rows
	active  bool
	focused bool // the focused pane of its tab
	attn    bool // a pane needing attention, or a tab with an unseen done or error
	sel     bool // the sidebar cursor is on this row, and the sidebar has focus
}

// sideRows builds the sidebar rows and the selectable targets in order. It
// reads state only.
func sideRows(m Model) ([]sideRow, []sideTarget) {
	base, full := "no workspace", ""
	if m.cwd != "" {
		base, full = filepath.Base(m.cwd), m.cwd
	}
	rows := []sideRow{
		{kind: sideHead, text: sanitize.Chrome(base), target: -1},
		{kind: sideDim, text: sanitize.Short(full, sidePathMax), path: true, target: -1},
		{kind: sideDim, target: -1},
	}
	var targets []sideTarget
	for ti, t := range m.tabs {
		targets = append(targets, sideTarget{tab: ti})
		rows = append(rows, sideRow{
			kind: sideTab, text: sanitize.Chrome(tabName(t, ti)), dot: tabBadge(t),
			tab: ti, active: ti == m.active, attn: tabUnseen(t), target: len(targets) - 1,
		})
		rows = append(rows, sideRow{kind: sideTabDir, text: sanitize.Short(m.tabDir(t), sidePathMax), path: true, target: -1})
		for _, p := range t.panes {
			targets = append(targets, sideTarget{tab: ti, pane: p.id})
			rows = append(rows, sideRow{
				kind: sidePane, text: sanitize.Chrome(panePlainName(p)), detail: sideTransport(p) + " · " + sideState(p, m.clock()),
				dot: paneBadge(p), tab: ti, pane: p.id, focused: p.id == t.focus,
				attn: needsAttention(p), target: len(targets) - 1,
			})
		}
	}
	cur := min(max(m.sideCur, 0), max(len(targets)-1, 0))
	focus := m.sideFocus && m.sideCols() > 0
	for i := range rows {
		rows[i].sel = focus && rows[i].target >= 0 && rows[i].target == cur
	}
	return rows, targets
}

// panePlainName is the name a pane shows in the sidebar.
func panePlainName(p pane) string {
	switch p.kind {
	case kindPicker:
		return "pick an agent"
	case kindConfig:
		return "config manager"
	case kindPresets:
		return "API-key presets"
	}
	return p.name
}

// sideTransport names how a pane's agent is run.
func sideTransport(p pane) string {
	switch p.kind {
	case kindPicker:
		return "picker"
	case kindConfig:
		return "config"
	case kindPresets:
		return "presets"
	case kindChat:
		if p.chat != nil && p.chat.claude != nil {
			return "stream-json"
		}
		return "acp"
	}
	return "pty"
}

// sideState is the short state of a pane: running, exited 0, limit · 15:42,
// waiting, and so on.
func sideState(p pane, now time.Time) string {
	if paneBadge(p) == badgeLimited {
		if p.limit == nil || p.limit.at.IsZero() {
			return "limit"
		}
		if p.limit.held {
			return "⟳ paused"
		}
		if p.waiting() {
			return "resumes " + countdownText(p.limit.at.Sub(now))
		}
		return "limit · " + p.limit.at.Local().Format("15:04")
	}
	switch p.kind {
	case kindPicker:
		return "empty"
	case kindConfig, kindPresets:
		return "open"
	case kindChat:
		if p.exited {
			return "ended"
		}
		switch chatBadge(p.chat) {
		case badgeError:
			return "error"
		case badgeWaiting:
			return "waiting"
		case badgeWorking:
			return "running"
		case badgeDone:
			return "done"
		}
		return "idle"
	}
	switch {
	case p.session == nil:
		return "starting"
	case p.exited:
		return fmt.Sprintf("exited %d", p.code)
	}
	return "running"
}

// sideContent renders the rows as lines exactly cw cells wide, and the row
// each line belongs to.
func sideContent(th Theme, rows []sideRow, cw int) ([]string, []int) {
	var lines []string
	var owner []int
	for ri, r := range rows {
		switch r.kind {
		case sideHead:
			lines = append(lines, th.Head.Render(padCells(r.text, cw)))
			owner = append(owner, ri)
		case sideDim:
			text := r.text
			if r.path {
				text = shortPath(text, cw)
			}
			lines = append(lines, th.Dim.Render(padCells(text, cw)))
			owner = append(owner, ri)
		case sideTab:
			lines = append(lines, sideTabLine(th, r, cw))
			owner = append(owner, ri)
		case sideTabDir:
			lines = append(lines, th.Dim.Render(padCells("  "+shortPath(r.text, cw-2), cw)))
			owner = append(owner, ri)
		case sidePane:
			l1, l2 := sidePaneLines(th, r, cw)
			lines = append(lines, l1, l2)
			owner = append(owner, ri, ri)
		}
	}
	return lines, owner
}

// shortPath is p fitted to width cells: the home directory as "~" first, then,
// if still too wide, "…" and the longest tail that fits. The tail starts at a
// path separator when that keeps the last element whole ("…/scratchpad/e2e");
// otherwise it is the longest run of runes that fits after the "…". The result
// is never wider than width.
func shortPath(p string, width int) string {
	p = homeShort(p)
	if width <= 0 {
		return ""
	}
	if ansi.StringWidth(p) <= width {
		return p
	}
	const dots = "…"
	dotsW := ansi.StringWidth(dots)
	last := strings.LastIndexByte(p, '/')
	// The leftmost separator up to the last one gives the longest tail with
	// the last element whole.
	for i := 0; i <= last; i++ {
		if p[i] == '/' && dotsW+ansi.StringWidth(p[i:]) <= width {
			return dots + p[i:]
		}
	}
	// Otherwise the longest tail of whole runes that fits after the dots.
	budget := width - dotsW
	start, used := len(p), 0
	for start > 0 {
		_, size := utf8.DecodeLastRuneInString(p[:start])
		w := ansi.StringWidth(p[start-size : start])
		if used+w > budget {
			break
		}
		used += w
		start -= size
	}
	return dots + p[start:]
}

// sideTabLine is "N name" with the tab's badge dot. The active tab is in the
// tab style; an unseen one is underlined.
func sideTabLine(th Theme, r sideRow, cw int) string {
	label := padCells(fmt.Sprintf("%d %s", r.tab+1, r.text), cw-2)
	if r.sel {
		return th.Cursor.Render(padCells(label+" ●", cw))
	}
	st := th.TabInactive
	if r.active {
		st = th.TabActive
	}
	if r.attn {
		st = st.Underline(true)
	}
	return st.Render(label) + " " + badgeDot(th, r.dot)
}

// sidePaneLines is a pane's two lines: "  ● name *" (the * marks attention),
// then "    transport · state".
func sidePaneLines(th Theme, r sideRow, cw int) (string, string) {
	mark := ""
	if r.attn {
		mark = " *"
	}
	name := ansi.Truncate(r.text, max(1, cw-4-lipgloss.Width(mark)), "…")
	detail := ansi.Truncate(r.detail, max(1, cw-4), "…")
	if r.sel {
		return th.Cursor.Render(padCells("  ● "+name+mark, cw)), th.Cursor.Render(padCells("    "+detail, cw))
	}
	nameStyle := th.Label
	if r.focused {
		nameStyle = th.LabelFocus
	}
	l1 := padCells("  "+badgeDot(th, r.dot)+" "+nameStyle.Render(name+mark), cw)
	l2 := th.Dim.Render(padCells("    "+detail, cw))
	return l1, l2
}

// sideCache keeps the last content lines. They are rebuilt only when the rows,
// the width or the theme changed.
type sideCache struct {
	rows  []sideRow
	cw    int
	theme string
	lines []string
	owner []int
	ok    bool
}

// content returns the content lines for rows, from the cache when it matches.
// A nil cache renders every time.
func (c *sideCache) content(th Theme, rows []sideRow, cw int) ([]string, []int) {
	if c == nil {
		return sideContent(th, rows, cw)
	}
	if c.ok && c.cw == cw && c.theme == th.Name && slices.Equal(c.rows, rows) {
		return c.lines, c.owner
	}
	c.lines, c.owner = sideContent(th, rows, cw)
	c.rows, c.cw, c.theme, c.ok = rows, cw, th.Name, true
	return c.lines, c.owner
}

// sideView is the sidebar as it shows in a window h lines tall: the rows and
// targets, every content line with its row, and the first line shown.
type sideView struct {
	rows    []sideRow
	targets []sideTarget
	lines   []string
	owner   []int
	start   int
}

// buildSide is the sidebar for the model in a column of h lines, content cw cells wide.
func buildSide(m Model, cw, h int) sideView {
	rows, targets := sideRows(m)
	lines, owner := m.side.content(m.theme, rows, cw)
	return sideView{rows: rows, targets: targets, lines: lines, owner: owner, start: sideStart(lines, owner, rows, h, m.sideOff)}
}

// sideStart is the first line shown: the scroll offset off, moved if needed so
// the cursor's row is in the h lines.
func sideStart(lines []string, owner []int, rows []sideRow, h, off int) int {
	n := len(lines)
	start := min(max(0, off), max(0, n-h))
	cs, ce := -1, -1
	for y, o := range owner {
		if rows[o].sel {
			if cs < 0 {
				cs = y
			}
			ce = y
		}
	}
	if h <= 0 || cs < 0 {
		return start
	}
	if ce >= start+h {
		start = ce - h + 1
	}
	if cs < start {
		start = cs
	}
	return min(max(0, start), max(0, n-h))
}

// sidebarFrame is the sidebar column: exactly h lines, each sw cells wide with
// its right border, the same border the panes use.
func sidebarFrame(m Model, sw, h int) []string {
	sv := buildSide(m, sw-1, h)
	border := m.theme.Border.Render("│")
	out := make([]string, max(0, h))
	for y := range out {
		l := padCells("", sw-1)
		if i := sv.start + y; i < len(sv.lines) {
			l = sv.lines[i]
		}
		out[y] = l + border
	}
	return out
}

// sideHeight is the number of lines the sidebar column has: every row above the status line.
func (m Model) sideHeight() int { return max(0, m.height-1) }

// sideFollow stores the scroll offset that shows the cursor, so a key move
// and a later wheel move start from what is on screen.
func (m Model) sideFollow() Model {
	if m.sideCols() == 0 {
		return m
	}
	m.sideOff = buildSide(m, m.sideCols()-1, m.sideHeight()).start
	return m
}

// sideKey handles a key while the sidebar has focus. Keys it does not use do nothing.
func (m Model) sideKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.notice = ""
	if ref := m.sideConfirm; ref.pane != 0 {
		m.sideConfirm = closeRef{}
		if !m.closeStillAsked(ref) {
			m.notice = "close cancelled: the pane changed"
			return m, nil
		}
		if msg.String() == "y" {
			return m.closeSidePane(ref.sideTarget)
		}
		m.notice = "close cancelled"
		return m, nil
	}
	_, targets := sideRows(m)
	if len(targets) == 0 {
		return m, nil
	}
	cur := m.sideCurrent(len(targets))
	t := targets[cur]
	m.sideCur = cur
	switch msg.String() {
	case "esc":
		m.sideFocus = false
	case "j", "down":
		m.sideCur = min(cur+1, len(targets)-1)
	case "k", "up":
		m.sideCur = max(cur-1, 0)
	case "enter":
		m.sideFocus = false
		return m.jumpSide(t)
	case "x":
		return m.askCloseSide(t)
	case "r":
		m.sideFocus = false
		m.active = t.tab
		return m.startRename()
	}
	return m.sideFollow(), nil
}

// sideCurrent is the sidebar cursor, clamped to the n targets.
func (m Model) sideCurrent(n int) int {
	return min(max(m.sideCur, 0), max(n-1, 0))
}

// jumpSide makes the tab of t active and focuses its pane (the same as the
// attention jump). A tab row only switches tabs.
func (m Model) jumpSide(t sideTarget) (Model, tea.Cmd) {
	if t.tab < 0 || t.tab >= len(m.tabs) {
		return m, nil
	}
	m.active = t.tab
	if t.pane != 0 {
		if m.cur().index(t.pane) >= 0 {
			m.cur().focus = t.pane
		}
	}
	cmd := m.syncSizes()
	return m, cmd
}

// askCloseSide closes the pane of t. A pane whose agent is running asks for y first.
func (m Model) askCloseSide(t sideTarget) (Model, tea.Cmd) {
	if t.pane == 0 {
		m.notice = "select a pane row to close it"
		return m, nil
	}
	tb := m.tabs[t.tab]
	i := tb.index(t.pane)
	if i < 0 {
		return m, nil
	}
	p := tb.panes[i]
	if paneRunning(p) && !m.confirmCloseOff {
		m.sideConfirm = closeRef{sideTarget: t, sess: p.sess}
		return m, nil
	}
	return m.closeSidePane(t)
}

// paneOf returns the pane a target names, if it is still in its tab.
func (m Model) paneOf(t sideTarget) (pane, bool) {
	if t.tab < 0 || t.tab >= len(m.tabs) {
		return pane{}, false
	}
	tb := m.tabs[t.tab]
	i := tb.index(t.pane)
	if i < 0 {
		return pane{}, false
	}
	return tb.panes[i], true
}

// closeStillAsked reports whether the pane a close was asked about is still
// there, still running (or busy), and still the same launch: a relaunch of
// the pane (auto-resume) keeps its ID, so the launch number is what changed.
func (m Model) closeStillAsked(ref closeRef) bool {
	p, ok := m.paneOf(ref.sideTarget)
	return ok && p.sess == ref.sess && paneRunning(p)
}

// tabStillAsked reports whether the tab a tab close was asked about is still
// at the position it was asked about, and is the active tab that the close acts on.
func (m Model) tabStillAsked(ref tabAskRef) bool {
	return ref.index >= 0 && ref.index < len(m.tabs) && m.tabs[ref.index] == ref.tab && m.active == ref.index
}

// closeSidePane closes pane t.pane in tab t.tab. The tab becomes the active one,
// and the pane closes as prefix x would close it.
func (m Model) closeSidePane(t sideTarget) (Model, tea.Cmd) {
	if t.tab < 0 || t.tab >= len(m.tabs) || m.tabs[t.tab].index(t.pane) < 0 {
		return m, nil
	}
	m.active = t.tab
	m.cur().focus = t.pane
	next, cmd := m.closeFocused()
	return next.(Model).sideFollow(), cmd
}

// sideMouse handles a mouse event on the sidebar column. A left press on a row
// jumps to it; the wheel scrolls.
func (m Model) sideMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	sv := buildSide(m, m.sideCols()-1, m.sideHeight())
	if tea.MouseEvent(msg).IsWheel() && msg.Action == tea.MouseActionPress {
		delta := sideWheelLines
		if msg.Button == tea.MouseButtonWheelUp {
			delta = -sideWheelLines
		}
		m.sideOff = min(max(0, sv.start+delta), max(0, len(sv.lines)-m.sideHeight()))
		return m, nil
	}
	if !pressLeft(msg) {
		return m, nil
	}
	line := sv.start + msg.Y
	if msg.Y < 0 || line >= len(sv.owner) {
		return m, nil
	}
	row := sv.rows[sv.owner[line]]
	if row.target < 0 {
		return m, nil
	}
	m.sideFocus = false
	m.sideCur = row.target
	next, cmd := m.jumpSide(sideTarget{tab: row.tab, pane: row.pane})
	return next.sideFollow(), cmd
}

// sidebarRowText describes the sidebar settings in use, for the help overlay.
func sidebarRowText(m Model) string {
	s := onOff(m.sidebar) + ", " + strconv.Itoa(clampSideWidth(m.sideWidth)) + " columns"
	if m.sidebar && m.sideCols() == 0 {
		s += " (hidden: window under " + strconv.Itoa(sideMinWindow) + " columns)"
	}
	return s
}
