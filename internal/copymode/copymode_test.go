package copymode

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

// fakeSrc is history lines oldest..Live()-1 followed by live screen rows.
type fakeSrc struct {
	oldest int
	lines  []string
	screen []string
}

func (f *fakeSrc) Oldest() int { return f.oldest }
func (f *fakeSrc) Live() int   { return f.oldest + len(f.lines) }
func (f *fakeSrc) Text(abs int) string {
	if abs < f.oldest {
		return ""
	}
	if abs < f.Live() {
		return f.lines[abs-f.oldest]
	}
	if r := abs - f.Live(); r < len(f.screen) {
		return f.screen[r]
	}
	return ""
}

// newSrc makes history "line 0".."line n-1" and rows screen rows.
func newSrc(n, rows int) *fakeSrc {
	f := &fakeSrc{}
	for i := 0; i < n; i++ {
		f.lines = append(f.lines, fmt.Sprintf("line %d", i))
	}
	for r := 0; r < rows; r++ {
		f.screen = append(f.screen, fmt.Sprintf("screen %d", r))
	}
	return f
}

func TestEnterStartsOnLiveScreen(t *testing.T) {
	src := newSrc(100, 5)
	s := Enter(src, 5)
	if s.Top != 100 || s.Cursor != 104 || s.Offset(src) != 0 || !s.AtLive(src) {
		t.Fatalf("enter: top=%d cursor=%d offset=%d", s.Top, s.Cursor, s.Offset(src))
	}
}

func TestMoveAndEdgesStayInBounds(t *testing.T) {
	src := newSrc(20, 5)
	s := Enter(src, 5)
	s.Edge(src, 5, true)
	if s.Cursor != 0 || s.Top != 0 {
		t.Fatalf("g: cursor=%d top=%d", s.Cursor, s.Top)
	}
	s.Move(src, 5, -10)
	if s.Cursor != 0 {
		t.Fatalf("move above top: cursor=%d", s.Cursor)
	}
	s.Move(src, 5, 1000)
	if s.Cursor != 24 || s.Top != 20 {
		t.Fatalf("move past bottom: cursor=%d top=%d", s.Cursor, s.Top)
	}
	s.Edge(src, 5, true)
	s.Edge(src, 5, false)
	if s.Cursor != 24 || s.Top != 20 || s.Offset(src) != 0 {
		t.Fatalf("G: cursor=%d top=%d", s.Cursor, s.Top)
	}
}

func TestMoveFollowsCursorIntoView(t *testing.T) {
	src := newSrc(50, 5)
	s := Enter(src, 5)
	s.Move(src, 5, -20) // cursor 54-20 = 34
	if s.Cursor != 34 || s.Cursor < s.Top || s.Cursor > s.Top+4 {
		t.Fatalf("cursor %d not in view [%d,%d]", s.Cursor, s.Top, s.Top+4)
	}
}

func TestScrollKeepsCursorInView(t *testing.T) {
	src := newSrc(50, 5)
	s := Enter(src, 5)
	s.Scroll(src, 5, -3)
	if s.Top != 47 || s.Offset(src) != 3 {
		t.Fatalf("scroll: top=%d offset=%d", s.Top, s.Offset(src))
	}
	if s.Cursor < s.Top || s.Cursor > s.Top+4 {
		t.Fatalf("cursor %d left the view [%d,%d]", s.Cursor, s.Top, s.Top+4)
	}
	s.Scroll(src, 5, -1000)
	if s.Top != 0 {
		t.Fatalf("scroll past top: top=%d", s.Top)
	}
}

func TestNewOutputKeepsViewAndSetsMarker(t *testing.T) {
	src := newSrc(50, 5)
	s := Enter(src, 5)
	s.Scroll(src, 5, -10) // top = 40 -> "line 40"
	if got := src.Text(s.Top); got != "line 40" {
		t.Fatalf("top text %q", got)
	}
	for i := 50; i < 57; i++ { // 7 lines scroll into history
		src.lines = append(src.lines, fmt.Sprintf("line %d", i))
	}
	s.Output(src, 5)
	if got := src.Text(s.Top); got != "line 40" {
		t.Fatalf("view moved: top text %q", got)
	}
	if !s.NewOutput || s.Offset(src) != 17 {
		t.Fatalf("newOutput=%v offset=%d, want marker and offset 17", s.NewOutput, s.Offset(src))
	}
	s.Edge(src, 5, false)
	s.Sync(src, 5)
	if s.NewOutput {
		t.Fatal("marker still set at the live screen")
	}
}

func TestCapDropsOldestWithoutMovingTheView(t *testing.T) {
	src := newSrc(10, 5)
	s := Enter(src, 5)
	s.Scroll(src, 5, -5) // top line 5
	src.oldest += 3      // the cap drops lines 0..2
	src.lines = src.lines[3:]
	s.Sync(src, 5)
	if got := src.Text(s.Top); got != "line 5" {
		t.Fatalf("after cap the view shows %q, want line 5", got)
	}
}

func TestYankSelectionAndCurrentLine(t *testing.T) {
	src := newSrc(10, 5)
	s := Enter(src, 5) // cursor 14, the bottom screen row
	text, n := s.Yank(src)
	if n != 1 || text != "screen 4" {
		t.Fatalf("current line yank = %q (%d)", text, n)
	}
	s.Move(src, 5, -8) // cursor 6
	s.ToggleSelect()
	s.Move(src, 5, 3) // cursor 9
	text, n = s.Yank(src)
	if n != 4 || text != "line 6\nline 7\nline 8\nline 9" {
		t.Fatalf("selection yank = %q (%d)", text, n)
	}
	want := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x07"
	if got := Clipboard(text); got != want {
		t.Fatalf("clipboard = %q want %q", got, want)
	}
}

func TestYankDropsControlCharacters(t *testing.T) {
	src := &fakeSrc{lines: []string{"a\x07b\x1b]0;t\x07c"}, screen: []string{"x"}}
	s := Enter(src, 1)
	s.Move(src, 1, -1)
	text, _ := s.Yank(src)
	if strings.ContainsAny(text, "\x1b\x07") || text != "abc" {
		t.Fatalf("yank text %q", text)
	}
}

func TestYankCapsAtLineBoundary(t *testing.T) {
	long := strings.Repeat("x", 1000)
	src := &fakeSrc{screen: []string{"end"}}
	for i := 0; i < 200; i++ {
		src.lines = append(src.lines, long)
	}
	s := Enter(src, 1)
	s.Move(src, 1, -199)
	s.ToggleSelect()
	s.Move(src, 1, 199)
	text, n := s.Yank(src)
	if len(text) > MaxYankBytes || n >= 200 || strings.HasSuffix(text, "\n") || n == 0 {
		t.Fatalf("len=%d lines=%d", len(text), n)
	}
}

func TestSearchForwardWrapAndSteps(t *testing.T) {
	src := &fakeSrc{
		lines:  []string{"alpha", "Beta needle", "gamma", "needle delta", "eps"},
		screen: []string{"a", "b", "c"},
	}
	rows := 3
	s := Enter(src, rows)
	s.Edge(src, rows, true) // cursor 0
	s.Find(src, rows, "NEEDLE")
	if len(s.Matches) != 2 || s.Matches[0] != 1 || s.Matches[1] != 3 {
		t.Fatalf("matches = %v", s.Matches)
	}
	if s.Cursor != 1 {
		t.Fatalf("first match cursor = %d", s.Cursor)
	}
	s.Step(src, rows, +1)
	if s.Cursor != 3 || s.Notice != "" {
		t.Fatalf("n: cursor=%d notice=%q", s.Cursor, s.Notice)
	}
	s.Step(src, rows, +1)
	if s.Cursor != 1 || s.Notice != "search wrapped" {
		t.Fatalf("n wrap: cursor=%d notice=%q", s.Cursor, s.Notice)
	}
	s.Step(src, rows, -1)
	if s.Cursor != 3 || s.Notice != "search wrapped" {
		t.Fatalf("N wrap: cursor=%d notice=%q", s.Cursor, s.Notice)
	}
	s.Step(src, rows, -1)
	if s.Cursor != 1 || s.Notice != "" {
		t.Fatalf("N: cursor=%d notice=%q", s.Cursor, s.Notice)
	}
}

func TestSearchWrapsWhenNothingBelowCursor(t *testing.T) {
	src := newSrc(5, 2)
	s := Enter(src, 2) // cursor 6, bottom
	s.Find(src, 2, "line 2")
	if s.Cursor != 2 || s.Notice != "search wrapped" {
		t.Fatalf("cursor=%d notice=%q", s.Cursor, s.Notice)
	}
}

func TestSearchNoMatch(t *testing.T) {
	src := newSrc(5, 2)
	s := Enter(src, 2)
	before := s.Cursor
	s.Find(src, 2, "zzz")
	if len(s.Matches) != 0 || s.Notice != "no match for zzz" {
		t.Fatalf("matches=%v notice=%q", s.Matches, s.Notice)
	}
	s.Step(src, 2, 1)
	if s.Cursor != before {
		t.Fatalf("step with no matches moved the cursor to %d", s.Cursor)
	}
}

func TestSearchFindsLiveScreenRows(t *testing.T) {
	src := newSrc(3, 2)
	src.screen[1] = "prompt here"
	s := Enter(src, 2)
	s.Find(src, 2, "prompt")
	if len(s.Matches) != 1 || s.Matches[0] != 4 {
		t.Fatalf("matches = %v", s.Matches)
	}
}
