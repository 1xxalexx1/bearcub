//go:build unix

package claudejson

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func fakeEnv(mode string) []string {
	return append(os.Environ(), "CLAUDEJSON_FAKE="+mode)
}

func startFake(t *testing.T, mode string) *Process {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := Start(context.Background(), exe, t.TempDir(), fakeEnv(mode), Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

// collect reads events until the channel closes or the timeout passes.
func collect(t *testing.T, p *Process) []Event {
	t.Helper()
	return collectUntil(t, p, func(Event) bool { return false })
}

// collectUntil reads events up to and including the first one for which stop
// returns true, or until the channel closes. It fails the test on timeout.
func collectUntil(t *testing.T, p *Process, stop func(Event) bool) []Event {
	t.Helper()
	var out []Event
	timeout := time.After(15 * time.Second)
	for {
		select {
		case ev, ok := <-p.Events():
			if !ok {
				return out
			}
			out = append(out, ev)
			if stop(ev) {
				return out
			}
		case <-timeout:
			t.Fatalf("timed out; events so far: %#v", out)
		}
	}
}

func TestProcessScriptedTurn(t *testing.T) {
	p := startFake(t, "basic")
	if err := p.SendUser("hi there\n\"quoted\""); err != nil {
		t.Fatal(err)
	}
	// The fake stays up until stdin closes, so stop reading at the Result.
	evs := collectUntil(t, p, func(ev Event) bool { _, ok := ev.(Result); return ok })

	// Same order and content as TestSequenceNoDuplicateText, plus the Result text
	// proving SendUser wrote the prompt intact.
	if len(evs) != 7 {
		t.Fatalf("got %d events: %#v", len(evs), evs)
	}
	if _, ok := evs[0].(Init); !ok {
		t.Errorf("event 0 = %T", evs[0])
	}
	var streamed strings.Builder
	for _, ev := range evs {
		if td, ok := ev.(TextDelta); ok {
			streamed.WriteString(td.Text)
		}
	}
	if streamed.String() != "Hello" {
		t.Errorf("streamed text = %q", streamed.String())
	}
	if tu, ok := evs[3].(ToolUse); !ok || tu.Name != "Bash" {
		t.Errorf("event 3 = %#v, want ToolUse", evs[3])
	}
	r, ok := evs[6].(Result)
	if !ok {
		t.Fatalf("last = %T", evs[6])
	}
	if r.Result != "got: hi there\n\"quoted\"" || r.TotalCostUSD != 0.25 {
		t.Errorf("result = %+v", r)
	}
	if got := textsOf(evs); !reflect.DeepEqual(got, []string{"Done."}) {
		t.Errorf("Text events = %q, want only the block that had no deltas", got)
	}
}

func textsOf(evs []Event) []string {
	var s []string
	for _, ev := range evs {
		if tx, ok := ev.(Text); ok {
			s = append(s, tx.Text)
		}
	}
	return s
}

func TestProcessCloseStopsStuckChild(t *testing.T) {
	p := startFake(t, "stuck")
	// Wait for init so the child is definitely running.
	if _, ok := <-p.Events(); !ok {
		t.Fatal("no init event")
	}
	start := time.Now()
	p.Close()
	elapsed := time.Since(start)
	select {
	case <-p.Done():
	default:
		t.Fatal("child still running after Close")
	}
	// 2s grace, then SIGTERM (ignored by the fake), 2s, then SIGKILL.
	if elapsed > 6*time.Second {
		t.Errorf("Close took %v, want about 4s", elapsed)
	}
	t.Logf("Close on a SIGTERM-ignoring child took %v", elapsed)
	p.Close() // second call is a no-op
}

func TestProcessStderrRingIsBounded(t *testing.T) {
	p := startFake(t, "stderr")
	collect(t, p)
	p.Close()
	s := p.Stderr()
	if len(s) > stderrMax {
		t.Errorf("stderr kept %d bytes, max %d", len(s), stderrMax)
	}
	// The 1 MB stderr is one line, so its head is cut mid-line: the tail keeps
	// no part of that line, only the "…" marker.
	if s != "…\n" {
		t.Errorf("stderr tail = %q, want the cut marker only", s[max(0, len(s)-40):])
	}
}

func TestProcessBigLineAndUnknownType(t *testing.T) {
	p := startFake(t, "mixed")
	evs := collect(t, p)
	p.Close()
	if len(evs) != 4 {
		t.Fatalf("got %d events: %#v", len(evs), evs)
	}
	raw, ok := evs[1].(Raw)
	if !ok || raw.Type != "rate_limit_event" {
		t.Errorf("event 1 = %#v, want Raw rate_limit_event", evs[1])
	}
	txt, ok := evs[2].(Text)
	if !ok || len(txt.Text) != 1<<20 {
		t.Errorf("event 2 text length = %d", len(txt.Text))
	}
	if _, ok := evs[3].(Result); !ok {
		t.Errorf("event 3 = %T", evs[3])
	}
}

func TestProcessInterruptSignalsGroup(t *testing.T) {
	p := startFake(t, "stuck")
	<-p.Events() // init
	if err := p.Interrupt(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("SIGINT did not reach the child group")
	}
}

func TestSendUserAfterCloseFails(t *testing.T) {
	p := startFake(t, "mixed")
	collect(t, p)
	p.Close()
	if err := p.SendUser("late"); err != ErrClosed {
		t.Errorf("SendUser after Close = %v, want ErrClosed", err)
	}
}

func TestBuildArgs(t *testing.T) {
	base := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--include-partial-messages"}
	cases := []struct {
		name string
		opts Options
		want []string
	}{
		{"defaults", Options{}, base},
		{"no partial", Options{DisablePartialMessages: true}, base[:6]},
		{"mode and model", Options{PermissionMode: "plan", Model: "sonnet"},
			append(append([]string{}, base...), "--permission-mode", "plan", "--model", "sonnet")},
		{"resume", Options{Resume: "abc"}, append(append([]string{}, base...), "--resume", "abc")},
		{"continue", Options{Continue: true}, append(append([]string{}, base...), "--continue")},
		{"prompts none", Options{PermissionPrompts: "none"}, append(append([]string{}, base...), "--permission-prompts", "none")},
	}
	for _, c := range cases {
		got, err := buildArgs(c.opts)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: args = %v, want %v", c.name, got, c.want)
		}
	}
	for _, bad := range []Options{
		{PermissionMode: "yolo"},
		{PermissionPrompts: "tty"},
		{Resume: "x", Continue: true},
		{Model: "--dangerously-skip-permissions"},
	} {
		if _, err := buildArgs(bad); err == nil {
			t.Errorf("buildArgs(%+v) accepted, want error", bad)
		}
	}
}
