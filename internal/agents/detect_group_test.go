//go:build unix

package agents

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

// processAlive reports whether pid is still running. A zombie counts as gone:
// it has exited and only waits for its parent to reap it.
func processAlive(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	if stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		return !strings.Contains(string(stat), ") Z ")
	}
	return true
}

// A version command that backgrounds a long sleep and never exits must not
// leave that sleep behind after the timeout. The fake binary is a shell script
// written by the test; no real agent runs.
func TestVersionTimeoutKillsWholeProcessGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "sleep.pid")
	script := filepath.Join(dir, "fakeagent")
	body := "#!/bin/sh\nsleep 30 &\necho $! > " + pidFile + "\nwait\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	d := Detector{
		Specs:    []Spec{{Name: "fake", Binary: script, VersionArgs: []string{"--version"}}},
		Timeout:  300 * time.Millisecond,
		LookPath: func(file string) (string, error) { return file, nil },
		Run:      runCommand,
	}
	start := time.Now()
	a := byName(t, d.Detect(context.Background()), "fake")
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout not enforced, took %s", elapsed)
	}
	if !strings.Contains(a.Err, "timed out") {
		t.Fatalf("want a timeout, got %+v", a)
	}

	// The script writes the pid of its sleep shortly after it starts.
	var pid int
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if b, err := os.ReadFile(pidFile); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && n > 0 {
				pid = n
				break
			}
		}
	}
	if pid == 0 {
		t.Fatal("the fake binary never wrote its child's pid")
	}
	// Whatever happens, the test does not leave the sleep running.
	t.Cleanup(func() {
		if processAlive(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	for deadline := time.Now().Add(3 * time.Second); processAlive(pid); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("background sleep %d survived the version timeout", pid)
		}
	}
}
