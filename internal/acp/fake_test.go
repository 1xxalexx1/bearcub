//go:build unix

package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"
)

// fakeAgent plays the agent side over io.Pipe. The test goroutine drives it
// linearly: recv what the client sent, then send notifications, requests and responses.
type fakeAgent struct {
	t     *testing.T
	out   io.Writer
	inbox chan wireMessage
}

// newPair returns a Client wired to a fakeAgent. Pipes are closed on test cleanup.
func newPair(t *testing.T) (*Client, *fakeAgent) {
	t.Helper()
	clientIn, agentOut := io.Pipe() // agent writes, client reads
	agentIn, clientOut := io.Pipe() // client writes, agent reads
	conn := NewConn(clientIn, clientOut)
	fa := &fakeAgent{t: t, out: agentOut, inbox: make(chan wireMessage, 256)}
	go func() {
		br := bufio.NewReader(agentIn)
		for {
			line, err := br.ReadBytes('\n')
			var m wireMessage
			if len(line) > 0 && json.Unmarshal(line, &m) == nil {
				fa.inbox <- m
			}
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		conn.Close()
		clientIn.Close()
		agentOut.Close()
		agentIn.Close()
		clientOut.Close()
	})
	return &Client{Conn: conn}, fa
}

func (fa *fakeAgent) recv() wireMessage {
	fa.t.Helper()
	select {
	case m := <-fa.inbox:
		return m
	case <-time.After(5 * time.Second):
		fa.t.Fatal("fake agent: timed out waiting for a message from the client")
		return wireMessage{}
	}
}

func (fa *fakeAgent) writeRaw(s string) {
	fa.t.Helper()
	if _, err := io.WriteString(fa.out, s); err != nil {
		fa.t.Fatalf("fake agent write: %v", err)
	}
}

func (fa *fakeAgent) send(m wireMessage) {
	fa.t.Helper()
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		fa.t.Fatal(err)
	}
	fa.writeRaw(string(b) + "\n")
}

func (fa *fakeAgent) notify(method string, params any) {
	fa.t.Helper()
	fa.send(wireMessage{Method: method, Params: mustJSON(fa.t, params)})
}

// request sends an agent->client request. id is raw JSON (number or string).
func (fa *fakeAgent) request(id json.RawMessage, method string, params any) {
	fa.t.Helper()
	fa.send(wireMessage{ID: id, Method: method, Params: mustJSON(fa.t, params)})
}

func (fa *fakeAgent) reply(id json.RawMessage, result any) {
	fa.t.Helper()
	fa.send(wireMessage{ID: id, Result: mustJSON(fa.t, result)})
}

func (fa *fakeAgent) replyError(id json.RawMessage, code int, msg string) {
	fa.t.Helper()
	fa.send(wireMessage{ID: id, Error: &RPCError{Code: code, Message: msg}})
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func nextEvent(t *testing.T, c *Client) Event {
	t.Helper()
	select {
	case ev, ok := <-c.Events():
		if !ok {
			t.Fatal("events channel closed")
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for an event")
		return nil
	}
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// rawID returns a JSON-encoded id (number or string).
func rawID(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
