//go:build unix

package ui

import (
	"math"
	"os"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/layout"
	"github.com/1xxalexx1/bearcub/internal/layouts"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// stackTabs returns n tabs of one picker each.
func stackTabs(n int) []workspace.Tab {
	var out []workspace.Tab
	for i := 0; i < n; i++ {
		out = append(out, workspace.Tab{Root: &workspace.Node{Kind: workspace.KindPicker}})
	}
	return out
}

// chainPanes returns one tab of n pickers in a vertical chain.
func chainPanes(n int) workspace.Tab {
	root := &workspace.Node{Kind: workspace.KindPicker}
	for i := 1; i < n; i++ {
		root = &workspace.Node{Split: workspace.SplitVertical, Ratio: 0.5,
			First: &workspace.Node{Kind: workspace.KindPicker}, Second: root}
	}
	return workspace.Tab{Root: root}
}

// TestHostileTabNameRendersNoControls: a tab name read from a file is drawn
// without its escape sequences, in the tab bar and the sidebar.
func TestHostileTabNameRendersNoControls(t *testing.T) {
	hostile := "\x1b]52;c;SGk=\x07\u009b31mpwned"
	cwd := t.TempDir()
	m := detectModel(catAgents).WithWorkspace("", cwd, &workspace.Workspace{Path: cwd, Tabs: []workspace.Tab{
		{Name: hostile, Root: &workspace.Node{Kind: workspace.KindPicker}},
	}})
	// The View's own styling uses ESC, so look for what a hostile name would add:
	// an OSC introducer, a BEL, or a C1 CSI.
	v := m.View()
	if strings.Contains(v, "\x1b]") || strings.Contains(v, "\x07") || strings.ContainsRune(v, 0x9b) || strings.Contains(v, "\x9b") {
		t.Fatalf("View carries the tab name's control sequence:\n%q", v)
	}
	if !strings.Contains(v, "pwned") {
		t.Fatal("the visible part of the tab name is gone")
	}
}

// TestOpenLayoutRefusesPastSessionLimits: a session holds 32 tabs and 64 panes.
func TestOpenLayoutRefusesPastSessionLimits(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := layouts.Save("tabs16", stackTabs(16), true); err != nil {
		t.Fatal(err)
	}
	var wide []workspace.Tab
	for i := 0; i < 2; i++ {
		wide = append(wide, chainPanes(16))
	}
	if err := layouts.Save("wide", wide, true); err != nil {
		t.Fatal(err)
	}

	// The session starts with one picker tab: 1 + 16 = 17 tabs, then 1 + 16 + 15 = 32
	// is exactly the limit and is allowed; one more tab is refused.
	if err := layouts.Save("tabs15", stackTabs(15), true); err != nil {
		t.Fatal(err)
	}
	m := layoutModel(t, t.TempDir())
	m, _ = m.openLayout("tabs16")
	m, _ = m.openLayout("tabs15")
	if len(m.tabs) != 32 {
		t.Fatalf("a session of exactly 32 tabs was refused: %d tabs, notice %q", len(m.tabs), m.notice)
	}
	m, _ = m.openLayout("tabs16")
	if len(m.tabs) != 32 {
		t.Fatalf("open past 32 tabs changed the session to %d tabs", len(m.tabs))
	}
	if want := "layout tabs16 would make 48 tabs / 48 panes; the limit is 32 / 64"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}

	// Panes: the session starts with one pane; wide adds 32 (2 tabs of 16), so
	// the second open would make 65 panes and is refused.
	m = layoutModel(t, t.TempDir())
	m, _ = m.openLayout("wide")
	if got := m.paneCount(); got != 33 {
		t.Fatalf("pane count after one wide open = %d, want 33", got)
	}
	m, _ = m.openLayout("wide")
	if len(m.tabs) != 3 || m.paneCount() != 33 {
		t.Fatalf("open past 64 panes changed the session: %d tabs, %d panes", len(m.tabs), m.paneCount())
	}
	if want := "layout wide would make 5 tabs / 65 panes; the limit is 32 / 64"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
}

// TestSaveWithoutOverwriteAsksWhenFileAppeared: the check said the name was
// free, but the file exists when it is created. The prompt asks again and the
// file is kept until y.
func TestSaveWithoutOverwriteAsksWhenFileAppeared(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := layouts.Save("pair", stackTabs(1), true); err != nil {
		t.Fatal(err)
	}
	p, _ := layouts.Path("pair")
	before, _ := os.ReadFile(p)

	m := layoutModel(t, t.TempDir())
	m = m.saveLayout("pair", false)
	if m.layoutAsk.kind != askOverwrite || m.layoutAsk.name != "pair" {
		t.Fatalf("expected the overwrite prompt, got %+v (notice %q)", m.layoutAsk, m.notice)
	}
	if !strings.Contains(m.View(), "overwrite layout pair? y/n") {
		t.Fatal("status line does not show the overwrite question")
	}
	if after, _ := os.ReadFile(p); string(after) != string(before) {
		t.Fatal("the layout was replaced before y")
	}
	m, _ = press(t, m, keyRune('y'))
	if now, _ := layouts.Load("pair"); len(now) != 1 {
		t.Fatalf("y did not save: %d tabs", len(now))
	}
}

// TestSnapNodeResetsNonFiniteRatio: a NaN or infinite ratio is saved as 0.5, never as NaN.
func TestSnapNodeResetsNonFiniteRatio(t *testing.T) {
	for _, r := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 0, 1.5} {
		tb := &tab{panes: []pane{{id: 1, kind: kindPicker}, {id: 2, kind: kindPicker}}}
		root := &layout.Node{Dir: layout.Vertical, Ratio: r, A: layout.Leaf(1), B: layout.Leaf(2)}
		if got := snapNode(tb, root).Ratio; got != 0.5 {
			t.Errorf("ratio %v saved as %v, want 0.5", r, got)
		}
	}
}
