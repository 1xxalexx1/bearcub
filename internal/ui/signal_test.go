//go:build unix

package ui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// subCmds returns the commands inside a batch or sequence message, so a test
// can run them the way the runtime does. sequenceMsg is unexported in bubbletea,
// so it is read by reflection.
func subCmds(msg tea.Msg) ([]tea.Cmd, bool) {
	if bm, ok := msg.(tea.BatchMsg); ok {
		return bm, true
	}
	v := reflect.ValueOf(msg)
	t := reflect.TypeOf(msg)
	if t == nil || t.PkgPath() != bubbleteaPkg || t.Name() != "sequenceMsg" || v.Kind() != reflect.Slice {
		return nil, false
	}
	var out []tea.Cmd
	for i := 0; i < v.Len(); i++ {
		c, _ := v.Index(i).Interface().(tea.Cmd)
		out = append(out, c)
	}
	return out, true
}

// runCmdTree runs cmd and everything it produces, feeding each message back
// into the model. It reports whether a tea.QuitMsg was reached and the window
// titles that were set. Timer commands are not run.
func runCmdTree(t *testing.T, m Model, cmd tea.Cmd) (Model, bool, []string) {
	t.Helper()
	quit := false
	var titles []string
	var walk func(c tea.Cmd, depth int)
	walk = func(c tea.Cmd, depth int) {
		if c == nil || isTimerCmd(c) {
			return
		}
		if depth > 50 {
			t.Fatal("command tree too deep")
		}
		msg := c()
		if subs, ok := subCmds(msg); ok {
			for _, s := range subs {
				walk(s, depth+1)
			}
			return
		}
		if _, ok := msg.(tea.QuitMsg); ok {
			quit = true
			return
		}
		if msg == nil {
			return
		}
		if isWindowTitleMsg(msg) {
			titles = append(titles, reflect.ValueOf(msg).String())
			return
		}
		next, sub := m.Update(msg)
		m = next.(Model)
		walk(sub, depth+1)
	}
	walk(cmd, 0)
	return m, quit, titles
}

func TestTermSignalQuitsWithoutPromptSavesAndStopsChild(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(t.TempDir(), "w.toml")
			m := New(stubDetector{}).WithWorkspace(file, dir, nil)
			m, _ = update(t, m, detectedMsg{scan: 0, agents: catAgents})
			m = sized(m, 80, 24)
			m = launch(t, m)
			cat := m.cur().panes[0].session
			if m.windowTitle == "" {
				t.Fatal("the window title should be set while cat runs")
			}
			// A ctrl-a q prompt is open when the signal comes: the signal
			// replaces it and does not answer it.
			m, _ = press(t, m, ctrlA())
			m, _ = press(t, m, keyRune('q'))
			if !m.quitAsk {
				t.Fatal("ctrl-a q with a live agent should ask first")
			}
			m, cmd := update(t, m, TermMsg{Sig: sig})
			if m.quitAsk {
				t.Fatal("a signal must not leave the quit prompt open")
			}
			m, quit, titles := runCmdTree(t, m, cmd)
			if !quit {
				t.Fatal("the signal quit did not end in tea.QuitMsg")
			}
			assertSessionOver(t, cat)
			ws, err := workspace.Load(file, dir)
			if err != nil || ws == nil || len(ws.Tabs) != 1 {
				t.Fatalf("layout not saved: %v %+v", err, ws)
			}
			if got := ws.Tabs[0].Root; !got.IsLeaf() && got.Kind != workspace.KindPTY || got.Agent != "cat" {
				t.Fatalf("saved tree = %+v, want the cat pane", got)
			}
			if m.TermSignal() != sig {
				t.Fatalf("TermSignal = %v, want %v", m.TermSignal(), sig)
			}
			if !containsString(titles, "") {
				t.Fatalf("window title was not cleared: titles set %q", titles)
			}
			if m.windowTitle != "" {
				t.Fatalf("model still holds window title %q", m.windowTitle)
			}
			if m.SaveErr() != nil {
				t.Fatalf("SaveErr = %v", m.SaveErr())
			}
		})
	}
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestTermSignalWithWindowTitleOffNeverTouchesTitle(t *testing.T) {
	m := detectModel(catAgents)
	m.windowTitleOff = true
	m = launch(t, m)
	m, cmd := update(t, m, TermMsg{Sig: syscall.SIGTERM})
	_, quit, titles := runCmdTree(t, m, cmd)
	if !quit {
		t.Fatal("signal quit did not end")
	}
	if len(titles) != 0 {
		t.Fatalf("window_title off: titles set %q", titles)
	}
}

func TestSecondTermSignalExitsAtOnce(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(t.TempDir(), "w.toml")
	m := New(stubDetector{}).WithWorkspace(file, dir, nil)
	m, _ = update(t, m, detectedMsg{scan: 0, agents: catAgents})
	m = sized(m, 80, 24)
	m = launch(t, m)
	m, _ = update(t, m, TermMsg{Sig: syscall.SIGTERM})
	// The first quit's command is never run: the second signal must not wait for it.
	m, cmd := update(t, m, TermMsg{Sig: syscall.SIGTERM})
	m, quit, _ := runCmdTree(t, m, cmd)
	if !quit {
		t.Fatal("second signal must end the program at once")
	}
	if m.SaveErr() != nil {
		t.Fatalf("SaveErr = %v", m.SaveErr())
	}
	ws, err := workspace.Load(file, dir)
	if err != nil || ws == nil || len(ws.Tabs) != 1 || ws.Tabs[0].Root.Agent != "cat" {
		t.Fatalf("second signal must still write the layout: %v %+v", err, ws)
	}
}

func TestTermCapExitsWhenLaunchNeverReports(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(t.TempDir(), "w.toml")
	m := New(stubDetector{}).WithWorkspace(file, dir, nil)
	m, _ = update(t, m, detectedMsg{scan: 0, agents: catAgents})
	m = sized(m, 80, 24)
	m, startCmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if startCmd == nil || !m.cur().panes[0].starting {
		t.Fatal("enter should leave the pane starting")
	}
	m, cmd := update(t, m, TermMsg{Sig: syscall.SIGHUP})
	if cmd == nil {
		t.Fatal("signal quit must return a command")
	}
	// The launch never reports and the quit wait is not over: the cap ends it.
	m, cmd = update(t, m, termCapMsg{})
	m, quit, _ := runCmdTree(t, m, cmd)
	if !quit {
		t.Fatal("termCap must exit whatever is still starting")
	}
	if m.SaveErr() == nil || !strings.Contains(m.SaveErr().Error(), "timed out") {
		t.Fatalf("a layout that was not saved must say so, got %v", m.SaveErr())
	}
	if m.TermSignal() != syscall.SIGHUP {
		t.Fatalf("TermSignal = %v", m.TermSignal())
	}
}

func TestTermMsgWithoutQuitHasNoEffectOnCap(t *testing.T) {
	m := detectModel(catAgents)
	next, cmd := m.Update(termCapMsg{})
	if cmd != nil {
		t.Fatal("termCap without a signal quit must do nothing")
	}
	if next.(Model).TermSignal() != 0 {
		t.Fatal("no signal was received")
	}
}

// TestTermCapKeepsASaveThatFinishedBeforeTheCap: the quit's save is written,
// then a child's stop hangs, so quitDoneMsg never comes. The cap must keep the
// save and not report a timeout.
func TestTermCapKeepsASaveThatFinishedBeforeTheCap(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(t.TempDir(), "w.toml")
	m := New(stubDetector{}).WithWorkspace(file, dir, nil)
	release := make(chan struct{})
	defer close(release)
	// A stop that hangs until the test ends. It runs after the save.
	m.quitStops = []func(){func() { <-release }}
	m, cmd := update(t, m, TermMsg{Sig: syscall.SIGTERM})
	subs, ok := subCmds(cmd())
	if !ok || len(subs) != 2 {
		t.Fatalf("signal quit should batch the final command and the cap, got %v", ok)
	}
	// The final command saves, then blocks on the stop: run it in the background.
	go subs[0]()
	deadline := time.Now().Add(5 * time.Second)
	for _, err := os.Stat(file); err != nil; _, err = os.Stat(file) {
		if time.Now().After(deadline) {
			t.Fatal("the save was never written")
		}
		time.Sleep(10 * time.Millisecond)
	}
	m, next := update(t, m, termCapMsg{})
	if m.SaveErr() != nil {
		t.Fatalf("SaveErr = %v; a save that finished must not be reported as a timeout", m.SaveErr())
	}
	m, quit, _ := runCmdTree(t, m, next)
	if !quit {
		t.Fatal("termCap must still end the program")
	}
	if m.TermSignal() != syscall.SIGTERM {
		t.Fatalf("TermSignal = %v", m.TermSignal())
	}
	ws, err := workspace.Load(file, dir)
	if err != nil || ws == nil || len(ws.Tabs) != 1 {
		t.Fatalf("layout not saved: %v %+v", err, ws)
	}
}

// TestSecondSignalExitsWithItsOwnCode: a SIGINT that comes after a SIGTERM quit
// has begun exits with 130, and still writes the layout.
func TestSecondSignalExitsWithItsOwnCode(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(t.TempDir(), "w.toml")
	m := New(stubDetector{}).WithWorkspace(file, dir, nil)
	m, _ = update(t, m, TermMsg{Sig: syscall.SIGTERM})
	m, cmd := update(t, m, TermMsg{Sig: syscall.SIGINT})
	m, quit, _ := runCmdTree(t, m, cmd)
	if !quit {
		t.Fatal("second signal must end the program")
	}
	if m.TermSignal() != syscall.SIGINT {
		t.Fatalf("TermSignal = %v, want SIGINT (exit 130)", m.TermSignal())
	}
	if ws, err := workspace.Load(file, dir); err != nil || ws == nil {
		t.Fatalf("second signal must write the layout: %v", err)
	}
}
