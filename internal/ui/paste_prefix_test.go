//go:build unix

package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// armedHint reports whether the status line shows the armed-prefix commands.
func armedHint(m Model) bool {
	return strings.Contains(keyHints(m), "{prefix} …")
}

// A paste while the prefix is armed disarms it: the paste goes to the pane as
// text, and the next typed key is a plain key, not a prefix command.
func TestPasteDisarmsPrefix(t *testing.T) {
	for _, name := range []string{"ctrl-a", "ctrl-b"} {
		t.Run(name, func(t *testing.T) {
			withPrefix(t, name)
			m := launch(t, detectModel(catAgents))
			cat := m.cur().panes[0].session
			m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlA})
			if name == "ctrl-b" {
				m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlB})
			}
			if !m.prefix {
				t.Fatal("prefix not armed")
			}
			if !armedHint(m) {
				t.Fatal("armed prefix hint not shown before the paste")
			}
			m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("pasted"), Paste: true})
			if m.prefix {
				t.Fatal("paste left the prefix armed")
			}
			if armedHint(m) {
				t.Fatal("status line still shows the armed prefix after a paste")
			}
			if !waitForOutput(cat, "pasted") {
				t.Fatal("paste did not reach the focused pane")
			}
			// "|" would split the pane and "x" would close it if the prefix were still armed.
			m, _ = press(t, m, keyRune('|'))
			m, _ = press(t, m, keyRune('x'))
			if n := len(m.cur().panes); n != 1 {
				t.Fatalf("typed key after paste ran a prefix command: %d panes", n)
			}
		})
	}
}
