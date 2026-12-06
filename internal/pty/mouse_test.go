//go:build unix

package pty

import "testing"

func TestMouseModeOffEncodesNothing(t *testing.T) {
	e := NewEmulator(10, 5)
	if e.MouseMode() {
		t.Fatal("a fresh emulator must not report mouse mode")
	}
	if b := e.EncodeMouse(MouseEvent{Action: MousePress, Button: MouseLeft, X: 1, Y: 1}); b != nil {
		t.Fatalf("click without mouse mode encoded as %q", b)
	}
}

func TestMouseSGRModeEncodesPressReleaseWheel(t *testing.T) {
	e := NewEmulator(10, 5)
	e.Write([]byte("\x1b[?1000h\x1b[?1006h"))
	if !e.MouseMode() {
		t.Fatal("DECSET 1000 must turn mouse mode on")
	}
	cases := []struct {
		name string
		ev   MouseEvent
		want string
	}{
		{"left press", MouseEvent{Action: MousePress, Button: MouseLeft, X: 4, Y: 2}, "\x1b[<0;5;3M"},
		{"left release", MouseEvent{Action: MouseRelease, Button: MouseLeft, X: 4, Y: 2}, "\x1b[<0;5;3m"},
		{"wheel up", MouseEvent{Action: MousePress, Button: MouseWheelUp, X: 0, Y: 0}, "\x1b[<64;1;1M"},
		{"wheel down", MouseEvent{Action: MousePress, Button: MouseWheelDown, X: 0, Y: 0}, "\x1b[<65;1;1M"},
	}
	for _, c := range cases {
		if got := string(e.EncodeMouse(c.ev)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestMouseX10ModeWhenSGRNotSet(t *testing.T) {
	e := NewEmulator(10, 5)
	e.Write([]byte("\x1b[?1000h"))
	// X10: ESC [ M, then button, x, y each +32 (1-based coordinates).
	want := "\x1b[M" + string([]byte{32, 32 + 4, 32 + 2})
	if got := string(e.EncodeMouse(MouseEvent{Action: MousePress, Button: MouseLeft, X: 3, Y: 1})); got != want {
		t.Fatalf("X10 click = %q, want %q", got, want)
	}
}

func TestMouseMotionNeedsCellMotionMode(t *testing.T) {
	e := NewEmulator(10, 5)
	e.Write([]byte("\x1b[?1000h\x1b[?1006h"))
	if b := e.EncodeMouse(MouseEvent{Action: MouseMotion, Button: MouseLeft, X: 1, Y: 1}); b != nil {
		t.Fatalf("drag with only 1000 encoded as %q", b)
	}
	e.Write([]byte("\x1b[?1002h"))
	if got := string(e.EncodeMouse(MouseEvent{Action: MouseMotion, Button: MouseLeft, X: 4, Y: 2})); got != "\x1b[<32;5;3M" {
		t.Fatalf("drag with 1002 = %q, want SGR motion with left held", got)
	}
}
