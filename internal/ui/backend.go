//go:build unix

package ui

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/claudejson"
)

// chatBackend is what a chat pane drives: an ACP agent (acpBackend) or a claude
// process in stream-json mode (claudeBackend). Events come back as `any` and
// the pane's dispatch picks the mapping by the pane's backend kind.
type chatBackend interface {
	// Next blocks for the next event. ok is false once the stream has ended.
	Next() (ev any, ok bool)
	// Prompt sends one user turn. ACP blocks until the turn ends and returns its
	// stop reason (async false). stream-json returns at once (async true); its
	// turn ends with a claudejson.Result event.
	Prompt(text string) (stop acp.StopReason, async bool, err error)
	// Cancel asks the running turn to stop.
	Cancel() error
	// SetMode changes the mode in place. stream-json has no such call; its mode
	// changes restart the process.
	SetMode(ctx context.Context, mode string) error
	// Err is the error that ended the stream, if any, and Stderr the tail of
	// the process's stderr. Close stops the process; it is safe to call twice.
	Err() error
	Stderr() string
	Close()
}

// acpBackend adapts an ACP client and its session to chatBackend.
//
// A turn's text and its end come through the same ordered queue: the client
// queues the TurnEnd behind every update the agent sent before the prompt's
// response, so Next reports the end after the last text whatever the speed of
// the consumer. Nothing waits on a timer.
type acpBackend struct {
	c   chatClient
	sid string
	// inflight is set when a turn is sent and cleared when its end is returned.
	// If the stream ends first (Close drops the queued end), the end is made here.
	inflight atomic.Bool
}

// acpTurnEnd is the end of one ACP turn: its stop reason or its error.
type acpTurnEnd struct {
	stop acp.StopReason
	err  error
}

// errStreamEnded ends a turn whose stream closed before the agent answered.
var errStreamEnded = errors.New("acp: connection closed before the turn ended")

func newACPBackend(c chatClient) *acpBackend {
	return &acpBackend{c: c}
}

// acpBatch is what Next returns for an ACP stream: the events that were queued
// together, in order. A turn end, when it is in the batch, is its last item.
// Batching keeps one UI update per burst of chunks instead of one per chunk.
type acpBatch []any

// acpBatchMax bounds a batch, so a long burst still reaches the screen in parts.
const acpBatchMax = 256

// Next returns the next event, or a batch of the events already queued behind
// it (see acpBatch). The reader applies a batch in order before it asks again,
// so nothing is reordered.
func (a *acpBackend) Next() (any, bool) {
	ev, ok := a.recv()
	if !ok {
		return ev, false
	}
	if _, end := ev.(acpTurnEnd); end {
		return ev, true
	}
	batch := acpBatch{ev}
	for len(batch) < acpBatchMax {
		// The pump hands the next queued event over a moment after the last
		// one was taken, so one yield lets a queued burst join the batch.
		runtime.Gosched()
		select {
		case e, open := <-a.c.Events():
			if !open {
				return batch, true
			}
			item, end := a.item(e)
			batch = append(batch, item)
			if end {
				return batch, true
			}
		default:
			return batch, true
		}
	}
	return batch, true
}

// recv blocks for the next event of the stream, as the UI sees it. When the
// stream has closed with a turn still in flight, that turn ends with an error.
func (a *acpBackend) recv() (any, bool) {
	e, open := <-a.c.Events()
	if !open {
		if a.inflight.Swap(false) {
			return acpTurnEnd{err: errStreamEnded}, true
		}
		return nil, false
	}
	item, _ := a.item(e)
	return item, true
}

// item maps a client event to what the UI reads: a TurnEnd becomes an
// acpTurnEnd and clears the in-flight turn. The bool reports a turn end.
func (a *acpBackend) item(e acp.Event) (any, bool) {
	te, ok := e.(acp.TurnEnd)
	if !ok {
		return e, false
	}
	a.inflight.Store(false)
	return acpTurnEnd{stop: te.Stop, err: te.Err}, true
}

// blockPrompter is implemented by backends that take content blocks (ACP).
// A stream-json pane sends @file text as it is and does not implement it.
type blockPrompter interface {
	PromptBlocks(blocks []acp.ContentBlock) (acp.StopReason, bool, error)
}

// Prompt sends one user turn and returns at once with async true; the turn ends
// with an acpTurnEnd from Next.
func (a *acpBackend) Prompt(text string) (acp.StopReason, bool, error) {
	return a.PromptBlocks([]acp.ContentBlock{acp.TextBlock(text)})
}

// PromptBlocks is Prompt with content blocks (text, and @file resources).
func (a *acpBackend) PromptBlocks(blocks []acp.ContentBlock) (acp.StopReason, bool, error) {
	a.inflight.Store(true)
	a.c.StartPrompt(a.sid, blocks)
	return "", true, nil
}

func (a *acpBackend) Cancel() error { return a.c.Cancel(a.sid) }

func (a *acpBackend) SetMode(ctx context.Context, mode string) error {
	return a.c.SetMode(ctx, a.sid, mode)
}

func (a *acpBackend) Err() error     { return a.c.Err() }
func (a *acpBackend) Stderr() string { return a.c.Stderr() }
func (a *acpBackend) Close() {
	a.c.Close()
}

// errNoInPlaceMode is returned by claudeBackend.SetMode: claude's permission
// mode is only changed by restarting the process with --resume.
var errNoInPlaceMode = errors.New("claude changes its permission mode by restarting")

// claudeBackend adapts a claudejson process to chatBackend.
type claudeBackend struct {
	p *claudejson.Process
}

func (b *claudeBackend) Next() (any, bool) {
	ev, ok := <-b.p.Events()
	return ev, ok
}

// Prompt writes one user line. The turn ends with a Result event, not here.
func (b *claudeBackend) Prompt(text string) (acp.StopReason, bool, error) {
	return "", true, b.p.SendUser(text)
}

// Cancel sends SIGINT to the process group. Unverified: it may end the process.
func (b *claudeBackend) Cancel() error { return b.p.Interrupt() }

func (b *claudeBackend) SetMode(context.Context, string) error { return errNoInPlaceMode }
func (b *claudeBackend) Err() error                            { return b.p.ExitErr() }
func (b *claudeBackend) Stderr() string                        { return b.p.Stderr() }
func (b *claudeBackend) Close()                                { b.p.Close() }

// claudeStartFunc starts a claude process in cwd. Tests replace it.
type claudeStartFunc func(path, cwd string, o claudejson.Options) (chatBackend, error)

// defaultClaudeStart is the real claudeStartFunc: the unmodified claude binary
// with the user's environment.
func defaultClaudeStart(path, cwd string, o claudejson.Options) (chatBackend, error) {
	p, err := claudejson.Start(context.Background(), path, cwd, nil, o)
	if err != nil {
		return nil, err
	}
	return &claudeBackend{p: p}, nil
}

// claudeModes is the cycle shift+tab walks through. Only values that
// claude --help lists for --permission-mode, and never bypassPermissions or
// dontAsk. Any change of mode restarts the process with --resume.
var claudeModes = []string{"acceptEdits", "plan", "manual"}

// nextClaudeMode is the mode after cur in claudeModes. A mode outside the
// cycle (the user's configured one, for example) moves to the first.
func nextClaudeMode(cur string) string {
	for i, m := range claudeModes {
		if m == cur {
			return claudeModes[(i+1)%len(claudeModes)]
		}
	}
	return claudeModes[0]
}

// claudeOptions are the claude start flags for a launch that resumes session
// resume ("" for a new one) in permission mode mode. The mode is passed only
// when it is one of claudeModes; "" keeps the user's configured mode. Tools
// that would need approval are denied rather than waiting for an answer
// (--permission-prompts none), because nothing answers prompts in -p mode.
func claudeOptions(resume, mode string) claudejson.Options {
	o := claudejson.Options{Resume: resume, PermissionPrompts: "none"}
	for _, m := range claudeModes {
		if m == mode {
			o.PermissionMode = m
		}
	}
	return o
}

// claudeLaunch is what a stream-json pane needs to start claude again.
// continueLast makes the first start continue claude's last session in the
// working directory (--continue).
type claudeLaunch struct {
	path         string
	dir          string // the pane's directory: claude runs in it
	start        claudeStartFunc
	continueLast bool
	// resumeID, when set, is the session the first start resumes (--resume).
	resumeID string
}
