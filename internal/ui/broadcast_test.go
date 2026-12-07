//go:build unix

package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/1xxalexx1/bearcub/internal/chat"
	"github.com/1xxalexx1/bearcub/internal/layout"
)

// execAll runs a command and every command inside a batch, synchronously.
// The tick commands in a batch sleep one chat tick each.
func execAll(c tea.Cmd) {
	if c == nil {
		return
	}
	msg := c()
	if b, ok := msg.(tea.BatchMsg); ok {
		for _, sub := range b {
			execAll(sub)
		}
	}
}

// asChat turns the focused pane of m into a chat pane backed by f.
func asChat(m Model, f *fakeClaude, name string) Model {
	t := m.cur()
	i := t.index(t.focus)
	p := &t.panes[i]
	p.kind = kindChat
	p.name = name
	c := newChatState(m.theme)
	c.client = f
	c.ready = true
	p.chat = c
	return m
}

// broadcastRig is a tab with a PTY pane (cat), and two chat panes A and B,
// each backed by its own fake process. Panes are A and B from left to right.
type broadcastRig struct {
	m    Model
	a, b *fakeClaude
	pty  int // pane ID of the PTY pane
	ida  int // pane IDs of the chat panes
	idb  int
}

func newBroadcastRig(t *testing.T) broadcastRig {
	t.Helper()
	m := sized(detectModel(catAgents), 120, 30)
	m = launch(t, m)
	r := broadcastRig{m: m, pty: m.cur().panes[0].id, a: newFakeClaude(), b: newFakeClaude()}

	next, _ := r.m.split(layout.Vertical)
	r.m = asChat(next.(Model), r.a, "claude")
	r.ida = r.m.cur().focus

	next, _ = r.m.split(layout.Vertical)
	r.m = asChat(next.(Model), r.b, "vibe")
	r.idb = r.m.cur().focus
	return r
}

func (r broadcastRig) pane(id int) *pane {
	t := r.m.cur()
	return &t.panes[t.index(id)]
}

func openBox(t *testing.T, m Model) Model {
	t.Helper()
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune('b'))
	if !m.bcast.open {
		t.Fatalf("ctrl-a b did not open the broadcast box; notice %q", m.notice)
	}
	return m
}

func typeInto(t *testing.T, m Model, s string) Model {
	t.Helper()
	for _, r := range s {
		m, _ = press(t, m, keyRune(r))
	}
	return m
}

func sentOf(f *fakeClaude) []string {
	sent, _, _ := f.state()
	return sent
}

func TestBroadcastChecksIdleChatPanesOnly(t *testing.T) {
	r := newBroadcastRig(t)
	m := openBox(t, r.m)
	rows := bcastRows(m)
	if len(rows) != 3 {
		t.Fatalf("checklist has %d rows, want the 2 chat panes and the running PTY pane", len(rows))
	}
	for _, row := range rows {
		if row.id == r.pty {
			if !row.agent || m.bcast.checked[row.id] {
				t.Errorf("PTY agent row agent=%v checked=%v; want listed and unchecked", row.agent, m.bcast.checked[row.id])
			}
			continue
		}
		if row.agent {
			t.Errorf("chat row %q is marked as an agent row", row.label)
		}
		if !m.bcast.checked[row.id] {
			t.Errorf("idle pane %q starts unchecked", row.label)
		}
	}
}

func TestBroadcastBusyPaneListedDisabledAndUnchecked(t *testing.T) {
	r := newBroadcastRig(t)
	r.pane(r.idb).chat.busy = true
	m := openBox(t, r.m)

	if m.bcast.checked[r.idb] {
		t.Fatal("a busy pane must start unchecked")
	}
	if !m.bcast.checked[r.ida] {
		t.Fatal("the idle pane must start checked")
	}
	v := m.View()
	if !strings.Contains(v, "working") || !strings.Contains(v, "[ ] vibe · working") {
		t.Fatalf("busy pane not shown as disabled:\n%s", v)
	}
	// Space on the busy row does nothing.
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyTab})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyDown})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	if m.bcast.checked[r.idb] {
		t.Fatal("space checked a busy pane")
	}
}

func TestBroadcastSendsToCheckedIdlePanesOnly(t *testing.T) {
	r := newBroadcastRig(t)
	r.pane(r.idb).chat.busy = true
	m := openBox(t, r.m)
	m = typeInto(t, m, "hello panes")
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	if m.bcast.open {
		t.Fatal("a sent broadcast should close the box")
	}
	if m.notice != "sent to 1 pane" {
		t.Fatalf("notice = %q", m.notice)
	}
	execAll(cmd)

	if got := sentOf(r.a); len(got) != 1 || got[0] != "hello panes" {
		t.Fatalf("idle pane got %q, want the broadcast once", got)
	}
	if got := sentOf(r.b); len(got) != 0 {
		t.Fatalf("busy pane got %q, want nothing", got)
	}
	if !r.pane(r.idb).chat.busy {
		t.Fatal("the busy pane's state changed")
	}
	items := r.pane(r.ida).chat.t.Items
	if len(items) != 1 {
		t.Fatalf("transcript has %d items, want the user message", len(items))
	}
	if u, ok := items[0].(*chat.UserMessage); !ok || u.Text != "hello panes" {
		t.Fatalf("transcript item = %#v, want the user message", items[0])
	}
	if !r.pane(r.ida).chat.busy {
		t.Fatal("startTurn should mark the pane busy")
	}
}

func TestBroadcastNeverTouchesPTYPane(t *testing.T) {
	r := newBroadcastRig(t)
	m := openBox(t, r.m)
	m = typeInto(t, m, "x")
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	execAll(cmd)
	pty := &m.cur().panes[m.cur().index(r.pty)]
	if pty.kind != kindSession || pty.chat != nil {
		t.Fatalf("PTY pane changed kind to %v", pty.kind)
	}
	if !pty.running() {
		t.Fatal("PTY child was stopped by a broadcast")
	}
}

func TestBroadcastSkipsPaneThatBecameBusy(t *testing.T) {
	r := newBroadcastRig(t)
	m := openBox(t, r.m)
	// Both were checked. B starts a turn of its own before the send.
	r.pane(r.idb).chat.busy = true
	m = typeInto(t, m, "go")
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	execAll(cmd)
	if m.notice != "sent to 1 pane, skipped 1 busy" {
		t.Fatalf("notice = %q", m.notice)
	}
	if len(sentOf(r.b)) != 0 {
		t.Fatal("pane that became busy was sent the broadcast")
	}
}

func TestBroadcastSendsToBothWhenBothIdle(t *testing.T) {
	r := newBroadcastRig(t)
	m := openBox(t, r.m)
	m = typeInto(t, m, "both")
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	execAll(cmd)
	if m.notice != "sent to 2 panes" {
		t.Fatalf("notice = %q", m.notice)
	}
	if len(sentOf(r.a)) != 1 || len(sentOf(r.b)) != 1 {
		t.Fatalf("sent a=%q b=%q", sentOf(r.a), sentOf(r.b))
	}
}

func TestBroadcastRefusesEmptyAndNoneChecked(t *testing.T) {
	r := newBroadcastRig(t)
	m := openBox(t, r.m)

	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || !m.bcast.open || m.notice != "broadcast: type a prompt first" {
		t.Fatalf("empty prompt: open=%v notice=%q", m.bcast.open, m.notice)
	}

	m = typeInto(t, m, "hi")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyTab})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyDown}) // past the PTY row, unchecked
	m, _ = press(t, m, keyRune(' '))                  // uncheck A
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyDown})
	m, _ = press(t, m, keyRune(' ')) // uncheck B
	m, cmd = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || !m.bcast.open || m.notice != "broadcast: no idle pane is checked" {
		t.Fatalf("none checked: open=%v notice=%q", m.bcast.open, m.notice)
	}
	if len(sentOf(r.a)) != 0 || len(sentOf(r.b)) != 0 {
		t.Fatal("a refused broadcast sent something")
	}
}

func TestBroadcastEscClosesWithoutSending(t *testing.T) {
	r := newBroadcastRig(t)
	m := openBox(t, r.m)
	m = typeInto(t, m, "never sent")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.bcast.open {
		t.Fatal("esc should close the box")
	}
	if len(sentOf(r.a)) != 0 {
		t.Fatal("esc sent the prompt")
	}
}

func TestBroadcastAllKeyTogglesIdlePanes(t *testing.T) {
	r := newBroadcastRig(t)
	m := openBox(t, r.m)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyTab})
	m, _ = press(t, m, keyRune('a'))
	if m.bcast.checked[r.ida] || m.bcast.checked[r.idb] {
		t.Fatal("a with all checked should uncheck every idle pane")
	}
	m, _ = press(t, m, keyRune('a'))
	if !m.bcast.checked[r.ida] || !m.bcast.checked[r.idb] {
		t.Fatal("a with none checked should check every idle pane")
	}
}

func TestBroadcastNeedsAnAgentPane(t *testing.T) {
	m := sized(detectModel(catAgents), 100, 30)
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune('b'))
	if m.bcast.open || m.notice != "no agent panes in this tab" {
		t.Fatalf("open=%v notice=%q", m.bcast.open, m.notice)
	}
	// The palette entry is not listed without a chat or running agent pane.
	m = typePalette(t, m, "broadcast")
	if hasItem(m, "broadcast prompt to agent panes…") {
		t.Fatal("broadcast listed in a tab with no agent pane")
	}
	m = sized(detectModel(catAgents), 100, 30)
	m = launch(t, m)
	m = typePalette(t, m, "broadcast")
	if !hasItem(m, "broadcast prompt to agent panes…") {
		t.Fatal("broadcast not listed in a tab with a running agent pane")
	}
}

func TestBroadcastFromPaletteAndAltEnterNewline(t *testing.T) {
	r := newBroadcastRig(t)
	m := typePalette(t, r.m, "broadcast")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.bcast.open {
		t.Fatal("palette broadcast entry did not open the box")
	}
	m = typeInto(t, m, "one")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	m = typeInto(t, m, "two")
	if got := m.bcast.input.Value(); got != "one\ntwo" {
		t.Fatalf("input = %q, want two lines", got)
	}
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	execAll(cmd)
	if got := sentOf(r.a); len(got) != 1 || got[0] != "one\ntwo" {
		t.Fatalf("sent %q", got)
	}
}

func TestBroadcastFrameExactSize(t *testing.T) {
	r := newBroadcastRig(t)
	for _, sz := range [][2]int{{120, 30}, {60, 14}, {20, 10}} {
		m := sized(r.m, sz[0], sz[1])
		m = openBox(t, m)
		lines := strings.Split(m.View(), "\n")
		if len(lines) != sz[1] {
			t.Fatalf("%dx%d: %d lines", sz[0], sz[1], len(lines))
		}
		for i, l := range lines {
			if got := lipgloss.Width(l); got != sz[0] {
				t.Fatalf("%dx%d line %d is %d cells", sz[0], sz[1], i, got)
			}
		}
	}
}

func TestBroadcastLimitedPaneIsDisabled(t *testing.T) {
	r := newBroadcastRig(t)
	r.pane(r.idb).limit = &limitState{}
	rows := bcastRows(r.m)
	for _, row := range rows {
		if row.id == r.idb && (row.idle || row.state != "limited") {
			t.Fatalf("limited pane row = %+v", row)
		}
	}
}

// TestBroadcastInputRewrapsOnResize checks that the prompt box takes the new
// width at once, not on the next key.
func TestBroadcastInputRewrapsOnResize(t *testing.T) {
	r := newBroadcastRig(t)
	m := sized(r.m, 120, 30)
	m = openBox(t, m)
	m.bcast.input.SetValue(strings.Repeat("word ", 40))
	m = sized(m, 40, 20)
	// The textarea's Width is the text column: the box's inner width less
	// the prompt marker.
	if got, want := m.bcast.input.Width(), bcastInnerW(m)-lipgloss.Width(m.bcast.input.Prompt); got != want {
		t.Fatalf("input width %d after resize to 40, want %d", got, want)
	}
	frameOK(t, strings.Split(m.View(), "\n"), 40, 20)
}
