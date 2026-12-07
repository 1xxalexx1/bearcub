// Package copymode is the state of a PTY pane's copy mode: a cursor, a view
// and a selection over the pane's scrollback and live screen, with line
// search and the text to yank. It is pure: no I/O and no rendering. The UI
// reads the pane through Source and draws the lines itself.
//
// Lines have absolute numbers. Line i of the history (0 is the oldest kept
// line) is Oldest()+i, and live screen row r is Live()+r. Oldest rises when
// the history cap drops a line and Live rises when a line scrolls into the
// history, so a number keeps naming the same line while output arrives. That
// is why a view scrolled up does not move when the child prints.
package copymode

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// MaxYankBytes caps what one yank puts on the clipboard. Terminals refuse
// long OSC 52 payloads, so the copy is cut at a line boundary below this.
const MaxYankBytes = 64 << 10

// Source is the pane's text, as copy mode sees it.
type Source interface {
	// Oldest is the absolute number of the oldest history line kept.
	Oldest() int
	// Live is the absolute number of the first live screen row, which is
	// also one past the newest history line.
	Live() int
	// Text is the plain text of line abs, or "" when it has none.
	Text(abs int) string
}

// State is one pane's copy mode. The zero value is not used; Enter makes one.
type State struct {
	// Top is the absolute number of the first line in view.
	Top int
	// Cursor is the highlighted line.
	Cursor int
	// Anchor is where a line selection started; it is used while Selecting.
	Anchor    int
	Selecting bool

	// Query is the last search that ran; Matches are the absolute numbers of
	// the lines that contain it, taken when the search ran.
	Query   string
	Matches []int

	// Searching is true while the "/" prompt is open; Input is what it holds.
	Searching bool
	Input     []rune

	// Notice is a one-line message for the status line, set by the last
	// command ("search wrapped", "no match", ...). Empty when there is none.
	Notice string

	// NewOutput is set when output arrived while the view was above the live
	// screen, so there is output below the view that it does not show.
	NewOutput bool
}

// Enter starts copy mode with the view on the live screen and the cursor on
// its bottom row.
func Enter(src Source, rows int) *State {
	s := &State{Top: src.Live(), Cursor: src.Live() + rows - 1}
	s.clamp(src, rows)
	return s
}

// Offset is how many lines the view is above the live screen. It is what the
// status line shows as "[copy +N]".
func (s *State) Offset(src Source) int { return max(0, src.Live()-s.Top) }

// AtLive reports whether the view shows the live screen.
func (s *State) AtLive(src Source) bool { return s.Top >= src.Live() }

// Move moves the cursor by delta lines and scrolls the view just enough to
// keep it in view.
func (s *State) Move(src Source, rows, delta int) {
	s.Cursor = clamp(s.Cursor+delta, src.Oldest(), src.Live()+rows-1)
	if s.Cursor < s.Top {
		s.Top = s.Cursor
	}
	if s.Cursor > s.Top+rows-1 {
		s.Top = s.Cursor - rows + 1
	}
	s.clamp(src, rows)
}

// Scroll moves the view by delta lines and keeps the cursor on screen. The
// cursor does not move otherwise, so a wheel notch leaves the line selected.
func (s *State) Scroll(src Source, rows, delta int) {
	s.Top += delta
	s.clamp(src, rows)
	s.Cursor = clamp(s.Cursor, s.Top, s.Top+rows-1)
}

// Edge jumps to the oldest kept line (top) or to the live screen's bottom.
func (s *State) Edge(src Source, rows int, top bool) {
	if top {
		s.Top, s.Cursor = src.Oldest(), src.Oldest()
	} else {
		s.Top, s.Cursor = src.Live(), src.Live()+rows-1
	}
	s.clamp(src, rows)
}

// Sync brings the state up to date after a key or a resize: the view and
// cursor are clamped to what exists now, and NewOutput clears once the view
// is back on the live screen.
func (s *State) Sync(src Source, rows int) {
	s.clamp(src, rows)
	if s.AtLive(src) {
		s.NewOutput = false
	}
}

// Output is Sync for child output. Output that lands below a view that is
// above the live screen sets NewOutput. The view itself does not move: its
// line numbers keep naming the same lines.
func (s *State) Output(src Source, rows int) {
	s.Sync(src, rows)
	if !s.AtLive(src) {
		s.NewOutput = true
	}
}

// clamp keeps Top within the history and the live screen, and the cursor
// within the lines that exist.
func (s *State) clamp(src Source, rows int) {
	s.Top = clamp(s.Top, src.Oldest(), src.Live())
	s.Cursor = clamp(s.Cursor, src.Oldest(), src.Live()+rows-1)
}

// ToggleSelect starts a line selection at the cursor, or ends it.
func (s *State) ToggleSelect() {
	s.Selecting = !s.Selecting
	s.Anchor = s.Cursor
}

// Range is the inclusive span of lines a yank copies: the selection when one
// is active, else the cursor line.
func (s *State) Range() (lo, hi int) {
	if !s.Selecting {
		return s.Cursor, s.Cursor
	}
	return min(s.Anchor, s.Cursor), max(s.Anchor, s.Cursor)
}

// Yank returns the text of the range, lines joined by LF, and how many lines
// it holds. Text beyond MaxYankBytes is cut at a line boundary, so the count
// is of the lines returned. Trailing blanks of each line are already dropped
// by Source.Text.
func (s *State) Yank(src Source) (text string, lines int) {
	lo, hi := s.Range()
	var b strings.Builder
	for abs := lo; abs <= hi; abs++ {
		line := src.Text(abs)
		if abs > lo {
			if b.Len()+1+len(line) > MaxYankBytes {
				break
			}
			b.WriteByte('\n')
		}
		b.WriteString(line)
		lines++
	}
	return sanitize.Text(b.String()), lines
}

// Clipboard returns the OSC 52 sequence that puts text on the system
// clipboard: the text is base64 encoded, and it is the plain text the caller
// passes, so no SGR or control characters reach the terminal.
func Clipboard(text string) string {
	return ansi.SetSystemClipboard(text)
}

// Find runs a case-insensitive search over every line from the oldest kept
// to the bottom of the live screen. It sets Query and Matches, then moves the
// cursor to the first match at or below the cursor, wrapping to the first
// match when there is none. An empty query clears the matches.
func (s *State) Find(src Source, rows int, query string) {
	s.Query = query
	s.Matches = nil
	s.Notice = ""
	if query == "" {
		return
	}
	needle := strings.ToLower(query)
	for abs := src.Oldest(); abs < src.Live()+rows; abs++ {
		if strings.Contains(strings.ToLower(src.Text(abs)), needle) {
			s.Matches = append(s.Matches, abs)
		}
	}
	if len(s.Matches) == 0 {
		s.Notice = "no match for " + query
		return
	}
	for _, m := range s.Matches {
		if m >= s.Cursor {
			s.goTo(src, rows, m)
			return
		}
	}
	s.Notice = "search wrapped"
	s.goTo(src, rows, s.Matches[0])
}

// Step moves to the next match after the cursor (dir > 0, n) or the previous
// one before it (dir < 0, N). It wraps at either end and says so in Notice.
func (s *State) Step(src Source, rows, dir int) {
	s.Notice = ""
	if len(s.Matches) == 0 {
		if s.Query != "" {
			s.Notice = "no match for " + s.Query
		}
		return
	}
	if dir > 0 {
		for _, m := range s.Matches {
			if m > s.Cursor {
				s.goTo(src, rows, m)
				return
			}
		}
		s.Notice = "search wrapped"
		s.goTo(src, rows, s.Matches[0])
		return
	}
	for i := len(s.Matches) - 1; i >= 0; i-- {
		if s.Matches[i] < s.Cursor {
			s.goTo(src, rows, s.Matches[i])
			return
		}
	}
	s.Notice = "search wrapped"
	s.goTo(src, rows, s.Matches[len(s.Matches)-1])
}

// goTo puts the cursor on abs and brings it into view.
func (s *State) goTo(src Source, rows, abs int) {
	s.Cursor = abs
	s.Move(src, rows, 0)
}

func clamp(v, lo, hi int) int {
	if hi < lo {
		hi = lo
	}
	return max(lo, min(v, hi))
}
