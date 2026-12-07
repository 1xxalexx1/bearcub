//go:build unix

package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// syncBuf collects the pty output; the reader goroutine writes and the test polls.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// buildBear builds the bearcub binary into a temp dir of the test.
func buildBear(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bearcub")
	out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v: %s", err, out)
	}
	return bin
}

// fakeHermes is a stand-in agent: it answers --version, and when started it
// records its own PID in $FAKE_PID_FILE and sleeps (exec, so the PID is the sleep's).
const fakeHermes = `#!/bin/sh
case "$1" in
  --version) echo "hermes fake 0.0"; exit 0 ;;
esac
echo $$ > "$FAKE_PID_FILE"
exec sleep 600
`

// fakeHermesIgnoringTERM is fakeHermes with SIGTERM ignored, so a quit that
// stops it waits out the stop grace period before SIGKILL. A test uses it to
// keep a quit in progress while it sends a second signal.
const fakeHermesIgnoringTERM = `#!/bin/sh
case "$1" in
  --version) echo "hermes fake 0.0"; exit 0 ;;
esac
trap '' TERM
echo $$ > "$FAKE_PID_FILE"
exec sleep 600
`

// startBear runs the built bearcub under a pty with a fake hermes on PATH and
// temp HOME and XDG dirs. It waits until the fake agent has started and
// returns the bearcub command, the pty master, the output and the agent's PID.
func startBear(t *testing.T) (*exec.Cmd, func(), *syncBuf, int, string) {
	t.Helper()
	return startBearWith(t, "", fakeHermes)
}

// startBearWith is startBear with the fake agent's script body given. When
// prelude is not empty, bearcub is started by "/bin/sh -c '<prelude>; exec bearcub'",
// so the prelude (for example `trap "" HUP`) sets the signal dispositions bearcub
// inherits. The PID returned is bearcub's: the shell execs it.
func startBearWith(t *testing.T, prelude, agentBody string) (*exec.Cmd, func(), *syncBuf, int, string) {
	t.Helper()
	bin := buildBear(t)
	root := t.TempDir()
	home := filepath.Join(root, "home")
	xdg := filepath.Join(root, "config")
	work := filepath.Join(root, "work")
	fakebin := filepath.Join(root, "fakebin")
	pidFile := filepath.Join(root, "hermes.pid")
	for _, d := range []string{home, xdg, work, fakebin} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(fakebin, "hermes"), []byte(agentBody), 0o755); err != nil {
		t.Fatal(err)
	}
	// The saved file is keyed by the directory bearcub runs in; use the same
	// spelling bearcub reports for it.
	work, err := filepath.EvalSymlinks(work)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", xdg) // this process reads the saved file with the same config dir

	cmd := exec.Command(bin)
	if prelude != "" {
		cmd = exec.Command("/bin/sh", "-c", prelude+`; exec "$0"`, bin)
	}
	cmd.Dir = work
	cmd.Env = []string{
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + xdg,
		"PATH=" + fakebin + ":/usr/bin:/bin",
		"TERM=xterm-256color",
		"FAKE_PID_FILE=" + pidFile,
	}
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		t.Fatal(err)
	}
	// The output is read through a non-blocking dup of the master. A blocked
	// read on a blocking *os.File would keep the master open after Close, and
	// then the terminal would never hang up. Closing both fds does hang it up.
	pollFd, err := syscall.Dup(int(ptmx.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.SetNonblock(pollFd, true); err != nil {
		t.Fatal(err)
	}
	reader := os.NewFile(uintptr(pollFd), "pty-reader")
	out := &syncBuf{}
	go func() { _, _ = io.Copy(out, reader) }()
	closeMaster := func() {
		_ = reader.Close()
		_ = ptmx.Close()
	}
	t.Cleanup(func() {
		closeMaster()
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill() // only the bearcub process this test started
		}
	})

	// The picker lists hermes once detection has run; enter starts it.
	waitFor(t, 15*time.Second, "picker shows hermes", func() bool { return strings.Contains(out.String(), "hermes") })
	if _, err := ptmx.Write([]byte("\r")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 15*time.Second, "fake hermes started", func() bool { _, err := os.Stat(pidFile); return err == nil })
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		t.Fatalf("pid file %q: %v", raw, err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) }) // our fake agent, by its recorded PID
	return cmd, closeMaster, out, pid, work
}

// waitFor polls cond until it holds or the time is up.
func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitExit waits for bearcub to exit and returns its exit code.

func waitExit(t *testing.T, cmd *exec.Cmd) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("bearcub did not exit")
	}
	return cmd.ProcessState.ExitCode()
}

// assertChildGone checks that the fake agent with the recorded PID is no longer alive.
func assertChildGone(t *testing.T, pid int) {
	t.Helper()
	waitFor(t, 5*time.Second, "fake hermes stopped", func() bool {
		return syscall.Kill(pid, 0) == syscall.ESRCH
	})
}

// assertLayoutSaved checks the workspace file for work holds the hermes pane.
func assertLayoutSaved(t *testing.T, work string) {
	t.Helper()
	file, err := workspace.DefaultPath(work)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Load(file, work)
	if err != nil || ws == nil {
		t.Fatalf("layout not saved to %s: %v", file, err)
	}
	if len(ws.Tabs) != 1 || ws.Tabs[0].Root == nil || ws.Tabs[0].Root.Agent != "hermes" {
		t.Fatalf("saved layout = %+v, want one hermes pane", ws.Tabs)
	}
}

// clearedTitle reports whether the output ends by clearing the window title
// (OSC 2 with an empty string, then BEL).
func clearedTitle(out string) bool {
	i := strings.LastIndex(out, "\x1b]2;")
	return i >= 0 && strings.HasPrefix(out[i:], "\x1b]2;\x07")
}

func TestSigtermSavesLayoutStopsAgentAndExits143(t *testing.T) {
	cmd, closeMaster, out, pid, work := startBear(t)
	defer closeMaster()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := waitExit(t, cmd); code != 143 {
		t.Fatalf("exit code = %d, want 143 (128+SIGTERM); output tail %q", code, tail(out.String()))
	}
	assertLayoutSaved(t, work)
	assertChildGone(t, pid)
	if !clearedTitle(out.String()) {
		t.Fatalf("window title not cleared on SIGTERM; output tail %q", tail(out.String()))
	}
}

func TestSighupSavesLayoutStopsAgentAndExits129(t *testing.T) {
	cmd, closeMaster, out, pid, work := startBear(t)
	// Closing the pty master hangs up the terminal: the kernel sends SIGHUP
	// to bearcub, the session leader.
	closeMaster()
	if code := waitExit(t, cmd); code != 129 {
		t.Fatalf("exit code = %d, want 129 (128+SIGHUP); output tail %q", code, tail(out.String()))
	}
	assertLayoutSaved(t, work)
	assertChildGone(t, pid)
}

// tail returns the last 300 bytes of s, for failure messages.
func tail(s string) string {
	if len(s) > 300 {
		return s[len(s)-300:]
	}
	return s
}

// TestSigtermThenSigintIsASecondTermSignal: while a SIGTERM quit is running, a
// SIGINT is a second term signal. It writes the layout at once and exits 130.
// Without that, Bubble Tea would take the SIGINT as an interrupt and exit 1
// without saving.
func TestSigtermThenSigintIsASecondTermSignal(t *testing.T) {
	cmd, closeMaster, out, _, work := startBearWith(t, "", fakeHermesIgnoringTERM)
	defer closeMaster()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	// Send SIGINT only once the quit has begun. The save comes first in the
	// quit, so the file appearing shows it has; the agent ignores SIGTERM, so
	// the quit is still waiting for its stop grace period.
	file, err := workspace.DefaultPath(work)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 15*time.Second, "the SIGTERM quit to save the layout", func() bool { _, err := os.Stat(file); return err == nil })
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if code := waitExit(t, cmd); code != 130 {
		t.Fatalf("exit code = %d, want 130 (128+SIGINT); output tail %q", code, tail(out.String()))
	}
	assertLayoutSaved(t, work)
}

// TestSigintAloneStaysAnInterrupt: with no term quit in progress, SIGINT is
// still Bubble Tea's interrupt: exit 1 with the error, as before.
func TestSigintAloneStaysAnInterrupt(t *testing.T) {
	cmd, closeMaster, out, _, _ := startBearWith(t, "", fakeHermes)
	defer closeMaster()
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if code := waitExit(t, cmd); code != 1 {
		t.Fatalf("exit code = %d, want 1; output tail %q", code, tail(out.String()))
	}
}

// TestSighupIgnoredByParentSurvives: a parent that ignores SIGHUP (nohup, or
// `trap "" HUP`) passes that on to bearcub. bearcub must not un-ignore it: a
// hangup leaves it running, and only the later SIGTERM ends it.
func TestSighupIgnoredByParentSurvives(t *testing.T) {
	cmd, closeMaster, out, pid, _ := startBearWith(t, `trap "" HUP`, fakeHermes)
	defer closeMaster()
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	select {
	case <-exited:
		t.Fatalf("bearcub exited on SIGHUP although its parent ignores it; output tail %q", tail(out.String()))
	case <-time.After(1500 * time.Millisecond):
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(20 * time.Second):
		t.Fatal("bearcub did not exit on SIGTERM")
	}
	if code := cmd.ProcessState.ExitCode(); code != 143 {
		t.Fatalf("exit code = %d, want 143 (128+SIGTERM)", code)
	}
	assertChildGone(t, pid)
}
