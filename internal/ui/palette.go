//go:build unix

package ui

// The command palette (M8). The prefix and : open it anywhere; ctrl-p opens it when
// the focused pane is a picker or a chat (a PTY pane gets ctrl-p for the
// agent). While it is open it takes every key. Each command runs the same
// handler as its key, so running it changes state exactly as the key does.
// Rendering is pure: View draws the overlay from the palette state.

import (
	"cmp"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/layout"
)

// Palette box limits. It is clipped further on small screens.
const (
	paletteMaxW = 70
	paletteMaxH = 16
)

// command is one palette entry. enabled decides whether it is listed for the
// current state; run does the work and returns the new state.
type command struct {
	name    string
	hint    string // key shown right-aligned, with {prefix} for the prefix key; empty when there is none
	enabled func(Model) bool
	// blocked, when set, lists the command even when it cannot run: it returns
	// the reason (non-empty) shown in place of the hint. enabled is not used then.
	blocked func(Model) string
	run     func(Model) (Model, tea.Cmd)
}

// palette is the palette state in Model. query is the filter text, cursor the
// index into the filtered list.
type palette struct {
	open   bool
	query  []rune
	cursor int
	// listing is true while the palette lists the sessions of an ACP agent
	// (resume <agent> chat…) instead of commands. agent is that agent.
	listing  bool
	sessions []acp.SessionInfo
	agent    agents.Agent
	// layoutAct is set while the palette lists the saved layout names (open
	// or delete). names are read when the palette opens (layouts.go).
	layoutAct layoutAction
	names     []string
}

// focusedPane returns the index and the pane of the focused pane of the
// active tab, or -1 and nil.
func (m Model) focusedPane() (int, *pane) {
	t := m.cur()
	i := t.index(t.focus)
	if i < 0 {
		return -1, nil
	}
	return i, &t.panes[i]
}

// paletteAllowed reports whether ctrl-p opens the palette: the focused pane
// is a picker or a chat. A PTY pane gets the key.
func (m Model) paletteAllowed() bool {
	_, p := m.focusedPane()
	if p != nil && p.kind == kindPresets {
		// Ctrl-p is not a palette key while a key is being typed.
		return p.pres == nil || p.pres.mode != presetsTyping
	}
	return p != nil && (p.kind == kindPicker || p.kind == kindChat || p.kind == kindConfig)
}

// openPalette opens an empty palette.
func (m Model) openPalette() Model {
	m.pal = palette{open: true}
	return m
}

// themeCommand switches the theme for this session only; config.toml is not written.
func themeCommand(name string) func(Model) (Model, tea.Cmd) {
	return func(m Model) (Model, tea.Cmd) { return m.applyTheme(name), nil }
}

// staticCommands is the fixed part of the registry. Prefix commands run the
// prefix handler with their key; chat commands run the chat key handler.
func staticCommands() []command {
	always := func(Model) bool { return true }
	focused := func(m Model) bool { _, p := m.focusedPane(); return p != nil }
	notPicker := func(m Model) bool { _, p := m.focusedPane(); return p != nil && p.kind != kindPicker }
	ptyFocused := func(m Model) bool {
		_, p := m.focusedPane()
		return p != nil && p.kind == kindSession && p.session != nil
	}
	multiTabs := func(m Model) bool { return len(m.tabs) > 1 }
	multiPane := func(m Model) bool { return len(m.cur().panes) > 1 }
	chatReady := func(m Model) bool {
		_, p := m.focusedPane()
		return p != nil && p.kind == kindChat && !p.exited && p.chat != nil && p.chat.ready
	}
	chatBusy := func(m Model) bool {
		_, p := m.focusedPane()
		return chatReady(m) && p.chat.busy
	}
	chatFocused := func(m Model) bool {
		_, p := m.focusedPane()
		return p != nil && p.kind == kindChat && p.chat != nil
	}
	tabHasAgent := func(m Model) bool {
		for _, p := range m.cur().panes {
			if (p.kind == kindChat && p.chat != nil) || p.running() {
				return true
			}
		}
		return false
	}
	prefix := func(k string) func(Model) (Model, tea.Cmd) {
		return func(m Model) (Model, tea.Cmd) {
			next, cmd := m.prefixKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
			return next.(Model), cmd
		}
	}
	chatKey := func(k tea.KeyMsg) func(Model) (Model, tea.Cmd) {
		return func(m Model) (Model, tea.Cmd) {
			i, _ := m.focusedPane()
			if i < 0 {
				return m, nil
			}
			next, cmd := m.chatKey(i, k)
			return next.(Model), cmd
		}
	}
	return []command{
		{name: "split vertical", hint: "{prefix} |", enabled: focused, run: prefix("|")},
		{name: "split horizontal", hint: "{prefix} -", enabled: focused, run: prefix("-")},
		{name: "close pane", hint: "{prefix} x", enabled: focused, run: prefix("x")},
		{name: "zoom", hint: "{prefix} z", enabled: focused, run: prefix("z")},
		{name: "focus left", hint: "{prefix} h", enabled: focused, run: prefix("h")},
		{name: "focus right", hint: "{prefix} l", enabled: focused, run: prefix("l")},
		{name: "focus up", hint: "{prefix} k", enabled: focused, run: prefix("k")},
		{name: "focus down", hint: "{prefix} j", enabled: focused, run: prefix("j")},
		{name: "resize: grow left", hint: "{prefix} H", enabled: focused, run: prefix("H")},
		{name: "resize: grow down", hint: "{prefix} J", enabled: focused, run: prefix("J")},
		{name: "resize: grow up", hint: "{prefix} K", enabled: focused, run: prefix("K")},
		{name: "resize: grow right", hint: "{prefix} L", enabled: focused, run: prefix("L")},
		{name: "resize: equalise splits", hint: "{prefix} =", enabled: always, run: prefix("=")},
		{name: "new tab", hint: "{prefix} c", enabled: always, run: prefix("c")},
		{name: "next tab", hint: "{prefix} n", enabled: always, run: prefix("n")},
		{name: "previous tab", hint: "{prefix} p", enabled: always, run: prefix("p")},
		{name: "rename tab", hint: "{prefix} ,", enabled: always, run: prefix(",")},
		{name: "new tab in directory…", hint: "", enabled: always, run: func(m Model) (Model, tea.Cmd) { return m.openDirPrompt(true), nil }},
		{name: "set tab directory…", hint: "", enabled: always, run: func(m Model) (Model, tea.Cmd) { return m.openDirPrompt(false), nil }},
		{name: "close tab", hint: "{prefix} &", enabled: always, run: prefix("&")},
		{name: "move tab left", hint: "{prefix} <", enabled: multiTabs, run: prefix("<")},
		{name: "move tab right", hint: "{prefix} >", enabled: multiTabs, run: prefix(">")},
		{name: "swap pane with previous", hint: "{prefix} {", enabled: multiPane, run: prefix("{")},
		{name: "swap pane with next", hint: "{prefix} }", enabled: multiPane, run: prefix("}")},
		{name: "break pane out to new tab", hint: "{prefix} !", enabled: multiPane, run: prefix("!")},
		{name: "jump to next attention", hint: "{prefix} a", enabled: always, run: prefix("a")},
		{name: "toggle sidebar", hint: "{prefix} s", enabled: always, run: prefix("s")},
		{name: "focus sidebar", hint: "{prefix} S", enabled: always, run: prefix("S")},
		{name: "broadcast prompt to agent panes…", hint: "{prefix} b", enabled: tabHasAgent, run: prefix("b")},
		{name: "toggle auto-resume", hint: "{prefix} R", enabled: notPicker, run: prefix("R")},
		{name: "restart agent in this pane", hint: "{prefix} r", enabled: notPicker, run: prefix("r")},
		{name: "auto-resume history", hint: "", enabled: always, run: func(m Model) (Model, tea.Cmd) { return m.openResumeLog(), nil }},
		{name: pauseAllTitle, hint: "", enabled: always, run: func(m Model) (Model, tea.Cmd) { return m.toggleAutoResumePause() }},
		{name: "scrollback / copy mode", hint: "{prefix} [", enabled: ptyFocused, run: prefix("[")},
		{name: "config manager", hint: "{prefix} C", enabled: always, run: func(m Model) (Model, tea.Cmd) { return m.openConfig() }},
		{name: "API-key presets", hint: "", enabled: always, run: func(m Model) (Model, tea.Cmd) { return m.openPresets() }},
		{name: "save layout as…", hint: "", enabled: always, run: func(m Model) (Model, tea.Cmd) { return m.openLayoutNamePrompt(), nil }},
		{name: "open layout…", hint: "", enabled: always, run: func(m Model) (Model, tea.Cmd) { return m.openLayoutList(actOpen), nil }},
		{name: "delete layout…", hint: "", enabled: always, run: func(m Model) (Model, tea.Cmd) { return m.openLayoutList(actDelete), nil }},
		{name: "help: key bindings", hint: "{prefix} ?", enabled: always, run: prefix("?")},
		{name: "toggle mouse", hint: "not saved", enabled: always, run: func(m Model) (Model, tea.Cmd) { return m.toggleMouse() }},
		{name: "rescan agents", hint: "r in a picker", enabled: always, run: func(m Model) (Model, tea.Cmd) { return m.rescan() }},
		{name: "quit", hint: "{prefix} q", enabled: always, run: prefix("q")},
		{name: "cycle mode", hint: "shift+tab", enabled: chatReady, run: chatKey(tea.KeyMsg{Type: tea.KeyShiftTab})},
		{name: "cancel turn", hint: "esc", enabled: chatBusy, run: chatKey(tea.KeyMsg{Type: tea.KeyEsc})},
		{name: "expand/collapse tool calls", hint: "ctrl-o", enabled: chatReady, run: chatKey(tea.KeyMsg{Type: tea.KeyCtrlO})},
		{name: "export chat transcript", hint: "", enabled: chatFocused, run: func(m Model) (Model, tea.Cmd) { return m.exportTranscript() }},
		{name: "copy last agent reply", hint: "", blocked: copyBlocked, run: copyLastReply},
		{name: "copy last code block", hint: "", blocked: copyCodeBlocked, run: copyLastCode},
		{name: "theme: default", hint: "not saved", enabled: always, run: themeCommand(themeDefault)},
		{name: "theme: light", hint: "not saved", enabled: always, run: themeCommand(themeLight)},
		{name: "theme: mono", hint: "not saved", enabled: always, run: themeCommand(themeMono)},
	}
}

// launchCommands has one entry per found picker line, in a new split and in
// the focused picker, plus the resume entries: claude's stream-json resume-last
// chat, and for each ACP agent a "resume <agent> chat…" that lists its sessions.
func launchCommands(m Model) []command {
	var cmds []command
	for _, r := range m.rows() {
		if r.found() {
			cmds = append(cmds, rowCommands(r)...)
		}
	}
	for _, a := range m.agents {
		if a.Found && a.StreamJSON {
			cmds = append(cmds, rowCommands(pickRow{agent: a, kind: rowStream, resume: true})...)
		}
		if a.ACPPath != "" {
			a := a
			cmds = append(cmds, command{
				name:    "resume " + a.Name + " chat…",
				enabled: func(m Model) bool { return !m.loading },
				run: func(m Model) (Model, tea.Cmd) {
					m.notice = "resume " + a.Name + ": listing sessions…"
					return m, sessionsListCmd(m.startACP, a, m.tabDir(m.cur()))
				},
			})
		}
	}
	return cmds
}

// rowCommands is the two launch entries for line r: in a new split, and in the
// focused picker (listed only over a picker).
func rowCommands(r pickRow) []command {
	label := paletteLabel(r)
	return []command{
		{
			name:    label + " in new split",
			enabled: func(m Model) bool { return !m.loading },
			run: func(m Model) (Model, tea.Cmd) {
				return m.launchInSplit(r)
			},
		},
		{
			name: label + " in this pane",
			enabled: func(m Model) bool {
				_, p := m.focusedPane()
				return !m.loading && p != nil && p.kind == kindPicker
			},
			run: func(m Model) (Model, tea.Cmd) {
				i, p := m.focusedPane()
				if p == nil || p.kind != kindPicker {
					return m, nil
				}
				cmd := m.launchRow(m.active, i, r)
				return m, cmd
			},
		},
	}
}

// launchInSplit splits the focused pane and launches line r in the new pane.
// When there is no room, split sets the notice and nothing starts.
func (m Model) launchInSplit(r pickRow) (Model, tea.Cmd) {
	before := m.nextPane
	next, splitCmd := m.split(layout.Vertical)
	m = next.(Model)
	if m.nextPane == before {
		return m, splitCmd
	}
	i := m.cur().index(m.cur().focus)
	launchCmd := m.launchRow(m.active, i, r)
	return m, tea.Batch(splitCmd, launchCmd)
}

// paletteLabel names a launch entry for line r.
func paletteLabel(r pickRow) string {
	switch {
	case r.isPreset():
		return "launch " + r.agent.Name + " with preset " + r.preset.Name
	case r.kind == rowStream && r.resume:
		return "resume " + r.agent.Name + " chat (last session)"
	case r.kind == rowPTY && r.resume:
		return "resume " + r.agent.Name + " last session"
	}
	return "launch " + r.agent.Name + " (" + transportName(r.kind) + ")"
}

// transportName is the transport word in a launch entry's name.
func transportName(k rowKind) string {
	switch k {
	case rowACP:
		return "chat acp"
	case rowStream:
		return "chat stream-json"
	}
	return "pty"
}

// allCommands is the whole registry for the current state, before enabled
// filtering and the query.
func allCommands(m Model) []command {
	cmds := append(staticCommands(), launchCommands(m)...)
	for i := range cmds {
		// ctrl-o is the prefix here, so the key is not shown: the command still runs.
		if cmds[i].name == "expand/collapse tool calls" && m.prefixTakes("ctrl-o") {
			cmds[i].hint = ""
		}
		// The pause entry flips: while paused it offers the resume.
		if cmds[i].name == pauseAllTitle && m.paused {
			cmds[i].name = resumeAllTitle
		}
	}
	return cmds
}

// paletteItems is what the palette lists now: enabled commands matching the
// query, best match first.
func paletteItems(m Model) []command {
	if m.pal.listing {
		return rankCommands(m.sessionCommands(), string(m.pal.query))
	}
	if m.pal.layoutAct != actNone {
		return rankCommands(m.layoutCommands(), string(m.pal.query))
	}
	var on []command
	for _, c := range allCommands(m) {
		if c.blocked != nil {
			if why := c.blocked(m); why != "" {
				c = refusing(c.name, why)
			}
			on = append(on, c)
			continue
		}
		if c.enabled == nil || c.enabled(m) {
			on = append(on, c)
		}
	}
	return rankCommands(on, string(m.pal.query))
}

// refusing is the listed form of a command that cannot run: why is its hint,
// and running it only sets the notice to say why.
func refusing(name, why string) command {
	return command{
		name: name,
		hint: why,
		run: func(m Model) (Model, tea.Cmd) {
			m.notice = name + ": " + why
			return m, nil
		},
	}
}

// Match tiers: a name that starts with the query beats one whose first matched
// letter starts a word, which beats a plain subsequence.
const (
	tierSubseq = 1
	tierWord   = 2
	tierPrefix = 3
)

// match reports how name matches query q, case-insensitively. Every rune of q
// must appear in name in order. tier is the match class and span the distance
// from the first matched rune to the last (smaller is tighter).
func match(name, q string) (tier, span int, ok bool) {
	nr := []rune(strings.ToLower(name))
	qr := []rune(strings.ToLower(q))
	first, last, k := -1, -1, 0
	for i, r := range nr {
		if k < len(qr) && r == qr[k] {
			if first < 0 {
				first = i
			}
			last = i
			k++
		}
	}
	if k < len(qr) {
		return 0, 0, false
	}
	switch {
	case strings.HasPrefix(string(nr), string(qr)):
		tier = tierPrefix
	case first == 0 || !isWordRune(nr[first-1]):
		tier = tierWord
	default:
		tier = tierSubseq
	}
	return tier, last - first, true
}

// isWordRune reports whether r continues a word. Anything else starts one.
func isWordRune(r rune) bool {
	return r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// rankCommands keeps the commands matching q, best first. An empty query keeps
// the registry order. Ties keep the registry order, too.
func rankCommands(cmds []command, q string) []command {
	if q == "" {
		return cmds
	}
	type hit struct {
		c          command
		tier, span int
	}
	var hits []hit
	for _, c := range cmds {
		if t, s, ok := match(c.name, q); ok {
			hits = append(hits, hit{c, t, s})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int {
		if a.tier != b.tier {
			return cmp.Compare(b.tier, a.tier)
		}
		if a.span != b.span {
			return cmp.Compare(a.span, b.span)
		}
		return cmp.Compare(len(a.c.name), len(b.c.name))
	})
	out := make([]command, len(hits))
	for i, h := range hits {
		out[i] = h.c
	}
	return out
}

// paletteKey handles a key while the palette is open. Esc closes it; enter
// closes it and runs the selected command; up/ctrl-p and down/ctrl-n move;
// the rest edits the query. Nothing else reaches the panes.
func (m Model) paletteKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.pal = palette{}
		return m, nil
	case tea.KeyEnter:
		items := paletteItems(m)
		if len(items) == 0 {
			return m, nil
		}
		c := items[clampPalette(m.pal.cursor, len(items))]
		m.pal = palette{}
		next, cmd := c.run(m)
		return next, cmd
	case tea.KeyUp, tea.KeyCtrlP:
		m.pal.cursor--
	case tea.KeyDown, tea.KeyCtrlN:
		m.pal.cursor++
	case tea.KeyBackspace:
		if n := len(m.pal.query); n > 0 {
			m.pal.query = m.pal.query[:n-1]
			m.pal.cursor = 0
		}
	case tea.KeySpace:
		m.pal.query = appendPalette(m.pal.query, ' ')
		m.pal.cursor = 0
	case tea.KeyRunes:
		for _, r := range msg.Runes {
			m.pal.query = appendPalette(m.pal.query, r)
		}
		m.pal.cursor = 0
	}
	m.pal.cursor = clampPalette(m.pal.cursor, len(paletteItems(m)))
	return m, nil
}

// appendPalette adds r to the query if it is printable.
func appendPalette(q []rune, r rune) []rune {
	if r < ' ' || r == 0x7f {
		return q
	}
	return append(q, r)
}

// clampPalette keeps c in [0, n-1], or 0 when there is nothing to pick.
func clampPalette(c, n int) int {
	return max(0, min(c, n-1))
}

// overlayPalette draws the palette box over the frame lines (H lines of W
// cells) and returns H lines of W cells. It is centred and clipped to the
// screen. On a screen too small for a box it returns the frame unchanged.
func overlayPalette(frame []string, m Model, w, h int) []string {
	bw, bh := min(paletteMaxW, w), min(paletteMaxH, h)
	if bw < 4 || bh < 3 || len(frame) != h {
		return frame
	}
	box := paletteBox(m, bw, bh)
	x, y := (w-bw)/2, (h-bh)/2
	out := slices.Clone(frame)
	for k, line := range box {
		out[y+k] = spliceLine(frame[y+k], x, line, w)
	}
	return out
}

// spliceLine puts box (already the box width) at column x of line, which is w
// cells wide. The result is exactly w cells.
func spliceLine(line string, x int, box string, w int) string {
	left := ansi.Truncate(line, x, "")
	if d := x - lipgloss.Width(left); d > 0 {
		left += strings.Repeat(" ", d)
	}
	right := ansi.Cut(line, x+lipgloss.Width(box), w)
	s := left + "\x1b[0m" + box + "\x1b[0m" + right
	if d := w - lipgloss.Width(s); d > 0 {
		s += strings.Repeat(" ", d)
	}
	return s
}

// paletteBox returns the bh lines of the box, each exactly bw cells: a
// rounded border with a filter row and a list of commands inside.
func paletteBox(m Model, bw, bh int) []string {
	inner := bw - 2
	visible := bh - 3 // inner rows after the filter row
	items := paletteItems(m)

	var rows []string
	filter := " > " + string(m.pal.query) + "▏"
	rows = append(rows, padCells(filter, inner))

	start := 0
	if m.pal.cursor >= visible {
		start = m.pal.cursor - visible + 1
	}
	for k := start; k < len(items) && len(rows) < visible+1; k++ {
		rows = append(rows, commandLine(m.theme, items[k], m.prefixName(), inner, k == m.pal.cursor))
	}
	if len(items) == 0 && visible > 0 {
		rows = append(rows, padCells(" no matching commands · esc closes", inner))
	}
	for len(rows) < bh-2 {
		rows = append(rows, strings.Repeat(" ", inner))
	}

	border := func(l, fill, r string) string {
		return m.theme.PaletteBorder.Render(l + strings.Repeat(fill, inner) + r)
	}
	out := []string{border("╭", "─", "╮")}
	for _, row := range rows {
		out = append(out, m.theme.PaletteBorder.Render("│")+row+m.theme.PaletteBorder.Render("│"))
	}
	out = append(out, border("╰", "─", "╯"))
	return out
}

// commandLine is one list row: the name on the left, the key hint right-aligned.
// The selected row is reversed. The result is exactly inner cells.
func commandLine(th Theme, c command, pfx string, inner int, sel bool) string {
	hint := expandPrefix(c.hint, pfx)
	hw := lipgloss.Width(hint)
	nameMax := max(0, inner-hw-3)
	name := ansi.Truncate(c.name, nameMax, "…")
	gap := inner - 1 - lipgloss.Width(name) - hw - 1
	line := " " + name + strings.Repeat(" ", max(0, gap)) + hint + " "
	line = padCells(line, inner)
	if sel {
		return th.PaletteSel.Render(line)
	}
	return line
}

// padCells truncates s to n cells, ending a cut with "…", and pads it with
// spaces to exactly n.
func padCells(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if lipgloss.Width(s) > n {
		s = ansi.Truncate(s, n, "…")
	}
	if d := n - lipgloss.Width(s); d > 0 {
		s += strings.Repeat(" ", d)
	}
	return s
}
