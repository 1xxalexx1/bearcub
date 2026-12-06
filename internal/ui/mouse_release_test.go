//go:build unix

package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// A press on an unfocused pane only focuses it. Its release (and any drag)
// must not be forwarded to the child that became focused: that child would
// see a release for a press it never got.
func TestReleaseOfFocusingPressIsNotForwarded(t *testing.T) {
	m := detectModel(catAgents)
	m.startPTY = rawCat(t)
	m = launch(t, m)
	m = prefixed(t, m, '|')
	m = launch(t, m)
	first := m.cur().panes[0].session
	first.Emulator().Write([]byte("\x1b[?1000h\x1b[?1006h"))

	x, y := paneCentre(m, 1)
	m = send(t, m, mouseClick(x, y)) // press: focuses pane 1
	m = send(t, m, tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionMotion, Button: tea.MouseButtonLeft})
	m = send(t, m, tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	if m.cur().focus != 1 {
		t.Fatalf("focus = %d, want 1", m.cur().focus)
	}
	if got := readUntil(t, first, "^[[<", 1*time.Second); strings.Contains(got, "^[[<") {
		t.Fatalf("drag or release of the focusing press reached the child: %q", got)
	}
	if m.cur().swallow {
		t.Fatal("the release must end the swallowed press")
	}

	// The next press on the now focused pane is forwarded, release included.
	m = send(t, m, mouseClick(x, y))
	m = send(t, m, tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	if got := readUntil(t, first, "^[[<0;", 3*time.Second); !strings.Contains(got, "^[[<0;") {
		t.Fatalf("press on the focused pane did not reach its child: %q", got)
	}
}

// A lost release must not swallow the next press: a new press starts afresh.
func TestLostReleaseDoesNotSwallowNextPress(t *testing.T) {
	m := detectModel(catAgents)
	m.startPTY = rawCat(t)
	m = launch(t, m)
	m = prefixed(t, m, '|')
	m = launch(t, m)
	first := m.cur().panes[0].session
	first.Emulator().Write([]byte("\x1b[?1000h\x1b[?1006h"))
	x, y := paneCentre(m, 1)
	m = send(t, m, mouseClick(x, y)) // focuses pane 1; its release never arrives
	m = send(t, m, mouseClick(x, y)) // a new press on the focused pane
	if got := readUntil(t, first, "^[[<0;", 3*time.Second); !strings.Contains(got, "^[[<0;") {
		t.Fatalf("press after a lost release was swallowed: %q", got)
	}
}
