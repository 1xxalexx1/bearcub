//go:build unix

package ui

import (
	"os/exec"
	"sync"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/pty"
)

// ptyStartFunc starts an agent binary with args on a PTY, in directory dir
// (cmd.Dir; empty means bearcub's own). env is the child's full environment;
// nil inherits the user's. Tests replace it to check the arguments,
// directory and environment without running a real agent.
type ptyStartFunc func(path, dir string, args []string, env []string, cols, rows int) (*pty.Session, error)

// defaultPTYStart is the real ptyStartFunc.
func defaultPTYStart(path, dir string, args []string, env []string, cols, rows int) (*pty.Session, error) {
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	return pty.StartCmd(cmd, cols, rows)
}

// startCmd spawns the agent binary on a PTY. Spawning is I/O, so it runs
// here and not in Update. pane and sess identify the launch the result is for.
func startCmd(pane, sess int, name, path string, cols, rows int) tea.Cmd {
	return startArgsCmd(defaultPTYStart, pane, sess, name, path, "", nil, cols, rows)
}

// startArgsCmd is startCmd with arguments and an injectable start function.
func startArgsCmd(start ptyStartFunc, pane, sess int, name, path, dir string, args []string, cols, rows int) tea.Cmd {
	return func() tea.Msg {
		s, err := start(path, dir, args, nil, cols, rows)
		return startedMsg{pane: pane, sess: sess, name: name, session: s, err: err}
	}
}

// nextEventCmd waits for one event from s and turns it into a message for
// pane/sess. Each session has its own: the caller re-arms it after each
// outputMsg.
func nextEventCmd(pane, sess int, s *pty.Session) tea.Cmd {
	if s == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := s.Next()
		if !ok {
			return nil
		}
		if ev.Exited {
			return exitMsg{pane: pane, sess: sess, code: ev.Code}
		}
		return outputMsg{pane: pane, sess: sess, data: ev.Data}
	}
}

// resizePTYCmd sets the child's window size.
func resizePTYCmd(s *pty.Session, cols, rows int) tea.Cmd {
	return func() tea.Msg {
		_ = s.ResizePTY(cols, rows)
		return nil
	}
}

// runCmd runs f as a command. It returns no message.
func runCmd(f func()) tea.Cmd {
	return func() tea.Msg {
		f()
		return nil
	}
}

// stopAllParallel runs every stop function at once and waits for all of them.
// The stops run in parallel, so it takes about one stopGrace.
func stopAllParallel(stops []func()) {
	var wg sync.WaitGroup
	for _, f := range stops {
		wg.Add(1)
		go func(f func()) {
			defer wg.Done()
			f()
		}(f)
	}
	wg.Wait()
}
