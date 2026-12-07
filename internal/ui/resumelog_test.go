//go:build unix

package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/pty"
	"github.com/1xxalexx1/bearcub/internal/resume"
)

// kindsOf is the kind of every history event, oldest first.
func kindsOf(m Model) []string {
	out := make([]string, len(m.resumeLog))
	for i, e := range m.resumeLog {
		out[i] = e.kind
	}
	return out
}

// sameKinds reports whether the history kinds of m are exactly want.
func sameKinds(m Model, want []string) bool {
	got := kindsOf(m)
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// pathCase is one decision path of a PTY claude pane. want is the whole
// history, oldest first: every path must record exactly these events.
type pathCase struct {
	name  string
	list  []agents.Agent // default claudeAgents
	cfg   func(*resume.Config)
	setup func(m *Model)
	steps func(t *testing.T, m Model, s *scheduled, now *time.Time) Model
	want  []string
	// detail, when set, is a substring of the last event's detail.
	detail string
}

// tick delivers the most recent scheduled resume tick to m.
func tick(m Model, s *scheduled) Model {
	next, _ := m.Update(s.msgs[len(s.msgs)-1])
	return next.(Model)
}

// relaunchPTY delivers the last scheduled tick, runs the start it asks for,
// and hands the started agent back to the model.
func relaunchPTY(t *testing.T, m Model, s *scheduled) Model {
	t.Helper()
	next, cmd := m.Update(s.msgs[len(s.msgs)-1])
	m = next.(Model)
	var started *startedMsg
	for _, msg := range collect(cmd) {
		if sm, ok := msg.(startedMsg); ok {
			started = &sm
		}
	}
	if started == nil {
		t.Fatal("relaunch did not start an agent")
	}
	t.Cleanup(func() { started.session.Stop(time.Second) })
	next, _ = m.Update(*started)
	return next.(Model)
}

// fakePTY is a startPTY that runs /bin/cat, so the relaunch is real and reads back.
func fakePTY(path, dir string, args []string, env []string, cols, rows int) (*pty.Session, error) {
	return pty.Start("/bin/cat", cols, rows)
}

// endAgentPane ends the focused PTY agent with exit code 1.
func endAgentPane(m Model) Model {
	p := m.cur().panes[0]
	next, _ := m.Update(exitMsg{pane: p.id, sess: p.sess, code: 1})
	return next.(Model)
}

// TestEachPTYDecisionRecordsItsEvents runs each decision path of a PTY pane and
// checks the whole history: one detected event for the limit line, then exactly
// the decision the path makes, and nothing else.
func TestEachPTYDecisionRecordsItsEvents(t *testing.T) {
	cases := []pathCase{
		{
			name: "reset time parsed, fires after the idle check",
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				m = screen(t, m, "You've hit your limit · resets 3pm\r\n")
				*now = time.Date(2026, 11, 29, 15, 1, 0, 0, time.UTC)
				m = tick(m, s)
				*now = now.Add(ptyIdleFor)
				return tick(m, s)
			},
			want:   []string{"detected", "scheduled", "fired"},
			detail: `sent "continue" (attempt 1/5)`,
		},
		{
			name: "no reset time: fallback wait",
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				return screen(t, m, "usage limit reached\r\n")
			},
			want:   []string{"detected", "scheduled"},
			detail: "fallback wait",
		},
		{
			name: "auto-resume off: detected, then not armed",
			cfg:  func(c *resume.Config) { c.Enabled = false },
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				return screen(t, m, "usage limit reached\r\n")
			},
			want:   []string{"detected", "skipped"},
			detail: "auto-resume is off",
		},
		{
			name: "spend cap is never scheduled",
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				return screen(t, m, "You've hit your monthly spend limit\r\n")
			},
			want:   []string{"detected", "spend cap"},
			detail: "never resumed",
		},
		{
			name: "spend cap toggled off and on again",
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				m = screen(t, m, "You've hit your monthly spend limit\r\n")
				m = prefixed(t, m, 'R')
				return prefixed(t, m, 'R')
			},
			want:   []string{"detected", "spend cap", "spend cap"},
			detail: "still a spend cap",
		},
		{
			name: "max attempts already used: gave up at the limit line",
			setup: func(m *Model) {
				// Five counted attempts, the last one just now: the count is live.
				p := &m.cur().panes[0]
				p.attempts, p.lastAttempt = 5, m.clock()
			},
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				return screen(t, m, "usage limit reached\r\n")
			},
			want:   []string{"detected", "gave up"},
			detail: "gave up after 5 attempts",
		},
		{
			name: "agent keeps printing: rescheduled, then gave up",
			cfg:  func(c *resume.Config) { c.MaxAttempts = 2 },
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				m = screen(t, m, "usage limit reached\r\n")
				m = tick(m, s) // first look
				m = raw(t, m, "tick one\r\n")
				*now = now.Add(ptyIdleFor)
				m = tick(m, s) // busy: rescheduled, attempt 1
				m = raw(t, m, "tick two\r\n")
				*now = now.Add(ptyIdleFor)
				return tick(m, s) // busy again: attempt 2 is the last
			},
			want:   []string{"detected", "scheduled", "rescheduled", "gave up"},
			detail: "the agent kept printing",
		},
		{
			name: "agent prints once: rescheduled, the wait goes on",
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				m = screen(t, m, "usage limit reached\r\n")
				m = tick(m, s)
				m = raw(t, m, "still working\r\n")
				*now = now.Add(ptyIdleFor)
				return tick(m, s)
			},
			want:   []string{"detected", "scheduled", "rescheduled"},
			detail: "waiting for the screen to go quiet",
		},
		{
			name: "limit line cleared before the fire",
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				m = screen(t, m, "usage limit reached\r\n")
				m = tick(m, s)
				m = raw(t, m, "\x1b[2J\x1b[Hcleared by the user\r\n")
				*now = now.Add(ptyIdleFor)
				return tick(m, s)
			},
			want:   []string{"detected", "scheduled", "skipped"},
			detail: "limit line gone",
		},
		{
			name: "y/n prompt on screen at the fire",
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				m = screen(t, m, "usage limit reached\r\nProceed? [y/n]\r\n")
				m = tick(m, s)
				*now = now.Add(ptyIdleFor)
				return tick(m, s)
			},
			want:   []string{"detected", "scheduled", "skipped"},
			detail: "choice prompt on screen",
		},
		{
			name: "typed in the pane while a resume waits",
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				m = screen(t, m, "usage limit reached\r\n")
				next, _ := m.Update(keyRune('x'))
				return next.(Model)
			},
			want:   []string{"detected", "scheduled", "skipped"},
			detail: "you typed in this pane",
		},
		{
			name: "toggled off while a resume waits",
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				m = screen(t, m, "usage limit reached\r\n")
				return prefixed(t, m, 'R')
			},
			want:   []string{"detected", "scheduled", "skipped"},
			detail: "toggled off",
		},
		{
			name: "quit while a resume waits",
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				m = screen(t, m, "usage limit reached\r\n")
				m.quitting = true
				return tick(m, s)
			},
			want:   []string{"detected", "scheduled", "skipped"},
			detail: "bearcub is quitting",
		},
		{
			name: "exited agent relaunched with its resume flag",
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				m.startPTY = fakePTY
				m = screen(t, m, "usage limit reached\r\n")
				m = endAgentPane(m)
				return relaunchPTY(t, m, s)
			},
			want:   []string{"detected", "scheduled", "relaunched"},
			detail: "relaunched with --continue",
		},
		{
			name: "exited agent that is no longer detected",
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				m = screen(t, m, "usage limit reached\r\n")
				m = endAgentPane(m)
				m.agents = nil
				return tick(m, s)
			},
			want:   []string{"detected", "scheduled", "skipped"},
			detail: "agent not found",
		},
		{
			name: "exited agent whose preset is gone",
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				m = screen(t, m, "usage limit reached\r\n")
				m = endAgentPane(m)
				m.cur().panes[0].preset = "gone"
				return tick(m, s)
			},
			want:   []string{"detected", "scheduled", "skipped"},
			detail: "no longer in presets.toml",
		},
		{
			name: "exited agent with no known resume flag starts fresh",
			list: []agents.Agent{{Name: "codex", Binary: "codex", Path: "/bin/cat", Found: true}},
			steps: func(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
				m.startPTY = fakePTY
				m = screen(t, m, "■ usage limit reached, try again in 2 minutes\r\n")
				m = endAgentPane(m)
				return relaunchPTY(t, m, s)
			},
			want:   []string{"detected", "scheduled", "relaunched"},
			detail: "started fresh",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := resume.Defaults()
			cfg.Enabled = true
			if c.cfg != nil {
				c.cfg(&cfg)
			}
			list := c.list
			if list == nil {
				list = claudeAgents
			}
			m, now, s := resumeModel(list, cfg)
			m.startPTY = fakePTY
			m = startClaude(t, m)
			if c.setup != nil {
				c.setup(&m)
			}
			m = c.steps(t, m, s, now)
			if !sameKinds(m, c.want) {
				t.Fatalf("history kinds = %v, want %v\nhistory: %+v", kindsOf(m), c.want, m.resumeLog)
			}
			if last := m.resumeLog[len(m.resumeLog)-1]; c.detail != "" && !strings.Contains(last.detail, c.detail) {
				t.Fatalf("last event detail %q does not contain %q", last.detail, c.detail)
			}
		})
	}
}

// chatHistory runs the ACP chat paths. Each records its own events.
func TestEachChatDecisionRecordsItsEvents(t *testing.T) {
	t.Run("idle chat gets the message", func(t *testing.T) {
		d, _, _ := relaunchRig(t, true, false)
		p := &d.m.cur().panes[0]
		p.limit = &limitState{id: 42, scheduled: true, at: t0}
		p.autoResume = true
		next, cmd := d.m.Update(resumeMsg{pane: p.id, episode: 42})
		d.m = next.(Model)
		d.run(cmd)
		if !sameKinds(d.m, []string{"fired"}) {
			t.Fatalf("history kinds = %v", kindsOf(d.m))
		}
	})
	t.Run("running turn: not sent", func(t *testing.T) {
		d, _, _ := relaunchRig(t, true, false)
		p := &d.m.cur().panes[0]
		p.chat.busy = true
		p.limit = &limitState{id: 42, scheduled: true, at: t0}
		p.autoResume = true
		next, _ := d.m.Update(resumeMsg{pane: p.id, episode: 42})
		d.m = next.(Model)
		if !sameKinds(d.m, []string{"skipped"}) || !strings.Contains(d.m.resumeLog[0].detail, "a turn is running") {
			t.Fatalf("history = %+v", d.m.resumeLog)
		}
	})
	t.Run("relaunch with session/load, then the message", func(t *testing.T) {
		d, fakes, _ := relaunchRig(t, true, false)
		killAndFire(t, d, fakes)
		d.until("the relaunched chat to be ready", func(m Model) bool {
			p := m.cur().panes[0]
			return p.kind == kindChat && p.chat != nil && p.chat.ready && !p.exited
		})
		if !sameKinds(d.m, []string{"relaunched", "fired"}) {
			t.Fatalf("history kinds = %v", kindsOf(d.m))
		}
		if !strings.Contains(d.m.resumeLog[0].detail, "session/load") {
			t.Fatalf("relaunch detail %q", d.m.resumeLog[0].detail)
		}
	})
	t.Run("relaunch that does not start: message not sent", func(t *testing.T) {
		d, fakes, _ := relaunchRig(t, true, true)
		killAndFire(t, d, fakes)
		d.until("the failed relaunch to be reported", func(m Model) bool {
			return strings.Contains(m.notice, "did not start")
		})
		if !sameKinds(d.m, []string{"relaunched", "skipped"}) {
			t.Fatalf("history kinds = %v", kindsOf(d.m))
		}
	})
	t.Run("relaunch refused: agent no longer detected", func(t *testing.T) {
		d, fakes, _ := relaunchRig(t, true, false)
		(*fakes)[0].client.Close()
		d.until("chat process to end", func(m Model) bool { return m.cur().panes[0].exited })
		d.m.agents = nil
		p := &d.m.cur().panes[0]
		p.limit = &limitState{id: 42, scheduled: true, at: t0}
		p.autoResume = true
		next, cmd := d.m.Update(resumeMsg{pane: p.id, episode: 42})
		d.m = next.(Model)
		d.run(cmd)
		if !sameKinds(d.m, []string{"skipped"}) || !strings.Contains(d.m.resumeLog[0].detail, "not relaunched") {
			t.Fatalf("history = %+v", d.m.resumeLog)
		}
	})
	t.Run("toggled off during the relaunch", func(t *testing.T) {
		d, fakes, _ := relaunchRig(t, true, false)
		(*fakes)[0].client.Close()
		d.until("chat process to end", func(m Model) bool { return m.cur().panes[0].exited })
		p := &d.m.cur().panes[0]
		p.limit = &limitState{id: 42, scheduled: true, at: t0}
		p.autoResume = true
		next, cmd := d.m.Update(resumeMsg{pane: p.id, episode: 42})
		d.m = next.(Model)
		d.run(cmd)
		d.press(ctrlA())
		d.press(keyRune('R'))
		if !sameKinds(d.m, []string{"relaunched", "skipped"}) {
			t.Fatalf("history kinds = %v", kindsOf(d.m))
		}
	})
	t.Run("typed during the relaunch", func(t *testing.T) {
		d, fakes, _ := relaunchRig(t, true, false)
		killAndFire(t, d, fakes)
		d.press(keyRune('x'))
		if !sameKinds(d.m, []string{"relaunched", "skipped"}) {
			t.Fatalf("history kinds = %v", kindsOf(d.m))
		}
	})
	t.Run("quit while the relaunch message is queued", func(t *testing.T) {
		d, fakes, _ := relaunchRig(t, true, false)
		(*fakes)[0].client.Close()
		d.until("chat process to end", func(m Model) bool { return m.cur().panes[0].exited })
		p := &d.m.cur().panes[0]
		p.limit = &limitState{id: 42, scheduled: true, at: t0}
		p.autoResume = true
		p.relaunchText = "stale"
		d.m.quitting = true
		next, cmd := d.m.Update(resumeMsg{pane: p.id, episode: 42})
		d.m = next.(Model)
		runNow(cmd)
		if !sameKinds(d.m, []string{"skipped"}) {
			t.Fatalf("history kinds = %v", kindsOf(d.m))
		}
	})
}

// TestRingKeepsLast200InOrder checks the cap and the order: the oldest events
// go first, and the overlay lists the newest first.
func TestRingKeepsLast200InOrder(t *testing.T) {
	m := detectModel(claudeAgents)
	p := &m.cur().panes[0]
	for i := 0; i < 250; i++ {
		m.logResume(p, evSkipped, fmt.Sprintf("event %d", i))
	}
	if len(m.resumeLog) != resumeLogMax {
		t.Fatalf("ring holds %d events, want %d", len(m.resumeLog), resumeLogMax)
	}
	if got := m.resumeLog[0].detail; got != "event 50" {
		t.Fatalf("oldest kept = %q, want event 50", got)
	}
	if got := m.resumeLog[199].detail; got != "event 249" {
		t.Fatalf("newest = %q, want event 249", got)
	}
	lines := resumeLogLines(m, 200)
	if len(lines) != 200 || !strings.Contains(lines[0], "event 249") || !strings.Contains(lines[199], "event 50") {
		t.Fatalf("overlay order: first %q, last %q", lines[0], lines[199])
	}
}

// TestHostileLimitLineIsSanitizedAndRedacted: a limit line with escape and bidi
// characters, a token and a long tail is kept as a short, masked line.
func TestHostileLimitLineIsSanitizedAndRedacted(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, _ := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	hostile := "\x1b]0;owned\x07You've hit your limit‮ sk-" + strings.Repeat("A", 30) +
		" " + strings.Repeat("x", 300)
	m.noteLimit(&m.cur().panes[0], resume.Hit{Line: hostile})
	if len(m.resumeLog) < 1 || m.resumeLog[0].kind != evDetected {
		t.Fatalf("history = %+v", m.resumeLog)
	}
	d := m.resumeLog[0].detail
	for _, bad := range []string{"\x1b", "\x07", "‮", "sk-AAAA", strings.Repeat("A", 20)} {
		if strings.Contains(d, bad) {
			t.Fatalf("detail %q still has %q", d, bad)
		}
	}
	if !strings.Contains(d, "••••") {
		t.Fatalf("detail %q has no mask", d)
	}
	if n := len([]rune(d)); n > len([]rune(`limit line ""`))+resumeLimitLine {
		t.Fatalf("detail is %d runes, want at most the line cap", n)
	}
	if !strings.HasSuffix(d, "…\"") {
		t.Fatalf("detail %q is not cut at the line cap", d)
	}
	for _, line := range resumeLogLines(m, 100) {
		if strings.ContainsAny(line, "\x1b\x07") || strings.Contains(line, "‮") {
			t.Fatalf("overlay line %q has control text", line)
		}
	}
}

// TestEmptyHistoryShowsNote: a fresh session has no events and says so.
func TestEmptyHistoryShowsNote(t *testing.T) {
	m := detectModel(claudeAgents)
	m = m.openResumeLog()
	if got := resumeLogLines(m, 80); len(got) != 1 || got[0] != "no auto-resume events yet" {
		t.Fatalf("empty overlay lines = %q", got)
	}
	if got := resumeLogStatusText(m); got != " auto-resume history · j/k scroll · pgup/pgdn page · esc or q close · 1/1" {
		t.Fatalf("status = %q", got)
	}
}

// TestResumeLogOverlayExactAt100x30 draws the overlay at 100x30 from a real
// resume (the clock is injected) and checks each row.
func TestResumeLogOverlayExactAt100x30(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m.startPTY = fakePTY
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = next.(Model)
	m = startClaude(t, m)
	m = screen(t, m, "You've hit your limit · resets 3pm\r\n")
	*now = time.Date(2026, 11, 29, 15, 1, 0, 0, time.UTC)
	m = tick(m, s)
	*now = now.Add(ptyIdleFor)
	m = tick(m, s)
	m = m.openResumeLog()

	lines := strings.Split(ansi.Strip(m.View()), "\n")
	if len(lines) != 30 {
		t.Fatalf("frame has %d lines, want 30", len(lines))
	}
	want := []string{
		" bearcub · auto-resume history",
		`15:01:05  tab 1 · claude  fired  sent "continue" (attempt 1/5)`,
		`12:00:00  tab 1 · claude  scheduled  resumes 15:01:00 · attempt 1/5 · reset time parsed`,
		`12:00:00  tab 1 · claude  detected  limit line "You've hit your limit · resets 3pm"`,
	}
	for i, w := range want {
		if got := strings.TrimRight(lines[i], " "); got != w {
			t.Fatalf("row %d = %q, want %q", i, got, w)
		}
	}
	for i := len(want); i < 29; i++ {
		if strings.TrimSpace(lines[i]) != "" {
			t.Fatalf("row %d = %q, want blank", i, lines[i])
		}
	}
	if got := strings.TrimRight(lines[29], " "); got != " auto-resume history · j/k scroll · pgup/pgdn page · esc or q close · 1/3" {
		t.Fatalf("status row = %q", got)
	}
	for i, l := range lines {
		if w := ansi.StringWidth(l); w != 100 {
			t.Fatalf("row %d is %d cells, want 100: %q", i, w, l)
		}
	}
}

// TestResumeLogScrollAndClose: j/k/g/G scroll within range, the page keys move
// by a page, keys do not reach the pane while open, and esc or q closes.
func TestResumeLogScrollAndClose(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, _ := resumeModel(claudeAgents, cfg)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = next.(Model)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached\r\n")
	p := &m.cur().panes[0]
	for i := 0; i < 60; i++ {
		m.logResume(p, evSkipped, fmt.Sprintf("e%d", i))
	}
	m = m.openResumeLog()
	m = press2(t, m, keyRune('G'))
	if m.resumeView.scroll != 62-28 {
		t.Fatalf("G scroll = %d, want %d", m.resumeView.scroll, 62-28)
	}
	lines := resumeLogLines(m, 100)
	if bottom := lines[len(lines)-1]; !strings.Contains(bottom, "detected") {
		t.Fatalf("bottom row %q is not the oldest event", bottom)
	}
	m = press2(t, m, keyRune('g'))
	m = press2(t, m, keyRune('k'))
	if m.resumeView.scroll != 0 {
		t.Fatalf("g then k scroll = %d, want 0", m.resumeView.scroll)
	}
	m = press2(t, m, tea.KeyMsg{Type: tea.KeyPgDown})
	if m.resumeView.scroll != 28 {
		t.Fatalf("pgdown scroll = %d, want 28", m.resumeView.scroll)
	}
	if m.cur().panes[0].limit == nil {
		t.Fatal("precondition: a limit is pending")
	}
	m = press2(t, m, keyRune('x'))
	if m.cur().panes[0].limit == nil {
		t.Fatal("a key reached the pane while the history was open")
	}
	m = press2(t, m, keyRune('q'))
	if m.resumeView.open {
		t.Fatal("q did not close the history")
	}
}

// TestPaletteOpensAutoResumeHistory: the palette command opens the overlay, and
// the help overlay lists the command.
func TestPaletteOpensAutoResumeHistory(t *testing.T) {
	m := detectModel(claudeAgents)
	m = typePalette(t, m, "auto-resume history")
	m = press2(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.resumeView.open {
		t.Fatal("the palette command did not open the history")
	}
	m = press2(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.resumeView.open {
		t.Fatal("esc did not close the history")
	}
	found := false
	for _, l := range helpContent(m) {
		if strings.Contains(ansi.Strip(l), "auto-resume history") {
			found = true
		}
	}
	if !found {
		t.Fatal("the help overlay does not list the auto-resume history command")
	}
}

// An event for a pane whose tab is gone says "closed tab", not an empty column.
func TestHistoryNamesAClosedTab(t *testing.T) {
	m := detectModel(claudeAgents)
	orphan := &pane{id: -1, name: "claude"}
	m.logResume(orphan, evSkipped, "tab closed meanwhile")
	if len(m.resumeLog) != 1 || m.resumeLog[0].tab != "closed tab" {
		t.Fatalf("tab column = %+v, want \"closed tab\"", m.resumeLog)
	}
	if line := resumeLogLines(m, 200)[0]; !strings.Contains(line, "closed tab") {
		t.Fatalf("overlay row %q lacks the closed tab", line)
	}
}

// While the history is scrolled, a new event does not move the rows on screen:
// the offset grows with each event added. At the top, the new event shows first.
func TestHistoryAnchorsScrolledRows(t *testing.T) {
	m := detectModel(claudeAgents)
	p := &m.cur().panes[0]
	for i := 0; i < 60; i++ {
		m.logResume(p, evSkipped, fmt.Sprintf("old %d", i))
	}
	m = m.openResumeLog()
	m = press2(t, m, keyRune('j'))
	m = press2(t, m, keyRune('j'))
	m = press2(t, m, keyRune('j'))
	if m.resumeView.scroll != 3 {
		t.Fatalf("scroll = %d, want 3", m.resumeView.scroll)
	}
	top := resumeLogLines(m, 200)[m.resumeView.scroll]

	m.logResume(p, evSkipped, "new a")
	m.logResume(p, evSkipped, "new b")
	if m.resumeView.scroll != 5 {
		t.Fatalf("scroll after 2 events = %d, want 5", m.resumeView.scroll)
	}
	if got := resumeLogLines(m, 200)[m.resumeView.scroll]; got != top {
		t.Fatalf("row at the offset changed: %q, want %q", got, top)
	}

	m.resumeView.scroll = 0
	m.logResume(p, evSkipped, "new c")
	if m.resumeView.scroll != 0 || !strings.Contains(resumeLogLines(m, 200)[0], "new c") {
		t.Fatalf("at the top the new event must show first: scroll %d", m.resumeView.scroll)
	}
}
