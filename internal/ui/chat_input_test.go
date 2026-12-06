//go:build unix

package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The chat input is one row while it is empty and grows with its text.
func TestChatInputGrowsWithContent(t *testing.T) {
	d := fileChatModel(t, newFakeACP(t, false), nil)
	c := d.m.cur().panes[0].chat
	if got := c.input.Height(); got != 1 {
		t.Fatalf("empty input is %d rows, want 1", got)
	}
	d.typeText("a")
	d.press(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	d.typeText("b")
	d.press(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	d.typeText("c")
	d.press(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	d.typeText("d")
	c = d.m.cur().panes[0].chat
	if got := c.input.Height(); got != chatInputRows {
		t.Fatalf("four lines in the input: %d rows, want the maximum %d", got, chatInputRows)
	}
	for i := 0; i < 7; i++ { // a, newline, b, newline, c, newline, d
		d.press(tea.KeyMsg{Type: tea.KeyBackspace})
	}
	if got := d.m.cur().panes[0].chat.input.Height(); got != 1 {
		t.Fatalf("cleared input is %d rows, want 1", got)
	}
}

// On a narrow pane the empty input shows a placeholder that fits one row.
func TestChatPlaceholderFitsNarrowPane(t *testing.T) {
	c := newChatState(DefaultTheme())
	c.resize(26)
	view := ansi.Strip(c.input.View())
	if lines := strings.Split(view, "\n"); len(lines) != 1 || !strings.Contains(lines[0], "enter send") {
		t.Fatalf("placeholder at 26 cells: %q", view)
	}
	c.resize(60)
	if !strings.Contains(ansi.Strip(c.input.View()), "enter sends · alt+enter newline") {
		t.Fatalf("full placeholder not used at 60 cells: %q", ansi.Strip(c.input.View()))
	}
}
