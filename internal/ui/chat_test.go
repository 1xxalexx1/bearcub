//go:build unix

package ui

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/agents"
)

// wire is every JSON-RPC shape the fake agent sends or receives.
type wire struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

// fakeACP plays an ACP agent over io.Pipe. The real acp.Client talks to it
// through acp.NewConn, so the chat pane runs the real client code.
//
// Prompt text picks the behaviour: "ping" streams "po" "ng" and ends the
// turn; "perm" asks for permission first; "slow" streams one chunk and waits
// until session/cancel arrives.
type fakeACP struct {
	t        *testing.T
	client   *acp.Client
	out      io.Writer
	wmu      sync.Mutex
	seen     chan wire // every message the client sent
	replies  chan wire // the client's responses to the agent's requests
	cancels  chan struct{}
	authFail bool
	// noTitle leaves agentInfo.title out; sessionAuthFail makes session/new
	// fail with an auth error (the initialize handshake still works).
	noTitle         bool
	sessionAuthFail bool
	agentName       string
	// resumable advertises loadSession and sessionCapabilities.list, and answers
	// session/list and session/load. loaded receives the session id of each session/load.
	resumable bool
	loaded    chan string
	// embedded advertises promptCapabilities.embeddedContext. commands, when
	// set, is sent as available_commands_update after session/new.
	embedded bool
	commands []map[string]any
	// stream is what a "stream" prompt sends: one agent_message_chunk each.
	// streamTail is sent after the chunks, as session updates, before the turn ends.
	stream     []string
	streamTail []map[string]any
	// gate, when set, holds the end of a "perm-end" turn until it is closed.
	gate chan struct{}
}

const fakeSession = "sess-1"

// newFakeACP is a fake agent whose output is an in-memory pipe: each write
// waits until the client has read it.
func newFakeACP(t *testing.T, authFail bool) *fakeACP {
	t.Helper()
	return newFakeACPOn(t, authFail, func() (io.ReadCloser, io.WriteCloser) { return io.Pipe() })
}

// newFakeACPOn is newFakeACP with the agent's output made by mk, for example an
// OS pipe, which buffers writes as a child process's stdout does.
func newFakeACPOn(t *testing.T, authFail bool, mk func() (io.ReadCloser, io.WriteCloser)) *fakeACP {
	t.Helper()
	clientIn, agentOut := mk()      // agent writes, client reads
	agentIn, clientOut := io.Pipe() // client writes, agent reads
	f := &fakeACP{
		t:        t,
		out:      agentOut,
		seen:     make(chan wire, 256),
		replies:  make(chan wire, 16),
		cancels:  make(chan struct{}, 4),
		authFail: authFail,
	}
	f.client = &acp.Client{Conn: acp.NewConn(clientIn, clientOut)}
	go func() {
		br := bufio.NewReader(agentIn)
		for {
			line, err := br.ReadBytes('\n')
			var m wire
			if len(line) > 0 && json.Unmarshal(line, &m) == nil {
				f.handle(m)
			}
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		f.client.Close()
		clientIn.Close()
		agentOut.Close()
		agentIn.Close()
		clientOut.Close()
	})
	return f
}

func (f *fakeACP) write(v any) {
	f.wmu.Lock()
	defer f.wmu.Unlock()
	b, err := json.Marshal(v)
	if err != nil {
		f.t.Errorf("fake agent encode: %v", err)
		return
	}
	if _, err := io.WriteString(f.out, string(b)+"\n"); err != nil {
		// The client closed its end; nothing left to tell it.
		return
	}
}

func (f *fakeACP) reply(id json.RawMessage, result any) {
	f.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (f *fakeACP) replyErr(id json.RawMessage, code int, msg string) {
	f.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
}

func (f *fakeACP) update(u map[string]any) {
	f.write(map[string]any{"jsonrpc": "2.0", "method": "session/update",
		"params": map[string]any{"sessionId": fakeSession, "update": u}})
}

func (f *fakeACP) chunk(kind, text string) {
	f.update(map[string]any{"sessionUpdate": kind, "content": map[string]any{"type": "text", "text": text}})
}

func (f *fakeACP) handle(m wire) {
	f.seen <- m
	if m.Method == "" {
		f.replies <- m
		return
	}
	switch m.Method {
	case "initialize":
		if f.authFail {
			f.replyErr(m.ID, -32000, "authentication required")
			return
		}
		info := map[string]any{"name": "@mistralai/mistral-vibe", "title": "Mistral Vibe", "version": "test"}
		if f.noTitle {
			info = map[string]any{"name": f.agentName, "version": "test"}
		}
		caps := map[string]any{}
		if f.resumable {
			caps = map[string]any{"loadSession": true, "sessionCapabilities": map[string]any{"list": map[string]any{}}}
		}
		if f.embedded {
			caps["promptCapabilities"] = map[string]any{"embeddedContext": true}
		}
		f.reply(m.ID, map[string]any{
			"protocolVersion":   1,
			"agentInfo":         info,
			"authMethods":       []any{},
			"agentCapabilities": caps,
		})
	case "session/list":
		// The agent reports the cwd bearcub asked for, so the session is kept.
		cwd, _ := os.Getwd()
		f.reply(m.ID, map[string]any{"sessions": []any{
			map[string]any{"sessionId": "old-1", "cwd": cwd, "title": "Fix the tower", "updatedAt": "2026-11-28T10:00:00Z"},
			map[string]any{"sessionId": "other", "cwd": "/somewhere-else", "title": "Not here", "updatedAt": "2026-11-28T10:00:00Z"},
		}})
	case "session/load":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(m.Params, &p)
		if f.loaded != nil {
			f.loaded <- p.SessionID
		}
		f.chunk("agent_message_chunk", "history from "+p.SessionID)
		f.reply(m.ID, map[string]any{"modes": map[string]any{
			"currentModeId":  "ask",
			"availableModes": []any{map[string]any{"id": "ask", "name": "ask"}},
		}})
	case "session/new":
		if f.sessionAuthFail {
			f.replyErr(m.ID, -32000, "authentication required: log in first")
			return
		}
		f.reply(m.ID, map[string]any{
			"sessionId": fakeSession,
			"modes": map[string]any{
				"currentModeId": "smart-approve",
				"availableModes": []any{
					map[string]any{"id": "ask", "name": "ask"},
					map[string]any{"id": "smart-approve", "name": "smart-approve"},
					map[string]any{"id": "auto-approve", "name": "auto-approve"},
				},
			},
		})
		if f.commands != nil {
			f.update(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": f.commands})
		}
	case "session/set_mode":
		var p struct {
			ModeID string `json:"modeId"`
		}
		_ = json.Unmarshal(m.Params, &p)
		f.reply(m.ID, map[string]any{})
		f.update(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": p.ModeID})
	case "session/cancel":
		select {
		case f.cancels <- struct{}{}:
		default:
		}
	case "session/prompt":
		var p struct {
			Prompt []struct {
				Text string `json:"text"`
			} `json:"prompt"`
		}
		_ = json.Unmarshal(m.Params, &p)
		text := ""
		if len(p.Prompt) > 0 {
			text = p.Prompt[0].Text
		}
		go f.turn(m.ID, text)
	default:
		if len(m.ID) > 0 {
			f.replyErr(m.ID, -32601, "method not found: "+m.Method)
		}
	}
}

// retrying sends the vibe retry notice (`_session/retrying`) for session.
func (f *fakeACP) retrying(session, category, detail string) {
	f.write(map[string]any{"jsonrpc": "2.0", "method": "_session/retrying",
		"params": map[string]any{"sessionId": session, "category": category, "detail": detail}})
}

// askPermission sends a session/request_permission call (id 900) with three options.
func (f *fakeACP) askPermission() {
	f.write(map[string]any{"jsonrpc": "2.0", "id": 900, "method": "session/request_permission", "params": map[string]any{
		"sessionId": fakeSession,
		"toolCall":  map[string]any{"toolCallId": "tc1", "title": "Write notes.txt", "kind": "edit", "status": "pending"},
		"options": []any{
			map[string]any{"optionId": "allow", "name": "Allow once", "kind": "allow_once"},
			map[string]any{"optionId": "reject", "name": "Reject once", "kind": "reject_once"},
			map[string]any{"optionId": "always", "name": "Allow always", "kind": "allow_always"},
		},
	}})
}

// permissionAs sends a session/request_permission call with id for session.
func (f *fakeACP) permissionAs(session string, id int, toolCall map[string]any, options []any) {
	f.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": "session/request_permission", "params": map[string]any{
		"sessionId": session,
		"toolCall":  toolCall,
		"options":   options,
	}})
}

// updateAs sends a session/update for session.
func (f *fakeACP) updateAs(session string, u map[string]any) {
	f.write(map[string]any{"jsonrpc": "2.0", "method": "session/update",
		"params": map[string]any{"sessionId": session, "update": u}})
}

func (f *fakeACP) turn(id json.RawMessage, text string) {
	if strings.HasPrefix(text, "attach ") {
		text = "attach"
	}
	switch text {
	case "ping":
		f.chunk("agent_message_chunk", "po")
		f.chunk("agent_message_chunk", "ng")
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "perm":
		f.askPermission()
		<-f.replies
		f.chunk("agent_message_chunk", "after perm")
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "perm-end":
		// The request is queued, then the turn ends while it is still open.
		f.askPermission()
		<-f.gate
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "boom":
		f.replyErr(id, -32603, "boom")
	case "budget":
		f.replyErr(id, -32603, "Vibe budget exhausted.")
	case "prose":
		// Model prose that talks about limits: it must not arm auto-resume.
		f.chunk("agent_message_chunk", "I added a rate limit of 100 requests per minute. The retry loop will try again in a moment, and the counter resets 12:00 every day.")
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "markdown":
		for _, part := range mdChunks {
			f.chunk("agent_message_chunk", part)
		}
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "stream":
		for _, part := range f.stream {
			f.chunk("agent_message_chunk", part)
		}
		for _, u := range f.streamTail {
			f.update(u)
		}
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "spend-then-error":
		// A billing line, then the turn fails with a usage limit: one turn.
		f.chunk("agent_message_chunk", "Billing or credits exhausted: HTTP 402")
		f.replyErr(id, -32603, "usage limit reached")
	case "limit-error":
		f.replyErr(id, -32603, "usage limit reached")
	case "spend-then-limit":
		// A billing line, a tool call, then the usage-limit copy as the final message:
		// one turn, two messages.
		f.chunk("agent_message_chunk", "Billing or credits exhausted: HTTP 402")
		f.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc-spend", "title": "Run ls", "kind": "execute", "status": "completed"})
		f.chunk("agent_message_chunk", "OpenRouter rate-limited every one of 5 attempts — its usage limit resets in ~5h. Send /retry after that.")
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "retry":
		// The agent retries a provider error itself, then goes on once gate closes.
		f.retrying(fakeSession, "rate_limited", "HTTP 429")
		<-f.gate
		f.chunk("agent_message_chunk", "back on track")
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "retry-end":
		// The retry notice is followed by the end of the turn, with no content.
		f.retrying(fakeSession, "rate_limited", "HTTP 429")
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "retry-other":
		// A notice for another session, then the turn ends: it must be ignored.
		f.retrying("other-session", "rate_limited", "HTTP 429")
		<-f.gate
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "retry-twice":
		// Two notices in one turn, the second with a hostile detail; one history event.
		f.retrying(fakeSession, "rate_limited", "HTTP 429")
		f.retrying(fakeSession, "overloaded", "\x1b]0;pwned\x07 \u202e HTTP 503 sk-abcdefghijklmnop1234 "+strings.Repeat("z", 60))
		<-f.gate
		f.chunk("agent_message_chunk", "back on track")
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "perm-foreign":
		// An update and a permission request for another session: neither may reach the pane.
		f.updateAs("other-session", map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "LEAKED"}})
		f.permissionAs("other-session", 901, map[string]any{"toolCallId": "tc9", "title": "Run rm", "kind": "execute", "status": "pending"},
			[]any{map[string]any{"optionId": "allow", "name": "Allow once", "kind": "allow_once"}})
		<-f.replies
		f.chunk("agent_message_chunk", "after foreign")
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "perm-late":
		// The turn ends first; the request comes after it, so no turn is running.
		f.reply(id, map[string]any{"stopReason": "end_turn"})
		f.permissionAs(fakeSession, 902, map[string]any{"toolCallId": "tc8", "title": "Run ls", "kind": "execute", "status": "pending"},
			[]any{map[string]any{"optionId": "allow", "name": "Allow once", "kind": "allow_once"}})
	case "perm-empty":
		// The first option has an empty optionId: it must not be selectable, and never become a cancel.
		f.permissionAs(fakeSession, 903, map[string]any{"toolCallId": "tc7", "title": "Write notes.txt", "kind": "edit", "status": "pending"},
			[]any{
				map[string]any{"optionId": "", "name": "Allow once", "kind": "allow_once"},
				map[string]any{"optionId": "reject", "name": "Reject once", "kind": "reject_once"},
			})
		<-f.replies
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "perm-empty-only":
		f.permissionAs(fakeSession, 904, map[string]any{"toolCallId": "tc6", "title": "Write notes.txt", "kind": "edit", "status": "pending"},
			[]any{map[string]any{"optionId": "", "name": "Allow once", "kind": "allow_once"}})
		<-f.replies
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "perm-long":
		// A command far longer than the box. (The title is cut to chrome length at ingestion.)
		f.permissionAs(fakeSession, 905, map[string]any{"toolCallId": "tc5", "title": "Run a long command", "kind": "execute", "status": "pending",
			"rawInput": map[string]any{"command": strings.Repeat("step ", 90) + "END-MARK"}},
			[]any{map[string]any{"optionId": "allow", "name": "Allow once", "kind": "allow_once"}})
		<-f.replies
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "attach":
		// Any text starting with "attach": the turn ends at once. The test reads the prompt blocks.
		f.chunk("agent_message_chunk", "attached")
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "continue":
		f.chunk("agent_message_chunk", "resumed")
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "slow":
		f.chunk("agent_message_chunk", "working on it")
		select {
		case <-f.cancels:
			f.reply(id, map[string]any{"stopReason": "cancelled"})
		case <-time.After(10 * time.Second):
			f.reply(id, map[string]any{"stopReason": "end_turn"})
		}
	}
}

// waitSeen returns the first message from the client that matches, or fails the test.
func (f *fakeACP) waitSeen(what string, match func(wire) bool) wire {
	f.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-f.seen:
			if match(m) {
				return m
			}
		case <-deadline:
			f.t.Fatalf("fake agent: timed out waiting for %s", what)
			return wire{}
		}
	}
}

func (f *fakeACP) waitMethod(method string) wire {
	f.t.Helper()
	return f.waitSeen(method, func(m wire) bool { return m.Method == method })
}

// driver runs the Cmds of a Model in goroutines, like the Bubble Tea runtime,
// and feeds the messages back to Update on the test goroutine.
type driver struct {
	t    *testing.T
	m    Model
	msgs chan tea.Msg
}

func newDriver(t *testing.T, m Model) *driver {
	return &driver{t: t, m: m, msgs: make(chan tea.Msg, 256)}
}

func (d *driver) run(c tea.Cmd) {
	if c == nil {
		return
	}
	go func() {
		msg := c()
		if msg == nil {
			return
		}
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range b {
				d.run(sub)
			}
			return
		}
		d.msgs <- msg
	}()
}

func (d *driver) press(k tea.KeyMsg) {
	next, cmd := d.m.Update(k)
	d.m = next.(Model)
	d.run(cmd)
}

// until processes messages until ok holds, failing the test after a timeout.
func (d *driver) until(what string, ok func(Model) bool) {
	d.t.Helper()
	deadline := time.After(5 * time.Second)
	for !ok(d.m) {
		select {
		case msg := <-d.msgs:
			next, cmd := d.m.Update(msg)
			d.m = next.(Model)
			d.run(cmd)
		case <-deadline:
			d.t.Fatalf("timed out waiting for %s; view:\n%s", what, d.m.View())
		}
	}
}

func (d *driver) typeText(s string) {
	for _, r := range s {
		d.press(keyRune(r))
	}
}

// chatModel returns a model with one vibe picker (PTY row and chat row) and
// a fake ACP agent behind the chat, sized 80x24.
func chatModel(t *testing.T, f *fakeACP) *driver {
	t.Helper()
	list := []agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/vibe", Found: true, ACPPath: "/bin/vibe-acp"}}
	m := detectModel(list)
	m.startACP = func(path, cwd string) (chatClient, error) {
		if path != "/bin/vibe-acp" {
			t.Errorf("started %q, want the ACP binary", path)
		}
		if cwd == "" {
			t.Errorf("empty cwd")
		}
		return f.client, nil
	}
	d := newDriver(t, m)
	d.press(keyRune('j')) // onto the chat row
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("chat to be ready", func(m Model) bool {
		return m.cur().panes[0].kind == kindChat && m.cur().panes[0].chat != nil && m.cur().panes[0].chat.ready
	})
	return d
}

func TestPickerShowsChatRowOnlyWhenACPBinaryFound(t *testing.T) {
	with := detectModel([]agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/vibe", Found: true, ACPPath: "/bin/vibe-acp"}})
	if v := with.View(); !strings.Contains(v, "vibe · chat (acp)") {
		t.Fatalf("picker without the chat row:\n%s", v)
	}
	without := detectModel([]agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/vibe", Found: true}})
	if v := without.View(); strings.Contains(v, "chat (acp)") {
		t.Fatalf("chat row shown without an ACP binary:\n%s", v)
	}
}

func TestOpenChatShowsTitleAndStreamedText(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	f.waitMethod("initialize")
	if v := d.m.View(); !strings.Contains(v, "Mistral Vibe · chat · smart-approve") {
		t.Fatalf("title missing agent and mode:\n%s", v)
	}
	d.typeText("ping")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("streamed reply", func(m Model) bool { return strings.Contains(m.View(), "pong") })
	if v := d.m.View(); !strings.Contains(v, "ping") {
		t.Fatalf("user message missing:\n%s", v)
	}
}

func TestChatChunksAccumulateInTranscript(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	d.typeText("ping")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("reply and end of turn", func(m Model) bool {
		return strings.Contains(m.View(), "pong") && !m.cur().panes[0].chat.busy
	})
	// "pong" on one line only if "po" and "ng" were joined into one item.
	if !strings.Contains(d.m.View(), "pong") {
		t.Fatalf("chunks were not joined:\n%s", d.m.View())
	}
}

func TestPermissionOption2SendsItsID(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	d.typeText("perm")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("permission box", func(m Model) bool { return strings.Contains(m.View(), "1-9 choose") })
	v := d.m.View()
	if !strings.Contains(v, "Write notes.txt") || !strings.Contains(v, "Reject once") {
		t.Fatalf("permission box incomplete:\n%s", v)
	}
	d.press(keyRune('2'))
	reply := f.waitSeen("permission reply", func(m wire) bool { return m.Method == "" && string(m.ID) == "900" })
	var res struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	if err := json.Unmarshal(reply.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.Outcome.Outcome != "selected" || res.Outcome.OptionID != "reject" {
		t.Fatalf("reply = %+v, want selected reject", res)
	}
	d.until("turn to finish after the answer", func(m Model) bool { return strings.Contains(m.View(), "after perm") })
	if strings.Contains(d.m.View(), "1-9 choose") {
		t.Fatalf("permission box still shown after answering")
	}
}

func TestEscWhileAnswerRequestedCancelsTheRequest(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	d.typeText("perm")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("permission box", func(m Model) bool { return len(m.cur().panes[0].chat.perms) == 1 })
	d.press(tea.KeyMsg{Type: tea.KeyEsc})
	reply := f.waitSeen("permission reply", func(m wire) bool { return m.Method == "" && string(m.ID) == "900" })
	if !strings.Contains(string(reply.Result), `"cancelled"`) {
		t.Fatalf("reply = %s, want outcome cancelled", reply.Result)
	}
}

func TestEscDuringPromptSendsCancel(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	d.typeText("slow")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("streamed text", func(m Model) bool { return strings.Contains(m.View(), "working on it") })
	if !strings.Contains(d.m.View(), "working") {
		t.Fatalf("title does not show working:\n%s", d.m.View())
	}
	d.press(tea.KeyMsg{Type: tea.KeyEsc})
	f.waitMethod("session/cancel")
	d.until("cancelled notice", func(m Model) bool { return strings.Contains(m.View(), "stopped: cancelled") })
	if d.m.cur().panes[0].chat.busy {
		t.Fatalf("pane still busy after cancel")
	}
}

func TestSecondPromptWhileBusyIsRefused(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	d.typeText("slow")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("streamed text", func(m Model) bool { return strings.Contains(m.View(), "working on it") })
	d.typeText("ping")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(d.m.notice, "still working") {
		t.Fatalf("notice = %q, want a still-working notice", d.m.notice)
	}
	if got := len(d.m.cur().panes[0].chat.t.Items); got != 2 {
		t.Fatalf("items = %d, want 2 (user + agent); the refused prompt must not be added", got)
	}
	d.press(tea.KeyMsg{Type: tea.KeyEsc})
	f.waitMethod("session/cancel")
}

func TestShiftTabCyclesModes(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	d.press(tea.KeyMsg{Type: tea.KeyShiftTab})
	req := f.waitMethod("session/set_mode")
	if !strings.Contains(string(req.Params), `"modeId":"auto-approve"`) {
		t.Fatalf("set_mode params = %s, want the mode after smart-approve", req.Params)
	}
	d.until("mode in title", func(m Model) bool { return strings.Contains(m.View(), "auto-approve") })
}

func TestAuthErrorShowsLoginHint(t *testing.T) {
	f := newFakeACP(t, true)
	m := detectModel([]agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/vibe", Found: true, ACPPath: "/bin/vibe-acp"}})
	m.startACP = func(path, cwd string) (chatClient, error) { return f.client, nil }
	d := newDriver(t, m)
	d.press(keyRune('j'))
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("login hint", func(m Model) bool { return strings.Contains(m.View(), "Not logged in.") })
	v := d.m.View()
	if !strings.Contains(v, "yourself to sign in") || !strings.Contains(v, "enter: pick another agent") {
		t.Fatalf("view lacks the login instructions or the exit hint:\n%s", v)
	}
}

func TestAgentExitShowsEndedAndEnterReturnsPicker(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	// The agent closes its stdout: the client's event stream ends.
	f.out.(*io.PipeWriter).Close()
	d.until("ended pane", func(m Model) bool { return m.cur().panes[0].exited })
	v := d.m.View()
	if !strings.Contains(v, "chat · ended") || !strings.Contains(v, "enter: pick another agent") {
		t.Fatalf("ended pane view:\n%s", v)
	}
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	if d.m.cur().panes[0].kind != kindPicker {
		t.Fatalf("pane kind = %v, want picker", d.m.cur().panes[0].kind)
	}
}

func TestClosingChatCancelsRunningTurn(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	d.typeText("slow")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("busy", func(m Model) bool { return m.cur().panes[0].chat.busy })
	// ctrl-a x closes the pane: the Cmd cancels the turn, then closes the client.
	d.press(tea.KeyMsg{Type: tea.KeyCtrlA})
	d.press(keyRune('x'))
	d.press(keyRune('y')) // the close asks first while the turn runs
	f.waitMethod("session/cancel")
}

func TestPrefixKeysWorkInChatPane(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	next := prefixed(t, d.m, '|')
	if len(next.cur().panes) != 2 {
		t.Fatalf("panes = %d after ctrl-a |, want 2", len(next.cur().panes))
	}
}

func TestChatViewIsExactWindowSize(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	d.typeText("ping")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("reply", func(m Model) bool { return strings.Contains(m.View(), "pong") })
	d.m = sized(d.m, 60, 20)
	checkFrame(t, d.m, 60, 20)

	f2 := newFakeACP(t, false)
	d2 := chatModel(t, f2)
	d2.typeText("perm")
	d2.press(tea.KeyMsg{Type: tea.KeyEnter})
	d2.until("permission box", func(m Model) bool { return len(m.cur().panes[0].chat.perms) == 1 })
	d2.m = sized(d2.m, 40, 12)
	checkFrame(t, d2.m, 40, 12)
	d2.m = sized(d2.m, 30, 8)
	checkFrame(t, d2.m, 30, 8)
}

func TestChatStartErrorWithoutAuthShowsStderr(t *testing.T) {
	m := detectModel([]agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/vibe", Found: true, ACPPath: "/bin/vibe-acp"}})
	m.startACP = func(path, cwd string) (chatClient, error) {
		return nil, io.ErrUnexpectedEOF
	}
	d := newDriver(t, m)
	d.press(keyRune('j'))
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("start error", func(m Model) bool { return m.cur().panes[0].exited })
	if v := d.m.View(); !strings.Contains(v, "agent error") {
		t.Fatalf("start error not shown:\n%s", v)
	}
}

// A turn that ends while its permission prompt is still open drops the prompt,
// and the agent's request gets the cancelled outcome, not a digit's answer.
func TestTurnEndDropsOpenPermissionPrompt(t *testing.T) {
	f := newFakeACP(t, false)
	f.gate = make(chan struct{})
	d := chatModel(t, f)
	d.typeText("perm-end")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("permission box", func(m Model) bool { return len(m.cur().panes[0].chat.perms) == 1 })
	close(f.gate)
	d.until("turn end", func(m Model) bool { return !m.cur().panes[0].chat.busy })
	reply := f.waitSeen("cancelled permission reply", func(m wire) bool { return m.Method == "" && string(m.ID) == "900" })
	if !strings.Contains(string(reply.Result), `"cancelled"`) {
		t.Fatalf("reply = %s, want outcome cancelled", reply.Result)
	}
	if n := len(d.m.cur().panes[0].chat.perms); n != 0 {
		t.Fatalf("%d permission prompts left after the turn ended", n)
	}
	d.press(keyRune('2'))
	timeout := time.After(200 * time.Millisecond)
	for {
		select {
		case m := <-f.seen:
			if m.Method == "" && string(m.ID) == "900" {
				t.Fatalf("a digit answered a dropped prompt: %s", m.Result)
			}
		case <-timeout:
			return
		}
	}
}

// An ACP prompt that finishes reading attachments after the agent has exited
// sends nothing: the pane says so and is not left busy.
func TestAttachReadyAfterAgentExitSendsNothing(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	f.out.(*io.PipeWriter).Close()
	d.until("ended pane", func(m Model) bool { return m.cur().panes[0].exited })
	p := d.m.cur().panes[0]
	p.chat.attaching = true
	next, cmd := d.m.Update(attachReadyMsg{pane: p.id, sess: p.sess, text: "read @main.go"})
	d.m = next.(Model)
	d.run(cmd)
	c := d.m.cur().panes[0].chat
	if c.busy || c.attaching {
		t.Fatalf("busy=%v attaching=%v after an attach for an exited agent", c.busy, c.attaching)
	}
	if v := d.m.View(); !strings.Contains(v, "not sent: the agent has exited") {
		t.Fatalf("no notice for the unsent prompt:\n%s", v)
	}
	timeout := time.After(200 * time.Millisecond)
	for {
		select {
		case m := <-f.seen:
			if m.Method == "session/prompt" {
				t.Fatal("a prompt was sent to an exited agent")
			}
		case <-timeout:
			return
		}
	}
}

// retryCount is how many "agent retrying" events the auto-resume history holds.
func retryCount(m Model) int {
	n := 0
	for _, e := range m.resumeLog {
		if e.kind == evRetrying {
			n++
		}
	}
	return n
}

func TestRetryLabel(t *testing.T) {
	cases := []struct{ cat, detail, want string }{
		{"rate_limited", "HTTP 429", "retrying · rate limited (HTTP 429)"},
		{"new_kind", "", "retrying · new kind"},
		{"", "", "retrying"},
	}
	for _, c := range cases {
		if got := retryLabel(c.cat, c.detail); got != c.want {
			t.Errorf("retryLabel(%q, %q) = %q, want %q", c.cat, c.detail, got, c.want)
		}
	}
}

// A provider retry shows in the status and the title while the turn runs. The
// badge stays working and auto-resume is not armed. The next streamed text clears it.
func TestAgentRetryShowsStatusThenContentClearsIt(t *testing.T) {
	f := newFakeACP(t, false)
	f.gate = make(chan struct{})
	d := chatModel(t, f)
	d.typeText("retry")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("retry status", func(m Model) bool { return strings.Contains(m.View(), "retrying · rate limited (HTTP 429)") })
	p := d.m.cur().panes[0]
	if chatBadge(p.chat) != badgeWorking {
		t.Fatalf("badge = %v during a retry, want badgeWorking", chatBadge(p.chat))
	}
	if p.limit != nil {
		t.Fatalf("a provider retry armed auto-resume")
	}
	if got := retryCount(d.m); got != 1 {
		t.Fatalf("history has %d agent retrying events, want 1", got)
	}
	close(f.gate)
	d.until("streamed text", func(m Model) bool { return strings.Contains(m.View(), "back on track") })
	if got := d.m.cur().panes[0].chat.retry; got != "" {
		t.Fatalf("retry = %q after streamed text, want cleared", got)
	}
}

// The turn ending clears a retry that streamed no content.
func TestAgentRetryClearedByTurnEnd(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	d.typeText("retry-end")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("turn ended", func(m Model) bool { return !m.cur().panes[0].chat.busy })
	if got := d.m.cur().panes[0].chat.retry; got != "" {
		t.Fatalf("retry = %q after the turn ended, want cleared", got)
	}
	if got := retryCount(d.m); got != 1 {
		t.Fatalf("history has %d agent retrying events, want 1", got)
	}
}

// A retry notice for another session is ignored: no status, no history event.
func TestAgentRetryOfAnotherSessionIsIgnored(t *testing.T) {
	f := newFakeACP(t, false)
	f.gate = make(chan struct{})
	d := chatModel(t, f)
	d.typeText("retry-other")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	close(f.gate)
	d.until("turn ended", func(m Model) bool { return !m.cur().panes[0].chat.busy })
	if got := retryCount(d.m); got != 0 {
		t.Fatalf("history has %d agent retrying events for another session, want 0", got)
	}
}

// A turn logs its first retry only, and a hostile detail reaches the status
// masked and cut. The next turn logs its own retry.
func TestAgentRetryLogsOncePerTurnAndSanitizesDetail(t *testing.T) {
	f := newFakeACP(t, false)
	f.gate = make(chan struct{})
	d := chatModel(t, f)
	d.typeText("retry-twice")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("second retry status", func(m Model) bool { return strings.Contains(m.cur().panes[0].chat.retry, "overloaded") })
	c := d.m.cur().panes[0].chat
	if strings.ContainsAny(c.retry, "\x1b\a\n‮") || strings.Contains(c.retry, "pwned") || strings.Contains(c.retry, "abcdefghijklmnop") {
		t.Fatalf("retry status not sanitized: %q", c.retry)
	}
	detail := strings.TrimSuffix(c.retry[strings.Index(c.retry, " (")+2:], ")")
	if n := utf8.RuneCountInString(detail); n > 40 {
		t.Fatalf("detail is %d runes, want at most 40: %q", n, detail)
	}
	if got := retryCount(d.m); got != 1 {
		t.Fatalf("history has %d agent retrying events for one turn, want 1", got)
	}
	close(f.gate)
	d.until("turn ended", func(m Model) bool { return !m.cur().panes[0].chat.busy })
	if got := retryCount(d.m); got != 1 {
		t.Fatalf("history has %d events after the turn, want 1", got)
	}
	f.gate = make(chan struct{})
	d.typeText("retry")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("second turn retry status", func(m Model) bool { return strings.Contains(m.cur().panes[0].chat.retry, "rate limited") })
	if got := retryCount(d.m); got != 2 {
		t.Fatalf("history has %d agent retrying events for two turns, want 2", got)
	}
	close(f.gate)
	d.until("second turn ended", func(m Model) bool { return !m.cur().panes[0].chat.busy })
}

// A resumed ACP pane takes the agent's prompt capabilities from initialize, as
// a fresh one does, so @file attachments are sent the same way.
func TestResumedChatTakesPromptCapabilities(t *testing.T) {
	f := newFakeACP(t, false)
	f.resumable = true
	f.embedded = true
	start := func(path, cwd string) (chatClient, error) { return f.client, nil }
	msg := chatResumeCmd(1, 0, "agent", fakeSession, t.TempDir(), start)()
	started, ok := msg.(chatStartedMsg)
	if !ok {
		t.Fatalf("resume returned %T, want chatStartedMsg", msg)
	}
	if started.err != nil {
		t.Fatalf("resume failed: %v", started.err)
	}
	if !started.caps.EmbeddedContext {
		t.Fatal("resumed pane did not take embeddedContext from initialize")
	}
}
