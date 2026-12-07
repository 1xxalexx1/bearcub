package limitscreen

import (
	"strings"
	"testing"
	"time"

	"github.com/1xxalexx1/bearcub/internal/resume"
)

var scanNow = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// claudeRows is a claude screen whose limit copy is drawn as rows (the copy is
// the rows given, in order), with the input box and footer below it.
func claudeRows(copy ...string) []string {
	rows := []string{"banner", "banner", "banner", "banner"}
	rows = append(rows, copy...)
	return append(rows, "", "╭──────────────╮", "│ >            │", "╰──────────────╯", "? for shortcuts", "Sonnet · bearcub")
}

// wrapFlags marks the rows that carry on into the next row: the ones listed.
func wrapFlags(n int, on ...int) []bool {
	w := make([]bool, n)
	for _, i := range on {
		w[i] = true
	}
	return w
}

func enabledCfg() resume.Config {
	cfg := resume.Defaults()
	cfg.Enabled = true
	return cfg
}

// The exact captures of a limit line at 28 and 30 columns: the phrase is cut
// after "rese" or after "resets", and the reset time is on the next row.
func TestScanJoinsSoftWrappedLimitLine(t *testing.T) {
	cases := []struct {
		name  string
		rows  []string
		reset string
	}{
		{"28 columns, resets in 2m", []string{"You've hit your limit · rese", "ts in 2m"}, "2m"},
		{"28 columns, resets 3pm", []string{"You've hit your limit · rese", "ts 3pm"}, "3pm"},
		{"30 columns, resets in 2m", []string{"You've hit your limit · resets", " in 2m"}, "2m"},
		{"30 columns, resets 3pm", []string{"You've hit your limit · resets", " 3pm"}, "3pm"},
	}
	for _, tc := range cases {
		rows := claudeRows(tc.rows...)
		at := 4
		sc := Scan(rows, wrapFlags(len(rows), at))
		lines, start := sc.Lines, sc.Start
		hit, _, ok := TailFrom(enabledCfg(), "claude", lines, start, scanNow)
		if !ok {
			t.Errorf("%s: no limit line in %q", tc.name, lines)
			continue
		}
		if hit.ResetAt.IsZero() {
			t.Errorf("%s: reset time not parsed from joined line %q", tc.name, lines)
		}
	}
}

// Without the wrap flag the two rows stay two lines, and the reset is not read.
func TestScanDoesNotJoinRowsWithoutWrapFlag(t *testing.T) {
	rows := claudeRows("You've hit your limit · rese", "ts 3pm")
	lines := Scan(rows, nil).Lines
	for _, l := range lines {
		if strings.Contains(l, "resets") {
			t.Fatalf("rows joined without a wrap flag: %q", lines)
		}
	}
}

// The status area keeps its row count: it starts at the 8th counted row from the
// bottom. When that row is the second row of a wrapped copy, the copy's first row
// is above the area, so the copy is outside it: its logical line does not start
// in the area, and the area starts at the next line. (Wrapping never widens the
// area.)
func TestScanStatusAreaCountsRowsAndStartsAtLineWhoseFirstRowIsIn(t *testing.T) {
	rows := []string{"a", "b", "c", "You've hit your limit · rese", "ts 3pm"}
	for k := 1; k <= 7; k++ {
		rows = append(rows, "x"+strings.Repeat("y", k))
	}
	sc := Scan(rows, wrapFlags(len(rows), 3))
	lines, start := sc.Lines, sc.Start
	if want := "xy"; lines[start] != want {
		t.Fatalf("area starts at %q, want %q: the copy's first row is above the area (lines %q)", lines[start], want, lines)
	}
	if _, _, ok := TailFrom(enabledCfg(), "claude", lines, start, scanNow); ok {
		t.Fatalf("the copy above the area is read in the status area: %q", lines[start:])
	}
}

// A full-width row followed by a row the flag does not mark is a separate line.
func TestScanFullWidthRowIsNotJoinedUnlessFlagged(t *testing.T) {
	rows := claudeRows("You've hit your limit · rese", "ts 3pm")
	lines := Scan(rows, wrapFlags(len(rows), 9)).Lines
	for _, l := range lines {
		if strings.Contains(l, "rese") && strings.Contains(l, "ts 3pm") {
			t.Fatalf("an unflagged row was joined: %q", lines)
		}
	}
}

// A wrap list shorter than the rows is read as no wrap past its end.
func TestScanShortWrapListIsSafe(t *testing.T) {
	rows := claudeRows("You've hit your limit · rese", "ts 3pm")
	lines := Scan(rows, []bool{true}).Lines
	if len(lines) == 0 {
		t.Fatal("no lines")
	}
}
