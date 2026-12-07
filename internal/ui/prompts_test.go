//go:build unix

package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// paneRuns reports whether pane id is in some tab and has a running child.
func paneRuns(m Model, id int) bool {
	tb, i := m.locate(id)
	return tb != nil && tb.panes[i].running()
}

// clickAt is a left press at the centre of pane id in the active tab.
func clickAt(t *testing.T, m Model, id int) tea.MouseMsg {
	t.Helper()
	r, ok := m.visibleRects()[id]
	if !ok {
		t.Fatalf("pane %d is not visible", id)
	}
	_, h := m.size()
	return tea.MouseMsg{
		X:      r.X + r.W/2,
		Y:      tabRows(h) + r.Y + r.H/2,
		Action: tea.MouseActionPress,
		Button: tea.MouseButtonLeft,
	}
}

// splitCatAndPicker leaves the cat pane focused, with an idle picker beside it.
func splitCatAndPicker(t *testing.T) (Model, int, int) {
	t.Helper()
	m := detectModel(catAgents)
	m = launch(t, m)
	cat := m.cur().focus
	m = prefixed(t, m, '|') // the picker takes focus
	picker := m.cur().focus
	m = prefixed(t, m, 'h') // back to the cat pane
	if m.cur().focus != cat {
		t.Fatalf("focus = %d, want the cat pane %d", m.cur().focus, cat)
	}
	return m, cat, picker
}

// TestMouseDuringQuitPromptCancelsAndIsSwallowed: a click while the quit
// prompt waits cancels it and does nothing else. It must not move focus.
func TestMouseDuringQuitPromptCancelsAndIsSwallowed(t *testing.T) {
	m, cat, picker := splitCatAndPicker(t)
	m.mouse = true
	m = prefixed(t, m, 'q')
	if !m.quitAsk {
		t.Fatal("quit with a live agent must ask first")
	}
	m, cmd := update(t, m, clickAt(t, m, picker))
	if m.quitAsk || m.quitting || m.notice != "quit cancelled" {
		t.Fatalf("click must cancel the quit prompt: quitAsk=%v quitting=%v notice=%q", m.quitAsk, m.quitting, m.notice)
	}
	if m.cur().focus != cat {
		t.Fatalf("a click during the prompt moved focus to %d", m.cur().focus)
	}
	if cmd != nil {
		t.Fatal("a click during the prompt must not return a command")
	}
}

// TestMouseDuringClosePromptCancelsAndIsSwallowed: the same for the close prompt.
func TestMouseDuringClosePromptCancelsAndIsSwallowed(t *testing.T) {
	m, cat, picker := splitCatAndPicker(t)
	m.mouse = true
	m = prefixed(t, m, 'x')
	if m.closeAsk.pane != cat {
		t.Fatalf("close of a running pane must ask first (ask=%+v)", m.closeAsk)
	}
	m, _ = update(t, m, clickAt(t, m, picker))
	if m.closeAsk.pane != 0 || m.notice != "close cancelled" {
		t.Fatalf("click must cancel the close prompt: ask=%+v notice=%q", m.closeAsk, m.notice)
	}
	if m.cur().focus != cat || len(m.cur().panes) != 2 || !m.cur().panes[0].running() {
		t.Fatalf("a click during the prompt changed the layout: focus=%d panes=%d", m.cur().focus, len(m.cur().panes))
	}
}

// TestPrefixAnswersPromptAndArmsPrefix: the prefix key while a prompt is open
// cancels it and arms the prefix, so the next key is a prefix command.
func TestPrefixAnswersPromptAndArmsPrefix(t *testing.T) {
	m, _, _ := splitCatAndPicker(t)
	// ctrl-a q opens the quit prompt; ctrl-a cancels it and arms the prefix; q asks again.
	m = prefixed(t, m, 'q')
	m, _ = press(t, m, ctrlA())
	if m.quitAsk || !m.prefix || m.notice != "quit cancelled" {
		t.Fatalf("prefix must cancel the quit prompt and arm the prefix: quitAsk=%v prefix=%v notice=%q", m.quitAsk, m.prefix, m.notice)
	}
	m, _ = press(t, m, keyRune('q'))
	if !m.quitAsk {
		t.Fatal("ctrl-a q after the cancel must open the quit prompt")
	}

	// ctrl-a x opens the close prompt; ctrl-a cancels it; x then asks about the focused pane.
	m, _ = press(t, m, keyRune('n'))
	if m.quitAsk {
		t.Fatal("n must cancel the quit prompt")
	}
	m = prefixed(t, m, 'x')
	if m.closeAsk.pane == 0 {
		t.Fatal("ctrl-a x must ask about the focused pane")
	}
	m, _ = press(t, m, ctrlA())
	if m.closeAsk.pane != 0 || !m.prefix || m.notice != "close cancelled" {
		t.Fatalf("prefix must cancel the close prompt and arm the prefix: ask=%+v prefix=%v notice=%q", m.closeAsk, m.prefix, m.notice)
	}
	m, _ = press(t, m, keyRune('q'))
	if !m.quitAsk || m.prefix {
		t.Fatalf("ctrl-a x, ctrl-a q must end in the quit prompt: quitAsk=%v prefix=%v", m.quitAsk, m.prefix)
	}
	// The answering keys never reached the child.
	if !m.cur().panes[0].running() {
		t.Fatal("the cat pane stopped")
	}
}

// TestCloseTabAsksWhenPanesRun: {prefix} & on a tab with running agents asks
// first, and counts them. n keeps the tab; y closes it and stops them.
func TestCloseTabAsksWhenPanesRun(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	cat := m.cur().focus
	m = prefixed(t, m, 'c')
	m = prefixed(t, m, '1')
	m = prefixed(t, m, '&')
	if m.tabAsk.tab == nil {
		t.Fatal("closing a tab with a running agent must ask first")
	}
	if want := "close tab cat and stop 1 agent? y/n"; m.activeQuestion() != want {
		t.Fatalf("question = %q, want %q", m.activeQuestion(), want)
	}
	m, _ = press(t, m, keyRune('n'))
	if m.tabAsk.tab != nil || len(m.tabs) != 2 || m.notice != "close cancelled" || !paneRuns(m, cat) {
		t.Fatalf("n must keep the tab: ask=%+v tabs=%d notice=%q", m.tabAsk, len(m.tabs), m.notice)
	}

	// Two running agents in the tab: the question counts both.
	m = prefixed(t, m, '|')
	m = launch(t, m)
	m = prefixed(t, m, '&')
	if want := "close tab cat and stop 2 agents? y/n"; m.activeQuestion() != want {
		t.Fatalf("question = %q, want %q", m.activeQuestion(), want)
	}
	m, cmd := press(t, m, keyRune('y'))
	if len(m.tabs) != 1 || m.tabAsk.tab != nil {
		t.Fatalf("y must close the tab (tabs=%d)", len(m.tabs))
	}
	runBatch(cmd)
	if paneRuns(m, cat) {
		t.Fatal("the agent of the closed tab is still running")
	}
}

// TestCloseTabPromptCancelsWhenTabMoves: the tab is identified by pointer. If
// it moved while the prompt was open, y cancels instead of closing whatever
// tab is now at the position.
func TestCloseTabPromptCancelsWhenTabMoves(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	cat := m.cur().focus
	m = prefixed(t, m, 'c')
	m = prefixed(t, m, '1')
	m = prefixed(t, m, '&')
	if m.tabAsk.tab == nil {
		t.Fatal("prompt not open")
	}
	m, _ = m.moveTab(1) // keys are blocked while the prompt waits; this is the move a prompt must survive
	m, _ = press(t, m, keyRune('y'))
	if m.notice != "close cancelled: the tab changed" || len(m.tabs) != 2 {
		t.Fatalf("y after a move must cancel: notice=%q tabs=%d", m.notice, len(m.tabs))
	}
	if !paneRuns(m, cat) {
		t.Fatal("the agent of the moved tab was stopped")
	}
}

// TestCloseTabWithoutRunningPaneClosesAtOnce: an idle tab, or confirm_close
// off, closes with no prompt.
func TestCloseTabWithoutRunningPaneClosesAtOnce(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, 'c')
	m = prefixed(t, m, '&')
	if m.tabAsk.tab != nil || len(m.tabs) != 1 {
		t.Fatalf("an idle tab must close at once (ask=%+v tabs=%d)", m.tabAsk, len(m.tabs))
	}

	m = detectModel(catAgents)
	m = launch(t, m)
	m = prefixed(t, m, 'c')
	m = prefixed(t, m, '1')
	m.confirmCloseOff = true
	m = prefixed(t, m, '&')
	if m.tabAsk.tab != nil || len(m.tabs) != 1 {
		t.Fatalf("confirm_close off must close at once (ask=%+v tabs=%d)", m.tabAsk, len(m.tabs))
	}
}

// TestClosePromptCancelsAfterRelaunch: a relaunch (auto-resume) keeps the pane
// ID but starts a new launch. A close asked about the old launch must not
// close the new one.
func TestClosePromptCancelsAfterRelaunch(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	id := m.cur().focus
	oldSess := m.cur().panes[0].sess
	m = prefixed(t, m, 'x')
	if m.closeAsk.pane != id {
		t.Fatalf("close must ask first (ask=%+v)", m.closeAsk)
	}
	next, cmd := m.relaunchResume(m.cur(), 0)
	m = next.(Model)
	started, ok := msgOf(cmd).(startedMsg)
	if !ok {
		t.Fatalf("relaunch returned %T, want a start", msgOf(cmd))
	}
	t.Cleanup(func() { started.session.Stop(time.Second) })
	m, _ = update(t, m, started)
	if p := m.cur().panes[0]; p.id != id || p.sess == oldSess || p.session == nil {
		t.Fatalf("relaunch did not start a new launch of pane %d: sess %d -> %d", id, oldSess, p.sess)
	}

	m, _ = press(t, m, keyRune('y'))
	if m.notice != "close cancelled: the pane changed" || len(m.cur().panes) != 1 || !m.cur().panes[0].running() {
		t.Fatalf("y after a relaunch must not close the new launch: notice=%q panes=%d", m.notice, len(m.cur().panes))
	}
}

// TestAttentionNoticeDoesNotHideQuestion: the question of an open prompt stays
// on the status line when a notice is set during the prompt.
func TestAttentionNoticeDoesNotHideQuestion(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m = prefixed(t, m, 'q')
	m.notice = "notify: no desktop notifier on PATH (notify-send)"
	lines := strings.Split(checkFrame(t, m, 80, 24), "\n")
	if last := ansi.Strip(lines[len(lines)-1]); !strings.Contains(last, "quit bearcub and stop 1 agent") {
		t.Fatalf("status line hides the question: %q", last)
	}
	m, _ = press(t, m, keyRune('n'))
	if m.quitAsk {
		t.Fatal("n must cancel the prompt")
	}
}

// TestBreakPaneNamesNewTab: the tab a pane is broken into takes the pane's
// agent name, as a launch would name an unnamed tab.
func TestBreakPaneNamesNewTab(t *testing.T) {
	m, cat, _ := splitCatAndPicker(t)
	m = prefixed(t, m, '!')
	if len(m.tabs) != 2 || m.active != 1 {
		t.Fatalf("break must add and select a tab (tabs=%d active=%d)", len(m.tabs), m.active)
	}
	if m.cur().name != "cat" || tabName(m.cur(), 1) != "cat" {
		t.Fatalf("the new tab name = %q, want the agent name", m.cur().name)
	}
	if m.cur().focus != cat {
		t.Fatalf("focus = %d, want the moved pane %d", m.cur().focus, cat)
	}
}
