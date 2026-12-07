//go:build unix

package ui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// badge is what an agent is doing. The order is the aggregate priority: a tab
// shows the highest badge among its panes.
type badge int

const (
	badgeIdle    badge = iota // nothing to report
	badgeDone                 // a turn or a PTY child finished with code 0
	badgeWorking              // a prompt runs, or PTY output arrived recently
	badgeLimited              // a usage limit was hit; auto-resume is pending or was not enabled
	badgeError                // a start, a prompt or a PTY child failed
	badgeWaiting              // a permission request is open
)

// ptyTick is how often PTY badges are re-checked while a PTY pane is live.
const ptyTick = 500 * time.Millisecond

// ptyWorkingFor is how long after output a PTY pane still counts as working.
const ptyWorkingFor = 1500 * time.Millisecond

// badgeDot is the styled dot for the badge, in the theme's style for it.
func badgeDot(th Theme, b badge) string {
	return th.Badge[b].Render("●")
}

// paneBadge is the badge of one pane. PTY badges are stored and changed by
// output, exit and ticks. Chat badges follow from the chat state.
func paneBadge(p pane) badge {
	if p.limit != nil && !(p.kind == kindChat && len(p.chat.perms) > 0) {
		return badgeLimited
	}
	switch p.kind {
	case kindSession:
		return p.state
	case kindChat:
		return chatBadge(p.chat)
	}
	return badgeIdle
}

// chatBadge derives a chat pane's badge: error after a failure, waiting while
// a permission box is open, working during a turn, done after end_turn (until
// the user types again), idle otherwise.
func chatBadge(c *chatState) badge {
	switch {
	case c == nil:
		return badgeIdle
	case c.failed:
		return badgeError
	case len(c.perms) > 0:
		return badgeWaiting
	case c.busy:
		return badgeWorking
	case c.done:
		return badgeDone
	}
	return badgeIdle
}

// ptyTickMsg is the periodic PTY badge check.
type ptyTickMsg struct{}

// ptyTickCmd waits one tick period, then reports ptyTickMsg.
func ptyTickCmd() tea.Cmd {
	return tea.Tick(ptyTick, func(time.Time) tea.Msg { return ptyTickMsg{} })
}

// working reports whether any PTY pane is in the working state. Only such a
// pane can change without an event, when its output goes quiet, so only then
// does the tick need to run.
func (m Model) working() bool {
	for _, t := range m.tabs {
		for _, p := range t.panes {
			if p.running() && p.state == badgeWorking {
				return true
			}
		}
	}
	return false
}

// armTick starts the PTY tick if a PTY pane is working and no tick is pending.
// The tick stops itself once no pane is working, so an idle bearcub does not
// wake up.
func (m *Model) armTick() tea.Cmd {
	if m.ticking || !m.working() {
		return nil
	}
	m.ticking = true
	return ptyTickCmd()
}

// handlePTYTick moves a working PTY pane to idle once its last output is older
// than ptyWorkingFor, and re-arms the tick while a pane is still working.
func (m Model) handlePTYTick() (tea.Model, tea.Cmd) {
	m.ticking = false
	now := m.clock()
	for _, t := range m.tabs {
		for i := range t.panes {
			p := &t.panes[i]
			if p.running() && p.state == badgeWorking && now.Sub(p.lastOut) >= ptyWorkingFor {
				p.state = badgeIdle
				if m.notifyCfg.PTYIdleDone && now.Sub(p.workSince) >= ptyIdleDoneAfter {
					p.note = attnDone
				}
			}
		}
	}
	cmd := m.armTick()
	return m, cmd
}
