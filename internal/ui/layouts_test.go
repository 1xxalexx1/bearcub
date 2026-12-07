//go:build unix

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/layouts"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// layoutPalette opens the palette, types text and runs the first item.
func layoutPalette(t *testing.T, m Model, text string) Model {
	t.Helper()
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune(':'))
	m = typeRunes(t, m, text)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	return m
}

// typeName types name into the save-name prompt and presses enter.
func typeName(t *testing.T, m Model, name string) Model {
	t.Helper()
	if !m.layoutIn.open {
		t.Fatal("the save-name prompt is not open")
	}
	m = typeRunes(t, m, name)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	return m
}

// layoutModel is a detected model whose start directory is cwd.
func layoutModel(t *testing.T, cwd string) Model {
	t.Helper()
	return detectModel(catAgents).WithWorkspace("", cwd, nil)
}

func TestSaveLayoutAsWritesRelativeDirsAndDropsOutsideOnes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cwd, "beta"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	m := layoutModel(t, cwd)
	m = openNewTabDir(t, m, "beta")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m = openNewTabDir(t, m, outside)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	m = layoutPalette(t, m, "save layout as")
	m = typeName(t, m, "pair")

	if !strings.Contains(m.notice, "saved layout pair (3 tabs)") || !strings.Contains(m.notice, "dropped") {
		t.Fatalf("notice = %q", m.notice)
	}
	got, err := layouts.Load("pair")
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Dir != "" || got[1].Dir != "beta" || got[2].Dir != "" {
		t.Fatalf("saved dirs %q %q %q", got[0].Dir, got[1].Dir, got[2].Dir)
	}
}

func TestSaveLayoutNameValidationKeepsPromptOpen(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := layoutModel(t, t.TempDir())
	m = layoutPalette(t, m, "save layout as")
	m = typeRunes(t, m, "../evil")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.layoutIn.open || !strings.Contains(m.layoutIn.msg, "invalid layout name") {
		t.Fatalf("bad name should keep the prompt open with a reason: %+v", m.layoutIn)
	}
	if names, _ := layouts.List(); len(names) != 0 {
		t.Fatalf("a bad name wrote %v", names)
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.layoutIn.open {
		t.Fatal("esc should cancel the save-name prompt")
	}
}

func TestOverwriteLayoutAsksYesOrNo(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cwd := t.TempDir()
	m := layoutModel(t, cwd)
	m = layoutPalette(t, m, "save layout as")
	m = typeName(t, m, "pair")
	before, err := layouts.Load("pair")
	if err != nil || len(before) != 1 {
		t.Fatalf("first save: %v (%d tabs)", err, len(before))
	}

	// A second tab, then save under the same name: the prompt asks first.
	m = openNewTabDir(t, m, cwd)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m = layoutPalette(t, m, "save layout as")
	m = typeName(t, m, "pair")
	if m.layoutAsk.kind != askOverwrite || m.layoutAsk.name != "pair" {
		t.Fatalf("expected the overwrite prompt, got %+v", m.layoutAsk)
	}
	if !strings.Contains(m.View(), "overwrite layout pair? y/n") {
		t.Fatal("status line does not show the overwrite question")
	}
	m, _ = press(t, m, keyRune('n'))
	if still, _ := layouts.Load("pair"); len(still) != 1 {
		t.Fatalf("n overwrote the layout (%d tabs)", len(still))
	}

	m = layoutPalette(t, m, "save layout as")
	m = typeName(t, m, "pair")
	m, _ = press(t, m, keyRune('y'))
	if now, _ := layouts.Load("pair"); len(now) != 2 {
		t.Fatalf("y did not overwrite: %d tabs", len(now))
	}
}

func TestOpenLayoutAppendsTabsAndRelaunchesAgents(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cwd := t.TempDir()
	if err := layouts.Save("pair", []workspace.Tab{{Name: "duo", Root: &workspace.Node{
		Split: workspace.SplitVertical, Ratio: 0.5,
		First:  &workspace.Node{Kind: workspace.KindPTY, Agent: "cat"},
		Second: &workspace.Node{Kind: workspace.KindPTY, Agent: "cat"},
	}}}, true); err != nil {
		t.Fatal(err)
	}
	m := layoutModel(t, cwd)
	m = sized(m, 80, 24)
	m = layoutPalette(t, m, "open layout")
	m = typeRunes(t, m, "pair")
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.tabs) != 2 || m.active != 1 || m.cur().name != "duo" {
		t.Fatalf("tabs=%d active=%d name=%q", len(m.tabs), m.active, m.cur().name)
	}
	m = settle(t, m, cmd)
	live := 0
	for _, p := range m.cur().panes {
		if p.session != nil && p.name == "cat" {
			live++
		}
	}
	if live != 2 {
		t.Fatalf("%d of 2 layout agents running; panes %+v", live, m.cur().panes)
	}
}

func TestOpenLayoutMissingAgentBecomesPickerWithNotice(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := layouts.Save("ghosty", []workspace.Tab{{Root: &workspace.Node{Kind: workspace.KindPTY, Agent: "ghost"}}}, true); err != nil {
		t.Fatal(err)
	}
	m := layoutModel(t, t.TempDir())
	m = sized(m, 80, 24)
	m = layoutPalette(t, m, "open layout")
	m = typeRunes(t, m, "ghosty")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	p := m.cur().panes[0]
	if p.kind != kindPicker || p.want != nil {
		t.Fatalf("missing agent pane should be a picker: %+v", p)
	}
	if !strings.Contains(m.View(), "could not restart ghost: not found") {
		t.Fatalf("view lacks the missing-agent notice:\n%s", m.View())
	}
}

func TestOpenLayoutWithNoSavedLayoutsSaysSo(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := layoutPalette(t, layoutModel(t, t.TempDir()), "open layout")
	if m.pal.open || !strings.Contains(m.notice, "no saved layouts") {
		t.Fatalf("notice %q, palette open %v", m.notice, m.pal.open)
	}
}

func TestDeleteLayoutAsksYesOrNo(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := layoutModel(t, t.TempDir())
	m = layoutPalette(t, m, "save layout as")
	m = typeName(t, m, "gone")

	m = layoutPalette(t, m, "delete layout")
	m = typeRunes(t, m, "gone")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.layoutAsk.kind != askDelete || m.layoutAsk.name != "gone" {
		t.Fatalf("expected the delete question, got %+v", m.layoutAsk)
	}
	m, _ = press(t, m, keyRune('n'))
	if ok, _ := layouts.Exists("gone"); !ok {
		t.Fatal("n deleted the layout")
	}

	m = layoutPalette(t, m, "delete layout")
	m = typeRunes(t, m, "gone")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = press(t, m, keyRune('y'))
	if ok, _ := layouts.Exists("gone"); ok {
		t.Fatal("y did not delete the layout")
	}
	if !strings.Contains(m.notice, "deleted layout gone") {
		t.Fatalf("notice %q", m.notice)
	}
}

func TestWithLayoutResolvesDirsAgainstCwdAndFallsBackWhenGone(t *testing.T) {
	cwd := t.TempDir()
	if err := os.Mkdir(filepath.Join(cwd, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "w.toml")
	tabs := []workspace.Tab{
		{Name: "one", Dir: "sub", Root: &workspace.Node{Kind: workspace.KindPicker}},
		{Name: "two", Dir: "gone", Root: &workspace.Node{Kind: workspace.KindPicker}},
	}
	m := New(stubDetector{}).WithLayout(file, cwd, tabs)
	if len(m.tabs) != 2 {
		t.Fatalf("tabs = %d", len(m.tabs))
	}
	if m.tabs[0].dir != filepath.Join(cwd, "sub") {
		t.Fatalf("existing relative dir resolved to %q", m.tabs[0].dir)
	}
	if m.tabs[1].dir != "" || !strings.Contains(m.notice, "gone") {
		t.Fatalf("missing dir should fall back with a notice: dir %q notice %q", m.tabs[1].dir, m.notice)
	}
}
