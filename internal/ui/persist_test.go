//go:build unix

package ui

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// savedLayout is a two-tab layout: cat (PTY) beside a picker, and a chat in tab 2.
func savedLayout(cwd string) workspace.Workspace {
	return workspace.Workspace{
		Path:   cwd,
		Active: 1,
		Tabs: []workspace.Tab{
			{Name: "cat", Root: &workspace.Node{
				Split: workspace.SplitVertical, Ratio: 0.5,
				First:  &workspace.Node{Kind: workspace.KindPTY, Agent: "cat"},
				Second: &workspace.Node{Kind: workspace.KindPicker},
			}},
			{Name: "talk", Root: &workspace.Node{Kind: workspace.KindChat, Agent: "vibe"}},
		},
	}
}

// detectedWith feeds a detection result for list to m, as the first scan does.
func detectedWith(t *testing.T, m Model, list []agents.Agent) Model {
	t.Helper()
	m, _ = update(t, m, detectedMsg{scan: m.scan, agents: list})
	return m
}

func TestSnapshotRestoreRoundTripKeepsStructure(t *testing.T) {
	cwd := t.TempDir()
	file := filepath.Join(t.TempDir(), "w.toml")
	want := savedLayout(cwd)
	if err := workspace.Save(file, want); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Load(file, cwd)
	if err != nil || ws == nil {
		t.Fatalf("load: %v", err)
	}
	m := New(stubDetector{}).WithWorkspace(file, cwd, ws)
	if len(m.tabs) != 2 || m.active != 1 || m.cur().name != "talk" {
		t.Fatalf("restored tabs=%d active=%d name=%q", len(m.tabs), m.active, m.cur().name)
	}
	got := m.snapshot()
	if !reflect.DeepEqual(got, &want) {
		t.Fatalf("save -> load -> restore -> save changed the layout:\n got %+v\nwant %+v", got, want)
	}
}

func TestRestoredPanesGetUniqueIDsAcrossTabs(t *testing.T) {
	cwd := t.TempDir()
	m := New(stubDetector{}).WithWorkspace(filepath.Join(t.TempDir(), "w.toml"), cwd, &workspace.Workspace{
		Path: cwd,
		Tabs: []workspace.Tab{
			{Root: &workspace.Node{Split: workspace.SplitHorizontal, Ratio: 0.5,
				First: &workspace.Node{Kind: workspace.KindPicker}, Second: &workspace.Node{Kind: workspace.KindPicker}}},
			{Root: &workspace.Node{Kind: workspace.KindPicker}},
		},
	})
	seen := map[int]bool{}
	for _, id := range paneIDs(m) {
		if seen[id] {
			t.Fatalf("pane ID %d repeated after restore", id)
		}
		seen[id] = true
	}
	if len(seen) != 3 {
		t.Fatalf("restored %d panes, want 3", len(seen))
	}
}

func TestRestoreRelaunchesAgentsOnlyAfterDetection(t *testing.T) {
	cwd := t.TempDir()
	ws := &workspace.Workspace{Path: cwd, Tabs: []workspace.Tab{
		{Name: "cat", Root: &workspace.Node{Kind: workspace.KindPTY, Agent: "cat"}},
	}}
	m := New(stubDetector{}).WithWorkspace(filepath.Join(t.TempDir(), "w.toml"), cwd, ws)
	m = sized(m, 80, 24)
	if m.cur().panes[0].session != nil || m.cur().panes[0].want == nil {
		t.Fatal("before detection the pane must wait, not launch")
	}
	m, cmd := update(t, m, detectedMsg{scan: 0, agents: catAgents})
	msgs := collect(cmd)
	if len(msgs) != 1 {
		t.Fatalf("detection should start one agent, got %d messages", len(msgs))
	}
	started, ok := msgs[0].(startedMsg)
	if !ok {
		t.Fatalf("message = %T, want startedMsg", msgs[0])
	}
	if started.err == nil {
		t.Cleanup(func() { started.session.Stop(time.Second) })
	}
	m, _ = update(t, m, started)
	p := m.cur().panes[0]
	if p.session == nil || p.name != "cat" || p.want != nil {
		t.Fatalf("restored pane should run cat: %+v", p)
	}
}

func TestRestoreMissingAgentReturnsPaneToPickerWithNotice(t *testing.T) {
	cwd := t.TempDir()
	ws := &workspace.Workspace{Path: cwd, Tabs: []workspace.Tab{
		{Root: &workspace.Node{Split: workspace.SplitVertical, Ratio: 0.5,
			First:  &workspace.Node{Kind: workspace.KindPTY, Agent: "ghost"},
			Second: &workspace.Node{Kind: workspace.KindChat, Agent: "vibe"}}},
	}}
	m := New(stubDetector{}).WithWorkspace(filepath.Join(t.TempDir(), "w.toml"), cwd, ws)
	m = sized(m, 80, 24)
	m, cmd := update(t, m, detectedMsg{scan: 0, agents: catAgents}) // no ghost, no vibe
	if cmd != nil && len(collect(cmd)) != 0 {
		t.Fatal("nothing should launch for agents that are not found")
	}
	for _, p := range m.cur().panes {
		if p.kind != kindPicker || p.want != nil {
			t.Fatalf("pane %d should be a picker, got %+v", p.id, p)
		}
	}
	view := m.View()
	for _, want := range []string{"could not restart ghost: not found", "could not restart vibe: not found"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view lacks %q:\n%s", want, view)
		}
	}
}

func TestQuitSavesLayoutAndStopsChildren(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(t.TempDir(), "w.toml")
	m := New(stubDetector{}).WithWorkspace(file, dir, nil)
	m, _ = update(t, m, detectedMsg{scan: 0, agents: catAgents})
	m = sized(m, 80, 24)
	m = launch(t, m) // tab 1, pane 1: cat
	cat := m.cur().panes[0].session
	m = prefixed(t, m, '|')
	m = prefixed(t, m, 'c')
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune(','))
	for _, r := range "second" {
		m, _ = press(t, m, keyRune(r))
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune('q'))
	m, cmd := press(t, m, keyRune('y'))
	m = finishQuit(t, m, cmd)
	assertSessionOver(t, cat)

	ws, err := workspace.Load(file, dir)
	if err != nil || ws == nil {
		t.Fatalf("workspace not saved: %v", err)
	}
	if len(ws.Tabs) != 2 || ws.Tabs[1].Name != "second" || ws.Active != 1 {
		t.Fatalf("saved tabs = %+v active=%d", ws.Tabs, ws.Active)
	}
	first := ws.Tabs[0].Root
	if first.IsLeaf() || first.Split != workspace.SplitVertical || first.First.Kind != workspace.KindPTY || first.First.Agent != "cat" || first.Second.Kind != workspace.KindPicker {
		t.Fatalf("saved first tab = %+v", first)
	}
}

func TestExitedPaneIsSavedAsPicker(t *testing.T) {
	dir := t.TempDir()
	m := New(stubDetector{}).WithWorkspace(filepath.Join(t.TempDir(), "w.toml"), dir, nil)
	m, _ = update(t, m, detectedMsg{scan: 0, agents: catAgents})
	m = sized(m, 80, 24)
	m = launch(t, m)
	sess := m.cur().panes[0].sess
	m, _ = update(t, m, exitMsg{pane: 1, sess: sess, code: 0})
	if got := snapPane(m.cur().panes[0]); got.Kind != workspace.KindPicker {
		t.Fatalf("an exited agent is not running, so it saves as a picker: %+v", got)
	}
}

func TestQuitWaitsForLaunchThatIsStarting(t *testing.T) {
	m := detectModel(catAgents)
	m, startCmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.cur().panes[0].starting {
		t.Fatal("a launch must be marked starting")
	}
	m = prefixed(t, m, 'q')
	if !m.quitting || m.pending() != 1 || m.finished {
		t.Fatalf("quit should wait for the launch (quitting=%v pending=%d finished=%v)", m.quitting, m.pending(), m.finished)
	}
	// Keys are ignored while quit waits.
	m2, _ := press(t, m, keyRune('j'))
	if m2.quitting != true || m2.pending() != 1 {
		t.Fatal("keys must be ignored during quit")
	}

	msg, ok := msgOf(startCmd).(startedMsg)
	if !ok || msg.err != nil {
		t.Fatalf("start failed: %#v", msg)
	}
	var fin tea.Cmd
	m, fin = update(t, m, msg)
	if !m.finished || fin == nil {
		t.Fatal("when the launch reports, quit must finish: the child is stopped by the final command")
	}
	m = finishQuit(t, m, fin)
	assertSessionOver(t, msg.session)
}

func TestQuitCapStopsWaitingForLaunch(t *testing.T) {
	m := detectModel(catAgents)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m = prefixed(t, m, 'q')
	m, fin := update(t, m, quitCapMsg{})
	if fin == nil || !m.finished {
		t.Fatal("the grace period must end the wait")
	}
	// The final command runs, but the launch is still starting, so the program
	// stays up for it until the late grace ends.
	m, quit := update(t, m, msgOf(fin))
	if quit == nil || m.pending() != 1 {
		t.Fatalf("quit must wait for a late launch after the cap (pending=%d)", m.pending())
	}
	m, quit = update(t, m, quitLateCapMsg{})
	if quit == nil {
		t.Fatal("the late grace must end quit")
	}
	if _, ok := quit().(tea.QuitMsg); !ok {
		t.Fatal("the late grace must end with tea.QuitMsg")
	}
}

// TestQuitStopsSessionThatStartsAfterCap is the regression test for a launch
// that reports after quit's cap fired. Before the fix the session was appended
// to quitStops after the final command had run and was never stopped.
func TestQuitStopsSessionThatStartsAfterCap(t *testing.T) {
	m := detectModel(catAgents)
	m, startCmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m = prefixed(t, m, 'q')
	m, fin := update(t, m, quitCapMsg{})
	m, _ = update(t, m, msgOf(fin))
	if !m.finished || m.pending() != 1 {
		t.Fatalf("cap must finish quit with the launch still starting (finished=%v pending=%d)", m.finished, m.pending())
	}
	msg, ok := msgOf(startCmd).(startedMsg)
	if !ok || msg.err != nil {
		t.Fatalf("start failed: %#v", msg)
	}
	m, cmd := update(t, m, msg)
	if cmd == nil {
		t.Fatal("a session that starts after the cap must come back with a stop command")
	}
	var quit tea.Cmd
	for _, got := range collect(cmd) {
		m, quit = update(t, m, got)
	}
	assertSessionOver(t, msg.session)
	if quit == nil {
		t.Fatal("once the late session is stopped, quit must end")
	}
	if _, ok := quit().(tea.QuitMsg); !ok {
		t.Fatal("quit must end with tea.QuitMsg")
	}
}

func TestQuitStopsChatThatReportsLate(t *testing.T) {
	f := newFakeACP(t, false)
	m := detectModel(vibeAgents())
	m.startACP = func(path, cwd string) (chatClient, error) { return f.client, nil }
	m, startCmd := press(t, m, keyRune('j'))
	m, startCmd = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.cur().panes[0].starting {
		t.Fatal("chat launch must be marked starting")
	}
	m = prefixed(t, m, 'q')
	if m.pending() != 1 {
		t.Fatal("quit must wait for the chat")
	}
	msg, ok := msgOf(startCmd).(chatStartedMsg)
	if !ok {
		t.Fatalf("chat start returned %T", msgOf(startCmd))
	}
	var fin tea.Cmd
	m, fin = update(t, m, msg)
	if fin == nil {
		t.Fatal("a late chat must let quit finish")
	}
	finishQuit(t, m, fin)
}

func TestLaunchStartedForClosedPaneIsStopped(t *testing.T) {
	m := detectModel(catAgents)
	m, startCmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m = prefixed(t, m, 'x') // the pane is gone before its child starts
	msg, ok := msgOf(startCmd).(startedMsg)
	if !ok || msg.err != nil {
		t.Fatalf("start failed: %#v", msg)
	}
	_, cmd := update(t, m, msg)
	if cmd == nil {
		t.Fatal("a child for a closed pane must be stopped")
	}
	runBatch(cmd)
	assertSessionOver(t, msg.session)
}
