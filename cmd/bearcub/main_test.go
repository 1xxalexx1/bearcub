//go:build unix

package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/ui"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// fakeDetector reports a fixed list, so no real agent is looked up.
type fakeDetector struct{ list []agents.Agent }

func (f fakeDetector) Detect(context.Context) []agents.Agent { return f.list }

// isolateConfig points XDG_CONFIG_HOME at a temp dir for this test.
func isolateConfig(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

// savedFor writes a workspace file for cwd with one tab named name, holding
// root, and returns the file path.
func savedFor(t *testing.T, cwd, name string, root *workspace.Node) string {
	t.Helper()
	file, err := workspace.DefaultPath(cwd)
	if err != nil {
		t.Fatal(err)
	}
	ws := workspace.Workspace{Path: cwd, Tabs: []workspace.Tab{{Name: name, Root: root}}}
	if err := workspace.Save(file, ws); err != nil {
		t.Fatal(err)
	}
	return file
}

// sizedView sends the window size to m and returns the 80x24 view.
func sizedView(t *testing.T, m ui.Model) (ui.Model, string) {
	t.Helper()
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(ui.Model)
	return m, m.View()
}

// detect runs the start commands as the program does: the first detection
// and the presets load, in the order the batch lists them.
func detect(t *testing.T, m ui.Model) ui.Model {
	t.Helper()
	batch, ok := m.Init()().(tea.BatchMsg)
	if !ok {
		t.Fatal("Init must batch the start commands")
	}
	for _, c := range batch {
		next, _ := m.Update(c())
		m = next.(ui.Model)
	}
	return m
}

// quitKeys presses ctrl-a q and runs the quit command, as the runtime would.
func quitKeys(t *testing.T, m ui.Model) ui.Model {
	t.Helper()
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	next, cmd := next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if cmd == nil {
		t.Fatal("ctrl-a q must return a command")
	}
	// The quit command is a batch when the window title is cleared with it:
	// feed each message back as the runtime would.
	msgs := []tea.Msg{cmd()}
	if bm, ok := msgs[0].(tea.BatchMsg); ok {
		msgs = nil
		for _, c := range bm {
			if c != nil {
				msgs = append(msgs, c())
			}
		}
	}
	var quit tea.Cmd
	for _, msg := range msgs {
		next, quit = next.Update(msg)
	}
	if quit == nil {
		t.Fatal("the quit result must ask the runtime to quit")
	}
	return next.(ui.Model)
}

func TestRestoreUsesSavedLayout(t *testing.T) {
	isolateConfig(t)
	cwd := t.TempDir()
	savedFor(t, cwd, "saved", &workspace.Node{Kind: workspace.KindPicker})

	m, warn := buildModel(fakeDetector{}, false, cwd)
	if warn != nil {
		t.Fatalf("unexpected warning: %v", warn)
	}
	if _, v := sizedView(t, m); !strings.Contains(v, "1:saved") {
		t.Fatalf("saved tab name not restored:\n%s", v)
	}
}

func TestFreshIgnoresSavedLayout(t *testing.T) {
	isolateConfig(t)
	cwd := t.TempDir()
	file := savedFor(t, cwd, "saved", &workspace.Node{Kind: workspace.KindPicker})
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	m, warn := buildModel(fakeDetector{}, true, cwd)
	if warn != nil {
		t.Fatalf("--fresh must not warn: %v", warn)
	}
	m, v := sizedView(t, m)
	if strings.Contains(v, "saved") || !strings.Contains(v, "1:tab 1") {
		t.Fatalf("--fresh should start with one default tab:\n%s", v)
	}
	quitKeys(t, m)

	after, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("--fresh must not overwrite the saved layout")
	}
}

func TestQuitWithoutFreshSavesLayout(t *testing.T) {
	isolateConfig(t)
	cwd := t.TempDir()
	m, _ := buildModel(fakeDetector{}, false, cwd)
	m, _ = sizedView(t, m)
	quitKeys(t, m)

	file, _ := workspace.DefaultPath(cwd)
	ws, err := workspace.Load(file, cwd)
	if err != nil || ws == nil || len(ws.Tabs) != 1 {
		t.Fatalf("quit should save one tab: ws=%+v err=%v", ws, err)
	}
}

func TestRestoreRelistsMissingAgentWithNotice(t *testing.T) {
	isolateConfig(t)
	cwd := t.TempDir()
	savedFor(t, cwd, "", &workspace.Node{Kind: workspace.KindPTY, Agent: "ghostagent"})

	m, _ := buildModel(fakeDetector{}, false, cwd)
	m, _ = sizedView(t, m)
	m = detect(t, m)
	if _, v := sizedView(t, m); !strings.Contains(v, "could not restart ghostagent: not found") {
		t.Fatalf("missing agent should show a notice:\n%s", v)
	}
}

func TestMalformedFileStartsFreshWithWarning(t *testing.T) {
	isolateConfig(t)
	cwd := t.TempDir()
	file, err := workspace.DefaultPath(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("path = \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, warn := buildModel(fakeDetector{}, false, cwd)
	if warn == nil || !strings.Contains(warn.Error(), "invalid") {
		t.Fatalf("a malformed file should give a warning, got %v", warn)
	}
	if _, v := sizedView(t, m); !strings.Contains(v, "1:tab 1") {
		t.Fatalf("a malformed file should start fresh:\n%s", v)
	}
}

func TestFileForAnotherDirectoryIsNotOverwritten(t *testing.T) {
	isolateConfig(t)
	cwd := t.TempDir()
	other := t.TempDir()
	file, err := workspace.DefaultPath(cwd)
	if err != nil {
		t.Fatal(err)
	}
	ws := workspace.Workspace{Path: other, Tabs: []workspace.Tab{{Root: &workspace.Node{Kind: workspace.KindPicker}}}}
	if err := workspace.Save(file, ws); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(file)

	m, warn := buildModel(fakeDetector{}, false, cwd)
	if warn == nil {
		t.Fatal("a file for another directory should give a warning")
	}
	m, _ = sizedView(t, m)
	quitKeys(t, m)
	after, _ := os.ReadFile(file)
	if string(before) != string(after) {
		t.Fatal("another directory's file must not be overwritten")
	}
}

// hasOption reports whether opts holds the option built by ref. Closures from
// one function literal share a code pointer, so the pointers identify it.
func hasOption(opts []tea.ProgramOption, ref tea.ProgramOption) bool {
	want := reflect.ValueOf(ref).Pointer()
	for _, o := range opts {
		if reflect.ValueOf(o).Pointer() == want {
			return true
		}
	}
	return false
}

func TestProgramOptionsReportFocusFollowsConfig(t *testing.T) {
	if !hasOption(programOptions(false, true), tea.WithReportFocus()) {
		t.Fatal("focus tracking on: WithReportFocus missing")
	}
	if hasOption(programOptions(false, false), tea.WithReportFocus()) {
		t.Fatal("focus tracking off: WithReportFocus must not be set")
	}
	if hasOption(programOptions(true, false), tea.WithReportFocus()) {
		t.Fatal("mouse on alone must not set WithReportFocus")
	}
	if !hasOption(programOptions(true, false), tea.WithMouseCellMotion()) {
		t.Fatal("mouse on: WithMouseCellMotion missing")
	}
	if hasOption(programOptions(false, false), tea.WithMouseCellMotion()) {
		t.Fatal("mouse off: WithMouseCellMotion must not be set")
	}
}
