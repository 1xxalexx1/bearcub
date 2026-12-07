package limitcli

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/limitscreen"
	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// The verdict kinds. Only the kind decides the exit code and the output shape.
type kind int

const (
	kindNone kind = iota
	kindResume
	kindChoice
	kindSpend
)

// The verdict lines. These strings are the stable output of limit-check.
const (
	verdictNone   = "no limit detected"
	verdictSpend  = "spend cap: would not resume"
	verdictChoice = "limit, but a choice prompt is showing: would not resume yet"
)

// considered is one line of the --verbose listing.
type considered struct {
	line    int
	area    string
	verdict string
	text    string
}

// result is one analysis: the verdict and the facts behind it.
type result struct {
	kind    kind
	verdict string
	hit     resume.Hit
	// line is the 1-based input line the limit was read on (0 when unknown).
	line int
	// area is the status area's first and last 1-based input lines (pty only; 0 when none).
	areaFrom, areaTo int
	// notes are printed after the verdict. They never change it.
	notes      []string
	considered []considered
	// hasArea is true for pty results, which print the status area line.
	hasArea bool
}

// analyze runs the detectors for mode over text (already sanitized). Each mode
// uses the same entry point the UI uses for it:
//   - pty: the status area of the scan window (limitscreen), the spend wall
//     anywhere on the screen, and the choice-prompt check, in the order of
//     resumePTY (internal/ui/autoresume.go). width is the pane width in cells
//     for the soft-wrap join (wrapByWidth); 0 joins nothing.
//   - message: DetectMessage, and the spend rule of chatLimit (chat.go).
//   - error: Detect, and the spend rule of chatLimit.
//
// turn is the rest of the chat turn's agent text (--turn, "" when not given).
// The spend rule reads turn and text together, as chatLimit reads the turn and
// the error text.
func analyze(mode string, cfg resume.Config, fam, name, turn, text string, width int, now time.Time, verbose bool) result {
	switch mode {
	case "message":
		return analyzeMessage(cfg, fam, turn, text, now, verbose)
	case "error":
		return analyzeError(cfg, fam, name, turn, text, now, verbose)
	}
	return analyzePTY(cfg, fam, name, text, width, now, verbose)
}

// wrapByWidth marks the rows of a capture that a pane of width cells soft-wrapped:
// a row exactly width cells wide is read as carried on into the next row, the
// way the UI reads the emulator's wrap flag. A capture has no flag, so a line
// that really ends at the width is joined too (documented in --help). A width of
// 0 marks no row. A capture that keeps trailing spaces (tmux capture-pane -J
// does) needs no width at all: its wrapped lines are already joined.
func wrapByWidth(rows []string, width int) []bool {
	if width <= 0 {
		return nil
	}
	w := make([]bool, len(rows))
	for i, r := range rows {
		w[i] = ansi.StringWidth(r) == width
	}
	return w
}

// analyzePTY reads a screen capture. The scan window is the last non-empty
// lines (limitscreen.Scan), with the rows wrapByWidth marks joined; its status
// area is the tail from the status-area start.
func analyzePTY(cfg resume.Config, fam, name, text string, width int, now time.Time, verbose bool) result {
	raw := strings.Split(text, "\n")
	wrapped := wrapByWidth(raw, width)
	sc := limitscreen.Scan(raw, wrapped)
	lineNo := func(k int) int { return sc.First[k] + 1 }

	res := result{hasArea: true}
	if len(sc.Lines) > 0 {
		res.areaFrom, res.areaTo = lineNo(sc.Start), sc.Last[len(sc.Lines)-1]+1
	}
	if verbose {
		res.considered = ptyConsidered(cfg, fam, name, sc.Lines, sc.Start, lineNo, now)
	}
	found := limitscreen.Hits(cfg, fam, sc.Lines[sc.Start:], now, name)
	if len(found) == 0 {
		res.kind, res.verdict = kindNone, verdictNone
		return res
	}
	first := found[0]
	res.hit = first.Hit
	res.line = lineNo(sc.Start + first.Index)
	// The spend wall rule: a spend line anywhere on the screen makes the limit a
	// spend cap, read over the joined lines as the pane reads it (screenSpend),
	// and a spend hit in the status area does too, whichever copy it is.
	spend := resume.HasSpend(fam, strings.Join(limitscreen.Join(raw, wrapped), "\n"))
	for _, f := range found {
		spend = spend || f.Hit.Kind == resume.KindSpend
	}
	if spend {
		res.kind, res.verdict = kindSpend, verdictSpend
		return res
	}
	if _, tail, ok := limitscreen.TailFrom(cfg, fam, sc.Lines, sc.Start, now, name); ok && limitscreen.ChoiceShown(tail) {
		res.kind, res.verdict = kindChoice, verdictChoice
		return res
	}
	res.kind, res.verdict = kindResume, resumeVerdict(first.Hit, cfg, now)
	return res
}

// ptyConsidered explains every line of the scan window for --verbose. A line
// above the status area is rejected as outside it, even when it holds a limit.
func ptyConsidered(cfg resume.Config, fam, name string, window []string, start int, lineNo func(int) int, now time.Time) []considered {
	var out []considered
	for k, l := range window {
		c := considered{line: lineNo(k), area: "status area", text: l}
		inArea := k >= start
		if !inArea {
			c.area = "above status area"
		}
		_, isLimit := cfg.Detect(fam, l, now, name)
		switch {
		case isLimit && inArea:
			c.verdict = "accepted"
		case isLimit:
			c.verdict = "rejected: outside status area"
		default:
			c.verdict = rejectedVerdict(resume.Rejections(fam, l), !inArea)
		}
		out = append(out, c)
	}
	return out
}

// analyzeMessage reads the final message of a chat turn (hermes only, see
// resume.LimitInMessage). Only the last MessageWindow lines are read, and the
// lines of fenced code blocks are not.
func analyzeMessage(cfg resume.Config, fam, turn, text string, now time.Time, verbose bool) result {
	res := result{}
	if !resume.LimitInMessage(fam) {
		res.notes = append(res.notes, "message mode reads hermes's final message only; "+fam+" has no message-limit rule")
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	start := max(0, len(lines)-resume.MessageWindow)
	mask := resume.FenceMask(lines[start:])
	if verbose {
		res.considered = messageConsidered(cfg, fam, lines, start, mask, now)
	}
	hit, ok := cfg.DetectMessage(fam, text, now)
	if !ok {
		res.kind, res.verdict = kindNone, verdictNone
		return res
	}
	res.hit = hit
	res.line = messageLine(lines, start, mask, hit.Line)
	if hit.Kind == resume.KindSpend || resume.HasSpend(fam, spendText(turn, text)) {
		res.kind, res.verdict = kindSpend, verdictSpend
		return res
	}
	res.kind, res.verdict = kindResume, resumeVerdict(hit, cfg, now)
	return res
}

// messageConsidered explains each line of a message for --verbose.
func messageConsidered(cfg resume.Config, fam string, lines []string, start int, mask []bool, now time.Time) []considered {
	var out []considered
	for k, l := range lines {
		c := considered{line: k + 1, area: fmt.Sprintf("last %d lines", resume.MessageWindow), text: l}
		switch {
		case k < start:
			c.area = fmt.Sprintf("above the last %d lines", resume.MessageWindow)
			c.verdict = "rejected: outside the message window"
		case mask[k-start]:
			c.verdict = "rejected: code fence"
		default:
			if _, ok := cfg.DetectMessage(fam, l, now); ok {
				c.verdict = "accepted"
			} else {
				c.verdict = rejectedVerdict(resume.Rejections(fam, l), false)
			}
		}
		out = append(out, c)
	}
	return out
}

// messageLine is the 1-based line of the first unfenced line in the message
// window equal to the hit's line, or 0.
func messageLine(lines []string, start int, mask []bool, hitLine string) int {
	for k := start; k < len(lines); k++ {
		if !mask[k-start] && lines[k] == hitLine {
			return k + 1
		}
	}
	return 0
}

// analyzeError reads a chat or ACP error text with the agent's detectors, as
// the chat error path does (Detect, then the spend rule of chatLimit).
func analyzeError(cfg resume.Config, fam, name, turn, text string, now time.Time, verbose bool) result {
	res := result{}
	lines := strings.Split(text, "\n")
	if verbose {
		res.notes = append(res.notes, "error mode checks each line alone; a phrase that wraps can read differently")
		res.considered = errorConsidered(cfg, fam, name, lines, now)
	}
	hit, ok := cfg.Detect(fam, text, now, name)
	if !ok {
		res.kind, res.verdict = kindNone, verdictNone
		return res
	}
	res.hit = hit
	for k, l := range lines {
		if l == hit.Line {
			res.line = k + 1
			break
		}
	}
	if hit.Kind == resume.KindSpend || resume.HasSpend(fam, spendText(turn, text)) {
		res.kind, res.verdict = kindSpend, verdictSpend
		return res
	}
	res.kind, res.verdict = kindResume, resumeVerdict(hit, cfg, now)
	return res
}

// spendText is what the spend rule reads: the turn's text (when --turn gave
// it) followed by the input, as chatLimit reads turnText and the error text.
func spendText(turn, text string) string {
	if turn == "" {
		return text
	}
	return turn + "\n" + text
}

// errorConsidered explains each line of an error text for --verbose.
func errorConsidered(cfg resume.Config, fam, name string, lines []string, now time.Time) []considered {
	var out []considered
	for k, l := range lines {
		c := considered{line: k + 1, area: "text", text: l}
		if _, ok := cfg.Detect(fam, l, now, name); ok {
			c.verdict = "accepted"
		} else {
			c.verdict = rejectedVerdict(resume.Rejections(fam, l), false)
		}
		out = append(out, c)
	}
	return out
}

// rejectedVerdict is the verbose verdict of a line that holds no accepted limit:
// its rejections, or "no limit text" when there are none. outside adds the
// status-area reason first.
func rejectedVerdict(rej []resume.Rejection, outside bool) string {
	if len(rej) == 0 {
		// No limit text at all: outside the status area it is just output, not a
		// rejected limit.
		if outside {
			return "no limit text (outside status area)"
		}
		return "no limit text"
	}
	var reasons []string
	if outside {
		reasons = append(reasons, "outside status area")
	}
	for _, r := range rej {
		reasons = append(reasons, r.Reason+" ("+echo(r.Pattern)+")")
	}
	return "rejected: " + strings.Join(reasons, "; ")
}

// resumeVerdict is the verdict for a limit that would resume: at the reset
// time (plus the jitter) when the text gives one that is still ahead, else
// after the fallback wait. It is resume.Schedule for the first attempt.
func resumeVerdict(hit resume.Hit, cfg resume.Config, now time.Time) string {
	at := resume.Schedule(hit, 1, now, cfg)
	if !hit.ResetAt.IsZero() && hit.ResetAt.After(now) {
		// Schedule puts a reset at ResetAt plus the jitter; a reset under
		// MinResetWait away is put at the minimum plus the jitter instead.
		if at.After(hit.ResetAt.Add(cfg.Jitter)) {
			return fmt.Sprintf("limit: would resume at %s (reset time from the text was under a minute away: waiting the %s minimum, plus jitter)",
				at.Format(time.RFC3339), resume.HumanWait(resume.MinResetWait))
		}
		return fmt.Sprintf("limit: would resume at %s (reset time from the text, plus %s jitter)",
			at.Format(time.RFC3339), resume.HumanWait(cfg.Jitter))
	}
	return "limit: would resume after fallback wait " + resume.HumanWait(at.Sub(now))
}

// echo is how agent text or a pattern is shown: one line, control and bidi
// characters removed, capped, and any token-shaped secret redacted.
func echo(s string) string { return sanitize.Redact(sanitize.Short(s, 1000)) }

// exitCode is the --exit-code result for the verdict.
func (r result) exitCode() int {
	switch r.kind {
	case kindSpend:
		return exitSpend
	case kindResume, kindChoice:
		return exitLimit
	}
	return exitOK
}

// print writes the result: the verdict line, the facts behind a limit, the
// notes, and with verbose the listing of every line considered.
func (r result) print(w *writer, verbose bool) {
	w.println(r.verdict)
	if r.kind != kindNone {
		src := "builtin"
		if r.hit.FromConfig {
			src = "config"
		}
		w.println("rule: " + echo(r.hit.Pattern) + " (" + src + ")")
		w.println(`matched: "` + sanitize.Redact(sanitize.Chrome(r.hit.Phrase)) + `"`)
		if r.line > 0 {
			w.println(fmt.Sprintf("line: %d", r.line))
		}
		if r.hasArea && r.areaFrom > 0 {
			w.println(fmt.Sprintf("status area: lines %d-%d", r.areaFrom, r.areaTo))
		}
	}
	for _, n := range r.notes {
		w.println("note: " + n)
	}
	if verbose && len(r.considered) > 0 {
		w.println("considered:")
		for _, c := range r.considered {
			w.println(fmt.Sprintf("  line %-4d %-22s %s  %s", c.line, c.area, c.verdict, `"`+echo(c.text)+`"`))
		}
	}
}
