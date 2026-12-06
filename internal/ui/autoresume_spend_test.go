//go:build unix

package ui

import (
	"fmt"
	"strings"
	"testing"
)

// A billing line whose logical line starts with spaces (indented, boxed, or
// after a full-width row that has no line break) is still a spend line: the
// billing wall reads the whole screen (resume.HasSpend, I1).
//
// The line is printed two ways. Scanned: an output update, so the status-area
// scan reads it. Silent: the bytes reach the screen with no output update, so
// only the whole-screen read at the fire (resumePTY) can see it. A silent line
// is the case that matters for the fire check: nothing else reads it.

// billingShapes are the printed forms of a spend line, by how its logical line starts.
var billingShapes = []struct {
	name  string
	spend func(cols int) string
}{
	{"indented", func(int) string { return "      Spend limit reached.\r\n" }},
	{"boxed", func(int) string { return "│ Spend limit reached. │\r\n" }},
	{"pipe-framed", func(int) string { return "| Spend limit reached. |\r\n" }},
	{"after a blank full-width row", func(cols int) string {
		return strings.Repeat(" ", cols) + "Spend limit reached.\r\n"
	}},
	{"after a full-width rule", func(cols int) string {
		return strings.Repeat("─", cols) + "Spend limit reached.\r\n"
	}},
}

// printBilling writes data to the pane's screen with no output update, so no scan runs.
func (r *safetyRun) printBilling(data string) {
	r.unit(stSilent, func(m Model) Model {
		m.cur().panes[0].session.Emulator().Write([]byte(data))
		return m
	})
}

// TestBillingLineAfterArmedLimitIsNotSent: the usage limit is armed, then the
// billing line is printed under it, scanned or silent. Nothing is typed.
func TestBillingLineAfterArmedLimitIsNotSent(t *testing.T) {
	for _, silent := range []bool{false, true} {
		for _, c := range billingShapes {
			name := c.name
			if silent {
				name += " (silent)"
			}
			t.Run(name, func(t *testing.T) {
				r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
				defer r.stop()
				autoresumeSendTap = r.onSend
				defer func() { autoresumeSendTap = nil }()

				// "You've hit your limit · resets in 2m", the claude copy with a reset.
				r.exec(safetyStep{Kind: stLimit, Fam: 0, Reset: 1})
				if l := r.m.cur().panes[0].limit; l == nil || !l.scheduled || l.spend {
					t.Fatalf("precondition: the usage limit is not armed: %+v", l)
				}
				if silent {
					r.printBilling(c.spend(r.cols()))
				} else {
					r.raw(stSpend, c.spend(r.cols()))
				}
				r.exec(stepOf(stSettle))
				r.exec(stepOf(stWait))
				r.exec(stepOf(stWait))
				if r.fail != nil {
					t.Fatalf("%v", r.fail)
				}
				if r.stats.sends != 0 {
					t.Fatalf("sent %d times into a pane with a billing line on screen", r.stats.sends)
				}
				if l := r.m.cur().panes[0].limit; l == nil || !l.spend {
					t.Fatalf("the pane is not a spend cap after the billing line: %+v", l)
				}
			})
		}
	}
}

// TestBillingLineAboveStatusAreaMakesLimitSpend: a billing line printed above
// the status area, then a usage limit. The limit is a spend cap, nothing is typed.
func TestBillingLineAboveStatusAreaMakesLimitSpend(t *testing.T) {
	for _, c := range billingShapes {
		t.Run(c.name, func(t *testing.T) {
			r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
			defer r.stop()
			autoresumeSendTap = r.onSend
			defer func() { autoresumeSendTap = nil }()

			r.printBilling(c.spend(r.cols()))
			var b strings.Builder
			for i := range 14 {
				fmt.Fprintf(&b, "output line %d\r\n", i)
			}
			r.raw(stOutput, b.String())
			r.exec(safetyStep{Kind: stLimit, Fam: 0, Reset: 1})
			r.exec(stepOf(stSettle))
			r.exec(stepOf(stWait))
			r.exec(stepOf(stWait))
			if r.fail != nil {
				t.Fatalf("%v", r.fail)
			}
			if r.stats.sends != 0 {
				t.Fatalf("sent %d times into a pane with a billing line on screen", r.stats.sends)
			}
			if l := r.m.cur().panes[0].limit; l == nil || !l.spend {
				t.Fatalf("the usage limit under a billing line is not a spend cap: %+v", l)
			}
		})
	}
}
