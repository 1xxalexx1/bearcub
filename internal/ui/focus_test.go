//go:build unix

package ui

import (
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/notify"
	"github.com/1xxalexx1/bearcub/internal/pty"
)

// blurred returns the rig with the terminal window blurred.
func blurred(t *testing.T, r rig) rig {
	t.Helper()
	r.m, _ = update(t, r.m, tea.BlurMsg{})
	return r
}

func TestBlurredVisiblePaneNotifies(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Desktop = true
	r := blurred(t, newRig(t, cfg))
	r.m = launch(t, r.m) // pane 1 is visible and focused in the active tab
	m, cmd := exitPane(t, r.m, 1, 0)
	if n := r.bells(cmd); n != 1 {
		t.Fatalf("bells = %d, want 1 while the terminal is blurred", n)
	}
	if len(*r.calls) != 1 {
		t.Fatalf("notify-send ran %d times, want 1", len(*r.calls))
	}
	if !m.tabs[0].panes[0].unseen {
		t.Fatal("visible pane done while blurred not flagged unseen")
	}
}

func TestFocusedVisiblePaneStillDoesNotNotify(t *testing.T) {
	r := newRig(t, notify.Defaults())
	r.m, _ = update(t, r.m, tea.FocusMsg{})
	r.m = launch(t, r.m)
	m, cmd := exitPane(t, r.m, 1, 0)
	if cmd != nil && r.bells(cmd) != 0 {
		t.Fatal("focused terminal, visible pane: bell rang")
	}
	if m.tabs[0].panes[0].unseen {
		t.Fatal("focused terminal, visible pane: flagged unseen")
	}
}

func TestFocusMsgMarksVisiblePaneSeen(t *testing.T) {
	r := blurred(t, newRig(t, notify.Defaults()))
	r.m = launch(t, r.m)
	m, _ := exitPane(t, r.m, 1, 0)
	if !m.tabs[0].panes[0].unseen || !tabUnseen(m.tabs[0]) {
		t.Fatal("setup: blurred done pane not flagged")
	}
	m, _ = update(t, m, tea.FocusMsg{})
	if m.tabs[0].panes[0].unseen || tabUnseen(m.tabs[0]) {
		t.Fatal("FocusMsg did not clear the visible pane's unseen flag")
	}
	if !m.termFocused {
		t.Fatal("FocusMsg did not set termFocused")
	}
}

func TestRefocusedVisiblePaneDoesNotNotifyAgain(t *testing.T) {
	r := blurred(t, newRig(t, notify.Defaults()))
	r.m, _ = update(t, r.m, tea.FocusMsg{})
	r.m = launch(t, r.m)
	m, cmd := exitPane(t, r.m, 1, 0)
	if cmd != nil && r.bells(cmd) != 0 {
		t.Fatal("after refocus, the visible pane rang the bell")
	}
	if m.tabs[0].panes[0].unseen {
		t.Fatal("after refocus, the visible pane was flagged")
	}
}

func TestBlurredNotificationStillRateLimited(t *testing.T) {
	r := blurred(t, newRig(t, notify.Defaults()))
	r.m = launch(t, r.m)
	m, cmd := exitPane(t, r.m, 1, 0)
	if n := r.bells(cmd); n != 1 {
		t.Fatalf("first bells = %d, want 1", n)
	}
	// Same pane, same instant: the quiet period refuses the second one.
	m, cmd = update(t, m, tea.BlurMsg{})
	m, cmd = exitPane(t, m, 1, 0)
	if cmd != nil && r.bells(cmd) != 0 {
		t.Fatal("second notification inside quiet_seconds was not refused")
	}
}

// focusChild starts a child that shows its input as cat -v does. It prints
// READY only after stty made the tty raw: input sent before that is echoed by
// the cooked tty as well, and would show up twice. The test waits for READY.
func focusChild(t *testing.T, m Model) Model {
	t.Helper()
	m.startPTY = func(path, dir string, args []string, env []string, cols, rows int) (*pty.Session, error) {
		return pty.StartCmd(exec.Command("sh", "-c", "stty raw -echo; echo READY; exec cat -v"), cols, rows)
	}
	m = launch(t, m)
	return readyPane(t, m, m.cur().panes[0].id)
}

// readyPane pumps pane id until its child printed READY.
func readyPane(t *testing.T, m Model, id int) Model {
	t.Helper()
	m, ok := pumpPaneUntil(t, m, id, "READY", 3*time.Second)
	if !ok {
		t.Fatalf("pane %d child never printed READY; screen:\n%s", id, paneText(t, m, id))
	}
	return m
}

// pumpUntil applies the output of the first pane to m until its screen has
// want, or the timeout passes.
func pumpUntil(t *testing.T, m Model, want string, timeout time.Duration) (Model, bool) {
	t.Helper()
	return pumpPaneUntil(t, m, m.cur().panes[0].id, want, timeout)
}

func TestFocusReportForwardedToChildInMode1004(t *testing.T) {
	m := focusChild(t, detectModel(catAgents))
	m.cur().panes[0].session.Emulator().Write([]byte("\x1b[?1004h"))
	m, _ = update(t, m, tea.BlurMsg{})
	if _, ok := pumpUntil(t, m, "^[[O", 3*time.Second); !ok {
		t.Fatalf("child in mode 1004 did not get CSI O; screen:\n%s", m.cur().panes[0].session.Emulator().Text())
	}
}

func TestFocusReportNotForwardedWithoutMode1004(t *testing.T) {
	m := focusChild(t, detectModel(catAgents))
	m, _ = update(t, m, tea.BlurMsg{})
	if _, ok := pumpUntil(t, m, "^[[O", 300*time.Millisecond); ok {
		t.Fatal("child without mode 1004 got a focus report")
	}
}

// pumps holds one reader per session. A reader is the only caller of
// Session.Next and forwards every event in order, so a read that a test stops
// waiting for never swallows output.
var (
	pumpsMu sync.Mutex
	pumps   = map[*pty.Session]chan tea.Msg{}
)

// pumpOf returns the message channel of pane p's session, starting its reader.
func pumpOf(p pane) chan tea.Msg {
	pumpsMu.Lock()
	defer pumpsMu.Unlock()
	if ch, ok := pumps[p.session]; ok {
		return ch
	}
	ch := make(chan tea.Msg)
	pumps[p.session] = ch
	go func() {
		for {
			msg := nextEventCmd(p.id, p.sess, p.session)()
			if msg == nil {
				return
			}
			ch <- msg
		}
	}()
	return ch
}

// pumpPaneUntil applies the output of pane id to m until its screen has want,
// or the timeout passes. It reports whether want appeared.
func pumpPaneUntil(t *testing.T, m Model, id int, want string, timeout time.Duration) (Model, bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		tb, i := m.locate(id)
		if tb == nil {
			t.Fatalf("pane %d not found", id)
		}
		p := tb.panes[i]
		if strings.Contains(p.session.Emulator().Text(), want) {
			return m, true
		}
		if time.Now().After(deadline) {
			return m, false
		}
		select {
		case msg := <-pumpOf(p):
			m, _ = update(t, m, msg)
		case <-time.After(time.Until(deadline)):
		}
	}
}

// pumpPaneFor reads output of pane id into m for d, so a negative check sees
// everything the child wrote in that time.
func pumpPaneFor(t *testing.T, m Model, id int, d time.Duration) Model {
	t.Helper()
	m, _ = pumpPaneUntil(t, m, id, "\x00never", d)
	return m
}

// paneText returns the visible text of pane id.
func paneText(t *testing.T, m Model, id int) string {
	t.Helper()
	tb, i := m.locate(id)
	if tb == nil {
		t.Fatalf("pane %d not found", id)
	}
	return tb.panes[i].session.Emulator().Text()
}

// twoFocusChildren returns a model with two running cat -v children side by
// side: pane 1 on the left, pane 2 on the right and focused. With mode set,
// both children have turned on DECSET 1004.
func twoFocusChildren(t *testing.T, mode bool) Model {
	t.Helper()
	m := focusChild(t, detectModel(catAgents))
	m = prefixed(t, m, '|')
	m = launch(t, m)
	m = readyPane(t, m, m.cur().panes[1].id)
	if mode {
		for _, p := range m.cur().panes {
			p.session.Emulator().Write([]byte("\x1b[?1004h"))
		}
	}
	return m
}

func TestPaneSwitchReportsOldOutNewInWhenMode1004(t *testing.T) {
	m := twoFocusChildren(t, true)
	p1, p2 := m.cur().panes[0].id, m.cur().panes[1].id
	if m.cur().focus != p2 {
		t.Fatalf("setup: focus = %d, want %d", m.cur().focus, p2)
	}
	m = prefixed(t, m, 'h') // focus pane 1
	if m.cur().focus != p1 {
		t.Fatalf("ctrl-a h: focus = %d, want %d", m.cur().focus, p1)
	}
	m, ok := pumpPaneUntil(t, m, p2, "^[[O", 3*time.Second)
	if !ok {
		t.Fatalf("old pane did not get CSI O; screen:\n%s", paneText(t, m, p2))
	}
	m, ok = pumpPaneUntil(t, m, p1, "^[[I", 3*time.Second)
	if !ok {
		t.Fatalf("new pane did not get CSI I; screen:\n%s", paneText(t, m, p1))
	}
	if strings.Contains(paneText(t, m, p1), "^[[O") || strings.Contains(paneText(t, m, p2), "^[[I") {
		t.Fatal("a report went to the wrong pane")
	}
}

func TestPaneSwitchWithoutMode1004SendsNothing(t *testing.T) {
	m := twoFocusChildren(t, false)
	p1, p2 := m.cur().panes[0].id, m.cur().panes[1].id
	m = prefixed(t, m, 'h')
	if m.cur().focus != p1 {
		t.Fatalf("ctrl-a h: focus = %d, want %d", m.cur().focus, p1)
	}
	m = pumpPaneFor(t, m, p1, 300*time.Millisecond)
	m = pumpPaneFor(t, m, p2, 300*time.Millisecond)
	for _, id := range []int{p1, p2} {
		if s := paneText(t, m, id); strings.Contains(s, "^[[I") || strings.Contains(s, "^[[O") {
			t.Fatalf("pane %d without mode 1004 got a focus report; screen:\n%s", id, s)
		}
	}
}

func TestBlurredPaneSwitchSendsNothingUntilRefocus(t *testing.T) {
	m := twoFocusChildren(t, true)
	p1, p2 := m.cur().panes[0].id, m.cur().panes[1].id
	m, _ = update(t, m, tea.BlurMsg{})
	// The blur itself reports to the focused child (pane 2).
	m, ok := pumpPaneUntil(t, m, p2, "^[[O", 3*time.Second)
	if !ok {
		t.Fatalf("blur did not reach the focused child; screen:\n%s", paneText(t, m, p2))
	}
	before := strings.Count(paneText(t, m, p2), "^[[O")
	m = prefixed(t, m, 'h')
	m = pumpPaneFor(t, m, p1, 300*time.Millisecond)
	m = pumpPaneFor(t, m, p2, 300*time.Millisecond)
	if strings.Contains(paneText(t, m, p1), "^[[I") {
		t.Fatal("pane switch while blurred reported CSI I to the new pane")
	}
	if got := strings.Count(paneText(t, m, p2), "^[[O"); got != before {
		t.Fatalf("pane switch while blurred reported to the old pane (%d -> %d)", before, got)
	}
	// Refocus: only the now-focused pane gets CSI I.
	m, _ = update(t, m, tea.FocusMsg{})
	if _, ok := pumpPaneUntil(t, m, p1, "^[[I", 3*time.Second); !ok {
		t.Fatalf("refocus did not report to the focused pane; screen:\n%s", paneText(t, m, p1))
	}
	m = pumpPaneFor(t, m, p2, 300*time.Millisecond)
	if strings.Contains(paneText(t, m, p2), "^[[I") {
		t.Fatal("refocus reported CSI I to a pane that is not focused")
	}
}

func TestTabSwitchReportsToChildren(t *testing.T) {
	m := focusChild(t, detectModel(catAgents)) // tab 1, pane 1
	t1 := m.cur().panes[0].id
	m.cur().panes[0].session.Emulator().Write([]byte("\x1b[?1004h"))
	m = prefixed(t, m, 'c') // tab 2 with a picker
	m = launch(t, m)
	t2 := m.cur().panes[0].id
	m = readyPane(t, m, t2)
	m.cur().panes[0].session.Emulator().Write([]byte("\x1b[?1004h"))
	m = prefixed(t, m, 'p') // back to tab 1
	if m.cur().panes[0].id != t1 {
		t.Fatal("ctrl-a p did not return to tab 1")
	}
	m, ok := pumpPaneUntil(t, m, t2, "^[[O", 3*time.Second)
	if !ok {
		t.Fatalf("tab left behind did not get CSI O; screen:\n%s", paneText(t, m, t2))
	}
	if _, ok := pumpPaneUntil(t, m, t1, "^[[I", 3*time.Second); !ok {
		t.Fatalf("tab entered did not get CSI I; screen:\n%s", paneText(t, m, t1))
	}
}

func TestClosingFocusedPaneReportsNewFocusIn(t *testing.T) {
	m := twoFocusChildren(t, true)
	p1, p2 := m.cur().panes[0].id, m.cur().panes[1].id
	// Closing pane 2 moves focus to pane 1, which gets CSI I. Pane 2 is gone.
	m = prefixed(t, m, 'x')
	m, _ = press(t, m, keyRune('y')) // a running pane asks first
	if m.cur().focus != p1 {
		t.Fatalf("close: focus = %d, want %d", m.cur().focus, p1)
	}
	if _, ok := pumpPaneUntil(t, m, p1, "^[[I", 3*time.Second); !ok {
		t.Fatalf("pane left after close did not get CSI I; screen:\n%s", paneText(t, m, p1))
	}
	if m.cur().index(p2) >= 0 {
		t.Fatal("pane 2 still open")
	}
}
