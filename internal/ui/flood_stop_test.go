//go:build unix

package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/1xxalexx1/bearcub/internal/agents"
)

// floodAgents is a fake agent that prints "y" lines without end and never
// exits. Nothing reads its output in these tests, so its events channel fills.
func floodAgents(t *testing.T) []agents.Agent {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	path := filepath.Join(t.TempDir(), "flood")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nwhile :; do echo y; done\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return []agents.Agent{{Name: "flood", Binary: "flood", Path: path, Found: true}}
}

// withinOrFail runs f and fails the test if it has not returned in d.
func withinOrFail(t *testing.T, d time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s did not return within %s", what, d)
	}
}

func TestClosingFloodingPaneReturns(t *testing.T) {
	m := detectModel(floodAgents(t))
	m = launch(t, m)
	sess := m.cur().panes[0].session
	time.Sleep(500 * time.Millisecond) // the flood fills the events buffer

	m, _ = pressPrefix(t, m, 'x') // a running child asks first
	m, cmd := press(t, m, keyRune('y'))
	if cmd == nil {
		t.Fatal("closing a running pane returned no command")
	}
	withinOrFail(t, 6*time.Second, "closing a flooding pane", func() { collect(cmd) })
	assertSessionOver(t, sess)
}

func TestQuitWithFloodingPanesCompletes(t *testing.T) {
	m := detectModel(floodAgents(t))
	m = launch(t, m)
	first := m.cur().panes[0].session
	m = prefixed(t, m, '|')
	m = launch(t, m)
	second := m.cur().panes[1].session
	time.Sleep(500 * time.Millisecond)

	m, _ = pressKeys(t, m, ctrlA(), keyRune('q'))
	m, cmd := press(t, m, keyRune('y'))
	m = finishQuit(t, m, cmd) // fails after 5s if the stops hang
	assertSessionOver(t, first)
	assertSessionOver(t, second)
}
