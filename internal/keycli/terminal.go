package keycli

import (
	"os"
	"os/signal"

	"golang.org/x/term"
)

// exitInterrupted is the conventional status for a process ended by Ctrl-C.
const exitInterrupted = 130

// ReadHidden reads one line from the terminal fd with echo off. It returns
// the line without the newline.
//
// term.ReadPassword restores the terminal only when it returns, and with
// SIGINT caught by the program's signal handling it would never return. So
// while it waits, a goroutine watches for Ctrl-C, puts the terminal back to
// the state it had before reading, and exits with 130. Nothing is returned
// or stored in that case.
func ReadHidden(fd int) ([]byte, error) {
	state, err := term.GetState(fd)
	if err != nil {
		return nil, err
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt)
	defer signal.Stop(sigs)
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-sigs:
			_ = term.Restore(fd, state)
			os.Exit(exitInterrupted)
		case <-done:
		}
	}()
	return term.ReadPassword(fd)
}
