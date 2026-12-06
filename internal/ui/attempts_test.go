//go:build unix

package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Attempts are counted only when something is sent or relaunched, and a pane
// whose agent keeps printing gives up after counted fire checks. Those checks are
// attempts too, so the count restarts an hour (episodeGap) after the last counted
// attempt, not only after the last fire.

// printingUntilGaveUp arms a claude limit and then makes the agent print at every
// fire check, so each check counts an attempt and nothing is sent. It returns the
// model with the episode gave up.
func printingUntilGaveUp(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
	t.Helper()
	m = redraw(t, m, claudeFrame("usage limit reached"))
	deliver := func(msg tea.Msg) Model {
		next, _ := m.Update(msg)
		return next.(Model)
	}
	m = deliver(s.msgs[len(s.msgs)-1]) // first look: starts the idle measurement
	for k := 1; k <= 2; k++ {
		*now = now.Add(time.Second)
		m = raw(t, m, "work step\r\n")
		m = deliver(s.msgs[len(s.msgs)-1]) // the screen changed: an attempt, no send
	}
	return m
}

// TestStuckGiveUpRecoversAfterAnHour is the review's stuck scenario: the pane gave
// up because the agent kept printing, and no fire was ever sent. An hour after its
// last counted attempt, turning auto-resume off and on starts a new count and the
// limit arms again. Before the fix the count never expired (it keyed on lastFire,
// which is zero), so the pane stayed gave up.
func TestStuckGiveUpRecoversAfterAnHour(t *testing.T) {
	cfg := guardCfg()
	cfg.MaxAttempts = 2
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = printingUntilGaveUp(t, m, s, now)
	p := m.cur().panes[0]
	if p.limit == nil || !p.limit.gaveUp || p.attempts != 2 || !p.lastFire.IsZero() {
		t.Fatalf("precondition: want gave up after 2 counted checks with no fire, got limit %+v attempts %d lastFire %v",
			p.limit, p.attempts, p.lastFire)
	}
	*now = now.Add(episodeGap - time.Minute)
	m = toggleAR(t, m) // off
	m = toggleAR(t, m) // on, inside the hour since the last counted attempt
	if p := m.cur().panes[0]; !p.limit.gaveUp || p.waiting() {
		t.Fatalf("toggle on inside the hour re-armed a gave-up episode: limit %+v", p.limit)
	}
	*now = now.Add(2 * time.Minute)
	m = toggleAR(t, m) // off
	m = toggleAR(t, m) // on, more than an hour after the last counted attempt
	if p := m.cur().panes[0]; p.limit == nil || p.limit.gaveUp || !p.waiting() || p.attempts != 0 {
		t.Fatalf("toggle on after the hour: limit %+v attempts %d (want armed, attempts 0)", p.limit, p.attempts)
	}
}

// TestToggleOnNeverFiredGaveUpPaneResetsAfterAnHour: a pane that never fired has
// its count restart on toggle-on only once an hour has passed since its last
// counted attempt. Inside the hour the count stays; after it, toggling resets it.
func TestToggleOnNeverFiredGaveUpPaneResetsAfterAnHour(t *testing.T) {
	cfg := guardCfg()
	cfg.MaxAttempts = 2
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = printingUntilGaveUp(t, m, s, now)
	if p := m.cur().panes[0]; !p.lastFire.IsZero() || !p.limit.gaveUp {
		t.Fatalf("precondition: never-fired gave-up pane: lastFire %v limit %+v", p.lastFire, p.limit)
	}
	m = toggleAR(t, m) // off
	*now = now.Add(episodeGap + time.Second)
	m = toggleAR(t, m) // on
	if p := m.cur().panes[0]; p.attempts != 0 || p.limit.gaveUp || !p.waiting() {
		t.Fatalf("never-fired pane toggled on after an hour: attempts %d gaveUp %v waiting %v",
			p.attempts, p.limit.gaveUp, p.waiting())
	}
}

// TestSkippedFireCountsNothingAndStartsNoCooldown: a fire that finds the pane no
// longer running an agent is skipped. It is not an attempt, it does not set the
// last fire, and so it starts no cooldown and no count.
func TestSkippedFireCountsNothingAndStartsNoCooldown(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	p := &m.cur().panes[0]
	if p.limit == nil || !p.limit.scheduled {
		t.Fatal("precondition: the copy did not arm")
	}
	id := p.limit.id
	p.session = nil // the pane no longer runs an agent
	next, _ := m.Update(resumeMsg{pane: p.id, episode: id})
	m = next.(Model)
	*now = now.Add(time.Second)
	p = &m.cur().panes[0]
	if !strings.Contains(m.notice, "no longer runs an agent") {
		t.Fatalf("notice = %q, want the skipped fire", m.notice)
	}
	if p.attempts != 0 || !p.lastFire.IsZero() || m.inCooldown(p) {
		t.Fatalf("a skipped fire counted: attempts %d lastFire %v cooldown %v", p.attempts, p.lastFire, m.inCooldown(p))
	}
	_ = s
}
