//go:build unix

package ui

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Item 4: input that reaches the agent counts as typing into the pane. A paste
// and a mouse press forwarded to the agent cancel a pending resume, as a key
// does. A wheel turn is not input: it scrolls bearcub's scrollback, or the agent's
// own view, and the resume stays.

// limitedClaudePane is a claude PTY pane with a limit copy armed (scheduled).
func limitedClaudePane(t *testing.T) (Model, *time.Time, *scheduled) {
	t.Helper()
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m.mouse = true
	m = redraw(t, m, claudeFrame("usage limit reached"))
	if p := m.cur().panes[0]; p.limit == nil || !p.waiting() {
		t.Fatalf("precondition: the copy did not arm: %+v", p.limit)
	}
	return m, now, s
}

func TestPasteIntoLimitedPTYPaneCancelsResume(t *testing.T) {
	m, now, s := limitedClaudePane(t)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("pasted text"), Paste: true})
	if p := m.cur().panes[0]; p.limit != nil || p.waiting() {
		t.Fatalf("a paste did not cancel the pending resume: limit %+v", p.limit)
	}
	if m.notice != "auto-resume cancelled: you typed in this pane" {
		t.Fatalf("notice = %q", m.notice)
	}
	base := len(s.msgs)
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	if p := m.cur().panes[0]; p.limit != nil || len(s.msgs) != base {
		t.Fatalf("the pasted-past copy re-armed: limit %+v, new ticks %d", p.limit, len(s.msgs)-base)
	}
}

func TestClickForwardedToLimitedPTYPaneCancelsResume(t *testing.T) {
	m, _, _ := limitedClaudePane(t)
	m = raw(t, m, "\x1b[?1000h\x1b[?1006h") // the agent turns mouse reporting on
	m = send(t, m, mouseClick(paneCentre(m, 1)))
	if p := m.cur().panes[0]; p.limit != nil || p.waiting() {
		t.Fatalf("a click forwarded to the agent did not cancel the resume: limit %+v", p.limit)
	}
}

func TestWheelForwardedToAgentKeepsResume(t *testing.T) {
	m, _, _ := limitedClaudePane(t)
	m = raw(t, m, "\x1b[?1000h\x1b[?1006h")
	x, y := paneCentre(m, 1)
	m = send(t, m, wheel(x, y, true))
	m = send(t, m, wheel(x, y, false))
	if p := m.cur().panes[0]; p.limit == nil || !p.waiting() {
		t.Fatalf("a wheel turn forwarded to the agent cancelled the resume: limit %+v", p.limit)
	}
}

func TestWheelOverScrollbackKeepsResume(t *testing.T) {
	m, _, _ := limitedClaudePane(t) // no mouse reporting: the wheel scrolls bearcub's scrollback
	x, y := paneCentre(m, 1)
	m = send(t, m, wheel(x, y, true))
	if p := m.cur().panes[0]; p.limit == nil || !p.waiting() {
		t.Fatalf("the wheel over bearcub's scrollback cancelled the resume: limit %+v", p.limit)
	}
}
