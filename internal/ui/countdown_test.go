//go:build unix

package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/resume"
)

func TestCountdownText(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"},
		{-5 * time.Second, "0s"},
		{42 * time.Second, "42s"},
		{59*time.Second + 900*time.Millisecond, "59s"},
		{time.Minute, "1m00s"},
		{4*time.Minute + 12*time.Second, "4m12s"},
		{4*time.Minute + 12*time.Second + 700*time.Millisecond, "4m12s"},
		{59*time.Minute + 59*time.Second, "59m59s"},
		{time.Hour, "1h00m"},
		{time.Hour + 5*time.Minute, "1h05m"},
		{2*time.Hour + 59*time.Minute + 59*time.Second, "2h59m"},
	}
	for _, c := range cases {
		if got := countdownText(c.d); got != c.want {
			t.Errorf("countdownText(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

// waitingModel is a claude pane whose limit (reset 3pm, so 3h00m + 1m jitter
// from 12:00) is armed and waiting.
func waitingModel(t *testing.T) (Model, *time.Time, *scheduled) {
	t.Helper()
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "Claude usage limit reached. Your limit will reset at 3pm\r\n")
	if !m.cur().panes[0].waiting() {
		t.Fatalf("pane is not waiting: %+v", m.cur().panes[0].limit)
	}
	return m, now, s
}

func TestCountdownInPaneTitleAndSidebarFollowsClock(t *testing.T) {
	m, now, _ := waitingModel(t)
	p := m.cur().panes[0]
	if title := paneTitle(p, defaultPrefixName, m.clock(), 200); !strings.HasSuffix(title, "⟳ 3h01m") {
		t.Fatalf("title %q does not end with the countdown", title)
	}
	*now = now.Add(time.Hour)
	if title := paneTitle(p, defaultPrefixName, m.clock(), 200); !strings.HasSuffix(title, "⟳ 2h01m") {
		t.Fatalf("title after an hour %q", title)
	}
	if got := sideState(p, m.clock()); got != "resumes 2h01m" {
		t.Fatalf("sidebar state = %q, want %q", got, "resumes 2h01m")
	}
}

func TestCountdownGoneWhenNotWaiting(t *testing.T) {
	m, _, _ := waitingModel(t)
	p := m.cur().panes[0]
	p.limit.scheduled = false
	if title := paneTitle(p, defaultPrefixName, m.clock(), 200); strings.Contains(title, "⟳ ") {
		t.Fatalf("unscheduled limit shows a countdown: %q", title)
	}
	p.limit.scheduled = true
	p.limit.gaveUp = true
	if p.waiting() {
		t.Fatal("a given-up episode is waiting")
	}
}

func TestCountdownTickStartsSharedAndStops(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	if s.ticks != 0 {
		t.Fatalf("ticks = %d before any limit, want 0", s.ticks)
	}
	m = screen(t, m, "Claude usage limit reached. Your limit will reset at 3pm\r\n")
	if s.ticks != 1 {
		t.Fatalf("ticks = %d after the limit armed, want 1", s.ticks)
	}
	// A second output batch while the tick is pending does not start another.
	m = screen(t, m, "more output\r\n")
	if s.ticks != 1 {
		t.Fatalf("ticks = %d with a tick pending, want 1", s.ticks)
	}
	// Each delivery re-arms while a pane still waits.
	next, _ := m.Update(countdownMsg{})
	m = next.(Model)
	if s.ticks != 2 {
		t.Fatalf("ticks = %d after one delivery, want 2", s.ticks)
	}
	// The wait ends (no pane waiting): the next delivery does not re-arm.
	m.cur().panes[0].limit = nil
	next, _ = m.Update(countdownMsg{})
	m = next.(Model)
	if s.ticks != 2 {
		t.Fatalf("tick re-armed with nothing waiting: ticks=%d", s.ticks)
	}
	if m.countTicking {
		t.Fatal("countTicking still set after the last wait ended")
	}
}

func TestCountdownNoTickWhenNothingWaits(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = false // limit is flagged, not armed
	m, _, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "Claude usage limit reached. Your limit will reset at 3pm\r\n")
	if p := m.cur().panes[0]; p.limit == nil || p.waiting() {
		t.Fatalf("expected a flagged, unarmed limit, got %+v", p.limit)
	}
	for i := 0; i < 3; i++ {
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
		m = next.(Model)
	}
	if s.ticks != 0 {
		t.Fatalf("ticks = %d with nothing waiting, want 0", s.ticks)
	}
}
