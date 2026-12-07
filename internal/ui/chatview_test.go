//go:build unix

package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/chat"
)

func transcriptWith(t *testing.T, updates ...acp.Update) *chat.Transcript {
	t.Helper()
	tr := chat.New()
	for _, u := range updates {
		tr.Apply(acp.SessionUpdate{SessionID: "s", Update: u})
	}
	return tr
}

func plain(lines []string) string {
	return ansi.Strip(strings.Join(lines, "\n"))
}

func TestToolCallCollapsedThenExpandedShowsDiff(t *testing.T) {
	tr := transcriptWith(t,
		acp.Update{Kind: acp.UpdateToolCall, ToolCall: &acp.ToolCall{ID: "t1", Title: "Edit a.go", Status: "pending"}},
		acp.Update{Kind: acp.UpdateToolCallUpdate, ToolCall: &acp.ToolCall{ID: "t1", Status: "completed",
			Content: []acp.ToolContent{{Type: "diff", Path: "a.go", OldText: "x := 1\ny\n", NewText: "x := 2\ny\n"}}}},
	)
	collapsed := plain(renderTranscript(DefaultTheme(), nil, tr, 60, false))
	if !strings.Contains(collapsed, "▸ Edit a.go [completed]") {
		t.Fatalf("collapsed header missing:\n%s", collapsed)
	}
	// A collapsed call still shows its diff, as hunks capped at diffLineCap.
	if !strings.Contains(collapsed, "-x := 1") || !strings.Contains(collapsed, "+x := 2") {
		t.Fatalf("collapsed call lacks its diff:\n%s", collapsed)
	}
	expanded := plain(renderTranscript(DefaultTheme(), nil, tr, 60, true))
	for _, want := range []string{"▾ Edit a.go [completed]", "--- a.go", "-x := 1", "+x := 2"} {
		if !strings.Contains(expanded, want) {
			t.Fatalf("expanded view lacks %q:\n%s", want, expanded)
		}
	}
	// The unchanged line is not repeated.
	if strings.Contains(expanded, "-y") || strings.Contains(expanded, "+y") {
		t.Fatalf("unchanged line shown as a change:\n%s", expanded)
	}
}

func TestDiffIsCappedAt40Lines(t *testing.T) {
	var old, nw []string
	for i := 0; i < 100; i++ {
		old = append(old, fmt.Sprintf("old %d", i))
		nw = append(nw, fmt.Sprintf("new %d", i))
	}
	lines := diffBlock(DefaultTheme(), []chat.Diff{{Path: "big.txt", Old: strings.Join(old, "\n"), New: strings.Join(nw, "\n")}}, 80, false)
	if len(lines) != diffLineCap+1 {
		t.Fatalf("got %d lines, want %d (cap plus the 'more' line)", len(lines), diffLineCap+1)
	}
	if last := ansi.Strip(lines[len(lines)-1]); !strings.Contains(last, "more lines (palette: expand/collapse tool calls)") {
		t.Fatalf("last line = %q, want the more-lines note", last)
	}
	full := diffBlock(DefaultTheme(), []chat.Diff{{Path: "big.txt", Old: strings.Join(old, "\n"), New: strings.Join(nw, "\n")}}, 80, true)
	if len(full) <= diffLineCap+1 || strings.Contains(plain(full), "more lines") {
		t.Fatalf("expanded diff should be full, got %d lines", len(full))
	}
}

func TestNewFileDiffHasOnlyAdditions(t *testing.T) {
	lines := plain(diffBlock(DefaultTheme(), []chat.Diff{{Path: "n.txt", Old: "", New: "a\nb"}}, 40, false))
	if strings.Contains(lines, "\n-") || !strings.Contains(lines, "+a") || !strings.Contains(lines, "+b") {
		t.Fatalf("new file diff:\n%s", lines)
	}
}

func TestThoughtCollapsesToOneDimLine(t *testing.T) {
	tr := transcriptWith(t, acp.Update{Kind: acp.UpdateAgentThoughtChunk, Text: "first\nsecond\nthird"})
	got := renderTranscript(DefaultTheme(), nil, tr, 60, false)
	if len(got) != 1 || !strings.Contains(ansi.Strip(got[0]), "thinking · 3 lines") {
		t.Fatalf("collapsed thought = %q", got)
	}
	if exp := plain(renderTranscript(DefaultTheme(), nil, tr, 60, true)); !strings.Contains(exp, "second") {
		t.Fatalf("expanded thought lacks its text:\n%s", exp)
	}
}

func TestTranscriptWrapsToWidth(t *testing.T) {
	long := strings.Repeat("word ", 30)
	tr := transcriptWith(t, acp.Update{Kind: acp.UpdateAgentMessageChunk, Text: long})
	for _, l := range renderTranscript(DefaultTheme(), nil, tr, 20, false) {
		if w := ansi.StringWidth(l); w > 20 {
			t.Fatalf("line is %d cells, want at most 20: %q", w, ansi.Strip(l))
		}
	}
}

func TestAgentTextEscapesAreStripped(t *testing.T) {
	tr := transcriptWith(t, acp.Update{Kind: acp.UpdateAgentMessageChunk, Text: "ok\x1b]0;pwned\x07 done"})
	if out := plain(renderTranscript(DefaultTheme(), nil, tr, 60, false)); strings.Contains(out, "pwned") {
		t.Fatalf("OSC sequence was not stripped: %q", out)
	}
}
