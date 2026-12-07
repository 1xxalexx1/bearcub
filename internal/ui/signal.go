//go:build unix

package ui

// Signals from outside the terminal: SIGTERM (kill) and SIGHUP (the terminal
// went away). cmd/bearcub receives them and sends a TermMsg. They take the normal
// quit path without the confirm prompt: children are stopped, the layout is
// saved and the window title is cleared, then bearcub exits with 128 + the
// signal number. A second signal exits at once. A hard cap (termCap) exits
// anyway when a child or the save hangs.

import (
	"errors"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// termCap is the longest time after the first signal before bearcub exits
// whatever is still running.
const termCap = 5 * time.Second

// TermMsg reports SIGTERM or SIGHUP. cmd/bearcub sends it with Program.Send.
type TermMsg struct{ Sig syscall.Signal }

// termCapMsg ends a signal quit after termCap.
type termCapMsg struct{}

// handleTerm starts the quit for a signal, or exits at once for a second one.
func (m Model) handleTerm(sig syscall.Signal) (tea.Model, tea.Cmd) {
	if m.termSig != 0 {
		// Second signal: exit now, with the code of this signal (so a SIGINT
		// gives 130). If the quit's save has not been written, the layout is
		// written here. Saves use unique temp files, so a save still in flight
		// does no harm.
		m.termSig = sig
		if m.workspace != "" && !m.saveDone {
			if done, err := m.quitSaved(); done {
				m.saveErr = err
			} else {
				m.saveErr = workspace.Save(m.workspace, *m.snapshot())
			}
			m.saveDone = true
		}
		return m, m.exitCmd()
	}
	m.termSig = sig
	// A prompt does not wait for an answer on a signal.
	m.quitAsk = false
	m.tabAsk = tabAskRef{}
	m.closeAsk = closeRef{}
	m.restartAsk = closeRef{}
	m.sideConfirm = closeRef{}
	m.bcast.ask = 0
	next, quit := m.quit()
	capTimer := tea.Tick(termCap, func(time.Time) tea.Msg { return termCapMsg{} })
	return next, tea.Batch(quit, capTimer)
}

// handleTermCap exits after the signal quit has run past termCap.
func (m Model) handleTermCap() (tea.Model, tea.Cmd) {
	if m.termSig == 0 {
		return m, nil
	}
	if m.workspace != "" && !m.saveDone {
		// The save may have been written already, with its quitDoneMsg not
		// processed yet. Only a save that has not finished is a timeout.
		if done, err := m.quitSaved(); done {
			m.saveErr = err
		} else {
			m.saveErr = errors.New("quit timed out before the layout was saved")
		}
		m.saveDone = true
	}
	return m, m.exitCmd()
}

// exitCmd ends the program. After a signal quit the window title is cleared
// first, in order, unless window_title is off. Otherwise it is tea.Quit.
func (m Model) exitCmd() tea.Cmd {
	if m.termSig != 0 && !m.windowTitleOff {
		return tea.Sequence(tea.SetWindowTitle(""), tea.Quit)
	}
	return tea.Quit
}

// TermSignal is the signal that started the quit, or 0 when quit was not
// started by one. main exits with 128 + the signal number.
func (m Model) TermSignal() syscall.Signal { return m.termSig }
