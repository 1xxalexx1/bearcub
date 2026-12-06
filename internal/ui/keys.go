//go:build unix

package ui

import (
	tea "github.com/charmbracelet/bubbletea"
)

// keyBytes returns the byte sequence a terminal sends for key, so the child
// sees the same input it would from a real terminal. appCursor is the child's
// application cursor key mode (DECCKM): when set, arrows and Home/End use SS3
// (ESC O x) instead of CSI (ESC [ x). Alt is sent as an ESC prefix. Keys with
// no mapping return nil.
func keyBytes(k tea.KeyMsg, appCursor bool) []byte {
	cursor := func(final byte) []byte {
		if appCursor {
			return []byte{0x1b, 'O', final}
		}
		return []byte{0x1b, '[', final}
	}
	var b []byte
	switch k.Type {
	case tea.KeyRunes:
		b = []byte(string(k.Runes))
	case tea.KeySpace:
		b = []byte{' '}
	case tea.KeyEnter:
		b = []byte{'\r'}
	case tea.KeyBackspace:
		b = []byte{0x7f}
	case tea.KeyTab:
		b = []byte{'\t'}
	case tea.KeyShiftTab:
		b = []byte("\x1b[Z")
	case tea.KeyEsc:
		b = []byte{0x1b}
	case tea.KeyUp:
		b = cursor('A')
	case tea.KeyDown:
		b = cursor('B')
	case tea.KeyRight:
		b = cursor('C')
	case tea.KeyLeft:
		b = cursor('D')
	case tea.KeyHome:
		b = cursor('H')
	case tea.KeyEnd:
		b = cursor('F')
	case tea.KeyInsert:
		b = []byte("\x1b[2~")
	case tea.KeyDelete:
		b = []byte("\x1b[3~")
	case tea.KeyPgUp:
		b = []byte("\x1b[5~")
	case tea.KeyPgDown:
		b = []byte("\x1b[6~")
	case tea.KeyF1:
		b = []byte("\x1bOP")
	case tea.KeyF2:
		b = []byte("\x1bOQ")
	case tea.KeyF3:
		b = []byte("\x1bOR")
	case tea.KeyF4:
		b = []byte("\x1bOS")
	case tea.KeyF5:
		b = []byte("\x1b[15~")
	case tea.KeyF6:
		b = []byte("\x1b[17~")
	case tea.KeyF7:
		b = []byte("\x1b[18~")
	case tea.KeyF8:
		b = []byte("\x1b[19~")
	case tea.KeyF9:
		b = []byte("\x1b[20~")
	case tea.KeyF10:
		b = []byte("\x1b[21~")
	case tea.KeyF11:
		b = []byte("\x1b[23~")
	case tea.KeyF12:
		b = []byte("\x1b[24~")
	default:
		// ctrl+letter and ctrl+[\]^_ are the control bytes 0x01..0x1f.
		if k.Type >= tea.KeyCtrlAt && k.Type <= tea.KeyCtrlUnderscore {
			b = []byte{byte(k.Type)}
		}
	}
	if b == nil {
		return nil
	}
	if k.Alt {
		b = append([]byte{0x1b}, b...)
	}
	return b
}
