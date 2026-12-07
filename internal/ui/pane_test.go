//go:build unix

package ui

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/pty"
)

// twoCats returns a model with two panes, each running a cat session. Pane 1
// is the first pane, pane 2 is focused.
func twoCats(t *testing.T) Model {
	t.Helper()
	m := detectModel(catAgents)
	m = launch(t, m)
	m = prefixed(t, m, '|')
	m = launch(t, m)
	if len(m.cur().panes) != 2 || m.cur().focus != 2 {
		t.Fatalf("setup: want 2 panes with pane 2 focused, got %d / %d", len(m.cur().panes), m.cur().focus)
	}
	return m
}

func TestOutputForPane2DoesNotTouchPane1(t *testing.T) {
	m := twoCats(t)
	next, cmd := m.Update(outputMsg{pane: 2, sess: m.cur().panes[1].sess, data: []byte("second pane")})
	m = next.(Model)

	if !strings.Contains(m.cur().panes[1].session.Emulator().Render(), "second pane") {
		t.Fatal("output for pane 2 did not reach pane 2's emulator")
	}
	if strings.Contains(m.cur().panes[0].session.Emulator().Render(), "second pane") {
		t.Fatal("output for pane 2 leaked into pane 1")
	}
	if cmd == nil {
		t.Fatal("output must re-arm the read of that session")
	}
}

func TestOutputWithStaleLaunchIsIgnored(t *testing.T) {
	m := twoCats(t)
	next, cmd := m.Update(outputMsg{pane: 2, sess: m.cur().panes[1].sess + 5, data: []byte("ghost")})
	m = next.(Model)
	if strings.Contains(m.cur().panes[1].session.Emulator().Render(), "ghost") || cmd != nil {
		t.Fatal("output from another launch must be dropped and not re-armed")
	}
}

func TestOutputForUnknownPaneIsIgnored(t *testing.T) {
	m := twoCats(t)
	next, cmd := m.Update(outputMsg{pane: 9, sess: 1, data: []byte("nowhere")})
	if cmd != nil {
		t.Fatal("output for an unknown pane must not re-arm anything")
	}
	_ = next
}

func TestExitForPane2DoesNotTouchPane1(t *testing.T) {
	m := twoCats(t)
	next, _ := m.Update(exitMsg{pane: 2, sess: m.cur().panes[1].sess, code: 4})
	m = next.(Model)
	if m.cur().panes[0].exited {
		t.Fatal("exit of pane 2 marked pane 1 as exited")
	}
	if !m.cur().panes[1].exited || m.cur().panes[1].code != 4 {
		t.Fatalf("exit of pane 2 not recorded: %+v", m.cur().panes[1])
	}
}

func TestReadCmdCarriesPaneAndLaunchIDs(t *testing.T) {
	cat, err := pty.StartCmd(exec.Command("/bin/cat"), 80, 24)
	if err != nil {
		t.Skipf("cannot start cat: %v", err)
	}
	t.Cleanup(func() { cat.Stop(time.Second) })
	cat.Input([]byte("ping\n"))

	msg := nextEventCmd(2, 5, cat)()
	out, ok := msg.(outputMsg)
	if !ok {
		t.Fatalf("read command returned %T, want outputMsg", msg)
	}
	if out.pane != 2 || out.sess != 5 {
		t.Fatalf("message routed to pane %d launch %d, want 2 and 5", out.pane, out.sess)
	}
}

func TestKeysGoOnlyToFocusedPane(t *testing.T) {
	m := twoCats(t) // pane 2 focused
	s1, s2 := m.cur().panes[0].session, m.cur().panes[1].session

	m, _ = press(t, m, keyRune('z'))

	if !waitForOutput(s2, "z") {
		t.Fatal("focused pane did not receive the key")
	}
	seen := make(chan bool, 1)
	go func() {
		_, ok := s1.Next()
		seen <- ok
	}()
	select {
	case ok := <-seen:
		if ok {
			t.Fatal("unfocused pane received a key")
		}
	case <-time.After(300 * time.Millisecond):
	}
}

func TestPasteGoesToFocusedSession(t *testing.T) {
	m := twoCats(t)
	s2 := m.cur().panes[1].session
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("pasted"), Paste: true})
	if !waitForOutput(s2, "pasted") {
		t.Fatal("paste did not reach the focused session")
	}
}

func TestPickerPaneIgnoresSessionKeys(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, '|') // pane 2 is a picker and focused
	m, cmd := press(t, m, keyRune('z'))
	if cmd != nil || m.cur().panes[1].kind != kindPicker {
		t.Fatal("typing into a picker must not start or change anything")
	}
}
