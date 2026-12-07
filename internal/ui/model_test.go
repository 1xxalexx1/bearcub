//go:build unix

package ui

import (
	"context"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/layout"
	"github.com/1xxalexx1/bearcub/internal/pty"
)

type stubDetector struct{ list []agents.Agent }

func (s stubDetector) Detect(ctx context.Context) []agents.Agent { return s.list }

func keyRune(r rune) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
}

func ctrlA() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyCtrlA} }

// prefixed sends ctrl-a then the key r.
func prefixed(t *testing.T, m Model, r rune) Model {
	t.Helper()
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune(r))
	return m
}

// detectModel returns a model with agents loaded, sized to 80x24.
func detectModel(list []agents.Agent) Model {
	m := New(stubDetector{})
	next, _ := m.Update(detectedMsg{scan: 0, agents: list})
	m = next.(Model)
	next, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return next.(Model)
}

func sized(m Model, w, h int) Model {
	next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return next.(Model)
}

func press(t *testing.T, m Model, k tea.KeyMsg) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(k)
	return next.(Model), cmd
}

// catAgents is the agent list the tests launch from: /bin/cat stands in for
// an agent.
var catAgents = []agents.Agent{{Name: "cat", Binary: "cat", Path: "/bin/cat", Found: true}}

// launch runs the real start path for the picker pane under the cursor: enter,
// then the start command, then its result. The session is stopped at cleanup.
func launch(t *testing.T, m Model) Model {
	t.Helper()
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("enter did not start a launch")
	}
	msg, ok := msgOf(cmd).(startedMsg)
	if !ok {
		t.Fatalf("start command returned %T", msgOf(cmd))
	}
	if msg.err != nil {
		t.Fatalf("start failed: %v", msg.err)
	}
	s := msg.session
	t.Cleanup(func() { s.Stop(time.Second) })
	next, _ := m.Update(msg)
	return next.(Model)
}

func TestDetectionShowsAgentsInPicker(t *testing.T) {
	m := sized(New(stubDetector{}), 80, 24)
	if !strings.Contains(m.View(), "detecting") {
		t.Fatal("view should show detecting state before results arrive")
	}

	list := []agents.Agent{
		{Name: "claude", Binary: "claude", Path: "/usr/bin/claude", Version: "2.1.332", Found: true},
		{Name: "codex", Binary: "codex"},
	}
	next, _ := m.Update(detectedMsg{scan: 0, agents: list})
	m = sized(next.(Model), 80, 24)

	if m.loading {
		t.Fatal("loading should be false after a detection result")
	}
	view := m.View()
	for _, want := range []string{"pick an agent", "claude", "codex", "2.1.332", "/usr/bin/claude", "found", "missing", "r rescan"} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "detecting") {
		t.Error("view should not show detecting after results")
	}
}

func TestStaleDetectionResultIgnored(t *testing.T) {
	m := New(stubDetector{})
	m.scan = 2
	next, _ := m.Update(detectedMsg{scan: 1, agents: []agents.Agent{{Name: "old", Found: true}}})
	m = next.(Model)
	if !m.loading || m.agents != nil {
		t.Fatalf("stale result must be ignored, got loading=%v agents=%v", m.loading, m.agents)
	}
}

func TestQAndCtrlCDoNothingInPicker(t *testing.T) {
	for _, key := range []tea.KeyMsg{keyRune('q'), {Type: tea.KeyCtrlC}} {
		m := detectModel(catAgents)
		next, cmd := press(t, m, key)
		if cmd != nil || len(next.cur().panes) != 1 {
			t.Fatalf("key %q in a picker must do nothing (cmd=%v)", key.String(), cmd != nil)
		}
	}
}

func TestCtrlAQWithoutSessionsQuits(t *testing.T) {
	m := detectModel(catAgents)
	_, cmd := press(t, m, ctrlA())
	if cmd != nil {
		t.Fatal("ctrl-a alone must not return a command")
	}
	m, _ = press(t, m, ctrlA())
	_, cmd = press(t, m, keyRune('q'))
	if cmd == nil {
		t.Fatal("ctrl-a q must return a quit command")
	}
	finishQuit(t, m, cmd)
}

// isWindowTitleMsg reports whether m is the message tea.SetWindowTitle sends.
// bubbletea keeps that type private (setWindowTitleMsg, in package bubbletea),
// so the test matches the package path and the type name. Matching the string
// kind would also take any other string message.
func isWindowTitleMsg(m tea.Msg) bool {
	t := reflect.TypeOf(m)
	return t != nil && t.PkgPath() == bubbleteaPkg && t.Name() == "setWindowTitleMsg"
}

// bubbleteaPkg is the import path of bubbletea, as reflect reports it.
const bubbleteaPkg = "github.com/charmbracelet/bubbletea"

// isTimerCmd reports whether c is a command from tea.Tick or tea.Every. Those
// sleep until their time before they return a message, so a test that runs
// one waits for it. The helpers below never run them. The names come from the
// runtime: bubbletea's returned closures are named after the function that
// made them.
func isTimerCmd(c tea.Cmd) bool {
	if c == nil {
		return false
	}
	f := runtime.FuncForPC(reflect.ValueOf(c).Pointer())
	if f == nil {
		return false
	}
	name := f.Name()
	return strings.HasPrefix(name, bubbleteaPkg+".Tick.") || strings.HasPrefix(name, bubbleteaPkg+".Every.")
}

// msgOf runs cmd and returns its message. A window title command rides along
// with the others in a batch (windowtitle.go), so for a batch it returns the
// first message that is not a window title. Every command in the batch runs,
// one after another, except timers (isTimerCmd), which are not run and give
// nil: a test that needs a timer's message feeds it in itself.
func msgOf(cmd tea.Cmd) tea.Msg {
	if isTimerCmd(cmd) {
		return nil
	}
	msg := cmd()
	bm, ok := msg.(tea.BatchMsg)
	if !ok {
		return msg
	}
	var first tea.Msg
	for _, c := range bm {
		if c == nil || isTimerCmd(c) {
			continue
		}
		m := c()
		if isWindowTitleMsg(m) {
			continue
		}
		if first == nil {
			first = m
		}
	}
	return first
}

// finishQuit runs the final quit command as the runtime does, feeds its
// result back to the model, and checks that the model asks to quit.
func finishQuit(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		t.Fatal("quit must return a command")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- msgOf(cmd) }()
	var msg tea.Msg
	select {
	case msg = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("quit command did not finish")
	}
	next, quit := m.Update(msg)
	if quit == nil {
		t.Fatalf("quit result %T should ask to quit", msg)
	}
	if _, ok := msgOf(quit).(tea.QuitMsg); !ok {
		t.Fatalf("quit result %T should end with tea.QuitMsg", msg)
	}
	return next.(Model)
}

func TestRescanKeySetsLoadingAndReturnsCmd(t *testing.T) {
	m := New(stubDetector{})
	next, _ := m.Update(detectedMsg{scan: 0, agents: nil})
	m = next.(Model)

	next, cmd := m.Update(keyRune('r'))
	m = next.(Model)
	if !m.loading || m.scan != 1 {
		t.Fatalf("rescan should set loading and bump scan, got loading=%v scan=%d", m.loading, m.scan)
	}
	if cmd == nil {
		t.Fatal("rescan must return a detection command")
	}
	if msg, ok := cmd().(detectedMsg); !ok || msg.scan != 1 {
		t.Fatalf("rescan command returned %#v", cmd())
	}
}

func TestCursorSkipsMissingAgents(t *testing.T) {
	// Found agents come first, then the divider, then the missing ones. The
	// cursor starts on the first found line, moves over the divider, and
	// stops at the ends.
	m := detectModel([]agents.Agent{
		{Name: "missing1", Binary: "a"},
		{Name: "codex", Found: true, Path: "/bin/codex"},
		{Name: "missing2", Binary: "b"},
		{Name: "gemini", Found: true, Path: "/bin/gemini"},
		{Name: "missing3", Binary: "c"},
	})
	cursor := func() int { return selIndex(m) }
	if c := clampCursor(pickerRows(m.agents), cursor()); c != 0 {
		t.Fatalf("cursor should start on the first found agent, got %d", c)
	}
	// rows: 0 codex, 1 gemini, 2 divider, 3 missing1, 4 missing2, 5 missing3
	m, _ = press(t, m, keyRune('j'))
	if cursor() != 1 {
		t.Fatalf("j should land on gemini, got %d", cursor())
	}
	m, _ = press(t, m, keyRune('j'))
	if cursor() != 3 {
		t.Fatalf("j should skip the divider and land on missing1, got %d", cursor())
	}
	m, _ = press(t, m, keyRune('j'))
	m, _ = press(t, m, keyRune('j'))
	m, _ = press(t, m, keyRune('j'))
	if cursor() != 5 {
		t.Fatalf("cursor must stop on the last line, got %d", cursor())
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyUp})
	if cursor() != 4 {
		t.Fatalf("up should land on missing2, got %d", cursor())
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyUp})
	if cursor() != 3 {
		t.Fatalf("up should skip the divider back to missing1, got %d", cursor())
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyUp})
	if cursor() != 1 {
		t.Fatalf("up should skip the divider back to gemini, got %d", cursor())
	}
	m, _ = press(t, m, keyRune('k'))
	if cursor() != 0 {
		t.Fatalf("cursor must stay on the first line, got %d", cursor())
	}
}

func TestEnterOnMissingAgentSetsNotice(t *testing.T) {
	m := detectModel([]agents.Agent{{Name: "codex", Binary: "codex"}})
	next, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if next.cur().panes[0].kind != kindPicker || cmd != nil {
		t.Fatalf("enter on a missing agent must not launch (kind=%v cmd=%v)", next.cur().panes[0].kind, cmd != nil)
	}
	want := "codex is not installed or not on PATH · bearcub doctor checks your setup"
	if next.notice != want {
		t.Fatalf("notice = %q, want %q", next.notice, want)
	}
}

func TestEnterLaunchesFoundAgentInFocusedPane(t *testing.T) {
	m := detectModel([]agents.Agent{{Name: "claude", Found: true, Path: "/bin/true"}})
	next, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	p := next.cur().panes[0]
	if p.kind != kindSession || p.name != "claude" || p.sess != 1 {
		t.Fatalf("enter should turn pane 1 into a claude session, got %+v", p)
	}
	if cmd == nil {
		t.Fatal("launch must return a start command")
	}
	if p.cols != 78 || p.rows != 20 {
		t.Fatalf("launch size = %dx%d, want the pane inner area 78x20", p.cols, p.rows)
	}
}

func TestStartedBindsSessionToPane(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	if m.cur().panes[0].session == nil || !m.cur().panes[0].running() {
		t.Fatalf("started session not stored: %+v", m.cur().panes[0])
	}
}

func TestStaleStartedIsStopped(t *testing.T) {
	s, err := pty.StartCmd(exec.Command("/bin/cat"), 80, 24)
	if err != nil {
		t.Skipf("cannot start cat: %v", err)
	}
	m := detectModel(catAgents)
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || m.cur().panes[0].sess != 1 {
		t.Fatalf("enter should start launch 1 (sess=%d)", m.cur().panes[0].sess)
	}
	// A result for a launch that is not the pane's current one is stale.
	next, stop := m.Update(startedMsg{pane: 1, sess: 99, session: s})
	if next.(Model).cur().panes[0].session != nil {
		t.Fatal("a result for another launch must not be stored")
	}
	if stop == nil {
		t.Fatal("a stale session must be stopped")
	}
	stop()
	assertSessionOver(t, s)
}

// assertSessionOver checks that a stopped session stops delivering child
// output: Next returns false once the buffered exit event has been read.
func assertSessionOver(t *testing.T, s *pty.Session) {
	t.Helper()
	for i := 0; i < 3; i++ {
		if _, ok := s.Next(); !ok {
			return
		}
	}
	t.Fatal("session still delivers events after it was stopped")
}

// runBatch runs every command of a batch, as the Bubble Tea runtime would.
func runBatch(cmd tea.Cmd) {
	if cmd == nil || isTimerCmd(cmd) {
		return
	}
	if bm, ok := cmd().(tea.BatchMsg); ok {
		for _, c := range bm {
			if c != nil && !isTimerCmd(c) {
				c()
			}
		}
	}
}

func TestStartErrorReturnsPaneToPicker(t *testing.T) {
	m := detectModel(catAgents)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	next, _ := m.Update(startedMsg{pane: 1, sess: m.cur().panes[0].sess, name: "cat", err: context.Canceled})
	m = next.(Model)
	if m.cur().panes[0].kind != kindPicker {
		t.Fatal("a failed start must return the pane to the picker")
	}
	if !strings.Contains(m.View(), "could not start cat") {
		t.Fatalf("error not shown:\n%s", m.View())
	}
}

func TestCtrlASplitVerticalAddsFocusedPicker(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, '|')
	if len(m.cur().panes) != 2 || m.cur().focus != 2 {
		t.Fatalf("ctrl-a | should add pane 2 and focus it (panes=%d focus=%d)", len(m.cur().panes), m.cur().focus)
	}
	if m.cur().panes[1].kind != kindPicker {
		t.Fatal("the new pane must be a picker")
	}
	if m.cur().root.IsLeaf() || m.cur().root.Dir != layout.Vertical {
		t.Fatalf("root should be a vertical split, got %+v", m.cur().root)
	}
}

func TestCtrlASplitHorizontalStacks(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, '-')
	if len(m.cur().panes) != 2 || m.cur().focus != 2 || m.cur().root.Dir != layout.Horizontal {
		t.Fatalf("ctrl-a - should stack pane 2 and focus it (panes=%d focus=%d)", len(m.cur().panes), m.cur().focus)
	}
}

func TestSplitRefusedWhenPanesWouldBeTooSmall(t *testing.T) {
	m := sized(detectModel(catAgents), 10, 5)
	m = prefixed(t, m, '-')
	if len(m.cur().panes) != 1 || m.notice != "no room to split" {
		t.Fatalf("split of a 4-row area must be refused (panes=%d notice=%q)", len(m.cur().panes), m.notice)
	}
}

func TestCtrlAMoveFocusKeys(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, '|') // 1 | 2, focus 2
	m = prefixed(t, m, '-') // 1 | (2 / 3), focus 3
	if m.cur().focus != 3 {
		t.Fatalf("setup: focus = %d, want 3", m.cur().focus)
	}
	steps := []struct {
		key  tea.KeyMsg
		want int
	}{
		{keyRune('k'), 2},
		{keyRune('j'), 3},
		{keyRune('h'), 1},
		// At 22 rows the split puts the shared border row in the lower pane, which
		// then has 12 rows against the upper pane's 11. The lower one overlaps pane 1
		// for more cells, so layout.Neighbor picks it.
		{keyRune('l'), 3},
		{tea.KeyMsg{Type: tea.KeyDown}, 3},
		{tea.KeyMsg{Type: tea.KeyUp}, 2},
		{tea.KeyMsg{Type: tea.KeyLeft}, 1},
		{tea.KeyMsg{Type: tea.KeyRight}, 3},
	}
	for _, s := range steps {
		m, _ = press(t, m, ctrlA())
		m, _ = press(t, m, s.key)
		if m.cur().focus != s.want {
			t.Fatalf("after ctrl-a %s focus = %d, want %d", s.key, m.cur().focus, s.want)
		}
	}
	// No neighbor to the left of pane 1: focus stays.
	m = prefixed(t, m, 'h')
	m = prefixed(t, m, 'h')
	if m.cur().focus != 1 {
		t.Fatalf("focus should stop at the edge, got %d", m.cur().focus)
	}
}

func TestCtrlAXClosesFocusedPaneAndFocusesPrevious(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, '|')
	m = prefixed(t, m, '-') // focus 3
	m = prefixed(t, m, 'x')
	if len(m.cur().panes) != 2 || m.cur().index(3) >= 0 {
		t.Fatalf("pane 3 should be closed, panes=%+v", m.cur().panes)
	}
	if m.cur().focus != 2 {
		t.Fatalf("focus should move to the pane before, got %d", m.cur().focus)
	}
	m = prefixed(t, m, 'x') // close 2, the first of the two
	if len(m.cur().panes) != 1 || m.cur().focus != 1 || !m.cur().root.IsLeaf() {
		t.Fatalf("after closing 2 only pane 1 should remain (panes=%d focus=%d)", len(m.cur().panes), m.cur().focus)
	}
}

func TestCtrlAXOnLastPaneTurnsItIntoPicker(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m = prefixed(t, m, 'x')
	m, _ = press(t, m, keyRune('y'))
	if len(m.cur().panes) != 1 || m.cur().panes[0].kind != kindPicker || m.cur().panes[0].session != nil {
		t.Fatalf("closing the last pane must give a fresh picker, got %+v", m.cur().panes[0])
	}
}

func TestCtrlAXStopsSessionOfClosedPane(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m) // pane 1 runs cat
	cat := m.cur().panes[0].session
	m = prefixed(t, m, '|') // pane 2 is a picker, focused
	m = prefixed(t, m, 'h') // back to pane 1
	m, cmd := press(t, m, ctrlA())
	m, cmd = press(t, m, keyRune('x'))
	m, cmd = press(t, m, keyRune('y'))
	if len(m.cur().panes) != 1 || m.cur().panes[0].id != 2 || m.cur().focus != 2 {
		t.Fatalf("pane 1 should be closed, focus on 2 (panes=%+v focus=%d)", m.cur().panes, m.cur().focus)
	}
	runBatch(cmd)
	assertSessionOver(t, cat)
}

func TestCtrlAQStopsAllSessionsAndQuits(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	cat1 := m.cur().panes[0].session
	m = prefixed(t, m, '|')
	m = launch(t, m)
	cat2 := m.cur().panes[1].session
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune('q'))
	_, cmd := press(t, m, keyRune('y'))
	if cmd == nil {
		t.Fatal("ctrl-a q then y must return a command")
	}
	finishQuit(t, m, cmd)
	assertSessionOver(t, cat1)
	assertSessionOver(t, cat2)
}

func TestCtrlADetachIsGone(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m = prefixed(t, m, 'd')
	if m.cur().panes[0].kind != kindSession || m.cur().panes[0].session == nil {
		t.Fatal("ctrl-a d must no longer detach the session")
	}
}

func TestCtrlACtrlASendsLiteralCtrlA(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	cat := m.cur().panes[0].session
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, ctrlA())
	if m.prefix {
		t.Fatal("prefix should clear after ctrl-a ctrl-a")
	}
	if !waitForOutput(cat, "\x01", "^A") {
		t.Fatal("child did not receive a literal ctrl-a (0x01)")
	}
}

func TestCtrlACtrlAInPickerDoesNothing(t *testing.T) {
	m := detectModel(catAgents)
	m, cmd := press(t, m, ctrlA())
	m, cmd = press(t, m, ctrlA())
	if cmd != nil || m.prefix {
		t.Fatal("ctrl-a ctrl-a in a picker must be dropped")
	}
}

// waitForOutput reads the session's events until one contains any of want.
func waitForOutput(s *pty.Session, want ...string) bool {
	done := make(chan bool, 1)
	go func() {
		var seen strings.Builder
		for {
			ev, ok := s.Next()
			if !ok {
				done <- false
				return
			}
			seen.Write(ev.Data)
			for _, w := range want {
				if strings.Contains(seen.String(), w) {
					done <- true
					return
				}
			}
		}
	}()
	select {
	case ok := <-done:
		return ok
	case <-time.After(5 * time.Second):
		return false
	}
}

func TestUnknownKeyAfterPrefixIsDropped(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m, cmd := press(t, m, ctrlA())
	m, cmd = press(t, m, keyRune('y'))
	if m.prefix || cmd != nil || len(m.cur().panes) != 1 {
		t.Fatal("unknown key after prefix should clear prefix and do nothing")
	}
}

func TestZoomFillsScreenWithFocusedPane(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, '|') // focus 2
	m = prefixed(t, m, 'z')
	if !m.cur().zoom {
		t.Fatal("ctrl-a z should turn zoom on")
	}
	if got := m.visibleRects(); len(got) != 1 || got[2] != m.bounds() {
		t.Fatalf("zoomed view should show only pane 2 at full size: %v", got)
	}
	if cols, rows := m.innerOf(m.cur(), 2); cols != 78 || rows != 20 {
		t.Fatalf("zoomed pane inner size = %dx%d, want 78x20", cols, rows)
	}
	if cols, _ := m.innerOf(m.cur(), 1); cols != 38 {
		t.Fatalf("hidden pane keeps its tiled size, got %d", cols)
	}
	m = prefixed(t, m, 'z')
	if m.cur().zoom || len(m.visibleRects()) != 2 {
		t.Fatal("second ctrl-a z should unzoom")
	}
}

func TestExitShowsStatusAndEnterReturnsPicker(t *testing.T) {
	s, err := pty.StartCmd(exec.Command("/bin/true"), 80, 24)
	if err != nil {
		t.Skipf("cannot start true: %v", err)
	}
	m := detectModel(catAgents)
	m.cur().panes[0] = pane{id: 1, kind: kindSession, name: "claude", sess: 7, session: s, cols: 78, rows: 22}

	next, _ := m.Update(exitMsg{pane: 1, sess: 7, code: 3})
	m = next.(Model)
	if !m.cur().panes[0].exited || m.cur().panes[0].code != 3 {
		t.Fatalf("exit not recorded: %+v", m.cur().panes[0])
	}
	view := m.View()
	for _, want := range []string{"claude · exited (code 3)", "enter: pick another agent"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.cur().panes[0].kind != kindPicker || m.cur().panes[0].session != nil {
		t.Fatal("enter after exit should return the pane to the picker")
	}
	if cmd == nil {
		t.Fatal("the exited session should be released")
	}
	cmd()
}

func TestStaleExitIgnored(t *testing.T) {
	m := detectModel(catAgents)
	m.cur().panes[0] = pane{id: 1, kind: kindSession, name: "claude", sess: 2}
	next, _ := m.Update(exitMsg{pane: 1, sess: 1, code: 0})
	if next.(Model).cur().panes[0].exited {
		t.Fatal("exit from an older launch must be ignored")
	}
}

func TestWindowSizeResizesPaneAreas(t *testing.T) {
	m := detectModel(catAgents)
	if cols, rows := m.innerOf(m.cur(), 1); cols != 78 || rows != 20 {
		t.Fatalf("inner size = %dx%d, want 78x20", cols, rows)
	}
	m = sized(m, 90, 25)
	if cols, rows := m.innerOf(m.cur(), 1); cols != 88 || rows != 21 {
		t.Fatalf("after resize inner size = %dx%d, want 88x21", cols, rows)
	}
}

func TestWindowResizeResizesRunningSession(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	next, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = next.(Model)
	if cmd == nil {
		t.Fatal("a resize of a running pane must return a PTY resize command")
	}
	if got := m.cur().panes[0].session.Emulator(); got == nil {
		t.Fatal("no emulator")
	}
	if m.cur().panes[0].cols != 98 || m.cur().panes[0].rows != 26 {
		t.Fatalf("pane size = %dx%d, want 98x26", m.cur().panes[0].cols, m.cur().panes[0].rows)
	}
}
