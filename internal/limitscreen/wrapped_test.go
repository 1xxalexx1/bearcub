package limitscreen

import (
	"strings"
	"testing"
)

// cutRows cuts s into rows of cols cells, the way a pane of that width draws
// it. The rows are all full width but the last, so the wrap flags are set on
// all but the last row.
func cutRows(s string, cols int) ([]string, []bool) {
	r := []rune(s)
	var rows []string
	for i := 0; i < len(r); i += cols {
		rows = append(rows, string(r[i:min(i+cols, len(r))]))
	}
	return rows, wrapFlags(len(rows), seq(len(rows)-1)...)
}

// seq is 0..n-1 (n < 0 is none).
func seq(n int) []int {
	var out []int
	for i := 0; i < n; i++ {
		out = append(out, i)
	}
	return out
}

// copyScreen is a claude screen with the copy rows printed in the output after
// the banner, then n output lines, then the input box and its footer.
func copyScreen(cp []string, wrap []bool, n int) ([]string, []bool) {
	rows := []string{"banner", "banner", "banner", "banner"}
	rows = append(rows, cp...)
	flags := make([]bool, len(rows))
	copy(flags[4:], wrap)
	for range n {
		rows = append(rows, "output line")
	}
	rows = append(rows, "╭──────────────╮", "│ >            │", "╰──────────────╯", "? for shortcuts", "Sonnet · bearcub")
	return rows, flags
}

// A 28-column copy of 3 rows (the reset is on the third) that starts above the
// status area is outside it, however its rows are joined: with 3 or 4 output
// lines below it, the copy's first row is above the 8th counted row, so it is
// not read (the state of commit 4befa65). The copy is not armed.
func TestWrappedCopyStartingAboveStatusAreaIsOutside(t *testing.T) {
	const phrase = "You've hit your limit · resets Dec 1, 3pm (Europe/Bratislava)"
	cp, wp := cutRows(phrase, 28)
	if len(cp) != 3 {
		t.Fatalf("test copy is %d rows, want 3", len(cp))
	}
	for _, n := range []int{3, 4} {
		rows, flags := copyScreen(cp, wp, n)
		sc := Scan(rows, flags)
		if _, _, ok := TailFrom(enabledCfg(), "claude", sc.Lines, sc.Start, scanNow); ok {
			t.Errorf("%d output lines below a wrapped copy: copy read in the status area: area %q", n, sc.Lines[sc.Start:])
		}
	}
}

// The same wrapped copy with 1 or 2 output lines below it lies wholly in the
// status area, so it is read with its reset time.
func TestWrappedCopyInsideStatusAreaIsReadWithReset(t *testing.T) {
	const phrase = "You've hit your limit · resets Dec 1, 3pm (Europe/Bratislava)"
	cp, wp := cutRows(phrase, 28)
	for _, n := range []int{1, 2} {
		rows, flags := copyScreen(cp, wp, n)
		sc := Scan(rows, flags)
		hit, _, ok := TailFrom(enabledCfg(), "claude", sc.Lines, sc.Start, scanNow)
		if !ok || hit.ResetAt.IsZero() {
			t.Errorf("%d output lines below a wrapped copy: ok=%v reset=%v, area %q", n, ok, hit.ResetAt, sc.Lines[sc.Start:])
		}
	}
}

// A border row that the pane soft-wrapped into the next row is a box edge, not
// the start of the text on that row: the two are not one logical line.
func TestScanDoesNotJoinTextOntoBorderRow(t *testing.T) {
	border := "╭" + strings.Repeat("─", 26) + "╮"
	rows := []string{border, "You've hit your limit · resets 3pm"}
	sc := Scan(rows, wrapFlags(len(rows), 0))
	for _, l := range sc.Lines {
		if strings.Contains(l, "╭") && strings.Contains(l, "You've") {
			t.Fatalf("a border row was joined to the text after it: %q", sc.Lines)
		}
	}
}

// Join is the whole screen as logical lines: a wrapped spend line (three rows at
// 28 columns) is one line, and a wrapped row followed by a blank row is not joined.
func TestJoinReadsWholeScreenAsLogicalLines(t *testing.T) {
	rows := []string{"Error: your API key has reac", "hed its spend limit for this", " project", "", "x"}
	got := Join(rows, wrapFlags(len(rows), 0, 1))
	want := []string{"Error: your API key has reached its spend limit for this project", "", "x"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("Join = %q, want %q", got, want)
	}
	rows = []string{"abc", "   "}
	if got := Join(rows, wrapFlags(2, 0)); strings.Join(got, "|") != "abc|" {
		t.Fatalf("a wrapped row before a blank row was joined: %q", got)
	}
}
