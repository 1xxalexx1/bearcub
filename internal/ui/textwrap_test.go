//go:build unix

package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func TestWrapTextLineKeepsDiffPrefixOnContinuation(t *testing.T) {
	th := DefaultTheme()
	long := "+    mcp_servers = [\"alpha\", \"beta\", \"gamma\", \"delta\", \"epsilon\", \"zeta\"]"
	rows := wrapTextLine(th, long, 24)
	if len(rows) < 3 {
		t.Fatalf("expected the line to wrap, got %d rows", len(rows))
	}
	for i, r := range rows {
		plain := ansi.Strip(r)
		if w := lipgloss.Width(plain); w > 24 {
			t.Errorf("row %d is %d cells wide, want at most 24: %q", i, w, plain)
		}
		if !strings.HasPrefix(plain, "+") {
			t.Errorf("row %d lost the + prefix: %q", i, plain)
		}
	}
	// Nothing is cut: the words come back in order.
	joined := strings.Join(stripAll(rows), " ")
	for _, word := range []string{"mcp_servers", "alpha", "epsilon", "zeta\"]"} {
		if !strings.Contains(joined, word) {
			t.Errorf("wrapped text lost %q: %q", word, joined)
		}
	}
}

func TestWrapTextLineMinusPrefix(t *testing.T) {
	th := DefaultTheme()
	rows := wrapTextLine(th, "-    removed the entire tool configuration section of the file", 20)
	for i, r := range rows {
		if plain := ansi.Strip(r); !strings.HasPrefix(plain, "-") {
			t.Errorf("row %d lost the - prefix: %q", i, plain)
		}
	}
}

func TestWrapTextLineShortAndHeaderLinesUnchanged(t *testing.T) {
	th := DefaultTheme()
	if rows := wrapTextLine(th, "[codex] short", 40); len(rows) != 1 {
		t.Fatalf("short line wrapped: %v", rows)
	}
	if rows := wrapTextLine(th, "+++ "+strings.Repeat("x", 80), 20); len(rows) < 4 {
		t.Fatalf("a +++ header is text too and must wrap: %d rows", len(rows))
	} else if !strings.HasPrefix(ansi.Strip(rows[1]), "x") {
		t.Errorf("a +++ header must not get a + prefix on continuation rows: %q", ansi.Strip(rows[1]))
	}
}

func TestTextLinesWrapsInsteadOfCutting(t *testing.T) {
	th := DefaultTheme()
	text := []string{strings.Repeat("word ", 30), "tail"}
	rows := textRows(th, text, 20)
	if len(rows) < 8 {
		t.Fatalf("expected wrapped rows, got %d", len(rows))
	}
	if !strings.Contains(strings.Join(stripAll(rows), "\n"), "tail") {
		t.Fatal("the last line was cut off")
	}
}

func stripAll(rows []string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = strings.TrimSpace(ansi.Strip(r))
	}
	return out
}
