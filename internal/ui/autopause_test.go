//go:build unix

package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/resume"
)

// limitText is a claude limit line that resets at 3pm: from t0 (12:00) the
// episode is due at 15:01 (reset plus the default one-minute jitter).
const limitText = "Claude usage limit reached. Your limit will reset at 3pm\r\n"

// dueAt is the fire time of an episode armed by limitText from t0.
const dueAt = 3*time.Hour + time.Minute

// pausePanes is a model with three claude panes, auto-resume on, each with
// its PTY running cat. Pane 0 is the first one. The splits are stacked (-), so
// each pane keeps the full width and a limit line is not wrapped.
func pausePanes(t *testing.T) (Model, *time.Time, *scheduled) {
	t.Helper()
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	for i := 0; i < 2; i++ {
		m = prefixed(t, m, '-')
		m = launch(t, m)
	}
	if n := len(m.cur().panes); n != 3 {
		t.Fatalf("panes = %d, want 3", n)
	}
	return m, now, s
}

// feedPane sends child output to pane i, as screen does for pane 0.
func feedPane(t *testing.T, m Model, i int, data string) Model {
	t.Helper()
	p := &m.cur().panes[i]
	next, _ := m.Update(outputMsg{pane: p.id, sess: p.sess, data: []byte(data)})
	return next.(Model)
}

// lastMsgFor is the newest resume message scheduled for pane id.
func lastMsgFor(t *testing.T, s *scheduled, id int) resumeMsg {
	t.Helper()
	for k := len(s.msgs) - 1; k >= 0; k-- {
		if s.msgs[k].pane == id {
			return s.msgs[k]
		}
	}
	t.Fatalf("no resume message scheduled for pane %d", id)
	return resumeMsg{}
}

// deliver hands a resume message to the model, as the scheduler would.
func deliver(m Model, msg resumeMsg) Model {
	next, _ := m.Update(msg)
	return next.(Model)
}

// fireTimes is the time of every history event of the given kind, oldest first.
func fireTimes(m Model, kind string) []time.Time {
	var out []time.Time
	for _, e := range m.resumeLog {
		if e.kind == kind {
			out = append(out, e.at)
		}
	}
	return out
}

// lastDetail is the detail of the newest history event of the given kind.
func lastDetail(t *testing.T, m Model, kind string) string {
	t.Helper()
	for k := len(m.resumeLog) - 1; k >= 0; k-- {
		if m.resumeLog[k].kind == kind {
			return m.resumeLog[k].detail
		}
	}
	t.Fatalf("no %q event in the history: %v", kind, kindsOf(m))
	return ""
}

// A due fire while paused is held: nothing is typed, no attempt is counted,
// and the history says so. Unpausing re-runs it and the fire goes through.
func TestPauseHoldsDueFireThenUnpauseFiresIt(t *testing.T) {
	m, now, s := pausePanes(t)
	for i := range m.cur().panes {
		m = feedPane(t, m, i, strings.Repeat("\r\n", 8)+limitText)
	}
	id := m.cur().panes[0].id
	sess := m.cur().panes[0].session

	m, _ = m.toggleAutoResumePause()
	if !m.paused {
		t.Fatal("pause did not set the flag")
	}
	*now = t0.Add(dueAt)
	m = deliver(m, lastMsgFor(t, s, id))
	p := m.cur().panes[0]
	if p.limit == nil || !p.limit.held || p.limit.gaveUp {
		t.Fatalf("due fire while paused: limit %+v, want held", p.limit)
	}
	if p.attempts != 0 {
		t.Fatalf("a held fire counted an attempt: %d", p.attempts)
	}
	if got := kindsOf(m); got[len(got)-1] != evHeld {
		t.Fatalf("history %v, want the held event last", got)
	}
	if detail := lastDetail(t, m, evHeld); detail != "paused" {
		t.Fatalf("held detail = %q, want paused", detail)
	}
	// Nothing was typed: no fired event. (Reading the PTY for "continue" here
	// would wait out a timeout and leave a reader that eats the next output.)
	if len(fireTimes(m, evFired)) != 0 {
		t.Fatal("a held fire was sent")
	}

	// Unpausing re-runs the held episode: the first look starts the idle check.
	m, cmd := m.toggleAutoResumePause()
	runNow(cmd)
	if m.paused {
		t.Fatal("unpause did not clear the flag")
	}
	p = m.cur().panes[0]
	if p.limit == nil || p.limit.held || !p.limit.scheduled {
		t.Fatalf("after unpause: limit %+v, want a scheduled re-run", p.limit)
	}
	// The first look starts the idle measurement; five quiet seconds later it fires.
	m = deliver(m, lastMsgFor(t, s, id))
	if m.cur().panes[0].limit == nil {
		t.Fatal("the re-run fired at its first look, before the screen was seen quiet")
	}
	*now = now.Add(ptyIdleFor)
	m = deliver(m, lastMsgFor(t, s, id))
	if m.cur().panes[0].limit != nil {
		t.Fatal("the re-run did not fire after the idle check")
	}
	if !waitForOutput(sess, "continue") {
		t.Fatal("the re-run did not type the message")
	}
}

// Unpausing with three held panes re-runs them two seconds apart, never all at
// once, and each fire goes through its own idle check.
func TestUnpauseRerunsPanesTwoSecondsApart(t *testing.T) {
	m, now, s := pausePanes(t)
	var ids []int
	for i := range m.cur().panes {
		m = feedPane(t, m, i, strings.Repeat("\r\n", 8)+limitText)
		ids = append(ids, m.cur().panes[i].id)
	}

	m, _ = m.toggleAutoResumePause()
	*now = t0.Add(dueAt)
	for _, id := range ids {
		m = deliver(m, lastMsgFor(t, s, id))
	}
	for i := range m.cur().panes {
		if l := m.cur().panes[i].limit; l == nil || !l.held {
			t.Fatalf("pane %d: limit %+v, want held", i, l)
		}
	}
	if got := fireTimes(m, evFired); len(got) != 0 {
		t.Fatalf("%d fires while paused", len(got))
	}

	dursBefore := len(s.durs)
	t1 := *now
	m, _ = m.toggleAutoResumePause()
	if !strings.Contains(m.notice, "3 re-checked") {
		t.Fatalf("notice = %q", m.notice)
	}
	if got := s.durs[dursBefore:]; len(got) != 3 || got[0] != 0 || got[1] != 2*time.Second || got[2] != 4*time.Second {
		t.Fatalf("re-run delays = %v, want 0s, 2s, 4s", got)
	}

	// Each pane's first look, at its own slot.
	for k, id := range ids {
		*now = t1.Add(time.Duration(k) * resumeStagger)
		m = deliver(m, lastMsgFor(t, s, id))
	}
	// Each pane fires five seconds after its own first look.
	for k, id := range ids {
		*now = t1.Add(time.Duration(k)*resumeStagger + ptyIdleFor)
		m = deliver(m, lastMsgFor(t, s, id))
		if m.cur().panes[k].limit != nil {
			t.Fatalf("pane %d did not fire at its slot", k)
		}
	}
	fires := fireTimes(m, evFired)
	if len(fires) != 3 {
		t.Fatalf("fires = %d, want 3", len(fires))
	}
	for k := 1; k < len(fires); k++ {
		if gap := fires[k].Sub(fires[k-1]); gap != resumeStagger {
			t.Fatalf("gap between fires %d and %d = %v, want %v", k-1, k, gap, resumeStagger)
		}
	}
	for i := range m.cur().panes {
		if !waitForOutput(m.cur().panes[i].session, "continue") {
			t.Fatalf("pane %d did not get the message", i)
		}
	}
}

// A pane whose limit line vanished while paused is cancelled on unpause, not fired.
func TestLimitGoneWhilePausedIsCancelledNotFired(t *testing.T) {
	m, now, s := pausePanes(t)
	m = feedPane(t, m, 0, strings.Repeat("\r\n", 8)+limitText)
	id := m.cur().panes[0].id

	m, _ = m.toggleAutoResumePause()
	*now = t0.Add(dueAt)
	m = deliver(m, lastMsgFor(t, s, id))
	if l := m.cur().panes[0].limit; l == nil || !l.held {
		t.Fatalf("limit %+v, want held", l)
	}
	// The agent cleared its screen and moved on while paused.
	m = feedPane(t, m, 0, "\x1b[2J\x1b[Hall clear\r\n")

	m, cmd := m.toggleAutoResumePause()
	runNow(cmd)
	m = deliver(m, lastMsgFor(t, s, id))
	p := m.cur().panes[0]
	if p.limit != nil || p.attempts != 0 {
		t.Fatalf("vanished limit: limit %+v attempts %d, want cancelled with no attempt", p.limit, p.attempts)
	}
	if len(fireTimes(m, evFired)) != 0 {
		t.Fatal("a resume fired although the limit line was gone")
	}
	if detail := lastDetail(t, m, evSkipped); detail != "limit line gone: not sent" {
		t.Fatalf("skipped detail = %q", detail)
	}
}

// The per-pane R toggle still works under the pause: turning it off cancels
// the held episode, and only the other held panes are re-run on unpause.
func TestPerPaneToggleUnderPause(t *testing.T) {
	m, now, s := pausePanes(t)
	var ids []int
	for i := range m.cur().panes {
		m = feedPane(t, m, i, strings.Repeat("\r\n", 8)+limitText)
		ids = append(ids, m.cur().panes[i].id)
	}
	m, _ = m.toggleAutoResumePause()
	*now = t0.Add(dueAt)
	for _, id := range ids {
		m = deliver(m, lastMsgFor(t, s, id))
	}

	m.cur().focus = ids[0]
	next, _ := m.toggleAutoResume()
	m = next.(Model)
	if m.cur().panes[0].limit != nil || m.cur().panes[0].autoResume {
		t.Fatal("R off did not cancel the held episode of pane 0")
	}
	if !m.paused {
		t.Fatal("the per-pane toggle changed the session pause")
	}

	m, _ = m.toggleAutoResumePause()
	if !strings.Contains(m.notice, "2 re-checked") {
		t.Fatalf("notice = %q, want two panes re-checked", m.notice)
	}
}

// While paused, the status line, the pane title and the sidebar say so. The
// countdown runs until the fire is due, then the held fire reads "paused".
func TestPausedStatusTitleAndSidebarText(t *testing.T) {
	m, now, s := pausePanes(t)
	m = feedPane(t, m, 0, strings.Repeat("\r\n", 8)+limitText)
	id := m.cur().panes[0].id

	m, _ = m.toggleAutoResumePause()
	if row := ansi.Strip(statusLine(m, 200)); !strings.Contains(row, "auto-resume paused") {
		t.Fatalf("status line %q has no paused note", row)
	}
	if !strings.Contains(ansi.Strip(m.View()), "auto-resume paused") {
		t.Fatal("the paused note is not on the drawn screen")
	}
	p := m.cur().panes[0]
	if title := paneTitle(p, defaultPrefixName, m.clock(), 200); !strings.HasSuffix(title, "⟳ 3h01m") {
		t.Fatalf("title while paused before due = %q, want the countdown", title)
	}
	if got := sideState(p, m.clock()); got != "resumes 3h01m" {
		t.Fatalf("sidebar while paused before due = %q", got)
	}

	*now = t0.Add(dueAt)
	m = deliver(m, lastMsgFor(t, s, id))
	p = m.cur().panes[0]
	if title := paneTitle(p, defaultPrefixName, m.clock(), 200); !strings.HasSuffix(title, "⟳ paused") {
		t.Fatalf("title of a held fire = %q, want ⟳ paused", title)
	}
	if got := sideState(p, m.clock()); got != "⟳ paused" {
		t.Fatalf("sidebar of a held fire = %q, want ⟳ paused", got)
	}
	if p.waiting() {
		t.Fatal("a held fire is still counted as waiting (countdown would tick)")
	}

	m, _ = m.toggleAutoResumePause()
	if row := ansi.Strip(statusLine(m, 200)); strings.Contains(row, "auto-resume paused") {
		t.Fatalf("status line after resume still says paused: %q", row)
	}
	if title := paneTitle(m.cur().panes[0], defaultPrefixName, m.clock(), 200); strings.Contains(title, "paused") {
		t.Fatalf("title after resume: %q", title)
	}
}

// The paused note shows whenever the session is paused, even with no pane that
// has auto-resume on: a pause must never be invisible.
func TestPausedNoteShowsWithoutAutoResumePanes(t *testing.T) {
	m := detectModel(claudeAgents)
	m.paused = true
	const want = "auto-resume paused: no resume fires until you resume all"
	if got := pausedNote(m); got != want {
		t.Fatalf("paused note with no auto-resume pane = %q", got)
	}
	if row := ansi.Strip(statusLine(m, 200)); !strings.Contains(row, "auto-resume paused") {
		t.Fatalf("status line = %q, want the paused note", row)
	}
	if !strings.Contains(ansi.Strip(m.View()), "auto-resume paused") {
		t.Fatal("the paused note is not on the drawn screen")
	}
	m.paused = false
	if got := pausedNote(m); got != "" {
		t.Fatalf("paused note after resume = %q", got)
	}
}

// The palette has one entry whose name flips with the state, and running it
// pauses and resumes.
func TestPalettePauseEntryFlips(t *testing.T) {
	m := detectModel(claudeAgents)
	m = typePalette(t, m, "auto-resume: pause all")
	m = press2(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.paused {
		t.Fatal("running the pause entry did not pause")
	}
	names := map[string]bool{}
	for _, c := range allCommands(m) {
		names[c.name] = true
	}
	if !names[resumeAllTitle] || names[pauseAllTitle] {
		t.Fatalf("while paused the entry should read %q only", resumeAllTitle)
	}

	m = typePalette(t, m, "auto-resume: resume all")
	m = press2(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.paused {
		t.Fatal("running the resume entry did not unpause")
	}
	for _, c := range allCommands(m) {
		if c.name == resumeAllTitle {
			t.Fatal("the resume title is still listed while not paused")
		}
	}
}

// Pause and resume are history events, with the count of panes that have auto-resume on.
func TestPauseAndResumeAreHistoryEvents(t *testing.T) {
	m, _, _ := pausePanes(t)
	m, _ = m.toggleAutoResumePause()
	if got := lastDetail(t, m, evPausedAll); got != "3 panes" {
		t.Fatalf("paused all detail = %q, want 3 panes", got)
	}
	m, _ = m.toggleAutoResumePause()
	if got := lastDetail(t, m, evResumedAll); got != "3 panes" {
		t.Fatalf("resumed all detail = %q, want 3 panes", got)
	}
	kinds := kindsOf(m)
	if kinds[len(kinds)-2] != evPausedAll || kinds[len(kinds)-1] != evResumedAll {
		t.Fatalf("history %v does not end with paused all, resumed all", kinds)
	}
}

// A queued relaunch message of an ACP chat is held by a pause that starts
// while the chat launches, and sent once the pause is lifted.
func TestPauseHoldsQueuedRelaunchMessage(t *testing.T) {
	d, fakes, _ := relaunchRig(t, true, false)
	killAndFire(t, d, fakes)
	d.m, _ = d.m.toggleAutoResumePause()
	d.until("the relaunched chat to be ready", func(m Model) bool {
		p := m.cur().panes[0]
		return p.kind == kindChat && p.chat != nil && p.chat.ready && !p.exited
	})
	p := d.m.cur().panes[0]
	if p.relaunchText != "continue" {
		t.Fatalf("relaunch message %q while paused, want it held", p.relaunchText)
	}
	if len(fireTimes(d.m, evFired)) != 0 {
		t.Fatal("the held message was sent while paused")
	}

	// The re-run is a zero-delay timer; the test delivers it itself.
	d.m, _ = d.m.toggleAutoResumePause()
	next, sendCmd := d.m.Update(heldSendMsg{pane: p.id, sess: p.sess})
	d.m = next.(Model)
	d.run(sendCmd)
	if got := promptText(t, (*fakes)[1]); got != "continue" {
		t.Fatalf("relaunched agent got prompt %q, want continue", got)
	}
	if d.m.cur().panes[0].relaunchText != "" {
		t.Fatal("the held message was not cleared once sent")
	}
}

// A pane that exited with a queued relaunch message is not resumed when the
// pause is lifted: the message is dropped and logged once, and the pane is not
// relaunched.
func TestUnpauseDropsQueuedMessageOfEndedPane(t *testing.T) {
	m, _, _ := pausePanes(t)
	m, _ = m.toggleAutoResumePause()
	p := &m.cur().panes[0]
	p.exited = true
	p.relaunchText = "continue"
	m, _ = m.toggleAutoResumePause()
	p = &m.cur().panes[0]
	if p.relaunchText != "" {
		t.Fatalf("queued message kept on an ended pane: %q", p.relaunchText)
	}
	if n := countEvents(m.resumeLog, "not resumed: chat ended"); n != 1 {
		t.Fatalf("history has %d \"not resumed: chat ended\" events, want 1", n)
	}
	m, _ = m.toggleAutoResumePause()
	m, _ = m.toggleAutoResumePause()
	if n := countEvents(m.resumeLog, "not resumed: chat ended"); n != 1 {
		t.Fatalf("a second pause and unpause logged it again: %d events", n)
	}
}

// A held episode whose limit line gives a later reset takes that reset: the
// fire moves to it and stays held, and unpausing does not fire before it. A
// new limit line with an earlier or past reset changes nothing.
func TestHeldEpisodeTakesLaterResetTime(t *testing.T) {
	m, now, s := pausePanes(t)
	m = feedPane(t, m, 0, strings.Repeat("\r\n", 8)+limitText) // resets 3pm, due 15:01
	id := m.cur().panes[0].id
	m, _ = m.toggleAutoResumePause()
	*now = t0.Add(dueAt)
	m = deliver(m, lastMsgFor(t, s, id))
	if p := m.cur().panes[0]; p.limit == nil || !p.limit.held {
		t.Fatalf("episode not held before the new line: %+v", p.limit)
	}

	m = feedPane(t, m, 0, "usage limit reached, resets 5pm\r\n") // later reset: 17:00 + 1m jitter
	p := m.cur().panes[0]
	wantAt := time.Date(2026, 11, 29, 17, 1, 0, 0, time.UTC)
	if p.limit == nil || !p.limit.held || !p.limit.at.Equal(wantAt) {
		t.Fatalf("after the later reset: limit=%+v, want held at %v", p.limit, wantAt)
	}
	if p.waiting() {
		t.Fatal("a held episode with a new reset is counted as waiting")
	}

	// An earlier reset (4pm, still ahead of the clock but before 5pm) does not move it.
	m = feedPane(t, m, 0, "usage limit reached, resets 4pm\r\n")
	if p := m.cur().panes[0]; !p.limit.at.Equal(wantAt) {
		t.Fatalf("an earlier reset moved the fire to %v", p.limit.at)
	}

	// Unpausing waits for the new reset: the rerun is not scheduled before it.
	m, _ = m.toggleAutoResumePause()
	if got, want := lastDelay(t, s), wantAt.Sub(t0.Add(dueAt)); got < want {
		t.Fatalf("fire scheduled after %v, before the new reset (%v away)", got, want)
	}
}

// Pausing says it once: the status line carries the message and no notice repeats
// it, so the drawn screen shows the paused text one time.
func TestPauseSaysItOnce(t *testing.T) {
	m := detectModel(claudeAgents)
	m, _ = m.toggleAutoResumePause()
	if m.notice != "" {
		t.Fatalf("pause left a notice %q beside the status line", m.notice)
	}
	const want = "auto-resume paused: no resume fires until you resume all"
	if n := strings.Count(ansi.Strip(m.View()), want); n != 1 {
		t.Fatalf("the paused text is drawn %d times, want 1", n)
	}
}
