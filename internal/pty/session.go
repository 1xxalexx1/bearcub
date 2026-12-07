//go:build unix

// Package pty runs one unmodified agent CLI as a child process on a
// pseudo-terminal and feeds its output into a terminal emulator.
//
// The child is started with the user's own environment and the current
// working directory, with no extra arguments. Nothing here reads agent
// config, auth, or session files.
package pty

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	ptylib "github.com/creack/pty"
)

// Event is one thing the child did: output bytes, or the process exiting.
type Event struct {
	Data   []byte
	Exited bool
	Code   int
}

// exitReapGrace bounds how long we wait for the PTY to hit EOF after the
// child exited. A grandchild may still hold the slave end open.
const exitReapGrace = 500 * time.Millisecond

// Session is one child process on a PTY plus its emulator.
type Session struct {
	cmd  *exec.Cmd
	ptmx *os.File
	emu  Emulator

	events chan Event
	held   *Event // an exit event Next read ahead of the output before it
	in     chan []byte
	quit   chan struct{}
	done   chan struct{} // closed once the child has been reaped and the exit event is queued
	code   int

	// stopping is closed when teardown begins (Stop, Close, or run giving up on
	// a reader that nobody drains). From then on the reader and the input queue
	// drop what they hold instead of blocking, so no goroutine waits on a
	// consumer that has gone.
	stopping chan struct{}
	stopOnce sync.Once

	// reaped is set as soon as cmd.Wait returns. After that the pid may be
	// reused, so signal must not touch the child's process group. Guarded by mu.
	mu     sync.Mutex
	reaped bool

	closeOnce sync.Once
}

// stopKillWait bounds how long Stop waits for the child to be reaped after
// SIGKILL. It is a safety net: a process that survives SIGKILL is in the kernel.
const stopKillWait = 3 * time.Second

// killGroup sends sig to process group pgid. It is a variable so tests can
// record the signals instead of sending them.
var killGroup = syscall.Kill

// Start runs path with no arguments on a new PTY of cols x rows.
func Start(path string, cols, rows int) (*Session, error) {
	return StartCmd(exec.Command(path), cols, rows)
}

// StartCmd runs cmd on a new PTY of cols x rows. Start is the bearcub entry
// point (no args). StartCmd exists so tests can pass arguments. If cmd has no
// Dir or Env, the current directory and the user's environment are used.
func StartCmd(cmd *exec.Cmd, cols, rows int) (*Session, error) {
	if cmd.Dir == "" {
		if wd, err := os.Getwd(); err == nil {
			cmd.Dir = wd
		}
	}
	if cmd.Env == nil {
		cmd.Env = childEnv(os.Environ())
	}

	ptmx, err := ptylib.StartWithSize(cmd, &ptylib.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return nil, err
	}

	s := &Session{
		cmd:      cmd,
		ptmx:     ptmx,
		emu:      NewEmulator(cols, rows),
		events:   make(chan Event, 64),
		in:       make(chan []byte, 256),
		quit:     make(chan struct{}),
		done:     make(chan struct{}),
		stopping: make(chan struct{}),
	}
	go s.writeLoop()
	go s.replyLoop()
	go s.run()
	return s, nil
}

// childEnv returns env with TERM set, since the emulator speaks xterm.
func childEnv(env []string) []string {
	for _, kv := range env {
		if strings.HasPrefix(kv, "TERM=") && len(kv) > len("TERM=") {
			return env
		}
	}
	return append(env, "TERM=xterm-256color")
}

// Emulator returns the session's terminal emulator. Only call it from the UI
// goroutine.
func (s *Session) Emulator() Emulator { return s.emu }

// maxCoalesce is the most output bytes one Next call returns. Output that is
// already queued is joined up to this size, so a flood costs one UI message
// per maxCoalesce bytes instead of one per PTY read.
const maxCoalesce = 256 * 1024

// Next blocks until the next event. It returns false once the session is
// closed without an exit event.
//
// Output events that are already queued are joined into one event of up to
// maxCoalesce bytes. Order is kept: an exit event is never joined, and it is
// returned on the next call after the output before it. Next has one caller
// at a time (the UI re-arms it after each event).
func (s *Session) Next() (Event, bool) {
	var ev Event
	if s.held != nil {
		ev, s.held = *s.held, nil
	} else {
		select {
		case ev = <-s.events:
		case <-s.quit:
			return Event{}, false
		}
	}
	if ev.Exited {
		return ev, true
	}
	for len(ev.Data) < maxCoalesce {
		select {
		case nx := <-s.events:
			if nx.Exited {
				s.held = &nx
				return ev, true
			}
			ev.Data = append(ev.Data, nx.Data...)
		default:
			return ev, true
		}
	}
	return ev, true
}

// Input queues bytes for the child. It does not block on the PTY write.
func (s *Session) Input(p []byte) {
	if len(p) == 0 {
		return
	}
	select {
	case s.in <- append([]byte(nil), p...):
	case <-s.stopping:
	case <-s.quit:
	}
}

// Paste queues text as paste input, mode-aware via the emulator.
func (s *Session) Paste(text string) {
	s.emu.Paste(text)
}

// Submit types text into the child as a prompt and presses Enter, queued as
// one write so the Enter follows the text. The bracketed paste follows the
// child's mode 2004 at the time of the call; see PromptBytes.
func (s *Session) Submit(text string) {
	s.Input(PromptBytes(text, s.emu.BracketedPaste()))
}

// ResizePTY sets the window size the child sees. It is an ioctl, so call it
// from a command, not from Update.
func (s *Session) ResizePTY(cols, rows int) error {
	return ptylib.Setsize(s.ptmx, &ptylib.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

// Stop sends SIGTERM to the child's process group, waits grace, then sends
// SIGKILL if it is still alive. It returns once the child is reaped (or
// stopKillWait after SIGKILL, if the kernel holds it) and the session is
// closed. Blocks; call it from a command.
//
// Output the child writes during the stop is dropped, so a flooding child
// cannot hold the teardown: nobody reads the events any more. Stop closes the
// session (and so the emulator) on every return.
func (s *Session) Stop(grace time.Duration) {
	defer s.Close()
	s.beginStop()
	select {
	case <-s.done:
		return
	default:
	}
	s.signal(syscall.SIGTERM)
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-s.done:
	case <-timer.C:
		s.signal(syscall.SIGKILL)
		select {
		case <-s.done:
		case <-time.After(stopKillWait):
		}
	}
}

// beginStop marks the session as stopping. Safe to call more than once.
func (s *Session) beginStop() {
	s.stopOnce.Do(func() { close(s.stopping) })
}

// Close releases the PTY and the emulator. It is safe to call more than once.
func (s *Session) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.beginStop()
		close(s.quit)
		err = s.ptmx.Close()
		_ = s.emu.Close()
	})
	return err
}

// signal sends sig to the child's process group (the child is a session
// leader because creack/pty calls setsid). It does nothing once the child has
// been reaped: the group id could then belong to a new process.
func (s *Session) signal(sig syscall.Signal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reaped || s.cmd.Process == nil {
		return
	}
	if err := killGroup(-s.cmd.Process.Pid, sig); err != nil {
		_ = s.cmd.Process.Signal(sig)
	}
}

// send queues ev for Next. It returns false, and drops ev, once the session is
// stopping or closed.
func (s *Session) send(ev Event) bool {
	select {
	case s.events <- ev:
		return true
	case <-s.stopping:
		return false
	case <-s.quit:
		return false
	}
}

// readLoop copies PTY output into events until the PTY reports EOF or EIO.
func (s *Session) readLoop() {
	buf := make([]byte, 32*1024)
	for {
		n, err := s.ptmx.Read(buf)
		if n > 0 {
			if !s.send(Event{Data: append([]byte(nil), buf[:n]...)}) {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// run waits for the child, drains its output, then sends the exit event.
func (s *Session) run() {
	readDone := make(chan struct{})
	go func() {
		s.readLoop()
		close(readDone)
	}()

	err := s.cmd.Wait()
	s.mu.Lock()
	s.reaped = true
	s.mu.Unlock()
	s.waitReader(readDone)

	s.code = exitCode(err)
	close(s.done)
	s.send(Event{Exited: true, Code: s.code})
}

// waitReader waits for the reader goroutine after the child is gone. It gives
// the reader exitReapGrace to reach EOF. Then it closes the PTY. If the reader
// still does not finish (it is blocked queuing events that nobody reads), the
// session is marked stopping, which drops those events and lets the reader
// return. The wait is bounded either way.
func (s *Session) waitReader(readDone <-chan struct{}) {
	select {
	case <-readDone:
		return
	case <-time.After(exitReapGrace):
	}
	_ = s.ptmx.Close()
	select {
	case <-readDone:
		return
	case <-time.After(exitReapGrace):
	}
	s.beginStop()
	<-readDone
}

// replyLoop forwards emulator replies (query answers) to the child.
func (s *Session) replyLoop() {
	buf := make([]byte, 1024)
	r := s.emu.Replies()
	for {
		n, err := r.Read(buf)
		if n > 0 {
			s.Input(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

// writeLoop writes queued input to the PTY, one write at a time, so
// keystrokes keep their order and Update never blocks on the PTY.
func (s *Session) writeLoop() {
	for {
		select {
		case p := <-s.in:
			if _, err := s.ptmx.Write(p); err != nil {
				return
			}
		case <-s.quit:
			return
		}
	}
}

// exitCode maps a Wait error to an exit status. A signal death becomes
// 128+signal, the usual shell convention.
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return ee.ExitCode()
	}
	return -1
}
