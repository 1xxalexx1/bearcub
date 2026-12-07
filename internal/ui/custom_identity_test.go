//go:build unix

package ui

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// absent fails the test if file exists: a fake agent that ran writes it.
func absent(t *testing.T, file, what string) {
	t.Helper()
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s ran: %s exists (%v)", what, file, err)
	}
}

// startedAgents returns the launches among the messages of cmd.
func startedAgents(cmd tea.Cmd) []startedMsg {
	var out []startedMsg
	for _, msg := range collect(cmd) {
		if sm, ok := msg.(startedMsg); ok {
			out = append(out, sm)
		}
	}
	return out
}

// A saved custom pane whose custom entry was skipped (a built-in now has the
// name) becomes a picker with the reason, and the built-in is not launched.
func TestCustomNodeWithOnlyBuiltinOfThatNameIsNotLaunched(t *testing.T) {
	builtin, builtinArgv := argvScript(t)
	cwd := t.TempDir()
	ws := &workspace.Workspace{Path: cwd, Tabs: []workspace.Tab{{Root: &workspace.Node{Kind: workspace.KindPTY, Agent: "aider", Custom: true}}}}
	m := New(stubDetector{}).WithWorkspace(filepath.Join(t.TempDir(), "w.toml"), cwd, ws)
	m = sized(m, 80, 24)
	m, cmd := update(t, m, detectedMsg{scan: m.scan, agents: []agents.Agent{
		{Name: "aider", Binary: "aider", Path: builtin, Found: true},
	}})
	if got := startedAgents(cmd); len(got) != 0 {
		t.Fatalf("%d agents started, want none", len(got))
	}
	p := m.cur().panes[0]
	want := "could not restart aider: the custom agent is gone (a built-in now uses that name?)"
	if p.kind != kindPicker || p.session != nil || p.err != want {
		t.Fatalf("pane = kind %v session %v err %q, want a picker with %q", p.kind, p.session != nil, p.err, want)
	}
	absent(t, builtinArgv, "the built-in")
}

// A custom pane restores the custom binary even when a built-in of the same
// name is also detected.
func TestCustomNodeRestoresCustomBinaryNotBuiltin(t *testing.T) {
	custom, customArgv := argvScript(t)
	builtin, builtinArgv := argvScript(t)
	cwd := t.TempDir()
	ws := &workspace.Workspace{Path: cwd, Tabs: []workspace.Tab{{Root: &workspace.Node{Kind: workspace.KindPTY, Agent: "aider", Custom: true}}}}
	m := New(stubDetector{}).WithWorkspace(filepath.Join(t.TempDir(), "w.toml"), cwd, ws)
	m = sized(m, 80, 24)
	m, cmd := update(t, m, detectedMsg{scan: m.scan, agents: []agents.Agent{
		{Name: "aider", Binary: "aider", Path: builtin, Found: true},
		customAider(custom),
	}})
	started := startedAgents(cmd)
	if len(started) != 1 || started[0].err != nil {
		t.Fatalf("started = %d, want one launch", len(started))
	}
	m = applyStarted(t, m, started[0])
	if got := readArgv(t, customArgv); !equalStrings(got, customAider(custom).Args) {
		t.Fatalf("argv = %q: the custom agent did not run", got)
	}
	absent(t, builtinArgv, "the built-in")
	if p := m.cur().panes[0]; p.name != "aider" || !p.custom() {
		t.Fatalf("pane = name %q custom %v, want the custom aider", p.name, p.custom())
	}
}

// A restart repeats the launch by identity: after a rescan that adds a
// built-in of the same name, the custom pane still runs the custom binary.
func TestRestartOfCustomPaneUsesCustomBinaryAfterBuiltinAppears(t *testing.T) {
	custom, customArgv := argvScript(t)
	builtin, builtinArgv := argvScript(t)
	m := detectModel([]agents.Agent{customAider(custom)})
	m.startPTY = defaultPTYStart
	m = launch(t, m)
	readArgv(t, customArgv)
	m = exitFocused(t, m)

	m = detectedWith(t, m, []agents.Agent{
		{Name: "aider", Binary: "aider", Path: builtin, Found: true},
		customAider(custom),
	})
	if err := os.Remove(customArgv); err != nil {
		t.Fatal(err)
	}
	m, cmd := pressRestart(t, m)
	m = settle(t, m, cmd)
	if got := readArgv(t, customArgv); !equalStrings(got, customAider(custom).Args) {
		t.Fatalf("restart argv = %q, want the custom aider's", got)
	}
	absent(t, builtinArgv, "the built-in")
	if p := focusedPaneOf(m); p.name != "aider" || !p.custom() {
		t.Fatalf("restarted pane = name %q custom %v", p.name, p.custom())
	}
}

// The autosave records the identity of each pane.
func TestSnapshotRecordsCustomIdentity(t *testing.T) {
	custom, _ := argvScript(t)
	m := detectModel([]agents.Agent{customAider(custom)})
	m.startPTY = defaultPTYStart
	m = launch(t, m)
	if n := m.snapshot().Tabs[0].Root; n.Agent != "aider" || !n.Custom {
		t.Fatalf("saved node = %+v, want aider with Custom set", n)
	}

	m = detectModel(catAgents)
	m = launch(t, m)
	if n := m.snapshot().Tabs[0].Root; n.Agent != "cat" || n.Custom {
		t.Fatalf("saved node = %+v, want cat as a built-in", n)
	}
}

// A chat row cannot name a custom agent: the reason says so, whatever the config holds.
func TestRestoreChatCustomSaysPTYOnly(t *testing.T) {
	m := Model{agents: []agents.Agent{{Name: "aider", Custom: true, Found: true, Path: "/x/aider"}}}
	w := restoreSpec{agent: "aider", chat: true, custom: true}
	_, why := m.restoreRow(&w)
	want := "could not restart aider: custom agents run in PTY panes only"
	if why != want {
		t.Fatalf("why = %q, want %q", why, want)
	}
	m.agents = nil
	if _, why := m.restoreRow(&w); why != want {
		t.Fatalf("with no config entry: why = %q, want %q", why, want)
	}
}

// A custom pane whose name is not in config.toml says so. The built-in wording
// is used only when a built-in of that name exists.
func TestRestoreCustomNameNotInConfig(t *testing.T) {
	w := restoreSpec{agent: "ghost", custom: true}
	m := Model{agents: []agents.Agent{{Name: "claude", Found: true}}}
	_, why := m.restoreRow(&w)
	if want := "could not restart ghost: no custom agent with that name in config.toml"; why != want {
		t.Fatalf("why = %q, want %q", why, want)
	}
	w = restoreSpec{agent: "claude", custom: true}
	_, why = m.restoreRow(&w)
	if want := "could not restart claude: the custom agent is gone (a built-in now uses that name?)"; why != want {
		t.Fatalf("built-in of that name: why = %q, want %q", why, want)
	}
	m.agents = nil
	if _, why := m.restoreRow(&w); why != "could not restart claude: no custom agent with that name in config.toml" {
		t.Fatalf("no built-in detected: why = %q", why)
	}
}
