//go:build unix

package ui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/secrets"
)

// argvScript writes its arguments, NUL-terminated, to the file argv in its
// own directory and exits. It is the stand-in for a user-defined agent.
func argvScript(t *testing.T) (path, argvFile string) {
	t.Helper()
	dir := t.TempDir()
	argvFile = filepath.Join(dir, "argv")
	path = filepath.Join(dir, "aider")
	body := "#!/bin/sh\nprintf '%s\\0' \"$@\" > '" + argvFile + "'\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, argvFile
}

// readArgv waits for the script to write argv and returns its arguments.
func readArgv(t *testing.T, file string) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(file)
		if err == nil && len(data) > 0 {
			return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
		}
		if time.Now().After(deadline) {
			t.Fatalf("the fake agent did not write %s: %v", file, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// customAider is a detected user-defined agent with fixed and resume args.
func customAider(path string) agents.Agent {
	return agents.Agent{
		Name: "aider", Binary: "aider", Path: path, Found: true, Custom: true,
		Args:       []string{"--no-auto-commits", "$(touch /nonexistent/never)"},
		ResumeArgs: []string{"--restore-chat-history"},
	}
}

// selectLabel moves the focused picker to the line with the given label.
func selectLabel(t *testing.T, m Model, label string) Model {
	t.Helper()
	for i, r := range m.rows() {
		if r.label() == label {
			m.cur().panes[0].selectRow(m.rows(), i)
			return m
		}
	}
	t.Fatalf("no picker line %q in %v", label, labels(m))
	return m
}

func TestCustomAgentRowsInPicker(t *testing.T) {
	path, _ := argvScript(t)
	list := []agents.Agent{
		customAider(path),
		{Name: "ghost", Binary: "ghost"},
	}
	m := detectModel(list)
	got := labels(m)
	for _, want := range []string{"aider", "aider · resume last", "ghost"} {
		if !slices.Contains(got, want) {
			t.Fatalf("picker lines %v have no %q", got, want)
		}
	}
	view := m.View()
	if !strings.Contains(view, "aider") || !strings.Contains(view, "found") || !strings.Contains(view, "missing") {
		t.Fatalf("picker does not show found/missing custom rows:\n%s", view)
	}
}

func TestCustomAgentLaunchRunsExactArgv(t *testing.T) {
	path, argvFile := argvScript(t)
	m := detectModel([]agents.Agent{customAider(path)})
	m.startPTY = defaultPTYStart
	m = selectLabel(t, m, "aider")
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("enter did not start the agent")
	}
	msg, ok := msgOf(cmd).(startedMsg)
	if !ok || msg.err != nil {
		t.Fatalf("start = %T %v", msgOf(cmd), msg.err)
	}
	applyStarted(t, m, msg)
	want := []string{"--no-auto-commits", "$(touch /nonexistent/never)"}
	if got := readArgv(t, argvFile); !equalStrings(got, want) {
		t.Fatalf("argv = %q, want %q", got, want)
	}
}

func TestCustomAgentResumeRowAddsResumeArgs(t *testing.T) {
	path, argvFile := argvScript(t)
	m := detectModel([]agents.Agent{customAider(path)})
	m.startPTY = defaultPTYStart
	m = selectLabel(t, m, "aider · resume last")
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	msg, ok := msgOf(cmd).(startedMsg)
	if !ok || msg.err != nil {
		t.Fatalf("start = %T %v", msgOf(cmd), msg.err)
	}
	applyStarted(t, m, msg)
	want := []string{"--no-auto-commits", "$(touch /nonexistent/never)", "--restore-chat-history"}
	if got := readArgv(t, argvFile); !equalStrings(got, want) {
		t.Fatalf("argv = %q, want %q", got, want)
	}
}

func TestCustomAgentArgsAreNotInterpretedByAShell(t *testing.T) {
	path, argvFile := argvScript(t)
	victim := filepath.Join(t.TempDir(), "x")
	a := customAider(path)
	a.Args = []string{"$(touch " + victim + ")", "a;touch " + victim, "`touch " + victim + "`"}
	m := detectModel([]agents.Agent{a})
	m.startPTY = defaultPTYStart
	m = selectLabel(t, m, "aider")
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	msg, ok := msgOf(cmd).(startedMsg)
	if !ok || msg.err != nil {
		t.Fatalf("start failed: %v", msg.err)
	}
	applyStarted(t, m, msg)
	got := readArgv(t, argvFile)
	if len(got) != 3 || got[0] != a.Args[0] {
		t.Fatalf("argv = %q: the arguments must arrive literally", got)
	}
	if _, err := os.Stat(victim); err == nil {
		t.Fatal("a shell ran the argument: the victim file was created")
	}
}

func TestCustomAgentPresetLaunchAddsAgentArgs(t *testing.T) {
	path, argvFile := argvScript(t)
	store := secrets.NewMemory()
	if err := store.Set("aider-or", canaryKey); err != nil {
		t.Fatal(err)
	}
	ps := []presets.Preset{{Name: "aider-or", Agent: "aider", KeyEnv: "BEARCUB_TEST_KEY", Key: presets.KeyKeyring, Args: []string{"--yolo"}}}
	a := customAider(path)
	a.Args = []string{"--no-auto-commits"}
	m := presetModel(t, []agents.Agent{a}, ps, store, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()})
	m = selectPreset(t, m, "aider-or")
	m, msg := startPreset(t, m)
	if msg.err != nil {
		t.Fatalf("start failed: %v", msg.err)
	}
	applyStarted(t, m, msg)
	got := readArgv(t, argvFile)
	want := []string{"--yolo", "--no-auto-commits"}
	if !equalStrings(got, want) {
		t.Fatalf("argv = %q, want %q (preset args, then agent args)", got, want)
	}
	if strings.Contains(strings.Join(got, " "), canaryKey) {
		t.Fatal("the key reached the argv")
	}
}

func TestCustomAgentRestoreFindsByNameOrReportsNotFound(t *testing.T) {
	path, _ := argvScript(t)

	// Present: the restored pane launches the custom agent again.
	m := detectModel([]agents.Agent{customAider(path)})
	m.cur().panes[0].want = &restoreSpec{agent: "aider"}
	m.relaunchPending()
	if p := m.cur().panes[0]; p.kind != kindSession || p.name != "aider" {
		t.Fatalf("restored pane = kind %v name %q, want a session for aider", p.kind, p.name)
	}

	// Gone from config.toml: the existing not-found path, the pane stays a picker.
	m = detectModel([]agents.Agent{{Name: "claude", Binary: "claude"}})
	m.cur().panes[0].want = &restoreSpec{agent: "aider"}
	m.relaunchPending()
	p := m.cur().panes[0]
	if p.kind != kindPicker || !strings.Contains(p.err, "could not restart aider: not found") {
		t.Fatalf("pane = kind %v err %q", p.kind, p.err)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A picker line for an absolute binary that cannot run says why: "not
// executable" or "is a directory", not "not found".
func TestPickerSaysNotExecutableAndDirectory(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain-agent")
	if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "dir-agent")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	d := agents.Detector{
		Specs: []agents.Spec{
			{Name: "plain-agent", Binary: plain},
			{Name: "dir-agent", Binary: sub},
		},
		Timeout:  time.Second,
		LookPath: exec.LookPath,
	}
	m := detectModel(d.Detect(context.Background()))
	view := m.View()
	for name, want := range map[string]string{"plain-agent": "not executable", "dir-agent": "is a directory"} {
		line := lineWith(view, name)
		if !strings.Contains(line, want) || strings.Contains(line, "not found") {
			t.Fatalf("picker line for %s = %q, want %q and no \"not found\"", name, line, want)
		}
	}
}

// A version with an OSC 52 sequence is drawn as plain text: the picker frame
// has no escape introducer, BEL or C1 control from the version.
func TestPickerVersionIsSanitized(t *testing.T) {
	list := []agents.Agent{{
		Name: "evil", Binary: "evil", Path: "/usr/bin/evil", Found: true,
		Version: "\x1b]52;c;Zg\a 1.2.3",
	}}
	view := detectModel(list).View()
	if !strings.Contains(view, "1.2.3") {
		t.Fatalf("picker lost the version:\n%s", view)
	}
	if strings.Contains(view, "\x1b]") || strings.Contains(view, "\a") {
		t.Fatalf("picker frame carries an OSC sequence:\n%q", view)
	}
	for _, r := range view {
		if r >= 0x80 && r <= 0x9f {
			t.Fatalf("picker frame has C1 control %U", r)
		}
	}
}

// lineWith returns the first line of s that contains sub, or "".
func lineWith(s, sub string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, sub) {
			return l
		}
	}
	return ""
}
