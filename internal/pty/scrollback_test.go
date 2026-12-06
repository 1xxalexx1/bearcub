//go:build unix

package pty

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// history returns the plain text of every history line, oldest first.
func history(e Emulator) []string {
	var out []string
	for i := 0; i < e.ScrollbackLen(); i++ {
		_, plain := e.ScrollbackRow(i)
		out = append(out, plain)
	}
	return out
}

// printLines writes "line from" .. "line to-1", each followed by CRLF.
func printLines(t *testing.T, e Emulator, from, to int) {
	t.Helper()
	var b strings.Builder
	for i := from; i < to; i++ {
		fmt.Fprintf(&b, "line %d\r\n", i)
	}
	if _, err := e.Write([]byte(b.String())); err != nil {
		t.Fatal(err)
	}
}

func TestScrollbackCapturesInOrder(t *testing.T) {
	e := NewEmulator(20, 3)
	defer e.Close()
	printLines(t, e, 0, 10)

	h := history(e)
	if len(h) == 0 {
		t.Fatal("no history captured")
	}
	for i, l := range h {
		if want := fmt.Sprintf("line %d", i); l != want {
			t.Fatalf("history[%d] = %q, want %q (full %q)", i, l, want, h)
		}
	}
	// The screen continues where the history stops.
	screen := strings.Split(ansi.Strip(e.Render()), "\n")
	if want := fmt.Sprintf("line %d", len(h)); strings.TrimRight(screen[0], " ") != want {
		t.Fatalf("screen row 0 = %q, want %q", screen[0], want)
	}
	if e.ScrollbackPushed() != len(h) {
		t.Fatalf("pushed = %d, history = %d", e.ScrollbackPushed(), len(h))
	}
}

func TestScrollbackCapDropsOldestAndKeepsNumbers(t *testing.T) {
	e := NewEmulator(20, 3)
	defer e.Close()
	e.SetScrollbackLimit(4)
	printLines(t, e, 0, 12)

	if e.ScrollbackLen() != 4 {
		t.Fatalf("len = %d, want the cap 4", e.ScrollbackLen())
	}
	// Lines are numbered as they were printed, so the kept ones are the
	// last four before the screen, and the pushed count is the absolute
	// number of the first live row.
	first := e.ScrollbackPushed() - e.ScrollbackLen()
	if first <= 0 {
		t.Fatalf("nothing was dropped: first kept = %d", first)
	}
	for i, l := range history(e) {
		if want := fmt.Sprintf("line %d", first+i); l != want {
			t.Fatalf("kept line %d = %q, want %q", i, l, want)
		}
	}
}

func TestScrollbackAlternateScreenKeepsNothing(t *testing.T) {
	e := NewEmulator(20, 3)
	defer e.Close()
	printLines(t, e, 0, 5)
	before := history(e)

	if _, err := e.Write([]byte("\x1b[?1049h")); err != nil {
		t.Fatal(err)
	}
	if !e.OnAltScreen() {
		t.Fatal("OnAltScreen is false after ?1049h")
	}
	printLines(t, e, 100, 115)
	if got := history(e); strings.Join(got, "|") != strings.Join(before, "|") {
		t.Fatalf("alternate screen output reached the history:\nbefore %q\nafter  %q", before, got)
	}
	pushed := e.ScrollbackPushed()

	if _, err := e.Write([]byte("\x1b[?1049l")); err != nil {
		t.Fatal(err)
	}
	if e.OnAltScreen() {
		t.Fatal("OnAltScreen is true after ?1049l")
	}
	if e.ScrollbackPushed() != pushed {
		t.Fatalf("pushed changed on leaving the alternate screen: %d -> %d", pushed, e.ScrollbackPushed())
	}
}

func TestScrollbackLimitZeroKeepsNoHistory(t *testing.T) {
	e := NewEmulator(20, 3)
	defer e.Close()
	e.SetScrollbackLimit(0)
	printLines(t, e, 0, 10)
	// Lines still count as pushed (8 of the 10 scrolled off a 3-row screen):
	// they were dropped, not never sent to the history.
	if e.ScrollbackLen() != 0 || e.ScrollbackPushed() != 8 {
		t.Fatalf("len=%d pushed=%d, want none kept and 8 pushed", e.ScrollbackLen(), e.ScrollbackPushed())
	}
	if styled, plain := e.ScrollbackRow(0); styled != "" || plain != "" {
		t.Fatalf("row 0 = %q, want empty", plain)
	}
}

func TestScrollbackRowHasStyleAndPlainText(t *testing.T) {
	e := NewEmulator(20, 2)
	defer e.Close()
	if _, err := e.Write([]byte("\x1b[31mred\x1b[0m plain\r\nnext\r\nlast\r\n")); err != nil {
		t.Fatal(err)
	}
	styled, plain := e.ScrollbackRow(0)
	if plain != "red plain" {
		t.Fatalf("plain = %q", plain)
	}
	if !strings.Contains(styled, "\x1b[") || strings.TrimRight(ansi.Strip(styled), " ") != plain {
		t.Fatalf("styled = %q, want SGR whose text is the plain line", styled)
	}
}

func TestScrollbackRowOutOfRange(t *testing.T) {
	e := NewEmulator(20, 2)
	defer e.Close()
	if s, p := e.ScrollbackRow(-1); s != "" || p != "" {
		t.Fatal("negative index returned text")
	}
	if s, p := e.ScrollbackRow(3); s != "" || p != "" {
		t.Fatal("index past the history returned text")
	}
}

// TestScrollbackTextIsPlainRow: ScrollbackText is the plain text of ScrollbackRow,
// for every kept line, and is "" out of range.
func TestScrollbackTextIsPlainRow(t *testing.T) {
	e := NewEmulator(20, 2)
	defer e.Close()
	if _, err := e.Write([]byte("\x1b[31mred\x1b[0m plain\r\n\x1b[1;32mgreen\x1b[0m\r\nlast\r\n")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < e.ScrollbackLen(); i++ {
		_, plain := e.ScrollbackRow(i)
		if got := e.ScrollbackText(i); got != plain {
			t.Fatalf("ScrollbackText(%d) = %q, ScrollbackRow plain = %q", i, got, plain)
		}
	}
	if e.ScrollbackText(-1) != "" || e.ScrollbackText(e.ScrollbackLen()) != "" {
		t.Fatal("ScrollbackText out of range returned text")
	}
}

// TestScrollbackTextRangeMatchesText: the range reader gives each line's text as
// ScrollbackText does, for a span of lines, with styles, wide characters and
// trailing blanks.
func TestScrollbackTextRangeMatchesText(t *testing.T) {
	e := NewEmulator(20, 2)
	defer e.Close()
	if _, err := e.Write([]byte("\x1b[31mred\x1b[0m plain\r\n日本 wide  \r\n\x1b[1mbold\x1b[0m\tTab\r\nlast\r\n")); err != nil {
		t.Fatal(err)
	}
	n := e.ScrollbackLen()
	if n < 3 {
		t.Fatalf("history = %d lines, want at least 3", n)
	}
	var got []string
	e.ScrollbackTextRange(0, n, func(i int, text string) {
		if i != len(got) {
			t.Fatalf("index %d out of order", i)
		}
		got = append(got, text)
	})
	if len(got) != n {
		t.Fatalf("got %d lines, want %d", len(got), n)
	}
	for i := range n {
		if want := e.ScrollbackText(i); got[i] != want {
			t.Fatalf("line %d: range %q, ScrollbackText %q", i, got[i], want)
		}
	}
}
