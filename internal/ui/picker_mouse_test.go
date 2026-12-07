//go:build unix

package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
)

// pickerText returns a cell inside picker pane id on the screen row that shows
// text, and fails when no inner row of the pane does.
func pickerText(t *testing.T, m Model, id int, text string) (int, int) {
	t.Helper()
	r := m.visibleRects()[id]
	lines := strings.Split(m.View(), "\n")
	// Pane-area row py is screen row py+1 (the tab bar is row 0).
	for y := r.Y + 2; y < r.Y+r.H && y < len(lines); y++ {
		inner := ansi.Strip(ansi.Cut(lines[y], r.X+1, r.X+r.W-1))
		if strings.Contains(inner, text) {
			return r.X + 2, y
		}
	}
	t.Fatalf("no inner row of pane %d shows %q:\n%s", id, text, m.View())
	return 0, 0
}

// pickerClick sends a left press and returns the model and the command it made.
func pickerClick(t *testing.T, m Model, x, y int) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(mouseClick(x, y))
	return next.(Model), cmd
}

// pickerCmdMsgs runs cmd and returns the messages it produces, looking into batches.
func pickerCmdMsgs(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if b, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, c := range b {
			out = append(out, pickerCmdMsgs(c)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

func keyG(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

func TestPickerClickMovesCursorWithHintAbsent(t *testing.T) {
	m := detectModel([]agents.Agent{
		{Name: "cat", Binary: "cat", Path: "/bin/cat", Found: true},
		{Name: "cat2", Binary: "cat", Path: "/bin/cat", Found: true},
		{Name: "ghost", Binary: "ghost"},
	})
	if strings.Contains(m.View(), "No coding agents found") {
		t.Fatal("setup: the hint must be absent when an agent is found")
	}
	x, y := pickerText(t, m, 1, "cat2")
	m, _ = pickerClick(t, m, x, y)
	if got := selIndex(m); got != 1 {
		t.Fatalf("click on cat2 put the cursor on %d, want 1", got)
	}
	x, y = pickerText(t, m, 1, "cat ")
	m, _ = pickerClick(t, m, x, y)
	if got := selIndex(m); got != 0 {
		t.Fatalf("click on cat put the cursor on %d, want 0", got)
	}
}

func TestPickerClickMovesCursorWithHintPresent(t *testing.T) {
	m := detectModel([]agents.Agent{
		{Name: "nope1", Binary: "nope1"},
		{Name: "nope2", Binary: "nope2"},
	})
	if !strings.Contains(m.View(), "No coding agents found") {
		t.Fatal("setup: the hint must show when no agent is found")
	}
	// Header, hint and divider clicks do nothing: the selection stays put. With
	// no found agent the divider is first, so the selection starts on nope1.
	start := selIndex(m)
	for _, text := range []string{"No coding agents found", "AGENT", "── not found ──"} {
		x, y := pickerText(t, m, 1, text)
		m, _ = pickerClick(t, m, x, y)
		if got := selIndex(m); got != start {
			t.Fatalf("click on %q moved the cursor to %d", text, got)
		}
	}
	x, y := pickerText(t, m, 1, "nope2")
	m, _ = pickerClick(t, m, x, y)
	if got := selIndex(m); got != 2 {
		t.Fatalf("click on nope2 put the cursor on %d, want 2", got)
	}
}

func TestPickerClickDividerAndBorderAreNoOp(t *testing.T) {
	m := detectModel([]agents.Agent{
		{Name: "cat", Binary: "cat", Path: "/bin/cat", Found: true},
		{Name: "ghost", Binary: "ghost"},
	})
	x, y := pickerText(t, m, 1, "── not found ──")
	m, _ = pickerClick(t, m, x, y)
	if got := selIndex(m); got != 0 {
		t.Fatalf("click on the divider moved the cursor to %d", got)
	}
	// The bottom border is the pane's last screen row.
	r := m.visibleRects()[1]
	m, _ = pickerClick(t, m, r.X+2, r.Y+r.H)
	if got := selIndex(m); got != 0 {
		t.Fatalf("click on the border moved the cursor to %d", got)
	}
}

func agentNamed(i int) string { return fmt.Sprintf("alpha-%02d", i) }

func TestPickerClickScrollOffset(t *testing.T) {
	var list []agents.Agent
	for i := range 12 {
		list = append(list, agents.Agent{Name: agentNamed(i), Binary: "cat", Path: "/bin/cat", Found: true})
	}
	m := sized(detectModel(list), 80, 10)
	ih := m.pickerHeight(1)
	if ih >= 13 {
		t.Fatalf("setup: the picker must be shorter than its list, got %d lines", ih)
	}
	// G puts the cursor on the last row and scrolls to the bottom. The lines are
	// the header, then rows 0..11, so the top visible line is 13-ih, which is row 12-ih.
	m, _ = press(t, m, keyG('G'))
	if strings.Contains(m.View(), agentNamed(0)) {
		t.Fatal("setup: G must scroll alpha-00 out of view")
	}
	top := 12 - ih
	x, y := pickerText(t, m, 1, agentNamed(top))
	m, _ = pickerClick(t, m, x, y)
	if got := selIndex(m); got != top {
		t.Fatalf("click on the top visible row %d put the cursor on %d", top, got)
	}
	// Clicking the top row scrolls the list to keep the cursor visible, so go
	// back to the bottom before the next visible row is clicked.
	m, _ = press(t, m, keyG('G'))
	x, y = pickerText(t, m, 1, agentNamed(top+1))
	m, _ = pickerClick(t, m, x, y)
	if got := selIndex(m); got != top+1 {
		t.Fatalf("click on visible row %d put the cursor on %d", top+1, got)
	}
}

func TestPickerClickSelectsThenLaunches(t *testing.T) {
	m := detectModel([]agents.Agent{
		{Name: "cat", Binary: "cat", Path: "/bin/cat", Found: true},
		{Name: "sh", Binary: "sh", Path: "/bin/sh", Found: true},
	})
	x, y := pickerText(t, m, 1, "sh")
	m, cmd := pickerClick(t, m, x, y)
	for _, msg := range pickerCmdMsgs(cmd) {
		if _, ok := msg.(startedMsg); ok {
			t.Fatal("the first click on a line must only select it")
		}
	}
	if got := m.cur().panes[0].kind; got != kindPicker {
		t.Fatalf("first click changed the pane to kind %d", got)
	}
	m, cmd = pickerClick(t, m, x, y)
	var started *startedMsg
	for _, msg := range pickerCmdMsgs(cmd) {
		if sm, ok := msg.(startedMsg); ok {
			started = &sm
		}
	}
	if started == nil {
		t.Fatal("second click on the selected line did not start the agent")
	}
	if started.err != nil {
		t.Fatalf("start failed: %v", started.err)
	}
	t.Cleanup(func() { started.session.Stop(time.Second) })
	m = send(t, m, *started)
	if got := m.cur().panes[0]; got.kind != kindSession || got.name != "sh" {
		t.Fatalf("pane after second click: kind %d name %q, want a session of sh", got.kind, got.name)
	}
}

func TestPickerClickMissingLineGivesNoticeOnSecondClick(t *testing.T) {
	m := detectModel([]agents.Agent{
		{Name: "cat", Binary: "cat", Path: "/bin/cat", Found: true},
		{Name: "ghost", Binary: "ghost"},
	})
	x, y := pickerText(t, m, 1, "ghost")
	m, _ = pickerClick(t, m, x, y)
	if got := selIndex(m); got != 2 {
		t.Fatalf("click on ghost put the cursor on %d, want 2", got)
	}
	if m.notice != "" {
		t.Fatalf("first click on a missing line must not notify, got %q", m.notice)
	}
	m, _ = pickerClick(t, m, x, y)
	if !strings.Contains(m.notice, "ghost is not installed") {
		t.Fatalf("second click on a missing line: notice %q", m.notice)
	}
	if got := m.cur().panes[0].kind; got != kindPicker {
		t.Fatalf("a missing line must not start anything, pane kind %d", got)
	}
}

func TestPickerKeysSkipDivider(t *testing.T) {
	m := detectModel([]agents.Agent{
		{Name: "cat", Binary: "cat", Path: "/bin/cat", Found: true},
		{Name: "cat2", Binary: "cat", Path: "/bin/cat", Found: true},
		{Name: "cat3", Binary: "cat", Path: "/bin/cat", Found: true},
		{Name: "ghost1", Binary: "ghost1"},
		{Name: "ghost2", Binary: "ghost2"},
	})
	// Rows: 0 cat, 1 cat2, 2 cat3, 3 divider, 4 ghost1, 5 ghost2.
	// Each key starts from the top, so every case is checked on its own.
	cases := []struct {
		name string
		key  tea.KeyMsg
		want int
	}{
		{"G", keyG('G'), 5},
		{"end", tea.KeyMsg{Type: tea.KeyEnd}, 5},
		{"pgdown", tea.KeyMsg{Type: tea.KeyPgDown}, 5},
	}
	for _, c := range cases {
		got, _ := press(t, m, c.key)
		if n := got.cur().panes[0].cursor; n != c.want {
			t.Errorf("%s from the top: cursor %d, want %d", c.name, n, c.want)
		}
	}
	bottom, _ := press(t, m, keyG('G'))
	for _, c := range []struct {
		name string
		key  tea.KeyMsg
	}{{"g", keyG('g')}, {"home", tea.KeyMsg{Type: tea.KeyHome}}, {"pgup", tea.KeyMsg{Type: tea.KeyPgUp}}} {
		got, _ := press(t, bottom, c.key)
		if n := got.cur().panes[0].cursor; n != 0 {
			t.Errorf("%s from the bottom: cursor %d, want 0", c.name, n)
		}
	}

	// A two-line pane: pgdown moves two agent lines and skips the divider.
	m = sized(m, 80, 6)
	if got := m.pickerHeight(1); got != 2 {
		t.Fatalf("setup: picker height %d, want 2", got)
	}
	m, _ = press(t, m, keyG('g'))
	steps := []struct {
		key  tea.KeyMsg
		want int
	}{
		{tea.KeyMsg{Type: tea.KeyPgDown}, 2},
		{tea.KeyMsg{Type: tea.KeyPgDown}, 5},
		{tea.KeyMsg{Type: tea.KeyPgUp}, 2},
		{tea.KeyMsg{Type: tea.KeyPgUp}, 0},
	}
	for _, s := range steps {
		m, _ = press(t, m, s.key)
		if got := selIndex(m); got != s.want {
			t.Fatalf("%s: cursor %d, want %d", s.key.String(), got, s.want)
		}
	}
}

func TestPickerClickFocusesUnfocusedPane(t *testing.T) {
	m := detectModel([]agents.Agent{
		{Name: "yak", Binary: "yak", Path: "/bin/cat", Found: true},
		{Name: "zed", Binary: "zed", Path: "/bin/cat", Found: true},
	})
	m = prefixed(t, m, '|')
	if m.cur().focus != 2 {
		t.Fatalf("setup: focus on %d, want the new pane 2", m.cur().focus)
	}
	// Pane 1 is not focused and its cursor is on yak. A click on zed focuses
	// it and moves its cursor. It does not launch: only a click in a pane that
	// already had focus can launch.
	x, y := pickerText(t, m, 1, "zed")
	m, cmd := pickerClick(t, m, x, y)
	if m.cur().focus != 1 {
		t.Fatalf("click on pane 1 left focus on %d", m.cur().focus)
	}
	if got := selIndex(m); got != 1 {
		t.Fatalf("pane 1 cursor %d, want 1", got)
	}
	for _, msg := range pickerCmdMsgs(cmd) {
		if _, ok := msg.(startedMsg); ok {
			t.Fatal("a click in an unfocused picker must not launch")
		}
	}
	if got := m.cur().panes[0].kind; got != kindPicker {
		t.Fatalf("pane 1 kind %d after the focusing click, want a picker", got)
	}
	if got := m.cur().panes[1].cursor; got != 0 {
		t.Fatalf("pane 2 cursor %d, want 0 (untouched)", got)
	}
}

// selIndex is the index in m.rows() of the selected line of the first pane.
func selIndex(m Model) int { return resolveCursor(m.rows(), m.cur().panes[0]) }
