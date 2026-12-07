//go:build unix

package ui

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/1xxalexx1/bearcub/internal/acp"
)

// eventsClient is a chatClient whose events the test feeds. Close ends the
// stream as the real client does: the events channel closes.
type eventsClient struct {
	chatClient
	events chan acp.Event
	once   sync.Once
}

func (c *eventsClient) Events() <-chan acp.Event               { return c.events }
func (c *eventsClient) StartPrompt(string, []acp.ContentBlock) {}
func (c *eventsClient) Close()                                 { c.once.Do(func() { close(c.events) }) }

// Closing the backend (the pane closes) ends a turn that is in flight, promptly
// and with an error, even though the client never sent a TurnEnd.
func TestBackendCloseEndsInFlightPrompt(t *testing.T) {
	c := &eventsClient{events: make(chan acp.Event)}
	be := newACPBackend(c)
	_, _, _ = be.PromptBlocks([]acp.ContentBlock{acp.TextBlock("hi")})
	got := make(chan any, 1)
	go func() {
		ev, _ := be.Next()
		got <- ev
	}()
	time.Sleep(10 * time.Millisecond)
	be.Close()
	select {
	case ev := <-got:
		end, ok := ev.(acpTurnEnd)
		if !ok || end.err == nil {
			t.Fatalf("turn after Close = %#v, want an acpTurnEnd with an error", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the turn kept running after the backend was closed")
	}
	if _, ok := be.Next(); ok {
		t.Fatal("the stream went on after the turn ended")
	}
}

// A turn end that the client sends is reported as the turn's end, with its
// stop reason or error, and clears the turn in flight.
func TestBackendReportsTurnEndFromClient(t *testing.T) {
	c := &eventsClient{events: make(chan acp.Event, 2)}
	be := newACPBackend(c)
	_, _, _ = be.PromptBlocks([]acp.ContentBlock{acp.TextBlock("hi")})
	c.events <- acp.TurnEnd{Stop: acp.StopEndTurn}
	ev, ok := be.Next()
	if !ok {
		t.Fatal("stream ended")
	}
	if end, isEnd := ev.(acpTurnEnd); !isEnd || end.stop != acp.StopEndTurn || end.err != nil {
		t.Fatalf("turn end = %#v", ev)
	}
	c.events <- acp.TurnEnd{Err: errors.New("boom")}
	close(c.events)
	if ev, ok := be.Next(); !ok || ev.(acpTurnEnd).err.Error() != "boom" {
		t.Fatalf("second turn end = %#v, %v", ev, ok)
	}
	if ev, ok := be.Next(); ok {
		t.Fatalf("after a turn ended and the stream closed, Next = %#v", ev)
	}
}

// A slow consumer that takes each item late still sees every update of the turn
// before its end, which comes last.
func TestBackendSlowConsumerSeesEndAfterText(t *testing.T) {
	const n = 300
	c := &eventsClient{events: make(chan acp.Event, n+1)}
	for i := 0; i < n; i++ {
		c.events <- acp.SessionUpdate{Update: acp.Update{Kind: acp.UpdateAgentMessageChunk, Text: fmt.Sprint(i)}}
	}
	c.events <- acp.TurnEnd{Stop: acp.StopEndTurn}
	be := newACPBackend(c)
	_, _, _ = be.PromptBlocks([]acp.ContentBlock{acp.TextBlock("hi")})

	var items []any
	for len(items) == 0 || !isTurnEnd(items[len(items)-1]) {
		ev, ok := be.Next()
		if !ok {
			t.Fatal("stream ended before the turn end")
		}
		batch, isBatch := ev.(acpBatch)
		if !isBatch {
			batch = acpBatch{ev}
		}
		for _, it := range batch {
			time.Sleep(time.Millisecond)
			items = append(items, it)
		}
	}
	if len(items) != n+1 {
		t.Fatalf("got %d items, want %d updates and the end", len(items), n+1)
	}
	for i := 0; i < n; i++ {
		if su, ok := items[i].(acp.SessionUpdate); !ok || su.Update.Text != fmt.Sprint(i) {
			t.Fatalf("item %d = %#v", i, items[i])
		}
	}
}

func isTurnEnd(v any) bool {
	_, ok := v.(acpTurnEnd)
	return ok
}
