//go:build unix

package claudejson

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// startFakeWithPidfile starts the fake in mode and returns the pid a
// grandchild writes to the pidfile. The test kills that pid on cleanup.
func startFakeWithPidfile(t *testing.T, mode string) (*Process, int) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pidfile := filepath.Join(t.TempDir(), "pid")
	env := append(fakeEnv(mode), "CLAUDEJSON_PIDFILE="+pidfile)
	p, err := Start(context.Background(), exe, t.TempDir(), env, Options{})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if b, err := os.ReadFile(pidfile); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && n > 0 {
				t.Cleanup(func() { _ = syscall.Kill(n, syscall.SIGKILL) })
				t.Cleanup(p.Close)
				return p, n
			}
		}
		if time.Now().After(deadline) {
			p.Close()
			t.Fatal("grandchild did not write its pid")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Close must return when the child ignores stdin EOF and SIGTERM and a
// grandchild in its own session holds the pipes.
func TestCloseReturnsWhenGrandchildHoldsPipes(t *testing.T) {
	p, _ := startFakeWithPidfile(t, "orphan-hang")
	<-p.Events() // init, so the child is up
	done := make(chan struct{})
	start := time.Now()
	go func() {
		p.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return within 10s while a grandchild held the pipes")
	}
	if d := time.Since(start); d > 6*time.Second {
		t.Fatalf("Close took %s, want under 6s", d)
	}
}

// The child exits but a grandchild keeps stdout open. The event stream must
// still close instead of waiting for the grandchild.
func TestChildExitClosesEventStreamWhenGrandchildHoldsStdout(t *testing.T) {
	p, _ := startFakeWithPidfile(t, "orphan-exit")
	done := make(chan []Event, 1)
	go func() { done <- collect(t, p) }()
	select {
	case evs := <-done:
		if len(evs) != 1 {
			t.Fatalf("events = %#v, want only the init", evs)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("event stream did not end after the child exited")
	}
}

// A control_request must be answered on stdin. bearcub handles no control
// requests, so the answer is an error response with the same request_id.
func TestControlRequestIsAnsweredWithError(t *testing.T) {
	p := startFake(t, "control")
	evs := collectUntil(t, p, func(ev Event) bool {
		r, ok := ev.(Raw)
		return ok && r.Type == "fake_stdin"
	})
	var echo struct {
		Line string `json:"line"`
	}
	last, ok := evs[len(evs)-1].(Raw)
	if !ok || json.Unmarshal(last.Line, &echo) != nil {
		t.Fatalf("no echo of stdin in %#v", evs)
	}
	var resp struct {
		Type     string `json:"type"`
		Response struct {
			Subtype   string `json:"subtype"`
			RequestID string `json:"request_id"`
			Error     string `json:"error"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(echo.Line), &resp); err != nil {
		t.Fatalf("stdin line %q is not JSON: %v", echo.Line, err)
	}
	if resp.Type != "control_response" || resp.Response.Subtype != "error" || resp.Response.RequestID != "req-1" {
		t.Fatalf("control answer = %s, want an error control_response for req-1", echo.Line)
	}
	if !strings.Contains(resp.Response.Error, "does not handle control requests") {
		t.Fatalf("error = %q", resp.Response.Error)
	}
}
