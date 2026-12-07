//go:build unix

package ui

// The auto-resume history: what auto-resume saw and did in this session, one
// event per decision point. It lives in memory only (last resumeLogMax events,
// never written to disk). The palette command "auto-resume history" opens a
// read-only overlay of it, newest first. The overlay takes every key while it
// is open: j/k and the page keys scroll, esc or q closes.
//
// Every event text is sanitized here (logResume), so nothing an agent printed
// reaches the overlay unmasked or unsanitized.

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// resumeLogMax is how many events the history keeps; the oldest go first.
const resumeLogMax = 200

// resumeLimitLine is the most of a matched limit line the history keeps, in runes.
const resumeLimitLine = 120

// resumeDetailMax caps one event's detail text, in runes.
const resumeDetailMax = 240

// Event kinds, as the overlay shows them.
const (
	evDetected    = "detected"       // a limit line was found
	evScheduled   = "scheduled"      // a resume was set for a time
	evFired       = "fired"          // the message was sent
	evRescheduled = "rescheduled"    // a PTY agent was still printing; the wait goes on
	evSkipped     = "skipped"        // a resume did not happen; the detail says why
	evGaveUp      = "gave up"        // max_attempts reached
	evSpendCap    = "spend cap"      // a spend or credit cap: never resumed
	evRelaunched  = "relaunched"     // an exited agent was started again
	evRetrying    = "agent retrying" // the agent retries a provider error itself; no action
	evHeld        = "held"           // a fire came due while paused: held until unpaused
	evPausedAll   = "paused all"     // the session pause was turned on (detail: panes with auto-resume)
	evResumedAll  = "resumed all"    // the session pause was turned off (detail: panes with auto-resume)
)

// resumeEvent is one line of the history. tab and agent are sanitized names,
// detail is sanitized and redacted text.
type resumeEvent struct {
	at     time.Time
	tab    string
	agent  string
	kind   string
	detail string
}

// resumeLogView is the overlay state: open, and the scroll offset in lines.
type resumeLogView struct {
	open   bool
	scroll int
}

// logResume appends one event for pane p, stamped with the model clock. The
// detail is redacted and cut to resumeDetailMax runes before it is kept. The
// ring keeps the last resumeLogMax events.
//
// The overlay is newest first, so a new event lands above the rows on screen.
// A reader who has scrolled (offset > 0) keeps the same rows in view: the
// offset grows by one for each event added. At offset 0 the new event shows
// at the top.
func (m *Model) logResume(p *pane, kind, detail string) {
	// The tab is shown by its position, as "tab N" (a tab's name is the agent's
	// name after a launch, so it would repeat the agent column). A pane whose
	// tab is gone shows "closed tab".
	tab := "closed tab"
	if t, _ := m.locate(p.id); t != nil {
		tab = fmt.Sprintf("tab %d", m.tabIndex(t)+1)
	}
	m.appendResume(tab, p.name, kind, detail)
}

// logSession appends one event that is not about a single pane (the session
// pause). It shows as "all tabs · all panes".
func (m *Model) logSession(kind, detail string) {
	m.appendResume("all tabs", "all panes", kind, detail)
}

// appendResume is the one writer of the history: it sanitizes and redacts the
// text, keeps the last resumeLogMax events and keeps a scrolled overlay in place.
func (m *Model) appendResume(tab, agent, kind, detail string) {
	m.resumeLog = append(m.resumeLog, resumeEvent{
		at:     m.clock(),
		tab:    tab,
		agent:  sanitize.Chrome(agent),
		kind:   kind,
		detail: sanitize.Short(sanitize.Redact(detail), resumeDetailMax),
	})
	if n := len(m.resumeLog); n > resumeLogMax {
		m.resumeLog = slices.Clone(m.resumeLog[n-resumeLogMax:])
	}
	if m.resumeView.scroll > 0 {
		m.resumeView.scroll++
	}
}

// limitLineText is a matched limit line as the history keeps it. It is masked
// before the cut and again after it: a cut can split a token, and a token that
// is whole is always masked.
func limitLineText(line string) string {
	line = sanitize.Redact(sanitize.Short(sanitize.Redact(line), resumeLimitLine))
	if line == "" {
		return "(no line)"
	}
	return line
}

// logDetected records a limit hit for pane p with its matched line.
func (m *Model) logDetected(p *pane, hit resume.Hit) {
	m.logResume(p, evDetected, `limit line "`+limitLineText(hit.Line)+`"`)
}

// attemptText is "attempt n/max" for pane p, as the notices and history show it.
func (m Model) attemptText(p *pane) string {
	return fmt.Sprintf("attempt %d/%d", p.attempts, m.resumeCfg.MaxAttempts)
}

// openResumeLog opens the history overlay at the newest event.
func (m Model) openResumeLog() Model {
	m.resumeView = resumeLogView{open: true}
	return m
}

// resumeLogRows is the number of text rows the overlay shows: the screen less
// the title row and the status line.
func (m Model) resumeLogRows() int {
	return max(0, m.height-2)
}

// resumeLogCount is the number of body lines: one per event, or one note when
// there are none.
func (m Model) resumeLogCount() int {
	return max(1, len(m.resumeLog))
}

// resumeLogKey handles a key while the overlay is open. esc or q closes it;
// j/k, the page keys and g/G scroll, as in the help overlay. Other keys do nothing.
func (m Model) resumeLogKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	page := max(1, m.resumeLogRows())
	last := max(0, m.resumeLogCount()-page)
	switch msg.String() {
	case "esc", "q":
		m.resumeView = resumeLogView{}
		return m, nil
	case "j", "down":
		m.resumeView.scroll++
	case "k", "up":
		m.resumeView.scroll--
	case "pgdown", "ctrl+f", " ":
		m.resumeView.scroll += page
	case "pgup", "ctrl+b":
		m.resumeView.scroll -= page
	case "g", "home":
		m.resumeView.scroll = 0
	case "G", "end":
		m.resumeView.scroll = last
	}
	m.resumeView.scroll = max(0, min(m.resumeView.scroll, last))
	return m, nil
}

// resumeLogLines is the body of the overlay, newest first, one line per event,
// each cut to w cells. An empty history is one note line.
func resumeLogLines(m Model, w int) []string {
	if len(m.resumeLog) == 0 {
		return []string{"no auto-resume events yet"}
	}
	out := make([]string, 0, len(m.resumeLog))
	for i := len(m.resumeLog) - 1; i >= 0; i-- {
		e := m.resumeLog[i]
		line := fmt.Sprintf("%s  %s · %s  %s  %s", e.at.Format("15:04:05"), e.tab, e.agent, e.kind, e.detail)
		out = append(out, ansi.Truncate(line, w, "…"))
	}
	return out
}

// resumeLogStatusText is the key hint line while the overlay is open.
func resumeLogStatusText(m Model) string {
	return " auto-resume history · j/k scroll · pgup/pgdn page · esc or q close · " +
		fmt.Sprint(m.resumeView.scroll+1) + "/" + fmt.Sprint(m.resumeLogCount())
}

// overlayResumeLog draws the history over the whole screen: a title row, the
// body from the scroll offset, and the status line (the last frame line). It
// returns h lines of w cells.
func overlayResumeLog(frame []string, m Model, w, h int) []string {
	if w <= 0 || h <= 0 || len(frame) != h {
		return frame
	}
	out := make([]string, h)
	for i := range out {
		out[i] = strings.Repeat(" ", w)
	}
	if h == 1 {
		out[0] = padCells(frame[0], w)
		return out
	}
	out[0] = padCells(m.theme.Head.Render(" bearcub · auto-resume history"), w)
	body := resumeLogLines(m, w)
	rows := max(0, h-2)
	start := min(m.resumeView.scroll, max(0, len(body)-rows))
	for k := 0; k < rows; k++ {
		line := ""
		if i := start + k; i < len(body) {
			line = body[i]
		}
		out[1+k] = padCells(line, w)
	}
	out[h-1] = padCells(frame[h-1], w)
	return out
}
