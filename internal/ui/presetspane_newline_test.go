//go:build unix

package ui

import (
	"testing"

	"github.com/1xxalexx1/bearcub/internal/secrets"
	tea "github.com/charmbracelet/bubbletea"
)

// A pasted key with one trailing line end (copied from a terminal) is accepted
// with that line end removed. Internal line breaks are still refused.
func TestPresetsPasteTrailingNewline(t *testing.T) {
	for _, tail := range []string{"\n", "\r\n"} {
		store := secrets.NewMemory()
		m := openPresetsPane(t, pickerFixture(t, store))
		m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
		m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(canaryKey + tail), Paste: true})
		s := presetsPaneOf(t, m)
		if got := string(s.input); got != canaryKey {
			t.Fatalf("paste with %q tail: input has %d runes, want the key only (%d)", tail, len(got), len(canaryKey))
		}
		if s.notice == "key not changed: paste contained a line break or control characters" {
			t.Fatalf("trailing %q refused", tail)
		}
		m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEsc})
		noLeak(t, "frame after trailing-newline paste", m.View())
	}

	refused := []string{
		canaryKey + "\n\n",
		canaryKey + "\r\n\n",
		"a\n" + canaryKey,
		canaryKey + "\n\t",
	}
	for _, in := range refused {
		store := secrets.NewMemory()
		m := openPresetsPane(t, pickerFixture(t, store))
		m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
		m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(in), Paste: true})
		s := presetsPaneOf(t, m)
		if len(s.input) != 0 {
			t.Fatalf("unsafe paste %q kept %d runes", in, len(s.input))
		}
		if s.notice != "key not changed: paste contained a line break or control characters" {
			t.Errorf("notice = %q", s.notice)
		}
		noLeak(t, "frame after refused paste", m.View())
		m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	}
}
