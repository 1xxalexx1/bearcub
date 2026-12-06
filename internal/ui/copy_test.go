//go:build unix

package ui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// copyFixture launches cat on pane 1 and prints lines "line 0".."line 299".
// The history keeps them all (the test default cap is 5000).
func copyFixture(t *testing.T) Model {
	t.Helper()
	m := launch(t, detectModel(catAgents))
	return feedLines(t, m, 0, 300)
}

// feedLines writes "line from" .. "line to-1" to pane 1 as child output.
func feedLines(t *testing.T, m Model, from, to int) Model {
	t.Helper()
	var b strings.Builder
	for i := from; i < to; i++ {
		fmt.Fprintf(&b, "line %d\r\n", i)
	}
	return feedRaw(t, m, b.String())
}

// feedRaw writes raw bytes to pane 1 as child output.
func feedRaw(t *testing.T, m Model, data string) Model {
	t.Helper()
	p := m.cur().panes[0]
	m, _ = update(t, m, outputMsg{pane: p.id, sess: p.sess, data: []byte(data)})
	return m
}

// copyPane is the pane under test, read from the model.
func copyPane(m Model) *pane { return &m.cur().panes[0] }

// srcOf is the copy-mode view of pane 1.
func srcOf(m Model) paneSource { return paneSource{copyPane(m).session.Emulator()} }

// enterCopyKeys opens copy mode with ctrl-a [.
func enterCopyKeys(t *testing.T, m Model) Model {
	t.Helper()
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune('['))
	if copyPane(m).cm == nil {
		t.Fatalf("ctrl-a [ did not enter copy mode: notice %q", m.notice)
	}
	return m
}

// typeKeys presses each rune of s as a key.
func typeKeys(t *testing.T, m Model, s string) Model {
	t.Helper()
	for _, r := range s {
		m, _ = press(t, m, keyRune(r))
	}
	return m
}

func TestCopyModeEntersWithCtrlAAndShowsOffset(t *testing.T) {
	m := enterCopyKeys(t, copyFixture(t))
	if !strings.Contains(statusText(m), "[copy +0]") {
		t.Fatalf("status = %q", statusText(m))
	}
	if copyPane(m).cm.Top != srcOf(m).Live() {
		t.Fatal("copy mode must start on the live screen")
	}
}

func TestCopyModeRefusedOnAlternateScreen(t *testing.T) {
	m := feedRaw(t, copyFixture(t), "\x1b[?1049h")
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune('['))
	if copyPane(m).cm != nil || !strings.Contains(m.notice, "alternate screen") {
		t.Fatalf("copy mode on the alternate screen: cm=%v notice=%q", copyPane(m).cm != nil, m.notice)
	}
}

func TestCopyModeNavigationStaysInBounds(t *testing.T) {
	m := enterCopyKeys(t, copyFixture(t))
	src := srcOf(m)
	for i := 0; i < 400; i++ {
		m, _ = press(t, m, keyRune('k'))
	}
	cm := copyPane(m).cm
	if cm.Cursor < src.Oldest() || cm.Top < src.Oldest() {
		t.Fatalf("k went above the oldest line: cursor %d top %d oldest %d", cm.Cursor, cm.Top, src.Oldest())
	}
	m, _ = press(t, m, keyRune('g'))
	if cm = copyPane(m).cm; cm.Top != src.Oldest() || cm.Cursor != src.Oldest() {
		t.Fatalf("g: top %d cursor %d", cm.Top, cm.Cursor)
	}
	m, _ = press(t, m, keyRune('G'))
	bottom := src.Live() + copyRows(copyPane(m)) - 1
	for i := 0; i < 50; i++ {
		m, _ = press(t, m, keyRune('j'))
	}
	if cm = copyPane(m).cm; cm.Cursor != bottom || cm.Top != src.Live() {
		t.Fatalf("G then j: cursor %d (want %d) top %d (want %d)", cm.Cursor, bottom, cm.Top, src.Live())
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyPgUp})
	m, _ = press(t, m, keyRune('q'))
	if copyPane(m).cm != nil {
		t.Fatal("q must leave copy mode")
	}
}

func TestCopyModeSearchNextPreviousWrap(t *testing.T) {
	m := enterCopyKeys(t, copyFixture(t))
	m = typeKeys(t, m, "/")
	m = typeKeys(t, m, "line 15")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	src := srcOf(m)
	cursorText := func(m Model) string { return src.Text(copyPane(m).cm.Cursor) }

	// Nothing from the bottom on: the first match, with the wrap said.
	if got := cursorText(m); got != "line 15" || copyPane(m).cm.Notice != "search wrapped" {
		t.Fatalf("after / : cursor text %q notice %q", got, copyPane(m).cm.Notice)
	}
	if n := len(copyPane(m).cm.Matches); n != 11 {
		t.Fatalf("matches = %d, want 11 (15 and 150-159)", n)
	}
	m, _ = press(t, m, keyRune('n'))
	if got := cursorText(m); got != "line 150" {
		t.Fatalf("n: %q", got)
	}
	m, _ = press(t, m, keyRune('N'))
	if got := cursorText(m); got != "line 15" {
		t.Fatalf("N: %q", got)
	}
	m, _ = press(t, m, keyRune('N'))
	if got := cursorText(m); got != "line 159" || copyPane(m).cm.Notice != "search wrapped" {
		t.Fatalf("N wrap: %q notice %q", got, copyPane(m).cm.Notice)
	}
	m, _ = press(t, m, keyRune('n'))
	if got := cursorText(m); got != "line 15" || copyPane(m).cm.Notice != "search wrapped" {
		t.Fatalf("n wrap: %q notice %q", got, copyPane(m).cm.Notice)
	}
}

func TestCopyModeSearchPromptEscCancels(t *testing.T) {
	m := enterCopyKeys(t, copyFixture(t))
	m = typeKeys(t, m, "/abc")
	if !copyPane(m).cm.Searching || !strings.Contains(statusText(m), "/ abc") {
		t.Fatalf("prompt not shown: %q", statusText(m))
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if copyPane(m).cm == nil || copyPane(m).cm.Searching || copyPane(m).cm.Query != "" {
		t.Fatal("esc must cancel the prompt, not copy mode")
	}
}

// decodeOSC52 returns the text of an OSC 52 clipboard sequence.
func decodeOSC52(t *testing.T, seq string) string {
	t.Helper()
	const pre, post = "\x1b]52;c;", "\x07"
	if !strings.HasPrefix(seq, pre) || !strings.HasSuffix(seq, post) {
		t.Fatalf("not an OSC 52 sequence: %q", seq)
	}
	raw, err := base64.StdEncoding.DecodeString(seq[len(pre) : len(seq)-len(post)])
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestCopyModeYankSelectionToClipboard(t *testing.T) {
	m := enterCopyKeys(t, copyFixture(t))
	var out bytes.Buffer
	m.clipOut = &out
	src := srcOf(m)

	m, _ = press(t, m, keyRune('k'))
	m, _ = press(t, m, keyRune('v'))
	m, _ = press(t, m, keyRune('k'))
	m, _ = press(t, m, keyRune('k'))
	cm := copyPane(m).cm
	lo, hi := cm.Range()
	var want []string
	for abs := lo; abs <= hi; abs++ {
		want = append(want, src.Text(abs))
	}
	m, cmd := press(t, m, keyRune('y'))
	if cmd == nil {
		t.Fatal("y returned no clipboard command")
	}
	cmd()
	seq := out.String()
	if got := decodeOSC52(t, seq); got != strings.Join(want, "\n") {
		t.Fatalf("clipboard text = %q, want %q", got, strings.Join(want, "\n"))
	}
	if strings.ContainsAny(decodeOSC52(t, seq), "\x1b\x07") || strings.Contains(seq[len("\x1b]52;c;"):], "\x1b") {
		t.Fatal("payload carries control characters")
	}
	if want := "copied 3 lines"; !strings.HasPrefix(m.notice, want) {
		t.Fatalf("notice = %q, want %q...", m.notice, want)
	}
	if copyPane(m).cm.Selecting {
		t.Fatal("yank must end the selection")
	}

	// Without a selection the cursor line is copied.
	out.Reset()
	m, cmd = press(t, m, keyRune('y'))
	cmd()
	if got := decodeOSC52(t, out.String()); got != src.Text(copyPane(m).cm.Cursor) {
		t.Fatalf("line yank = %q", got)
	}
	if !strings.HasPrefix(m.notice, "copied 1 line ") {
		t.Fatalf("notice = %q", m.notice)
	}
}

func TestCopyModeYankPayloadIsSanitized(t *testing.T) {
	// A line with SGR and an OSC title: the clipboard gets its plain text.
	m := feedRaw(t, copyFixture(t), "\x1b[31mred\x1b[0m \x1b]0;title\x07end\r\n")
	m = enterCopyKeys(t, m)
	var out bytes.Buffer
	m.clipOut = &out
	m = typeKeys(t, m, "/red end")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, cmd := press(t, m, keyRune('y'))
	cmd()
	if got := decodeOSC52(t, out.String()); got != "red end" {
		t.Fatalf("clipboard = %q, want the plain text %q", got, "red end")
	}
}

func TestCopyModeNewOutputKeepsView(t *testing.T) {
	m := enterCopyKeys(t, copyFixture(t))
	src := srcOf(m)
	m, _ = update(t, m, tea.MouseMsg{X: 5, Y: 5, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp})
	m, _ = update(t, m, tea.MouseMsg{X: 5, Y: 5, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp})
	m, _ = update(t, m, tea.MouseMsg{X: 5, Y: 5, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp})
	cm := copyPane(m).cm
	if cm == nil || cm.Offset(src) == 0 {
		t.Fatal("wheel did not scroll copy mode")
	}
	topText, offset := src.Text(cm.Top), cm.Offset(src)

	m = feedLines(t, m, 300, 305)
	cm = copyPane(m).cm
	if got := src.Text(cm.Top); got != topText {
		t.Fatalf("view moved on output: top text %q, was %q", got, topText)
	}
	if cm.Offset(src) != offset+5 {
		t.Fatalf("offset = %d, want %d", cm.Offset(src), offset+5)
	}
	if !strings.Contains(statusText(m), "new output") || !strings.Contains(statusText(m), fmt.Sprintf("[copy +%d]", offset+5)) {
		t.Fatalf("status = %q", statusText(m))
	}
}

func TestWheelEntersCopyModeOnlyWithoutMouseReporting(t *testing.T) {
	wheel := tea.MouseMsg{X: 5, Y: 5, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp}

	m, _ := update(t, copyFixture(t), wheel)
	if copyPane(m).cm == nil {
		t.Fatal("wheel over an agent pane must enter copy mode")
	}
	if copyPane(m).cm.Top >= srcOf(m).Live() {
		t.Fatal("the wheel must scroll the view")
	}

	m, _ = update(t, feedRaw(t, copyFixture(t), "\x1b[?1000h"), wheel)
	if copyPane(m).cm != nil {
		t.Fatal("the child asked for mouse reports: the wheel belongs to it")
	}

	m, _ = update(t, feedRaw(t, copyFixture(t), "\x1b[?1049h"), wheel)
	if copyPane(m).cm != nil {
		t.Fatal("alternate screen: no wheel entry")
	}
}

func TestCopyModeFramesAreExactSize(t *testing.T) {
	m := sized(copyFixture(t), 80, 24)
	m = enterCopyKeys(t, m)
	m = typeKeys(t, m, "/line 2")
	for _, sz := range [][2]int{{80, 24}, {20, 5}} {
		m = sized(m, sz[0], sz[1])
		lines := strings.Split(m.View(), "\n")
		if len(lines) != sz[1] {
			t.Fatalf("%dx%d: %d lines", sz[0], sz[1], len(lines))
		}
		for i, l := range lines {
			if w := ansi.StringWidth(l); w != sz[0] {
				t.Fatalf("%dx%d: line %d is %d wide: %q", sz[0], sz[1], i, w, l)
			}
		}
	}
}

func TestCopyModeBodyCacheFollowsCopyState(t *testing.T) {
	m := enterCopyKeys(t, copyFixture(t))
	before := sessionPaneBody(m, 30, 6)
	if again := sessionPaneBody(m, 30, 6); !sameBody(before, again) {
		t.Fatal("unchanged copy view must come from the cache")
	}
	m, _ = press(t, m, keyRune('k'))
	m, _ = press(t, m, keyRune('k'))
	moved := sessionPaneBody(m, 30, 6)
	if sameBody(before, moved) {
		t.Fatal("moving the cursor must re-render the copy view")
	}
	m, _ = press(t, m, keyRune('v'))
	if sameBody(moved, sessionPaneBody(m, 30, 6)) {
		t.Fatal("a selection must re-render the copy view")
	}
}

func TestCopyModeSearchHighlightsMatches(t *testing.T) {
	m := enterCopyKeys(t, copyFixture(t))
	m = typeKeys(t, m, "/")
	m = typeKeys(t, m, "line 29")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	body := strings.Join(sessionPaneBody(m, 30, 6), "\n")
	if !strings.Contains(body, "\x1b[7m") {
		t.Fatalf("no reversed match in the view: %q", body)
	}
}

func TestScrollbackFromTOML(t *testing.T) {
	cases := []struct {
		src  string
		want int
		err  bool
	}{
		{"", 5000, false},
		{"scrollback = 0\n", 0, false},
		{"scrollback = 300\n", 300, false},
		{"scrollback = 999999999\n", 100000, false},
		{"scrollback = -1\n", 5000, true},
		{"scrollback = \"many\"\n", 5000, true},
		{"scrollback = true\n", 5000, true},
	}
	for _, c := range cases {
		got, err := ScrollbackFromTOML(c.src)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("ScrollbackFromTOML(%q) = %d, %v; want %d, err=%v", c.src, got, err, c.want, c.err)
		}
	}
}

// A pane that exits while in copy mode leaves copy mode: its hints must not
// stay on screen with no keys that can act on them.
func TestCopyModeEndsWhenPaneExits(t *testing.T) {
	m := copyFixture(t)
	m = enterCopyKeys(t, m)
	p := copyPane(m)
	m, _ = update(t, m, exitMsg{pane: p.id, sess: p.sess, code: 0})
	if copyPane(m).cm != nil {
		t.Fatal("copy mode survived the pane exit")
	}
	if strings.Contains(m.View(), "copy mode") {
		t.Fatalf("copy-mode hints still on an exited pane:\n%s", m.View())
	}
}

// TestCopyModeYankIsCappedAtClipboardCap: a selection bigger than the cap is
// cut at the cap (at a line boundary) and the notice says so.
func TestCopyModeYankIsCappedAtClipboardCap(t *testing.T) {
	long := strings.Repeat("x", 200)
	var b strings.Builder
	for i := 0; i < 400; i++ { // about 80 KB of text
		fmt.Fprintf(&b, "%03d %s\r\n", i, long)
	}
	m := feedRaw(t, copyFixture(t), b.String())
	m = enterCopyKeys(t, m)
	var out bytes.Buffer
	m.clipOut = &out
	m, _ = press(t, m, keyRune('g'))
	m, _ = press(t, m, keyRune('v'))
	m, _ = press(t, m, keyRune('G'))
	m, cmd := press(t, m, keyRune('y'))
	if cmd == nil {
		t.Fatalf("y returned no clipboard command: notice %q", m.notice)
	}
	cmd()
	got := decodeOSC52(t, out.String())
	if len(got) > clipboardCap {
		t.Fatalf("yanked %d bytes, cap is %d", len(got), clipboardCap)
	}
	if len(got) < clipboardCap-300 {
		t.Fatalf("yank was cut far short of the cap: %d bytes", len(got))
	}
	if !strings.HasPrefix(got, "line 0\n") || strings.HasSuffix(got, "\n") {
		t.Fatalf("payload does not start at the oldest line or ends in a break: %q...", got[:20])
	}
	if !strings.HasPrefix(m.notice, "copied the first 64 KiB") {
		t.Fatalf("notice = %q, want it to say the copy was cut", m.notice)
	}
}

// runesKey is one key message that carries several runes, as a terminal sends
// keys that arrive together.
func runesKey(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func TestCopyModeMultiRuneChunkMovesTwice(t *testing.T) {
	m := enterCopyKeys(t, copyFixture(t))
	before := copyPane(m).cm.Cursor
	m, _ = press(t, m, runesKey("kk"))
	if got := copyPane(m).cm.Cursor; got != before-2 {
		t.Fatalf("kk: cursor %d, want %d", got, before-2)
	}
}

func TestCopyModeMultiRuneChunkOpensSearchAndTypes(t *testing.T) {
	m := enterCopyKeys(t, copyFixture(t))
	m, _ = press(t, m, runesKey("/abc"))
	if s := copyPane(m).cm; !s.Searching || string(s.Input) != "abc" {
		t.Fatalf("/abc: searching %v input %q, want searching with abc", s.Searching, string(s.Input))
	}
}

func TestCopyModeChunkStopsWhenCopyModeEnds(t *testing.T) {
	m := enterCopyKeys(t, copyFixture(t))
	m, _ = press(t, m, runesKey("qk"))
	if copyPane(m).cm != nil {
		t.Fatal("q in a chunk must leave copy mode")
	}
}
