//go:build unix

package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// A shortcut that is the configured prefix is not offered as a key: help, the
// status line and the palette hint leave it out. Default-prefix text is
// unchanged.
func TestHintsLeaveOutShortcutTakenByPrefix(t *testing.T) {
	helpText := func(prefix string) string {
		withPrefix(t, prefix)
		return strings.Join(helpContent(detectModel(catAgents)), "\n")
	}
	if h := helpText("ctrl-a"); !strings.Contains(h, "Command palette (ctrl-a : or ctrl-p)") || !strings.Contains(h, "ctrl-p") {
		t.Fatalf("default help lost the ctrl-p palette hint")
	}
	h := helpText("ctrl-p")
	if strings.Contains(h, "or ctrl-p") || strings.Contains(h, "a PTY pane gets ctrl-p") {
		t.Fatal("help with prefix ctrl-p still offers ctrl-p as the palette key")
	}
	if !strings.Contains(h, "Command palette (ctrl-p :)") {
		t.Fatal("help with prefix ctrl-p lost the palette title")
	}
	h = helpText("ctrl-u")
	if strings.Contains(h, "half a page up") || !strings.Contains(h, "half a page down") {
		t.Fatal("copy-mode help with prefix ctrl-u still lists ctrl-u as a key")
	}
}

func TestStatusAndPaletteWithPrefixOCtrlO(t *testing.T) {
	withPrefix(t, "ctrl-o")
	m := launch(t, detectModel(catAgents))
	if got := chatStatusText(pane{chat: &chatState{}}, "ctrl-o"); strings.Contains(got, "ctrl-o expand") {
		t.Fatalf("chat footer offers ctrl-o while it is the prefix: %q", got)
	}
	if got := chatStatusText(pane{chat: &chatState{}}, "ctrl-a"); !strings.Contains(got, "ctrl-o expand") {
		t.Fatalf("default chat footer lost ctrl-o: %q", got)
	}
	for _, c := range allCommands(m) {
		if c.name == "expand/collapse tool calls" && c.hint != "" {
			t.Fatalf("palette shows hint %q for expand while ctrl-o is the prefix", c.hint)
		}
	}
}

// Copy mode: ctrl-u is the prefix, so the status line names the page keys
// that work.
func TestCopyModeHintWithPrefixCtrlU(t *testing.T) {
	withPrefix(t, "ctrl-u")
	m := launch(t, detectModel(catAgents))
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlU}) // the prefix here
	m, _ = press(t, m, keyRune('['))
	if !strings.Contains(statusText(m), "pgup/pgdn page") || strings.Contains(statusText(m), "ctrl-u/d") {
		t.Fatalf("copy status with prefix ctrl-u = %q", statusText(m))
	}
	withPrefix(t, "ctrl-a")
	m = launch(t, detectModel(catAgents))
	m = prefixed(t, m, '[')
	if !strings.Contains(statusText(m), "ctrl-u/d page") {
		t.Fatalf("default copy status lost ctrl-u/d: %q", statusText(m))
	}
}
