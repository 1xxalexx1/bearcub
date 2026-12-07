//go:build unix

package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
)

// checkFrame fails unless the view is exactly h lines, each exactly w cells.
func checkFrame(t *testing.T, m Model, w, h int) string {
	t.Helper()
	view := m.View()
	lines := strings.Split(view, "\n")
	if len(lines) != h {
		t.Fatalf("view has %d lines, want %d:\n%s", len(lines), h, view)
	}
	for i, l := range lines {
		if got := lipgloss.Width(l); got != w {
			t.Fatalf("line %d is %d cells, want %d: %q\n%s", i, got, w, ansi.Strip(l), view)
		}
	}
	return view
}

func TestViewIsExactWindowSizeForSeveralLayouts(t *testing.T) {
	// Real sessions, so panes hold emulator output as well as pickers.
	m := detectModel(catAgents)
	m = launch(t, m) // 1: cat
	m = prefixed(t, m, '|')
	m = launch(t, m) // 2: cat
	m = prefixed(t, m, '-')
	m = launch(t, m) // 3: cat, below 2
	m = prefixed(t, m, 'h')
	m = prefixed(t, m, '-') // 4: picker, below 1

	// Wide output in a narrow pane must be clipped, not wrap the frame.
	next, _ := m.Update(outputMsg{pane: 1, sess: m.cur().panes[0].sess, data: []byte(strings.Repeat("w", 300) + "\r\n")})
	m = next.(Model)

	m = sized(m, 140, 40)
	checkFrame(t, m, 140, 40)

	m = sized(m, 110, 30)
	checkFrame(t, m, 110, 30)

	m = prefixed(t, m, 'z')
	checkFrame(t, m, 110, 30)
	m = prefixed(t, m, 'z')

	m = sized(m, 17, 9)
	checkFrame(t, m, 17, 9)
}

func TestViewIsExactWithOnlyOnePicker(t *testing.T) {
	checkFrame(t, detectModel(catAgents), 80, 24)
	checkFrame(t, sized(detectModel(nil), 12, 6), 12, 6)
	checkFrame(t, sized(New(stubDetector{}), 60, 4), 60, 4)
}

func TestVerticalSplitDrawsOneSharedBorder(t *testing.T) {
	m := prefixed(t, detectModel(catAgents), '|')
	view := checkFrame(t, m, 80, 24)
	lines := strings.Split(view, "\n")
	// Line 0 is the tab bar; the pane area starts on line 1.
	if !strings.Contains(lines[1], "┬") {
		t.Fatalf("top border should join the two panes with ┬:\n%s", view)
	}
	if !strings.Contains(lines[22], "┴") {
		t.Fatalf("bottom border should join the two panes with ┴:\n%s", view)
	}
	if strings.Count(lines[1], "┬") != 1 {
		t.Fatalf("expected exactly one shared column, top border %q", ansi.Strip(lines[1]))
	}
}

func TestPaneTitlesAndStatusLine(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m = prefixed(t, m, '|')
	view := checkFrame(t, m, 80, 24)
	for _, want := range []string{"cat · running", "pick an agent", "ctrl-a then: | side · - stacked", "q quit"} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}
}

func TestExitedPaneShowsCodeAndHint(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	next, _ := m.Update(exitMsg{pane: 1, sess: m.cur().panes[0].sess, code: 2})
	view := checkFrame(t, next.(Model), 80, 24)
	if !strings.Contains(view, "cat · exited (code 2)") || !strings.Contains(view, "enter: pick another agent") {
		t.Fatalf("exited pane not labelled:\n%s", view)
	}
}

func TestStatusLineShowsNoticeAndStaysExact(t *testing.T) {
	m := sized(detectModel(catAgents), 10, 5)
	m = prefixed(t, m, '-')
	view := checkFrame(t, m, 10, 5)
	if !strings.Contains(ansi.Strip(view), "no room") {
		t.Fatalf("notice not shown:\n%s", view)
	}
}

func TestZoomedViewShowsOnlyFocusedPane(t *testing.T) {
	m := prefixed(t, detectModel(catAgents), '|')
	m = prefixed(t, m, 'z')
	view := checkFrame(t, m, 80, 24)
	if strings.Contains(view, "┬") {
		t.Fatal("zoomed view must not draw the split border")
	}
	if !strings.Contains(view, "pick an agent") {
		t.Fatal("the focused pane must still be drawn")
	}
}

func TestPaneClipsWideOutputToItsArea(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m = prefixed(t, m, '|')
	next, _ := m.Update(outputMsg{pane: 1, sess: m.cur().panes[0].sess, data: []byte(strings.Repeat("w", 200) + "\r\nshort")})
	m = next.(Model)
	view := checkFrame(t, m, 80, 24)
	if strings.Contains(view, strings.Repeat("w", 60)) {
		t.Fatal("output wider than pane 1 must be clipped to its area")
	}
	if !strings.Contains(view, "short") {
		t.Fatal("the line after the clipped one should still be drawn")
	}
}

func TestViewRendersBeforeWindowSize(t *testing.T) {
	m := New(stubDetector{})
	if v := m.View(); v != "starting…" {
		t.Fatalf("view before the first window size = %q", v)
	}
	next, _ := m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	checkFrame(t, next.(Model), 40, 10)
}

// The zoom indicator shows on the status row while the tab is zoomed.
func TestZoomShowsInStatusLine(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {60, 20}} {
		m := sized(prefixed(t, detectModel(catAgents), '|'), sz[0], sz[1])
		if last := lastLine(checkFrame(t, m, sz[0], sz[1])); strings.Contains(last, "zoom") {
			t.Fatalf("%dx%d: zoom shown while not zoomed: %q", sz[0], sz[1], last)
		}
		m = prefixed(t, m, 'z')
		if last := lastLine(checkFrame(t, m, sz[0], sz[1])); !strings.Contains(last, "zoom") {
			t.Fatalf("%dx%d: no zoom indicator on the status row: %q", sz[0], sz[1], last)
		}
	}
}

// A notice too long for the row keeps the help hint at the right edge.
func TestNoticeKeepsHelpHintAt60x20(t *testing.T) {
	m := sized(detectModel(catAgents), 60, 20)
	m.notice = "auto-resume cancelled: you typed in this pane while the agent was still waiting"
	last := lastLine(checkFrame(t, m, 60, 20))
	if !strings.HasSuffix(strings.TrimRight(last, " "), "ctrl-a ? help") {
		t.Fatalf("help hint not at the right edge: %q", last)
	}
	if !strings.Contains(last, "auto-resume") || !strings.Contains(last, "waiting") {
		t.Fatalf("notice should keep its start and end: %q", last)
	}
}

// The split keys read as keys: "ctrl-a then: | side · - stacked", not "ctrl-a: | - split".
func TestSplitHintReadsAsKeys(t *testing.T) {
	m := detectModel(catAgents)
	got := statusText(m)
	if !strings.Contains(got, "ctrl-a then: | side · - stacked") || strings.Contains(got, ": | - split") {
		t.Fatalf("status = %q", got)
	}
}

// Four panes at 80x24 with a long agent name, each with a resume scheduled:
// the resume time stays visible on every pane title. The status word and the
// name are what give way.
func TestPaneTitlesKeepResumeTimeAt80x24(t *testing.T) {
	list := []agents.Agent{{Name: "an-agent-with-a-long-name", Binary: "cat", Path: "/bin/cat", Found: true}}
	m := sized(detectModel(list), 80, 24)
	m.resumeCfg.Enabled = true
	m = launch(t, m) // pane 1
	m = prefixed(t, m, '|')
	m = launch(t, m) // pane 2, right of 1
	m = prefixed(t, m, '-')
	m = launch(t, m) // pane 3, below 2
	m = prefixed(t, m, 'h')
	m = prefixed(t, m, '-')
	m = launch(t, m) // pane 4, below 1
	at := m.clock().Add(34 * time.Minute)
	for i := range m.cur().panes {
		p := &m.cur().panes[i]
		p.autoResume = true
		p.limit = &limitState{scheduled: true, at: at}
	}
	view := ansi.Strip(checkFrame(t, m, 80, 24))
	if n := strings.Count(view, at.Format("15:04")); n < 4 {
		t.Fatalf("resume time %s on %d of 4 pane titles:\n%s", at.Format("15:04"), n, view)
	}
}

func lastLine(view string) string {
	lines := strings.Split(ansi.Strip(view), "\n")
	return lines[len(lines)-1]
}
