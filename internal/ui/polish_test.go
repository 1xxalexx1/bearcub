//go:build unix

package ui

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/pty"
)

// paneWidths returns the outer width of every pane of the active tab.
func paneWidths(m Model) map[int]int {
	out := map[int]int{}
	for id, r := range m.visibleRects() {
		out[id] = r.W
	}
	return out
}

func TestCtrlAResizeGrowsFocusedPaneAndSyncsPTY(t *testing.T) {
	m := twoCats(t)
	m = prefixed(t, m, 'h') // focus pane 1, the left one
	before := paneWidths(m)[1]
	m, cmd := pressPrefix(t, m, 'L')
	if got := paneWidths(m)[1]; got != before+4 {
		t.Fatalf("pane 1 width = %d after ctrl-a L, want %d (5%% of 80)", got, before+4)
	}
	if cmd == nil {
		t.Fatal("a resize must return the PTY resize command")
	}
	p := m.cur().panes[0]
	if p.cols != before+4-2 {
		t.Fatalf("pane 1 emulator cols = %d, want %d (inner width)", p.cols, before+4-2)
	}
	checkFrame(t, m, 80, 24)
}

func pressPrefix(t *testing.T, m Model, r rune) (Model, tea.Cmd) {
	t.Helper()
	m, _ = press(t, m, ctrlA())
	return press(t, m, keyRune(r))
}

func TestCtrlAResizeAtEdgeIsNoOp(t *testing.T) {
	m := twoCats(t) // pane 2 is focused and on the right edge
	before := paneWidths(m)
	m, _ = pressPrefix(t, m, 'L')
	if got := paneWidths(m); got[1] != before[1] || got[2] != before[2] {
		t.Fatalf("growing right from the right edge changed the layout: %v -> %v", before, got)
	}
}

func TestCtrlAEqualiseRestoresEvenSplit(t *testing.T) {
	m := twoCats(t)
	m = prefixed(t, m, 'h')
	m, _ = pressPrefix(t, m, 'L')
	m, _ = pressPrefix(t, m, 'L')
	m, _ = pressPrefix(t, m, '=')
	if got := paneWidths(m); got[1] != 40 || got[2] != 41 {
		t.Fatalf("after ctrl-a = the widths are %v, want 40 and 41 (shared column)", got)
	}
}

func TestResizeRefusedWhileZoomed(t *testing.T) {
	m := twoCats(t)
	m = prefixed(t, m, 'h')
	m = prefixed(t, m, 'z')
	before := m.cur().root
	m, _ = pressPrefix(t, m, 'L')
	if m.cur().root != before {
		t.Fatal("resize while zoomed must not change the tree")
	}
	if !strings.Contains(m.notice, "unzoom") {
		t.Fatalf("notice = %q, want a hint to unzoom", m.notice)
	}
}

func TestResizeRatioIsSavedAndRestored(t *testing.T) {
	m := twoCats(t)
	m = prefixed(t, m, 'h')
	m, _ = pressPrefix(t, m, 'L')
	ws := m.snapshot()
	if ws == nil || len(ws.Tabs) != 1 {
		t.Fatal("snapshot has no tab")
	}
	ratio := ws.Tabs[0].Root.Ratio
	if ratio <= 0.5 || ratio >= 0.6 {
		t.Fatalf("saved ratio = %v, want the moved divider (about 0.55)", ratio)
	}
	restored := New(stubDetector{}).WithWorkspace("", "/tmp", ws)
	if got := restored.cur().root.Ratio; got != ratio {
		t.Fatalf("restored ratio = %v, want %v", got, ratio)
	}
}

func TestPaletteRunsResizeAndMouseCommands(t *testing.T) {
	m := twoCats(t)
	m = prefixed(t, m, 'h')
	before := paneWidths(m)[1]
	var names []string
	for _, c := range staticCommands() {
		names = append(names, c.name)
	}
	for _, want := range []string{"resize: grow left", "resize: grow right", "resize: grow up", "resize: grow down", "resize: equalise splits", "toggle mouse"} {
		if !contains(names, want) {
			t.Fatalf("palette has no %q entry", want)
		}
	}
	for _, c := range staticCommands() {
		if c.name == "resize: grow right" {
			next, _ := c.run(m)
			if got := paneWidths(next)[1]; got != before+4 {
				t.Fatalf("palette resize grow right: pane 1 width %d, want %d", got, before+4)
			}
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// tabsModel returns a model with n picker tabs, the last one active.
func tabsModel(t *testing.T, n int) Model {
	t.Helper()
	m := detectModel(catAgents)
	for i := 1; i < n; i++ {
		m = prefixed(t, m, 'c')
	}
	return m
}

func TestTabBarScrollsKeepingActiveVisible(t *testing.T) {
	const w = 60
	m := tabsModel(t, 12)
	for active := 0; active < 12; active++ {
		m.active = active
		bar := ansi.Strip(tabBar(m, w))
		if got := lipgloss.Width(bar); got != w {
			t.Fatalf("active %d: bar is %d cells, want %d: %q", active, got, w, bar)
		}
		label := fmt.Sprintf(" %d:tab %d ", active+1, active+1)
		if !strings.Contains(bar, label) {
			t.Fatalf("active %d: label %q not visible in %q", active, label, bar)
		}
		hiddenLeft := !strings.Contains(bar, " 1:")
		hiddenRight := !strings.Contains(bar, " 12:")
		if hiddenLeft != strings.Contains(bar, "‹") {
			t.Fatalf("active %d: left marker present=%v, want %v: %q", active, strings.Contains(bar, "‹"), hiddenLeft, bar)
		}
		if hiddenRight != strings.Contains(bar, "›") {
			t.Fatalf("active %d: right marker present=%v, want %v: %q", active, strings.Contains(bar, "›"), hiddenRight, bar)
		}
	}
}

func TestTabBarMarkersColourHiddenFlags(t *testing.T) {
	withTrueColor(t)
	m := tabsModel(t, 12)
	m.active = 11
	// Tab 1 (hidden on the left) waits for a permission answer.
	m.tabs[0].panes[0] = pane{id: m.tabs[0].panes[0].id, kind: kindChat, chat: newChatState(m.theme)}
	m.tabs[0].panes[0].chat.perms = []acp.PermissionRequest{{}}
	bar := tabBar(m, 60)
	if !strings.Contains(bar, m.theme.TabFlag.Render("‹")) {
		t.Fatalf("left marker must use the waiting colour when a hidden tab waits:\n%q", bar)
	}
	if strings.Contains(bar, m.theme.TabInactive.Render("‹")) {
		t.Fatal("left marker must not use the plain colour when a hidden tab waits")
	}
}

func TestTabBarNarrowWidthsKeepFrameExact(t *testing.T) {
	for _, w := range []int{1, 2, 3, 5, 8, 12, 20, 40} {
		for active := 0; active < 12; active += 5 {
			m := tabsModel(t, 12)
			m.active = active
			m.width, m.height = w, 6
			bar := tabBar(m, w)
			if got := lipgloss.Width(bar); got != w {
				t.Fatalf("width %d active %d: bar is %d cells", w, active, got)
			}
			checkFrame(t, m, w, 6)
		}
	}
}

func TestTabBarWideActiveTabIsCutWithoutMarkers(t *testing.T) {
	m := tabsModel(t, 3)
	m.tabs[2].name = strings.Repeat("x", 30)
	m.active = 2
	bar := ansi.Strip(tabBar(m, 12))
	if strings.Contains(bar, "‹") || strings.Contains(bar, "›") {
		t.Fatalf("a wider active tab gets no markers: %q", bar)
	}
	if lipgloss.Width(bar) != 12 {
		t.Fatalf("bar width %d, want 12", lipgloss.Width(bar))
	}
}

func TestTabClickSwitchesTab(t *testing.T) {
	m := tabsModel(t, 3)
	m.active = 2
	// Tab 1's label " 1:tab 1 " starts at column 0.
	next, _ := m.Update(tea.MouseMsg{X: 2, Y: 0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = next.(Model)
	if m.active != 0 {
		t.Fatalf("click on tab 1 left active = %d", m.active)
	}
	// Clicking the empty space after the last tab does nothing.
	next, _ = m.Update(tea.MouseMsg{X: 79, Y: 0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if next.(Model).active != 0 {
		t.Fatal("click past the tabs must not change tab")
	}
}

func TestTabAtFollowsScrolledBar(t *testing.T) {
	m := tabsModel(t, 12)
	m.active = 11
	l := tabBarLayout(m, 60)
	x := 0
	if l.marks && l.first > 0 {
		x = 1
	}
	i, ok := tabAt(m, 60, x)
	if !ok || i != l.first {
		t.Fatalf("tabAt first cell = %d, %v; want tab %d", i, ok, l.first)
	}
	if l.first > 0 {
		if _, ok := tabAt(m, 60, 0); ok {
			t.Fatal("the left marker cell must not select a tab")
		}
	}
}

// mouseClick is a left press on screen cell (x, y).
func mouseClick(x, y int) tea.MouseMsg {
	return tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}
}

func wheel(x, y int, up bool) tea.MouseMsg {
	b := tea.MouseButtonWheelDown
	if up {
		b = tea.MouseButtonWheelUp
	}
	return tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: b}
}

// paneCentre is a screen cell inside pane id (tab bar on row 0).
func paneCentre(m Model, id int) (int, int) {
	r := m.visibleRects()[id]
	return r.X + r.W/2, 1 + r.Y + r.H/2
}

func send(t *testing.T, m Model, msg tea.Msg) Model {
	t.Helper()
	next, _ := m.Update(msg)
	return next.(Model)
}

func TestClickFocusesPaneUnderPointer(t *testing.T) {
	m := twoCats(t) // pane 2 focused
	x, y := paneCentre(m, 1)
	m = send(t, m, mouseClick(x, y))
	if m.cur().focus != 1 {
		t.Fatalf("click on pane 1 left focus on %d", m.cur().focus)
	}
	checkFrame(t, m, 80, 24)
}

func TestMouseOffIgnoresEverything(t *testing.T) {
	m := twoCats(t)
	m.mouse = false
	x, y := paneCentre(m, 1)
	m = send(t, m, mouseClick(x, y))
	if m.cur().focus != 2 {
		t.Fatal("with mouse off a click must not change focus")
	}
}

func TestWheelScrollsChatTranscript(t *testing.T) {
	m := detectModel(catAgents)
	m.tabs[0].panes[0] = pane{id: 1, kind: kindChat, chat: newChatState(m.theme), cols: 78, rows: 22}
	x, y := paneCentre(m, 1)
	m = send(t, m, wheel(x, y, true))
	if got := m.cur().panes[0].chat.scroll; got != mouseWheelLines {
		t.Fatalf("wheel up scroll = %d, want %d", got, mouseWheelLines)
	}
	m = send(t, m, wheel(x, y, false))
	m = send(t, m, wheel(x, y, false))
	if got := m.cur().panes[0].chat.scroll; got != 0 {
		t.Fatalf("wheel down past the bottom scroll = %d, want 0", got)
	}
}

func TestWheelMovesPickerCursor(t *testing.T) {
	list := []agents.Agent{
		{Name: "cat", Binary: "cat", Path: "/bin/cat", Found: true},
		{Name: "cat2", Binary: "cat", Path: "/bin/cat", Found: true},
	}
	m := detectModel(list)
	x, y := paneCentre(m, 1)
	m = send(t, m, wheel(x, y, false))
	if got := selIndex(m); got != 1 {
		t.Fatalf("wheel down in picker cursor = %d, want 1", got)
	}
	m = send(t, m, wheel(x, y, true))
	if got := selIndex(m); got != 0 {
		t.Fatalf("wheel up in picker cursor = %d, want 0", got)
	}
}

// rawCat starts `cat -v` on a raw PTY, so each byte the UI writes reaches the
// child at once and cat shows it escaped. It waits until stty has run.
func rawCat(t *testing.T) func(path, dir string, args []string, env []string, cols, rows int) (*pty.Session, error) {
	return func(path, dir string, args []string, env []string, cols, rows int) (*pty.Session, error) {
		cmd := exec.Command("/bin/sh", "-c", "stty raw -echo; printf READY; exec cat -v")
		s, err := pty.StartCmd(cmd, cols, rows)
		if err != nil {
			return nil, err
		}
		if got := readUntil(t, s, "READY", 5*time.Second); !strings.Contains(got, "READY") {
			t.Fatalf("raw child did not start: %q", got)
		}
		return s, nil
	}
}

// childOutput is everything a test child printed so far. One reader goroutine
// per session pulls its events, so a read that times out loses nothing.
type childOutput struct {
	ch   chan pty.Event
	text strings.Builder
}

var childOutputs = map[*pty.Session]*childOutput{}

func outputOf(s *pty.Session) *childOutput {
	if o, ok := childOutputs[s]; ok {
		return o
	}
	o := &childOutput{ch: make(chan pty.Event, 256)}
	childOutputs[s] = o
	go func() {
		for {
			ev, ok := s.Next()
			if !ok {
				close(o.ch)
				return
			}
			o.ch <- ev
		}
	}()
	return o
}

// readUntil waits up to d for want to appear in the child's output. It returns
// all output so far, whether or not want arrived.
func readUntil(t *testing.T, s *pty.Session, want string, d time.Duration) string {
	t.Helper()
	o := outputOf(s)
	deadline := time.After(d)
	for !strings.Contains(o.text.String(), want) {
		select {
		case ev, ok := <-o.ch:
			if !ok {
				return o.text.String()
			}
			o.text.Write(ev.Data)
		case <-deadline:
			return o.text.String()
		}
	}
	return o.text.String()
}

// rawCatModel returns a model with one raw cat child in pane 1, mouse mode on
// in the child when mouse is true.
func rawCatModel(t *testing.T, mouseMode string) (Model, *pty.Session) {
	t.Helper()
	m := detectModel(catAgents)
	m.startPTY = rawCat(t)
	m = launch(t, m)
	s := m.cur().panes[0].session
	if mouseMode != "" {
		s.Emulator().Write([]byte(mouseMode))
	}
	return m, s
}

func TestMouseClickForwardedToChildInSGRMode(t *testing.T) {
	m, s := rawCatModel(t, "\x1b[?1000h\x1b[?1006h")
	// The pane fills the screen: its content starts at column 1, row 2.
	m = send(t, m, mouseClick(5, 4))
	got := readUntil(t, s, "^[[<0;5;3M", 3*time.Second)
	if !strings.Contains(got, "^[[<0;5;3M") {
		t.Fatalf("child did not receive the SGR press at pane (4,2): %q", got)
	}
	if m.cur().focus != 1 {
		t.Fatal("a forwarded click must not change focus")
	}
	checkFrame(t, m, 80, 24)
}

func TestMouseNotForwardedWhenChildHasNoMouseMode(t *testing.T) {
	m, s := rawCatModel(t, "")
	m = send(t, m, mouseClick(5, 4))
	// A key after the click shows the child's input in order: if the click
	// had been forwarded it would arrive before the z.
	m = send(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("z")})
	got := readUntil(t, s, "z", 3*time.Second)
	if strings.Contains(got, "^[[<") || !strings.Contains(got, "z") {
		t.Fatalf("child without mouse mode got %q", got)
	}
}

func TestMouseOnUnfocusedPaneFocusesInsteadOfForwarding(t *testing.T) {
	m := detectModel(catAgents)
	m.startPTY = rawCat(t)
	m = launch(t, m)
	m = prefixed(t, m, '|')
	m = launch(t, m)
	first := m.cur().panes[0].session
	first.Emulator().Write([]byte("\x1b[?1000h\x1b[?1006h"))
	// Pane 2 is focused. A click on pane 1 focuses it and is not sent to either child.
	x, y := paneCentre(m, 1)
	m = send(t, m, mouseClick(x, y))
	if m.cur().focus != 1 {
		t.Fatalf("click on unfocused pane 1 focus = %d, want 1", m.cur().focus)
	}
	got := readUntil(t, first, "^[[<", 1*time.Second)
	if strings.Contains(got, "^[[<") {
		t.Fatalf("click on an unfocused pane reached its child: %q", got)
	}
	// Now pane 1 is focused and its child has mouse mode: the next click goes to it.
	x, y = paneCentre(m, 1)
	m = send(t, m, mouseClick(x, y))
	if got := readUntil(t, first, "^[[<0;", 3*time.Second); !strings.Contains(got, "^[[<0;") {
		t.Fatalf("click on the focused pane did not reach its child: %q", got)
	}
}

func TestToggleMouseCommandSwitchesCapture(t *testing.T) {
	m := detectModel(catAgents)
	if !m.MouseOn() {
		t.Fatal("mouse capture must default to on")
	}
	next, cmd := m.toggleMouse()
	if next.MouseOn() || cmd == nil {
		t.Fatal("toggle must turn capture off and return the disable command")
	}
	if _, ok := cmd().(tea.Msg); !ok {
		t.Fatal("disable command returned nothing")
	}
	next2, _ := next.toggleMouse()
	if !next2.MouseOn() {
		t.Fatal("second toggle must turn capture back on")
	}
}

func TestMouseConfigParsing(t *testing.T) {
	cases := []struct {
		src  string
		want bool
		err  bool
	}{
		{"", true, false},
		{"mouse = false\n", false, false},
		{"theme = \"light\"\nmouse = true\n", true, false},
		{"mouse = \"no\"\n", true, true},
	}
	for _, c := range cases {
		got, err := MouseFromTOML(c.src)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("MouseFromTOML(%q) = %v, %v; want %v, err %v", c.src, got, err, c.want, c.err)
		}
	}
}

// Frames stay exactly W x H through a resize and a tab bar at a small size.
func TestFrameStaysExactAfterResizeAndNarrowTabs(t *testing.T) {
	m := twoCats(t)
	m = prefixed(t, m, 'h')
	m, _ = pressPrefix(t, m, 'L')
	m = sized(m, 30, 10)
	checkFrame(t, m, 30, 10)
	m = sized(m, 3, 3)
	checkFrame(t, m, 3, 3)
}
