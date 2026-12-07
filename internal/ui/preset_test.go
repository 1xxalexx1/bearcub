//go:build unix

package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/pty"
	"github.com/1xxalexx1/bearcub/internal/secrets"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// canaryKey is a fake key. No test output, View, notice or file may contain it.
const canaryKey = "sk-or-v1-CANARY-7f3a9c2e1b0d"

// fakeAgentScript is a stand-in agent. It reports whether $BEARCUB_TEST_KEY is
// set (never its value) and its arguments, then waits. It is put on PATH.
const fakeAgentScript = `#!/bin/sh
if [ -n "$BEARCUB_TEST_KEY" ]; then echo "KEY=set"; else echo "KEY=unset"; fi
echo "ARGS=$*"
sleep 30
`

// writeFakeAgent writes the fake agent called name into a temp dir, puts that
// dir first on PATH and returns the script's path.
func writeFakeAgent(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(fakeAgentScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return path
}

// presetModel is a model with the agents detected, presets loaded, an
// in-memory key store and a fixed environment (no real key in it).
func presetModel(t *testing.T, list []agents.Agent, ps []presets.Preset, store secrets.Store, environ []string) Model {
	t.Helper()
	m := detectModel(list)
	m.presetsReady = true
	m.presets = ps
	m.keys = store
	m.environ = environ
	m.workspace = ""
	return m
}

// selectPreset moves the cursor of the focused picker to the preset line name.
func selectPreset(t *testing.T, m Model, name string) Model {
	t.Helper()
	for i, r := range m.rows() {
		if r.isPreset() && r.preset.Name == name {
			m.cur().panes[0].selectRow(m.rows(), i)
			return m
		}
	}
	t.Fatalf("no picker line for preset %q in %v", name, labels(m))
	return m
}

func labels(m Model) []string {
	var out []string
	for _, r := range m.rows() {
		out = append(out, r.label())
	}
	return out
}

// startPreset presses enter on the selected line and returns the start result.
func startPreset(t *testing.T, m Model) (Model, startedMsg) {
	t.Helper()
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("enter did not start a launch")
	}
	msg, ok := msgOf(cmd).(startedMsg)
	if !ok {
		t.Fatalf("start command returned %T", msgOf(cmd))
	}
	return m, msg
}

// keyStoreError fails every read with an error that is not "not found".
type keyStoreError struct{}

func (keyStoreError) Get(string) (string, error) { return "", errors.New("no secret service") }
func (keyStoreError) Set(string, string) error   { return errors.New("no secret service") }
func (keyStoreError) Delete(string) error        { return errors.New("no secret service") }

func hermesAgent(path string) agents.Agent {
	return agents.Agent{Name: "hermes", Binary: "hermes", Path: path, Version: "0.23.3", Found: true}
}

func TestPresetRowsOnlyForFoundAgents(t *testing.T) {
	path := writeFakeAgent(t, "hermes")
	list := []agents.Agent{
		hermesAgent(path),
		{Name: "opencode", Binary: "opencode"}, // not installed
	}
	ps := []presets.Preset{
		{Name: "hermes-or", Agent: "hermes", KeyEnv: "BEARCUB_TEST_KEY", Key: presets.KeyKeyring},
		{Name: "openrouter", Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: presets.KeyKeyring},
	}
	m := presetModel(t, list, ps, secrets.NewMemory(), []string{"PATH=" + os.Getenv("PATH")})
	view := m.View()
	if !strings.Contains(view, "hermes · preset hermes-or") {
		t.Fatalf("preset row for found agent missing:\n%s", view)
	}
	if strings.Contains(view, "preset openrouter") {
		t.Fatalf("preset row shown for a missing agent:\n%s", view)
	}
}

func TestPresetRowsNeedPresetsLoaded(t *testing.T) {
	m := presetModel(t, []agents.Agent{hermesAgent("/bin/true")}, nil, secrets.NewMemory(), nil)
	m.presets = []presets.Preset{{Name: "p1", Agent: "hermes", KeyEnv: "BEARCUB_TEST_KEY", Key: presets.KeyKeyring}}
	next, _ := m.Update(presetsLoadedMsg{list: []presets.Preset{{Name: "p2", Agent: "hermes", KeyEnv: "BEARCUB_TEST_KEY", Key: presets.KeyKeyring}}})
	m = next.(Model)
	if !m.presetsReady || len(m.presets) != 1 || m.presets[0].Name != "p2" {
		t.Fatalf("presets not stored: ready=%v %+v", m.presetsReady, m.presets)
	}
	if !strings.Contains(m.View(), "hermes · preset p2") {
		t.Fatal("loaded preset not in the picker")
	}
}

func TestPresetLoadErrorIsShownAsNotice(t *testing.T) {
	m := presetModel(t, []agents.Agent{hermesAgent("/bin/true")}, nil, secrets.NewMemory(), nil)
	next, _ := m.Update(presetsLoadedMsg{err: errors.New("presets: invalid TOML: syntax error at line 2, column 3")})
	m = next.(Model)
	if !strings.Contains(m.notice, "syntax error at line 2") || len(m.presets) != 0 {
		t.Fatalf("notice %q, presets %v", m.notice, m.presets)
	}
}

func TestPresetLaunchGivesChildTheKeyAndNoLeak(t *testing.T) {
	path := writeFakeAgent(t, "hermes")
	store := secrets.NewMemory()
	if err := store.Set("hermes-or", canaryKey); err != nil {
		t.Fatal(err)
	}
	ps := []presets.Preset{{Name: "hermes-or", Agent: "hermes", KeyEnv: "BEARCUB_TEST_KEY", Key: presets.KeyKeyring, Args: []string{"--yolo"}}}
	m := presetModel(t, []agents.Agent{hermesAgent(path)}, ps, store, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()})

	// Capture the environment the PTY start receives, then run the real start.
	var gotEnv []string
	var gotArgs []string
	m.startPTY = func(p, dir string, args []string, env []string, cols, rows int) (*pty.Session, error) {
		gotEnv, gotArgs = env, args
		return defaultPTYStart(p, dir, args, env, cols, rows)
	}
	m = selectPreset(t, m, "hermes-or")
	m, msg := startPreset(t, m)
	if msg.err != nil {
		t.Fatalf("start failed: %v", msg.err)
	}
	t.Cleanup(func() {
		if msg.session != nil {
			msg.session.Stop(time.Second)
		}
	})
	if !hasEnv(gotEnv, "BEARCUB_TEST_KEY") {
		t.Fatal("child environment has no key")
	}
	if !envHas(gotEnv, "BEARCUB_TEST_KEY="+canaryKey) {
		t.Fatal("child environment does not carry the stored key")
	}
	if len(gotArgs) != 1 || gotArgs[0] != "--yolo" {
		t.Fatalf("args = %v, want the preset's own args", gotArgs)
	}

	// The child sees a non-empty key: its output says so, without the value.
	m = applyStarted(t, m, msg)
	out := waitOutput(t, msg.session, "KEY=set")
	if strings.Contains(out, canaryKey) {
		t.Fatal("child output contains the key")
	}

	// Nothing the UI keeps or shows carries the key.
	if strings.Contains(m.View(), canaryKey) {
		t.Fatal("View shows the key")
	}
	if strings.Contains(m.notice, canaryKey) {
		t.Fatal("notice shows the key")
	}
	if strings.Contains(strings.Join(debugDump(m), "\n"), canaryKey) {
		t.Fatal("model state holds the key")
	}
	file := filepath.Join(t.TempDir(), "ws.toml")
	m.workspace = file
	m.cwd = t.TempDir()
	if err := workspace.Save(file, *m.snapshot()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), canaryKey) {
		t.Fatal("workspace file contains the key")
	}
	if !strings.Contains(string(data), `preset = "hermes-or"`) {
		t.Fatalf("workspace file does not name the preset:\n%s", data)
	}
}

func TestPresetMissingKeyShowsHowToSet(t *testing.T) {
	path := writeFakeAgent(t, "hermes")
	ps := []presets.Preset{{Name: "hermes-or", Agent: "hermes", KeyEnv: "BEARCUB_TEST_KEY", Key: presets.KeyKeyring}}
	m := presetModel(t, []agents.Agent{hermesAgent(path)}, ps, secrets.NewMemory(), []string{"PATH=" + os.Getenv("PATH")})
	m = selectPreset(t, m, "hermes-or")
	m, msg := startPreset(t, m)
	if msg.err == nil {
		t.Fatal("missing key must fail the launch")
	}
	m = applyStarted(t, m, msg)
	want := "preset hermes-or: key not set — run `bearcub key set hermes-or`"
	if !strings.Contains(m.View(), want) {
		t.Fatalf("view does not show %q:\n%s", want, m.View())
	}
	if m.cur().panes[0].kind != kindPicker {
		t.Fatal("a failed launch must return the pane to the picker")
	}
}

func TestPresetKeyringUnavailableIsReported(t *testing.T) {
	path := writeFakeAgent(t, "hermes")
	ps := []presets.Preset{{Name: "hermes-or", Agent: "hermes", KeyEnv: "BEARCUB_TEST_KEY", Key: presets.KeyKeyring}}
	m := presetModel(t, []agents.Agent{hermesAgent(path)}, ps, keyStoreError{}, []string{"PATH=" + os.Getenv("PATH")})
	m = selectPreset(t, m, "hermes-or")
	m, msg := startPreset(t, m)
	m = applyStarted(t, m, msg)
	if !strings.Contains(m.View(), "preset hermes-or: keyring unavailable") {
		t.Fatalf("keyring failure not shown:\n%s", m.View())
	}
}

func TestPresetEnvKeyMissingNamesVariable(t *testing.T) {
	path := writeFakeAgent(t, "hermes")
	ps := []presets.Preset{{Name: "hermes-env", Agent: "hermes", KeyEnv: "BEARCUB_TEST_KEY", Key: "env:BEARCUB_TEST_MISSING_KEY"}}
	m := presetModel(t, []agents.Agent{hermesAgent(path)}, ps, secrets.NewMemory(), []string{"PATH=" + os.Getenv("PATH")})
	m = selectPreset(t, m, "hermes-env")
	m, msg := startPreset(t, m)
	m = applyStarted(t, m, msg)
	if !strings.Contains(m.View(), "preset hermes-env: key not set — export BEARCUB_TEST_MISSING_KEY") {
		t.Fatalf("env key error not shown:\n%s", m.View())
	}
}

func TestPresetEnvKeyFromEnvironment(t *testing.T) {
	path := writeFakeAgent(t, "hermes")
	ps := []presets.Preset{{Name: "hermes-env", Agent: "hermes", KeyEnv: "BEARCUB_TEST_KEY", Key: "env:BEARCUB_TEST_SRC"}}
	environ := []string{"PATH=" + os.Getenv("PATH"), "BEARCUB_TEST_SRC=" + canaryKey}
	m := presetModel(t, []agents.Agent{hermesAgent(path)}, ps, secrets.NewMemory(), environ)
	var gotEnv []string
	m.startPTY = func(p, dir string, args []string, env []string, cols, rows int) (*pty.Session, error) {
		gotEnv = env
		return defaultPTYStart(p, dir, args, env, cols, rows)
	}
	m = selectPreset(t, m, "hermes-env")
	m, msg := startPreset(t, m)
	if msg.err != nil {
		t.Fatalf("start failed: %v", msg.err)
	}
	t.Cleanup(func() {
		if msg.session != nil {
			msg.session.Stop(time.Second)
		}
	})
	if !envHas(gotEnv, "BEARCUB_TEST_KEY="+canaryKey) {
		t.Fatal("env: key was not passed to the child")
	}
}

func TestPresetPaneRelaunchesWithKeyFromRestore(t *testing.T) {
	path := writeFakeAgent(t, "hermes")
	store := secrets.NewMemory()
	if err := store.Set("hermes-or", canaryKey); err != nil {
		t.Fatal(err)
	}
	ws := &workspace.Workspace{Active: 0, Tabs: []workspace.Tab{{Root: &workspace.Node{Kind: workspace.KindPTY, Agent: "hermes", Preset: "hermes-or"}}}}
	m := New(stubDetector{})
	m.keys = store
	m.environ = []string{"PATH=" + os.Getenv("PATH")}
	m = m.WithWorkspace(filepath.Join(t.TempDir(), "ws.toml"), t.TempDir(), ws)
	if m.tabs[0].panes[0].want == nil || m.tabs[0].panes[0].want.preset != "hermes-or" {
		t.Fatal("restored pane does not remember its preset")
	}
	var gotEnv []string
	m.startPTY = func(p, dir string, args []string, env []string, cols, rows int) (*pty.Session, error) {
		gotEnv = env
		return defaultPTYStart(p, dir, args, env, cols, rows)
	}
	// Detection first: the preset is not loaded yet, so the pane waits.
	next, _ := m.Update(detectedMsg{scan: 0, agents: []agents.Agent{hermesAgent(path)}})
	m = sized(next.(Model), 80, 24)
	if m.tabs[0].panes[0].want == nil {
		t.Fatal("pane must wait for presets.toml before relaunching")
	}
	next, cmd := m.Update(presetsLoadedMsg{list: []presets.Preset{{Name: "hermes-or", Agent: "hermes", KeyEnv: "BEARCUB_TEST_KEY", Key: presets.KeyKeyring}}})
	m = next.(Model)
	if cmd == nil {
		t.Fatal("loading presets must relaunch the waiting pane")
	}
	msg, ok := msgOf(cmd).(startedMsg)
	if !ok {
		// tea.Batch returns a BatchMsg for several commands; the pane has one.
		t.Fatalf("relaunch returned %T", msgOf(cmd))
	}
	if msg.err != nil {
		t.Fatalf("relaunch failed: %v", msg.err)
	}
	t.Cleanup(func() {
		if msg.session != nil {
			msg.session.Stop(time.Second)
		}
	})
	if !envHas(gotEnv, "BEARCUB_TEST_KEY="+canaryKey) {
		t.Fatal("restored preset pane did not get its key again")
	}
}

func TestPresetRestoreWithoutItsPresetIsAPickerNotice(t *testing.T) {
	ws := &workspace.Workspace{Tabs: []workspace.Tab{{Root: &workspace.Node{Kind: workspace.KindPTY, Agent: "hermes", Preset: "gone"}}}}
	m := New(stubDetector{})
	m.presetsReady = true
	m = m.WithWorkspace(filepath.Join(t.TempDir(), "ws.toml"), t.TempDir(), ws)
	next, _ := m.Update(detectedMsg{scan: 0, agents: []agents.Agent{hermesAgent("/bin/true")}})
	m = next.(Model)
	if !strings.Contains(m.tabs[0].panes[0].err, "could not restart preset gone: not in presets.toml") {
		t.Fatalf("pane error = %q", m.tabs[0].panes[0].err)
	}
}

func TestPresetPaletteEntryLaunchesInNewSplit(t *testing.T) {
	path := writeFakeAgent(t, "hermes")
	ps := []presets.Preset{{Name: "hermes-or", Agent: "hermes", KeyEnv: "BEARCUB_TEST_KEY", Key: presets.KeyKeyring}}
	m := presetModel(t, []agents.Agent{hermesAgent(path)}, ps, secrets.NewMemory(), []string{"PATH=" + os.Getenv("PATH")})
	m = openPaletteWith(t, m, "launch hermes with preset hermes-or")
	items := paletteItems(m)
	if len(items) == 0 || !strings.HasPrefix(items[0].name, "launch hermes with preset hermes-or") {
		t.Fatalf("palette does not list the preset entry: %v", paletteNames(items))
	}
	before := len(m.cur().panes)
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("palette entry did not start anything")
	}
	if n := len(m.cur().panes); n != before+1 {
		t.Fatalf("panes = %d, want %d (a new split)", n, before+1)
	}
}

// --- helpers -------------------------------------------------------------

func envHas(environ []string, kv string) bool {
	for _, e := range environ {
		if e == kv {
			return true
		}
	}
	return false
}

// applyStarted feeds a start result to the model, as the update loop does.
func applyStarted(t *testing.T, m Model, msg startedMsg) Model {
	t.Helper()
	if msg.session != nil {
		t.Cleanup(func() { msg.session.Stop(time.Second) })
	}
	next, _ := m.Update(msg)
	return next.(Model)
}

// waitOutput reads the session's output until it contains want, or fails.
func waitOutput(t *testing.T, s *pty.Session, want string) string {
	t.Helper()
	if s == nil {
		t.Fatal("no session to read")
	}
	var b strings.Builder
	deadline := time.After(5 * time.Second)
	for !strings.Contains(b.String(), want) {
		ch := make(chan pty.Event, 1)
		go func() {
			ev, ok := s.Next()
			if ok {
				ch <- ev
			} else {
				close(ch)
			}
		}()
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("session ended before output %q; got %q", want, b.String())
			}
			b.Write(ev.Data)
		case <-deadline:
			t.Fatalf("timed out waiting for %q; got %q", want, b.String())
		}
	}
	return b.String()
}

// debugDump is every model field rendered in Go syntax. The key must not appear in it.
func debugDump(m Model) []string {
	return []string{fmt.Sprintf("%#v", m)}
}

func paletteNames(items []command) []string {
	var out []string
	for _, c := range items {
		out = append(out, c.name)
	}
	return out
}

// openPaletteWith opens the palette and types query.
func openPaletteWith(t *testing.T, m Model, query string) Model {
	t.Helper()
	m = prefixed(t, m, ':')
	for _, r := range query {
		m, _ = press(t, m, keyRune(r))
	}
	return m
}

// sameNameAgents is two detected agents with one name: the built-in and a
// custom [[agent]] entry.
func sameNameAgents(path string) []agents.Agent {
	return []agents.Agent{
		{Name: "aider", Binary: "aider", Path: path, Found: true},
		{Name: "aider", Binary: "aider", Path: path, Found: true, Custom: true},
	}
}

// custom = true sends the preset to the custom agent only, never the built-in.
func TestPresetCustomFlagAttachesToCustomAgentOnly(t *testing.T) {
	list := sameNameAgents("/bin/true")
	ps := []presets.Preset{{Name: "aider-or", Agent: "aider", Custom: true, KeyEnv: "OR_KEY", Key: presets.KeyKeyring}}
	var n int
	for _, r := range pickerRowsWith(list, ps) {
		if r.isPreset() {
			n++
			if !r.agent.Custom {
				t.Fatalf("custom preset attached to the built-in: %+v", r)
			}
		}
	}
	if n != 1 {
		t.Fatalf("preset lines = %d, want 1", n)
	}
	if a, ok := presetAgent(list, ps[0]); !ok || !a.Custom {
		t.Fatalf("presetAgent = %+v %v, want the custom agent", a, ok)
	}
}

// Without the flag the built-in of that name wins, as before.
func TestPresetWithoutFlagPrefersBuiltin(t *testing.T) {
	list := sameNameAgents("/bin/true")
	ps := []presets.Preset{{Name: "aider-or", Agent: "aider", KeyEnv: "OR_KEY", Key: presets.KeyKeyring}}
	if a, ok := presetAgent(list, ps[0]); !ok || a.Custom {
		t.Fatalf("presetAgent = %+v %v, want the built-in", a, ok)
	}
	for _, r := range pickerRowsWith(list, ps) {
		if r.isPreset() && r.agent.Custom {
			t.Fatal("preset without the flag attached to the custom agent")
		}
	}
}

// A custom-flagged preset whose custom entry is missing says so in the pane,
// even when a built-in of that name is detected.
func TestPresetCustomMissingShowsCustomAgentNotFound(t *testing.T) {
	list := []agents.Agent{{Name: "aider", Binary: "aider", Path: "/bin/true", Found: true}}
	ps := []presets.Preset{{Name: "aider-or", Agent: "aider", Custom: true, KeyEnv: "OR_KEY", Key: presets.KeyKeyring}}
	m := sized(presetModel(t, list, ps, secrets.NewMemory(), []string{"PATH=" + os.Getenv("PATH")}), 100, 30)
	m = openPresetsPane(t, m)
	if v := m.View(); !strings.Contains(v, "custom agent not found") {
		t.Fatalf("pane does not say the custom agent is missing:\n%s", v)
	}
}

// The saved identity of a preset pane must agree with what the preset resolves
// to now; a legacy pane (no flag saved) is accepted only for a preset without the flag.
func TestPresetIdentityMatchesSavedPane(t *testing.T) {
	custom := presets.Preset{Name: "p", Agent: "aider", Custom: true}
	plain := presets.Preset{Name: "p", Agent: "aider"}
	builtin := agents.Agent{Name: "aider"}
	cust := agents.Agent{Name: "aider", Custom: true}
	cases := []struct {
		name  string
		p     presets.Preset
		ag    agents.Agent
		saved bool
		want  bool
	}{
		{"custom preset, custom saved", custom, cust, true, true},
		{"custom preset, builtin saved", custom, cust, false, false},
		{"plain preset, builtin now custom-saved", plain, builtin, true, false},
		{"plain preset, builtin saved", plain, builtin, false, true},
		{"plain preset, legacy custom pane", plain, cust, false, true},
		{"plain preset, custom saved and custom now", plain, cust, true, true},
	}
	for _, c := range cases {
		if got := presetIdentityMatches(c.p, c.ag, c.saved); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
