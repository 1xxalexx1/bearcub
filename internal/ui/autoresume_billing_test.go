//go:build unix

package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/resume"
)

// BenchmarkOutputChunkBilling is one 32 KiB output update of short lines into a
// PTY pane. "auto-off" is the baseline: the emulator write and nothing else.
// "auto-on" is plain lines with auto-resume on: every row that entered the
// scrollback is decoded and prefiltered, and the screen and title are read.
// "auto-on-keywords" has a spend keyword on every line, so each row also goes
// to resume.HasSpend: the worst case. Run: go test -run XXX -bench OutputChunkBilling ./internal/ui
func BenchmarkOutputChunkBilling(b *testing.B) {
	plain := func(i int) string { return fmt.Sprintf("ok %d\r\n", i) }
	keyed := func(i int) string { return fmt.Sprintf("plan ok %d\r\n", i) }
	cases := []struct {
		name string
		line func(int) string
		auto bool
	}{
		{"auto-on", plain, true},
		{"auto-off", plain, false},
		{"auto-on-keywords", keyed, true},
	}
	for _, c := range cases {
		var chunk strings.Builder
		for i := 0; chunk.Len() < 32<<10; i++ {
			chunk.WriteString(c.line(i))
		}
		data := []byte(chunk.String())
		b.Run(c.name, func(b *testing.B) {
			auto := c.auto
			r := newSafetyRun(b, b.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
			defer r.stop()
			if !auto {
				r.exec(safetyStep{Kind: stToggle})
			}
			b.SetBytes(int64(len(data)))
			b.ResetTimer()
			for range b.N {
				p := &r.m.cur().panes[0]
				next, _ := r.m.Update(outputMsg{pane: p.id, sess: p.sess, data: data})
				r.m = next.(Model)
			}
		})
	}
}

// TestTurnOnReadsBillingPrintedWhileOff: billing text printed while auto-resume
// is off is not read at the output updates, and turning auto-resume on reads the
// scrollback and sets the pane's billing mark.
func TestTurnOnReadsBillingPrintedWhileOff(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	r.exec(safetyStep{Kind: stToggle}) // off
	if r.m.cur().panes[0].autoResume {
		t.Fatal("the toggle did not turn auto-resume off")
	}
	r.exec(safetyStep{Kind: stBillFill, Phrase: 0, N: 60})
	if r.m.cur().panes[0].billing {
		t.Fatal("billing text was read while auto-resume was off")
	}
	r.exec(safetyStep{Kind: stToggle}) // on
	if !r.m.cur().panes[0].billing {
		t.Fatal("turning auto-resume on did not read the scrollback")
	}
	if r.fail != nil {
		t.Fatal(r.fail)
	}
}

// TestBillingBlocksUsageLimitAndLogsIt: with the billing mark set, a usage copy
// is given up as a spend cap, with the history line that says why, and nothing arms.
func TestBillingBlocksUsageLimitAndLogsIt(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	r.exec(safetyStep{Kind: stBillFill, Phrase: 0, N: 60})
	r.exec(safetyStep{Kind: stLimit, Fam: 0, Reset: 1})
	p := &r.m.cur().panes[0]
	if p.limit == nil || !p.limit.spend {
		t.Fatalf("usage copy after billing: limit = %+v, want a spend cap", p.limit)
	}
	if p.limit.scheduled {
		t.Fatal("a usage copy after billing was scheduled")
	}
	found := false
	for _, e := range r.m.resumeLog {
		if strings.Contains(e.detail, "blocked: billing text was seen in this pane") {
			found = true
		}
	}
	if !found {
		t.Fatal("the history has no 'blocked: billing text was seen in this pane' line")
	}
	if r.fail != nil {
		t.Fatal(r.fail)
	}
}

// TestTypingClearsBillingMark: a key clears the mark; a later usage copy with no
// billing text on the screen or in the new scrollback arms again.
func TestTypingClearsBillingMark(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	r.exec(safetyStep{Kind: stBillFill, Phrase: 0, N: 60})
	if !r.m.cur().panes[0].billing {
		t.Fatal("billing text was not read")
	}
	r.key(stKey, keyRune('k'))
	if r.m.cur().panes[0].billing {
		t.Fatal("a key did not clear the billing mark")
	}
	r.exec(safetyStep{Kind: stLimit, Fam: 0, Reset: 1})
	if p := &r.m.cur().panes[0]; p.limit == nil || p.limit.spend {
		t.Fatalf("after typing, the usage copy did not arm: limit = %+v", p.limit)
	}
	if r.fail != nil {
		t.Fatal(r.fail)
	}
}

// TestSpendCandidatesJoinWrappedRows: a phrase the pane's width cut in two is a
// logical line, and it is read whole; a row that ends short is a line of its own.
func TestSpendCandidatesJoinWrappedRows(t *testing.T) {
	rows := []string{"You've hit your monthly", " spend limit reached.", "Spend limit reached."}
	got := spendCandidates(rows, 23)
	joined := "You've hit your monthly spend limit reached."
	if !hasLogicalLine(got, joined) {
		t.Fatalf("spendCandidates = %q, want the joined logical line %q", got, joined)
	}
	if !resume.HasSpend("claude", joined) {
		t.Fatalf("HasSpend(%q) = false", joined)
	}
	if hasLogicalLine(got, " spend limit reached.Spend limit reached.") {
		t.Fatal("a row that ends short was joined to the next row")
	}
	if !hasLogicalLine(got, "Spend limit reached.") {
		t.Fatal("a row of its own is not a candidate")
	}
}

func hasLogicalLine(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// TestBillingReadsRenderedText: the billing read works on the rendered text of
// the emulator, so the bytes that spell a phrase do not matter: a color code
// inside a word, an OSC title in front, an unterminated CSI, and a phrase split
// across two reads are all read as the phrase a user sees. A chunk with no phrase
// sets no mark.
func TestBillingReadsRenderedText(t *testing.T) {
	cases := []struct {
		name   string
		chunks []string
		want   bool // the mark after the chunks
	}{
		{"plain output", []string{"output line 1\r\n"}, false},
		{"phrase whole", []string{"Spend limit reached.\r\n" + strings.Repeat("filler\r\n", 60)}, true},
		{"phrase split across reads", []string{"Spe", "nd limit reached.\r\n" + strings.Repeat("filler\r\n", 60)}, true},
		{"color code inside the word", []string{"sp\x1b[31mend limit reached.\r\n" + strings.Repeat("filler\r\n", 60)}, true},
		{"osc title before the phrase", []string{"\x1b]0;tab title\x07Spend limit reached.\r\n" + strings.Repeat("filler\r\n", 60)}, true},
		{"unterminated csi, then the phrase", []string{"\x1b[3", "1mSpend limit reached.\r\n" + strings.Repeat("filler\r\n", 60)}, true},
	}
	for _, c := range cases {
		r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
		for _, ch := range c.chunks {
			r.raw(stScroll, ch)
		}
		if got := r.m.cur().panes[0].billing; got != c.want {
			t.Errorf("%s: billing mark = %v, want %v", c.name, got, c.want)
		}
		r.stop()
	}
}

// TestPlainTextReadsLikeTheScreen: a row is read as the screen shows it. Tabs,
// cursor-forward blanks and runs of spaces are one space, control characters are
// blanks, and zero-width format characters vanish.
func TestPlainTextReadsLikeTheScreen(t *testing.T) {
	cases := map[string]string{
		"Your organization is out\tof extra usage.": "Your organization is out of extra usage.",
		"       Spend   limit\t\treached.":          "Spend limit reached.",
		"Spend\x07\x1b\x18 limit":                   "Spend limit",
		"spend\u200blimit":                          "spendlimit",
		"Spend\u00a0limit":                          "Spend limit",
		"":                                          "",
	}
	for in, want := range cases {
		if got := billText(in); got != want {
			t.Errorf("billText(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestBillingReadsWindowTitle: a phrase set only in the OSC 0 title sets the mark,
// once the title has been read by an output update.
func TestBillingReadsWindowTitle(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	r.raw(stScroll, "\x1b]0;Spend limit reached.\x07output\r\n")
	if !r.m.cur().panes[0].billing {
		t.Fatal("billing text only in the window title did not set the mark")
	}
}

// TestSplitBillingLineIsSeenInScrollback: a billing line that one output read
// prints in two pieces, and that scrolls off in a later read, is still read from
// the scrollback; a usage copy after it is then a spend cap.
func TestSplitBillingLineIsSeenInScrollback(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	r.raw(stScroll, "Spe")
	r.raw(stScroll, "nd limit reached.\r\n"+strings.Repeat("filler line\r\n", 60))
	if !r.m.cur().panes[0].billing {
		t.Fatal("a billing line split over two reads and scrolled off was not read")
	}
	r.exec(safetyStep{Kind: stLimit, Fam: 0, Reset: 1})
	if p := &r.m.cur().panes[0]; p.limit == nil || !p.limit.spend {
		t.Fatalf("usage copy after the split billing line: limit = %+v, want a spend cap", p.limit)
	}
	if r.fail != nil {
		t.Fatal(r.fail)
	}
}

// TestPlainOutputAdvancesScrollbackCursor: with no keyword in the output, the
// scrollback cursor still moves to the end, so the next read is not a re-read.
func TestPlainOutputAdvancesScrollbackCursor(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	r.raw(stScroll, strings.Repeat("output line\r\n", 300))
	p := &r.m.cur().panes[0]
	if p.billing {
		t.Fatal("plain output set the billing mark")
	}
	if p.histCursor != p.session.Emulator().ScrollbackPushed() {
		t.Fatalf("histCursor = %d, want the scrollback end %d", p.histCursor, p.session.Emulator().ScrollbackPushed())
	}
}
