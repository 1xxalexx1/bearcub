//go:build unix

package ui

import (
	"testing"
	"time"

	"github.com/1xxalexx1/bearcub/internal/layout"
	"github.com/1xxalexx1/bearcub/internal/notify"
)

// forgetRig is a model with one tab holding two panes, a 10s quiet period and
// the fake clock at t0. It returns the model, the id of the original pane and
// the id of the split pane (focused).
func forgetRig(t *testing.T) (Model, *time.Time, int, int) {
	t.Helper()
	now := t0
	m := withClock(detectModel(catAgents), &now)
	m.notifyLimit = notify.NewLimiter(10 * time.Second)
	a := m.cur().focus
	next, _ := m.split(layout.Vertical)
	m = next.(Model)
	b := m.cur().focus
	if len(m.cur().panes) != 2 || a == b {
		t.Fatalf("split gave %d panes, focus %d", len(m.cur().panes), b)
	}
	return m, &now, a, b
}

// quietHeld reports whether a second notification of kind e for pane id at
// now+1s is held back by the window that was opened at t0.
func quietHeld(m Model, now time.Time, id int, e notify.Event) bool {
	return !m.notifyLimit.Allow(id, e, now.Add(time.Second))
}

func TestClosePaneForgetsItsQuietWindows(t *testing.T) {
	m, now, a, b := forgetRig(t)
	// Three notices in all: the burst limit is five across panes, and the
	// checks below record up to two more.
	for _, e := range []notify.Event{notify.Done, notify.Waiting} {
		m.notifyLimit.Allow(b, e, *now)
	}
	m.notifyLimit.Allow(a, notify.Done, *now)
	next, _ := m.closeFocused()
	m = next.(Model)
	if m.cur().index(b) >= 0 {
		t.Fatalf("pane %d still in the tab after close", b)
	}
	for _, e := range []notify.Event{notify.Done, notify.Waiting} {
		if quietHeld(m, *now, b, e) {
			t.Errorf("closed pane %d kept its %s window", b, e)
		}
	}
	if !quietHeld(m, *now, a, notify.Done) {
		t.Error("closing pane b cleared the window of pane a")
	}
}

func TestCloseTabForgetsEveryPaneOfTheTab(t *testing.T) {
	m, now, a, b := forgetRig(t)
	next, _ := m.newTabCmd()
	m = next.(Model)
	c := m.cur().focus
	m.active = 0
	for _, id := range []int{a, b, c} {
		m.notifyLimit.Allow(id, notify.Done, *now)
	}
	next, _ = m.closeTab()
	m = next.(Model)
	if len(m.tabs) != 1 {
		t.Fatalf("tabs = %d after close, want 1", len(m.tabs))
	}
	for _, id := range []int{a, b} {
		if quietHeld(m, *now, id, notify.Done) {
			t.Errorf("pane %d of the closed tab kept its window", id)
		}
	}
	if !quietHeld(m, *now, c, notify.Done) {
		t.Error("closing tab 1 cleared the window of a pane in tab 2")
	}
}

func TestBreakPaneKeepsItsQuietWindow(t *testing.T) {
	m, now, _, b := forgetRig(t)
	m.notifyLimit.Allow(b, notify.Done, *now)
	m, _ = m.breakPane()
	if len(m.tabs) != 2 || m.cur().panes[0].id != b {
		t.Fatalf("break-pane did not move pane %d to a new tab", b)
	}
	if !quietHeld(m, *now, b, notify.Done) {
		t.Fatal("a moved pane lost its quiet window")
	}
}

// Pane ids come from a counter that only grows, so a closed pane's id is never
// handed to a new pane in the same session.
func TestClosedPaneIDIsNotReused(t *testing.T) {
	m, _, _, b := forgetRig(t)
	next, _ := m.closeFocused()
	m = next.(Model)
	next, _ = m.split(layout.Vertical)
	m = next.(Model)
	if got := m.cur().focus; got == b {
		t.Fatalf("new pane reused closed id %d", b)
	}
}
