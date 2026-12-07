//go:build unix

package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
)

// names lists the names of cmds in order.
func names(cmds []command) []string {
	out := make([]string, len(cmds))
	for i, c := range cmds {
		out[i] = c.name
	}
	return out
}

// hasItem reports whether the palette of m lists a command called name.
func hasItem(m Model, name string) bool {
	for _, c := range paletteItems(m) {
		if c.name == name {
			return true
		}
	}
	return false
}

// typePalette sends ctrl-a : and then the text as key presses.
func typePalette(t *testing.T, m Model, text string) Model {
	t.Helper()
	m = prefixed(t, m, ':')
	for _, r := range text {
		m, _ = press(t, m, keyRune(r))
	}
	return m
}

func TestRankPrefixBeatsWordStartBeatsSubsequence(t *testing.T) {
	cmds := []command{{name: "xsplit"}, {name: "a split b"}, {name: "split"}, {name: "spring"}}
	got := names(rankCommands(cmds, "split"))
	want := []string{"split", "a split b", "xsplit"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("rank split = %v, want %v", got, want)
	}
}

func TestRankIsCaseInsensitiveAndDropsNonMatches(t *testing.T) {
	cmds := []command{{name: "Close Pane"}, {name: "zoom"}}
	if got := names(rankCommands(cmds, "CLO")); len(got) != 1 || got[0] != "Close Pane" {
		t.Fatalf("rank CLO = %v", got)
	}
	if got := rankCommands(cmds, "qqq"); len(got) != 0 {
		t.Fatalf("rank qqq should match nothing, got %v", names(got))
	}
}

func TestRankEmptyQueryKeepsRegistryOrder(t *testing.T) {
	cmds := []command{{name: "zz"}, {name: "a"}, {name: "mm"}}
	if got := names(rankCommands(cmds, "")); strings.Join(got, "|") != "zz|a|mm" {
		t.Fatalf("empty query reordered the registry: %v", got)
	}
}

func TestRankTiesPreferShorterName(t *testing.T) {
	cmds := []command{{name: "split horizontal"}, {name: "split up"}}
	if got := names(rankCommands(cmds, "split")); got[0] != "split up" {
		t.Fatalf("shorter name should win the tie, got %v", got)
	}
}

func TestEnabledFilterHidesCycleModeOnPTYPane(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	if hasItem(m, "cycle mode") {
		t.Fatal("cycle mode listed over a PTY pane")
	}
	if !hasItem(m, "split vertical") || !hasItem(m, "toggle auto-resume") {
		t.Fatal("split and auto-resume should be listed over a PTY pane")
	}
	if hasItem(m, "launch cat (pty) in this pane") {
		t.Fatal("in-this-pane launch listed when the focused pane is not a picker")
	}
	if !hasItem(m, "launch cat (pty) in new split") {
		t.Fatal("in-new-split launch should be listed")
	}
}

func TestEnabledFilterShowsChatCommandsOverChat(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	for _, name := range []string{"cycle mode", "expand/collapse tool calls"} {
		if !hasItem(d.m, name) {
			t.Fatalf("%q should be listed over a chat pane", name)
		}
	}
	if hasItem(d.m, "cancel turn") {
		t.Fatal("cancel turn listed while no turn runs")
	}
}

func TestCtrlPOpensPaletteOverPickerAndChat(t *testing.T) {
	m := detectModel(catAgents)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlP})
	if !m.pal.open {
		t.Fatal("ctrl-p should open the palette over a picker")
	}
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	d.press(tea.KeyMsg{Type: tea.KeyCtrlP})
	if !d.m.pal.open {
		t.Fatal("ctrl-p should open the palette over a chat pane")
	}
}

func TestCtrlPGoesToPTYChildNotPalette(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlP})
	if m.pal.open {
		t.Fatal("ctrl-p opened the palette over a PTY pane")
	}
	// cat runs on a cooked tty, which echoes ctrl-p as ^P: the byte reached the child.
	p := m.cur().panes[0]
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(p.session.Emulator().Text(), "^P") {
		if time.Now().After(deadline) {
			t.Fatalf("child never echoed ^P; screen:\n%s", p.session.Emulator().Text())
		}
		done := make(chan tea.Msg, 1)
		go func() { done <- nextEventCmd(p.id, p.sess, p.session)() }()
		select {
		case msg := <-done:
			next, _ := m.Update(msg)
			m = next.(Model)
			p = m.cur().panes[0]
		case <-time.After(time.Until(deadline)):
		}
	}
}

func TestRunningCommandChangesStateLikeItsKey(t *testing.T) {
	byKey := detectModel(catAgents)
	byKey = prefixed(t, byKey, '|')

	byPalette := detectModel(catAgents)
	byPalette = typePalette(t, byPalette, "split vertical")
	byPalette, cmd := press(t, byPalette, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil {
		t.Fatalf("split should not return a command other than the size sync")
	}
	if byPalette.pal.open {
		t.Fatal("palette stays open after running a command")
	}
	if byPalette.View() != byKey.View() {
		t.Fatalf("palette split differs from ctrl-a |:\n%s\n---\n%s", byPalette.View(), byKey.View())
	}
}

func TestLaunchInThisPaneStartsAgentInFocusedPicker(t *testing.T) {
	m := detectModel(catAgents)
	m = typePalette(t, m, "launch cat (pty) in this pane")
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("launch should return a start command")
	}
	msg, ok := msgOf(cmd).(startedMsg)
	if !ok || msg.err != nil {
		t.Fatalf("start command returned %#v", msgOf(cmd))
	}
	t.Cleanup(func() { msg.session.Stop(time.Second) })
	next, _ := m.Update(msg)
	m = next.(Model)
	if len(m.cur().panes) != 1 || m.cur().panes[0].kind != kindSession {
		t.Fatalf("launch in this pane should fill the picker, panes=%d kind=%v", len(m.cur().panes), m.cur().panes[0].kind)
	}
}

func TestLaunchInNewSplitAddsSessionPane(t *testing.T) {
	m := detectModel(catAgents)
	m = typePalette(t, m, "launch cat (pty) in new split")
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("launch should return a command")
	}
	if len(m.cur().panes) != 2 {
		t.Fatalf("want a new pane, got %d", len(m.cur().panes))
	}
	// tea.Batch of one non-nil command is that command, so the start result
	// may come back alone or inside a batch with the split's size sync.
	var msgs []tea.Msg
	switch got := cmd().(type) {
	case tea.BatchMsg:
		for _, sub := range got {
			if sub != nil {
				msgs = append(msgs, sub())
			}
		}
	default:
		msgs = append(msgs, got)
	}
	for _, msg := range msgs {
		if sm, ok := msg.(startedMsg); ok && sm.err == nil {
			t.Cleanup(func() { sm.session.Stop(time.Second) })
			next, _ := m.Update(sm)
			m = next.(Model)
		}
	}
	if m.cur().panes[1].kind != kindSession {
		t.Fatalf("new pane should run the agent, kind=%v", m.cur().panes[1].kind)
	}
}

func TestPaletteKeysDoNotReachPane(t *testing.T) {
	m := detectModel(catAgents)
	m = typePalette(t, m, "q")
	if m.quitting || m.pal.query == nil || string(m.pal.query) != "q" {
		t.Fatalf("q should edit the filter, quitting=%v query=%q", m.quitting, string(m.pal.query))
	}
}

func TestEscClosesPaletteWithoutChangingState(t *testing.T) {
	m := detectModel(catAgents)
	before := m.View()
	m = typePalette(t, m, "split")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.pal.open {
		t.Fatal("esc did not close the palette")
	}
	if m.View() != before {
		t.Fatal("closing the palette changed the screen")
	}
	if len(m.cur().panes) != 1 {
		t.Fatal("esc should not run anything")
	}
}

func TestPaletteFrameIsExactSize(t *testing.T) {
	m := detectModel(catAgents)
	m = typePalette(t, m, "split")
	view := checkFrame(t, m, 80, 24)
	if !strings.Contains(ansi.Strip(view), "split vertical") {
		t.Fatalf("palette list not drawn:\n%s", view)
	}
	m = sized(m, 20, 8)
	checkFrame(t, m, 20, 8)
	m = sized(m, 3, 2)
	checkFrame(t, m, 3, 2)
}

func TestPaletteNoMatchesStillExact(t *testing.T) {
	m := detectModel(catAgents)
	m = typePalette(t, m, "zzzz")
	view := checkFrame(t, m, 80, 24)
	if !strings.Contains(ansi.Strip(view), "no matching commands") {
		t.Fatalf("empty result not shown:\n%s", view)
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.pal.open {
		t.Fatal("enter with no matches should keep the palette open")
	}
}

func TestPaletteCursorMovesWithArrowsAndCtrlNP(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, ':')
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyDown})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlN})
	if m.pal.cursor != 2 {
		t.Fatalf("cursor = %d, want 2", m.pal.cursor)
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlP})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyUp})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyUp})
	if m.pal.cursor != 0 {
		t.Fatalf("cursor = %d, want 0 (clamped)", m.pal.cursor)
	}
}

func TestPaletteOpenedFromPTYPaneViaPrefix(t *testing.T) {
	list := []agents.Agent{{Name: "cat", Binary: "cat", Path: "/bin/cat", Found: true}}
	m := detectModel(list)
	m = launch(t, m)
	m = prefixed(t, m, ':')
	if !m.pal.open {
		t.Fatal("ctrl-a : should open the palette over a PTY pane")
	}
}

// With no matches the list says so, and enter does nothing: the palette stays
// open and runs nothing, at the usual sizes.
func TestPaletteNoMatchNoticeAtSeveralSizes(t *testing.T) {
	const notice = "no matching commands · esc closes"
	for _, sz := range [][2]int{{120, 40}, {80, 24}, {60, 20}} {
		m := sized(detectModel(catAgents), sz[0], sz[1])
		m = typePalette(t, m, "zzzz")
		view := checkFrame(t, m, sz[0], sz[1])
		if !strings.Contains(ansi.Strip(view), notice) {
			t.Fatalf("%dx%d: notice %q not shown:\n%s", sz[0], sz[1], notice, view)
		}
		before := m.notice
		m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
		if !m.pal.open || m.notice != before {
			t.Fatalf("%dx%d: enter with no matches: open %v notice %q", sz[0], sz[1], m.pal.open, m.notice)
		}
	}
}
