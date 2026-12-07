//go:build unix

package ui

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/layout"
	"github.com/1xxalexx1/bearcub/internal/pty"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// scriptStart starts /bin/sh -c script on a PTY in place of the agent binary,
// so a test decides what the child prints.
func scriptStart(script string) ptyStartFunc {
	return func(_, dir string, _ []string, env []string, cols, rows int) (*pty.Session, error) {
		return defaultPTYStart("/bin/sh", dir, []string{"-c", script}, env, cols, rows)
	}
}

// tabNames returns the name of every tab in order.
func tabNames(m Model) []string {
	var out []string
	for _, t := range m.tabs {
		out = append(out, t.name)
	}
	return out
}

// namedTabs makes three tabs named a, b and c, with tab c active.
func namedTabs(t *testing.T) Model {
	t.Helper()
	m := detectModel(catAgents)
	m = prefixed(t, m, 'c')
	m = prefixed(t, m, 'c')
	for i, n := range []string{"a", "b", "c"} {
		m.tabs[i].name = n
	}
	return m
}

func TestMoveTabOrderAndNumbersFollow(t *testing.T) {
	m := namedTabs(t)
	m = prefixed(t, m, '<')
	if got := tabNames(m); !reflect.DeepEqual(got, []string{"a", "c", "b"}) || m.active != 1 {
		t.Fatalf("after move left: order %v active %d, want [a c b] active 1", got, m.active)
	}
	m = prefixed(t, m, '<')
	if got := tabNames(m); !reflect.DeepEqual(got, []string{"c", "a", "b"}) || m.active != 0 {
		t.Fatalf("after second move left: order %v active %d, want [c a b] active 0", got, m.active)
	}
	// At the left end nothing moves and nothing is said.
	m = prefixed(t, m, '<')
	if got := tabNames(m); !reflect.DeepEqual(got, []string{"c", "a", "b"}) || m.active != 0 || m.notice != "" {
		t.Fatalf("move left at the end: order %v active %d notice %q", got, m.active, m.notice)
	}
	m = prefixed(t, m, '>')
	m = prefixed(t, m, '>')
	if got := tabNames(m); !reflect.DeepEqual(got, []string{"a", "b", "c"}) || m.active != 2 {
		t.Fatalf("after moving right twice: order %v active %d, want [a b c] active 2", got, m.active)
	}
	m = prefixed(t, m, '>')
	if got := tabNames(m); !reflect.DeepEqual(got, []string{"a", "b", "c"}) || m.active != 2 || m.notice != "" {
		t.Fatalf("move right at the end: order %v active %d notice %q", got, m.active, m.notice)
	}
	// Tab numbers in the bar follow the order: the names move with the tabs.
	m = prefixed(t, m, '<')
	view := checkFrame(t, m, 80, 24)
	if !strings.Contains(view, "1:a") || !strings.Contains(view, "2:c") || !strings.Contains(view, "3:b") {
		t.Fatalf("tab bar should number by position:\n%s", view)
	}
}

func TestMoveTabWithOneTabDoesNothing(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, '<')
	m = prefixed(t, m, '>')
	if len(m.tabs) != 1 || m.active != 0 {
		t.Fatalf("one tab: tabs=%d active=%d", len(m.tabs), m.active)
	}
}

// threePanes builds 1 | (2 over 3) in a 100x30 window, with focus on pane 1.
// Pane 1 is a picker; the others are pickers too.
func threePanes(t *testing.T) Model {
	t.Helper()
	m := sized(detectModel(catAgents), 100, 30)
	m = prefixed(t, m, '|')
	m = prefixed(t, m, '-')
	if got := layout.Leaves(m.cur().root); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Fatalf("leaf order = %v, want [1 2 3]", got)
	}
	m = prefixed(t, m, 'h') // focus 3 -> 1 (the left pane spans the height)
	if m.cur().focus != 1 {
		t.Fatalf("focus = %d, want 1", m.cur().focus)
	}
	return m
}

func TestSwapPaneFollowsLeafOrderAndFocus(t *testing.T) {
	m := threePanes(t)
	before := m.cur().root
	m = prefixed(t, m, '}')
	if got := layout.Leaves(m.cur().root); !reflect.DeepEqual(got, []int{2, 1, 3}) {
		t.Fatalf("after swap with next: leaf order %v, want [2 1 3]", got)
	}
	if m.cur().focus != 1 {
		t.Fatalf("focus must follow the moved pane: focus = %d", m.cur().focus)
	}
	// Same shape and ratios; only which pane sits in which leaf changed.
	after := m.cur().root
	if after.Dir != before.Dir || after.Ratio != before.Ratio || after.B.Dir != before.B.Dir || after.B.Ratio != before.B.Ratio {
		t.Fatalf("swap changed the split shape or ratios: before %+v after %+v", before, after)
	}
	m = prefixed(t, m, '{')
	if got := layout.Leaves(m.cur().root); !reflect.DeepEqual(got, []int{1, 2, 3}) || m.cur().focus != 1 {
		t.Fatalf("swap with previous: leaf order %v focus %d, want [1 2 3] focus 1", got, m.cur().focus)
	}
	// Focus on pane 1 is first: no previous pane, so nothing moves.
	m = prefixed(t, m, '{')
	if got := layout.Leaves(m.cur().root); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Fatalf("swap at the first pane moved something: %v", got)
	}
	// Last pane: nothing after it.
	m = prefixed(t, m, 'l')
	m = prefixed(t, m, 'l')
	if m.cur().focus != 3 {
		t.Fatalf("focus = %d, want 3 (test setup)", m.cur().focus)
	}
	m = prefixed(t, m, '}')
	if got := layout.Leaves(m.cur().root); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Fatalf("swap at the last pane moved something: %v", got)
	}
}

func TestSwapPaneKeepsZoomOnTheMovedPane(t *testing.T) {
	m := threePanes(t)
	m = prefixed(t, m, 'z')
	m = prefixed(t, m, '}')
	if !m.cur().zoom || m.cur().focus != 1 {
		t.Fatalf("zoom = %v focus = %d, want zoom on and focus 1", m.cur().zoom, m.cur().focus)
	}
	if got := layout.Zoomed(m.cur().root, m.bounds(), 1)[1]; got != m.bounds() {
		t.Fatalf("zoomed pane rect = %+v, want the whole area", got)
	}
}

func TestBreakPaneMovesLiveSessionIntoNewTab(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m) // pane 1 runs cat
	s := m.tabs[0].panes[0].session
	sess := m.tabs[0].panes[0].sess
	m = prefixed(t, m, '|') // pane 2 picker, focused
	m = prefixed(t, m, 'h') // back to pane 1
	m = prefixed(t, m, '!')
	if len(m.tabs) != 2 || m.active != 1 {
		t.Fatalf("break: tabs=%d active=%d, want 2 tabs and tab 2 active", len(m.tabs), m.active)
	}
	nt := m.cur()
	if len(nt.panes) != 1 || nt.panes[0].id != 1 || nt.focus != 1 {
		t.Fatalf("new tab panes %+v focus %d, want pane 1 alone and focused", nt.panes, nt.focus)
	}
	if nt.panes[0].session != s || nt.panes[0].sess != sess {
		t.Fatal("break must move the same session, not start a new one")
	}
	if len(m.tabs[0].panes) != 1 || m.tabs[0].panes[0].id != 2 || m.tabs[0].focus != 2 {
		t.Fatalf("old tab should keep only pane 2, focused: %+v focus %d", m.tabs[0].panes, m.tabs[0].focus)
	}
	if m.sessionPane(1, sess) == nil {
		t.Fatal("output routing must still find the pane in its new tab")
	}
	if !m.cur().panes[0].running() {
		t.Fatal("the child should still be running after the break")
	}
}

func TestBreakPaneResizesChildToItsNewTab(t *testing.T) {
	m := sized(detectModel(catAgents), 100, 30)
	m.startPTY = scriptStart("while :; do stty size; sleep 0.1; done")
	m = prefixed(t, m, '|') // the new pane 2 is focused and gets the child
	m = launch(t, m)
	s := m.cur().panes[1].session
	if !waitForOutput(s, "26 49") {
		t.Fatal("child did not report its size in the split (want 26 49)")
	}
	m, _ = press(t, m, ctrlA())
	m, cmd := press(t, m, keyRune('!'))
	if m.cur().panes[0].session != s {
		t.Fatal("session changed on break")
	}
	if m.cur().panes[0].cols != 98 || m.cur().panes[0].rows != 26 {
		t.Fatalf("pane size after break = %dx%d, want 98x26", m.cur().panes[0].cols, m.cur().panes[0].rows)
	}
	// The break returns the PTY resize; the child then reports the new size.
	runBatch(cmd)
	if !waitForOutput(s, "26 98") {
		t.Fatal("child did not see the full-width size after the break (want 26 98)")
	}
}

func TestBreakPaneRefusesTheTabsOnlyPane(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, '!')
	if len(m.tabs) != 1 || len(m.cur().panes) != 1 {
		t.Fatalf("break of the only pane changed the layout: tabs=%d", len(m.tabs))
	}
	if !strings.Contains(m.notice, "one pane") {
		t.Fatalf("notice = %q, want a refusal naming the single pane", m.notice)
	}
}

func TestBreakPaneFocusFallsBackInOldTab(t *testing.T) {
	m := threePanes(t)
	m = prefixed(t, m, 'l')
	m = prefixed(t, m, 'l') // focus 3, the last pane
	m = prefixed(t, m, '!')
	if got := layout.Leaves(m.tabs[0].root); !reflect.DeepEqual(got, []int{1, 2}) || m.tabs[0].focus != 2 {
		t.Fatalf("old tab leaves %v focus %d, want [1 2] focus 2", got, m.tabs[0].focus)
	}
	if m.active != 1 || m.cur().focus != 3 {
		t.Fatalf("new tab active %d focus %d, want tab 2 with pane 3", m.active, m.cur().focus)
	}
}

// TestSwapAndMoveFramesAt100x30 checks the drawn frame: the session's text
// moves to the other half after a swap, and the frame stays exactly 100x30.
func TestSwapAndMoveFramesAt100x30(t *testing.T) {
	m := sized(detectModel(catAgents), 100, 30)
	m.startPTY = scriptStart("sleep 30")
	m = launch(t, m)
	m.cur().panes[0].session.Emulator().Write([]byte("MARKER"))
	m = prefixed(t, m, '|')
	m = prefixed(t, m, 'h')
	col := func(view string) int {
		for _, line := range strings.Split(ansi.Strip(view), "\n") {
			if i := strings.Index(line, "MARKER"); i >= 0 {
				return lipgloss.Width(line[:i])
			}
		}
		t.Fatalf("MARKER not on screen:\n%s", view)
		return -1
	}
	before := col(checkFrame(t, m, 100, 30))
	// The left pane's right border is column 49; the right pane starts there.
	if before >= 49 {
		t.Fatalf("before the swap the session should be on the left, at column %d", before)
	}
	m = prefixed(t, m, '}')
	after := col(checkFrame(t, m, 100, 30))
	if after < 49 {
		t.Fatalf("after the swap the session should be on the right, at column %d", after)
	}
	// Focus followed the session to the right half, so breaking it out takes
	// the session alone into a full-width tab.
	m = prefixed(t, m, '!')
	if len(m.tabs) != 2 {
		t.Fatalf("break from the two-pane tab: tabs=%d", len(m.tabs))
	}
	if got := col(checkFrame(t, m, 100, 30)); got < 1 || got > 2 {
		t.Fatalf("session in the broken-out tab at column %d, want the left edge", got)
	}
}

func TestMovesSurviveSaveAndRestore(t *testing.T) {
	m := threePanes(t)
	m = prefixed(t, m, '}')
	m = prefixed(t, m, '!')
	m = prefixed(t, m, '<')
	m = prefixed(t, m, '>')
	m = prefixed(t, m, '<')
	cwd := t.TempDir()
	m.cwd = cwd
	want := m.snapshot()
	file := filepath.Join(t.TempDir(), "w.toml")
	if err := workspace.Save(file, *want); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Load(file, cwd)
	if err != nil || ws == nil {
		t.Fatalf("load: %v", err)
	}
	r := New(stubDetector{}).WithWorkspace(file, cwd, ws)
	if r.active != m.active || !reflect.DeepEqual(tabNames(r), tabNames(m)) {
		t.Fatalf("restored tabs %v active %d, want %v active %d", tabNames(r), r.active, tabNames(m), m.active)
	}
	if got := r.snapshot(); !reflect.DeepEqual(got, want) {
		t.Fatalf("save -> load -> restore -> save changed the moved layout:\n got %+v\nwant %+v", got, want)
	}
}

// TestPaletteListsMoveCommandsWithTheirKeys checks the five palette entries
// exist and show the key that runs them.
func TestPaletteListsMoveCommandsWithTheirKeys(t *testing.T) {
	want := map[string]string{
		"move tab left":             "{prefix} <",
		"move tab right":            "{prefix} >",
		"swap pane with previous":   "{prefix} {",
		"swap pane with next":       "{prefix} }",
		"break pane out to new tab": "{prefix} !",
	}
	for _, c := range staticCommands() {
		if hint, ok := want[c.name]; ok {
			if c.hint != hint {
				t.Errorf("%q hint = %q, want %q", c.name, c.hint, hint)
			}
			delete(want, c.name)
		}
	}
	for name := range want {
		t.Errorf("palette has no %q command", name)
	}
}
