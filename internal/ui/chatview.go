//go:build unix

package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/chat"
	"github.com/1xxalexx1/bearcub/internal/mdlite"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
	"github.com/1xxalexx1/bearcub/internal/textdiff"
)

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// diffLineCap is the most diff lines one tool call shows until it is expanded.
const diffLineCap = 40

// diffContext is the unchanged lines kept around each change in a tool-call diff.
const diffContext = 2

// diffCellCap bounds the LCS table of one diff (old lines times new lines).
// Larger changes are noted, not diffed, so a big file write stays cheap.
const diffCellCap = 1_000_000

// mdCache keeps the rendered lines of transcript items, so a frame does not
// render the whole transcript again. An item's lines are reused while its
// revision, the width and the theme are unchanged; a tool call or a thought
// also depends on expand. Agent messages go through a mdlite.Stream: a chunk
// renders only the open block of the message, not the whole reply again.
// Chunks only ever append to a message, so the Stream is fed the new text.
// A nil cache renders without caching.
type mdCache struct {
	m    map[chat.Item]*itemEntry
	perm permBodyCache // the request a permission box shows; see permBody
}

type itemEntry struct {
	rev     int
	gen     int // cuts of the text; see itemGen
	width   int
	theme   string
	expand  bool
	lines   []string
	stream  *mdlite.Stream // agent messages: the Markdown fed so far
	thought *thoughtWrap   // expanded thoughts: the wrapped text so far
}

// thoughtWrap is an expanded thought's text wrapped as itemLines wraps it, kept
// between draws. The complete paragraphs (text up to its last line break) are
// wrapped and styled once; a draw wraps only the open paragraph after them. The
// paragraphs wrap on their own, so the result equals itemLines. A paragraph with
// an escape sequence, a C1 control or invalid UTF-8 could be read differently
// alone than in the whole text, so from there on the thought is drawn in full.
type thoughtWrap struct {
	done   int      // bytes of the text in the complete paragraphs: 0 or just past a line break
	first  string   // the first wrapped line, unstyled, once there is one
	styled []string // the wrapped lines of the complete paragraphs, styled, each with "  " before it
	full   bool     // the thought is drawn in full on every draw
}

// lines is the expanded thought at width, as itemLines draws it.
func (w *thoughtWrap) lines(th Theme, text string, width int) []string {
	wrapW := max(1, width-2)
	if w.full {
		return prefixLines(wrapText(text, wrapW), "· ", "  ", th.Dim)
	}
	if nl := strings.LastIndexByte(text, '\n'); nl >= w.done {
		seg := text[w.done : nl+1]
		if !plainText(seg) {
			w.full = true
			return prefixLines(wrapText(text, wrapW), "· ", "  ", th.Dim)
		}
		for _, para := range strings.Split(seg[:len(seg)-1], "\n") {
			for _, l := range wrapText(para, wrapW) {
				if w.styled == nil {
					w.first = l
				}
				w.styled = append(w.styled, "  "+th.Dim.Render(l))
			}
		}
		w.done = nl + 1
	}
	tail := wrapText(text[w.done:], wrapW)
	out := make([]string, 0, len(w.styled)+len(tail))
	out = append(out, w.styled...)
	for _, l := range tail {
		out = append(out, "  "+th.Dim.Render(l))
	}
	first := w.first
	if w.styled == nil {
		first = tail[0]
	}
	out[0] = "· " + th.Dim.Render(first)
	return out
}

// plainText reports whether s is valid UTF-8 with no escape sequence and no C1
// control, so wrapping it apart from the text around it gives the same lines.
func plainText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == 0x1b || (r >= 0x80 && r <= 0x9f) {
			return false
		}
	}
	return true
}

func newMDCache() *mdCache { return &mdCache{m: make(map[chat.Item]*itemEntry)} }

// itemRev is the revision of a transcript item. It changes whenever the item's
// rendering can change: an agent message or thought grows, a tool call is
// changed in place.
func itemRev(it chat.Item) int {
	switch it := it.(type) {
	case *chat.AgentMessage:
		return len(it.Text)
	case *chat.Thought:
		return len(it.Text)
	case *chat.ToolCall:
		return it.Rev()
	}
	return 0
}

// itemGen is the cut count of a message or thought. A cut replaces the head of
// its text, so a rendering made before it is stale even when the text is longer.
func itemGen(it chat.Item) int {
	switch it := it.(type) {
	case *chat.AgentMessage:
		return it.Gen()
	case *chat.Thought:
		return it.Gen()
	}
	return 0
}

// agent returns the Markdown lines of an agent message at width.
func (c *mdCache) agent(th Theme, m *chat.AgentMessage, width int) []string {
	if c == nil {
		return mdlite.Render(stripC1(m.Text), width, th.Md)
	}
	return c.item(th, m, width, false)
}

// item returns the lines of one transcript item at width.
func (c *mdCache) item(th Theme, it chat.Item, width int, expand bool) []string {
	if c == nil {
		return itemLines(th, nil, it, width, expand)
	}
	// Only these two change with expand; other items ignore it.
	switch it.(type) {
	case *chat.Thought, *chat.ToolCall:
	default:
		expand = false
	}
	rev, gen := itemRev(it), itemGen(it)
	e := c.m[it]
	if e != nil && e.rev == rev && e.gen == gen && e.width == width && e.theme == th.Name && e.expand == expand {
		return e.lines
	}
	if th2, ok := it.(*chat.Thought); ok && expand {
		if e == nil || e.thought == nil || e.width != width || e.theme != th.Name || e.gen != gen || rev < e.rev {
			e = &itemEntry{width: width, theme: th.Name, gen: gen, thought: &thoughtWrap{}}
			c.m[it] = e
		}
		e.lines = e.thought.lines(th, th2.Text, width)
		e.rev = rev
		e.expand = true
		return e.lines
	}
	if am, ok := it.(*chat.AgentMessage); ok {
		if e == nil || e.stream == nil || e.width != width || e.theme != th.Name || e.gen != gen || rev < e.rev {
			e = &itemEntry{width: width, theme: th.Name, gen: gen, stream: mdlite.NewStream(width, th.Md)}
			c.m[it] = e
		}
		e.stream.Write(stripC1(am.Text[e.rev:]))
		e.rev = rev
		e.lines = e.stream.Lines()
		return e.lines
	}
	lines := itemLines(th, nil, it, width, expand)
	c.m[it] = &itemEntry{rev: rev, gen: gen, width: width, theme: th.Name, expand: expand, lines: lines}
	return lines
}

// prune drops the entries of items the transcript no longer holds (a plan
// is replaced by a new item). It runs only when the cache has grown well past
// the transcript, so its cost is paid once per many new items.
func (c *mdCache) prune(t *chat.Transcript) {
	if c == nil || len(c.m) <= 2*len(t.Items)+64 {
		return
	}
	keep := make(map[chat.Item]*itemEntry, len(t.Items))
	for _, it := range t.Items {
		if e := c.m[it]; e != nil {
			keep[it] = e
		}
	}
	c.m = keep
}

// chatTitle is the text on a chat pane's top border, cut to width cells with
// the auto-resume suffix kept whole when it fits (titleFit).
func chatTitle(p pane, pfx string, now time.Time, width int) string {
	return titleFit(chatTitleBase(p), "", p, pfx, now, width)
}

// chatTitleBase is the chat title without the auto-resume part.
func chatTitleBase(p pane) string {
	head, status := chatTitleParts(p)
	if status == "" {
		return head
	}
	return head + " · " + status
}

// chatTitleParts splits the chat title into its head (agent, "chat", mode)
// and its status word (ended, starting…, the turn state). A claude title has
// no status word of its own.
func chatTitleParts(p pane) (head, status string) {
	c := p.chat
	if c != nil && c.claude != nil && !p.exited {
		return claudeTitleBase(c), ""
	}
	name := p.name
	if c != nil && c.title != "" {
		name = c.title
	}
	head = name + " · chat"
	switch {
	case p.exited:
		return head, "ended"
	case c == nil || !c.ready:
		return head, "starting…"
	}
	if mode := modeName(c); mode != "" {
		head += " · " + mode
	}
	if c.busy {
		what := "working…"
		if c.retry != "" {
			what = c.retry
		}
		status = what + " " + spinnerFrames[c.spin%len(spinnerFrames)]
	}
	return head, status
}

// modeName is the display name of the current mode, or its ID if the agent
// did not list it.
func modeName(c *chatState) string {
	for _, md := range c.modes {
		if md.ID == c.t.Mode {
			if md.Name != "" {
				return md.Name
			}
			return md.ID
		}
	}
	return sanitize.Chrome(c.t.Mode)
}

// chatFooter is the text on a chat pane's bottom border: the hint after the
// agent ended, otherwise the context usage from the latest usage_update.
func chatFooter(p pane) string {
	if p.exited {
		return "enter: pick another agent"
	}
	if c := p.chat; c != nil && c.claude != nil && c.cost != "" {
		return c.cost
	}
	if c := p.chat; c != nil && c.t.Usage.Known {
		return tokens(c.t.Usage.Used) + "/" + tokens(c.t.Usage.Size) + " tokens"
	}
	return ""
}

func tokens(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return strconv.Itoa(n)
}

// chatStatusText is the key hint line for a chat pane. pfx is the prefix name.
func chatStatusText(p pane, pfx string) string {
	c := p.chat
	switch {
	case len(c.perms) > 0:
		return " 1-9 choose option · v details · esc cancel"
	case c.busy:
		what := "working"
		if c.retry != "" {
			what = c.retry
		}
		return " " + what + " · esc cancel · pgup/pgdn scroll · " + pfx + " then: | side · - stacked · q quit"
	}
	expand := " · ctrl-o expand"
	if pfx == "ctrl-o" {
		expand = "" // ctrl-o is the prefix; expand is in the palette
	}
	return " enter send · alt+enter newline · shift+tab mode" + expand + " · pgup/pgdn scroll · " + pfx + " then: | side · - stacked"
}

// chatLines is the body of a chat pane: the transcript, scrolled, with the
// permission box or the input area at the bottom. It returns at most ih lines;
// the caller pads them.
func chatLines(th Theme, p pane, iw, ih int) []string {
	c := p.chat
	if c == nil {
		return nil
	}
	var bottom []string
	switch {
	case len(c.perms) > 0:
		if c.permFull {
			bottom = permissionScrollLines(th, c.md, c.perms[0], iw, max(1, ih-1), c.permScroll)
		} else {
			bottom = permissionLines(th, c.md, c.perms[0], iw, max(1, ih-1))
		}
	case c.ready && !p.exited:
		in := strings.Split(c.input.View(), "\n")
		bottom = append(popupLines(th, c, iw, ih-len(in)-1), in...)
	}
	avail := max(0, ih-len(bottom))

	var win []string
	if len(c.t.Items) == 0 && !c.ready && !p.exited {
		// Nothing to scroll yet: the one line, if there is room for it.
		if avail >= 1 {
			win = []string{th.Dim.Render("starting…")}
		}
	} else {
		win = transcriptWindow(th, c.md, c.t, iw, c.expand, avail, c.scroll)
	}

	out := make([]string, 0, ih)
	out = append(out, win...)
	for len(out) < avail {
		out = append(out, "")
	}
	return append(out, bottom...)
}

// popupLines is the completion popup above the input: at most maxRows rows,
// the selected one highlighted, scrolled to keep it in view. It is empty when
// no popup is open.
func popupLines(th Theme, c *chatState, width, maxRows int) []string {
	if maxRows < 1 {
		return nil
	}
	ps := c.popupFor(c.input.Value())
	if ps.kind == popupNone {
		return nil
	}
	if ps.loading {
		return []string{ansi.Truncate(th.Dim.Render("scanning files…"), width, "…")}
	}
	if ps.note != "" {
		return []string{ansi.Truncate(th.Dim.Render(ps.note), width, "…")}
	}
	rows := min(popupRows, maxRows)
	sel := min(c.sel, len(ps.items)-1)
	start := max(0, sel-rows+1)
	var out []string
	for i := start; i < len(ps.items) && len(out) < rows; i++ {
		it := ps.items[i]
		line := it.label
		if it.desc != "" {
			line += "  " + it.desc
		}
		if it.hint != "" {
			line += "  " + it.hint
		}
		style := th.Dim
		if i == sel {
			style = th.PaletteSel
		}
		out = append(out, ansi.Truncate(style.Render(line), width, "…"))
	}
	return out
}

// renderTranscript draws the whole transcript wrapped to width, one blank line
// between items. Agent messages are rendered as Markdown through md. Tool
// calls and thoughts stay collapsed unless expand is set.
func renderTranscript(th Theme, md *mdCache, t *chat.Transcript, width int, expand bool) []string {
	var out []string
	for i, it := range t.Items {
		if i > 0 {
			out = append(out, "")
		}
		out = append(out, md.item(th, it, width, expand)...)
	}
	return out
}

// transcriptWindow returns the rows a pane shows of the transcript: avail rows,
// scrolled up by scroll rows from the bottom. It is the same rows as cutting
// renderTranscript, but it walks the items from the bottom and stops once the
// window is full, so a frame costs the same however long the transcript is.
// A scroll past the top shows the top, as the window always has.
func transcriptWindow(th Theme, md *mdCache, t *chat.Transcript, width int, expand bool, avail, scroll int) []string {
	md.prune(t)
	need := scroll + avail
	// rows holds the transcript from the bottom up, and only as far as the
	// window reaches: exhausted stays true when the whole transcript fits.
	var rows []string
	exhausted := true
walk:
	for i := len(t.Items) - 1; i >= 0; i-- {
		lines := md.item(th, t.Items[i], width, expand)
		for k := len(lines) - 1; k >= 0; k-- {
			rows = append(rows, lines[k])
			if len(rows) >= need {
				exhausted = false
				break walk
			}
		}
		if i > 0 {
			rows = append(rows, "")
			if len(rows) >= need {
				exhausted = false
				break walk
			}
		}
	}
	off := scroll
	if exhausted {
		// The whole transcript is in rows, so the scroll can be clamped.
		off = min(scroll, max(0, len(rows)-avail))
	}
	end := min(off+avail, len(rows))
	out := make([]string, 0, max(0, end-off))
	for k := end - 1; k >= off; k-- {
		out = append(out, rows[k])
	}
	return out
}

func itemLines(th Theme, md *mdCache, it chat.Item, width int, expand bool) []string {
	switch it := it.(type) {
	case *chat.UserMessage:
		out := prefixLines(wrapText(it.Text, width-2), "› ", "  ", th.User)
		if len(it.Files) > 0 {
			var chips []string
			for _, f := range it.Files {
				chips = append(chips, "@"+f)
			}
			out = append(out, prefixLines(wrapText(strings.Join(chips, "  "), width-2), "  ", "  ", th.Tool)...)
		}
		return out

	case *chat.AgentMessage:
		return md.agent(th, it, width)

	case *chat.Thought:
		n := strings.Count(strings.TrimRight(it.Text, "\n"), "\n") + 1
		if !expand {
			return []string{ansi.Truncate(th.Dim.Render(fmt.Sprintf("· thinking · %d lines", n)), width, "")}
		}
		return prefixLines(wrapText(it.Text, width-2), "· ", "  ", th.Dim)

	case *chat.ToolCall:
		marker := "▸"
		if expand {
			marker = "▾"
		}
		title := it.Title
		if title == "" {
			title = it.Kind
		}
		if title == "" {
			title = "tool call"
		}
		style := th.Tool
		switch it.Status {
		case "completed":
			style = th.Done
		case "failed":
			style = th.DelDiff
		}
		header := fmt.Sprintf("%s %s [%s]", marker, title, it.Status)
		out := []string{ansi.Truncate(style.Render(header), width, "")}
		if expand && it.Text != "" {
			out = append(out, prefixLines(wrapText(it.Text, width-2), "  ", "  ", th.Dim)...)
		}
		for _, l := range diffBlock(th, it.Diffs, width-2, expand) {
			out = append(out, "  "+l)
		}
		return out

	case *chat.Plan:
		out := []string{th.User.Render("plan")}
		for _, e := range it.Entries {
			box := "[ ]"
			switch e.Status {
			case "completed":
				box = "[x]"
			case "in_progress":
				box = "[~]"
			}
			out = append(out, prefixLines(wrapText(e.Content, width-4), box+" ", "    ", lipgloss.NewStyle())...)
		}
		return out

	case *chat.Notice:
		style := th.Dim
		if it.Level == chat.Error {
			style = th.DelDiff
		}
		return prefixLines(wrapText(it.Text, width), "", "", style)
	}
	return nil
}

// diffBlock is the diff of one tool call: for each file, a dim path line and
// its changes as unified hunks (diffContext lines of context, dim @@ headers,
// added and removed lines in the theme's colours). Unless expand is set, the
// block is capped at diffLineCap lines and says how many more there are.
func diffBlock(th Theme, diffs []chat.Diff, width int, expand bool) []string {
	var out []string
	for _, d := range diffs {
		out = append(out, diffHunks(th, d, width)...)
	}
	if !expand && len(out) > diffLineCap {
		more := len(out) - diffLineCap
		// The palette expands tool calls under any prefix; a key hint would not.
		out = append(out[:diffLineCap:diffLineCap], th.Dim.Render(fmt.Sprintf("… %d more lines (palette: expand/collapse tool calls)", more)))
	}
	return out
}

// diffHunks renders one file change as hunks, each line cut to width cells.
func diffHunks(th Theme, d chat.Diff, width int) []string {
	out := []string{th.Dim.Render("--- " + strings.ReplaceAll(sanitize.Text(d.Path), "\n", " "))}
	old, nw := textdiff.Split(sanitize.Text(d.Old)), textdiff.Split(sanitize.Text(d.New))
	if len(old)*len(nw) > diffCellCap {
		out = append(out, th.Dim.Render(fmt.Sprintf("… diff not shown: %d -> %d lines", len(old), len(nw))))
	} else {
		for _, h := range textdiff.Hunks(old, nw, diffContext) {
			out = append(out, th.Dim.Render(h.Header()))
			for _, l := range h.Lines {
				text := string(l.Kind) + strings.TrimSuffix(l.Text, "\n")
				switch l.Kind {
				case '-':
					out = append(out, th.DelDiff.Render(text))
				case '+':
					out = append(out, th.AddDiff.Render(text))
				default:
					out = append(out, th.Dim.Render(text))
				}
			}
		}
	}
	for i := range out {
		out[i] = ansi.Truncate(out[i], width, "…")
	}
	return out
}

// stripC1 removes the C1 control characters (U+0080..U+009F) from text that is
// drawn: a terminal may act on them as 8-bit escape codes.
func stripC1(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 0x80 && r <= 0x9f {
			return -1
		}
		return r
	}, s)
}

// wrapText wraps plain text to width cells. Escape sequences in the agent's
// text are removed, so it cannot change the terminal state.
func wrapText(s string, width int) []string {
	if width < 1 {
		width = 1
	}
	s = stripC1(strings.ReplaceAll(ansi.Strip(s), "\r", ""))
	s = strings.ReplaceAll(s, "\t", "    ")
	var out []string
	for _, para := range strings.Split(s, "\n") {
		out = append(out, strings.Split(ansi.Wrap(para, width, ""), "\n")...)
	}
	return out
}

// prefixLines puts first before the first line and rest before the others,
// and styles each line's text.
func prefixLines(lines []string, first, rest string, style lipgloss.Style) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		pre := rest
		if i == 0 {
			pre = first
		}
		out[i] = pre + style.Render(l)
	}
	return out
}
