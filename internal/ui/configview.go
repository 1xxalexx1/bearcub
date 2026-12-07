//go:build unix

package ui

// Rendering for the config manager pane. Pure: it reads configState and the
// theme and does no I/O. The result is the pane body, exactly iw cells wide
// and ih lines (fitLines pads or clips it in paneBody).

import (
	"fmt"
	"hash/fnv"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/canon"
	"github.com/1xxalexx1/bearcub/internal/configwrite"
)

// cfgNoStoreMsg is the message shown while there is no canonical store.
const cfgNoStoreMsg = "No canonical store yet — press i to import from your agents"

// cfgHints is the key summary shown on the notice row when there is no notice.
const cfgHints = "j/k move · enter expand · tab column · x toggle · p plan · a apply · u backups · r drift · i import · esc picker"

// configLines returns the body of the config pane. When mark is true, the text
// page it returns is recorded as shown (see textWindow), and the y gate reads
// that record. View passes false while an overlay covers the pane, so pages
// drawn under an overlay do not count.
func configLines(th Theme, c *configState, iw, ih int, mark bool) []string {
	if c == nil || iw <= 0 || ih <= 0 {
		return nil
	}
	body := ih
	if ih >= 3 {
		body = ih - 1
	}
	var lines []string
	var status string // the notice while a question is open or text is gated
	statusErr := false
	below := false
	switch {
	case c.loading:
		lines = []string{"loading…"}
	case c.confirm != cfgConfirmNone && !cfgQuestionFits(th, c, iw, ih):
		// Too small for the question and a text row: the message is the top
		// line, where the question was, so it is always visible. The question's
		// end fills what is left. y is refused.
		msg := wrapLines(th.Err, cfgTooSmall+" · n cancels", iw)
		lines = append(msg, cfgTail(wrapLines(th.Head, c.question, iw), body-len(msg))...)
		status, statusErr = cfgTooSmall, true
	case c.confirm != cfgConfirmNone:
		lines = wrapLines(th.Head, c.question, iw)
		if c.mode == cfgModeText {
			w := c.textWindow(th, iw, configTextPage(th, c, iw, ih), mark)
			lines = append(lines, w.shown...)
			status = cfgGateNotice(w.unseen)
		}
	case c.mode == cfgModeText:
		w := c.textWindow(th, iw, configTextPage(th, c, iw, ih), mark)
		lines = w.shown
		below = w.below
	case c.mode == cfgModeBackups:
		lines = backupLines(th, c, iw, body)
	default:
		if !c.has && !c.loading && c.loadErr == "" {
			// No store: the banner runs full width, the tree sits under it.
			banner := wrapLines(th.Head, cfgNoStoreMsg, iw)
			if len(banner) < body {
				lines = append(banner, treeColumns(th, c, iw, body-len(banner))...)
				break
			}
		}
		lines = treeColumns(th, c, iw, body)
	}
	out := fitLines(lines, iw, body)
	if ih >= 3 {
		out = append(out, configNotice(th, c, iw, status, statusErr, below))
	}
	return out
}

// cfgTooSmall is shown, and is the answer to y, when the open question cannot
// be shown with at least one text row under it. It is the first line of the
// body then, so it is on screen even at one row.
const cfgTooSmall = "pane too small to review — enlarge it"

// cfgGateNotice is the notice over a text question: y advances one page while
// rows have not been paged through, and confirms only when none are left.
func cfgGateNotice(unseen int) string {
	if unseen > 0 {
		return fmt.Sprintf("%d rows left to page through · y shows the next page", unseen)
	}
	return "every row paged through · y confirms, n cancels"
}

// cfgQuestionFits reports whether the open question fits the pane body, and,
// over a text view, whether at least one text row fits under it. With no
// question open it always fits.
func cfgQuestionFits(th Theme, c *configState, iw, ih int) bool {
	if c.confirm == cfgConfirmNone {
		return true
	}
	body := ih
	if ih >= 3 {
		body--
	}
	need := len(wrapLines(th.Head, c.question, iw))
	if c.mode == cfgModeText {
		need++
	}
	return need <= body
}

// cfgTail keeps the last n lines: when a question is cut, its end outlasts its
// start.
func cfgTail(lines []string, n int) []string {
	if n <= 0 {
		return nil
	}
	if len(lines) <= n {
		return lines
	}
	return lines[len(lines)-n:]
}

// configNotice is the bottom row. A status (a question's gate, or the pane too
// small) wins; then the busy state or the notice, else the keys. Text that lies
// below the fold, outside a question, starts the row with "↓ more below".
func configNotice(th Theme, c *configState, iw int, status string, statusErr, below bool) string {
	if status != "" {
		style := th.Dim
		if statusErr {
			style = th.Err
		}
		return style.Render(padCells(" "+status, iw))
	}
	text, style := cfgHints, th.Dim
	switch {
	case c.busy != "":
		text = "working: " + c.busy + "…"
	case c.notice != "":
		text = c.notice
		if c.noticeErr {
			style = th.Err
		} else {
			style = th.Dim
		}
	}
	if below {
		text = "↓ more below · " + text
	}
	return style.Render(padCells(" "+text, iw))
}

// treeColumns draws the tree on the left and the details on the right, with a
// border between them. Narrow panes get the tree only.
func treeColumns(th Theme, c *configState, iw, body int) []string {
	lw := iw * 2 / 5
	rw := iw - lw - 1
	if rw < 8 {
		left := treeLines(th, c, iw, body)
		return left
	}
	left := treeLines(th, c, lw, body)
	right := detailLines(th, c, rw)
	sep := th.Border.Render("│")
	out := make([]string, body)
	for r := range out {
		l := ""
		if r < len(left) {
			l = left[r]
		}
		rt := ""
		if r < len(right) {
			rt = right[r]
		}
		out[r] = padCells(l, lw) + sep + padCells(rt, rw)
	}
	return out
}

// treeLines is the visible part of the tree, scrolled so the cursor shows.
func treeLines(th Theme, c *configState, w, body int) []string {
	start := 0
	if c.cursor >= body {
		start = c.cursor - body + 1
	}
	var out []string
	for r := start; r < len(c.rows) && len(out) < body; r++ {
		out = append(out, treeRow(th, c, r, w))
	}
	return out
}

// treeRow is one tree line, padded to w cells. The cursor row is marked, and
// its style says whether the keyboard is on the tree.
func treeRow(th Theme, c *configState, r, w int) string {
	row := c.rows[r]
	var text string
	style := lipgloss.NewStyle()
	switch row.kind {
	case cfgRowGroup:
		mark := "▸ "
		if c.open[row.group] {
			mark = "▾ "
		}
		text, style = mark+row.text, th.Head
	case cfgRowAgent:
		text = "  " + row.name
		switch {
		case c.driftErr[row.name] != "":
			text += " " + th.Err.Render("error")
		case c.drift[row.name]:
			text += " " + th.TabFlag.Render("drift")
		case c.has:
			text += " " + th.Dim.Render("in sync")
		}
	case cfgRowInfo:
		text, style = "      "+row.text, th.Dim
	case cfgRowItem:
		text = "    " + row.name
		if row.group == cfgGroupMCP {
			if srv, ok := c.store.MCP[row.name]; ok && srv.Untrusted() {
				text += " " + th.TabFlag.Render(mcpScopeLabel(srv))
			}
		}
	}
	prefix := "  "
	if r == c.cursor {
		prefix = "› "
		if c.col == cfgColTree {
			style = th.Cursor
		}
	}
	return padCells(prefix+style.Render(text), w)
}

// detailLines is the right column for the selected row.
func detailLines(th Theme, c *configState, w int) []string {
	var out []string
	add := func(lines ...string) {
		for _, l := range lines {
			out = append(out, wrapLines(lipgloss.NewStyle(), l, w)...)
		}
	}
	switch {
	case c.loading:
		add("loading…")
		return out
	case c.loadErr != "":
		out = append(out, wrapLines(th.Err, "could not read the store: "+c.loadErr, w)...)
		return out
	case !c.has:
		add("Nothing is read from or written to your agents until you import.")
		return out
	}
	sel, ok := c.selected()
	if !ok {
		return out
	}
	switch sel.kind {
	case cfgRowGroup:
		add(fmt.Sprintf("%s: %d", sel.text, groupCount(c, sel.group)), "", "enter or space opens or closes this group.")
	case cfgRowAgent:
		add(sel.name, "")
		switch {
		case c.driftErr[sel.name] != "":
			out = append(out, wrapLines(th.Err, "drift check: "+c.driftErr[sel.name], w)...)
		case c.drift[sel.name]:
			add("drift: native config differs from the store (r rechecks)")
		default:
			add("drift: in sync")
		}
		add("profile: " + filepath.Join(c.env.CanonRoot, canon.DirProfiles, sel.name+".toml"))
		if c.lastTS != "" {
			add("last apply backup: " + c.lastTS)
		}
		add("", "p plans this agent, a applies it after you say y.")
	case cfgRowItem:
		add(itemSummary(c, sel), "", "include for:")
		if srv, ok := c.store.MCP[sel.name]; ok && sel.group == cfgGroupMCP && srv.IsUnknown() {
			add("", "not trusted: t reviews it and trusts it.")
		}
		for i, a := range configwrite.Agents {
			mark := "  "
			if c.col == cfgColDetails && i == c.agent {
				mark = "› "
			}
			box := "[ ]"
			if c.included(a, sel.group, sel.name) {
				box = "[x]"
			}
			line := mark + box + " " + a
			if i == c.agent && c.col == cfgColDetails {
				line = th.Cursor.Render(line)
			}
			out = append(out, padCells(line, w))
		}
		if c.col == cfgColTree {
			add("", "tab to this column, then x toggles the agent under the cursor.")
		} else {
			add("", "x toggles the agent under the cursor (writes the profile file).")
		}
	}
	return out
}

// itemSummary describes a prompt, skill or MCP server. MCP shows env names
// only; values are never in the store.
func itemSummary(c *configState, r cfgRow) string {
	switch r.group {
	case cfgGroupPrompts:
		return fmt.Sprintf("prompt %s: %d bytes", r.name, len(c.store.Prompts[r.name]))
	case cfgGroupSkills:
		sk := c.store.Skills[r.name]
		size := 0
		for _, d := range sk.Files {
			size += len(d)
		}
		return fmt.Sprintf("skill %s: %d file(s), %d bytes", r.name, len(sk.Files), size)
	case cfgGroupMCP:
		m := c.store.MCP[r.name]
		target := m.Command
		if m.URL != "" {
			target = m.URL
		}
		env := "none"
		if len(m.EnvKeys) > 0 {
			env = strings.Join(m.EnvKeys, ",")
		}
		return fmt.Sprintf("MCP %s: %s %s; env names: %s; scope: %s", r.name, m.Transport, target, env, mcpScopeLabel(m))
	}
	return r.name
}

// mcpScopeLabel is the scope of an MCP server as the pane shows it.
func mcpScopeLabel(m canon.MCPServer) string {
	switch {
	case m.IsUnknown():
		return "unknown (not trusted)"
	case m.IsProject():
		return "project"
	}
	return "user"
}

func groupCount(c *configState, group string) int {
	switch group {
	case cfgGroupPrompts:
		return len(c.store.Prompts)
	case cfgGroupSkills:
		return len(c.store.Skills)
	case cfgGroupMCP:
		return len(c.store.MCP)
	}
	return len(configwrite.Agents)
}

// textRows is the whole text view wrapped to w cells: one entry per screen row.
func textRows(th Theme, text []string, w int) []string {
	var out []string
	for _, l := range text {
		out = append(out, wrapTextLine(th, l, w)...)
	}
	return out
}

// configTextPage is how many wrapped rows the text view shows in an ih-line
// pane: the body less the notice row, less the question lines when a question
// is open. configLines and the key handling both use it.
func configTextPage(th Theme, c *configState, iw, ih int) int {
	rows := ih
	if ih >= 3 {
		rows--
	}
	if c.confirm != cfgConfirmNone {
		rows -= len(wrapLines(th.Head, c.question, iw))
	}
	return max(1, rows)
}

// cfgSeenKey is what the seen marks belong to: the wrap width, and the text
// and question they were wrapped from. Any change resets the marks.
type cfgSeenKey struct {
	width          int
	text, question uint64
}

// cfgWindow is the text view as this render or key press sees it.
type cfgWindow struct {
	shown  []string // the wrapped rows on the page, styled
	total  int      // wrapped rows in the whole text
	start  int      // first row shown, after the scroll is clamped
	below  bool     // rows lie under the page
	unseen int      // rows not yet recorded as shown for this width and text
	first  int      // first unseen row, -1 when none is left
}

// textWindow is the page at the scroll. When mark is true it records the rows on
// that page as shown. configLines (for View) and the y gate both call it at the
// live size. A frame may still be dropped by the terminal, so a mark means the
// page was built for a frame, not that the user saw it.
func (c *configState) textWindow(th Theme, iw, page int, mark bool) cfgWindow {
	rows := textRows(th, c.text, iw)
	key := cfgSeenKey{width: iw, text: fnvSum(strings.Join(c.text, "\n")), question: fnvSum(c.question)}
	if key != c.seenKey || len(c.seen) != len(rows) {
		c.seenKey = key
		c.seen = make([]bool, len(rows))
	}
	start := max(0, min(c.scroll, len(rows)-page))
	end := min(len(rows), start+page)
	for r := start; mark && r < end; r++ {
		c.seen[r] = true
	}
	w := cfgWindow{
		shown: append([]string(nil), rows[start:end]...),
		total: len(rows),
		start: start,
		below: end < len(rows),
		first: -1,
	}
	for r, ok := range c.seen {
		if !ok {
			w.unseen++
			if w.first < 0 {
				w.first = r
			}
		}
	}
	return w
}

// fnvSum is a 64-bit FNV-1a hash of s.
func fnvSum(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

// wrapTextLine wraps one text line to w cells and styles every row. The first
// row is styled as the whole line. For a diff line (+ or -), each continuation
// row repeats the +/- prefix in the dim style, so the change stays visible, and
// the text keeps the add or delete colour.
func wrapTextLine(th Theme, s string, w int) []string {
	w = max(1, w)
	if lipgloss.Width(s) <= w {
		return []string{styleTextLine(th, s)}
	}
	prefix, body := "", s
	switch {
	case strings.HasPrefix(s, "+") && !strings.HasPrefix(s, "+++"):
		prefix, body = "+", s[1:]
	case strings.HasPrefix(s, "-") && !strings.HasPrefix(s, "---"):
		prefix, body = "-", s[1:]
	}
	if prefix == "" {
		segs := wrapWords(s, w)
		out := []string{styleTextLine(th, segs[0])}
		for _, seg := range segs[1:] {
			out = append(out, styleTextLine(th, seg))
		}
		return out
	}
	segs := wrapWords(body, max(1, w-1))
	out := []string{styleTextLine(th, prefix+segs[0])}
	style := th.AddDiff
	if prefix == "-" {
		style = th.DelDiff
	}
	for _, seg := range segs[1:] {
		out = append(out, th.Dim.Render(prefix)+style.Render(seg))
	}
	return out
}

// wrapWords splits s into pieces of at most w display cells. Widths are cells,
// not runes: a wide rune (CJK, emoji) is kept whole and counts as two. It
// breaks after a space where it can and hard-splits a token longer than w.
// Spaces inside a piece are kept, so indentation survives; a space at a break
// is dropped.
func wrapWords(s string, w int) []string {
	w = max(1, w)
	var out []string
	for ansi.StringWidth(s) > w {
		// cut is the longest prefix of s that fits: a whole-grapheme prefix.
		cut := ansi.Truncate(s, w, "")
		if cut == "" {
			// One grapheme wider than w: it still has to be painted, so it is
			// given a row of its own (the pane clips the overflow).
			_, size := utf8.DecodeRuneInString(s)
			cut = s[:size]
		}
		n := len(cut)
		switch {
		case len(cut) < len(s) && s[len(cut)] == ' ':
			// The space right after a full row is the break itself.
		default:
			if sp := strings.LastIndexByte(cut, ' '); sp > 0 {
				n = sp
			}
		}
		out = append(out, s[:n])
		s = strings.TrimLeft(s[n:], " ")
	}
	return append(out, s)
}

// styleTextLine colours a diff or plan line by its first characters.
func styleTextLine(th Theme, s string) string {
	switch {
	case strings.HasPrefix(s, "+++"), strings.HasPrefix(s, "---"), strings.HasPrefix(s, "@@"), strings.HasPrefix(s, "#"):
		return th.Dim.Render(s)
	case strings.HasPrefix(s, "+"):
		return th.AddDiff.Render(s)
	case strings.HasPrefix(s, "-"):
		return th.DelDiff.Render(s)
	case strings.HasPrefix(s, "["):
		return th.Head.Render(s)
	}
	return s
}

// backupLines lists the backups, newest last, with the cursor line marked.
func backupLines(th Theme, c *configState, w, body int) []string {
	out := []string{th.Head.Render(padCells("Backups: enter restores the one under the cursor, esc goes back", w))}
	start := 0
	if room := body - 1; c.bcursor >= room {
		start = c.bcursor - room + 1
	}
	for i := start; i < len(c.backups); i++ {
		b := c.backups[i]
		line := fmt.Sprintf("  %s  %s", b.ts, b.covers)
		if i == c.bcursor {
			line = th.Cursor.Render("› " + b.ts + "  " + b.covers)
		}
		out = append(out, padCells(line, w))
	}
	return out
}

// wrapLines word-wraps s to w cells and styles each line with style.
func wrapLines(style lipgloss.Style, s string, w int) []string {
	if w <= 0 {
		return nil
	}
	var out []string
	line := ""
	for _, word := range strings.Fields(s) {
		if lipgloss.Width(word) > w {
			// A token longer than the pane is split by cells, so a wide rune
			// never runs past the edge; the last piece joins the line below.
			if line != "" {
				out = append(out, line)
				line = ""
			}
			pieces := wrapWords(word, w)
			out = append(out, pieces[:len(pieces)-1]...)
			word = pieces[len(pieces)-1]
		}
		switch {
		case line == "":
			line = word
		case lipgloss.Width(line)+1+lipgloss.Width(word) <= w:
			line += " " + word
		default:
			out = append(out, line)
			line = word
		}
	}
	if line != "" || len(out) == 0 {
		out = append(out, line)
	}
	for i := range out {
		out[i] = padCells(style.Render(ansi.Truncate(out[i], w, "")), w)
	}
	return out
}
