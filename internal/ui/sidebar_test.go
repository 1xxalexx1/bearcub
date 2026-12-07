//go:build unix

package ui

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
)

// sidebarModel is a 120x30 model with the sidebar on, a workspace named "proj"
// and one tab running cat.
func sidebarModel(t *testing.T) Model {
	t.Helper()
	m := detectModel(catAgents)
	m = sized(m, 120, 30)
	// The workspace directory must exist: tabs start their children in it.
	m.cwd = filepath.Join(t.TempDir(), "proj")
	if err := os.Mkdir(m.cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	m.sidebar = true
	m = launch(t, m)
	return m
}

// sideLines returns the sidebar column of the view, one string per row, with the
// border and colour stripped.
func sideLines(t *testing.T, m Model) []string {
	t.Helper()
	view := checkFrame(t, m, m.width, m.height)
	var out []string
	for _, l := range strings.Split(view, "\n")[:m.height-1] {
		out = append(out, ansi.Strip(ansi.Truncate(l, m.sideCols(), "")))
	}
	return out
}

func hasLine(lines []string, want string) bool {
	for _, l := range lines {
		if strings.Contains(l, want) {
			return true
		}
	}
	return false
}

func TestSidebarToggleKeyAndPalette(t *testing.T) {
	m := sidebarModel(t)
	if m.sideCols() != 24 {
		t.Fatalf("sideCols = %d, want 24", m.sideCols())
	}
	if got := m.bounds().W; got != 96 {
		t.Fatalf("pane area = %d columns, want 96", got)
	}
	m = prefixed(t, m, 's')
	if m.sideCols() != 0 || m.bounds().W != 120 {
		t.Fatalf("ctrl-a s should hide the sidebar: cols %d, pane area %d", m.sideCols(), m.bounds().W)
	}
	m = prefixed(t, m, 's')
	if m.sideCols() != 24 {
		t.Fatal("ctrl-a s should show the sidebar again")
	}
	// The palette runs the same toggle.
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune(':'))
	for _, r := range "toggle sidebar" {
		m, _ = press(t, m, keyRune(r))
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.sidebar {
		t.Fatal("the palette toggle should hide the sidebar")
	}
}

func TestSidebarConfigFromTOML(t *testing.T) {
	cases := []struct {
		src   string
		on    bool
		width int
		err   bool
	}{
		{"", false, 24, false},
		{"sidebar = true\n", true, 24, false},
		{"sidebar = true\nsidebar_width = 100\n", true, 40, false},
		{"sidebar_width = 3\n", false, 16, false},
		{"sidebar_width = 30\n", false, 30, false},
		{"sidebar = \"yes\"\n", false, 24, true},
		{"sidebar_width = \"wide\"\n", false, 24, true},
		{"sidebar = [\n", false, 24, true},
	}
	for _, c := range cases {
		on, w, err := SidebarFromTOML(c.src)
		if (err != nil) != c.err || on != c.on || w != c.width {
			t.Errorf("SidebarFromTOML(%q) = %v, %d, %v; want %v, %d, err=%v", c.src, on, w, err, c.on, c.width, c.err)
		}
	}
}

func TestSidebarAutoHidesNarrowWindowWithOneNotice(t *testing.T) {
	m := sidebarModel(t)
	m = sized(m, 69, 20)
	if m.sideCols() != 0 || m.bounds().W != 69 {
		t.Fatalf("69 columns: sidebar %d, pane area %d; want hidden and 69", m.sideCols(), m.bounds().W)
	}
	if !strings.Contains(m.notice, "sidebar hidden") {
		t.Fatalf("notice = %q, want the auto-hide notice", m.notice)
	}
	m = sized(m, 68, 20) // the notice is not repeated while it stays narrow
	m.notice = ""
	m = sized(m, 67, 20)
	if m.notice != "" {
		t.Fatalf("notice repeated: %q", m.notice)
	}
	m = sized(m, 70, 20)
	if m.sideCols() != 24 {
		t.Fatalf("70 columns: sidebar %d, want 24", m.sideCols())
	}
}

func TestSidebarFramesAreExact(t *testing.T) {
	m := sidebarModel(t)
	m = prefixed(t, m, 'c') // a second tab
	for _, sz := range [][2]int{{120, 30}, {70, 20}, {69, 20}, {30, 10}, {70, 3}, {70, 1}, {16, 2}} {
		m = sized(m, sz[0], sz[1])
		checkFrame(t, m, sz[0], sz[1])
	}
	m = sized(m, 120, 30)
	lines := sideLines(t, m)
	for _, want := range []string{"proj", "1 cat", "● cat", "pty · running", "2 tab 2"} {
		if !hasLine(lines, want) {
			t.Errorf("sidebar lacks %q:\n%s", want, strings.Join(lines, "\n"))
		}
	}
}

func TestSidebarRowsReflectStateAndAttention(t *testing.T) {
	m := sidebarModel(t)
	m = prefixed(t, m, 'c') // tab 2 is active, so tab 1 is in the background
	id := m.tabs[0].panes[0].id
	m = send(t, m, exitMsg{pane: id, sess: m.tabs[0].panes[0].sess, code: 3})
	lines := sideLines(t, m)
	if !hasLine(lines, "exited 3") {
		t.Fatalf("exited pane not shown:\n%s", strings.Join(lines, "\n"))
	}
	if !hasLine(lines, "● cat *") {
		t.Fatalf("unseen error pane not marked:\n%s", strings.Join(lines, "\n"))
	}
	// Looking at the pane clears the mark.
	m = prefixed(t, m, 'p')
	if lines = sideLines(t, m); hasLine(lines, " *") {
		t.Fatalf("mark stayed after the pane was seen:\n%s", strings.Join(lines, "\n"))
	}
}

// targetLine is the first sidebar line of the row for tab ti and pane id (0 for the tab row).
func targetLine(t *testing.T, m Model, ti, id int) int {
	t.Helper()
	sv := buildSide(m, m.sideCols()-1, m.sideHeight())
	for y, o := range sv.owner {
		r := sv.rows[o]
		if r.tab == ti && r.pane == id && r.target >= 0 && y >= sv.start {
			return y
		}
	}
	t.Fatalf("no sidebar row for tab %d pane %d", ti, id)
	return -1
}

func TestSidebarEnterJumpsAndEscReturns(t *testing.T) {
	m := sidebarModel(t)
	m = prefixed(t, m, 'c') // tab 2, a picker, active
	m = prefixed(t, m, 'S')
	if !m.sideFocus {
		t.Fatal("ctrl-a S should focus the sidebar")
	}
	m = press2(t, m, keyRune('k'))
	m = press2(t, m, keyRune('k')) // tab 1's pane
	m = press2(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.sideFocus || m.active != 1 {
		t.Fatalf("esc should return to the panes on tab 2: focus %v, active %d", m.sideFocus, m.active)
	}
	m = prefixed(t, m, 'S')
	for range 2 {
		m = press2(t, m, keyRune('k'))
	}
	m = press2(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.sideFocus || m.active != 0 || m.cur().focus != m.cur().panes[0].id {
		t.Fatalf("enter should jump to tab 1's pane: focus %v, active %d", m.sideFocus, m.active)
	}
}

// press2 is press that keeps the value type.
func press2(t *testing.T, m Model, k tea.KeyMsg) Model {
	t.Helper()
	m, _ = press(t, m, k)
	return m
}

func TestSidebarClickJumps(t *testing.T) {
	m := sidebarModel(t)
	m = prefixed(t, m, 'c')
	id := m.tabs[0].panes[0].id
	y := targetLine(t, m, 0, id)
	m = send(t, m, mouseClick(2, y))
	if m.active != 0 || m.cur().focus != id || m.sideFocus {
		t.Fatalf("click should jump to tab 1's pane: active %d, focus %d", m.active, m.cur().focus)
	}
	// A click on a pane's right side, outside the sidebar, is the pane's own click.
	m = send(t, m, mouseClick(40, 3))
	if m.active != 0 {
		t.Fatal("a click in the pane area must not change tabs")
	}
}

func TestSidebarWheelScrolls(t *testing.T) {
	m := sidebarModel(t)
	for range 8 {
		m = prefixed(t, m, 'c')
	}
	m = sized(m, 120, 12) // fewer lines than rows
	m = send(t, m, wheel(2, 3, false))
	if m.sideOff == 0 {
		t.Fatal("wheel down should scroll the sidebar")
	}
	m = send(t, m, wheel(2, 3, true))
	m = send(t, m, wheel(2, 3, true))
	if m.sideOff != 0 {
		t.Fatalf("wheel up should return to the top, offset %d", m.sideOff)
	}
}

func TestSidebarCloseAsksForRunningPane(t *testing.T) {
	m := sidebarModel(t)
	m = prefixed(t, m, '|') // two panes: cat and a picker
	m = prefixed(t, m, 'S') // the cursor starts on the new picker
	m = press2(t, m, keyRune('k'))
	if n := len(m.cur().panes); n != 2 {
		t.Fatalf("setup: %d panes", n)
	}
	cat := m.cur().panes[0]
	m = press2(t, m, keyRune('x'))
	if m.sideConfirm.pane == 0 || !strings.Contains(m.activeQuestion(), "running pane") {
		t.Fatalf("x on a running pane should ask first: confirm %+v, question %q", m.sideConfirm, m.activeQuestion())
	}
	if len(m.cur().panes) != 2 || !m.cur().panes[0].running() {
		t.Fatal("the pane must stay open until y")
	}
	m = press2(t, m, keyRune('n'))
	if m.sideConfirm.pane != 0 || len(m.cur().panes) != 2 {
		t.Fatal("any key other than y cancels the close")
	}
	m = press2(t, m, keyRune('x'))
	m, cmd := press(t, m, keyRune('y'))
	if len(m.cur().panes) != 1 || m.cur().panes[0].id == cat.id {
		t.Fatalf("y should close the cat pane, panes left: %d", len(m.cur().panes))
	}
	if cmd == nil {
		t.Fatal("closing a running pane must return its stop command")
	}
}

func TestSidebarCloseIdlePaneWithoutAsking(t *testing.T) {
	m := sidebarModel(t)
	m = prefixed(t, m, 'c')
	m = prefixed(t, m, '|') // tab 2: two pickers
	m = prefixed(t, m, 'S') // the cursor starts on the focused, idle picker
	n := len(m.cur().panes)
	m = press2(t, m, keyRune('x'))
	if m.sideConfirm.pane != 0 || len(m.cur().panes) != n-1 {
		t.Fatalf("an idle pane closes at once: panes %d, confirm %+v", len(m.cur().panes), m.sideConfirm)
	}
}

func TestSidebarRenameKey(t *testing.T) {
	m := sidebarModel(t)
	m = prefixed(t, m, 'S')
	m = press2(t, m, keyRune('r'))
	if !m.renaming {
		t.Fatal("r in the sidebar should open the rename prompt for the tab")
	}
	m = press2(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.cur().name != "cat" {
		t.Fatalf("rename cancelled, name = %q", m.cur().name)
	}
}

func TestSidebarPTYSizesFollowTheColumn(t *testing.T) {
	m := detectModel(catAgents)
	m = sized(m, 120, 30)
	m = launch(t, m)
	p := m.cur().panes[0]
	if p.cols != 118 {
		t.Fatalf("without the sidebar: cols %d, want 118", p.cols)
	}
	m = prefixed(t, m, 's')
	p = m.cur().panes[0]
	if p.cols != 94 || p.rows != 26 {
		t.Fatalf("with the sidebar: child %dx%d, want 94x26", p.cols, p.rows)
	}
	m = prefixed(t, m, 's')
	if p = m.cur().panes[0]; p.cols != 118 {
		t.Fatalf("after hiding again: cols %d, want 118", p.cols)
	}
}

// TestSidebarPTYWinsizeReachesChild checks the window size the child really
// gets: a shell prints stty size after each SIGWINCH.
func TestSidebarPTYWinsizeReachesChild(t *testing.T) {
	sh := []agents.Agent{{Name: "sh", Binary: "sh", Path: "/bin/sh", Found: true}}
	m := detectModel(sh)
	m = sized(m, 120, 30)
	m = launch(t, m)
	s := m.cur().panes[0].session
	m, cmd := pressPrefix(t, m, 's')
	runCmds(cmd) // the PTY resize the toggle returns
	s.Input([]byte("stty size\n"))
	if got := readUntil(t, s, "26 94", 5*time.Second); !strings.Contains(got, "26 94") {
		t.Fatalf("child saw %q, want rows 26 and columns 94", got)
	}
}

// runCmds runs cmd and every command in its batch, for their side effects.
func runCmds(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	if batch, ok := cmd().(tea.BatchMsg); ok {
		for _, c := range batch {
			runCmds(c)
		}
	}
}

func TestSidebarMonoThemeHasNoColour(t *testing.T) {
	m := sidebarModel(t)
	m = prefixed(t, m, 'c')
	m = m.applyTheme(themeMono)
	colour := regexp.MustCompile(`\x1b\[(?:[0-9;]*;)?(?:3[0-7]|4[0-7]|9[0-7]|10[0-7]|38|48)[;m]`)
	if colour.MatchString(m.View()) {
		t.Fatalf("mono theme wrote a colour code: %q", m.View())
	}
}

func TestSidebarContentCacheReusesLines(t *testing.T) {
	m := sidebarModel(t)
	a := buildSide(m, 23, 29).lines
	b := buildSide(m, 23, 29).lines
	if len(a) == 0 || &a[0] != &b[0] {
		t.Fatal("unchanged state should reuse the cached lines")
	}
	m = prefixed(t, m, 'c')
	if c := buildSide(m, 23, 29).lines; len(c) == len(a) {
		t.Fatalf("a new tab should change the lines: %d", len(c))
	}
}

func TestSidebarCloseConfirmDoesNotSurviveLeavingSidebar(t *testing.T) {
	m := sidebarModel(t)
	m = prefixed(t, m, '|') // two panes: cat and a picker
	m = prefixed(t, m, 'S')
	m = press2(t, m, keyRune('k'))
	cat := m.cur().panes[0]
	m = press2(t, m, keyRune('x'))
	if m.sideConfirm.pane == 0 {
		t.Fatal("setup: x on a running pane should ask first")
	}
	// Leave the sidebar with ctrl-a, come back with ctrl-a S, then y.
	m = prefixed(t, m, 'z')
	m = prefixed(t, m, 'S')
	m, _ = press(t, m, keyRune('y'))
	if m.sideConfirm.pane != 0 {
		t.Fatal("the stale confirm survived leaving the sidebar")
	}
	if len(m.cur().panes) != 2 || !m.cur().panes[0].running() || m.cur().panes[0].id != cat.id {
		t.Fatalf("y after re-entering the sidebar closed a pane: %d panes left", len(m.cur().panes))
	}
}

func TestSidebarCloseConfirmDropsWhenPaneStopped(t *testing.T) {
	m := sidebarModel(t)
	m = prefixed(t, m, '|')
	m = prefixed(t, m, 'S')
	m = press2(t, m, keyRune('k'))
	m = press2(t, m, keyRune('x'))
	if m.sideConfirm.pane == 0 {
		t.Fatal("setup: x on a running pane should ask first")
	}
	// The target exits while the question is open: y must not close it.
	p := m.cur().panes[0]
	next, _ := m.Update(exitMsg{pane: p.id, sess: p.sess, code: 0})
	m = next.(Model)
	m = press2(t, m, keyRune('y'))
	if len(m.cur().panes) != 2 {
		t.Fatalf("y closed a pane whose question was stale: %d panes", len(m.cur().panes))
	}
}

func TestShortPath(t *testing.T) {
	t.Setenv("HOME", "/home/alex")
	long := "/tmp/claude-1000/-home-alex-coding-bearcub/9b79c155/scratchpad/e2e"
	cases := []struct {
		name  string
		path  string
		width int
		want  string
	}{
		{"short unchanged", "/tmp/x", 30, "/tmp/x"},
		{"home shortened", "/home/alex/coding/bearcub", 30, "~/coding/bearcub"},
		{"home itself", "/home/alex", 30, "~"},
		{"home prefix only at a separator", "/home/alexandra/x", 30, "/home/alexandra/x"},
		{"long keeps last two elements", long, 16, "…/scratchpad/e2e"},
		{"long, more room", long, 26, "…/9b79c155/scratchpad/e2e"},
		{"last element too wide for a separator tail", "/a/b/verylongname", 6, "…gname"},
		{"wide CJK, runes whole", "/data/中文/项目/很长的名字", 7, "…的名字"},
		{"wide CJK, separator tail", "/data/中文/项目/很长的名字", 13, "…/很长的名字"},
		{"width 1", long, 1, "…"},
		{"width 2", long, 2, "…e"},
		{"width 3", long, 3, "…2e"},
		{"width 0", long, 0, ""},
		{"negative width", long, -4, ""},
		{"empty", "", 10, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := shortPath(c.path, c.width); got != c.want {
				t.Fatalf("shortPath(%q, %d) = %q, want %q", c.path, c.width, got, c.want)
			}
		})
	}
	for _, p := range []string{long, "/data/中文/项目/很长的名字", "/a/b/c", "~/x/y"} {
		for w := 0; w <= 40; w++ {
			got := shortPath(p, w)
			if gw := ansi.StringWidth(got); gw > w {
				t.Errorf("shortPath(%q, %d) = %q is %d cells", p, w, got, gw)
			}
		}
	}
}

func TestSidebarLongTabDirShowsTail(t *testing.T) {
	m := sidebarModel(t)
	m.tabs[0].dir = "/var/lib/very/long/directory/path/scratchpad/e2e"
	m = sized(m, 120, 30)
	checkFrame(t, m, 120, 30)
	lines := sideLines(t, m)
	if !hasLine(lines, "  …/path/scratchpad/e2e") {
		t.Fatalf("sidebar lacks the tail of the tab directory:\n%s", strings.Join(lines, "\n"))
	}
}
