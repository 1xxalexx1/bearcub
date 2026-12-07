//go:build unix

package pty

import (
	"io"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"tuios.dev/vt"
)

// Emulator is the terminal emulator used for a pane. It is the only part of
// the pty package that knows which VT library is in use, so it can be swapped.
//
// An Emulator is not safe for concurrent use. The UI calls it from the Bubble
// Tea update loop only.
type Emulator interface {
	// Write feeds child output (raw bytes, may contain escape sequences).
	Write(p []byte) (int, error)
	// Resize sets the screen size in cells.
	Resize(cols, rows int)
	// Render returns the screen as lines joined by "\n", styled with SGR.
	Render() string
	// Text returns the visible screen as plain text: lines joined by "\n", no escape sequences.
	Text() string
	// RowWrapped reports whether visible row y carries on into row y+1 because
	// autowrap moved the text there (a soft wrap), not because a line break was
	// written. It is false for a row out of range.
	RowWrapped(y int) bool
	// Title is the window title the child set with OSC 0 or 2, or "" when it
	// set none. The text is raw: a caller shows it only after sanitizing it.
	Title() string
	// Cursor returns the cursor cell (0-based) and whether it is visible.
	Cursor() (x, y int, visible bool)
	// ApplicationCursorKeys reports whether the child enabled application
	// cursor key mode (DECCKM, CSI ?1h). Arrow and Home/End keys then use
	// SS3 (ESC O x) instead of CSI.
	ApplicationCursorKeys() bool
	// MouseMode reports whether the child turned on mouse tracking (DECSET
	// 1000, 1002 or 1003).
	MouseMode() bool
	// EncodeMouse returns the bytes that report ev to the child, in the
	// encoding the child asked for (SGR 1006 when set, X10 otherwise, or the
	// other encodings the library knows). It returns nil when the child's
	// mouse mode does not report that kind of event (for example motion
	// without 1002 or 1003).
	EncodeMouse(ev MouseEvent) []byte
	// FocusReportingEnabled reports whether the child turned on focus event
	// reporting (DECSET 1004).
	FocusReportingEnabled() bool
	// Focus and Blur queue a focus-in (CSI I) or focus-out (CSI O) report for
	// the child. They queue nothing unless the child enabled mode 1004.
	Focus()
	Blur()
	// Replies returns a reader of bytes the emulator wants sent back to the
	// child (answers to queries such as device attributes, and key input).
	Replies() io.Reader
	// Paste sends text to the child as paste input, honouring bracketed paste
	// mode if the child enabled it.
	Paste(text string)
	// BracketedPaste reports whether the child enabled bracketed paste (mode 2004).
	BracketedPaste() bool
	// Close stops the emulator; further Write calls fail.
	Close() error

	// OnAltScreen reports whether the child is on the alternate screen. The
	// alternate screen keeps no history, so ScrollbackLen does not grow there.
	OnAltScreen() bool
	// ScrollbackLen is the number of history lines the main screen holds now,
	// oldest first. Lines that scroll off the top of the main screen are kept
	// here; lines scrolled off the alternate screen are not.
	ScrollbackLen() int
	// ScrollbackPushed is how many lines have ever entered the history,
	// including ones since dropped by the cap. Absolute line numbers built
	// from it do not move when old lines are dropped: history line i (0 is
	// the oldest kept) is ScrollbackPushed()-ScrollbackLen()+i, and live
	// screen row r is ScrollbackPushed()+r.
	ScrollbackPushed() int
	// ScrollbackRow returns history line i (0 is the oldest kept) as SGR
	// styled text and as plain text. Both are empty when i is out of range.
	ScrollbackRow(i int) (styled, plain string)
	// ScrollbackText returns history line i as plain text (the same text as
	// ScrollbackRow's plain). It is "" when i is out of range. It skips the SGR
	// rendering, so a reader that needs only the text (the spend read) is cheap.
	ScrollbackText(i int) string
	// ScrollbackTextRange calls fn with the plain text of history lines from to
	// end-1 (indexes as ScrollbackText), oldest first. It is ScrollbackText for a
	// range, in one pass over the stored lines with no cell decode, so a read of
	// many new lines is cheap. The text is valid only inside fn.
	ScrollbackTextRange(from, end int, fn func(i int, text string))
	// SetScrollbackLimit sets how many history lines are kept. Zero keeps
	// none: lines are dropped as they leave the screen.
	SetScrollbackLimit(n int)
}

// MouseAction is what a mouse event did.
type MouseAction int

const (
	MousePress MouseAction = iota
	MouseRelease
	MouseMotion
)

// MouseButton is the button of a mouse event. Wheel events use the wheel
// buttons with MousePress.
type MouseButton int

const (
	MouseNone MouseButton = iota
	MouseLeft
	MouseMiddle
	MouseRight
	MouseWheelUp
	MouseWheelDown
)

// MouseEvent is a mouse event in the child's own cell coordinates: X and Y
// are 0-based cells of the child's screen.
type MouseEvent struct {
	Action MouseAction
	Button MouseButton
	X, Y   int
}

// vtEmulator wraps tuios.dev/vt. See docs/features/pty-pane.md for why this
// library was chosen over charmbracelet/x/vt.
type vtEmulator struct {
	e *vt.Emulator
	// dropped counts the history lines the library has dropped (the cap, or
	// a clear). It is what makes ScrollbackPushed monotonic.
	dropped int
}

// NewEmulator returns the default Emulator (tuios.dev/vt) sized cols x rows.
// Its history keeps the library default until SetScrollbackLimit is called.
func NewEmulator(cols, rows int) Emulator {
	v := &vtEmulator{e: vt.NewEmulator(cols, rows)}
	v.e.Scrollback().SetOnTrim(func(n int) { v.dropped += n })
	return v
}

func (v *vtEmulator) Write(p []byte) (int, error) { return v.e.Write(p) }

func (v *vtEmulator) Resize(cols, rows int) { v.e.Resize(cols, rows) }

// Render returns the screen as SGR-styled lines. Only SGR survives: the
// library also writes OSC 8 hyperlinks (a child can point a visible word at any
// URL), and a hostile child can send OSC, DCS, SOS, PM or APC strings. See
// keepSGR.
func (v *vtEmulator) Render() string { return keepSGR(v.e.Render()) }

// Text strips the SGR styling from Render.
func (v *vtEmulator) Text() string { return ansi.Strip(v.e.Render()) }

// RowWrapped is the library's soft-wrap flag for visible row y.
func (v *vtEmulator) RowWrapped(y int) bool {
	if y < 0 || y >= v.e.Height() {
		return false
	}
	wrapped, _ := v.e.RowSoftWrapped(y)
	return wrapped
}

// Title is the title the library kept from OSC 0 or 2.
func (v *vtEmulator) Title() string { return v.e.Titles().Title }

func (v *vtEmulator) Cursor() (int, int, bool) {
	pos := v.e.CursorPosition()
	return pos.X, pos.Y, !v.e.IsCursorHidden()
}

func (v *vtEmulator) ApplicationCursorKeys() bool { return v.e.ApplicationCursorKeys() }

func (v *vtEmulator) MouseMode() bool { return v.e.HasMouseMode() }

func (v *vtEmulator) FocusReportingEnabled() bool { return v.e.FocusReportingEnabled() }

func (v *vtEmulator) Focus() { v.e.Focus() }

func (v *vtEmulator) Blur() { v.e.Blur() }

// EncodeMouse maps ev onto the library's event types and lets it encode the
// report for the child's current mouse modes. Motion is dropped unless the
// child asked for 1002 or 1003, because the library does not filter it.
func (v *vtEmulator) EncodeMouse(ev MouseEvent) []byte {
	if ev.Action == MouseMotion && !v.e.SupportsMotionEvents() {
		return nil
	}
	btn := vtButton(ev.Button)
	var msg vt.Mouse
	switch {
	case ev.Button == MouseWheelUp || ev.Button == MouseWheelDown:
		msg = vt.MouseWheel{X: ev.X, Y: ev.Y, Button: btn}
	case ev.Action == MouseRelease:
		msg = vt.MouseRelease{X: ev.X, Y: ev.Y, Button: btn}
	case ev.Action == MouseMotion:
		msg = vt.MouseMotion{X: ev.X, Y: ev.Y, Button: btn}
	default:
		msg = vt.MouseClick{X: ev.X, Y: ev.Y, Button: btn}
	}
	s := v.e.EncodeMouseEvent(msg)
	if s == "" {
		return nil
	}
	return []byte(s)
}

func vtButton(b MouseButton) vt.MouseButton {
	switch b {
	case MouseLeft:
		return vt.MouseLeft
	case MouseMiddle:
		return vt.MouseMiddle
	case MouseRight:
		return vt.MouseRight
	case MouseWheelUp:
		return vt.MouseWheelUp
	case MouseWheelDown:
		return vt.MouseWheelDown
	}
	return vt.MouseNone
}

// Replies reads what the emulator queues for the child. Read blocks until
// data arrives or the emulator is closed (then it returns io.EOF).
func (v *vtEmulator) Replies() io.Reader { return v.e }

// Paste writes text to the child's input. Bracketed paste wraps it in
// CSI 200~ / CSI 201~ only when the child enabled the mode. Control bytes are
// stripped first, so pasted text cannot inject escape sequences.
func (v *vtEmulator) Paste(text string) {
	w := v.e.InputPipe()
	if v.e.BracketedPasteEnabled() {
		_, _ = io.WriteString(w, "\x1b[200~")
		defer io.WriteString(w, "\x1b[201~") //nolint:errcheck
	}
	_, _ = io.WriteString(w, vt.SanitizePaste(text))
}

// BracketedPaste reports whether the child enabled bracketed paste (mode 2004).
func (v *vtEmulator) BracketedPaste() bool { return v.e.BracketedPasteEnabled() }

// PromptBytes returns the bytes that send text to a child as a prompt and
// press Enter: the text wrapped in CSI 200~ / CSI 201~ when bracketed is true,
// then one CR. The text is cleaned the way Paste cleans it (vt.SanitizePaste),
// and CR is removed too, so the text cannot end the paste early or press Enter
// by itself. Newlines stay; a caller that cannot send them must refuse them.
func PromptBytes(text string, bracketed bool) []byte {
	clean := strings.ReplaceAll(vt.SanitizePaste(text), "\r", "")
	b := make([]byte, 0, len(clean)+12)
	if bracketed {
		b = append(b, "\x1b[200~"...)
	}
	b = append(b, clean...)
	if bracketed {
		b = append(b, "\x1b[201~"...)
	}
	return append(b, '\r')
}

func (v *vtEmulator) Close() error { return v.e.Close() }

func (v *vtEmulator) OnAltScreen() bool { return v.e.IsAltScreen() }

func (v *vtEmulator) ScrollbackLen() int { return v.e.ScrollbackLen() }

func (v *vtEmulator) ScrollbackPushed() int { return v.dropped + v.e.ScrollbackLen() }

// ScrollbackTextRange is the plain text of history lines from..end-1, one
// library read (tuios.dev/vt Emulator.ScrollbackText) that builds no cells. A
// line's text is its cells' content with the trailing blanks dropped, as
// uv.Line.String gives it.
func (v *vtEmulator) ScrollbackTextRange(from, end int, fn func(int, string)) {
	var buf []byte
	v.e.ScrollbackText(from, end, func(index, _ int, cells []vt.TextCell) bool {
		buf = buf[:0]
		for _, c := range cells {
			buf = append(buf, c.Content...)
		}
		fn(index, strings.TrimRight(string(buf), " "))
		return true
	})
}

// ScrollbackText is the plain text of history line i, without SGR rendering.
func (v *vtEmulator) ScrollbackText(i int) string {
	line := v.e.ScrollbackLine(i)
	if line == nil {
		return ""
	}
	return line.String()
}

// ScrollbackRow decodes the library's line. Styled is the line's SGR form and
// plain its text without trailing blanks.
func (v *vtEmulator) ScrollbackRow(i int) (string, string) {
	line := v.e.ScrollbackLine(i)
	if line == nil {
		return "", ""
	}
	return keepSGR(line.Render()), line.String()
}

// keepSGR removes every escape sequence from s except SGR (CSI ... m), and
// every C1 control rune. OSC 8 hyperlinks go, and so do OSC, DCS, SOS, PM and
// APC strings with their payload. The visible text between them stays. A
// string ends at BEL (OSC only), at ST (ESC \ or the C1 byte U+009C), or at a
// line break, so an unclosed string cannot swallow the next line. Other
// CSI sequences and the two-byte escapes are dropped too: the frame is drawn
// by bearcub, and a child must not move its cursor or change its modes there.
func keepSGR(s string) string {
	if strings.IndexByte(s, 0x1b) < 0 && !hasC1(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		switch {
		case s[i] == 0x1b:
			end, sgr := escapeEnd(s[i:])
			if sgr {
				b.WriteString(s[i : i+end])
			}
			i += end
		case s[i] == 0xc2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9f:
			i += 2 // a C1 control, as UTF-8
		default:
			b.WriteByte(s[i])
			i++
		}
	}
	return b.String()
}

// hasC1 reports whether s holds a C1 control as UTF-8 (U+0080 to U+009F).
func hasC1(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == 0xc2 && s[i+1] >= 0x80 && s[i+1] <= 0x9f {
			return true
		}
	}
	return false
}

// escapeEnd returns the length of the escape sequence at the start of s
// (s[0] is ESC) and whether it is an SGR. The length is at least 1, so a
// caller always makes progress.
func escapeEnd(s string) (int, bool) {
	if len(s) < 2 {
		return 1, false
	}
	switch s[1] {
	case '[':
		j := 2
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x3f {
			j++
		}
		if j < len(s) && s[j] >= 0x40 && s[j] <= 0x7e {
			return j + 1, s[j] == 'm'
		}
		return j, false // cut short by ESC or a line break
	case ']', 'P', 'X', '^', '_':
		for j := 2; j < len(s); j++ {
			switch {
			case s[j] == 0x07 && s[1] == ']':
				return j + 1, false
			case s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\':
				return j + 2, false
			case s[j] == 0x1b || s[j] == '\n':
				return j, false // the string ended without its terminator
			case s[j] == 0xc2 && j+1 < len(s) && s[j+1] == 0x9c:
				return j + 2, false
			}
		}
		return len(s), false
	}
	j := 1
	for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2f {
		j++
	}
	if j < len(s) && s[j] >= 0x30 && s[j] <= 0x7e {
		return j + 1, false
	}
	return j, false
}

// SetScrollbackLimit sets the library's line cap. Zero discards history
// instead: the library then drops each line as it scrolls off.
func (v *vtEmulator) SetScrollbackLimit(n int) {
	if n <= 0 {
		v.e.DiscardScrollback()
		return
	}
	v.e.SetScrollbackMaxLines(n)
}
