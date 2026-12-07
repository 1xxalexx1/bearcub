//go:build unix

package ui

import (
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/chat"
	"github.com/1xxalexx1/bearcub/internal/copymode"
	"github.com/1xxalexx1/bearcub/internal/mdlite"
	"github.com/1xxalexx1/bearcub/internal/pty"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// paneSource is the text of a PTY pane's emulator, as copy mode reads it.
// Lines below the history are the live screen rows; the emulator's Render
// is the screen's SGR text.
type paneSource struct{ e pty.Emulator }

// Oldest is the absolute number of the oldest history line kept.
func (s paneSource) Oldest() int { return s.e.ScrollbackPushed() - s.e.ScrollbackLen() }

// Live is the absolute number of the first live screen row.
func (s paneSource) Live() int { return s.e.ScrollbackPushed() }

// Text is the plain text of line abs.
func (s paneSource) Text(abs int) string {
	switch {
	case abs < s.Oldest():
		return ""
	case abs < s.Live():
		_, plain := s.e.ScrollbackRow(abs - s.Oldest())
		return plain
	}
	if rows := screenLines(s.e); abs-s.Live() < len(rows) {
		// Trailing blanks go, as they do for a history line.
		return strings.TrimRight(ansi.Strip(rows[abs-s.Live()]), " ")
	}
	return ""
}

// screenLines is the live screen as SGR text, one entry per row.
func screenLines(e pty.Emulator) []string { return strings.Split(e.Render(), "\n") }

// copyRows is the number of rows a copy-mode view has: the pane's inner height.
func copyRows(p *pane) int { return max(1, p.rows) }

// enterCopy starts copy mode on pane i of the active tab, when it is an agent
// terminal and the child is not on the alternate screen (which keeps no
// history).
func (m Model) enterCopy(i int) (Model, tea.Cmd) {
	p := &m.cur().panes[i]
	if p.kind != kindSession || p.session == nil {
		m.notice = "copy mode works on an agent terminal pane"
		return m, nil
	}
	if p.cm != nil {
		return m, nil
	}
	e := p.session.Emulator()
	if e.OnAltScreen() {
		m.notice = "the agent is on the alternate screen, which keeps no scrollback"
		return m, nil
	}
	p.cm = copymode.Enter(paneSource{e}, copyRows(p))
	return m, nil
}

// enterCopyFocused is prefix [ and the palette command.
func (m Model) enterCopyFocused() (Model, tea.Cmd) {
	i, p := m.focusedPane()
	if p == nil {
		return m, nil
	}
	return m.enterCopy(i)
}

// sessionWheel handles a wheel notch over pane id of the active tab. A pane
// that is not in copy mode enters it when the child has not asked for mouse
// reports and is not on the alternate screen; the pane is focused, because
// copy-mode keys go to the focused pane. Otherwise the wheel does nothing.
func (m Model) sessionWheel(id int, up bool) Model {
	t := m.cur()
	p := &t.panes[t.index(id)]
	if p.session == nil {
		return m
	}
	e := p.session.Emulator()
	if p.cm == nil {
		if !p.running() || e.MouseMode() || e.OnAltScreen() {
			return m
		}
		t.focus = id
		p.cm = copymode.Enter(paneSource{e}, copyRows(p))
	}
	d := mouseWheelLines
	if up {
		d = -d
	}
	p.cm.Scroll(paneSource{e}, copyRows(p), d)
	return m
}

// copyKey handles a key while pane i is in copy mode. Nothing reaches the
// child. The "/" prompt takes text first; then the navigation keys.
func (m Model) copyKey(i int, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 {
		return m.copyChunk(i, msg.Runes)
	}
	p := &m.cur().panes[i]
	s := p.cm
	src := paneSource{p.session.Emulator()}
	rows := copyRows(p)
	s.Notice = ""

	if s.Searching {
		switch msg.Type {
		case tea.KeyEnter:
			s.Searching = false
			s.Find(src, rows, string(s.Input))
			s.Input = nil
		case tea.KeyEsc:
			s.Searching = false
			s.Input = nil
		case tea.KeyBackspace:
			if n := len(s.Input); n > 0 {
				s.Input = s.Input[:n-1]
			}
		case tea.KeySpace:
			s.Input = append(s.Input, ' ')
		case tea.KeyRunes:
			s.Input = append(s.Input, msg.Runes...)
		}
		s.Sync(src, rows)
		return m, nil
	}

	half, page := max(1, rows/2), max(1, rows-1)
	var cmd tea.Cmd
	switch msg.String() {
	case "esc", "q":
		p.cm = nil
		return m, nil
	case "j", "down":
		s.Move(src, rows, 1)
	case "k", "up":
		s.Move(src, rows, -1)
	case "ctrl+d":
		s.Move(src, rows, half)
	case "ctrl+u":
		s.Move(src, rows, -half)
	case "pgdown":
		s.Move(src, rows, page)
	case "pgup":
		s.Move(src, rows, -page)
	case "g":
		s.Edge(src, rows, true)
	case "G":
		s.Edge(src, rows, false)
	case "/":
		s.Searching = true
		s.Input = nil
	case "n":
		s.Step(src, rows, 1)
	case "N":
		s.Step(src, rows, -1)
	case "v":
		s.ToggleSelect()
	case "y":
		m, cmd = m.copyYank(p)
	}
	s.Sync(src, rows)
	return m, cmd
}

// copyChunk handles a key message that carries several runes (keys that
// arrived together). Each rune is one key press, in order, so "/abc" opens the
// search and types abc, and "jj" moves twice. Copy mode may end part-way (q,
// esc): the runes after that are dropped, not sent to the agent.
func (m Model) copyChunk(i int, runes []rune) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	for _, r := range runes {
		if m.cur().panes[i].cm == nil {
			break
		}
		next, cmd := m.copyKey(i, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(Model)
		cmds = append(cmds, cmd)
	}
	return m, tea.Batch(cmds...)
}

// copyYank puts the selection, or the cursor line, on the clipboard with an
// OSC 52 sequence written to the terminal between frames. Terminals may
// ignore OSC 52; the notice says only that the text was sent.
func (m Model) copyYank(p *pane) (Model, tea.Cmd) {
	s := p.cm
	lo, hi := s.Range()
	text, n := s.Yank(paneSource{p.session.Emulator()})
	s.Selecting = false
	if text == "" {
		m.notice = "the line is empty: nothing copied"
		return m, nil
	}
	// copymode.Yank already stops at its own cap, without saying so. Count
	// the lines it dropped, and cap again at clipboardCap, so the notice
	// tells the truth in both cases.
	text, cut := capClipboard(text)
	cut = cut || n < hi-lo+1
	if cut {
		n = strings.Count(text, "\n") + 1
	}
	word := "lines"
	if n == 1 {
		word = "line"
	}
	if cut {
		m.notice = fmt.Sprintf("copied the first 64 KiB: %d %s (OSC 52: the terminal may ignore it)", n, word)
	} else {
		m.notice = fmt.Sprintf("copied %d %s (OSC 52: the terminal may ignore it)", n, word)
	}
	return m, m.clipboardCmd(text)
}

// clipboardCmd puts text on the clipboard: an OSC 52 sequence written to the
// terminal between frames. It is nil when there is no terminal to write to.
// Every copy goes through here, copy mode and the palette alike.
func (m Model) clipboardCmd(text string) tea.Cmd {
	out := m.clipOut
	if out == nil {
		return nil
	}
	seq := copymode.Clipboard(text)
	return runCmd(func() { _, _ = io.WriteString(out, seq) })
}

// clipboardCap is the most text one palette copy puts on the clipboard.
const clipboardCap = 64 << 10

// clipboardText is the payload of a copy: the plain text (escape sequences are
// stripped whole, then sanitize.Text) without trailing line breaks, cut to
// clipboardCap bytes.
// The cut is at a line boundary; a single line longer than the cap is cut at
// a character boundary. truncated reports a cut.
func clipboardText(s string) (text string, truncated bool) {
	return capClipboard(strings.TrimRight(sanitize.Text(ansi.Strip(s)), "\n"))
}

// capClipboard cuts text to clipboardCap bytes, at a line boundary when there
// is one. truncated reports a cut.
func capClipboard(text string) (string, bool) {
	if len(text) <= clipboardCap {
		return text, false
	}
	if i := strings.LastIndexByte(text[:clipboardCap], '\n'); i >= 0 {
		return text[:i], true
	}
	n := clipboardCap
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n], true
}

// copyText copies the payload of text and sets the notice to what was sent.
func (m Model) copyText(text string) (Model, tea.Cmd) {
	text, cut := clipboardText(text)
	if text == "" {
		m.notice = "nothing to copy: the text is empty"
		return m, nil
	}
	n := strings.Count(text, "\n") + 1
	word := "lines"
	if n == 1 {
		word = "line"
	}
	m.notice = fmt.Sprintf("copied %d %s (your terminal must allow OSC 52)", n, word)
	if cut {
		m.notice += "; cut to 64 KiB"
	}
	return m, m.clipboardCmd(text)
}

// lastAgentText is the Markdown source of the latest agent message of p, when
// p is a chat pane that has one.
func lastAgentText(p *pane) (string, bool) {
	if p == nil || p.kind != kindChat || p.chat == nil || p.chat.t == nil {
		return "", false
	}
	items := p.chat.t.Items
	for i := len(items) - 1; i >= 0; i-- {
		if am, ok := items[i].(*chat.AgentMessage); ok {
			return am.Text, true
		}
	}
	return "", false
}

// lastCodeBlock is the body of the last fenced code block in the latest agent
// message that has one.
func lastCodeBlock(p *pane) (string, bool) {
	if p == nil || p.kind != kindChat || p.chat == nil || p.chat.t == nil {
		return "", false
	}
	items := p.chat.t.Items
	for i := len(items) - 1; i >= 0; i-- {
		am, ok := items[i].(*chat.AgentMessage)
		if !ok {
			continue
		}
		if body, ok := mdlite.LastCodeBlock(am.Text); ok {
			return body, true
		}
	}
	return "", false
}

// copyBlocked is why the copy palette commands cannot run now, or "" when they
// can: the focused pane must be a chat with an agent reply.
func copyBlocked(m Model) string {
	_, p := m.focusedPane()
	if p == nil || p.kind != kindChat || p.chat == nil {
		return "focus a chat pane"
	}
	if _, ok := lastAgentText(p); !ok {
		return "no agent reply yet"
	}
	return ""
}

// copyCodeBlocked is copyBlocked, plus: some agent reply has a code block.
func copyCodeBlocked(m Model) string {
	if why := copyBlocked(m); why != "" {
		return why
	}
	if _, ok := lastCodeBlock(focused(m)); !ok {
		return "no code block in the agent replies"
	}
	return ""
}

// focused is the focused pane of the active tab, or nil.
func focused(m Model) *pane {
	_, p := m.focusedPane()
	return p
}

// copyLastReply is the palette's "copy last agent reply": the Markdown source
// of the latest agent message of the focused chat pane.
func copyLastReply(m Model) (Model, tea.Cmd) {
	text, ok := lastAgentText(focused(m))
	if !ok {
		m.notice = "copy last agent reply: " + copyBlocked(m)
		return m, nil
	}
	return m.copyText(text)
}

// copyLastCode is the palette's "copy last code block".
func copyLastCode(m Model) (Model, tea.Cmd) {
	body, ok := lastCodeBlock(focused(m))
	if !ok {
		m.notice = "copy last code block: " + copyCodeBlocked(m)
		return m, nil
	}
	return m.copyText(body)
}

// copyBody is the view of a pane in copy mode: iw by ih cells of history and
// live lines from the view's top. The cursor line and the selection are
// reversed; a line with a search match is shown as plain text with the matches
// reversed, which is the one place colour is lost in copy mode.
func copyBody(p pane, iw, ih int) []string {
	s := p.cm
	e := p.session.Emulator()
	src := paneSource{e}
	lo, hi := s.Range()
	screen := screenLines(e)
	out := make([]string, ih)
	for i := range out {
		abs := s.Top + i
		var styled, plain string
		switch {
		case abs < src.Oldest():
		case abs < src.Live():
			styled, plain = e.ScrollbackRow(abs - src.Oldest())
		case abs-src.Live() < len(screen):
			styled = screen[abs-src.Live()]
			plain = ansi.Strip(styled)
		}
		switch {
		case abs >= lo && abs <= hi:
			line := ansi.Truncate(plain, iw, "")
			if d := iw - lipgloss.Width(line); d > 0 {
				line += strings.Repeat(" ", d)
			}
			out[i] = "\x1b[7m" + line + "\x1b[27m"
		case s.Query != "" && containsFold(plain, s.Query):
			out[i] = highlightMatches(plain, s.Query)
		default:
			out[i] = styled
		}
	}
	return out
}

// containsFold reports whether s contains q, ignoring case.
func containsFold(s, q string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(q))
}

// highlightMatches returns plain with every case-insensitive match of q
// reversed.
func highlightMatches(plain, q string) string {
	pr := []rune(plain)
	qr := []rune(strings.ToLower(q))
	var b strings.Builder
	for i := 0; i < len(pr); {
		if len(qr) > 0 && i+len(qr) <= len(pr) && equalLowerRunes(pr[i:i+len(qr)], qr) {
			b.WriteString("\x1b[7m" + string(pr[i:i+len(qr)]) + "\x1b[27m")
			i += len(qr)
			continue
		}
		b.WriteRune(pr[i])
		i++
	}
	return b.String()
}

// equalLowerRunes reports whether a, lowered rune by rune, equals b.
func equalLowerRunes(a, b []rune) bool {
	for i := range a {
		if unicode.ToLower(a[i]) != b[i] {
			return false
		}
	}
	return true
}

// copyStatusText is the status line while a pane is in copy mode: the offset
// badge, the "/" prompt or the key hints.
func copyStatusText(p pane, pfx string) string {
	s := p.cm
	src := paneSource{p.session.Emulator()}
	badge := fmt.Sprintf(" [copy +%d]", s.Offset(src))
	if s.NewOutput {
		badge += " ↓ new output"
	}
	if s.Searching {
		return badge + " · / " + string(s.Input) + "▏ · enter find · esc cancel"
	}
	page := "ctrl-u/d page"
	if pfx == "ctrl-u" || pfx == "ctrl-d" {
		page = "pgup/pgdn page" // that ctrl key is the prefix here
	}
	hints := " · j/k move · " + page + " · g/G top/bottom · / search · n/N next/prev · v select · y yank · q exit"
	if s.Notice != "" {
		hints = " · " + s.Notice + hints
	}
	return badge + hints
}
