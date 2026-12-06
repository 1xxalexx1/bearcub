//go:build unix

package pty

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func requireSh(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("/bin/sh not available")
	}
	return "/bin/sh"
}

// drain reads events until exit (or the deadline) and feeds output into the
// emulator. It returns the exit event.
func drain(t *testing.T, s *Session, timeout time.Duration, until func() bool) (Event, bool) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case <-deadline:
			return Event{}, false
		default:
		}
		ev, ok := s.Next()
		if !ok {
			return Event{}, false
		}
		if ev.Exited {
			return ev, true
		}
		_, _ = s.Emulator().Write(ev.Data)
		if until != nil && until() {
			return Event{}, true
		}
	}
}

func TestSessionOutputAndExitCode(t *testing.T) {
	sh := requireSh(t)
	s, err := StartCmd(exec.Command(sh, "-c", "printf hello; exit 3"), 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ev, ok := drain(t, s, 10*time.Second, nil)
	if !ok || !ev.Exited {
		t.Fatalf("no exit event (ok=%v ev=%+v)", ok, ev)
	}
	if ev.Code != 3 {
		t.Fatalf("exit code = %d, want 3", ev.Code)
	}
	if !strings.Contains(s.Emulator().Render(), "hello") {
		t.Fatalf("render missing hello:\n%s", s.Emulator().Render())
	}
}

func TestSessionCatEchoesInput(t *testing.T) {
	if _, err := os.Stat("/bin/cat"); err != nil {
		t.Skip("/bin/cat not available")
	}
	s, err := Start("/bin/cat", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Input([]byte("abc\r"))

	_, _ = drain(t, s, 5*time.Second, func() bool {
		return strings.Contains(s.Emulator().Render(), "abc")
	})
	if !strings.Contains(s.Emulator().Render(), "abc") {
		t.Fatalf("cat did not echo abc:\n%s", s.Emulator().Render())
	}
	s.Stop(2 * time.Second)
}

func TestStopKillsChild(t *testing.T) {
	if _, err := os.Stat("/bin/cat"); err != nil {
		t.Skip("/bin/cat not available")
	}
	s, err := Start("/bin/cat", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	s.Stop(2 * time.Second)
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("Stop took %s", d)
	}
	select {
	case <-s.done:
	default:
		t.Fatal("child not reaped after Stop")
	}
}

func TestExitCodeFromSignal(t *testing.T) {
	if got := exitCode(nil); got != 0 {
		t.Fatalf("nil err -> %d", got)
	}
}

// TestSignalSkipsReapedChild covers the guard in signal. Once cmd.Wait has
// returned, the child's pid (and so its process group id) may be reused, so
// signal must not send anything. The reaped state is set by hand here because
// the real window (after Wait, before done) is too short to observe reliably:
// on Linux the PTY hangs up as soon as the session leader exits. Before the
// guard, signal sent SIGTERM to the group even when reaped was set.
func TestSignalSkipsReapedChild(t *testing.T) {
	sh := requireSh(t)
	s, err := StartCmd(exec.Command(sh, "-c", "sleep 30"), 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var sent []syscall.Signal
	orig := killGroup
	killGroup = func(pid int, sig syscall.Signal) error {
		mu.Lock()
		sent = append(sent, sig)
		mu.Unlock()
		return orig(pid, sig)
	}
	t.Cleanup(func() { killGroup = orig })

	s.mu.Lock()
	s.reaped = true
	s.mu.Unlock()
	s.signal(syscall.SIGTERM)
	mu.Lock()
	if len(sent) != 0 {
		mu.Unlock()
		t.Fatalf("signal sent %v to a reaped child's process group", sent)
	}
	mu.Unlock()

	// Sanity: a live child is still signalled.
	s.mu.Lock()
	s.reaped = false
	s.mu.Unlock()
	s.signal(syscall.SIGKILL)
	mu.Lock()
	if len(sent) != 1 {
		mu.Unlock()
		t.Fatalf("signal did not reach a live child: sent %v", sent)
	}
	mu.Unlock()
	if _, ok := drain(t, s, 5*time.Second, nil); !ok {
		t.Fatal("killed child did not exit")
	}
}

// TestSessionCoalescedOutputKeepsOrder floods the session with numbered lines
// and reads it through Next, which joins queued output. Every line must come
// out once and in order, the exit must come after the last line, and at least
// one event must be a join of several reads.
func TestSessionCoalescedOutputKeepsOrder(t *testing.T) {
	sh := requireSh(t)
	const n = 200000
	s, err := StartCmd(exec.Command(sh, "-c", "seq 1 200000"), 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop(time.Second)

	// seq writes one short line at a time, so each PTY read is only about 30
	// bytes. A reader that starts late lets the child finish and fill the
	// event buffer (64 events), so Next has many small events to join.
	time.Sleep(500 * time.Millisecond)

	var got []byte
	var maxEvent int
	var exited bool
	for !exited {
		ev, ok := s.Next()
		if !ok {
			t.Fatal("session closed before the exit event")
		}
		if ev.Exited {
			exited = true
			if ev.Code != 0 {
				t.Fatalf("exit code %d, want 0", ev.Code)
			}
			break
		}
		if len(ev.Data) > maxEvent {
			maxEvent = len(ev.Data)
		}
		if len(ev.Data) > maxCoalesce {
			t.Fatalf("event of %d bytes is over maxCoalesce (%d)", len(ev.Data), maxCoalesce)
		}
		got = append(got, ev.Data...)
	}

	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(got), "\r\n", "\n"), "\n"), "\n")
	if len(lines) != n {
		t.Fatalf("got %d lines, want %d", len(lines), n)
	}
	for i, l := range lines {
		if l != strconv.Itoa(i+1) {
			t.Fatalf("line %d is %q, want %d", i, l, i+1)
		}
	}
	if maxEvent <= 1024 { // one PTY read here is about 30 bytes
		t.Fatalf("largest event is %d bytes: queued output was not joined", maxEvent)
	}
}

// TestStopReturnsWhenEventsFull is the flood case: the child writes without
// end and nobody calls Next, so the events channel fills and the reader blocks
// on send. Stop must still return, reap the child and release every goroutine.
func TestStopReturnsWhenEventsFull(t *testing.T) {
	sh := requireSh(t)
	baseline := runtime.NumGoroutine()
	s, err := StartCmd(exec.Command(sh, "-c", "while :; do echo y; done"), 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond) // let the flood fill the 64-event buffer

	stopped := make(chan struct{})
	go func() {
		s.Stop(2 * time.Second)
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(8 * time.Second):
		t.Fatal("Stop did not return: the blocked reader kept the teardown waiting")
	}

	select {
	case <-s.done:
	default:
		t.Fatal("child not reaped after Stop")
	}
	if s.cmd.ProcessState == nil {
		t.Fatal("cmd.Wait did not return")
	}
	if _, err := s.Emulator().Write([]byte("x")); err == nil {
		t.Fatal("emulator still accepts writes after Stop: it was not closed")
	}
	deadline := time.Now().Add(3 * time.Second)
	for runtime.NumGoroutine() > baseline && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > baseline {
		buf := make([]byte, 1<<16)
		t.Fatalf("goroutines: %d, baseline %d\n%s", n, baseline, buf[:runtime.Stack(buf, true)])
	}
}
