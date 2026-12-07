//go:build unix

package ui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/chat"
	"github.com/1xxalexx1/bearcub/internal/claudejson"
	"github.com/1xxalexx1/bearcub/internal/resume"
)

// fakeClaude is an in-memory chatBackend. The test emits claudejson events
// into it, as the real process's stdout would.
type fakeClaude struct {
	ch      chan any
	mu      sync.Mutex
	sent    []string
	cancels int
	closed  bool
	exitErr error
	stderr  string
	once    sync.Once
}

func newFakeClaude() *fakeClaude { return &fakeClaude{ch: make(chan any, 64)} }

func (f *fakeClaude) emit(ev claudejson.Event) { f.ch <- ev }

// exit ends the stream the way a process exit does.
func (f *fakeClaude) exit(err error, stderr string) {
	f.mu.Lock()
	f.exitErr, f.stderr = err, stderr
	f.mu.Unlock()
	f.Close()
}

func (f *fakeClaude) Next() (any, bool) {
	ev, ok := <-f.ch
	return ev, ok
}

func (f *fakeClaude) Prompt(text string) (acp.StopReason, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, text)
	return "", true, nil
}

func (f *fakeClaude) Cancel() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels++
	return nil
}

func (f *fakeClaude) SetMode(context.Context, string) error { return errNoInPlaceMode }

func (f *fakeClaude) Err() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exitErr
}

func (f *fakeClaude) Stderr() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stderr
}

func (f *fakeClaude) Close() {
	f.once.Do(func() {
		f.mu.Lock()
		f.closed = true
		f.mu.Unlock()
		close(f.ch)
	})
}

func (f *fakeClaude) state() (sent []string, cancels int, closed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sent...), f.cancels, f.closed
}

// claudeRig records the claude processes a test starts.
type claudeRig struct {
	t      *testing.T
	mu     sync.Mutex
	fakes  []*fakeClaude
	starts []claudejson.Options
	err    error
}

func (r *claudeRig) start(path, cwd string, o claudejson.Options) (chatBackend, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if path != "/bin/claude" {
		r.t.Errorf("started %q, want the claude binary", path)
	}
	if r.err != nil {
		return nil, r.err
	}
	r.starts = append(r.starts, o)
	f := newFakeClaude()
	r.fakes = append(r.fakes, f)
	return f, nil
}

func (r *claudeRig) count() (starts int, last *fakeClaude) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.fakes) > 0 {
		last = r.fakes[len(r.fakes)-1]
	}
	return len(r.starts), last
}

func (r *claudeRig) opts(i int) claudejson.Options {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.starts[i]
}

func (r *claudeRig) fake(i int) *fakeClaude {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fakes[i]
}

var claudeList = []agents.Agent{{Name: "claude", Binary: "claude", Path: "/bin/claude", Found: true, StreamJSON: true}}

// claudeDriver opens the stream-json row of the picker and waits until the
// fake process is running. mutate may change the model first.
func claudeDriver(t *testing.T, rig *claudeRig, mutate func(*Model)) *driver {
	t.Helper()
	m := detectModel(claudeList)
	m.startClaude = rig.start
	if mutate != nil {
		mutate(&m)
	}
	d := newDriver(t, m)
	d.press(keyRune('j')) // onto the stream-json row
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("claude pane ready", func(m Model) bool {
		p := m.cur().panes[0]
		return p.kind == kindChat && p.chat != nil && p.chat.ready && p.chat.client != nil
	})
	return d
}

func pane0(d *driver) *pane { return &d.m.cur().panes[0] }

// waitSent waits until f has been sent n prompts.
func waitSent(t *testing.T, f *fakeClaude, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if sent, _, _ := f.state(); len(sent) >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d prompts", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// sendTurn types text and sends it, then waits until the pane is busy.
func sendTurn(d *driver, text string) {
	d.typeText(text)
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("turn to start", func(m Model) bool { return m.cur().panes[0].chat.busy })
}

func TestPickerShowsStreamRowOnlyWhenClaudeFound(t *testing.T) {
	with := detectModel(claudeList)
	if v := with.View(); !strings.Contains(v, "claude · chat (stream-json)") {
		t.Fatalf("picker without the stream-json row:\n%s", v)
	}
	noStream := detectModel([]agents.Agent{{Name: "claude", Binary: "claude", Path: "/bin/claude", Found: true}})
	if v := noStream.View(); strings.Contains(v, "stream-json") {
		t.Fatalf("stream-json row shown for an agent without the mode:\n%s", v)
	}
	missing := detectModel([]agents.Agent{{Name: "claude", Binary: "claude", StreamJSON: true}})
	if v := missing.View(); strings.Contains(v, "stream-json") {
		t.Fatalf("stream-json row shown with claude missing:\n%s", v)
	}
}

func TestClaudeStartUsesNoPromptsAndTitleFollowsInit(t *testing.T) {
	rig := &claudeRig{t: t}
	d := claudeDriver(t, rig, nil)
	starts, _ := rig.count()
	if starts != 1 {
		t.Fatalf("starts = %d, want 1", starts)
	}
	if o := rig.opts(0); o.PermissionPrompts != "none" || o.PermissionMode != "" || o.Resume != "" {
		t.Fatalf("first start options = %+v, want prompts none and the user's mode", o)
	}
	if got := chatTitleBase(*pane0(d)); got != "Claude Code · chat" {
		t.Fatalf("title before init = %q", got)
	}

	_, f := rig.count()
	f.emit(claudejson.Init{SessionID: "sess-1", Model: "claude-test", PermissionMode: "default"})
	d.until("init to be applied", func(m Model) bool { return m.cur().panes[0].chat.model != "" })
	if got := chatTitleBase(*pane0(d)); got != "Claude Code · chat · claude-test · default" {
		t.Fatalf("title = %q", got)
	}
	if !strings.Contains(d.m.View(), "Claude Code · chat · claude-test · default") {
		t.Fatalf("title not drawn:\n%s", d.m.View())
	}
}

func TestClaudeTurnMapsEventsAndEndsWithCost(t *testing.T) {
	rig := &claudeRig{t: t}
	d := claudeDriver(t, rig, nil)
	_, f := rig.count()
	f.emit(claudejson.Init{SessionID: "sess-1", Model: "m", PermissionMode: "acceptEdits"})
	d.until("init", func(m Model) bool { return m.cur().panes[0].chat.model == "m" })

	sendTurn(d, "list files")
	waitSent(t, f, 1)
	if sent, _, _ := f.state(); sent[0] != "list files" {
		t.Fatalf("sent = %q, want the typed prompt", sent)
	}
	f.emit(claudejson.TextDelta{MessageID: "a", Index: 0, Text: "Let me "})
	f.emit(claudejson.TextDelta{MessageID: "a", Index: 0, Text: "look."})
	f.emit(claudejson.ToolUse{ID: "t1", Name: "Bash", Input: []byte(`{"command":"ls -la"}`)})
	f.emit(claudejson.ToolResult{ToolUseID: "t1", Content: "a.go"})
	f.emit(claudejson.Result{Subtype: "success", SessionID: "sess-1", TotalCostUSD: 0.0123,
		Usage: claudejson.Usage{InputTokens: 15, OutputTokens: 5}})
	d.until("turn to end", func(m Model) bool { return !m.cur().panes[0].chat.busy })

	c := pane0(d).chat
	if !c.done || c.failed {
		t.Fatalf("done=%v failed=%v, want done", c.done, c.failed)
	}
	if got := chatBadge(c); got != badgeDone {
		t.Fatalf("badge = %v, want done", got)
	}
	items := c.t.Items
	if len(items) != 3 {
		t.Fatalf("items = %d, want user, text, tool", len(items))
	}
	if u, ok := items[0].(*chat.UserMessage); !ok || u.Text != "list files" {
		t.Errorf("item 0 = %#v", items[0])
	}
	if a, ok := items[1].(*chat.AgentMessage); !ok || a.Text != "Let me look." {
		t.Errorf("item 1 = %#v", items[1])
	}
	if tc, ok := items[2].(*chat.ToolCall); !ok || tc.Title != "Bash: ls -la" || tc.Status != "completed" {
		t.Errorf("item 2 = %#v", items[2])
	}
	if !strings.Contains(d.m.View(), "$0.0123") {
		t.Fatalf("cost missing from the footer:\n%s", d.m.View())
	}
}

func TestClaudeErrorResultIsFailureWithNotice(t *testing.T) {
	rig := &claudeRig{t: t}
	d := claudeDriver(t, rig, nil)
	_, f := rig.count()
	sendTurn(d, "go")
	f.emit(claudejson.Result{Subtype: "error_max_turns", IsError: true, Result: "stopped at the turn limit"})
	d.until("turn to fail", func(m Model) bool { return !m.cur().panes[0].chat.busy })
	c := pane0(d).chat
	if !c.failed || chatBadge(c) != badgeError {
		t.Fatalf("failed=%v badge=%v, want error", c.failed, chatBadge(c))
	}
	if !strings.Contains(d.m.View(), "turn failed (error_max_turns)") {
		t.Fatalf("notice missing:\n%s", d.m.View())
	}
}

func TestClaudeProcessExitThenPromptRestartsWithResume(t *testing.T) {
	rig := &claudeRig{t: t}
	d := claudeDriver(t, rig, nil)
	_, f1 := rig.count()
	f1.emit(claudejson.Init{SessionID: "sess-1", Model: "m", PermissionMode: "default"})
	d.until("init", func(m Model) bool { return m.cur().panes[0].chat.model == "m" })
	sendTurn(d, "first")
	f1.emit(claudejson.Result{Subtype: "success", SessionID: "sess-1"})
	d.until("first turn", func(m Model) bool { return !m.cur().panes[0].chat.busy })

	f1.exit(nil, "")
	d.until("process gone", func(m Model) bool { return m.cur().panes[0].chat.client == nil })
	p := pane0(d)
	if p.exited || p.chat.failed {
		t.Fatalf("a clean process exit must not end the pane: exited=%v failed=%v", p.exited, p.chat.failed)
	}
	if got := chatTitleBase(*p); !strings.Contains(got, "not running") {
		t.Fatalf("title = %q, want not running", got)
	}

	sendTurn(d, "second")
	d.until("restarted process", func(m Model) bool {
		n, cur := rig.count()
		return n == 2 && cur != nil && m.cur().panes[0].chat.client == cur
	})
	starts, f2 := rig.count()
	if starts != 2 {
		t.Fatalf("starts = %d, want 2", starts)
	}
	if o := rig.opts(1); o.Resume != "sess-1" || o.PermissionPrompts != "none" {
		t.Fatalf("restart options = %+v, want --resume sess-1 and prompts none", o)
	}
	waitSent(t, f2, 1)
	if sent, _, _ := f2.state(); sent[0] != "second" {
		t.Fatalf("restarted process got %q, want the prompt", sent)
	}
	f2.emit(claudejson.Result{Subtype: "success", SessionID: "sess-1"})
	d.until("second turn", func(m Model) bool { return !m.cur().panes[0].chat.busy })
	if !pane0(d).chat.done {
		t.Fatal("second turn should be done")
	}
}

func TestShiftTabRestartsWithResumeAndCyclesSafeModes(t *testing.T) {
	rig := &claudeRig{t: t}
	d := claudeDriver(t, rig, nil)
	_, f1 := rig.count()
	f1.emit(claudejson.Init{SessionID: "sess-1", Model: "m", PermissionMode: "default"})
	d.until("init", func(m Model) bool { return m.cur().panes[0].chat.model == "m" })

	want := []string{"acceptEdits", "plan", "manual", "acceptEdits"}
	prev := f1
	for i, mode := range want {
		d.press(tea.KeyMsg{Type: tea.KeyShiftTab})
		idx := i + 1
		d.until("restart for "+mode, func(m Model) bool {
			n, cur := rig.count()
			return n == idx+1 && cur != nil && m.cur().panes[0].chat.client == cur
		})
		if _, _, closed := prev.state(); !closed {
			t.Fatalf("mode %s: the previous process was not closed", mode)
		}
		o := rig.opts(idx)
		if o.PermissionMode != mode || o.Resume != "sess-1" || o.PermissionPrompts != "none" {
			t.Fatalf("restart %d options = %+v, want mode %s resuming sess-1", idx, o, mode)
		}
		if got := pane0(d).chat.t.Mode; got != mode {
			t.Fatalf("title mode = %q, want %s", got, mode)
		}
		_, prev = rig.count()
	}
	for i := 0; i < rig.countStarts(); i++ {
		if m := rig.opts(i).PermissionMode; m == "bypassPermissions" || m == "dontAsk" {
			t.Fatalf("start %d used %s", i, m)
		}
	}
}

func (r *claudeRig) countStarts() int {
	n, _ := r.count()
	return n
}

func TestShiftTabRefusedWhileTurnRuns(t *testing.T) {
	rig := &claudeRig{t: t}
	d := claudeDriver(t, rig, nil)
	_, f := rig.count()
	f.emit(claudejson.Init{SessionID: "sess-1", PermissionMode: "default"})
	d.until("init", func(m Model) bool { return m.cur().panes[0].chat.t.Mode == "default" })
	sendTurn(d, "long")
	d.press(tea.KeyMsg{Type: tea.KeyShiftTab})
	if n, _ := rig.count(); n != 1 {
		t.Fatalf("a mode change started a process during a turn: starts=%d", n)
	}
	if !strings.Contains(d.m.notice, "wait for the turn") {
		t.Fatalf("notice = %q", d.m.notice)
	}
}

func TestEscDuringClaudeTurnInterrupts(t *testing.T) {
	rig := &claudeRig{t: t}
	d := claudeDriver(t, rig, nil)
	_, f := rig.count()
	sendTurn(d, "slow")
	d.press(tea.KeyMsg{Type: tea.KeyEsc})
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, cancels, _ := f.state()
		if cancels == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("cancels = %d, want 1", cancels)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestClaudeLimitInExitedProcessAutoResumesWithResume(t *testing.T) {
	rig := &claudeRig{t: t}
	var s scheduled
	cfg := resume.Defaults()
	cfg.Enabled = true
	d := claudeDriver(t, rig, func(m *Model) {
		m.resumeCfg = cfg
		m.after = recordAfter(&s)
	})
	_, f1 := rig.count()
	f1.emit(claudejson.Init{SessionID: "sess-9", PermissionMode: "default"})
	d.until("init", func(m Model) bool { return m.cur().panes[0].chat.t.Mode == "default" })
	sendTurn(d, "work")
	f1.exit(errors.New("exit status 1"), "Claude usage limit reached.")
	d.until("limit recorded", func(m Model) bool { return m.cur().panes[0].limit != nil })
	if got := lastDelay(t, &s); got != 30*time.Minute {
		t.Fatalf("delay = %v, want the 30m fallback", got)
	}
	if !pane0(d).autoResume {
		t.Fatal("auto-resume should be on")
	}

	ep := pane0(d).limit.id
	next, cmd := d.m.Update(resumeMsg{pane: pane0(d).id, episode: ep})
	d.m = next.(Model)
	d.run(cmd)
	d.until("resumed process", func(m Model) bool {
		n, cur := rig.count()
		return n == 2 && cur != nil && m.cur().panes[0].chat.client == cur
	})
	if o := rig.opts(1); o.Resume != "sess-9" {
		t.Fatalf("resume options = %+v, want --resume sess-9", o)
	}
	_, f2 := rig.count()
	if sent, _, _ := f2.state(); len(sent) != 1 || sent[0] != cfg.Message {
		t.Fatalf("restarted process got %q, want %q", sent, cfg.Message)
	}
}

func TestClaudeLimitInResultIsDetected(t *testing.T) {
	rig := &claudeRig{t: t}
	var s scheduled
	cfg := resume.Defaults()
	cfg.Enabled = true
	d := claudeDriver(t, rig, func(m *Model) {
		m.resumeCfg = cfg
		m.after = recordAfter(&s)
	})
	_, f := rig.count()
	sendTurn(d, "work")
	f.emit(claudejson.Result{Subtype: "error", IsError: true, Result: "Claude usage limit reached. Your limit will reset at 3pm."})
	d.until("limit recorded", func(m Model) bool { return m.cur().panes[0].limit != nil })
	if !pane0(d).limit.scheduled {
		t.Fatal("auto-resume should be armed")
	}
}

func TestClaudeStartFailureShowsErrorInTranscript(t *testing.T) {
	rig := &claudeRig{t: t, err: errors.New("exec: no such file")}
	m := detectModel(claudeList)
	m.startClaude = rig.start
	d := newDriver(t, m)
	d.press(keyRune('j'))
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("failure", func(m Model) bool { return m.cur().panes[0].chat != nil && m.cur().panes[0].chat.failed })
	if !strings.Contains(d.m.View(), "agent error: exec: no such file") {
		t.Fatalf("error missing:\n%s", d.m.View())
	}
}

func TestClaudeViewIsExactWindowSize(t *testing.T) {
	rig := &claudeRig{t: t}
	d := claudeDriver(t, rig, nil)
	_, f := rig.count()
	f.emit(claudejson.Init{SessionID: "sess-1", Model: "m", PermissionMode: "acceptEdits"})
	d.until("init", func(m Model) bool { return m.cur().panes[0].chat.model == "m" })
	sendTurn(d, "ping")
	f.emit(claudejson.TextDelta{MessageID: "x", Text: strings.Repeat("wide text ", 12)})
	f.emit(claudejson.Result{Subtype: "success", TotalCostUSD: 0.5})
	d.until("turn done", func(m Model) bool { return !m.cur().panes[0].chat.busy })
	d.m = sized(d.m, 60, 20)
	checkFrame(t, d.m, 60, 20)
	d.m = sized(d.m, 30, 9)
	checkFrame(t, d.m, 30, 9)
}

func TestClaudeModesNeverIncludeBypassOrDontAsk(t *testing.T) {
	forbidden := map[string]bool{"bypassPermissions": true, "dontAsk": true}
	mode := ""
	for i := 0; i < 10; i++ {
		mode = nextClaudeMode(mode)
		if forbidden[mode] {
			t.Fatalf("cycle reached %s", mode)
		}
	}
	for _, m := range append([]string{"", "default", "auto"}, claudeModes...) {
		o := claudeOptions("sess", m)
		if forbidden[o.PermissionMode] {
			t.Fatalf("options for %q passed %s", m, o.PermissionMode)
		}
		if o.PermissionPrompts != "none" {
			t.Fatalf("prompts = %q, want none", o.PermissionPrompts)
		}
	}
	if o := claudeOptions("", "default"); o.PermissionMode != "" {
		t.Fatalf("the user's mode must not be overridden, got %q", o.PermissionMode)
	}
}

func TestRestoredStreamLeafFindsStreamRowOnly(t *testing.T) {
	w := restoreSpec{agent: "claude", chat: true, stream: true}
	if w.rowKind() != rowStream {
		t.Fatalf("kind = %v, want stream", w.rowKind())
	}
	m := Model{agents: claudeList}
	if r, why := m.restoreRow(&w); why != "" || r.kind != rowStream {
		t.Fatalf("stream row not found on restore: kind %v, why %q", r.kind, why)
	}
	acp := restoreSpec{agent: "claude", chat: true}
	if _, why := m.restoreRow(&acp); why == "" {
		t.Fatal("claude has no ACP row")
	}
}

// A result whose fields did not decode still ends the turn; the part that did
// not read is a sanitized notice, not silence.
func TestClaudeResultDecodeErrorIsANotice(t *testing.T) {
	rig := &claudeRig{t: t}
	d := claudeDriver(t, rig, nil)
	_, f := rig.count()
	sendTurn(d, "go")
	f.emit(claudejson.Result{Subtype: "success", SessionID: "sess-1",
		DecodeErr: errors.New("duration_ms: \x1b]52;c;cGF3bg==\x07 cannot unmarshal")})
	d.until("turn to end", func(m Model) bool { return !m.cur().panes[0].chat.busy })
	c := pane0(d).chat
	if !c.done || c.failed {
		t.Fatalf("done=%v failed=%v, want done: the turn still ends", c.done, c.failed)
	}
	var found string
	for _, it := range c.t.Items {
		if n, ok := it.(*chat.Notice); ok && strings.Contains(n.Text, "partly unreadable") {
			found = n.Text
		}
	}
	if found == "" {
		t.Fatalf("no notice for the unreadable result: items %#v", c.t.Items)
	}
	if strings.ContainsAny(found, "\x1b\x07") || strings.Contains(found, "52;c") || !strings.Contains(found, "cannot unmarshal") {
		t.Fatalf("notice not sanitized or lost its text: %q", found)
	}
}
