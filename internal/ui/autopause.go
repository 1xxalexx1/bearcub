//go:build unix

package ui

// The session-wide auto-resume pause (palette: "auto-resume: pause all"). While
// it is on no resume fires in any pane. A fire that comes due is held
// (limitState.held) and logged, not dropped. Detection, scheduling, countdowns
// and history go on, so the user still sees what would happen. Resuming re-runs
// every held or overdue fire through its normal checks (idle, choice prompt,
// limit line still there), with resumeStagger between panes, so the fires never
// land in the same instant. The per-pane R toggle still works on top of this.
// The pause is not saved: a fresh start is unpaused.

import (
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// resumeStagger is the gap between the panes re-checked when the pause is lifted.
const resumeStagger = 2 * time.Second

// The palette entry's two names. allCommands shows the one that does the next thing.
const (
	pauseAllTitle  = "auto-resume: pause all"
	resumeAllTitle = "auto-resume: resume all"
)

// heldSendMsg sends a queued relaunch message that a pause held back. It names
// the pane and the launch, so a message for a pane that has since changed is dropped.
type heldSendMsg struct {
	pane, sess int
}

// autoResumePanes is how many panes in all tabs have auto-resume on.
func (m Model) autoResumePanes() int {
	n := 0
	for _, t := range m.tabs {
		for i := range t.panes {
			if t.panes[i].autoResume {
				n++
			}
		}
	}
	return n
}

// pausedNote is the status line text while the session is paused. It shows
// whether or not any pane has auto-resume on. Otherwise it is "".
func pausedNote(m Model) string {
	if m.paused {
		return "auto-resume paused: no resume fires until you resume all"
	}
	return ""
}

// paneCount is "1 pane" or "n panes".
func paneCount(n int) string {
	if n == 1 {
		return "1 pane"
	}
	return fmt.Sprintf("%d panes", n)
}

// toggleAutoResumePause flips the session pause. Pausing only sets the flag:
// the fires that come due meanwhile are held by handleResume. Lifting it re-runs them.
func (m Model) toggleAutoResumePause() (Model, tea.Cmd) {
	n := paneCount(m.autoResumePanes())
	if !m.paused {
		m.paused = true
		m.logSession(evPausedAll, n)
		// The status line carries the message (pausedNote); no notice repeats it.
		m.notice = ""
		return m, nil
	}
	m.paused = false
	m.logSession(evResumedAll, n)
	cmd, k := m.resumeHeld()
	m.notice = "auto-resume resumed"
	if k > 0 {
		m.notice = fmt.Sprintf("auto-resume resumed: %d re-checked, %s apart", k, resumeStagger)
	}
	return m, cmd
}

// resumeHeld re-runs what the pause held, in tab and pane order. A pane with
// a held or overdue episode gets its fire checks again (rerunEpisode). A chat
// whose queued relaunch message was held gets that message sent (heldSendMsg).
// Each pane that runs gets the next stagger slot. It returns the commands and
// how many panes were re-run.
func (m *Model) resumeHeld() (tea.Cmd, int) {
	now := m.clock()
	var cmds []tea.Cmd
	k := 0
	for _, t := range m.tabs {
		for i := range t.panes {
			p := &t.panes[i]
			if !p.autoResume {
				continue
			}
			delay := time.Duration(k) * resumeStagger
			switch {
			case p.limit != nil && p.limit.scheduled && !p.limit.gaveUp && !p.limit.spend &&
				(p.limit.held || !p.limit.at.After(now)):
				cmds = append(cmds, m.rerunEpisode(p, delay))
			case p.relaunchText != "" && p.chat != nil && p.chat.ready && !p.exited:
				m.logResume(p, evScheduled, "unpaused: queued message due at "+now.Add(delay).Format("15:04:05"))
				cmds = append(cmds, m.after(delay, heldSendMsg{pane: p.id, sess: p.sess}))
			case p.relaunchText != "" && p.exited:
				// The chat ended while the message was held: it is dropped, not sent.
				p.relaunchText = ""
				m.logResume(p, evSkipped, "not resumed: chat ended")
				continue
			default:
				continue
			}
			k++
		}
	}
	return tea.Batch(cmds...), k
}

// rerunEpisode starts the fire checks of p's episode again, delay from now. The
// episode gets a new id, so a tick still in flight for the old one is dropped.
// The PTY idle measurement starts over too: the screen must be seen quiet again.
func (m *Model) rerunEpisode(p *pane, delay time.Duration) tea.Cmd {
	if cmd, ok := m.armGate(p); !ok {
		return cmd
	}
	l := p.limit
	now := m.clock()
	// A held episode whose reset moved later (heldReset) is not fired before it.
	if ahead := l.at.Sub(now); ahead > delay {
		delay = ahead
	}
	at := now.Add(delay)
	m.nextEpisode++
	l.id = m.nextEpisode
	l.held = false
	l.scheduled = true
	l.known = false
	l.at = at
	l.quietSnap, l.quietAt = "", time.Time{}
	m.logResume(p, evScheduled, "unpaused: fire checks re-run at "+at.Format("15:04:05"))
	return m.after(delay, resumeMsg{pane: p.id, episode: l.id})
}

// handleHeldSend sends the queued relaunch message of a chat that the pause held.
// A pause that is on again, a chat that ended, or a quit drops or keeps the
// message as the state says.
func (m Model) handleHeldSend(msg heldSendMsg) (tea.Model, tea.Cmd) {
	t, i := m.locate(msg.pane)
	if t == nil {
		return m, nil
	}
	p := &t.panes[i]
	if p.sess != msg.sess || p.relaunchText == "" {
		return m, nil
	}
	if m.quitting {
		p.relaunchText = ""
		m.logResume(p, evSkipped, "bearcub is quitting: queued relaunch message dropped")
		return m, nil
	}
	if m.paused {
		return m, nil
	}
	if p.exited || p.chat == nil || !p.chat.ready || !p.autoResume {
		p.relaunchText = ""
		m.logResume(p, evSkipped, "the chat ended before the held message was sent: not sent")
		return m, nil
	}
	cmd, _ := m.sendQueued(p)
	return m, cmd
}
