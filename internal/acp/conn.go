//go:build unix

// Package acp is a stdlib-only client for the Agent Client Protocol
// (JSON-RPC 2.0, newline-delimited JSON over a child's stdin/stdout).
//
// Conn is the transport-level peer; Client adds the child process and the
// typed helpers bearcub uses (initialize, session/new, session/prompt, ...).
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

const (
	jsonRPCVersion     = "2.0"
	maxLineBytes       = 16 << 20
	readBufBytes       = 64 << 10
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeServerBusy     = -32000
	// maxQueue bounds the events waiting for Events(); see push.
	maxQueue = 10000
	// maxPinned bounds the queued events that are never dropped; see droppable.
	maxPinned = 1000
	// maxRunBytes bounds the text merged into one queued run of chunks.
	maxRunBytes = 4 << 20
	// maxReplies bounds the error replies waiting to be written; see queueReply.
	maxReplies = 64
)

// errConnClosed is what calls still pending get when the Conn is closed locally.
var errConnClosed = errors.New("closed by bearcub")

// ErrLineTooLong is returned when the agent sends a single message larger
// than 16MB. The stream cannot be resynchronised after it, so the Conn stops.
var ErrLineTooLong = errors.New("acp: message exceeds 16MB line limit")

// RPCError is a JSON-RPC error response.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("acp: rpc error %d: %s", e.Code, e.Message)
}

// wireMessage is every JSON-RPC shape we send or receive.
type wireMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type callResult struct {
	result json.RawMessage
	err    error
}

// pendingCall is a request waiting for its response. A Call waits on ch. A
// Start sends no one a result: its end func turns the response (or the failure)
// into an Event, which the reader queues in the order the response arrived.
type pendingCall struct {
	ch  chan callResult
	end func(result json.RawMessage, err error) Event
}

// Conn is a JSON-RPC 2.0 peer. Writes are serialised, a single goroutine reads
// the stream, and incoming notifications and agent->client requests are queued
// and delivered on Events(), so a slow consumer never blocks responses to Call.
// The queue holds at most maxQueue events; when it is full, see push. Responses
// to Start are queued on the same line as the notifications, so they arrive on
// Events after every update that came before them on the wire.
type Conn struct {
	w          io.Writer
	wmu        sync.Mutex
	closeOnce  sync.Once
	closeErr   error
	abortOnce  sync.Once
	pmu        sync.Mutex
	nextID     int64
	pending    map[int64]*pendingCall
	failed     error
	qmu        sync.Mutex
	queue      []Event
	tail       *chunkRun // the queued run that is the last element, if any; guarded by qmu
	dropped    int       // events dropped since the pump last reported them; guarded by qmu
	pinned     int       // queued events that are never dropped; guarded by qmu
	qsig       chan struct{}
	events     chan Event
	readerDone chan struct{}
	readErr    error
	abort      chan struct{}
	replies    chan []byte
	replyOnce  sync.Once
}

// chunkRun is a run of agent message or thought chunks of one session that are
// queued and not yet delivered. While the queue is full, later chunks of the
// same kind are merged into it. The event is built when the pump takes it.
type chunkRun struct {
	ev SessionUpdate // the first chunk; its Update.Text is empty
	sb strings.Builder
}

func (*chunkRun) isEvent() {}

func newRun(su SessionUpdate) *chunkRun {
	r := &chunkRun{ev: su}
	r.sb.WriteString(su.Update.Text)
	r.ev.Update.Text = ""
	return r
}

// event is the run as one SessionUpdate. Call it under qmu.
func (r *chunkRun) event() SessionUpdate {
	ev := r.ev
	ev.Update.Text = r.sb.String()
	return ev
}

// NewConn starts the reader goroutine for r and writes to w.
func NewConn(r io.Reader, w io.Writer) *Conn {
	c := &Conn{
		w:          w,
		pending:    make(map[int64]*pendingCall),
		qsig:       make(chan struct{}, 1),
		events:     make(chan Event),
		readerDone: make(chan struct{}),
		abort:      make(chan struct{}),
		replies:    make(chan []byte, maxReplies),
	}
	go c.readLoop(r)
	go c.pump()
	return c
}

// Events delivers notifications (SessionUpdate, Notification), agent->client
// requests (PermissionRequest) and the results of Start calls (TurnEnd) in
// arrival order. It is closed after the stream ends and the queue has been
// drained, or after Close.
func (c *Conn) Events() <-chan Event { return c.events }

// Done is closed when the reader stops (the agent closed stdout or the stream failed).
func (c *Conn) Done() <-chan struct{} { return c.readerDone }

// Err returns the reason the stream stopped (io.EOF on a normal close), or nil while it is open.
func (c *Conn) Err() error {
	select {
	case <-c.readerDone:
		return c.readErr
	default:
		return nil
	}
}

// Call sends a request and waits for its response. A error response is returned
// as *RPCError. If ctx ends first, Call returns ctx's error and drops the response.
// A nil params is sent without a params field; a nil result discards the result.
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	raw, err := marshalParams(params)
	if err != nil {
		return fmt.Errorf("acp: encode %s params: %w", method, err)
	}

	c.pmu.Lock()
	if c.failed != nil {
		err := c.failed
		c.pmu.Unlock()
		return err
	}
	c.nextID++
	id := c.nextID
	ch := make(chan callResult, 1)
	c.pending[id] = &pendingCall{ch: ch}
	c.pmu.Unlock()
	defer func() {
		c.pmu.Lock()
		delete(c.pending, id)
		c.pmu.Unlock()
	}()

	if err := c.write(wireMessage{JSONRPC: jsonRPCVersion, ID: rawInt(id), Method: method, Params: raw}); err != nil {
		return fmt.Errorf("acp: send %s: %w", method, err)
	}

	select {
	case res := <-ch:
		if res.err != nil {
			return res.err
		}
		if result != nil && len(res.result) > 0 {
			if err := json.Unmarshal(res.result, result); err != nil {
				return fmt.Errorf("acp: decode %s result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("acp: %s: %w", method, ctx.Err())
	}
}

// Start sends a request and returns at once. Its response, or the failure that
// ended it, becomes one Event built by end and queued on Events, after every
// event the reader queued before the response line. A request that cannot be
// sent, or that is sent on a connection that has already failed, ends the same
// way with the error. Nothing is returned to the caller: the Event is the result.
func (c *Conn) Start(method string, params any, end func(result json.RawMessage, err error) Event) {
	raw, err := marshalParams(params)
	if err != nil {
		c.enqueue(end(nil, fmt.Errorf("acp: encode %s params: %w", method, err)))
		return
	}
	c.pmu.Lock()
	if c.failed != nil {
		failed := c.failed
		c.pmu.Unlock()
		c.enqueue(end(nil, failed))
		return
	}
	c.nextID++
	id := c.nextID
	c.pending[id] = &pendingCall{end: end}
	c.pmu.Unlock()

	if err := c.write(wireMessage{JSONRPC: jsonRPCVersion, ID: rawInt(id), Method: method, Params: raw}); err != nil {
		// If failPending has already taken the call, it has queued the end.
		c.pmu.Lock()
		_, waiting := c.pending[id]
		delete(c.pending, id)
		c.pmu.Unlock()
		if waiting {
			c.enqueue(end(nil, fmt.Errorf("acp: send %s: %w", method, err)))
		}
	}
}

// Notify sends a notification (no response is expected).
func (c *Conn) Notify(method string, params any) error {
	raw, err := marshalParams(params)
	if err != nil {
		return fmt.Errorf("acp: encode %s params: %w", method, err)
	}
	return c.write(wireMessage{JSONRPC: jsonRPCVersion, Method: method, Params: raw})
}

// Close fails every pending call, closes the writer (if it is an io.Closer)
// and stops event delivery. It does not wait for the reader, and a Call made
// after it returns the same error at once. Safe to call more than once.
func (c *Conn) Close() error {
	c.abortOnce.Do(func() {
		close(c.abort)
		c.failPending(errConnClosed)
	})
	return c.closeWriter()
}

func (c *Conn) closeWriter() error {
	// Deliberately not under wmu: a write blocked on a stuck child must not
	// keep Close from unblocking it.
	c.closeOnce.Do(func() {
		if cl, ok := c.w.(io.Closer); ok {
			c.closeErr = cl.Close()
		}
	})
	return c.closeErr
}

func (c *Conn) write(m wireMessage) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.w.Write(b)
	return err
}

func (c *Conn) reply(id json.RawMessage, result any) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return c.write(wireMessage{JSONRPC: jsonRPCVersion, ID: id, Result: raw})
}

// queueReply sends an error reply without blocking the reader. The replies go
// through one writer goroutine, started on first use and stopped by Close, so
// a flood of requests cannot start a goroutine each. When maxReplies answers
// are already waiting, this one is dropped: the agent is flooding requests and
// gets no answer to this one.
func (c *Conn) queueReply(id json.RawMessage, code int, msg string) {
	b, err := json.Marshal(wireMessage{JSONRPC: jsonRPCVersion, ID: id, Error: &RPCError{Code: code, Message: msg}})
	if err != nil {
		return
	}
	c.replyOnce.Do(func() { go c.replyLoop() })
	select {
	case c.replies <- append(b, '\n'):
	default:
	}
}

// replyLoop writes queued replies until the stream ends or Close.
func (c *Conn) replyLoop() {
	for {
		select {
		case b := <-c.replies:
			c.wmu.Lock()
			_, _ = c.w.Write(b)
			c.wmu.Unlock()
		case <-c.readerDone:
			return
		case <-c.abort:
			return
		}
	}
}

func (c *Conn) readLoop(r io.Reader) {
	br := bufio.NewReaderSize(r, readBufBytes)
	var err error
	for {
		var line []byte
		line, err = readLine(br)
		if len(line) > 0 {
			c.handleLine(line)
		}
		if err != nil {
			break
		}
	}
	c.fail(err)
}

// readLine returns one line including its '\n' (or the trailing bytes at EOF).
func readLine(br *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if len(line)+len(chunk) > maxLineBytes {
			return nil, ErrLineTooLong
		}
		line = append(line, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return line, err
	}
}

func (c *Conn) fail(err error) {
	if err == nil {
		err = io.EOF
	}
	c.failPending(err)
	c.readErr = err
	close(c.readerDone)
}

// failPending makes every later call fail with cause and fails the calls
// already waiting. The first cause wins. Each waiting call is taken out of
// pending before it is failed, so it gets exactly one result: a Call its error,
// a Start its end event (queued behind the events already read).
func (c *Conn) failPending(cause error) {
	c.pmu.Lock()
	if c.failed == nil {
		c.failed = fmt.Errorf("acp: connection closed: %w", cause)
	}
	failed := c.failed
	pending := c.pending
	c.pending = make(map[int64]*pendingCall)
	c.pmu.Unlock()
	for _, p := range pending {
		if p.end != nil {
			c.enqueue(p.end(nil, failed))
			continue
		}
		p.ch <- callResult{err: failed}
	}
}

func (c *Conn) handleLine(line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	var m wireMessage
	if err := json.Unmarshal(line, &m); err != nil {
		return // not JSON-RPC; ignore rather than kill the session
	}
	switch {
	case m.Method == "":
		c.deliverResponse(m)
	case hasID(m.ID):
		c.handleRequest(m)
	default:
		c.handleNotification(m)
	}
}

// deliverResponse hands a response to the call waiting for it. A Start call's
// end is queued here, by the reader, so it lands behind the updates read before
// this line.
func (c *Conn) deliverResponse(m wireMessage) {
	id, ok := parseID(m.ID)
	if !ok {
		return
	}
	c.pmu.Lock()
	p, ok := c.pending[id]
	delete(c.pending, id)
	c.pmu.Unlock()
	if !ok {
		return
	}
	var err error
	if m.Error != nil {
		err = m.Error
	}
	if p.end != nil {
		c.enqueue(p.end(m.Result, err))
		return
	}
	p.ch <- callResult{result: m.Result, err: err}
}

func (c *Conn) handleRequest(m wireMessage) {
	if m.Method == methodRequestPermission {
		req, err := parsePermissionRequest(c, m.ID, m.Params)
		if err != nil {
			c.queueReply(m.ID, codeInvalidParams, "invalid session/request_permission params")
			return
		}
		if !c.enqueue(req) {
			// Too many unanswered requests are queued: refuse this one so the agent is not left waiting.
			c.queueReply(m.ID, codeServerBusy, "bearcub: too many pending permission requests")
		}
		return
	}
	// fs/* and terminal/* are not advertised, so anything else is unsupported.
	c.queueReply(m.ID, codeMethodNotFound, "method not found: "+m.Method)
}

func (c *Conn) handleNotification(m wireMessage) {
	if m.Method == methodSessionUpdate {
		var p struct {
			SessionID string          `json:"sessionId"`
			Update    json.RawMessage `json:"update"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return
		}
		c.enqueue(SessionUpdate{SessionID: p.SessionID, Update: parseUpdate(p.Update)})
		return
	}
	if m.Method == methodSessionRetrying {
		// A malformed retry notice is dropped, like a malformed update.
		if ev, ok := parseRetrying(m.Params); ok {
			c.enqueue(ev)
		}
		return
	}
	c.enqueue(Notification{Method: m.Method, Params: m.Params})
}

// enqueue adds ev for Events. It never blocks, so the reader keeps reading
// while the consumer is slow. It reports false when ev was refused; see push.
func (c *Conn) enqueue(ev Event) bool {
	c.qmu.Lock()
	ok := c.push(ev)
	c.qmu.Unlock()
	select {
	case c.qsig <- struct{}{}:
	default:
	}
	return ok
}

// droppable reports whether the queue may drop ev when it is full. Content
// updates are droppable: message and thought text (merged into runs first),
// tool calls and their updates, plans, command and mode lists, retry notices
// and unknown notifications. Each later update replaces or extends an earlier
// one, so the newest is what matters. Control events are never dropped:
// PermissionRequest (the agent waits for it), TurnEnd (the end of a prompt)
// and Dropped (the marker itself, which is never queued).
func droppable(ev Event) bool {
	switch ev.(type) {
	case SessionUpdate, *chunkRun, Notification, Retrying:
		return true
	}
	return false
}

// push queues ev, with qmu held. It reports false when ev was refused or
// discarded, and counts the discard in dropped.
//
// A full queue (maxQueue events) makes room by dropping the oldest droppable
// event, so control events are kept and the queue stays at its cap. Chunks
// are first merged into the run at the tail (no text is lost). Control events
// are counted against maxPinned; past that a control event is refused. The
// queue never holds more than maxPinned control events, so it cannot grow
// without bound while a consumer is stalled.
func (c *Conn) push(ev Event) bool {
	if !droppable(ev) {
		if c.pinned >= maxPinned {
			c.dropped++
			return false
		}
		c.pinned++
		if len(c.queue) >= maxQueue {
			c.dropOldest() // false only if nothing is droppable; then the queue exceeds the cap
		}
		c.tail = nil
		c.queue = append(c.queue, ev)
		return true
	}
	if len(c.queue) < maxQueue {
		c.tail = nil
		c.queue = append(c.queue, ev)
		return true
	}
	if su, ok := ev.(SessionUpdate); ok && isChunk(su) {
		if c.coalesce(su) {
			return true
		}
		if !c.dropOldest() {
			c.dropped++
			return false
		}
		r := newRun(su)
		c.queue = append(c.queue, r)
		c.tail = r
		return true
	}
	if !c.dropOldest() {
		c.dropped++
		return false
	}
	c.tail = nil
	c.queue = append(c.queue, ev)
	return true
}

// coalesce merges chunk su into the run at the tail of a full queue. A plain
// chunk at the tail starts a run first. It reports false when su cannot be merged.
func (c *Conn) coalesce(su SessionUpdate) bool {
	n := len(c.queue)
	if c.tail == nil {
		last, ok := c.queue[n-1].(SessionUpdate)
		if !ok || !sameRun(last, su) {
			return false
		}
		r := newRun(last)
		c.queue[n-1] = r
		c.tail = r
	}
	if !sameRun(c.tail.ev, su) || c.tail.sb.Len()+len(su.Update.Text) > maxRunBytes {
		return false
	}
	c.tail.sb.WriteString(su.Update.Text)
	return true
}

// dropOldest removes the oldest droppable event from a full queue and counts
// it. Control events are skipped. It reports false when no event is droppable.
// The pump reports the count (a Dropped event) before the next event it sends.
func (c *Conn) dropOldest() bool {
	for i, ev := range c.queue {
		if !droppable(ev) {
			continue
		}
		if r, ok := ev.(*chunkRun); ok && c.tail == r {
			c.tail = nil
		}
		if i == 0 {
			c.queue[0] = nil
			c.queue = c.queue[1:]
		} else {
			copy(c.queue[i:], c.queue[i+1:])
			c.queue[len(c.queue)-1] = nil
			c.queue = c.queue[:len(c.queue)-1]
		}
		c.dropped++
		return true
	}
	return false
}

func isChunk(su SessionUpdate) bool {
	return su.Update.Kind == UpdateAgentMessageChunk || su.Update.Kind == UpdateAgentThoughtChunk
}

func sameRun(a, b SessionUpdate) bool {
	return a.SessionID == b.SessionID && a.Update.Kind == b.Update.Kind
}

// pump moves queued events onto the events channel in order. Before an event
// it sends one Dropped for the events dropped just before it. It keeps going
// after the reader stops until the queue is empty.
func (c *Conn) pump() {
	defer close(c.events)
	for {
		c.qmu.Lock()
		if c.dropped > 0 {
			d := Dropped{Count: c.dropped}
			c.dropped = 0
			c.qmu.Unlock()
			if !c.send(d) {
				return
			}
			continue
		}
		if len(c.queue) > 0 {
			ev := c.queue[0]
			c.queue[0] = nil
			c.queue = c.queue[1:]
			if !droppable(ev) {
				c.pinned--
			}
			if r, ok := ev.(*chunkRun); ok {
				if c.tail == r {
					c.tail = nil
				}
				ev = r.event()
			}
			c.qmu.Unlock()
			if !c.send(ev) {
				return
			}
			continue
		}
		c.qmu.Unlock()
		select {
		case <-c.qsig:
		case <-c.readerDone:
			c.qmu.Lock()
			empty := len(c.queue) == 0 && c.dropped == 0
			c.qmu.Unlock()
			if empty {
				return
			}
		case <-c.abort:
			return
		}
	}
}

// send delivers ev on Events. It reports false when the Conn is closed first.
func (c *Conn) send(ev Event) bool {
	select {
	case c.events <- ev:
		return true
	case <-c.abort:
		return false
	}
}

func marshalParams(params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	return json.Marshal(params)
}

func rawInt(n int64) json.RawMessage {
	b, _ := json.Marshal(n)
	return b
}

func hasID(id json.RawMessage) bool {
	return len(id) > 0 && string(id) != "null"
}

func parseID(id json.RawMessage) (int64, bool) {
	var n int64
	if !hasID(id) || json.Unmarshal(id, &n) != nil {
		return 0, false
	}
	return n, true
}
