//go:build unix

package ui

import (
	"bytes"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestKeyBytes(t *testing.T) {
	cases := []struct {
		name string
		key  tea.KeyMsg
		want []byte
	}{
		{"rune a", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")}, []byte("a")},
		{"rune utf8", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("é")}, []byte("é")},
		{"space", tea.KeyMsg{Type: tea.KeySpace}, []byte{' '}},
		{"enter", tea.KeyMsg{Type: tea.KeyEnter}, []byte{'\r'}},
		{"backspace", tea.KeyMsg{Type: tea.KeyBackspace}, []byte{0x7f}},
		{"tab", tea.KeyMsg{Type: tea.KeyTab}, []byte{'\t'}},
		{"shift tab", tea.KeyMsg{Type: tea.KeyShiftTab}, []byte("\x1b[Z")},
		{"esc", tea.KeyMsg{Type: tea.KeyEsc}, []byte{0x1b}},
		{"up", tea.KeyMsg{Type: tea.KeyUp}, []byte("\x1b[A")},
		{"down", tea.KeyMsg{Type: tea.KeyDown}, []byte("\x1b[B")},
		{"right", tea.KeyMsg{Type: tea.KeyRight}, []byte("\x1b[C")},
		{"left", tea.KeyMsg{Type: tea.KeyLeft}, []byte("\x1b[D")},
		{"home", tea.KeyMsg{Type: tea.KeyHome}, []byte("\x1b[H")},
		{"end", tea.KeyMsg{Type: tea.KeyEnd}, []byte("\x1b[F")},
		{"pgup", tea.KeyMsg{Type: tea.KeyPgUp}, []byte("\x1b[5~")},
		{"pgdown", tea.KeyMsg{Type: tea.KeyPgDown}, []byte("\x1b[6~")},
		{"delete", tea.KeyMsg{Type: tea.KeyDelete}, []byte("\x1b[3~")},
		{"ctrl+b", tea.KeyMsg{Type: tea.KeyCtrlB}, []byte{0x02}},
		{"ctrl+c", tea.KeyMsg{Type: tea.KeyCtrlC}, []byte{0x03}},
		{"ctrl+z", tea.KeyMsg{Type: tea.KeyCtrlZ}, []byte{0x1a}},
		{"alt+x", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x"), Alt: true}, []byte("\x1bx")},
		{"alt+left", tea.KeyMsg{Type: tea.KeyLeft, Alt: true}, []byte("\x1b\x1b[D")},
		{"f1", tea.KeyMsg{Type: tea.KeyF1}, []byte("\x1bOP")},
	}
	for _, c := range cases {
		got := keyBytes(c.key, false)
		if !bytes.Equal(got, c.want) {
			t.Errorf("%s: keyBytes = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestKeyBytesUnmapped(t *testing.T) {
	if got := keyBytes(tea.KeyMsg{Type: tea.KeyType(-1000)}, false); got != nil {
		t.Fatalf("unmapped key produced %q", got)
	}
}

func TestKeyBytesApplicationCursorMode(t *testing.T) {
	cases := []struct {
		name string
		key  tea.KeyMsg
		want []byte
	}{
		{"up", tea.KeyMsg{Type: tea.KeyUp}, []byte("\x1bOA")},
		{"down", tea.KeyMsg{Type: tea.KeyDown}, []byte("\x1bOB")},
		{"right", tea.KeyMsg{Type: tea.KeyRight}, []byte("\x1bOC")},
		{"left", tea.KeyMsg{Type: tea.KeyLeft}, []byte("\x1bOD")},
		{"home", tea.KeyMsg{Type: tea.KeyHome}, []byte("\x1bOH")},
		{"end", tea.KeyMsg{Type: tea.KeyEnd}, []byte("\x1bOF")},
		{"alt+up", tea.KeyMsg{Type: tea.KeyUp, Alt: true}, []byte("\x1b\x1bOA")},
		// Keys that do not depend on the mode keep their CSI form.
		{"pgup", tea.KeyMsg{Type: tea.KeyPgUp}, []byte("\x1b[5~")},
		{"shift tab", tea.KeyMsg{Type: tea.KeyShiftTab}, []byte("\x1b[Z")},
	}
	for _, c := range cases {
		if got := keyBytes(c.key, true); !bytes.Equal(got, c.want) {
			t.Errorf("%s (app mode): keyBytes = %q, want %q", c.name, got, c.want)
		}
	}
	if got := keyBytes(tea.KeyMsg{Type: tea.KeyUp}, false); !bytes.Equal(got, []byte("\x1b[A")) {
		t.Errorf("up (normal mode) = %q, want ESC [ A", got)
	}
}
