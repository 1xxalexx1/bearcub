//go:build unix

package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestPromptStreamsEventsThenPermissionThenEndTurn(t *testing.T) {
	ctx := testCtx(t)
	c, fa := newPair(t)

	type result struct {
		stop StopReason
		err  error
	}
	done := make(chan result, 1)
	go func() {
		s, err := c.Prompt(ctx, "sess-1", "hello")
		done <- result{s, err}
	}()

	req := fa.recv()
	if req.Method != "session/prompt" {
		t.Fatalf("method = %q, want session/prompt", req.Method)
	}
	var p struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		t.Fatal(err)
	}
	if p.SessionID != "sess-1" || len(p.Prompt) != 1 || p.Prompt[0].Type != "text" || p.Prompt[0].Text != "hello" {
		t.Fatalf("bad prompt params: %+v", p)
	}

	for _, txt := range []string{"one", "two", "three"} {
		fa.notify("session/update", map[string]any{
			"sessionId": "sess-1",
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": txt},
			},
		})
	}
	fa.request(rawID(100), "session/request_permission", map[string]any{
		"sessionId": "sess-1",
		"toolCall":  map[string]any{"toolCallId": "tc-1", "title": "Run ls", "kind": "execute", "status": "pending"},
		"options": []map[string]any{
			{"optionId": "allow-once", "name": "Allow once", "kind": "allow_once"},
			{"optionId": "reject-once", "name": "Reject", "kind": "reject_once"},
		},
	})

	for _, want := range []string{"one", "two", "three"} {
		su, ok := nextEvent(t, c).(SessionUpdate)
		if !ok {
			t.Fatalf("expected SessionUpdate for %q", want)
		}
		if su.SessionID != "sess-1" || su.Update.Kind != UpdateAgentMessageChunk || su.Update.Text != want {
			t.Fatalf("got %+v, want text %q", su, want)
		}
	}

	pr, ok := nextEvent(t, c).(PermissionRequest)
	if !ok {
		t.Fatal("expected PermissionRequest after the three chunks")
	}
	if pr.ToolCall.ID != "tc-1" || pr.ToolCall.Title != "Run ls" || len(pr.Options) != 2 {
		t.Fatalf("bad permission request: %+v", pr)
	}
	if err := pr.Respond("allow-once"); err != nil {
		t.Fatalf("Respond: %v", err)
	}
	if err := pr.Respond("allow-once"); !errors.Is(err, ErrAlreadyAnswered) {
		t.Fatalf("second Respond err = %v, want ErrAlreadyAnswered", err)
	}

	resp := fa.recv()
	if string(resp.ID) != "100" || resp.Error != nil {
		t.Fatalf("permission response id/err = %s / %v", resp.ID, resp.Error)
	}
	var outcome struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	if err := json.Unmarshal(resp.Result, &outcome); err != nil {
		t.Fatal(err)
	}
	if outcome.Outcome.Outcome != "selected" || outcome.Outcome.OptionID != "allow-once" {
		t.Fatalf("outcome = %+v", outcome)
	}

	fa.reply(req.ID, map[string]any{"stopReason": "end_turn"})
	select {
	case r := <-done:
		if r.err != nil || r.stop != StopEndTurn {
			t.Fatalf("Prompt = %q, %v; want end_turn", r.stop, r.err)
		}
	case <-ctx.Done():
		t.Fatal("Prompt did not return")
	}
}

func TestErrorResponseIsRPCError(t *testing.T) {
	ctx := testCtx(t)
	c, fa := newPair(t)
	errc := make(chan error, 1)
	go func() { errc <- c.SetMode(ctx, "s", "nope") }()

	req := fa.recv()
	fa.replyError(req.ID, -32602, "unknown mode")

	err := <-errc
	var rpc *RPCError
	if !errors.As(err, &rpc) {
		t.Fatalf("err = %v (%T), want *RPCError", err, err)
	}
	if rpc.Code != -32602 || rpc.Message != "unknown mode" {
		t.Fatalf("rpc = %+v", rpc)
	}
}

func TestCallHonoursContextCancel(t *testing.T) {
	c, fa := newPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		var res any
		errc <- c.Call(ctx, "slow/method", nil, &res)
	}()

	fa.recv() // request is on the wire; the agent never answers
	cancel()

	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Call did not return after cancel")
	}

	c.pmu.Lock()
	n := len(c.pending)
	c.pmu.Unlock()
	if n != 0 {
		t.Fatalf("pending map has %d entries after cancel, want 0", n)
	}
}

func TestUnknownUpdateKindPassesThroughRaw(t *testing.T) {
	c, fa := newPair(t)
	fa.notify("session/update", map[string]any{
		"sessionId": "s",
		"update": map[string]any{
			"sessionUpdate": "some_future_kind",
			"payload":       map[string]any{"x": 1},
		},
	})

	su, ok := nextEvent(t, c).(SessionUpdate)
	if !ok {
		t.Fatal("expected SessionUpdate")
	}
	if su.Update.Kind != "some_future_kind" {
		t.Fatalf("Kind = %q", su.Update.Kind)
	}
	var raw struct {
		Payload struct {
			X int `json:"x"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(su.Update.Raw, &raw); err != nil || raw.Payload.X != 1 {
		t.Fatalf("Raw not preserved: %s (%v)", su.Update.Raw, err)
	}
}

func TestUsageUpdateIsRawNotError(t *testing.T) {
	c, fa := newPair(t)
	fa.notify("session/update", map[string]any{
		"sessionId": "s",
		"update":    map[string]any{"sessionUpdate": "usage_update", "used": 0, "size": 400000},
	})
	su := nextEvent(t, c).(SessionUpdate)
	if su.Update.Kind != "usage_update" {
		t.Fatalf("Kind = %q", su.Update.Kind)
	}
}

func TestUnknownAgentRequestGetsMethodNotFound(t *testing.T) {
	c, fa := newPair(t)
	fa.request(rawID("req-7"), "fs/read_text_file", map[string]any{"sessionId": "s", "path": "/x"})

	resp := fa.recv()
	if string(resp.ID) != `"req-7"` {
		t.Fatalf("id = %s, want the string id echoed", resp.ID)
	}
	if resp.Error == nil || resp.Error.Code != -32601 {
		t.Fatalf("error = %+v, want code -32601", resp.Error)
	}

	// The connection must still work after the unknown request.
	fa.notify("session/update", map[string]any{"sessionId": "s", "update": map[string]any{"sessionUpdate": "plan", "entries": []any{}}})
	if _, ok := nextEvent(t, c).(SessionUpdate); !ok {
		t.Fatal("connection stopped after unknown request")
	}
}

func TestBlankAndNonJSONLinesAreSkipped(t *testing.T) {
	c, fa := newPair(t)
	fa.writeRaw("\n\n   \nthis is not json\n")
	fa.notify("session/update", map[string]any{"sessionId": "s", "update": map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "ask"}})

	su := nextEvent(t, c).(SessionUpdate)
	if su.Update.Kind != UpdateCurrentMode || su.Update.ModeID != "ask" {
		t.Fatalf("got %+v", su.Update)
	}
}

func TestReaderHandlesOneMegabyteLine(t *testing.T) {
	c, fa := newPair(t)
	big := strings.Repeat("a", 1<<20)
	fa.notify("session/update", map[string]any{
		"sessionId": "s",
		"update": map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": big},
		},
	})
	su := nextEvent(t, c).(SessionUpdate)
	if len(su.Update.Text) != 1<<20 || su.Update.Text != big {
		t.Fatalf("text length = %d, want %d", len(su.Update.Text), 1<<20)
	}
}

func TestSlowConsumerDoesNotBlockCalls(t *testing.T) {
	ctx := testCtx(t)
	c, fa := newPair(t)
	const n = 2000
	for i := 0; i < n; i++ {
		fa.notify("session/update", map[string]any{"sessionId": "s", "update": map[string]any{"sessionUpdate": "plan", "entries": []any{}}})
	}
	errc := make(chan error, 1)
	go func() {
		var res struct {
			OK bool `json:"ok"`
		}
		errc <- c.Call(ctx, "ping", nil, &res)
	}()
	req := fa.recv()
	fa.reply(req.ID, map[string]any{"ok": true})
	if err := <-errc; err != nil {
		t.Fatalf("Call while %d events were unread: %v", n, err)
	}
	for i := 0; i < n; i++ {
		if _, ok := nextEvent(t, c).(SessionUpdate); !ok {
			t.Fatalf("event %d missing", i)
		}
	}
}

func TestPendingCallsFailWhenStreamCloses(t *testing.T) {
	c, fa := newPair(t)
	errc := make(chan error, 1)
	go func() { errc <- c.Call(context.Background(), "hang", nil, nil) }()
	fa.recv()
	fa.out.(io.Closer).Close() // agent exits: client reader sees EOF
	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("Call returned nil after the stream closed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pending Call hung after the stream closed")
	}
	<-c.Done()
}

// A Start's end is queued by the reader behind the updates read before the
// response line. A consumer that is slow to take events still sees every
// update first and the TurnEnd last.
func TestStartEndFollowsUpdatesWithSlowConsumer(t *testing.T) {
	c, fa := newPair(t)
	c.StartPrompt("sess-1", []ContentBlock{TextBlock("hello")})
	req := fa.recv()
	const n = 300
	for i := 0; i < n; i++ {
		fa.notify("session/update", map[string]any{
			"sessionId": "sess-1",
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": fmt.Sprint(i)},
			},
		})
	}
	fa.reply(req.ID, map[string]any{"stopReason": "end_turn"})

	got := 0
	for {
		ev := nextEvent(t, c)
		time.Sleep(time.Millisecond) // the slow consumer
		switch e := ev.(type) {
		case SessionUpdate:
			if e.Update.Text != fmt.Sprint(got) {
				t.Fatalf("update %d carries %q", got, e.Update.Text)
			}
			got++
		case TurnEnd:
			if got != n {
				t.Fatalf("TurnEnd after %d of %d updates", got, n)
			}
			if e.Err != nil || e.Stop != StopEndTurn || e.SessionID != "sess-1" {
				t.Fatalf("TurnEnd = %+v", e)
			}
			return
		default:
			t.Fatalf("unexpected event %T", ev)
		}
	}
}

// When the agent dies mid-turn, the turn ends with an error after the text that
// did arrive, and the events channel then closes.
func TestStartEndsWithErrorWhenStreamCloses(t *testing.T) {
	c, fa := newPair(t)
	c.StartPrompt("sess-1", []ContentBlock{TextBlock("hello")})
	fa.recv()
	fa.notify("session/update", map[string]any{
		"sessionId": "sess-1",
		"update": map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "partial"},
		},
	})
	fa.out.(io.Closer).Close()

	if _, ok := nextEvent(t, c).(SessionUpdate); !ok {
		t.Fatal("the update read before the stream closed was lost")
	}
	end, ok := nextEvent(t, c).(TurnEnd)
	if !ok || end.Err == nil {
		t.Fatalf("turn after the agent died = %#v, want a TurnEnd with an error", end)
	}
	select {
	case _, ok := <-c.Events():
		if ok {
			t.Fatal("events continued after the turn ended")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("events did not close after the stream ended")
	}
}

// Close ends a turn in flight: the events channel closes promptly. The TurnEnd
// is queued by Close, but Close also stops delivery, so it may not be taken.
// Whatever arrives is an error, never a stop reason.
func TestCloseEndsStartedPromptPromptly(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	w := &sigWriter{first: make(chan struct{}, 1)}
	c := NewConn(pr, w)
	c.Start("session/prompt", map[string]any{"sessionId": "sess-1"}, turnEnd)
	select {
	case <-w.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the prompt was never written")
	}
	c.Close()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-c.Events():
			if !ok {
				return
			}
			if end, isEnd := ev.(TurnEnd); isEnd && end.Err == nil {
				t.Fatalf("turn ended without an error after Close: %+v", end)
			}
		case <-deadline:
			t.Fatal("events did not close after Close")
		}
	}
}

// Starts that end in every way (answered, failed on send, cut off by Close)
// leave no goroutines behind once the connection is closed.
func TestConnLeavesNoGoroutines(t *testing.T) {
	before := settledGoroutines()
	for i := 0; i < 20; i++ {
		pr, pw := io.Pipe() // agent -> client
		out := &memWriter{}
		c := NewConn(pr, out)
		c.Start("session/prompt", map[string]any{"sessionId": "sess-1"}, turnEnd)
		if i%2 == 0 {
			// Each iteration is a fresh Conn, so the prompt is request 1.
			io.WriteString(pw, `{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`+"\n")
		} else {
			c.Close() // cut off in flight
		}
		for {
			ev, ok := <-c.Events()
			if !ok {
				break
			}
			if _, isEnd := ev.(TurnEnd); isEnd {
				break
			}
		}
		c.Close()
		pw.Close()
	}
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		buf := make([]byte, 1<<16)
		t.Fatalf("goroutines: %d before, %d after\n%s", before, n, buf[:runtime.Stack(buf, true)])
	}
}

// memWriter is a client->agent writer that never blocks and is an io.Closer.
type memWriter struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	closed bool
}

func (w *memWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *memWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	return nil
}

// turnEnd is the end func the prompt Start calls use in these tests.
func turnEnd(res json.RawMessage, err error) Event {
	return TurnEnd{Err: err}
}

// settledGoroutines returns the goroutine count once it stops changing, so
// goroutines of earlier tests that are still exiting are not counted.
func settledGoroutines() int {
	prev := -1
	for i := 0; i < 100; i++ {
		n := runtime.NumGoroutine()
		if n == prev {
			return n
		}
		prev = n
		time.Sleep(10 * time.Millisecond)
	}
	return prev
}

// sigWriter takes writes like a pipe to a child that never answers, and
// signals the first one. It is not an io.Closer, so only Conn.Close can stop
// the wait.
type sigWriter struct{ first chan struct{} }

func (w *sigWriter) Write(p []byte) (int, error) {
	select {
	case w.first <- struct{}{}:
	default:
	}
	return len(p), nil
}

// Close fails a pending call at once; the call does not wait for the reader.
func TestCloseFailsPendingCallsPromptly(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	w := &sigWriter{first: make(chan struct{}, 1)}
	c := NewConn(pr, w)
	errc := make(chan error, 1)
	go func() { errc <- c.Call(context.Background(), "hang", nil, nil) }()
	select {
	case <-w.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the request was never written")
	}
	c.Close()
	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("Call returned nil after Close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pending Call hung after Close")
	}
	// A call made after Close fails at once too.
	if err := c.Call(context.Background(), "later", nil, nil); err == nil {
		t.Fatal("Call after Close succeeded")
	}
}

// A vibe retry notice (`_session/retrying`) becomes a Retrying event with its
// session, and its category and detail are sanitized.
func TestRetryingNoticeBecomesEvent(t *testing.T) {
	c, fa := newPair(t)
	fa.notify("_session/retrying", map[string]any{"sessionId": "s", "category": "rate_limited", "detail": "HTTP 429"})
	got, ok := nextEvent(t, c).(Retrying)
	if !ok {
		t.Fatalf("event is not a Retrying")
	}
	if got.SessionID != "s" || got.Category != "rate_limited" || got.Detail != "HTTP 429" {
		t.Fatalf("got %+v", got)
	}
}

// An unknown category is kept as text (the UI humanises it), and a hostile
// detail is stripped of escapes, line breaks and bidi controls, then cut to 40 runes.
func TestRetryingFieldsAreSanitized(t *testing.T) {
	c, fa := newPair(t)
	hostile := "\x1b]0;pwned\x07‮\nHTTP 429 sk-abcdefghijklmnop1234 " + strings.Repeat("y", 80)
	fa.notify("_session/retrying", map[string]any{"sessionId": "s", "category": "new_kind", "detail": hostile})
	got := nextEvent(t, c).(Retrying)
	if got.Category != "new_kind" {
		t.Fatalf("category = %q", got.Category)
	}
	if strings.ContainsAny(got.Detail, "\x1b\a\n‮") || strings.Contains(got.Detail, "pwned") {
		t.Fatalf("detail not sanitized: %q", got.Detail)
	}
	if strings.Contains(got.Detail, "abcdefghijklmnop") {
		t.Fatalf("detail shows a token body: %q", got.Detail)
	}
	if n := utf8.RuneCountInString(got.Detail); n > 40 {
		t.Fatalf("detail is %d runes, want at most 40", n)
	}
}

// A retry notice with no sessionId cannot be matched to a session, so it is
// dropped. The next event still comes through, and another ext method stays a Notification.
func TestRetryingWithoutSessionIsDroppedAndOtherExtStaysNotification(t *testing.T) {
	c, fa := newPair(t)
	fa.notify("_session/retrying", map[string]any{"category": "rate_limited", "detail": "HTTP 429"})
	fa.notify("_config/changed", map[string]any{})
	if _, ok := nextEvent(t, c).(Notification); !ok {
		t.Fatalf("the retry without a session must be dropped, and _config/changed must stay a Notification")
	}
}

// The retry category is redacted like the detail: a token shape in it is masked
// before it reaches the chat pane or the history.
func TestRetryingCategoryIsRedacted(t *testing.T) {
	c, fa := newPair(t)
	fa.notify("_session/retrying", map[string]any{"sessionId": "s", "category": "rate_limited sk-abcdefghijklmnop1234", "detail": "HTTP 429"})
	got := nextEvent(t, c).(Retrying)
	if strings.Contains(got.Category, "abcdefghijklmnop") {
		t.Fatalf("category shows a token body: %q", got.Category)
	}
	if got.Category == "" {
		t.Fatal("category was dropped, want it masked")
	}
}
