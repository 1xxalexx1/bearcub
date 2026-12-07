// Package limitscreen holds the pure rules that read a usage limit from the
// text of a terminal screen: the scan window, the status area, the per-line
// limit reads, the spend-wall gate and the choice-prompt check. The PTY panes
// of the UI (internal/ui/autoresume.go) and `bearcub limit-check` both call these
// functions, so a screen that the CLI reports as a limit is the screen the UI
// acts on. No I/O and no clock: callers pass "now".
package limitscreen

import (
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/resume"
)

// ScanLines is how many non-empty lines at the bottom of a screen form the scan window.
const ScanLines = 15

// StatusAreaLines is how many counted lines at the bottom of a screen are the
// agent's own status area. A counted line is a line that is not empty and not
// border-only after NormaliseChoiceLine, so a box's top and bottom rules do not
// use up the count. The area holds a limit line above an input box (top border,
// prompt, bottom border) and one to three footer lines. A limit line higher up
// is output that was printed, and it does not arm or fire a resume.
const StatusAreaLines = 8

// A choice prompt sits at the bottom of the screen: the agent is waiting for an
// answer now. A y/n marker is checked in the last ChoiceYNLines lines, a
// selection cursor on a numbered option in the last ChoiceCursorLines, and a
// plain numbered list only with the question cues of ChoiceShown.
const (
	ChoiceYNLines     = 3
	ChoiceCursorLines = 8
	ChoiceListLines   = 4
)

// WindowIndex returns the indices into lines of the scan window: the last
// ScanLines lines that are not empty after their trailing spaces are trimmed.
func WindowIndex(lines []string) []int {
	var idx []int
	for i, l := range lines {
		if strings.TrimRight(l, " ") != "" {
			idx = append(idx, i)
		}
	}
	if len(idx) > ScanLines {
		idx = idx[len(idx)-ScanLines:]
	}
	return idx
}

// Window is the scan window as text: WindowIndex's lines with trailing spaces trimmed.
func Window(lines []string) []string {
	idx := WindowIndex(lines)
	out := make([]string, 0, len(idx))
	for _, i := range idx {
		out = append(out, strings.TrimRight(lines[i], " "))
	}
	return out
}

// StatusAreaStart is the index in a scan window where its status area starts:
// the StatusAreaLines-th counted line up from the bottom. Border-only lines
// are inside the area but do not count. A window with fewer counted lines is
// all status area, so the result is 0.
func StatusAreaStart(window []string) int {
	counted := 0
	for i := len(window) - 1; i >= 0; i-- {
		if NormaliseChoiceLine(window[i]) == "" {
			continue
		}
		if counted++; counted == StatusAreaLines {
			return i
		}
	}
	return 0
}

// StatusArea is the tail of a scan window from StatusAreaStart to the end.
func StatusArea(window []string) []string {
	return window[StatusAreaStart(window):]
}

// choiceBorder reports whether r is a border or fill character that is removed
// from both ends of a screen line before matching: the box-drawing and block
// range U+2500–U+259F, and the ASCII borders | + - = (a dialog drawn with
// ASCII is boxed the same way).
func choiceBorder(r rune) bool {
	return (r >= 0x2500 && r <= 0x259F) || strings.ContainsRune("|+-=", r)
}

// NormaliseChoiceLine trims spaces and borders from both ends of a screen line.
// A line that is empty after that is a border or a blank and is not counted.
func NormaliseChoiceLine(l string) string {
	return strings.TrimFunc(l, func(r rune) bool { return unicode.IsSpace(r) || choiceBorder(r) })
}

var (
	// choiceYNRE: "[y/n]", "(y/n)", "[Y/n]" (case-insensitive), "(yes/no)".
	choiceYNRE = regexp.MustCompile(`(?i)\[y/n\]|\(y/n\)|\(yes/no\)`)
	// choiceCursorRE: a numbered option under a selection cursor, "❯ 1.", "> 1.",
	// "▸ 1)". Unanchored, so a cursor inside a box or after other text counts.
	// Safety beats precision here: a false match only holds the resume back.
	choiceCursorRE = regexp.MustCompile(`[❯▸›>]\s*\d{1,2}[.)]`)
	// choiceNumberRE: a numbered line (at the start of a normalised line), with or without a cursor glyph.
	choiceNumberRE = regexp.MustCompile(`^(?:[❯▸›>]\s*)?\d{1,2}\.\s`)
	// choiceSelectRE: a selection cursor (❯ ▸ ›) on a numbered line.
	choiceSelectRE = regexp.MustCompile(`^[❯▸›]\s*\d{1,2}\.\s`)
)

// ChoiceShown reports whether a scan window (screen lines, bottom last) ends in
// a choice prompt that a typed message would answer. Each line is normalised
// first (NormaliseChoiceLine); empty lines are dropped, so a dialog drawn in a
// box is read as its text. The rules, over the normalised lines:
//   - a y/n marker in the last ChoiceYNLines lines;
//   - a numbered option under a cursor ("❯ 1.", "> 1)") anywhere in the last
//     ChoiceCursorLines lines;
//   - otherwise a plain numbered list, which is a prompt only when the last
//     ChoiceListLines hold two adjacent numbered lines AND either a non-list line
//     there ends with "?" or says choose/select/enter a number/which, or a
//     cursor glyph (❯ ▸ ›) sits on a numbered line there.
//
// A numbered list in the agent's reply is therefore text, not a question.
func ChoiceShown(raw []string) bool {
	var lines []string
	for _, l := range raw {
		if t := NormaliseChoiceLine(l); t != "" {
			lines = append(lines, t)
		}
	}
	n := len(lines)
	tail := func(k int) []string { return lines[max(0, n-k):] }
	for _, l := range tail(ChoiceYNLines) {
		if choiceYNRE.MatchString(l) {
			return true
		}
	}
	for _, l := range tail(ChoiceCursorLines) {
		if choiceCursorRE.MatchString(l) {
			return true
		}
	}
	return plainListPrompt(tail(ChoiceListLines))
}

// plainListPrompt is the plain numbered-list rule of ChoiceShown over the last
// ChoiceListLines lines.
func plainListPrompt(lines []string) bool {
	paired := false
	for i := 0; i+1 < len(lines); i++ {
		if choiceNumberRE.MatchString(lines[i]) && choiceNumberRE.MatchString(lines[i+1]) {
			paired = true
			break
		}
	}
	if !paired {
		return false
	}
	for _, l := range lines {
		if choiceSelectRE.MatchString(l) {
			return true
		}
	}
	for _, l := range lines {
		// A numbered item's own words do not make a question: "3. check which file".
		if choiceNumberRE.MatchString(l) {
			continue
		}
		t := strings.TrimSpace(l)
		low := strings.ToLower(t)
		if strings.HasSuffix(t, "?") || strings.Contains(low, "choose") ||
			strings.Contains(low, "select") || strings.Contains(low, "enter a number") ||
			strings.Contains(low, "which") {
			return true
		}
	}
	return false
}

// Found is one limit read of a status area: the hit and the index of the line
// it starts on (within the lines passed to Hits). A phrase that wraps is read
// on the line it starts on.
type Found struct {
	Hit   resume.Hit
	Index int
}

// Hits reads the limit copies in a status area, in screen order, one entry per
// detection. Each line is read alone and with the line after it, so a copy that
// wraps (the phrase on one line, its reset on the next) is one hit, and two
// copies on adjacent lines are both found. The lines keep their indentation: an
// indented line is printed text to the detectors.
func Hits(cfg resume.Config, agent string, lines []string, now time.Time, names ...string) []Found {
	var out []Found
	read := func(i int, text string) {
		hit, ok := cfg.Detect(agent, text, now, names...)
		if !ok {
			return
		}
		idx := i
		if first, _, _ := strings.Cut(hit.Phrase, "\n"); i+1 < len(lines) && !strings.Contains(lines[i], first) {
			idx = i + 1
		}
		out = append(out, Found{Hit: hit, Index: idx})
	}
	for i := range lines {
		read(i, lines[i])
		if i+1 < len(lines) {
			read(i, lines[i]+"\n"+lines[i+1])
		}
	}
	return out
}

// Screen is a scan window with its soft-wrapped rows joined (Scan).
type Screen struct {
	// Lines are the logical lines of the window, trailing spaces trimmed.
	Lines []string
	// First and Last are the indices in the screen's rows of each line's first
	// and last row (the same row when the line is one row).
	First, Last []int
	// Start is the index in Lines where the status area starts: the first line
	// whose first row is at or below the area's first row. A line that starts
	// above the area is outside it, however many of its rows are inside.
	Start int
}

// isBoxRune reports whether r is a box-drawing or block character (U+2500 to
// U+259F): a border, not text.
func isBoxRune(r rune) bool { return r >= 0x2500 && r <= 0x259F }

// joinsNext reports whether row y and row y+1 are one logical line. Autowrap
// must have moved the text on (wrapped[y]), the next row must hold text, and
// row y must neither begin nor end with a box or block character. A box edge
// that the pane wrapped is not the start of the text on the next row: a clamped
// cursor move can put the copy's first letter in the edge's last cell, and the
// two must not be read as one line.
func joinsNext(rows []string, wrapped []bool, y int) bool {
	if y+1 >= len(rows) || y >= len(wrapped) || !wrapped[y] || rows[y] == "" {
		return false
	}
	if strings.TrimSpace(rows[y+1]) == "" {
		return false
	}
	first, _ := utf8.DecodeRuneInString(rows[y])
	last, _ := utf8.DecodeLastRuneInString(rows[y])
	return !isBoxRune(first) && !isBoxRune(last)
}

// rowRun is one logical line: the positions from..to in a list of row indices.
type rowRun struct{ from, to int }

// logicalRuns groups the rows idx (ascending row indices) into logical lines.
// Consecutive rows of idx form one line while joinsNext holds between them.
func logicalRuns(rows []string, idx []int, wrapped []bool) []rowRun {
	var runs []rowRun
	for k := 0; k < len(idx); {
		j := k
		for j+1 < len(idx) && idx[j+1] == idx[j]+1 && joinsNext(rows, wrapped, idx[j]) {
			j++
		}
		runs = append(runs, rowRun{k, j})
		k = j + 1
	}
	return runs
}

// Join is the whole screen as logical lines: every row, top first, with the
// soft-wrapped rows joined as Scan joins them (joinsNext). It is the text the
// whole-screen rules read: a spend line that the width cut in two is one line.
// rows and wrapped are as for Scan.
func Join(rows []string, wrapped []bool) []string {
	idx := make([]int, len(rows))
	for i := range idx {
		idx[i] = i
	}
	runs := logicalRuns(rows, idx, wrapped)
	lines := make([]string, len(runs))
	for r, rn := range runs {
		var b strings.Builder
		for k := rn.from; k <= rn.to; k++ {
			b.WriteString(rows[idx[k]])
		}
		lines[r] = strings.TrimRight(b.String(), " ")
	}
	return lines
}

// Scan is the scan window of a screen with its soft-wrapped rows joined. rows
// are the screen's rows, top first, as drawn (trailing spaces kept), and
// wrapped[i] says that row i carries on into row i+1 because autowrap moved the
// text there (the emulator's soft-wrap flag). The window is the last ScanLines
// non-empty rows (Window). The rows of a soft-wrapped run are joined into one
// logical line with no separator, so a phrase that the width cut in two reads as
// the phrase it was (joinsNext says which rows join). A row that ends with a
// line break is a line of its own.
//
// The status area is the one StatusAreaStart gives over the rows: it starts at
// the StatusAreaLines-th counted row from the bottom. A logical line is in the
// area when its first row is, so a wrapped copy that starts above the area is
// outside it, and wrapping never widens the area. A wrap list shorter than rows
// is read as no wrap past its end.
func Scan(rows []string, wrapped []bool) Screen {
	idx := WindowIndex(rows)
	runs := logicalRuns(rows, idx, wrapped)
	sc := Screen{Lines: make([]string, len(runs)), First: make([]int, len(runs)), Last: make([]int, len(runs))}
	for r, rn := range runs {
		var b strings.Builder
		for k := rn.from; k <= rn.to; k++ {
			b.WriteString(rows[idx[k]])
		}
		sc.Lines[r] = strings.TrimRight(b.String(), " ")
		sc.First[r], sc.Last[r] = idx[rn.from], idx[rn.to]
	}
	// The status area's first row: the StatusAreaLines-th counted row from the bottom.
	counted, areaRow := 0, -1
	for k := len(idx) - 1; k >= 0; k-- {
		if NormaliseChoiceLine(rows[idx[k]]) == "" {
			continue
		}
		if counted++; counted == StatusAreaLines {
			areaRow = idx[k]
			break
		}
	}
	if areaRow >= 0 {
		sc.Start = len(runs)
		for r := range runs {
			if sc.First[r] >= areaRow {
				sc.Start = r
				break
			}
		}
	}
	return sc
}

// Tail finds the last limit line in the status area of a scan window (the
// window from StatusAreaStart). It returns the hit on that line and the window
// lines from it to the end. Only those lines decide whether a choice prompt
// blocks a resume: a numbered list above the limit line never does. When no
// single line matches (a pattern that spans lines), the whole status area is
// read and the whole window is returned, which blocks more, not less.
func Tail(cfg resume.Config, agent string, window []string, now time.Time, names ...string) (resume.Hit, []string, bool) {
	return TailFrom(cfg, agent, window, StatusAreaStart(window), now, names...)
}

// TailFrom is Tail for lines whose status area starts at start (Scan's result).
func TailFrom(cfg resume.Config, agent string, lines []string, start int, now time.Time, names ...string) (resume.Hit, []string, bool) {
	recent := lines[start:]
	for i := len(recent) - 1; i >= 0; i-- {
		if hit, ok := cfg.Detect(agent, recent[i], now, names...); ok {
			return hit, lines[start+i:], true
		}
	}
	if hit, ok := cfg.Detect(agent, strings.Join(recent, "\n"), now, names...); ok {
		return hit, lines, true
	}
	return resume.Hit{}, nil, false
}

// ResumeFamily is the family the limit rules of agent a are read by (the agent
// argument of resume.Detect). A built-in agent is its own family. A custom agent
// has the family its config names (family = "..."). Without one, the family is
// the basename of its binary when that is a built-in name, so a custom "claude-work"
// that runs claude gets the claude rules. Otherwise the family is the custom name
// when that is a built-in name, and else none ("", the generic rules only). A
// wrapper script with no family gets the generic rules; it needs family = "claude"
// for claude's. Symlinks are not followed.
func ResumeFamily(a agents.Agent) string {
	if !a.Custom {
		return a.Name
	}
	if a.Family != "" {
		return a.Family
	}
	if base := filepath.Base(a.Binary); agents.IsBuiltin(base) {
		return base
	}
	if agents.IsBuiltin(a.Name) {
		return a.Name
	}
	return ""
}
