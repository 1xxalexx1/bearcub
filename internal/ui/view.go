//go:build unix

package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// Column widths for the agent table. The name column is at least colName
// wide and grows to fit its longest label; the status column is colStatus,
// which leaves two spaces before the version or path.
const (
	colName    = 30
	colStatus  = 9
	colVersion = 18
	colPathMin = 12 // the path column is shown only with this much room
)

// renderView draws the tab bar on the first row (when there is room), the
// active tab's panes below it, and the status line on the last row. It reads
// state only. The result is exactly W x H cells.
func renderView(m Model) string {
	if m.width <= 0 || m.height <= 0 {
		return "starting…"
	}
	t := m.cur()
	rects := m.visibleRects()
	var boxes []box
	drawn := make(map[int]bool, len(t.panes))
	for _, p := range t.panes {
		r, ok := rects[p.id]
		if !ok {
			continue
		}
		drawn[p.id] = true
		iw, ih := max(1, r.W-2), max(1, r.H-2)
		boxes = append(boxes, box{
			rect:    r,
			title:   paneTitle(p, m.prefixName(), m.clock(), r.W-6),
			footer:  paneFooter(p),
			dot:     paneBadge(p),
			hasDot:  true,
			focused: p.id == t.focus,
			body:    m.paneBody(p, p.id == t.focus, iw, ih),
		})
	}
	m.bodies.prune(drawn)
	lines := m.frameLines(boxes)
	if m.pal.open {
		lines = overlayPalette(lines, m, m.width, m.height)
	}
	if m.bcast.open {
		lines = overlayBroadcast(lines, m, m.width, m.height)
	}
	if m.help.open {
		lines = overlayHelp(lines, m, m.width, m.height)
	}
	if m.resumeView.open {
		lines = overlayResumeLog(lines, m, m.width, m.height)
	}
	return strings.Join(lines, "\n")
}

// overlayOpen reports whether an overlay is drawn over the panes. Keys go to
// the overlay first (handleKey), and the pane bodies under it are not counted
// as shown.
func (m Model) overlayOpen() bool {
	return m.pal.open || m.bcast.open || m.help.open || m.resumeView.open
}

// frameInputs is everything frameLines builds the frame from. Two calls with
// equal inputs give the same lines, so the last result is reused when they match.
type frameInputs struct {
	w, h, bw, bh int
	theme        string
	hasTabs      bool
	tabs         string
	hasSide      bool
	side         []string
	status       string
	boxes        []box
}

// frameCache keeps the last frame built by frameLines and the inputs it came
// from. It is a pointer so the copies of Model that Update returns share it.
// composed counts the frames actually built (tests read it).
type frameCache struct {
	valid    bool
	in       frameInputs
	out      []string
	composed int
}

func (c *frameCache) hit(in frameInputs) bool {
	return c != nil && c.valid && sameFrameInputs(c.in, in)
}

func sameFrameInputs(a, b frameInputs) bool {
	if a.w != b.w || a.h != b.h || a.bw != b.bw || a.bh != b.bh || a.theme != b.theme ||
		a.hasTabs != b.hasTabs || a.tabs != b.tabs || a.hasSide != b.hasSide ||
		a.status != b.status || !sameStrings(a.side, b.side) || len(a.boxes) != len(b.boxes) {
		return false
	}
	for i := range a.boxes {
		x, y := a.boxes[i], b.boxes[i]
		if x.rect != y.rect || x.title != y.title || x.footer != y.footer ||
			x.dot != y.dot || x.hasDot != y.hasDot || x.focused != y.focused ||
			!sameStrings(x.body, y.body) {
			return false
		}
	}
	return true
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// frameLines returns the frame before the overlays, exactly H lines: the tab
// bar (when there is room), the panes with the sidebar column beside them, and
// the status line. The result is a fresh slice the caller may change. It is
// reused while its inputs (the screen, theme, tab bar, sidebar, status line and
// every pane's box, title, badge and body) are unchanged since the last call.
func (m Model) frameLines(boxes []box) []string {
	w, h := m.width, m.height
	bw, bh := m.bounds().W, m.bounds().H
	in := frameInputs{w: w, h: h, bw: bw, bh: bh, theme: m.theme.Name, boxes: boxes}
	in.hasTabs = tabRows(h) == 1
	if in.hasTabs {
		in.tabs = tabBar(m, bw)
	}
	side := m.sideCols()
	var col []string
	if side > 0 {
		col = sidebarFrame(m, side, h-1)
		in.hasSide, in.side = true, col
	}
	in.status = statusLine(m, w)

	c := m.frame
	if c.hit(in) {
		return append([]string(nil), c.out...)
	}
	// The panes and the tab bar take the columns right of the sidebar; the
	// sidebar column runs down every row above the status line.
	var lines []string
	if in.hasTabs {
		lines = append(lines, in.tabs)
	}
	lines = append(lines, composeFrame(m.theme, bw, bh, boxes)...)
	if side > 0 {
		for y := range lines {
			lines[y] = col[y] + lines[y]
		}
	}
	lines = append(lines, in.status)
	if c != nil {
		c.composed++
		c.valid, c.in, c.out = true, in, lines
		return append([]string(nil), lines...)
	}
	return lines
}

// paneTitle is the text on the pane's top border, cut to width cells. The
// budget is the box width less 6 (the corners, the dot and the spaces around
// the text, see setLabel). The auto-resume suffix keeps priority (titleFit).
func paneTitle(p pane, pfx string, now time.Time, width int) string {
	switch {
	case p.kind == kindPicker:
		return "pick an agent"
	case p.kind == kindChat:
		return chatTitle(p, pfx, now, width)
	case p.kind == kindConfig:
		return "config manager"
	case p.kind == kindPresets:
		return "API-key presets"
	case p.session == nil:
		return sessionName(p) + " · starting…"
	case p.exited:
		return titleFit(sessionName(p), fmt.Sprintf(" · exited (code %d)", p.code), p, pfx, now, width)
	default:
		return titleFit(sessionName(p), " · running", p, pfx, now, width)
	}
}

// sessionName is the agent name a PTY pane shows, with its preset when it has one.
func sessionName(p pane) string {
	if p.preset != "" {
		return p.name + " · preset " + p.preset
	}
	return p.name
}

// paneFooter is the text on the pane's bottom border, if any.
func paneFooter(p pane) string {
	if p.kind == kindSession && p.exited {
		return "enter: pick another agent"
	}
	if p.kind == kindChat {
		return chatFooter(p)
	}
	if p.kind == kindConfig {
		return "tab column · esc picker"
	}
	if p.kind == kindPresets {
		return "esc picker"
	}
	return ""
}

// bodyKey is what a session pane's rendered body depends on. The screen
// itself is covered by the pane's output generation (gen) and launch (sess):
// the emulator changes only when output is written, and a new launch resets
// it. The rest is the size, focus, running state and theme. The cursor
// position is part of the screen, so it needs no key of its own.
type bodyKey struct {
	sess, gen        uint64
	iw, ih           int
	cols, rows       int
	focused, running bool
	theme            string
	// copy mode (copy.go): the view, the selection and the search. Zero when off.
	copyOn            bool
	cmTop, cmCur, cmA int
	cmSel, cmNew      bool
	cmQuery, cmInput  string
	cmSearching       bool
}

// bodyEntry is one cached session body.
type bodyEntry struct {
	key   bodyKey
	lines []string
}

// bodyCache holds the last rendered body of each session pane, by pane id.
// Only View and Update call it, both on the UI goroutine.
type bodyCache struct {
	m map[int]bodyEntry
}

func newBodyCache() *bodyCache { return &bodyCache{m: make(map[int]bodyEntry)} }

// prune drops the entries of panes that are no longer drawn.
func (c *bodyCache) prune(keep map[int]bool) {
	if c == nil {
		return
	}
	for id := range c.m {
		if !keep[id] {
			delete(c.m, id)
		}
	}
}

// sessionBody returns the body of a running or exited session pane, rendering
// it only when the key changed since the last View. A nil cache renders every
// time.
func (m Model) sessionBody(p pane, focused bool, iw, ih int) []string {
	key := bodyKey{
		sess: uint64(p.sess), gen: p.gen,
		iw: iw, ih: ih, cols: p.cols, rows: p.rows,
		focused: focused, running: p.running(),
		theme: m.theme.Name,
	}
	if s := p.cm; s != nil {
		key.copyOn = true
		key.cmTop, key.cmCur, key.cmA = s.Top, s.Cursor, s.Anchor
		key.cmSel, key.cmNew = s.Selecting, s.NewOutput
		key.cmQuery, key.cmInput, key.cmSearching = s.Query, string(s.Input), s.Searching
	}
	if c := m.bodies; c != nil {
		if e, ok := c.m[p.id]; ok && e.key == key {
			return e.lines
		}
	}
	var out []string
	if p.cm != nil {
		out = fitLines(copyBody(p, iw, ih), iw, ih)
	} else {
		lines := strings.Split(p.session.Emulator().Render(), "\n")
		if focused && p.running() {
			if x, y, visible := p.session.Emulator().Cursor(); visible && y < len(lines) {
				lines[y] = overlayCursor(lines[y], x, iw)
			}
		}
		out = fitLines(lines, iw, ih)
	}
	if c := m.bodies; c != nil {
		c.m[p.id] = bodyEntry{key: key, lines: out}
	}
	return out
}

// paneBody returns exactly ih lines, each exactly iw cells wide.
func (m Model) paneBody(p pane, focused bool, iw, ih int) []string {
	if p.kind == kindSession && p.session != nil {
		return m.sessionBody(p, focused, iw, ih)
	}
	var lines []string
	switch {
	case p.kind == kindPicker:
		lines = m.pickerLines(p, iw, ih)
	case p.kind == kindChat:
		lines = chatLines(m.theme, p, iw, ih)
	case p.kind == kindConfig:
		lines = configLines(m.theme, p.cfg, iw, ih, !m.overlayOpen())
	case p.kind == kindPresets:
		lines = presetsLines(m.theme, m.presets, m.agents, m.presetsReady, p.pres, iw, ih)
	case p.session == nil:
		lines = []string{"starting…"}
	}
	return fitLines(lines, iw, ih)
}

// fitLines clips or pads lines to exactly h lines of w cells each. Clipping
// uses the ANSI-aware truncate, so a line wider than the pane cannot push the
// frame out of shape.
func fitLines(lines []string, w, h int) []string {
	out := make([]string, h)
	for i := range out {
		l := ""
		if i < len(lines) {
			l = ansi.Truncate(lines[i], w, "")
		}
		if d := w - lipgloss.Width(l); d > 0 {
			l += strings.Repeat(" ", d)
		}
		out[i] = l
	}
	return out
}

// noAgentsHint is the picker's first-run text, shown above the list when no
// agent was found on PATH.
const noAgentsHint = "No coding agents found on PATH. Install one (claude, codex, vibe, opencode, hermes, gemini, …) or add your own with [[agent]] in config.toml. `bearcub doctor` checks your setup; r rescans."

// anyFound reports whether detection found at least one agent.
func anyFound(list []agents.Agent) bool {
	for _, a := range list {
		if a.Found {
			return true
		}
	}
	return false
}

// pickerLines is the agent list for a picker pane, scrolled so the cursor
// stays visible when the pane is shorter than the list. iw is the pane's inner
// width, used to wrap the no-agents hint.
func (m Model) pickerLines(p pane, iw, ih int) []string {
	pl := m.pickerList(p, iw)
	start := pickerWindow(len(pl.lines), pl.cursorLine, ih)
	return pl.lines[start:min(len(pl.lines), start+ih)]
}

// pickerList is the picker pane's lines before scrolling. rowAt has one entry
// per line: the index in m.rows() of a selectable agent line, or -1 for a line
// that is not one (hint, header, divider, notice, error). cursorLine is the
// line the cursor is on.
type pickerList struct {
	lines      []string
	rowAt      []int
	cursorLine int
}

// pickerList lays out the picker of pane p at inner width iw.
func (m Model) pickerList(p pane, iw int) pickerList {
	var pl pickerList
	add := func(line string, row int) {
		pl.lines = append(pl.lines, line)
		pl.rowAt = append(pl.rowAt, row)
	}
	if m.loading {
		add("detecting…", -1)
	} else {
		if !anyFound(m.agents) {
			for _, l := range wrapText(noAgentsHint, iw) {
				add(l, -1)
			}
		}
		rows := m.rows()
		cols := pickerLayout(iw, pickerWidest(rows))
		add(tableHeader(m.theme, cols), -1)
		if len(m.agents) == 0 {
			add(m.theme.Missing.Render("no agents in the registry"), -1)
		}
		cur := resolveCursor(rows, p)
		for i, r := range rows {
			if i == cur {
				pl.cursorLine = len(pl.lines)
			}
			row := -1
			if r.selectable() {
				row = i
			}
			add(pickRowLine(m.theme, r, i == cur, cols), row)
		}
	}
	if p.err != "" {
		add(m.theme.Err.Render(p.err), -1)
	}
	return pl
}

// pickerWindow is the first line shown when a picker of total lines is drawn
// in ih lines, scrolled so the cursor line stays visible.
func pickerWindow(total, cursorLine, ih int) int {
	if total <= ih {
		return 0
	}
	return min(max(0, cursorLine-ih+1), total-ih)
}

// pickCols is the picker's column layout at one width: the name column, the
// status column, then the version and path columns (0 when hidden).
type pickCols struct {
	name, status, version, path int
}

// pickerLayout lays the picker out in iw cells. The name column fits the
// longest label (longest, in cells) with its cursor mark and a two-space gap.
// When the screen is narrow the version column goes first, then the path, so
// the name and the status keep their room.
func pickerLayout(iw, longest int) pickCols {
	name := max(colName, longest+4)
	switch {
	case name+colStatus+colVersion+colPathMin <= iw:
		return pickCols{name: name, status: colStatus, version: colVersion, path: iw - name - colStatus - colVersion}
	case name+colStatus+colPathMin <= iw:
		return pickCols{name: name, status: colStatus, path: iw - name - colStatus}
	}
	status := min(colStatus, iw)
	return pickCols{name: max(0, iw-status), status: status}
}

// pickerWidest is the width of the longest picker label in rows.
func pickerWidest(rows []pickRow) int {
	w := 0
	for _, r := range rows {
		if !r.sep {
			w = max(w, lipgloss.Width(r.label()))
		}
	}
	return w
}

// padCell is s cut to w cells and padded to exactly w. s may carry styles.
func padCell(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "")
	return s + strings.Repeat(" ", max(0, w-lipgloss.Width(s)))
}

func tableHeader(th Theme, cols pickCols) string {
	var b strings.Builder
	b.WriteString(padCell(th.Head.Render("AGENT"), cols.name))
	b.WriteString(padCell(th.Head.Render("STATUS"), cols.status))
	if cols.version > 0 {
		b.WriteString(padCell(th.Head.Render("VERSION"), cols.version))
	}
	if cols.path > 0 {
		b.WriteString(th.Head.Render("PATH"))
	}
	return b.String()
}

// pickRowLine is one picker line laid out in cols. The label is cut from the
// middle when it is too long, so the end of a preset name still shows. A chat
// line shows the ACP binary it launches.
func pickRowLine(th Theme, r pickRow, selected bool, cols pickCols) string {
	if r.sep {
		return th.Dim.Render("── not found ──")
	}
	a := r.agent
	status := th.Missing.Render("missing")
	if r.found() {
		status = th.Found.Render("found")
	}
	label := cutMiddle(r.label(), max(0, cols.name-4))
	name := "  " + label
	if selected {
		name = th.Cursor.Render("› " + label)
	}
	version := versionCell(a)
	switch {
	case r.kind == rowACP:
		version = "acp"
	case r.kind == rowStream:
		version = "stream-json"
	case !a.Found && a.Reason != "" && a.Reason != agents.ReasonNotFound:
		version = th.Err.Render(a.Reason)
	case a.Err != "":
		version = th.Err.Render(truncate(sanitize.Short(a.Err, 120), colVersion-2))
	}
	var b strings.Builder
	b.WriteString(padCell(name, cols.name))
	b.WriteString(padCell(status, cols.status))
	if cols.version > 0 {
		b.WriteString(padCell(ansi.Truncate(version, colVersion-2, "…"), cols.version))
	}
	if cols.path > 0 {
		b.WriteString(padCell(ansi.Truncate(r.path(), cols.path, "…"), cols.path))
	}
	return b.String()
}

// overlayCursor draws the cursor as a reverse-video cell at column x, since
// Bubble Tea v1 cannot place the real terminal cursor.
func overlayCursor(line string, x, width int) string {
	left := ansi.Truncate(line, x, "")
	if w := lipgloss.Width(left); w < x {
		left += strings.Repeat(" ", x-w)
	}
	ch := ansi.Strip(ansi.Cut(line, x, x+1))
	if ch == "" {
		ch = " "
	}
	right := ansi.Cut(line, x+1, width)
	return left + "\x1b[7m" + ch + "\x1b[27m" + right
}

// statusLine is the one global row at the bottom: the leading notes (zoom,
// paused), the notice if any, then the key hints for the focused pane. It is
// exactly w cells wide.
func statusLine(m Model, w int) string {
	// The leading notes show even when the notice is long.
	var lead []string
	if m.cur().zoom {
		lead = append(lead, "zoom")
	}
	if n := pausedNote(m); n != "" {
		lead = append(lead, n)
	}
	pre := ""
	if len(lead) > 0 {
		pre = m.theme.Dim.Inherit(m.theme.Status).Render(" " + strings.Join(lead, " · ") + " ·")
		pre = ansi.Truncate(pre, w, "")
	}
	w = max(0, w-lipgloss.Width(pre))

	hints := statusText(m)
	note := ""
	if q := m.activeQuestion(); q != "" {
		// An open prompt shows its question, whatever the notice says.
		note = q
	} else if m.notice != "" && !m.resumeView.open {
		// The history overlay keeps its close hint on the row: no notice there (the events are in the history).
		note = m.notice
	}
	text := hints
	if note != "" {
		text = " " + note + " ·" + hints
		if lipgloss.Width(text) > w {
			text = noticeWithHelp(note, expandPrefix("{prefix} ? help", m.prefixName()), w)
		}
	}
	text = ansi.Truncate(text, w, "")
	if d := w - lipgloss.Width(text); d > 0 {
		text += strings.Repeat(" ", d)
	}
	return pre + m.theme.Status.Render(text)
}

// noticeWithHelp is the status row when a notice does not fit beside the key
// hints: the notice is cut from the middle, and the help hint keeps the right
// edge (" ctrl-a ? help", or the shorter " ctrl-a ?" on a very narrow screen).
// Where neither leaves the notice room, the row is the notice alone. The
// result is exactly w cells when w allows it.
func noticeWithHelp(note, help string, w int) string {
	const minNote = 4 // cells the notice keeps beside the hint
	for _, tail := range []string{" " + help, " " + strings.TrimSuffix(help, " help")} {
		room := w - lipgloss.Width(tail)
		if room < minNote {
			continue
		}
		head := " " + cutMiddle(note, room-3) + " ·"
		return padCells(head, room) + tail
	}
	return padCells(" "+note+" ·", w)
}

// cutMiddle cuts s to at most n cells, keeping its start and its end with "…"
// between them, so the end of a notice (often its outcome) still shows.
func cutMiddle(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= n {
		return s
	}
	if n == 1 {
		return "…"
	}
	r := []rune(s)
	head := n / 2
	tail := n - 1 - head
	out := string(r[:head]) + "…" + string(r[len(r)-tail:])
	return ansi.Truncate(out, n, "…")
}

// statusText is the key hint text for the current state, with the prefix
// name filled in. "{prefix}:"-style hints mark the prefix key; the keys after
// it are the pane commands.
func statusText(m Model) string {
	return expandPrefix(keyHints(m), m.prefixName())
}

// keyHints is statusText before the prefix name is filled in: {prefix} stands
// for it.
func keyHints(m Model) string {
	if m.resumeView.open {
		return resumeLogStatusText(m)
	}
	if m.help.open {
		return helpStatusText(m)
	}
	if m.bcast.open {
		return broadcastStatusText(m)
	}
	if m.pal.open {
		return " palette · type to filter · enter run · esc close · up/down move"
	}
	if m.renaming {
		return " rename tab: " + string(m.renameBuf) + "▏ · enter ok · esc cancel"
	}
	if m.dirIn.open {
		return dirStatusText(m)
	}
	if s, ok := layoutStatusText(m); ok {
		return s
	}
	if m.sideFocus && m.sideCols() > 0 {
		return " sidebar · j/k move · enter jump · x close · r rename · esc back to panes"
	}
	if m.prefix {
		return " {prefix} … | side · - stacked · h/j/k/l move · x close · z zoom · c new tab · n/p 1-9 switch · , rename · & close tab · s sidebar · S focus sidebar · b broadcast · ? help · q quit"
	}
	t := m.cur()
	i := t.index(t.focus)
	if i < 0 {
		return ""
	}
	p := t.panes[i]
	if p.kind == kindSession && p.cm != nil && p.session != nil {
		return copyStatusText(p, m.prefixName())
	}
	switch {
	case p.kind == kindPicker:
		return " j/k move · enter launch · r rescan · {prefix} then: | side · - stacked · q quit"
	case p.exited:
		return " enter: pick another agent · {prefix} then: | side · - stacked · q quit"
	case p.kind == kindChat:
		return chatStatusText(p, m.prefixName())
	case p.kind == kindPresets:
		return presetsStatusText(p)
	case p.kind == kindConfig:
		return " config: j/k move · enter expand · tab column · x toggle · p plan · a apply · u backups · r drift · i import · esc picker"
	default:
		return " {prefix} then: | side · - stacked · h/j/k/l move · x close · z zoom · R auto-resume · q quit"
	}
}

// versionCell returns the plain version text, or a dash when the agent has
// none.
func versionCell(a agents.Agent) string {
	if !a.Found {
		return "-"
	}
	if a.Version == "" {
		return "?"
	}
	return truncate(sanitize.Short(a.Version, 120), colVersion-2)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return fmt.Sprintf("%s…", string(r[:n-1]))
}
