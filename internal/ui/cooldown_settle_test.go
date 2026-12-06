//go:build unix

package ui

import (
	"strings"
	"testing"
	"time"
)

// A cooling copy is settled at the end of its cooldown by the same check the fire
// path makes (limitTail): if a limit line the fire would answer is on the screen,
// the episode arms, even when it is not the copy that was cooling.
func TestCoolingSettlesOnTheLimitLineThatIsOnScreen(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	if p := m.cur().panes[0]; p.limit == nil || !p.limit.cooling {
		t.Fatalf("precondition: copy within the cooldown is not cooling: %+v", p.limit)
	}
	// During the cooldown the screen shows another limit line; the cooling episode
	// stays, and the new line is the one a fire would answer at the end of it.
	m = redraw(t, m, claudeFrame("rate limit reached"))
	*now = now.Add(postFireCooldown)
	m = tickCountdown(m)
	p := m.cur().panes[0]
	if p.limit == nil || p.limit.cooling || !p.waiting() {
		t.Fatalf("cooldown over with a limit line on screen: not armed, limit %+v", p.limit)
	}
	if !strings.Contains(p.limit.hit.Line, "rate limit") {
		t.Fatalf("the episode kept the old copy %q, want the line on screen", p.limit.hit.Line)
	}
}

// A cooled copy with no usable reset time arms at the end of its cooldown: the
// cooldown was the wait, so the resume is due after the configured jitter, not
// after the doubled fallback wait.
func TestCooledCopyWithNoResetArmsAtCooldownEndWithJitter(t *testing.T) {
	cfg := guardCfg()
	cfg.Jitter = 7 * time.Second
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	*now = now.Add(postFireCooldown)
	m = tickCountdown(m)
	if p := m.cur().panes[0]; !p.waiting() {
		t.Fatalf("cooldown over: the copy did not arm: limit %+v", p.limit)
	}
	if got := lastDelay(t, s); got != cfg.Jitter {
		t.Fatalf("delay after the cooldown = %v, want the jitter %v (no fallback wait)", got, cfg.Jitter)
	}
}

// A cooled copy whose reset time is still ahead at the end of its cooldown is due
// at that reset, plus jitter, as a copy with a reset always is.
func TestCooledCopyWithLaterResetWaitsForTheReset(t *testing.T) {
	cfg := guardCfg()
	cfg.Jitter = 7 * time.Second
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	m = pushOutOfStatus(t, m, now)
	printed := *now
	m = raw(t, m, "usage limit reached · resets in 30m\r\n")
	*now = now.Add(postFireCooldown)
	m = tickCountdown(m)
	p := m.cur().panes[0]
	if !p.waiting() {
		t.Fatalf("cooldown over: the copy did not arm: limit %+v", p.limit)
	}
	want := printed.Add(30*time.Minute + cfg.Jitter).Sub(*now)
	if got := lastDelay(t, s); got != want {
		t.Fatalf("delay = %v, want reset + jitter from the cooldown end = %v", got, want)
	}
}

// A cooled copy whose reset passed during the cooldown is due at once (plus
// jitter), not after the fallback wait.
func TestCooledCopyWithPastResetArmsAtCooldownEnd(t *testing.T) {
	cfg := guardCfg()
	cfg.Jitter = 7 * time.Second
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached · resets in 5m\r\n")
	*now = now.Add(postFireCooldown)
	m = tickCountdown(m)
	if p := m.cur().panes[0]; !p.waiting() {
		t.Fatalf("cooldown over: the copy did not arm: limit %+v", p.limit)
	}
	if got := lastDelay(t, s); got != cfg.Jitter {
		t.Fatalf("delay = %v, want the jitter %v (the reset is past)", got, cfg.Jitter)
	}
}
