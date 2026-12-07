//go:build unix

package ui

import (
	"strings"
	"testing"
)

// spendCopy is a spend line that a 28-column pane soft-wraps over three rows.
const spendCopy = "Error: your API key has reached its spend limit for this project"

// A usage copy that is in the status area with a wrapped spend line under it is
// a spend cap: the spend wall is read over the joined lines, so the copy does
// not arm.
func TestWrappedSpendLineInStatusAreaIsSpendNotArmed(t *testing.T) {
	m, _, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = narrow(t, m, 28)
	m = redraw(t, m, claudeFrame("You've hit your limit · resets in 2m\n"+spendCopy))
	p := m.cur().panes[0]
	if p.limit == nil || !p.limit.spend || p.limit.scheduled || len(s.durs) != 0 {
		t.Fatalf("usage copy with a wrapped spend line: limit %+v, durs %v, want a spend cap that is not scheduled", p.limit, s.durs)
	}
}

// A usage copy arms; then a wrapped spend line appears on the screen. At fire
// time the spend wall is seen over the joined lines, so nothing is typed, even
// though the fire is due twice.
func TestWrappedSpendAfterArmingBlocksFire(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = narrow(t, m, 28)
	m = redraw(t, m, claudeFrame("You've hit your limit · resets in 2m"))
	if p := m.cur().panes[0]; p.limit == nil || p.limit.spend || !p.limit.scheduled {
		t.Fatalf("usage copy did not arm: %+v", p.limit)
	}
	m = redraw(t, m, claudeFrame("You've hit your limit · resets in 2m\n"+spendCopy))
	m = fireOnce(t, m, s, now)
	p := m.cur().panes[0]
	if strings.Contains(p.session.Emulator().Text(), "continue") || p.attempts != 0 {
		t.Fatalf("a message was typed past a wrapped spend line: attempts %d, screen %q", p.attempts, p.session.Emulator().Text())
	}
	if p.limit == nil || !p.limit.spend {
		t.Fatalf("the armed episode is not a spend cap at fire time: %+v", p.limit)
	}
}

// A wrapped spend line above the status area still makes the usage limit on the
// screen a spend cap (the spend wall is the whole screen).
func TestWrappedSpendAboveStatusAreaStillBlocks(t *testing.T) {
	cfg := guardCfg()
	m, _, s := resumeModel(hermesPTYAgents, cfg)
	m = startClaude(t, m)
	m = narrow(t, m, 28)
	m = raw(t, m, spendCopy+"\r\n"+strings.Repeat("output line\r\n", 8))
	if p := m.cur().panes[0]; p.limit != nil {
		t.Fatalf("wrapped spend line above the status area armed a resume: %+v", p.limit)
	}
	m = raw(t, m, "Limit resets at 15:42 (in 2h 05m).\r\n")
	p := m.cur().panes[0]
	if p.limit == nil || !p.limit.spend {
		t.Fatalf("usage limit with a wrapped spend line on the screen: limit %+v, want spend", p.limit)
	}
	if len(s.durs) != 0 {
		t.Fatalf("spend cap scheduled a resume: durs %v", s.durs)
	}
}

// A box's top border that the pane soft-wrapped, followed by a clamped cursor
// move (CUF 0) and the copy, is not one line: the border does not join the copy,
// so the copy is not read as a limit with a reset time.
func TestBorderThenClampedCursorMoveDoesNotArm(t *testing.T) {
	m, _, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = narrow(t, m, 28)
	border := "╭" + strings.Repeat("─", 26) + "╮"
	m = raw(t, m, "\x1b[2J\x1b[H"+border+"\x1b[0C"+"You've hit your limit · resets 3pm\r\n"+"\r\n"+"? for shortcuts\r\n"+"Sonnet · bearcub")
	if p := m.cur().panes[0]; p.limit != nil || len(s.durs) != 0 {
		t.Fatalf("border joined to the copy armed a resume: limit %+v, durs %v", p.limit, s.durs)
	}
}

// Turning auto-resume off clears the "typed past" title label, as turning it on
// does: the label says what the toggle clears.
func TestToggleOffClearsTypedPastLabel(t *testing.T) {
	m, now, _ := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m, _ = press(t, m, keyRune('f'))
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	if p := m.cur().panes[0]; !p.typedPast {
		t.Fatal("setup: the copy was not recorded as typed past")
	}
	next, _ := m.toggleAutoResume()
	m = next.(Model)
	if p := m.cur().panes[0]; p.autoResume || p.typedPast {
		t.Fatalf("after toggling off: autoResume %v typedPast %v, want off and the label cleared", p.autoResume, p.typedPast)
	}
	if title := paneTitle(m.cur().panes[0], defaultPrefixName, m.clock(), 200); strings.Contains(title, "typed past") {
		t.Fatalf("title after toggling off still says typed past: %q", title)
	}
}

// A 28-column copy of three rows, with n output lines between it and the Claude
// footer, drawn as the agent draws it (the pane soft-wraps the copy's row).
const wrappedCopy = "You've hit your limit · resets Dec 1, 3pm (Europe/Bratislava)"

// The reviewer's repro: the copy starts above the status area with 3 or 4 output
// lines below it, so it is not armed (as at 4befa65).
func TestWrappedCopyStartingAboveStatusAreaDoesNotArm(t *testing.T) {
	for _, n := range []int{3, 4} {
		m, _, s := resumeModel(claudeAgents, guardCfg())
		m = startClaude(t, m)
		m = narrow(t, m, 28)
		lines := append([]string{"banner", "banner", "banner", "banner", wrappedCopy}, strings.Split(strings.Repeat("output line\n", n), "\n")[:n]...)
		lines = append(lines, "╭──────────────╮", "│ >            │", "╰──────────────╯", "? for shortcuts", "Sonnet · bearcub")
		m = redraw(t, m, lines)
		if p := m.cur().panes[0]; p.limit != nil || len(s.durs) != 0 {
			t.Errorf("%d output lines below a wrapped copy armed a resume: limit %+v, durs %v", n, p.limit, s.durs)
		}
	}
}

// The same copy wholly inside the status area (1 or 2 output lines below it) arms
// with its reset time.
func TestWrappedCopyInsideStatusAreaArmsWithReset(t *testing.T) {
	for _, n := range []int{1, 2} {
		m, _, _ := resumeModel(claudeAgents, guardCfg())
		m = startClaude(t, m)
		m = narrow(t, m, 28)
		lines := append([]string{"banner", "banner", "banner", "banner", wrappedCopy}, strings.Split(strings.Repeat("output line\n", n), "\n")[:n]...)
		lines = append(lines, "╭──────────────╮", "│ >            │", "╰──────────────╯", "? for shortcuts", "Sonnet · bearcub")
		m = redraw(t, m, lines)
		if p := m.cur().panes[0]; p.limit == nil || !p.limit.known {
			t.Errorf("%d output lines below a wrapped copy: limit %+v, want an armed reset (known)", n, p.limit)
		}
	}
}
