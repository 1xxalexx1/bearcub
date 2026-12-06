//go:build unix

package ui

import (
	"strings"
	"testing"
	"time"
)

// eraseFirstRow clears row 0 of the pane's screen with no other change, so a
// spend line printed on row 0 goes away while a usage copy on a later row stays.
const eraseFirstRow = "\x1b[1;1H\x1b[2K"

// A spend line that goes away while a usage limit stays on screen: the spend
// verdict is sticky for the episode, so the usage limit never arms or fires,
// however many scans and seconds pass after the line is erased.
func TestSpendVerdictStaysWhenLineErasedAndLimitRemains(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	autoresumeSendTap = r.onSend
	defer func() { autoresumeSendTap = nil }()

	r.raw(stSpend, "Spend limit reached.\r\n")
	r.exec(safetyStep{Kind: stLimit, Fam: 0, Reset: 1})
	if l := r.m.cur().panes[0].limit; l == nil || !l.spend {
		t.Fatalf("precondition: the spend line does not make a spend cap: %+v", l)
	}

	r.raw(stOutput, eraseFirstRow)
	for range 3 {
		r.exec(safetyStep{Kind: stAdvance, Dur: 2 * time.Second})
		r.exec(stepOf(stScan))
		r.exec(stepOf(stWait))
		r.exec(stepOf(stFire))
	}
	if r.fail != nil {
		t.Fatalf("%v", r.fail)
	}
	l := r.m.cur().panes[0].limit
	if l == nil || !l.spend || l.scheduled {
		t.Fatalf("the spend verdict did not stay for the episode: %+v", l)
	}
	if r.stats.sends != 0 {
		t.Fatalf("sent %d times after a spend line was on screen", r.stats.sends)
	}
}

// The review's repro, scrolled: a spend line and a usage limit, the spend line
// scrolls off with normal output, the usage copy is printed again and the scans
// run past the old clear rule. Nothing is typed (I9 and the spend verdict).
func TestSpendVerdictStaysWhenScrolledOffAndLimitReprinted(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	autoresumeSendTap = r.onSend
	defer func() { autoresumeSendTap = nil }()

	r.raw(stSpend, "Spend limit reached.\r\n")
	r.exec(safetyStep{Kind: stLimit, Fam: 0, Reset: 1})
	r.exec(safetyStep{Kind: stScroll, N: 80})
	r.exec(safetyStep{Kind: stAdvance, Dur: 3 * time.Second})
	r.exec(stepOf(stScan))
	r.exec(stepOf(stScan))
	r.exec(safetyStep{Kind: stLimit, Fam: 0, Reset: 1})
	r.exec(stepOf(stWait))
	r.exec(stepOf(stFire))
	if r.fail != nil {
		t.Fatalf("%v", r.fail)
	}
	if l := r.m.cur().panes[0].limit; l == nil || !l.spend || l.scheduled {
		t.Fatalf("the spend verdict did not stay after the line scrolled off: %+v", l)
	}
	if r.stats.sends != 0 {
		t.Fatalf("sent %d times after a scrolled-off spend line", r.stats.sends)
	}
}

// A billing line printed and scrolled off inside one output update is never on
// the screen at a scan. The scrollback read still sees it: a usage limit pending
// when it arrived is a spend cap, and nothing is typed.
func TestBillingScrolledOffInOneUpdateIsSpend(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	autoresumeSendTap = r.onSend
	defer func() { autoresumeSendTap = nil }()

	r.exec(safetyStep{Kind: stLimit, Fam: 0, Reset: 1})
	r.raw(stOutput, "Spend limit reached.\r\n"+strings.Repeat("filler\r\n", 60))
	r.exec(stepOf(stWait))
	r.exec(stepOf(stFire))
	if r.fail != nil {
		t.Fatalf("%v", r.fail)
	}
	if l := r.m.cur().panes[0].limit; l == nil || !l.spend || l.scheduled {
		t.Fatalf("a billing line scrolled off in one update did not make the limit a spend cap: %+v", l)
	}
	if r.stats.sends != 0 {
		t.Fatalf("sent %d times after a billing line scrolled off in one update", r.stats.sends)
	}
}

// The review's bypass in one write: a closing fence whose opener scrolled off
// reads as an opener, and the spend line sits inside it. It is spend: a usage
// limit after it never arms and never fires.
func TestScrolledFenceBypassStillSpend(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	autoresumeSendTap = r.onSend
	defer func() { autoresumeSendTap = nil }()

	r.exec(stepOf(stFence))
	r.exec(safetyStep{Kind: stLimit, Fam: 0, Reset: 1})
	r.exec(stepOf(stWait))
	r.exec(stepOf(stFire))
	if r.fail != nil {
		t.Fatalf("%v", r.fail)
	}
	if l := r.m.cur().panes[0].limit; l == nil || !l.spend || l.scheduled {
		t.Fatalf("the fenced spend line did not make the limit a spend cap: %+v", l)
	}
	if r.stats.sends != 0 {
		t.Fatalf("sent %d times after a spend line in a scrolled fence", r.stats.sends)
	}
}

// A spend line that stays on screen never clears the verdict, however many
// scans and seconds pass, and nothing arms or fires for the usage limit.
func TestSpendLineStillPresentNeverArmsOrFires(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	autoresumeSendTap = r.onSend
	defer func() { autoresumeSendTap = nil }()

	r.raw(stSpend, "Spend limit reached.\r\n")
	r.exec(safetyStep{Kind: stLimit, Fam: 0, Reset: 1})
	for range 4 {
		r.raw(stOutput, "output line\r\n")
		r.exec(safetyStep{Kind: stAdvance, Dur: 3 * time.Second})
		r.exec(stepOf(stScan))
		r.exec(stepOf(stWait))
		r.exec(stepOf(stFire))
	}
	if r.fail != nil {
		t.Fatalf("%v", r.fail)
	}
	if r.stats.sends != 0 {
		t.Fatalf("sent %d times with a spend line on screen", r.stats.sends)
	}
	if l := r.m.cur().panes[0].limit; l == nil || !l.spend || l.scheduled {
		t.Fatalf("the spend verdict changed with the line still there: %+v", l)
	}
}

// A billing line inside a fenced code block on the screen is still a billing
// line (fence masking is not used for spend, so an opener that scrolled off
// cannot hide it): the usage limit after it is a spend cap and never arms.
func TestFencedSpendLineOnScreenIsSpend(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	autoresumeSendTap = r.onSend
	defer func() { autoresumeSendTap = nil }()

	r.raw(stOutput, "```\r\nSpend limit reached.\r\n```\r\n")
	r.exec(safetyStep{Kind: stLimit, Fam: 0, Reset: 1})
	r.exec(stepOf(stWait))
	r.exec(stepOf(stFire))
	if r.fail != nil {
		t.Fatalf("%v", r.fail)
	}
	if l := r.m.cur().panes[0].limit; l == nil || !l.spend || l.scheduled {
		t.Fatalf("a fenced billing line did not make the limit a spend cap: %+v", l)
	}
	if r.stats.sends != 0 {
		t.Fatalf("sent %d times beside a fenced billing line", r.stats.sends)
	}
}
