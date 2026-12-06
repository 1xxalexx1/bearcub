//go:build unix

package acp

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// waitPidFile waits for a grandchild to record its pid in path, and registers
// a cleanup that kills it: the test owns every process it starts.
func waitPidFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if b, err := os.ReadFile(path); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && n > 0 {
				t.Cleanup(func() { _ = syscall.Kill(n, syscall.SIGKILL) })
				return n
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("grandchild did not write its pid")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A grandchild in its own session inherits the child's stdout and stderr, so
// it is outside the process group Close signals. Close must still return.
func TestCloseReturnsWhenGrandchildHoldsPipes(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "pid")
	script := "setsid sleep 30 & echo $! > " + pidfile + "; exec sleep 30"
	c, err := Start(context.Background(), "/bin/sh", []string{"-c", script}, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	waitPidFile(t, pidfile)

	done := make(chan struct{})
	start := time.Now()
	go func() {
		c.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return within 10s while a grandchild held the pipes")
	}
	if d := time.Since(start); d > 6*time.Second {
		t.Fatalf("Close took %s, want under 6s (2s grace, 2s kill grace)", d)
	}
}

// The child exits, but a grandchild keeps stdout open. The stream must still
// end, and a pending prompt must end with an "agent exited" error, instead of
// waiting for the grandchild forever.
func TestChildExitEndsTurnWhenGrandchildHoldsStdout(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "pid")
	script := "read line; setsid sleep 30 & echo $! > " + pidfile + "; exit 0"
	c, err := Start(context.Background(), "/bin/sh", []string{"-c", script}, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.StartPrompt("sess-1", []ContentBlock{TextBlock("hi")})
	waitPidFile(t, pidfile)

	for {
		ev := nextEvent(t, c)
		te, ok := ev.(TurnEnd)
		if !ok {
			continue
		}
		if te.Err == nil || !strings.Contains(te.Err.Error(), "agent exited") {
			t.Fatalf("turn end err = %v, want an \"agent exited\" error", te.Err)
		}
		break
	}
	select {
	case <-c.Done():
	case <-time.After(time.Second):
		t.Fatal("reader still running")
	}
}
