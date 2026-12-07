//go:build unix

package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/1xxalexx1/bearcub/internal/claudejson"
	"github.com/1xxalexx1/bearcub/internal/resume"
)

// The post-fire cooldown is one gate (armGate) on every arm path: a copy within
// postFireCooldown of a resume is shown as cooling and never armed, whether it
// came from the screen, a chat turn, a toggle, an unpause or a restart. The
// countdown tick ends the cooling once the cooldown is over.

// toggleAR is {prefix} R, the per-pane auto-resume toggle.
func toggleAR(t *testing.T, m Model) Model {
	t.Helper()
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune('R'))
	return m
}

// tickCountdown delivers the shared countdown tick at the clock's current time.
func tickCountdown(m Model) Model {
	next, _ := m.Update(countdownMsg{})
	return next.(Model)
}

// Item 1: a copy flagged while auto-resume is off, inside the cooldown, is
// cooling. Turning auto-resume on does not arm it.
func TestToggleOnInsideCooldownDoesNotArm(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	m = toggleAR(t, m) // off
	*now = now.Add(time.Minute)
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	if p := m.cur().panes[0]; p.limit == nil || !p.limit.cooling {
		t.Fatalf("a copy flagged inside the cooldown with auto-resume off is not cooling: limit %+v", p.limit)
	}
	base := len(s.msgs)
	m = toggleAR(t, m) // on
	if p := m.cur().panes[0]; p.waiting() || len(s.msgs) != base {
		t.Fatalf("toggling on inside the cooldown armed a resume: waiting %v, new ticks %d", p.waiting(), len(s.msgs)-base)
	}
}

// Item 1: a cooling copy is re-evaluated when the cooldown ends, on the countdown
// tick. The copy still in the status area arms.
func TestCoolingArmsOnTheTickAfterCooldownWhenCopyStays(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	if p := m.cur().panes[0]; p.limit == nil || !p.limit.cooling {
		t.Fatalf("precondition: copy within the cooldown is not cooling: %+v", p.limit)
	}
	*now = now.Add(postFireCooldown)
	m = tickCountdown(m)
	if p := m.cur().panes[0]; p.limit == nil || p.limit.cooling || !p.waiting() {
		t.Fatalf("after the cooldown the copy on screen did not arm: limit %+v", p.limit)
	}
}

// Item 1: the tick ends cooling without arming when the copy has left the status
// area: nothing is scheduled and the episode is gone.
func TestCoolingEndsWithoutArmingWhenCopyIsGone(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	if p := m.cur().panes[0]; p.limit == nil || !p.limit.cooling {
		t.Fatalf("precondition: copy within the cooldown is not cooling: %+v", p.limit)
	}
	m = redraw(t, m, claudeFrame(""))
	*now = now.Add(postFireCooldown)
	base := len(s.msgs)
	m = tickCountdown(m)
	if p := m.cur().panes[0]; p.limit != nil || p.waiting() || len(s.msgs) != base {
		t.Fatalf("a copy that left the status area still armed: limit %+v, new ticks %d", p.limit, len(s.msgs)-base)
	}
}

// Item 1: a cooling copy with auto-resume off stays flagged after the cooldown;
// toggling on then arms it, because the cooldown is over.
func TestCoolingWithAutoResumeOffArmsOnToggleAfterCooldown(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	m = toggleAR(t, m) // off
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	*now = now.Add(postFireCooldown)
	m = tickCountdown(m)
	if p := m.cur().panes[0]; p.limit == nil || p.limit.cooling || p.waiting() {
		t.Fatalf("after the cooldown with auto-resume off: limit %+v", p.limit)
	}
	m = toggleAR(t, m) // on
	if p := m.cur().panes[0]; !p.waiting() {
		t.Fatal("toggling on after the cooldown did not arm the flagged copy")
	}
}

// Item 1: toggling on a gave-up episode inside the episode gap (an hour since the
// last fire) does not reset its attempts and does not arm.
func TestToggleOnInsideEpisodeGapKeepsGaveUp(t *testing.T) {
	cfg := guardCfg()
	cfg.MaxAttempts = 1
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	*now = now.Add(postFireCooldown + time.Minute)
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	if p := m.cur().panes[0]; p.limit == nil || !p.limit.gaveUp {
		t.Fatalf("precondition: the second copy did not give up: limit %+v attempts %d", p.limit, p.attempts)
	}
	m = toggleAR(t, m) // off
	m = toggleAR(t, m) // on, 11 minutes after the fire
	p := m.cur().panes[0]
	if p.limit == nil || !p.limit.gaveUp || p.waiting() || p.attempts != 1 {
		t.Fatalf("toggle on inside the episode gap: limit %+v attempts %d (want gave up, not armed, attempts 1)", p.limit, p.attempts)
	}
}

// Item 1: after the episode gap (an hour since the last fire) toggling on starts
// a new count, and the copy arms.
func TestToggleOnAfterEpisodeGapStartsANewCount(t *testing.T) {
	cfg := guardCfg()
	cfg.MaxAttempts = 1
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	*now = now.Add(postFireCooldown + time.Minute)
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	m = toggleAR(t, m) // off
	*now = now.Add(episodeGap)
	m = toggleAR(t, m) // on, more than an hour after the fire
	if p := m.cur().panes[0]; p.limit == nil || p.limit.gaveUp || !p.waiting() || p.attempts != 0 {
		t.Fatalf("toggle on after the episode gap: limit %+v attempts %d", p.limit, p.attempts)
	}
}

// Item 1: the unpause re-run goes through the same gate. An episode due on
// unpause, with a resume that fired less than the cooldown ago, cools instead.
func TestUnpauseRerunInsideCooldownDoesNotArm(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	p := &m.cur().panes[0]
	if p.limit == nil || !p.limit.scheduled {
		t.Fatal("precondition: the copy did not arm")
	}
	p.lastFire = *now // a resume fired just now on this pane
	m, _ = m.toggleAutoResumePause()
	p.limit.at = now.Add(-time.Second)
	base := len(s.msgs)
	m, _ = m.toggleAutoResumePause()
	if p := m.cur().panes[0]; p.waiting() || len(s.msgs) != base || p.limit == nil || !p.limit.cooling {
		t.Fatalf("unpause re-armed inside the cooldown: waiting %v, new ticks %d, limit %+v", p.waiting(), len(s.msgs)-base, p.limit)
	}
}

// Item 2: an ACP chat's limit error within ten minutes of its own resume is
// cooling: the badge, no send.
func TestChatCooldownACPStopsSecondSend(t *testing.T) {
	// A vibe chat: its resume message is the default "continue", which the fake
	// agent answers (hermes would type /retry, which the fake does not answer).
	d, _, _ := relaunchRig(t, true, false)
	var s scheduled
	d.m.after = recordAfter(&s)
	sendAndWait(d, "limit-error")
	p := &d.m.cur().panes[0]
	if p.limit == nil || !p.limit.scheduled {
		t.Fatalf("precondition: the chat limit did not arm: %+v", p.limit)
	}
	next, cmd := d.m.Update(resumeMsg{pane: p.id, episode: p.limit.id})
	d.m = next.(Model)
	d.run(cmd)
	d.until("the resumed turn to end", func(m Model) bool {
		c := m.cur().panes[0].chat
		return c != nil && !c.busy && m.cur().panes[0].attempts == 1
	})
	base := len(s.msgs)
	sendAndWait(d, "limit-error")
	p = &d.m.cur().panes[0]
	if p.limit == nil || !p.limit.cooling || p.waiting() || len(s.msgs) != base {
		t.Fatalf("ACP limit within 10m of a resume: limit %+v, new ticks %d", p.limit, len(s.msgs)-base)
	}
	if !strings.Contains(d.m.notice, "not re-armed") {
		t.Fatalf("notice = %q", d.m.notice)
	}
	if paneBadge(*p) != badgeLimited {
		t.Fatalf("badge = %v, want limited", paneBadge(*p))
	}
}

// Item 2: the stream-json chat (claude -p) the same: a limit that ends the
// process again within ten minutes of its resume cools and does not relaunch.
func TestChatCooldownStreamJSONStopsSecondResume(t *testing.T) {
	rig := &claudeRig{t: t}
	var s scheduled
	cfg := resume.Defaults()
	cfg.Enabled = true
	d := claudeDriver(t, rig, func(m *Model) {
		m.resumeCfg = cfg
		m.after = recordAfter(&s)
	})
	_, f1 := rig.count()
	f1.emit(claudejson.Init{SessionID: "sess-9", PermissionMode: "default"})
	d.until("init", func(m Model) bool { return m.cur().panes[0].chat.t.Mode == "default" })
	sendTurn(d, "work")
	f1.exit(errors.New("exit status 1"), "Claude usage limit reached.")
	d.until("limit recorded", func(m Model) bool { return m.cur().panes[0].limit != nil })

	ep := pane0(d).limit.id
	next, cmd := d.m.Update(resumeMsg{pane: pane0(d).id, episode: ep})
	d.m = next.(Model)
	d.run(cmd)
	d.until("resumed process", func(m Model) bool {
		n, cur := rig.count()
		return n == 2 && cur != nil && m.cur().panes[0].chat.client == cur
	})
	base := len(s.durs)
	_, f2 := rig.count()
	f2.exit(errors.New("exit status 1"), "Claude usage limit reached.")
	d.until("second limit recorded", func(m Model) bool { return m.cur().panes[0].limit != nil })
	if p := pane0(d); !p.limit.cooling {
		t.Fatalf("a limit within 10m of the resume is not cooling: %+v", p.limit)
	}
	if p := pane0(d); p.waiting() || len(s.durs) != base {
		t.Fatalf("stream-json limit within 10m of a resume armed: waiting %v, new delays %v", p.waiting(), s.durs[base:])
	}
	if n, _ := rig.count(); n != 2 {
		t.Fatalf("the chat was started %d times, want 2 (no second resume)", n)
	}
}

// Item 3: {prefix} r inside the cooldown of the pane's last resume: the copy
// shown after the restart is cooling, not armed.
func TestRestartInsideCooldownIsCooling(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	fired := m.cur().panes[0].lastFire
	m, _ = pressRestart(t, m)
	m, cmd := press(t, m, keyRune('y'))
	m = settle(t, m, cmd)
	p := m.cur().panes[0]
	if p.lastFire != fired || p.attempts != 1 {
		t.Fatalf("restart dropped the fire: lastFire %v (want %v), attempts %d", p.lastFire, fired, p.attempts)
	}
	base := len(s.msgs)
	*now = now.Add(time.Minute)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	if p := m.cur().panes[0]; p.limit == nil || !p.limit.cooling || p.waiting() || len(s.msgs) != base {
		t.Fatalf("restart inside the cooldown armed: limit %+v, new ticks %d", p.limit, len(s.msgs)-base)
	}
}

// Item 3: the typed-past record survives a restart of the same pane.
func TestTypedPastSurvivesRestart(t *testing.T) {
	m, _, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m, _ = press(t, m, keyRune('f'))
	if m.cur().panes[0].limit != nil {
		t.Fatal("typing did not cancel the pending resume")
	}
	m, _ = pressRestart(t, m)
	m, cmd := press(t, m, keyRune('y'))
	m = settle(t, m, cmd)
	base := len(s.msgs)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	if p := m.cur().panes[0]; p.limit != nil || len(s.msgs) != base {
		t.Fatalf("the typed-past copy armed after a restart: limit %+v, new ticks %d", p.limit, len(s.msgs)-base)
	}
}
