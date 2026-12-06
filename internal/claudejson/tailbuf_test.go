//go:build unix

package claudejson

import (
	"strings"
	"testing"
)

// The tail starts at a line: a key cut in half at the head is dropped with its
// partial line, and the kept lines stay whole.
func TestTailBufferDropsCutLine(t *testing.T) {
	tb := &tailBuffer{max: 32}
	tb.Write([]byte("aaaa\nOPENAI=sk-proj-0123456789abcdefSECRET\nbbb\n"))
	got := tb.String()
	if strings.Contains(got, "sk-proj") || strings.Contains(got, "SECRET") {
		t.Fatalf("cut key kept in tail: %q", got)
	}
	if got != "…\nbbb\n" {
		t.Fatalf("tail = %q, want the marker and the last whole line", got)
	}
}

// A window with no newline keeps nothing but the "line too long" marker, and
// the next newline ends the long line.
func TestTailBufferLongLine(t *testing.T) {
	tb := &tailBuffer{max: 32}
	tb.Write([]byte(strings.Repeat("k", 100)))
	if got := tb.String(); got != "… (stderr line too long)" {
		t.Fatalf("tail = %q, want the marker only", got)
	}
	tb.Write([]byte("zz\nyy\n"))
	if got := tb.String(); got != "…\nyy\n" {
		t.Fatalf("after the long line ends, tail = %q", got)
	}
}

// Without an overflow the output is the bytes written, with no marker.
func TestTailBufferUnderLimitUnchanged(t *testing.T) {
	tb := &tailBuffer{max: 64}
	tb.Write([]byte("one\n"))
	tb.Write([]byte("two"))
	if got := tb.String(); got != "one\ntwo" {
		t.Fatalf("tail = %q", got)
	}
}

// A single write larger than the window is trimmed the same way.
func TestTailBufferOneBigWrite(t *testing.T) {
	tb := &tailBuffer{max: 16}
	tb.Write([]byte("junk-sk-proj-0123456789abcdef\nend\n"))
	if got := tb.String(); got != "…\nend\n" {
		t.Fatalf("tail = %q", got)
	}
}
