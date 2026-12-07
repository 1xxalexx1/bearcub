//go:build unix

package ui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/limitscreen"
	"github.com/1xxalexx1/bearcub/internal/notify"
	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/resume"
)

// Auto-resume: when an agent reports a usage limit, bearcub waits for the reset
// and types the configured message into the user's own agent once. It never
// switches accounts or keys, and it never works around a limit.

// statusAreaLines is how many counted lines at the bottom of a PTY screen are
// the agent's own status area. A counted line is a line that is not empty and
// not border-only after normaliseChoiceLine, so a box's top and bottom rules do
// not use up the count. The area holds a limit line above an input box (top
// border, prompt, bottom border) and one to three footer lines. A limit line
// higher up is output that was printed, and it does not arm or fire a resume.
const statusAreaLines = limitscreen.StatusAreaLines

// limitAbsentFor and limitAbsentScans are how long, and over how many scans, a
// limit text must be missing from the status area before it is forgotten. Both
// hold: a repaint whose erase and rewrite arrive in two PTY reads leaves the
// status area empty for one scan, and that must not look like a new copy.
const (
	limitAbsentFor   = 2 * time.Second
	limitAbsentScans = 2
)

// autoresumeSendTap is a test seam: when set, it is told each message the fire
// types into a PTY pane, just before the write. Nil outside the safety harness
// (autoresume_safety_test.go).
var autoresumeSendTap func(paneID int, text string)

// ptyIdleFor is how long a PTY agent's screen must stay unchanged before the
// resume message is typed into it. An agent that is still printing is never
// typed into.
const ptyIdleFor = 5 * time.Second

// spinnerGlyphs are the frames of common spinners and bullets. The idle check
// drops them, so a spinner that turns does not count as printing.
const spinnerGlyphs = "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏◐◓◑◒|/-\\·•●"

// normaliseChoiceLine and choiceShown are the shared rules of internal/limitscreen,
// which `bearcub limit-check` calls too.
func normaliseChoiceLine(l string) string { return limitscreen.NormaliseChoiceLine(l) }

// choiceShown reports whether a scan window ends in a choice prompt (limitscreen.ChoiceShown).
func choiceShown(raw []string) bool { return limitscreen.ChoiceShown(raw) }

// clockTokens are the time-like tokens the idle check treats as one value: a
// clock (12:34, 1:02:03), an elapsed time (12s, 1.4s) or 1m 23s. Every other
// digit counts, so a counter that moves ("3 of 9" to "4 of 9") is still printing.
var clockTokens = regexp.MustCompile(`\d{1,2}:\d{2}(:\d{2})?|\d+(\.\d+)?s\b|\d+m\s?\d+s`)

// episodeGap: a limit this long after the last resume starts a new episode,
// so the attempt count restarts. Hits closer together count toward max_attempts.
const episodeGap = time.Hour

// postFireCooldown: after a resume fires on a PTY pane, no new episode arms on
// that pane for this long, whatever the text says. The copy that was just
// answered can come back as a rewrap, or after a spinner pushed it out of view
// and back; the attempt cap alone would still allow a second send.
const postFireCooldown = 10 * time.Minute

// limitState is one limit episode of a pane. It lasts from the limit until the
// resume fires (or until the pane is cancelled or closed).
type limitState struct {
	id        int
	hit       resume.Hit
	at        time.Time // when the resume fires (zero until armed)
	known     bool      // at comes from a reset time in the output
	scheduled bool      // a tick is pending for at (or, when held, the episode waits for unpause)
	gaveUp    bool      // max_attempts reached; nothing is scheduled
	spend     bool      // a spend or credit cap (resume.KindSpend): never scheduled, sticky for the episode
	// held is set when the fire came due while the session is paused (autopause.go).
	// Nothing was sent and no tick is pending; unpausing re-runs the fire checks.
	held bool
	// heldLines are the status-area copies (lineKey) when the fire was held. A
	// copy among them is old: its reset is not read again (scanScreen).
	heldLines map[string]bool
	// cooling is set when the copy came within postFireCooldown of a resume on the
	// pane: the episode is shown (the limited badge) and never armed. It ends when
	// the cooldown does, or when the user types or toggles auto-resume.
	cooling bool
	// quietSnap is the screen fingerprint (screenFingerprint) at the last fire
	// check, and quietAt is when it was first seen in that state. Zero until the
	// first check.
	quietSnap string
	quietAt   time.Time
}

// resumeMsg is the scheduled resume for one episode of one pane. Ticks for an
// episode that was cancelled or replaced are dropped.
type resumeMsg struct {
	pane    int
	episode int
}

// tickAfter is the default scheduler: a single tea.Tick.
func tickAfter(d time.Duration, msg tea.Msg) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return msg })
}

// noteLimit records a limit hit for pane p. With one episode already pending
// it does nothing. A spend cap (resume.KindSpend) marks the pane and never
// arms: waiting does not clear it. A copy the user typed past (typedInPane)
// does not arm again on this pane for episodeGap. A copy within postFireCooldown
// of a resume is a cooling episode (armGate), whatever the pane kind and
// whatever auto-resume says. Otherwise with auto-resume on it arms the resume;
// with it off it only keeps the limited badge and tells the user how to turn it on.
func (m *Model) noteLimit(p *pane, hit resume.Hit) tea.Cmd {
	now := m.clock()
	if p.billing && hit.Kind != resume.KindSpend {
		m.blockBilling(p, hit)
		return nil
	}
	if p.limit != nil {
		if p.limit.cooling && now.Sub(p.lastFire) >= postFireCooldown {
			p.limit = nil
		} else {
			// A held or cooling episode may take a new copy only if the user did not
			// type past it (guard 1). A typed-past copy ends the episode instead, so
			// nothing arms on it. A pending episode is not changed by a new copy.
			if (p.limit.held || p.limit.cooling) && hit.Kind != resume.KindSpend && m.typedPastCopy(p, hit) {
				m.endTypedPast(p)
				return nil
			}
			if p.limit.held {
				m.heldReset(p, hit)
			}
			// A cooling episode follows the copy now on screen. Its reset is read
			// here, when the copy was printed, not when the cooldown ends.
			if p.limit.cooling && hit.Kind != resume.KindSpend {
				p.limit.hit = hit
			}
			return nil
		}
	}
	if m.episodeCountExpired(p) {
		p.attempts = 0
	}
	if m.typedPastCopy(p, hit) {
		m.endTypedPast(p)
		return nil
	}
	p.typedPast = false
	m.nextEpisode++
	p.limit = &limitState{id: m.nextEpisode, hit: hit}
	m.logDetected(p, hit)
	if hit.Kind == resume.KindSpend {
		m.giveUpSpend(p, "never resumed: a spend cap needs you")
		return nil
	}
	if hit.TooFar {
		m.logResume(p, evScheduled, "reset time too far ahead, using fallback")
	}
	// The attempt cap comes before the cooldown: it is the same whatever the timing.
	if p.autoResume && p.attempts >= m.resumeCfg.MaxAttempts {
		p.limit.gaveUp = true
		m.notice = fmt.Sprintf("auto-resume gave up after %d attempts", p.attempts)
		m.logResume(p, evGaveUp, fmt.Sprintf("gave up after %d attempts", p.attempts))
		notifyPane(p, attnGaveUp, notify.GaveUpDetail(p.attempts))
		return nil
	}
	if cmd, ok := m.armGate(p); !ok {
		return cmd
	}
	if !p.autoResume {
		m.notice = "limit hit · " + m.prefixName() + " R to auto-resume"
		m.logResume(p, evSkipped, "auto-resume is off: "+m.prefixName()+" R to arm it")
		return nil
	}
	return m.arm(p)
}

// inCooldown reports whether pane p fired a resume less than postFireCooldown
// ago. A pane that never fired is not in cooldown.
func (m Model) inCooldown(p *pane) bool {
	return !p.lastFire.IsZero() && m.clock().Sub(p.lastFire) < postFireCooldown
}

// episodeCountExpired reports whether the attempt count of pane p restarts: an
// hour (episodeGap) has passed since its last counted attempt or fire, whichever
// is later. A pane that never made an attempt has no count to keep, so it is
// expired.
func (m Model) episodeCountExpired(p *pane) bool {
	last := p.lastAttempt
	if p.lastFire.After(last) {
		last = p.lastFire
	}
	return last.IsZero() || m.clock().Sub(last) > episodeGap
}

// countAttempt counts one attempt of pane p that sent nothing: a fire check that
// found the agent still printing. The count restarts an hour after it (episodeGap).
func (p *pane) countAttempt(now time.Time) {
	p.attempts++
	p.lastAttempt = now
}

// countFire counts an attempt that sent the message or relaunched the agent, and
// starts the cooldown (lastFire). Skipped fires never call it.
func (p *pane) countFire(now time.Time) {
	p.countAttempt(now)
	p.lastFire = now
}

// armGate is the one cooldown gate. Every path that would arm the pending episode
// of p runs it first: noteLimit, toggleAutoResume, rerunEpisode (unpause) and
// settleCooling (the countdown tick). Inside postFireCooldown of the pane's last
// fire the episode is cooling: nothing is scheduled or held, the badge shows it,
// and the countdown tick runs until it is settled. This holds for every pane
// kind and whatever auto-resume says. It returns false when the episode must not
// arm; the command is the countdown tick to run, if any.
func (m *Model) armGate(p *pane) (tea.Cmd, bool) {
	if p.limit == nil {
		return nil, true
	}
	// The billing mark wins over every path that would arm (toggle, unpause, the
	// cooldown tick): the episode becomes a spend cap and nothing is armed.
	if p.billing && !p.limit.spend {
		m.blockBilling(p, p.limit.hit)
		return nil, false
	}
	// Guard 1 applies to every path that would arm: a copy the user typed past
	// never arms, whatever path brought it here (a toggle clears the record first).
	if !p.limit.spend && m.typedPastCopy(p, p.limit.hit) {
		m.endTypedPast(p)
		return nil, false
	}
	if !m.inCooldown(p) {
		return nil, true
	}
	l := p.limit
	l.cooling, l.scheduled, l.held = true, false, false
	m.notice = "limit seen again within 10m of a resume: not re-armed"
	m.logResume(p, evSkipped, "limit seen again within 10m of a resume: not re-armed")
	return m.armCountdown(), false
}

// giveUpSpend ends the pending episode of p as a spend cap: it is never
// resumed, and nothing is scheduled, held or cooling. Waiting does not clear it.
// The episode is kept as it is (the verdict is sticky): the cooling and cancel
// paths of the tick never drop a spend episode, so a later copy cannot replace it.
func (m *Model) giveUpSpend(p *pane, detail string) {
	l := p.limit
	l.spend, l.gaveUp, l.scheduled, l.held, l.cooling = true, true, false, false, false
	m.notice = "spend limit: auto-resume skipped"
	m.logResume(p, evSpendCap, detail)
	notifyPane(p, attnGaveUp, notify.SpendDetail)
}

// blockBilling gives up a usage limit on pane p because billing text was seen in
// the pane (the billing mark, billing). The copy never arms: the episode is a spend
// cap, and it stays one until the user types into the pane or relaunches it.
func (m *Model) blockBilling(p *pane, hit resume.Hit) {
	if p.limit != nil && p.limit.spend {
		return
	}
	if p.limit == nil {
		m.nextEpisode++
		p.limit = &limitState{id: m.nextEpisode, hit: hit}
		m.logDetected(p, hit)
	}
	m.giveUpSpend(p, "blocked: billing text was seen in this pane")
}

// screenSpend reports whether the whole visible screen of PTY pane p holds a
// spend or credit-cap line. The status area is not the limit: a billing line
// printed above it still makes a usage limit on the same screen a spend cap.
// The rows are read as logical lines (limitscreen.Join), so a spend line that
// the pane's width soft-wrapped is read whole. Each line gets the keyword
// prefilter first (resume.SpendCandidate), so most lines cost a string search.
func (m Model) screenSpend(p *pane) bool {
	rows, wrapped := screenRows(p)
	return m.spendInLines(p, limitscreen.Join(rows, wrapped))
}

// historyScanMax caps the scrollback lines one billing read decodes. A read
// takes the lines pushed since the last read; the ones past the cap are dropped
// unread, and the read reports them lost.
const historyScanMax = 10000

// historySpend reads the scrollback lines pushed into pane p since the last read:
// each one is decoded to plain text (ScrollbackText, so styles and cursor moves
// are already applied), and the rows are read as printed and as logical lines
// joined across the soft wraps (spendCandidates). It reports whether a spend line
// is among them, and whether lines were dropped unread: the emulator's history
// cap passed the cursor, the read cap did, or the emulator was replaced. A
// dropped line may have been billing text, so the caller sets the billing mark
// for a lost read (fail safe). The cursor (p.histCursor) advances on every read,
// so each line is read once.
func (m Model) historySpend(p *pane) (found, lost bool) {
	em := p.session.Emulator()
	pushed := em.ScrollbackPushed()
	oldest := pushed - em.ScrollbackLen()
	from := p.histCursor
	if from > pushed {
		// A new emulator: none of its history was read, so it counts as lost.
		from, lost = 0, true
	}
	if from < oldest {
		from, lost = oldest, true // lines past the history limit are gone
	}
	if from < pushed-historyScanMax {
		from, lost = pushed-historyScanMax, true // past the read cap
	}
	p.histCursor = pushed
	if from >= pushed {
		return false, lost
	}
	rows := make([]string, 0, pushed-from)
	em.ScrollbackTextRange(from-oldest, pushed-oldest, func(_ int, text string) {
		rows = append(rows, text)
	})
	return m.spendInLines(p, spendCandidates(rows, p.cols)), lost
}

// billText is a row or a window title as a reader sees it: tabs, no-break
// spaces and control characters are blanks, zero-width format characters are
// dropped, and each run of blanks is one space. A cursor move or a tab that
// stands where a space was printed therefore reads as that space. It only adds
// blanks and removes invisible characters, so a phrase on screen reads here.
func billText(s string) string {
	if plainBillText(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	blank := false
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Cf, r):
			continue
		case r == ' ' || r == '\t' || r == 0xa0 || unicode.IsControl(r):
			if !blank && b.Len() > 0 {
				b.WriteByte(' ')
			}
			blank = true
			continue
		}
		blank = false
		b.WriteRune(r)
	}
	return b.String()
}

// plainBillText reports whether billText would return s unchanged: no blank run to
// collapse, no tab or no-break space, no control or zero-width character. It is
// the common case (ordinary printed text), so it costs no allocation.
func plainBillText(s string) bool {
	prevBlank := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= utf8.RuneSelf {
			return false
		}
		if c < 0x20 || c == 0x7f || c == '\t' {
			return false
		}
		if c == ' ' {
			if prevBlank || i == 0 {
				return false
			}
			prevBlank = true
			continue
		}
		prevBlank = false
	}
	return true
}

// titleSpend reports whether the window title of pane p holds a spend line that
// was set since the last read. The title is read after every output update, and
// each value is read once (titleRead), as scrollback lines are: a title that
// stays after the user typed does not set the mark again. A title overwritten
// again inside one update is not seen (see auto-resume.md).
func (m Model) titleSpend(p *pane) bool {
	t := p.session.Emulator().Title()
	if t == p.titleRead {
		return false
	}
	p.titleRead = t
	return t != "" && m.spendInLines(p, []string{t})
}

// spendCandidates returns the rows, and each run of rows the pane's width
// soft-wrapped (a row shorter than cols ends a logical line) joined into one
// line. Each candidate is read on its own, so a phrase is read at a line start
// as printed and as a logical line.
func spendCandidates(rows []string, cols int) []string {
	out := append([]string(nil), rows...)
	var cur strings.Builder
	n := 0
	for i, r := range rows {
		cur.WriteString(r)
		n++
		if i == len(rows)-1 || utf8.RuneCountInString(strings.TrimRight(r, " ")) < cols {
			if n > 1 {
				out = append(out, cur.String())
			}
			cur.Reset()
			n = 0
		}
	}
	return out
}

// spendInLines reports whether any of lines is a spend line for pane p's agent.
// A line goes to resume.HasSpend only past the keyword prefilter, so a prefilter
// miss is final and the cost is a string search per line.
func (m Model) spendInLines(p *pane, lines []string) bool {
	name := m.resumeName(p)
	for _, l := range lines {
		l = billText(l)
		if resume.SpendCandidate(l) && resume.HasSpend(name, l) {
			return true
		}
	}
	return false
}

// readBilling reads the billing text of pane p and sets the pane's billing mark
// when it finds a spend line. Every read covers the same three places: the
// scrollback lines pushed since the last read (historySpend), the visible screen
// (screenSpend) and the window title (titleSpend). A read that lost lines unread
// sets the mark too, because the lost lines may have been billing text. The
// reads run whenever auto-resume is on, whatever the output chunk held: there is
// no raw-byte gate. It reports whether a spend line was found by this read.
func (m *Model) readBilling(p *pane) bool {
	hist, lost := m.historySpend(p)
	scr := m.screenSpend(p)
	ttl := m.titleSpend(p)
	found := hist || scr || ttl
	if found || lost {
		p.billing = true
	}
	return found
}

// spendAfterResize reads the screen of pane p after its emulator was resized. A
// resize reflows the rows, so a billing line that had scrolled above the visible
// screen can come back into view while an episode is pending. No scan runs for
// that, so the read is made here: a billing line on the screen gives up the
// episode as a spend cap, and it is never cleared by a resize.
func (m *Model) spendAfterResize(p *pane) {
	if !p.autoResume {
		// Billing text is read only while auto-resume is on; turning it on reads
		// the scrollback and the screen again (toggleAutoResume).
		return
	}
	found := m.readBilling(p)
	if !found || p.limit == nil || p.limit.spend {
		return
	}
	m.giveUpSpend(p, "a spend or credit line is on screen after a resize: never resumed")
}

// heldReset takes a later reset time from a new limit line while the episode of
// p is held by a pause. The episode is re-scheduled for that reset and stays
// held: nothing is sent, and the fire waits for the new reset. A line with no
// reset, a reset that is not ahead of the clock, or one not later than the
// episode's own reset changes nothing.
func (m *Model) heldReset(p *pane, hit resume.Hit) {
	l := p.limit
	now := m.clock()
	if hit.ResetAt.IsZero() || !hit.ResetAt.After(now) || !hit.ResetAt.After(l.hit.ResetAt) {
		return
	}
	m.logDetected(p, hit)
	l.hit = hit
	l.at = resume.Schedule(hit, p.attempts+1, now, m.resumeCfg)
	l.known = true
	m.logResume(p, evScheduled, "held: reset time moved to "+l.at.Format("15:04:05")+", fire waits for it")
}

// typedInPane ends the limit episode of p because the user typed into it. The
// user's text is never resumed over, and it is not an attempt. The copy is
// recorded as typed past: it does not arm again on this pane for episodeGap,
// however it is redrawn (freshKey). Toggling auto-resume clears the record.
func (m *Model) typedInPane(p *pane) {
	if p.limit == nil {
		return
	}
	now := m.clock()
	if p.cancelled == nil {
		p.cancelled = make(map[string]time.Time)
	}
	for k, until := range p.cancelled {
		if !now.Before(until) {
			delete(p.cancelled, k)
		}
	}
	p.cancelled[freshKey(p.limit.hit)] = now.Add(episodeGap)
	if p.autoResume {
		m.notice = "auto-resume cancelled: you typed in this pane"
		m.logResume(p, evSkipped, "you typed in this pane: auto-resume cancelled")
	} else {
		m.logResume(p, evSkipped, "you typed in this pane: limit cleared (auto-resume off)")
	}
	p.limit = nil
}

// typedText is typedInPane for text the user types or pastes into pane p. Only
// this clears the billing mark: a mouse press and the prefix byte end a limit
// episode through typedInPane, and leave the mark (docs/features/auto-resume.md,
// Billing wall). A billing line still on the screen sets the mark again at the
// next read.
func (m *Model) typedText(p *pane) {
	p.billing = false
	m.typedInPane(p)
}

// textInput reports whether a key is text input for the billing mark: text, a
// space, a paste, backspace or enter. Arrows, tab, escape and other control keys
// are not, and neither is a mouse event.
func textInput(msg tea.KeyMsg) bool {
	return msg.Paste || msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace ||
		msg.Type == tea.KeyBackspace || msg.Type == tea.KeyEnter
}

// apiKeyBlocked reports whether pane p is an API-key preset pane that may not
// auto-resume: its billing is per use, so a resume would spend money the user
// did not approve for that turn. The config switch is [resume] api_key_panes.
func (m Model) apiKeyBlocked(p *pane) bool {
	return p.preset != "" && !m.resumeCfg.APIKeyPanes
}

// typedPastCopy reports whether hit is a copy the user typed past on pane p and
// that is still shut (typedInPane, until its episodeGap runs out).
func (m Model) typedPastCopy(p *pane, hit resume.Hit) bool {
	until, ok := p.cancelled[freshKey(hit)]
	return ok && m.clock().Before(until)
}

// endTypedPast ends the episode of p on a copy the user typed past: nothing is
// armed or kept, and the pane says so (guard 1). The notice and the title stay
// until a copy arms or auto-resume is toggled.
func (m *Model) endTypedPast(p *pane) {
	p.limit = nil
	p.typedPast = true
	m.notice = "auto-resume: this limit was typed past earlier; not re-armed · " +
		m.prefixName() + " R twice clears that, then a new copy arms"
	m.logResume(p, evSkipped, "this limit was typed past: not re-armed")
}

// arm works out when the pending episode fires and, with auto-resume on,
// schedules its tick. The attempt number is the next one to be made. Callers
// run armGate first: arm itself does not check the cooldown.
func (m *Model) arm(p *pane) tea.Cmd {
	l := p.limit
	if l.spend || p.billing {
		return nil
	}
	now := m.clock()
	at := resume.Schedule(l.hit, p.attempts+1, now, m.resumeCfg)
	if !l.hit.ResetAt.IsZero() && l.hit.ResetAt.After(now) {
		return m.armAt(p, at, true, "reset time parsed", now)
	}
	return m.armAt(p, at, false, "fallback wait", now)
}

// armAfterCooldown arms a cooling copy when its cooldown is over (settleCooling).
// The cooldown was the wait, so the copy is not put back on the fallback backoff.
// A reset time still ahead is kept: the resume is due at that reset, plus jitter.
// Otherwise it is due now, plus jitter. The idle check before the fire still runs.
func (m *Model) armAfterCooldown(p *pane) tea.Cmd {
	l := p.limit
	if l.spend || p.billing {
		return nil
	}
	now := m.clock()
	if !l.hit.ResetAt.IsZero() && l.hit.ResetAt.After(now) {
		return m.arm(p)
	}
	return m.armAt(p, now.Add(m.resumeCfg.Jitter), false, "cooldown over", now)
}

// armAt sets the due time of the pending episode of p and, with auto-resume on,
// schedules its tick. Each arm starts a new episode id, so a tick still in flight
// from an earlier arm is dropped when it comes and re-arming never leaves two
// chains running. Callers run armGate first.
func (m *Model) armAt(p *pane, at time.Time, known bool, reason string, now time.Time) tea.Cmd {
	l := p.limit
	l.cooling = false
	l.at, l.known = at, known
	if !p.autoResume {
		l.scheduled = false
		return nil
	}
	attempt := p.attempts + 1
	m.nextEpisode++
	l.id = m.nextEpisode
	l.scheduled = true
	m.logResume(p, evScheduled, fmt.Sprintf("resumes %s · attempt %d/%d · %s",
		l.at.Format("15:04:05"), attempt, m.resumeCfg.MaxAttempts, reason))
	return m.after(max(0, l.at.Sub(now)), resumeMsg{pane: p.id, episode: l.id})
}

// seenText is what a scan remembers of a limit copy (freshKey): how many scans
// in a row no copy of it was in the status area, and the wall time of the first
// of them. A copy that is in the status area has no absence (the zero value).
type seenText struct {
	absent int
	since  time.Time
}

// lineKey is a status-area line for comparison: its whitespace collapsed.
func lineKey(line string) string {
	return strings.Join(strings.Fields(line), " ")
}

// statusLineSet is the set of the limit copies in pane p's status area, by lineKey.
func (m *Model) statusLineSet(p *pane) map[string]bool {
	set := make(map[string]bool)
	for _, h := range m.statusHits(p) {
		set[lineKey(h.hit.Line)] = true
	}
	return set
}

// freshKey is the identity of a limit copy for freshness and for the typed-past
// record: the detector's pattern and the phrase it matched, with the phrase's
// whitespace collapsed and its borders trimmed (normaliseChoiceLine). A copy that
// wraps differently, or is drawn in a box, is the same key. The raw line is not
// used, so a re-padded line is not a new copy.
func freshKey(h resume.Hit) string {
	phrase := strings.Join(strings.Fields(normaliseChoiceLine(strings.ToLower(h.Phrase))), " ")
	return h.Pattern + "\x00" + phrase
}

// statusHit is one limit copy in the status area of a PTY pane: its freshness key
// and the hit the detectors read from it.
type statusHit struct {
	key string
	hit resume.Hit
}

// statusHits reads the status area of PTY pane p for limit copies, in screen
// order, one entry per detection (a key can appear more than once, with two
// reset times). Each line is read alone and with the line after it, so a copy
// that wraps (the phrase on one line, its reset on the next) is one hit, and two
// copies on adjacent lines are both found. The lines keep their indentation: an
// indented line is printed text to the detectors (acceptMessage).
func (m *Model) statusHits(p *pane) []statusHit {
	sc := screenScan(p)
	area := sc.Lines[sc.Start:]
	text := strings.Join(area, "\n")
	if c := p.status; c != nil && c.text == text {
		return c.hits
	}
	var out []statusHit
	for _, f := range limitscreen.Hits(m.resumeCfg, m.resumeName(p), area, m.clock(), p.name) {
		out = append(out, statusHit{key: freshKey(f.Hit), hit: f.Hit})
	}
	// The detectors run only when the status area changed: an output chunk that
	// leaves it as it was (most of them) costs one string comparison.
	p.status = &statusCache{text: text, hits: out}
	return out
}

// statusCache is the last read of a pane's status area and the limit copies
// found in it (statusHits).
type statusCache struct {
	text string
	hits []statusHit
}

// absentStep updates the remembered copies after a scan: a copy in the status
// area (present) has no absence; any other remembered copy counts one more
// absent scan, and is forgotten only after limitAbsentScans scans in a row AND
// limitAbsentFor of wall time since the first of them. So a repaint split across
// two reads (an erase, then the rewrite) is one copy, and a clear screen that
// stays clear is a new copy printed later.
func absentStep(seen map[string]seenText, present map[string]bool, now time.Time) map[string]seenText {
	next := make(map[string]seenText, len(seen)+len(present))
	for k := range present {
		next[k] = seenText{}
	}
	for k, st := range seen {
		if present[k] {
			continue
		}
		if st.absent == 0 {
			st.since = now
		}
		st.absent++
		if st.absent >= limitAbsentScans && now.Sub(st.since) >= limitAbsentFor {
			continue
		}
		next[k] = st
	}
	return next
}

// scanScreen checks the status area of a PTY pane for a limit. A limit copy is
// fresh only when it is not remembered (absentStep). While any copy stays in the
// status area it is not fresh, however the agent repaints: a row shift, a ghost
// duplicate or a rewrap is the same copy (freshKey).
func (m *Model) scanScreen(p *pane) tea.Cmd {
	if p.session == nil || p.kind != kindSession {
		return nil
	}
	now := m.clock()
	// Billing text is read only while auto-resume is on for the pane. A billing
	// line printed and scrolled off within one output update is read from the
	// scrollback it entered; the turn-on read covers what was printed while off.
	seen := false // billing text is on the screen or in the new scrollback at this scan
	if p.autoResume {
		seen = m.readBilling(p)
	}
	hits := m.statusHits(p)
	present := make(map[string]bool, len(hits))
	var fresh []statusHit
	for _, h := range hits {
		if present[h.key] {
			continue
		}
		present[h.key] = true
		if _, known := p.seenScreen[h.key]; !known {
			fresh = append(fresh, h)
		}
	}
	p.seenScreen = absentStep(p.seenScreen, present, now)
	if p.limit != nil && p.limit.held {
		// A held episode takes a later reset from a copy printed after the hold.
		// heldReset ignores a reset that is not later than the episode's own.
		key := freshKey(p.limit.hit)
		for _, h := range hits {
			if h.key == key && !p.limit.heldLines[lineKey(h.hit.Line)] {
				m.heldReset(p, h.hit)
			}
		}
	}
	// A spend wall makes the pane a spend cap whichever copy carries it: a spend
	// hit in the status area (fresh or not) sets the billing mark, and the mark
	// is what the screen and scrollback reads above set. A spend line that
	// arrives while a usage copy is armed ends that episode now.
	for _, h := range hits {
		if h.hit.Kind == resume.KindSpend {
			p.billing, seen = true, true
		}
	}
	// A pending usage episode gives up at once when billing text is seen now, and
	// when the mark is set from earlier (the copy is then blocked in noteLimit).
	if p.billing && p.limit != nil && !p.limit.spend {
		if seen {
			m.giveUpSpend(p, "a spend or credit line is on screen: never resumed")
		} else {
			m.blockBilling(p, p.limit.hit)
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	hit := fresh[0].hit
	for _, h := range fresh {
		if h.hit.Kind == resume.KindSpend {
			hit = h.hit
			break
		}
	}
	if seen {
		hit.Kind = resume.KindSpend
	}
	return m.noteLimit(p, hit)
}

// expireAbsent is the countdown tick's pass over the copies pane p remembers. A
// copy that no scan found in the status area is forgotten once the pane has been
// quiet for limitAbsentFor and the status area, read again now, still has no
// copy. So a limit printed after a long quiet stretch is a new copy and arms; a
// scan alone would see it as the copy it saw before. A copy that is in the status
// area now has no absence.
func (m *Model) expireAbsent(p *pane, now time.Time) {
	if len(p.seenScreen) == 0 {
		return
	}
	present := make(map[string]bool)
	if p.session != nil && p.kind == kindSession {
		for _, h := range m.statusHits(p) {
			present[h.key] = true
		}
	}
	quiet := now.Sub(p.lastOut) >= limitAbsentFor
	for k, st := range p.seenScreen {
		switch {
		case present[k]:
			st.absent = 0
			p.seenScreen[k] = st
		case st.absent >= 1 && quiet:
			delete(p.seenScreen, k)
		}
	}
}

// expireAbsentAll runs expireAbsent over every pane of every tab.
func (m *Model) expireAbsentAll() {
	now := m.clock()
	for _, t := range m.tabs {
		for i := range t.panes {
			m.expireAbsent(&t.panes[i], now)
		}
	}
}

// anyAbsent reports whether some pane remembers a limit copy that is absent from
// its status area. The countdown tick runs for these too, so they expire.
func (m Model) anyAbsent() bool {
	for _, t := range m.tabs {
		for _, p := range t.panes {
			for _, st := range p.seenScreen {
				if st.absent >= 1 {
					return true
				}
			}
		}
	}
	return false
}

// resumeFamily is limitscreen.ResumeFamily: the family the limit rules of agent a are read by.
func resumeFamily(a agents.Agent) string { return limitscreen.ResumeFamily(a) }

// resumeName is the family pane p is read as (resumeFamily). Without a found agent
// the pane name is used.
func (m Model) resumeName(p *pane) string {
	if a, ok := findAgentKind(m.agents, p.name, p.custom()); ok {
		return resumeFamily(a)
	}
	return p.name
}

// screenScan is the scan window of a PTY pane with its soft-wrapped rows joined
// (limitscreen.Scan), and the index in it where the status area starts. The
// emulator's wrap flags say which rows are one line, so a limit phrase that the
// pane's width cut in two is read whole.
func screenScan(p *pane) limitscreen.Screen {
	rows, wrapped := screenRows(p)
	return limitscreen.Scan(rows, wrapped)
}

// screenRows is the visible screen of PTY pane p as rows, top first, with the
// emulator's soft-wrap flag for each row (wrapped[y]).
func screenRows(p *pane) ([]string, []bool) {
	em := p.session.Emulator()
	rows := strings.Split(em.Text(), "\n")
	wrapped := make([]bool, len(rows))
	for y := range rows {
		wrapped[y] = em.RowWrapped(y)
	}
	return rows, wrapped
}

// screenWindow is the scan window of a PTY pane: the last non-empty lines of its
// screen (limitscreen.Window), so a message in a mostly empty pane is seen.
func screenWindow(p *pane) []string {
	return limitscreen.Window(strings.Split(p.session.Emulator().Text(), "\n"))
}

// screenFingerprint is the idle signature of a PTY pane (fingerprintLines of
// its scan window). Only the check uses it; nothing is shown from it.
func screenFingerprint(p *pane) string {
	return fingerprintLines(screenScan(p).Lines)
}

// fingerprintLines normalises screen lines for the idle check. Clock-like
// tokens (clockTokens) become one "~" and spinner glyphs are dropped, so a clock
// or a spinner that keeps moving keeps the same fingerprint. Other digits are
// kept. Lines that are empty after that are dropped.
func fingerprintLines(lines []string) string {
	var out []string
	for _, l := range lines {
		l = clockTokens.ReplaceAllString(l, "~")
		l = strings.Map(func(r rune) rune {
			if strings.ContainsRune(spinnerGlyphs, r) {
				return -1
			}
			return r
		}, l)
		if l = strings.TrimRight(l, " "); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// limitTail finds the last limit line in the status area of a PTY pane (see
// statusArea). It returns the hit on that line, and the lines from it to the end
// of the window. Only the lines decide whether a choice prompt blocks the fire: a
// numbered list above the limit line never does. When no single line matches (a
// pattern that spans lines), the whole window is returned, which blocks more, not
// less. The fire path and the cooldown settle (settleCooling) both use this check.
func (m *Model) limitTail(p *pane) (resume.Hit, []string, bool) {
	sc := screenScan(p)
	return limitscreen.TailFrom(m.resumeCfg, m.resumeName(p), sc.Lines, sc.Start, m.clock(), p.name)
}

// toggleAutoResume flips auto-resume for the focused agent pane. Turning it
// off cancels a pending resume; turning it on arms a limit that was only
// flagged.
func (m Model) toggleAutoResume() (tea.Model, tea.Cmd) {
	t := m.cur()
	i := t.index(t.focus)
	if i < 0 {
		return m, nil
	}
	p := &t.panes[i]
	if p.kind == kindPicker {
		m.notice = "auto-resume applies to agent panes"
		return m, nil
	}
	if !p.autoResume && m.apiKeyBlocked(p) {
		m.notice = "auto-resume is off for the API-key pane " + p.preset +
			": its billing is per use. Set api_key_panes = true in the [resume] section of config.toml to allow it"
		m.logResume(p, evSkipped, "API-key pane: auto-resume not turned on (api_key_panes is off)")
		return m, nil
	}
	if p.autoResume {
		p.autoResume = false
		// The "typed past" label is cleared by a toggle, as turning on clears it.
		p.typedPast = false
		// A relaunch queued for an ACP chat is a pending resume too.
		queued := p.relaunchText != ""
		p.relaunchText = ""
		if queued || (p.limit != nil && p.limit.scheduled) {
			p.limit = nil
			m.notice = "auto-resume cancelled"
			m.logResume(p, evSkipped, "toggled off: pending resume cancelled")
		} else {
			m.notice = "auto-resume off"
		}
		return m, nil
	}
	p.autoResume = true
	m.notice = "auto-resume on"
	// Turning auto-resume on again clears the copies the user typed past.
	p.cancelled, p.typedPast = nil, false
	// Billing text printed while auto-resume was off is read now: the new
	// scrollback lines (at most historyScanMax) and the screen. A pending usage
	// limit then gives up as a spend cap. The billing mark itself is not cleared.
	if p.kind == kindSession && p.session != nil && m.readBilling(p) && p.limit != nil && !p.limit.spend {
		m.giveUpSpend(p, "a spend or credit line is on screen: never resumed")
	}
	// The attempt count restarts only an hour after the last counted attempt or
	// fire (episodeGap). Turning on inside that hour keeps a gave-up episode gave up.
	if m.episodeCountExpired(p) {
		p.attempts = 0
		if p.limit != nil && !p.limit.spend {
			p.limit.gaveUp = false
		}
	}
	if p.limit == nil {
		return m, nil
	}
	if p.limit.spend {
		m.notice = "spend limit: auto-resume skipped"
		m.logResume(p, evSpendCap, "still a spend cap: never resumed")
		return m, nil
	}
	if p.limit.scheduled {
		return m, nil
	}
	if p.limit.gaveUp || p.attempts >= m.resumeCfg.MaxAttempts {
		p.limit.gaveUp = true
		m.notice = fmt.Sprintf("auto-resume gave up after %d attempts", p.attempts)
		m.logResume(p, evGaveUp, fmt.Sprintf("still gave up after %d attempts: toggled on within an hour of the last fire", p.attempts))
		return m, nil
	}
	if cmd, ok := m.armGate(p); !ok {
		return m, cmd
	}
	return m, m.arm(p)
}

// handleResume fires a pending episode. A running PTY agent gets the message
// and Enter. An exited PTY agent is relaunched with its resume flag. An idle
// chat gets the message as a new prompt. Anything else is skipped with a notice.
func (m Model) handleResume(msg resumeMsg) (tea.Model, tea.Cmd) {
	t, i := m.locate(msg.pane)
	if t == nil {
		return m, nil
	}
	p := &t.panes[i]
	if m.quitting {
		// Quit is under way: nothing new starts, and a queued relaunch message is dropped.
		if p.relaunchText != "" {
			m.logResume(p, evSkipped, "bearcub is quitting: queued relaunch message dropped")
		} else if p.limit != nil && p.limit.id == msg.episode {
			m.logResume(p, evSkipped, "bearcub is quitting: not resumed")
		}
		p.relaunchText = ""
		return m, nil
	}
	if p.limit == nil || p.limit.id != msg.episode || p.limit.gaveUp {
		return m, nil
	}
	if m.paused {
		// The session is paused: the fire is held, not dropped. Unpausing re-runs it.
		if !p.limit.held {
			p.limit.held = true
			p.limit.heldLines = m.statusLineSet(p)
			m.logResume(p, evHeld, "paused")
		}
		return m, nil
	}
	if p.running() {
		return m.resumePTY(t, i)
	}
	p.limit = nil
	text := m.resumeCfg.MessageFor(p.name)

	// Only a send or a relaunch is an attempt (countFire). A skipped fire counts
	// nothing and starts no cooldown.
	switch {
	case p.kind == kindSession && p.exited:
		return m.relaunchResume(t, i)
	case p.kind == kindChat && p.chat != nil && p.chat.ready && !p.exited && !p.chat.busy:
		p.countFire(m.clock())
		m.notice = fmt.Sprintf("auto-resume: sent %q to %s", text, p.name)
		m.logResume(p, evFired, fmt.Sprintf("sent %q (%s)", text, m.attemptText(p)))
		notifyPane(p, attnResumed, notify.SentDetail(text))
		return m, startTurn(p, text)
	case p.kind == kindChat && p.chat != nil && p.chat.busy:
		m.notice = "auto-resume skipped: a turn is running"
		m.logResume(p, evSkipped, "a turn is running: not sent")
	case p.kind == kindChat && p.exited && p.chat != nil && p.chat.claude == nil:
		return m.relaunchChat(t, i, text)
	default:
		m.notice = "auto-resume skipped: the pane no longer runs an agent"
		m.logResume(p, evSkipped, "the pane no longer runs an agent: not sent")
	}
	return m, nil
}

// relaunchChat starts the ACP chat of pane i again after its process ended, as
// a restart does (restartRow, launchRow). The session is loaded with session/load
// when the agent advertised it; otherwise the chat starts fresh and the notice
// says so. The message is sent once the new process is ready (handleChatStarted).
// Auto-resume state carries over, and the pane keeps its ID.
func (m Model) relaunchChat(t *tab, i int, text string) (Model, tea.Cmd) {
	ti := m.tabIndex(t)
	p := t.panes[i]
	r, why := m.restartRow(p)
	if why != "" {
		m.notice = "auto-resume: " + p.name + " not relaunched: " + why
		m.logResume(&t.panes[i], evSkipped, "relaunch failed: not relaunched: "+why)
		return m, nil
	}
	auto, attempts, last, lastAtt, cancelled, typed := p.autoResume, p.attempts, p.lastFire, p.lastAttempt, p.cancelled, p.typedPast
	billing := p.billing
	var stopCmd tea.Cmd
	if stop := p.release(); stop != nil {
		stopCmd = m.retire(stop)
	}
	startCmd := m.launchRow(ti, i, r)
	np := &m.tabs[ti].panes[i]
	np.autoResume, np.attempts, np.lastFire, np.lastAttempt, np.cancelled, np.typedPast = auto, attempts, last, lastAtt, cancelled, typed
	np.billing = billing
	np.countFire(m.clock())
	np.relaunchText = text
	if r.session != "" {
		m.notice = fmt.Sprintf("auto-resume: %s relaunched with session/load, sending %q when ready", p.name, text)
		m.logResume(np, evRelaunched, "relaunched with session/load")
	} else {
		m.notice = fmt.Sprintf("auto-resume: %s relaunched fresh (no session/load), sending %q when ready", p.name, text)
		m.logResume(np, evRelaunched, "relaunched fresh (no session/load)")
	}
	return m, tea.Batch(stopCmd, startCmd)
}

// tabIndex is the index of tab t in m.tabs, or -1.
func (m Model) tabIndex(t *tab) int {
	for k := range m.tabs {
		if m.tabs[k] == t {
			return k
		}
	}
	return -1
}

// resumePTY is the fire for a running PTY agent. The message is typed only when
// the screen fingerprint (screenFingerprint) has stayed unchanged for ptyIdleFor
// and a limit line is still in the scan window. So a clock or a spinner that
// keeps moving is idle, while new output is not. A limit line that is gone
// cancels the resume. An agent that is still printing is checked again after
// ptyIdleFor; each check that finds the screen changed counts as an attempt, so
// max_attempts bounds the wait. A choice prompt blocks the fire only when it is
// at or after the limit line (limitTail): text above the limit never does.
func (m Model) resumePTY(t *tab, i int) (Model, tea.Cmd) {
	if m.apiKeyBlocked(&t.panes[i]) {
		// A flag restored or set some other way still never sends to a pay-per-use pane.
		m.notice = "auto-resume skipped: API-key pane (api_key_panes is off)"
		m.logResume(&t.panes[i], evSkipped, "API-key pane: billing is per use and api_key_panes is off: not sent")
		return m, nil
	}
	p := &t.panes[i]
	l := p.limit
	now := m.clock()
	// A spend line that appeared after the episode was armed ends it as a spend
	// cap: the fire never types into a billing wall.
	if p.billing || m.readBilling(p) {
		m.giveUpSpend(p, "a spend or credit line is on screen at fire time: never resumed")
		return m, nil
	}
	_, tail, ok := m.limitTail(p)
	if !ok {
		p.limit = nil
		m.notice = "auto-resume cancelled: no limit message on " + p.name + " any more"
		m.logResume(p, evSkipped, "limit line gone: not sent")
		return m, nil
	}
	fp := screenFingerprint(p)
	switch {
	case l.quietAt.IsZero():
		// First look: start measuring how long the screen stays unchanged.
		l.quietSnap, l.quietAt = fp, now
	case fp != l.quietSnap:
		// Still printing: restart the measurement and count the attempt (nothing is sent).
		l.quietSnap, l.quietAt = fp, now
		p.countAttempt(now)
		if p.attempts >= m.resumeCfg.MaxAttempts {
			l.gaveUp, l.scheduled = true, false
			m.notice = fmt.Sprintf("auto-resume gave up after %d attempts (the agent kept printing)", p.attempts)
			m.logResume(p, evGaveUp, fmt.Sprintf("gave up after %d attempts (the agent kept printing)", p.attempts))
			notifyPane(p, attnGaveUp, notify.GaveUpDetail(p.attempts))
			return m, nil
		}
		m.logResume(p, evRescheduled, "agent still printing: waiting for the screen to go quiet ("+m.attemptText(p)+")")
	case now.Sub(l.quietAt) >= ptyIdleFor:
		if choiceShown(tail) {
			// Typing the message would answer the question on screen.
			p.limit = nil
			m.notice = "auto-resume not sent: " + p.name + " is showing a y/n or choice prompt"
			m.logResume(p, evSkipped, "y/n or choice prompt on screen: not sent")
			return m, nil
		}
		p.limit = nil
		p.countFire(now)
		text := m.resumeCfg.MessageFor(p.name)
		if autoresumeSendTap != nil {
			autoresumeSendTap(p.id, text)
		}
		p.session.Input([]byte(text + "\r"))
		m.notice = fmt.Sprintf("auto-resume: sent %q to %s", text, p.name)
		m.logResume(p, evFired, fmt.Sprintf("sent %q (%s)", text, m.attemptText(p)))
		notifyPane(p, attnResumed, notify.SentDetail(text))
		return m, nil
	}
	wait := ptyIdleFor - now.Sub(l.quietAt)
	l.at = now.Add(wait)
	l.known = false
	l.scheduled = true
	return m, m.after(wait, resumeMsg{pane: p.id, episode: l.id})
}

// relaunchResume starts the pane's agent again in the same pane with its
// resume flag from the registry. An agent with no known flag starts fresh.
func (m Model) relaunchResume(t *tab, i int) (tea.Model, tea.Cmd) {
	p := &t.panes[i]
	name := p.name
	ag, ok := findAgentKind(m.agents, name, p.custom())
	if !ok || !ag.Found {
		m.notice = "auto-resume: " + name + " not found"
		m.logResume(&t.panes[i], evSkipped, "relaunch failed: agent not found")
		return m, nil
	}
	// The agent's fixed args (custom agents) come first, then its resume flags.
	resumeArgs := ag.ResumeArgs
	args := append(slices.Clone(ag.Args), resumeArgs...)
	if len(resumeArgs) == 0 {
		m.notice = "auto-resume: " + name + " has no known resume flag, started fresh"
	} else {
		m.notice = "auto-resume: " + name + " " + strings.Join(resumeArgs, " ")
	}
	var preset presets.Preset
	hasPreset := false
	if p.preset != "" {
		// A preset pane relaunches with its preset again: the key is resolved anew.
		pr, ok := m.presetByName(p.preset)
		if !ok {
			m.notice = "auto-resume: preset " + p.preset + " is no longer in presets.toml"
			m.logResume(p, evSkipped, "relaunch failed: preset "+p.preset+" is no longer in presets.toml")
			return m, nil
		}
		if pa, ok := presetAgent(m.agents, pr); !ok || !presetIdentityMatches(pr, pa, p.custom()) {
			m.notice = "auto-resume: preset " + p.preset + " now runs a different agent"
			m.logResume(p, evSkipped, "relaunch failed: preset "+p.preset+" now runs a different agent")
			return m, nil
		}
		preset, hasPreset = pr, true
	}
	detail := "relaunched with " + strings.Join(resumeArgs, " ")
	if len(resumeArgs) == 0 {
		detail = "started fresh: " + name + " has no known resume flag"
	}
	m.logResume(p, evRelaunched, detail)
	stop := p.release()
	auto, attempts, last, lastAtt, cancelled, typed := p.autoResume, p.attempts, p.lastFire, p.lastAttempt, p.cancelled, p.typedPast
	billing := p.billing
	m.nextSess++
	cols, rows := m.innerOf(t, p.id)
	presetName := p.preset
	dir := p.dir
	launch := p.launch
	*p = pane{id: p.id, kind: kindSession, name: name, sess: m.nextSess, cols: cols, rows: rows, starting: true,
		autoResume: auto, attempts: attempts, lastFire: last, lastAttempt: lastAtt, cancelled: cancelled, typedPast: typed, billing: billing, preset: presetName, dir: dir, launch: launch}
	p.countFire(m.clock())
	var cmd tea.Cmd
	if hasPreset {
		cmd = m.presetLaunchCmd(p, ag.Path, preset, args, cols, rows)
	} else {
		cmd = startArgsCmd(m.startPTY, p.id, p.sess, name, ag.Path, dir, args, cols, rows)
	}
	notifyPane(p, attnResumed, detail)
	if stop != nil {
		return m, tea.Batch(runCmd(stop), cmd)
	}
	return m, cmd
}

// startTurn sends text as a new prompt on chat pane p and returns the commands
// that run it. The caller checks that no turn is running. A claude pane whose
// process has ended starts it again first.
func startTurn(p *pane, text string) tea.Cmd {
	return startTurnBlocks(p, text, nil, nil)
}

// startTurnBlocks is startTurn for a message with @file attachments: files are
// shown as chips in the transcript, and blocks (if set) are sent to an ACP
// agent instead of the text alone.
func startTurnBlocks(p *pane, text string, files []string, blocks []acp.ContentBlock) tea.Cmd {
	if turnBlocked(p) {
		return nil
	}
	c := p.chat
	c.t.AddUserFiles(text, files)
	c.busy = true
	c.retry = ""
	c.retryLogged = false
	c.done = false
	c.failed = false
	c.scroll = 0
	if c.claude != nil && c.client == nil {
		// The claude process ended: start it again, resuming its session.
		return tea.Batch(claudeRestartCmd(p.id, p.sess, *c.claude, c.sessionID, c.t.Mode, nil, text), chatTickCmd(p.id, p.sess))
	}
	if blocks != nil {
		return tea.Batch(chatPromptBlocksCmd(p.id, p.sess, c.client, blocks), chatTickCmd(p.id, p.sess))
	}
	return tea.Batch(chatPromptCmd(p.id, p.sess, c.client, text), chatTickCmd(p.id, p.sess))
}

// resumeLabel is the title text for a pane's limit state, or "".
func resumeLabel(p pane, pfx string) string {
	var s string
	switch l := p.limit; {
	case l == nil:
		if p.typedPast {
			return "typed past"
		}
		return ""
	case l.spend:
		s = "spend limit · auto-resume skipped"
	case l.gaveUp:
		s = "limit · auto-resume gave up"
	case l.cooling:
		s = "limit · seen again, not re-armed"
	case !l.scheduled:
		s = "limit hit · " + pfx + " R to auto-resume"
	default:
		s = "limit · resumes " + l.at.Format("15:04")
	}
	return s
}

// resumeSuffix is the part of a pane title that shows auto-resume: the limit
// label, then the ⟳ mark when auto-resume is on. While a resume waits, the mark
// is followed by the time left (countdownText), read from now.
func resumeSuffix(p pane, pfx string, now time.Time) string {
	var parts []string
	if p.billing {
		parts = append(parts, billingTag)
	}
	if s := resumeLabel(p, pfx); s != "" {
		parts = append(parts, s)
	}
	if p.autoResume {
		mark := "⟳"
		switch {
		case p.limit != nil && p.limit.held:
			mark += " paused"
		case p.waiting():
			mark += " " + countdownText(p.limit.at.Sub(now))
		}
		parts = append(parts, mark)
	}
	if len(parts) == 0 {
		return ""
	}
	return " · " + strings.Join(parts, " · ")
}

// resumeSuffixFit is resumeSuffix in at most width cells, the leading " · "
// included. It degrades in steps and keeps the resume time for as long as any
// room for it exists: the full suffix; the label with the time and a bare mark
// ("limit 14:34 ⟳"); the mark with the time ("⟳ 14:34"); the time alone; the
// mark alone. Without a resume due the label is shortened ("spend cap ⟳"). The
// countdown and "paused" appear in the full form only. "" when nothing fits.
func resumeSuffixFit(p pane, pfx string, now time.Time, width int) string {
	for _, c := range suffixSteps(p, pfx, now) {
		if ansi.StringWidth(c) <= width {
			return c
		}
	}
	return ""
}

// billingTag is the title tag of a pane whose billing mark is set: billing text
// was seen in the pane, so a usage limit there is not resumed.
const billingTag = "billing seen"

// suffixSteps are the forms of the title suffix, from the fullest to the bare
// mark (resumeSuffixFit). A form that repeats the one before it is skipped. With
// the billing mark set, the tag leads every form, so it is the last part to go.
func suffixSteps(p pane, pfx string, now time.Time) []string {
	var steps []string
	add := func(s string) {
		if s == "" {
			return
		}
		if p.billing {
			s = " · " + billingTag + s
		}
		if len(steps) == 0 || steps[len(steps)-1] != s {
			steps = append(steps, s)
		}
	}
	// The full form already leads with the tag (resumeSuffix).
	if full := resumeSuffix(p, pfx, now); full != "" {
		steps = append(steps, full)
	}
	mark := ""
	if p.autoResume {
		mark = "⟳"
	}
	when := ""
	if p.waiting() {
		when = p.limit.at.Format("15:04")
	}
	short := ""
	switch l := p.limit; {
	case l != nil && l.spend:
		short = "spend cap"
	case l != nil && l.gaveUp:
		short = "gave up"
	case l != nil:
		short = "limit"
	case p.typedPast:
		short = "typed past"
	}
	if when != "" {
		add(" · " + strings.TrimSpace("limit "+when+" "+mark))
		if mark != "" {
			add(" · " + mark + " " + when)
		}
		add(" · " + when)
	} else if short != "" {
		add(" · " + strings.TrimSpace(short+" "+mark))
	}
	if mark != "" {
		add(" · " + mark)
	}
	if when == "" && short != "" {
		add(" · " + short)
	}
	if p.billing {
		// The bare tag is the last form: it is always the fallback.
		if last := " · " + billingTag; steps[len(steps)-1] != last {
			steps = append(steps, last)
		}
	}
	return steps
}

// titleFit is a pane title in at most width cells: base, then the status word
// (" · running" or ""), then the resume suffix. The status word drops first. The
// suffix comes next and keeps priority: when the whole suffix does not fit beside
// base, it shrinks (resumeSuffixFit) rather than going.
func titleFit(base, status string, p pane, pfx string, now time.Time, width int) string {
	suffix := resumeSuffix(p, pfx, now)
	room := width - ansi.StringWidth(base)
	switch {
	case ansi.StringWidth(status)+ansi.StringWidth(suffix) <= room:
		return base + status + suffix
	case ansi.StringWidth(suffix) <= room:
		return base + suffix
	}
	return base + resumeSuffixFit(p, pfx, now, room)
}

// waiting reports whether the pane has a resume scheduled that is still to
// come: the countdown and the shared tick are for these panes only. A held
// episode (fire due while paused) is not waiting: it shows "paused" instead.
func (p pane) waiting() bool {
	return p.limit != nil && p.limit.scheduled && !p.limit.gaveUp && !p.limit.spend && !p.limit.held
}

// countdownTick is how often the countdown shows: one shared tick, only while
// some pane waits.
const countdownTick = time.Second

// countdownMsg is the shared countdown tick. It is not tied to a pane or an
// episode: it only refreshes the times shown.
type countdownMsg struct{}

// armCountdown starts the shared countdown tick when some pane waits, or remembers
// a limit copy that is absent from its status area (expireAbsent), and no tick is
// pending. It returns nil otherwise, so an idle bearcub keeps no timer. The tick
// stops itself on the first delivery after the last of these ends.
func (m *Model) armCountdown() tea.Cmd {
	if m.countTicking || !(m.anyWaiting() || m.anyAbsent() || m.anyCooling()) {
		return nil
	}
	m.countTicking = true
	return m.after(countdownTick, countdownMsg{})
}

// anyCooling reports whether a pane of any tab has a cooling episode, which the
// tick settles once its cooldown is over.
func (m Model) anyCooling() bool {
	for _, t := range m.tabs {
		for _, p := range t.panes {
			if p.limit != nil && p.limit.cooling {
				return true
			}
		}
	}
	return false
}

// endCooling is the countdown tick's pass over the cooling episodes. A cooling
// episode whose pane is out of its cooldown is settled (settleCooling).
func (m *Model) endCooling() tea.Cmd {
	var cmds []tea.Cmd
	for _, t := range m.tabs {
		for i := range t.panes {
			p := &t.panes[i]
			if p.limit == nil || !p.limit.cooling || m.inCooldown(p) {
				continue
			}
			cmds = append(cmds, m.settleCooling(p))
		}
	}
	return tea.Batch(cmds...)
}

// settleCooling ends a cooling episode once its cooldown is over. A PTY pane is
// settled by the same check as the fire (limitTail): if a limit line the fire would
// answer is on the screen, the episode carries that line and may arm; otherwise it
// ends. A chat's error is its own event and is not looked for on the screen. It
// arms only with auto-resume on, and only while attempts remain (an episode past
// max_attempts gives up). With auto-resume off the episode stays flagged, and
// ctrl-a R arms it.
func (m *Model) settleCooling(p *pane) tea.Cmd {
	l := p.limit
	l.cooling = false
	if p.kind == kindSession {
		// The fire's own check: a limit line the fire would answer is on the screen.
		ok := false
		if p.session != nil {
			_, _, ok = m.limitTail(p)
		}
		if !ok {
			p.limit = nil
			m.logResume(p, evSkipped, "cooldown over: the limit line is gone: not sent")
			return nil
		}
	}
	if !p.autoResume {
		return nil
	}
	if p.attempts >= m.resumeCfg.MaxAttempts {
		l.gaveUp = true
		m.notice = fmt.Sprintf("auto-resume gave up after %d attempts", p.attempts)
		m.logResume(p, evGaveUp, fmt.Sprintf("gave up after %d attempts", p.attempts))
		notifyPane(p, attnGaveUp, notify.GaveUpDetail(p.attempts))
		return nil
	}
	if cmd, ok := m.armGate(p); !ok {
		return cmd
	}
	return m.armAfterCooldown(p)
}

// anyWaiting reports whether a pane of any tab has a resume scheduled.
func (m Model) anyWaiting() bool {
	for _, t := range m.tabs {
		for _, p := range t.panes {
			if p.waiting() {
				return true
			}
		}
	}
	return false
}

// countdownText is the time left of a waiting resume, for titles and the
// sidebar: "1h05m" from an hour, "4m12s" from a minute, "42s" under a minute.
// Whole seconds, rounded down; a negative wait reads as "0s".
func countdownText(d time.Duration) string {
	s := max(0, int(d/time.Second))
	switch {
	case s >= 3600:
		return fmt.Sprintf("%dh%02dm", s/3600, (s%3600)/60)
	case s >= 60:
		return fmt.Sprintf("%dm%02ds", s/60, s%60)
	}
	return fmt.Sprintf("%ds", s)
}

// loadResumeConfig reads the [resume] section of the user's config. Tests
// replace it so they never read the real file.
var loadResumeConfig = resume.LoadDefault
