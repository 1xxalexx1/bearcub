//go:build unix

package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/layout"
	"github.com/1xxalexx1/bearcub/internal/pty"
)

// recordScript is the shell of a fake PTY agent. It turns the tty raw, sets
// bracketed paste when bracketed, prints READY once it reads, and records its
// stdin into file.
func recordScript(file string, bracketed bool) string {
	s := "stty raw -echo; "
	if bracketed {
		s += `printf '\033[?2004h'; `
	}
	return s + "echo READY; cat > " + file
}

// agentLaunch starts script as the agent of a fresh model, the way launch
// does, and waits until it printed READY. Its output made it working, so its
// badge is set back to idle. It returns the model and the pane ID.
func agentLaunch(t *testing.T, script string) (Model, int) {
	t.Helper()
	m := sized(detectModel(catAgents), 120, 30)
	m.startPTY = func(path, dir string, args []string, env []string, cols, rows int) (*pty.Session, error) {
		return pty.StartCmd(exec.Command("sh", "-c", script), cols, rows)
	}
	m = launch(t, m)
	id := m.cur().panes[0].id
	m = readyPane(t, m, id)
	setBadge(m, id, badgeIdle)
	return m, id
}

// paneByID is the pane with ID id in the active tab.
func paneByID(m Model, id int) *pane {
	t := m.cur()
	return &t.panes[t.index(id)]
}

func setBadge(m Model, id int, b badge) { paneByID(m, id).state = b }

// agentRig is agentLaunch's tab with two idle chat panes (A, B) split off, as
// broadcastRig. pty is the PTY pane's ID.
type agentRig struct {
	m    Model
	pty  int
	a, b *fakeClaude
	ida  int
	idb  int
}

func newAgentRig(t *testing.T, script string) agentRig {
	t.Helper()
	m, id := agentLaunch(t, script)
	r := agentRig{pty: id, a: newFakeClaude(), b: newFakeClaude()}
	next, _ := m.split(layout.Vertical)
	m = asChat(next.(Model), r.a, "claude")
	r.ida = m.cur().focus
	next, _ = m.split(layout.Vertical)
	m = asChat(next.(Model), r.b, "vibe")
	r.idb = m.cur().focus
	r.m = m
	return r
}

// bcastRowOf is the checklist row of pane id.
func bcastRowOf(t *testing.T, m Model, id int) bcastRow {
	t.Helper()
	for _, r := range bcastRows(m) {
		if r.id == id {
			return r
		}
	}
	t.Fatalf("pane %d is not in the checklist", id)
	return bcastRow{}
}

// listMove moves the checklist cursor down n rows from the top, with the box's
// list focused, then leaves the list again.
func listMove(t *testing.T, m Model, n int) Model {
	t.Helper()
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyTab})
	for i := 0; i < n; i++ {
		m, _ = press(t, m, keyRune('j'))
	}
	return m
}

// checkRow checks or unchecks the checklist row n (0 is the top row).
func checkRow(t *testing.T, m Model, n int) Model {
	t.Helper()
	m = listMove(t, m, n)
	m, _ = press(t, m, keyRune(' '))
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyTab})
	return m
}

// waitFile returns the content of file once it is want, or after 3 seconds
// the content it has then.
func waitFile(path, want string) string {
	deadline := time.Now().Add(3 * time.Second)
	for {
		b, _ := os.ReadFile(path)
		if string(b) == want || time.Now().After(deadline) {
			return string(b)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// settledFile is the content of file after the child had time to read what
// was sent. It is for checks that nothing was sent.
func settledFile(path string) string {
	time.Sleep(300 * time.Millisecond)
	b, _ := os.ReadFile(path)
	return string(b)
}

func recordFile(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "stdin.bin")
}

func TestBroadcastPTYRowListedUncheckedWithState(t *testing.T) {
	r := newAgentRig(t, recordScript(recordFile(t), false))
	m := openBox(t, r.m)
	row := bcastRowOf(t, m, r.pty)
	if !row.agent || !row.idle || row.state != "idle" || row.label != "cat" {
		t.Fatalf("PTY row = %+v; want an idle agent row labelled cat", row)
	}
	if m.bcast.checked[r.pty] {
		t.Fatal("a PTY row starts unchecked")
	}
	if !m.bcast.checked[r.ida] || !m.bcast.checked[r.idb] {
		t.Fatal("idle chat panes start checked")
	}
}

func TestBroadcastPTYDisabledReasons(t *testing.T) {
	cases := []struct {
		name  string
		setup func(m Model, id int)
		state string
	}{
		{"working", func(m Model, id int) { setBadge(m, id, badgeWorking) }, "working"},
		{"waiting", func(m Model, id int) { setBadge(m, id, badgeWaiting) }, "waiting"},
		{"limited", func(m Model, id int) { paneByID(m, id).limit = &limitState{} }, "limited"},
		{"y/n question", func(m Model, id int) {
			paneByID(m, id).session.Emulator().Write([]byte("Proceed? [y/n] "))
		}, "asking a question"},
		{"numbered choice", func(m Model, id int) {
			paneByID(m, id).session.Emulator().Write([]byte("\r\n❯ 1. Yes\r\n  2. No"))
		}, "asking a question"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, id := agentLaunch(t, recordScript(recordFile(t), false))
			c.setup(m, id)
			m = openBox(t, m)
			row := bcastRowOf(t, m, id)
			if row.idle || row.state != c.state {
				t.Fatalf("row = %+v; want disabled with %q", row, c.state)
			}
			m = checkRow(t, m, 0)
			if m.bcast.checked[id] {
				t.Fatal("a disabled row can be checked")
			}
		})
	}
}

func TestBroadcastPTYMultiLineNeedsBracketedPaste(t *testing.T) {
	file := recordFile(t)
	m, id := agentLaunch(t, recordScript(file, false))
	m = openBox(t, m)
	m = checkRow(t, m, 0)
	if !m.bcast.checked[id] {
		t.Fatal("single-line text: the PTY row should check")
	}
	m = typeInto(t, m, "a")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	m = typeInto(t, m, "b")
	if row := bcastRowOf(t, m, id); row.idle || row.state != "multi-line needs bracketed paste" {
		t.Fatalf("row = %+v; want disabled for multi-line text", row)
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.bcast.ask != 0 {
		t.Fatal("no question when the only checked PTY row is refused")
	}
	if !m.bcast.open || m.notice != "broadcast: no idle pane is checked, skipped 1 (cat: multi-line needs bracketed paste)" {
		t.Fatalf("open=%v notice=%q", m.bcast.open, m.notice)
	}
	if got := settledFile(file); got != "" {
		t.Fatalf("refused text reached the child: %q", got)
	}
}

func TestBroadcastPTYBracketedPasteBytes(t *testing.T) {
	file := recordFile(t)
	m, _ := agentLaunch(t, recordScript(file, true))
	m = openBox(t, m)
	m = checkRow(t, m, 0)
	m = typeInto(t, m, "hello")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.bcast.ask != 1 || m.activeQuestion() != "send to 1 agent pane? y/n" {
		t.Fatalf("ask = %d question %q; want one y/n question", m.bcast.ask, m.activeQuestion())
	}
	if got := settledFile(file); got != "" {
		t.Fatalf("text was sent before the y/n answer: %q", got)
	}
	m, _ = press(t, m, keyRune('y'))
	want := "\x1b[200~hello\x1b[201~\r"
	if got := waitFile(file, want); got != want {
		t.Fatalf("child stdin = %q, want %q", got, want)
	}
	if m.bcast.open || m.notice != "sent to 1 pane" {
		t.Fatalf("open=%v notice=%q", m.bcast.open, m.notice)
	}
}

func TestBroadcastPTYPlainSingleLine(t *testing.T) {
	file := recordFile(t)
	m, _ := agentLaunch(t, recordScript(file, false))
	m = openBox(t, m)
	m = checkRow(t, m, 0)
	m = typeInto(t, m, "hello")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = press(t, m, keyRune('y'))
	if want := "hello\r"; waitFile(file, want) != want {
		t.Fatalf("child stdin = %q, want %q", waitFile(file, want), want)
	}
}

func TestBroadcastPTYStripsEscapesFromText(t *testing.T) {
	file := recordFile(t)
	m, _ := agentLaunch(t, recordScript(file, true))
	m = openBox(t, m)
	m = checkRow(t, m, 0)
	m.bcast.input.SetValue("a\x1b[201~b")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = press(t, m, keyRune('y'))
	want := "\x1b[200~a[201~b\x1b[201~\r"
	if got := waitFile(file, want); got != want {
		t.Fatalf("child stdin = %q, want %q", got, want)
	}
}

func TestBroadcastPTYSendTimeRecheckSkips(t *testing.T) {
	file := recordFile(t)
	r := newAgentRig(t, recordScript(file, true))
	m := openBox(t, r.m)
	m = checkRow(t, m, 0)
	m = typeInto(t, m, "hello")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.bcast.ask != 1 {
		t.Fatalf("ask = %d, want the question", m.bcast.ask)
	}
	// The agent starts a turn while the question is open.
	setBadge(m, r.pty, badgeWorking)
	m, cmd := press(t, m, keyRune('y'))
	execAll(cmd)
	if m.bcast.open || m.notice != "sent to 2 panes, skipped 1 (cat: working)" {
		t.Fatalf("open=%v notice=%q", m.bcast.open, m.notice)
	}
	if got := sentOf(r.a); len(got) != 1 || got[0] != "hello" {
		t.Fatalf("chat A got %q", got)
	}
	if got := settledFile(file); got != "" {
		t.Fatalf("the skipped PTY pane received %q", got)
	}
}

func TestBroadcastPTYQuestionCancelKeepsBoxOpen(t *testing.T) {
	file := recordFile(t)
	r := newAgentRig(t, recordScript(file, true))
	m := openBox(t, r.m)
	m = checkRow(t, m, 0)
	m = typeInto(t, m, "hello")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = press(t, m, keyRune('n'))
	if m.bcast.ask != 0 || !m.bcast.open || m.notice != "send cancelled" {
		t.Fatalf("ask=%d open=%v notice=%q", m.bcast.ask, m.bcast.open, m.notice)
	}
	if got := sentOf(r.a); len(got) != 0 {
		t.Fatalf("chat A got %q after a cancelled send", got)
	}
	if got := settledFile(file); got != "" {
		t.Fatalf("the PTY pane received %q after a cancelled send", got)
	}
	// Enter again asks again; the checks are kept.
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.bcast.ask != 1 {
		t.Fatalf("second enter did not ask (ask=%d)", m.bcast.ask)
	}
	m, cmd := press(t, m, keyRune('y'))
	execAll(cmd)
	if m.bcast.open || len(sentOf(r.a)) != 1 {
		t.Fatalf("open=%v chatA=%q", m.bcast.open, sentOf(r.a))
	}
}

func TestBroadcastNoQuestionWithoutPTYChecked(t *testing.T) {
	r := newAgentRig(t, recordScript(recordFile(t), true))
	m := openBox(t, r.m)
	m = typeInto(t, m, "hello")
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	execAll(cmd)
	if m.bcast.ask != 0 || m.bcast.open || m.notice != "sent to 2 panes" {
		t.Fatalf("ask=%d open=%v notice=%q", m.bcast.ask, m.bcast.open, m.notice)
	}
	if got := sentOf(r.b); len(got) != 1 || !strings.Contains(got[0], "hello") {
		t.Fatalf("chat B got %q", got)
	}
}
