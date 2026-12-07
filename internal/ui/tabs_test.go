//go:build unix

package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/chat"
)

// update sends msg and returns the new model and its command.
func update(t *testing.T, m Model, msg tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(msg)
	return next.(Model), cmd
}

// collect runs cmd and returns the messages it produces. A batch is run one
// command at a time, every command of it. Timer commands (tea.Tick, tea.Every:
// isTimerCmd) are not run, since they sleep; they produce no message here.
func collect(cmd tea.Cmd) []tea.Msg {
	if cmd == nil || isTimerCmd(cmd) {
		return nil
	}
	msg := cmd()
	if b, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, c := range b {
			out = append(out, collect(c)...)
		}
		return out
	}
	if msg == nil || isWindowTitleMsg(msg) {
		return nil
	}
	return []tea.Msg{msg}
}

// stripANSI removes the escape codes from s.
func stripANSI(s string) string { return ansi.Strip(s) }

// paneIDs returns every pane ID in every tab.
func paneIDs(m Model) []int {
	var ids []int
	for _, t := range m.tabs {
		for _, p := range t.panes {
			ids = append(ids, p.id)
		}
	}
	return ids
}

func TestNewTabOpensPickerAndFocusesIt(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, 'c')
	if len(m.tabs) != 2 || m.active != 1 {
		t.Fatalf("ctrl-a c should add tab 2 and make it active (tabs=%d active=%d)", len(m.tabs), m.active)
	}
	if len(m.cur().panes) != 1 || m.cur().panes[0].kind != kindPicker {
		t.Fatalf("a new tab holds one picker, got %+v", m.cur().panes)
	}
	if m.cur().panes[0].id == m.tabs[0].panes[0].id {
		t.Fatal("pane IDs must be unique across tabs")
	}
	view := checkFrame(t, m, 80, 24)
	if !strings.Contains(view, "1:tab 1") || !strings.Contains(view, "2:tab 2") {
		t.Fatalf("tab bar should list both tabs:\n%s", view)
	}
}

func TestTabSwitchNextPrevAndJump(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, 'c')
	m = prefixed(t, m, 'c') // three tabs, active 2
	steps := []struct {
		key  rune
		want int
	}{
		{'n', 0}, // wraps forward
		{'p', 2}, // wraps back
		{'1', 0},
		{'3', 2},
		{'9', 2}, // no tab 9: nothing changes
		{'2', 1},
	}
	for _, s := range steps {
		m = prefixed(t, m, s.key)
		if m.active != s.want {
			t.Fatalf("after ctrl-a %c active = %d, want %d", s.key, m.active, s.want)
		}
	}
}

func TestRenameTabWithInlinePrompt(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, ',')
	if !m.renaming {
		t.Fatal("ctrl-a , must open the rename prompt")
	}
	if v := checkFrame(t, m, 80, 24); !strings.Contains(stripANSI(v), "rename tab:") {
		t.Fatalf("status line should show the prompt:\n%s", v)
	}
	// Keys go to the prompt, not to the pane.
	for _, r := range "my tab" {
		m, _ = press(t, m, keyRune(r))
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.renaming || m.cur().name != "my ta" {
		t.Fatalf("enter should set the name (renaming=%v name=%q)", m.renaming, m.cur().name)
	}
	if v := checkFrame(t, m, 80, 24); !strings.Contains(v, "1:my ta") {
		t.Fatalf("tab bar should show the new name:\n%s", v)
	}
}

func TestRenameTabEscCancels(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, ',')
	m, _ = press(t, m, keyRune('z'))
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.renaming || m.cur().name != "" {
		t.Fatalf("esc should cancel the rename (renaming=%v name=%q)", m.renaming, m.cur().name)
	}
}

func TestRenameToEmptyRestoresDefaultName(t *testing.T) {
	m := detectModel(catAgents)
	m.cur().name = "named"
	m = prefixed(t, m, ',')
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	for range "named" {
		m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.cur().name != "" {
		t.Fatalf("an empty name should mean the default, got %q", m.cur().name)
	}
	if v := checkFrame(t, m, 80, 24); !strings.Contains(v, "1:tab 1") {
		t.Fatalf("default name not shown:\n%s", v)
	}
}

func TestRenameLimitsLengthAndDropsControlKeys(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, ',')
	for i := 0; i < maxTabName+10; i++ {
		m, _ = press(t, m, keyRune('x'))
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlU})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if n := len([]rune(m.cur().name)); n != maxTabName {
		t.Fatalf("name length = %d, want %d", n, maxTabName)
	}
}

func TestDefaultTabNameIsFirstAgentUnlessRenamed(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	if m.cur().name != "cat" {
		t.Fatalf("first launch should name the tab after the agent, got %q", m.cur().name)
	}
	if v := checkFrame(t, m, 80, 24); !strings.Contains(v, "1:cat") {
		t.Fatalf("tab bar should show the agent name:\n%s", v)
	}
	m.cur().name = "mine"
	m = prefixed(t, m, 'x') // close the cat pane; the tab keeps its name
	if m.cur().name != "mine" {
		t.Fatalf("a renamed tab must keep its name, got %q", m.cur().name)
	}
}

func TestCloseTabStopsItsSessionsAndSwitchesBack(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m) // tab 1: cat
	cat := m.tabs[0].panes[0].session
	m = prefixed(t, m, 'c')
	m = prefixed(t, m, '&') // closes tab 2, which holds only a picker
	if len(m.tabs) != 1 || m.active != 0 {
		t.Fatalf("closing tab 2 should leave tab 1 active (tabs=%d active=%d)", len(m.tabs), m.active)
	}
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune('&')) // the tab runs cat: asks first
	if m.tabAsk.tab == nil || len(m.tabs) != 1 {
		t.Fatalf("closing a tab with a running agent must ask first (ask=%+v tabs=%d)", m.tabAsk, len(m.tabs))
	}
	m, cmd := press(t, m, keyRune('y'))
	if len(m.tabs) != 1 || len(m.cur().panes) != 1 || m.cur().panes[0].kind != kindPicker || m.cur().name != "" {
		t.Fatalf("closing the last tab should leave one empty picker tab, got %+v", m.tabs)
	}
	runBatch(cmd)
	assertSessionOver(t, cat)
}

func TestBackgroundTabPaneReceivesOutput(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m) // tab 1, pane 1
	sess := m.tabs[0].panes[0].sess
	m = prefixed(t, m, 'c') // tab 2 is active
	m, _ = update(t, m, outputMsg{pane: 1, sess: sess, data: []byte("bg-output\r\n")})
	if !strings.Contains(m.tabs[0].panes[0].session.Emulator().Render(), "bg-output") {
		t.Fatal("output for a background pane must reach its emulator")
	}
	if strings.Contains(m.View(), "bg-output") {
		t.Fatal("background output must not be drawn on the active tab")
	}
	// Exit of a background pane is recorded too.
	m, _ = update(t, m, exitMsg{pane: 1, sess: sess, code: 4})
	if !m.tabs[0].panes[0].exited || m.tabs[0].panes[0].code != 4 {
		t.Fatal("exit of a background pane must be recorded")
	}
}

func TestBackgroundChatKeepsStreaming(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f) // tab 1: chat
	d.typeText("ping")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.press(ctrlA())
	d.press(keyRune('c')) // switch to a new tab while the turn runs
	if d.m.active != 1 {
		t.Fatalf("active = %d, want the new tab", d.m.active)
	}
	// The turn ends when the prompt reply arrives; the last chunk may still be
	// on its way through the event pump, so wait for the text too.
	d.until("background turn to end", func(m Model) bool {
		c := m.tabs[0].panes[0].chat
		return !c.busy && agentText(c.t) == "pong"
	})
	if got := agentText(d.m.tabs[0].panes[0].chat.t); got != "pong" {
		t.Fatalf("background transcript agent text = %q, want pong", got)
	}
}

// agentText joins the agent message items of a transcript.
func agentText(t *chat.Transcript) string {
	var b strings.Builder
	for _, it := range t.Items {
		if a, ok := it.(*chat.AgentMessage); ok {
			b.WriteString(a.Text)
		}
	}
	return b.String()
}

func TestSplitInOneTabLeavesOtherTabsAlone(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, 'c')
	m = prefixed(t, m, '|')
	m = prefixed(t, m, 'p') // back to tab 1
	if len(m.tabs[0].panes) != 1 || len(m.tabs[1].panes) != 2 {
		t.Fatalf("pane counts = %d and %d, want 1 and 2", len(m.tabs[0].panes), len(m.tabs[1].panes))
	}
	ids := paneIDs(m)
	seen := map[int]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Fatalf("pane ID %d used twice in %v", id, ids)
		}
		seen[id] = true
	}
}

func TestTabBarIsTopLineAndExactSize(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m = prefixed(t, m, 'c')
	m = prefixed(t, m, '|')
	for _, sz := range [][2]int{{80, 24}, {40, 10}, {17, 9}, {140, 40}} {
		m = sized(m, sz[0], sz[1])
		v := checkFrame(t, m, sz[0], sz[1])
		first := strings.Split(v, "\n")[0]
		if !strings.Contains(stripANSI(first), "1:cat") && sz[0] >= 40 {
			t.Fatalf("tab bar line %q lacks the first tab at %dx%d", stripANSI(first), sz[0], sz[1])
		}
	}
}

func TestTabBarHiddenOnlyWhenOneRowIsLeft(t *testing.T) {
	m := sized(detectModel(catAgents), 40, 1)
	v := checkFrame(t, m, 40, 1)
	if strings.Contains(v, "1:tab") {
		t.Fatalf("a one-row screen should show only the status line:\n%s", v)
	}
}

func TestPickerAfterTabSwitchStillLaunches(t *testing.T) {
	m := detectModel([]agents.Agent{{Name: "cat", Binary: "cat", Path: "/bin/cat", Found: true}})
	m = prefixed(t, m, 'c')
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || !m.cur().panes[0].starting {
		t.Fatal("enter in the new tab's picker should start a launch")
	}
	// The result is routed by pane ID to the tab that holds it.
	msg, ok := msgOf(cmd).(startedMsg)
	if !ok {
		t.Fatalf("start command returned %T", msgOf(cmd))
	}
	t.Cleanup(func() { msg.session.Stop(time.Second) })
	m, _ = update(t, m, msg)
	if m.tabs[1].panes[0].session == nil {
		t.Fatal("started session not stored in tab 2")
	}
}
