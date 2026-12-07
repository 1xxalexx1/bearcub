//go:build unix

package ui

import (
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
)

// probeMsg is a message no handler takes: it runs only the title pass.
type probeMsg struct{}

// titlesIn runs cmd, through any batch, and returns the window titles it sets.
func titlesIn(cmd tea.Cmd) []string {
	if cmd == nil {
		return nil
	}
	if isTimerCmd(cmd) {
		return nil
	}
	msg := cmd()
	if bm, ok := msg.(tea.BatchMsg); ok {
		var out []string
		for _, c := range bm {
			out = append(out, titlesIn(c)...)
		}
		return out
	}
	if isWindowTitleMsg(msg) {
		return []string{reflect.ValueOf(msg).String()}
	}
	return nil
}

// setChildTitle makes the child of pane id set its window title (OSC 2) and
// runs the title pass.
func setChildTitle(t *testing.T, m Model, id int, title string) Model {
	t.Helper()
	tb, i := m.locate(id)
	if tb == nil || tb.panes[i].session == nil {
		t.Fatalf("pane %d has no session", id)
	}
	if _, err := tb.panes[i].session.Emulator().Write([]byte("\x1b]2;" + title + "\x07")); err != nil {
		t.Fatal(err)
	}
	next, _ := m.Update(noop)
	return next.(Model)
}

func TestWindowTitleOnTabSwitch(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	first := m.windowTitle
	if first != "bearcub · cat · cat" {
		t.Fatalf("title after launch = %q", first)
	}
	m, cmd := press(t, m, ctrlA())
	m, cmd = press(t, m, keyRune('c'))
	if got := titlesIn(cmd); len(got) != 1 || got[0] != "bearcub · tab 2" {
		t.Fatalf("new tab title cmds = %q, want [bearcub · tab 2]", got)
	}
	m = prefixed(t, m, '1')
	if m.windowTitle != first {
		t.Fatalf("after switching back, title = %q, want %q", m.windowTitle, first)
	}
	_, cmd = update(t, m, probeMsg{})
	if cmd != nil {
		t.Fatalf("unchanged title must not issue a Cmd, got one")
	}
}

func TestWindowTitleOnFocusChangeShowsChildTitle(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m = prefixed(t, m, '|')
	m = launch(t, m) // pane 2 runs cat too
	m = setChildTitle(t, m, 1, "one")
	m = setChildTitle(t, m, 2, "two")
	if m.windowTitle != "bearcub · cat · cat: two" {
		t.Fatalf("focused pane 2 title = %q", m.windowTitle)
	}
	m, cmd := press(t, m, ctrlA())
	m, cmd = press(t, m, keyRune('h'))
	if got := titlesIn(cmd); len(got) != 1 || got[0] != "bearcub · cat · cat: one" {
		t.Fatalf("focus change title cmds = %q", got)
	}
}

func TestWindowTitleChildTitleIsCapped(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m = setChildTitle(t, m, 1, strings.Repeat("x", 200))
	part := strings.TrimPrefix(m.windowTitle, "bearcub · cat · cat: ")
	if part == m.windowTitle || utf8.RuneCountInString(part) > childTitleMax {
		t.Fatalf("child title part %q (%d runes) is not capped at %d", part, utf8.RuneCountInString(part), childTitleMax)
	}
}

func TestWindowTitleAttentionMarker(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m = prefixed(t, m, 'c') // tab 2 is active; pane 1 is in the background
	m, cmd := exitPane(t, m, 1, 0)
	if got := titlesIn(cmd); len(got) != 1 || got[0] != "● bearcub · tab 2" {
		t.Fatalf("done in a background tab: title cmds = %q", got)
	}
	m = prefixed(t, m, '1') // looking at the pane clears its unseen done
	if m.windowTitle != "bearcub · cat · cat" {
		t.Fatalf("after seeing the done pane, title = %q", m.windowTitle)
	}
}

func TestWindowTitleOffEmitsNothing(t *testing.T) {
	m := detectModel(catAgents)
	m.windowTitleOff = true
	m = launch(t, m)
	m, cmd := press(t, m, ctrlA())
	m, cmd2 := press(t, m, keyRune('c'))
	if got := append(titlesIn(cmd), titlesIn(cmd2)...); len(got) != 0 {
		t.Fatalf("window_title off set titles %q", got)
	}
	if m.windowTitle != "" {
		t.Fatalf("window_title off kept title %q", m.windowTitle)
	}
	if got := titlesIn(m.finish()); len(got) != 0 {
		t.Fatalf("window_title off quit set titles %q", got)
	}
}

func TestWindowTitleSanitizesAgentParts(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m.cur().name = "tab\x07\x1b]2;pwn\x1b\\"
	m.cur().panes[0].name = "ca\x07t\x1b[31m"
	next, _ := m.Update(probeMsg{})
	m = next.(Model)
	want := "bearcub · tab · cat"
	if m.windowTitle != want {
		t.Fatalf("title = %q, want %q", m.windowTitle, want)
	}
	for _, r := range m.windowTitle {
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			t.Fatalf("title %q carries control rune %U", m.windowTitle, r)
		}
	}
}

func TestWindowTitleQuitClears(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	if m.windowTitle == "" {
		t.Fatal("setup: no title was set")
	}
	got := titlesIn(m.finish())
	if len(got) != 1 || got[0] != "" {
		t.Fatalf("quit title cmds = %q, want one empty title", got)
	}
	if m.windowTitle != "" {
		t.Fatalf("title after quit = %q", m.windowTitle)
	}
	_, cmd := update(t, m, probeMsg{})
	if cmd != nil {
		t.Fatal("after quit the title must not be set again")
	}
}

func TestWindowTitleConfigParse(t *testing.T) {
	cases := []struct {
		src  string
		want bool
		err  bool
	}{
		{"", true, false},
		{"mouse = false\n", true, false},
		{"window_title = false\n", false, false},
		{"window_title = true\n", true, false},
		{"window_title = \"no\"\n", true, true},
	}
	for _, c := range cases {
		got, err := WindowTitleFromTOML(c.src)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("WindowTitleFromTOML(%q) = %v, %v; want %v, err=%v", c.src, got, err, c.want, c.err)
		}
	}
}

// TestChildTitleReadIsBounded: a child can set a title of any size. Every
// Update computes the window title, so the agent part must do bounded work:
// paneTitlePart scans at most childTitleScan runes (firstRunes) and keeps at
// most childTitleMax. The check is on bytes allocated, not on time. With the
// cap a read of a 1 MB title allocates about 2 KB; without it, about 21 MB
// (the whole title goes through sanitize). That gap does not depend on load.
func TestChildTitleReadIsBounded(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	id := m.cur().focus
	big := strings.Repeat("ab ", (1<<20)/3)
	m = setChildTitle(t, m, id, big)
	i := m.cur().index(id)
	p := m.cur().panes[i]
	if got := paneTitlePart(p); !strings.HasPrefix(got, "cat: ab ab") || utf8.RuneCountInString(got) > len("cat: ")+childTitleMax {
		t.Fatalf("title part = %q, want the bounded child title after the agent name", got)
	}
	// Bytes allocated per read, averaged over a few reads. The bound is far
	// above the capped cost and far below the uncapped one.
	const reads = 10
	const maxBytesPerRead = 64 << 10
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for n := 0; n < reads; n++ {
		_ = paneTitlePart(p)
	}
	runtime.ReadMemStats(&after)
	if per := (after.TotalAlloc - before.TotalAlloc) / reads; per > maxBytesPerRead {
		t.Fatalf("a read of a 1 MB child title allocated %d bytes, want at most %d: the read works on the whole title", per, maxBytesPerRead)
	}
}

// TestIsWindowTitleMsgMatchesOnlyTheTitleType: any other string message is not
// a window title, and the real one is.
func TestIsWindowTitleMsgMatchesOnlyTheTitleType(t *testing.T) {
	type otherString string
	if !isWindowTitleMsg(tea.SetWindowTitle("x")()) {
		t.Fatal("tea.SetWindowTitle's message is not recognised")
	}
	for _, m := range []tea.Msg{"x", otherString("x"), nil, tea.QuitMsg{}} {
		if isWindowTitleMsg(m) {
			t.Fatalf("%T %v matched as a window title", m, m)
		}
	}
}

// TestHelpersDoNotRunTimers: a tick is not run by the helpers, so they return
// at once even with a long timer; the other commands still run.
func TestHelpersDoNotRunTimers(t *testing.T) {
	start := time.Now()
	long := tea.Tick(time.Hour, func(time.Time) tea.Msg { return "tick" })
	if msgOf(long) != nil {
		t.Fatal("msgOf ran a tick")
	}
	batch := tea.Batch(long, func() tea.Msg { return "ran" })
	if got := msgOf(batch); got != "ran" {
		t.Fatalf("msgOf(batch with a tick) = %v, want the other command's message", got)
	}
	if got := collect(batch); len(got) != 1 || got[0] != "ran" {
		t.Fatalf("collect(batch with a tick) = %v, want [ran]", got)
	}
	if got := titlesIn(tea.Batch(long, tea.SetWindowTitle("t"))); len(got) != 1 || got[0] != "t" {
		t.Fatalf("titlesIn(batch with a tick) = %v, want [t]", got)
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("the helpers took %v: a timer ran", el)
	}
}

// TestWindowTitleChildTitleIsRedacted: an OSC 2 title that carries a token
// must not reach the window title, whatever its position in the cap.
func TestWindowTitleChildTitleIsRedacted(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m = setChildTitle(t, m, 1, "cat sk-ant-api03-FAKEFAKEFAKEFAKEFAKE1234 done")
	if strings.Contains(m.windowTitle, "FAKEFAKE") {
		t.Fatalf("window title leaks the token: %q", m.windowTitle)
	}
	if !strings.Contains(m.windowTitle, "••••") {
		t.Fatalf("window title has no mask: %q", m.windowTitle)
	}
}
