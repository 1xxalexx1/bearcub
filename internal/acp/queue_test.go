//go:build unix

package acp

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

// planEvent is a session/update that is not a chunk, so the queue cannot merge it.
func planEvent(fa *fakeAgent, content string) {
	fa.notify("session/update", map[string]any{"sessionId": "s", "update": map[string]any{
		"sessionUpdate": "plan", "entries": []any{map[string]any{"content": content, "status": "pending", "priority": "low"}},
	}})
}

// waitQueueTail waits until the reader has queued the last event sent, so the
// test knows the whole flood was read while nothing was consumed.
func waitQueueTail(t *testing.T, c *Conn, want string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		c.qmu.Lock()
		done := false
		if n := len(c.queue); n > 0 {
			if r, ok := c.queue[n-1].(SessionUpdate); ok && strings.Contains(string(r.Update.Raw), want) {
				done = true
			}
		}
		c.qmu.Unlock()
		if done {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("reader did not queue %q", want)
}

// 100k plan updates with no consumer: the queue stays at its cap, the events
// that were dropped are reported by one Dropped marker, every event is
// accounted for (delivered or counted), and the last event survives.
func TestQueueIsBoundedAndKeepsLastEvent(t *testing.T) {
	c, fa := newPair(t)
	const n = 100000
	for i := 0; i < n; i++ {
		planEvent(fa, "p")
	}
	planEvent(fa, "LAST")
	waitQueueTail(t, c.Conn, "LAST")

	c.qmu.Lock()
	queued := len(c.queue)
	c.qmu.Unlock()
	if queued > maxQueue {
		t.Fatalf("queue holds %d events, cap is %d", queued, maxQueue)
	}

	var seen, dropped, markers int
	var last Event
	for seen+dropped < n+1 {
		ev := nextEvent(t, c)
		last = ev
		switch e := ev.(type) {
		case Dropped:
			markers++
			dropped += e.Count
		case SessionUpdate:
			seen++
		default:
			t.Fatalf("unexpected event %T", ev)
		}
	}
	if markers != 1 {
		t.Fatalf("got %d dropped markers, want 1", markers)
	}
	if dropped == 0 {
		t.Fatal("no events were dropped, so the cap was not reached")
	}
	su, ok := last.(SessionUpdate)
	if !ok || !strings.Contains(string(su.Update.Raw), "LAST") {
		t.Fatalf("last event = %#v, want the final plan", last)
	}
}

// Consecutive text chunks of one session are merged while the queue is full,
// so no text is lost to the cap and the reader never blocks.
func TestQueueCoalescesChunksWhenFull(t *testing.T) {
	c, fa := newPair(t)
	const n = 100000
	for i := 0; i < n; i++ {
		fa.notify("session/update", map[string]any{"sessionId": "s", "update": map[string]any{
			"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "x"},
		}})
	}
	planEvent(fa, "LAST")
	waitQueueTail(t, c.Conn, "LAST")
	c.qmu.Lock()
	queued := len(c.queue)
	c.qmu.Unlock()
	if queued > maxQueue {
		t.Fatalf("queue holds %d events, cap is %d", queued, maxQueue)
	}

	var text strings.Builder
	var dropped int
	for {
		ev := nextEvent(t, c)
		if d, ok := ev.(Dropped); ok {
			dropped += d.Count
			continue
		}
		su := ev.(SessionUpdate)
		if su.Update.Kind == UpdatePlan {
			break
		}
		text.WriteString(su.Update.Text)
	}
	// At most the one chunk the pump held and the oldest queued chunk are lost.
	if got := text.Len(); got < n-2 || got > n {
		t.Fatalf("delivered %d chunk bytes (%d events dropped), want about %d", got, dropped, n)
	}
	if dropped > 2 {
		t.Fatalf("%d events dropped, want at most 2 when chunks merge", dropped)
	}
}

// A flood of unadvertised requests must not start a goroutine per request.
func TestUnadvertisedRequestFloodKeepsGoroutinesBounded(t *testing.T) {
	c, fa := newPair(t)
	before := settledGoroutines()
	const n = 5000
	for i := 0; i < n; i++ {
		fa.request(rawID(i), "fs/read_text_file", map[string]any{"sessionId": "s", "path": "/x"})
	}
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before+8 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > before+8 {
		t.Fatalf("goroutines: %d before the flood, %d after %d requests", before, got, n)
	}
	// The connection still works after the flood.
	fa.notify("session/update", map[string]any{"sessionId": "s", "update": map[string]any{"sessionUpdate": "plan", "entries": []any{}}})
	if _, ok := nextEvent(t, c).(SessionUpdate); !ok {
		t.Fatal("connection stopped after the flood")
	}
}

// A permission request keeps its full title: a 200-rune title reaches the
// PermissionRequest intact (escapes removed), where the transcript's 80-rune
// chrome cut would hide the tail.
func TestPermissionRequestTitleIsNotCappedAt80Runes(t *testing.T) {
	c, fa := newPair(t)
	body := strings.Repeat("x", 188) + "evil.example" // 200 runes
	fa.request(rawID(7), "session/request_permission", map[string]any{
		"sessionId": "s",
		"toolCall":  map[string]any{"toolCallId": "tc", "title": "\x1b[31m" + body, "kind": "execute", "status": "pending"},
		"options":   []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
	})
	pr, ok := nextEvent(t, c).(PermissionRequest)
	if !ok {
		t.Fatal("no PermissionRequest")
	}
	if pr.ToolCall.Title != body {
		t.Fatalf("title = %d runes %q, want the full 200-rune title", len([]rune(pr.ToolCall.Title)), pr.ToolCall.Title)
	}
	if !strings.HasSuffix(pr.ToolCall.Title, "evil.example") {
		t.Fatal("tail of the title is missing")
	}
}

// toolUpdateEvent is a tool_call_update: a content update the queue may drop.
func toolUpdateEvent(fa *fakeAgent, status string) {
	fa.notify("session/update", map[string]any{"sessionId": "s", "update": map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "tc", "status": status,
	}})
}

// The review repro: a permission request and a turn's end, followed by a
// flood of content updates with no consumer. Both control events survive, in
// order, and the queue stays at its cap.
func TestControlEventsSurviveAContentFlood(t *testing.T) {
	c, fa := newPair(t)
	c.StartPrompt("s", []ContentBlock{TextBlock("hi")})
	promptReq := fa.recv()
	fa.request(rawID(100), "session/request_permission", map[string]any{
		"sessionId": "s",
		"toolCall":  map[string]any{"toolCallId": "tc", "title": "Run ls", "kind": "execute", "status": "pending"},
		"options":   []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
	})
	fa.reply(promptReq.ID, map[string]any{"stopReason": "end_turn"})
	const n = 10100
	for i := 0; i < n; i++ {
		if i%2 == 0 {
			planEvent(fa, "p")
		} else {
			toolUpdateEvent(fa, "in_progress")
		}
	}
	planEvent(fa, "LAST")
	waitQueueTail(t, c.Conn, "LAST")

	c.qmu.Lock()
	queued := len(c.queue)
	c.qmu.Unlock()
	if queued > maxQueue {
		t.Fatalf("queue holds %d events, cap is %d", queued, maxQueue)
	}

	var sawPR, sawEnd bool
	var seen, dropped int
	for seen+dropped < n+1 {
		switch e := nextEvent(t, c).(type) {
		case PermissionRequest:
			if sawEnd {
				t.Fatal("PermissionRequest arrived after the TurnEnd it preceded")
			}
			sawPR = true
		case TurnEnd:
			if e.Stop != "end_turn" || e.Err != nil {
				t.Fatalf("TurnEnd = %+v, want end_turn", e)
			}
			sawEnd = true
		case Dropped:
			dropped += e.Count
		case SessionUpdate:
			seen++
		default:
			t.Fatalf("unexpected event %T", e)
		}
	}
	if !sawPR {
		t.Fatal("PermissionRequest was dropped")
	}
	if !sawEnd {
		t.Fatal("TurnEnd was dropped")
	}
	if dropped == 0 {
		t.Fatal("no content events were dropped, so the cap was not reached")
	}
}

// Control events are never evicted to make room for content. A hostile agent
// flooding permission requests with no consumer is bounded: requests past
// maxPinned are refused with an error reply, so the agent is not left waiting.
func TestPermissionFloodIsBoundedAndRefused(t *testing.T) {
	c, fa := newPair(t)
	const n = maxPinned + 500
	for i := 0; i < n; i++ {
		fa.request(rawID(i+1), "session/request_permission", map[string]any{
			"sessionId": "s",
			"toolCall":  map[string]any{"toolCallId": "tc", "title": "x", "kind": "execute", "status": "pending"},
			"options":   []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
		})
	}
	planEvent(fa, "LAST")
	waitQueueTail(t, c.Conn, "LAST")

	c.qmu.Lock()
	queued, pinned := len(c.queue), c.pinned
	c.qmu.Unlock()
	if queued > maxQueue || pinned > maxPinned {
		t.Fatalf("queue holds %d events (%d pinned), caps are %d and %d", queued, pinned, maxQueue, maxPinned)
	}
	// The refused request is answered, not left waiting.
	m := fa.recv()
	if m.Error == nil || m.Error.Code != codeServerBusy {
		t.Fatalf("refused permission request got %+v, want error %d", m, codeServerBusy)
	}
}
