//go:build unix

package main

import (
	"os"
	"os/signal"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/ui"
)

// forwardSignals hands the process signals to the program until stop is
// called. SIGINT becomes tea.InterruptMsg, as Bubble Tea's own handler made it
// (ctrl-c in raw mode is a key and never gets here). SIGTERM and SIGHUP become
// ui.TermMsg, which quits through the normal path (ui/signal.go). Once such a
// quit has begun, a SIGINT is a second term signal: it is sent as
// ui.TermMsg{SIGINT}, which saves at once and exits 130.
//
// SIGHUP is only caught when it is not ignored when bearcub starts. signal.Notify
// would otherwise undo an ignore set by the parent (nohup, `trap "" HUP`).
func forwardSignals(p *tea.Program) (stop func()) {
	want := []os.Signal{syscall.SIGINT, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		want = append(want, syscall.SIGHUP)
	}
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, want...)
	done := make(chan struct{})
	go func() {
		termBegun := false
		for {
			select {
			case s := <-sigs:
				sig, ok := s.(syscall.Signal)
				if !ok {
					continue
				}
				if sig == syscall.SIGINT && !termBegun {
					p.Send(tea.InterruptMsg{})
					continue
				}
				termBegun = true
				p.Send(ui.TermMsg{Sig: sig})
			case <-done:
				return
			}
		}
	}()
	return func() {
		signal.Stop(sigs)
		close(done)
	}
}
