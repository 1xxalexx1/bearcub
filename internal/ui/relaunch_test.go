//go:build unix

package ui

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/resume"
)

// relaunchRig is a vibe chat whose agents are fakes started in order: fakes[0]
// is the first process, fakes[1] the relaunch. fail makes the relaunch fail to
// start. The chat is ready, and its pane has auto-resume on.
func relaunchRig(t *testing.T, resumable bool, fail bool) (*driver, *[]*fakeACP, chan string) {
	t.Helper()
	loaded := make(chan string, 4)
	var fakes []*fakeACP
	list := []agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/vibe", Found: true, ACPPath: "/bin/vibe-acp"}}
	m := detectModel(list)
	cfg := resume.Defaults()
	cfg.Enabled = true
	m.resumeCfg = cfg
	m.after = recordAfter(&scheduled{})
	m.startACP = func(path, cwd string) (chatClient, error) {
		if len(fakes) == 1 && fail {
			return nil, errors.New("no such binary")
		}
		f := newFakeACP(t, false)
		f.resumable = resumable
		f.loaded = loaded
		fakes = append(fakes, f)
		return f.client, nil
	}
	d := newDriver(t, m)
	d.press(keyRune('j'))
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("chat to be ready", func(m Model) bool {
		p := m.cur().panes[0]
		return p.kind == kindChat && p.chat != nil && p.chat.ready
	})
	return d, &fakes, loaded
}

// killAndFire ends the first process of the chat, then fires episode 42 of
// pane 1 as the scheduler would.
func killAndFire(t *testing.T, d *driver, fakes *[]*fakeACP) {
	t.Helper()
	(*fakes)[0].client.Close()
	d.until("chat process to end", func(m Model) bool { return m.cur().panes[0].exited })
	p := &d.m.cur().panes[0]
	p.limit = &limitState{id: 42, scheduled: true, at: t0}
	p.autoResume = true
	next, cmd := d.m.Update(resumeMsg{pane: p.id, episode: 42})
	d.m = next.(Model)
	d.run(cmd)
}

// promptText is the text of the session/prompt a fake received.
func promptText(t *testing.T, f *fakeACP) string {
	t.Helper()
	w := f.waitMethod("session/prompt")
	var p struct {
		Prompt []struct {
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if err := json.Unmarshal(w.Params, &p); err != nil || len(p.Prompt) == 0 {
		t.Fatalf("session/prompt params %s", w.Params)
	}
	return p.Prompt[0].Text
}

func TestChatRelaunchLoadsSessionAndSendsMessage(t *testing.T) {
	d, fakes, loaded := relaunchRig(t, true, false)
	killAndFire(t, d, fakes)
	if !strings.Contains(d.m.notice, "relaunched with session/load") {
		t.Fatalf("notice = %q", d.m.notice)
	}
	d.until("the relaunched chat to be ready", func(m Model) bool {
		p := m.cur().panes[0]
		return p.kind == kindChat && p.chat != nil && p.chat.ready && !p.exited
	})
	select {
	case sid := <-loaded:
		if sid != fakeSession {
			t.Fatalf("session/load for %q, want %q", sid, fakeSession)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session/load was never sent to the relaunched agent")
	}
	if len(*fakes) != 2 {
		t.Fatalf("started %d agents, want 2", len(*fakes))
	}
	if got := promptText(t, (*fakes)[1]); got != "continue" {
		t.Fatalf("relaunched agent got prompt %q, want continue", got)
	}
	p := d.m.cur().panes[0]
	if !p.autoResume || p.attempts != 1 || p.limit != nil || p.relaunchText != "" {
		t.Fatalf("pane after relaunch: autoResume=%v attempts=%d limit=%v relaunchText=%q", p.autoResume, p.attempts, p.limit, p.relaunchText)
	}
}

func TestChatRelaunchStartsFreshWithoutSessionLoad(t *testing.T) {
	d, fakes, loaded := relaunchRig(t, false, false)
	killAndFire(t, d, fakes)
	if !strings.Contains(d.m.notice, "relaunched fresh (no session/load)") {
		t.Fatalf("notice = %q", d.m.notice)
	}
	d.until("the relaunched chat to be ready", func(m Model) bool {
		p := m.cur().panes[0]
		return p.kind == kindChat && p.chat != nil && p.chat.ready && !p.exited
	})
	if len(*fakes) != 2 {
		t.Fatalf("started %d agents, want 2", len(*fakes))
	}
	if got := promptText(t, (*fakes)[1]); got != "continue" {
		t.Fatalf("relaunched agent got prompt %q, want continue", got)
	}
	select {
	case sid := <-loaded:
		t.Fatalf("session/load sent to an agent without loadSession: %q", sid)
	default:
	}
	if d.m.cur().panes[0].chat.sessionID == "" {
		t.Fatal("a fresh chat has no session id")
	}
}

func TestChatRelaunchFailureSendsNothing(t *testing.T) {
	d, fakes, _ := relaunchRig(t, true, true)
	killAndFire(t, d, fakes)
	d.until("the failed relaunch to be reported", func(m Model) bool {
		return strings.Contains(m.notice, "did not start, message not sent")
	})
	if p := d.m.cur().panes[0]; p.relaunchText != "" || !p.exited {
		t.Fatalf("pane after failed relaunch: relaunchText=%q exited=%v", p.relaunchText, p.exited)
	}
}

func TestChatEndedWithoutPendingResumeStaysEnded(t *testing.T) {
	d, fakes, _ := relaunchRig(t, true, false)
	(*fakes)[0].client.Close()
	d.until("chat process to end", func(m Model) bool { return m.cur().panes[0].exited })
	if len(*fakes) != 1 {
		t.Fatalf("an ended chat was relaunched with no resume pending: %d starts", len(*fakes))
	}
}

// Turning auto-resume off while the relaunch is queued drops the message: the
// new process starts and gets no prompt.
func TestToggleOffDuringChatRelaunchDropsMessage(t *testing.T) {
	d, fakes, _ := relaunchRig(t, true, false)
	(*fakes)[0].client.Close()
	d.until("chat process to end", func(m Model) bool { return m.cur().panes[0].exited })
	p := &d.m.cur().panes[0]
	p.limit = &limitState{id: 42, scheduled: true, at: t0}
	p.autoResume = true
	next, cmd := d.m.Update(resumeMsg{pane: p.id, episode: 42})
	d.m = next.(Model)
	d.run(cmd)
	if d.m.cur().panes[0].relaunchText == "" {
		t.Fatal("relaunch was not queued")
	}
	d.press(ctrlA())
	d.press(keyRune('R'))
	if p := d.m.cur().panes[0]; p.autoResume || p.relaunchText != "" {
		t.Fatalf("after toggle off: autoResume=%v relaunchText=%q", p.autoResume, p.relaunchText)
	}
	d.until("the relaunched chat to be ready", func(m Model) bool {
		p := m.cur().panes[0]
		return p.kind == kindChat && p.chat != nil && p.chat.ready
	})
	if p := d.m.cur().panes[0]; p.chat.busy || strings.Contains(d.m.notice, "sent") {
		t.Fatalf("message sent after auto-resume was turned off: busy=%v notice=%q", p.chat.busy, d.m.notice)
	}
}

// A key typed into the chat while its relaunch is starting cancels the queued
// message. The key itself is still dropped, because the chat is not ready.
func TestTypingDuringChatRelaunchCancelsMessage(t *testing.T) {
	d, fakes, _ := relaunchRig(t, true, false)
	killAndFire(t, d, fakes)
	p := &d.m.cur().panes[0]
	if p.chat == nil || p.chat.ready || p.relaunchText == "" {
		t.Fatalf("precondition: relaunch not starting (chat %v, relaunchText %q)", p.chat != nil && p.chat.ready, p.relaunchText)
	}
	d.press(keyRune('x'))
	if p := d.m.cur().panes[0]; p.relaunchText != "" {
		t.Fatalf("typing did not cancel the queued message: relaunchText %q", p.relaunchText)
	}
	if want := "auto-resume cancelled: you typed in this pane"; d.m.notice != want {
		t.Fatalf("notice = %q, want %q", d.m.notice, want)
	}
	if got := d.m.cur().panes[0].chat.input.Value(); got != "" {
		t.Fatalf("key typed while starting reached the input: %q", got)
	}
	d.until("the relaunched chat to be ready", func(m Model) bool {
		p := m.cur().panes[0]
		return p.kind == kindChat && p.chat != nil && p.chat.ready
	})
	if p := d.m.cur().panes[0]; p.chat.busy {
		t.Fatal("the cancelled message was sent after the relaunch")
	}
}

// A resume that fires while quitting starts nothing and drops the queued message.
func TestResumeDuringQuitStartsNothing(t *testing.T) {
	d, fakes, _ := relaunchRig(t, true, false)
	(*fakes)[0].client.Close()
	d.until("chat process to end", func(m Model) bool { return m.cur().panes[0].exited })
	p := &d.m.cur().panes[0]
	p.limit = &limitState{id: 42, scheduled: true, at: t0}
	p.autoResume = true
	p.relaunchText = "stale"
	d.m.quitting = true
	next, cmd := d.m.Update(resumeMsg{pane: p.id, episode: 42})
	d.m = next.(Model)
	runNow(cmd)
	if p := d.m.cur().panes[0]; p.relaunchText != "" || p.starting || !p.exited {
		t.Fatalf("during quit: relaunchText=%q starting=%v exited=%v", p.relaunchText, p.starting, p.exited)
	}
	if len(*fakes) != 1 {
		t.Fatalf("a process was started during quit: %d starts", len(*fakes))
	}
}

// runNow runs c and the commands of its batch in this goroutine, so a process
// that a command starts is counted before the test checks.
func runNow(c tea.Cmd) {
	if c == nil {
		return
	}
	if b, ok := c().(tea.BatchMsg); ok {
		for _, sub := range b {
			runNow(sub)
		}
	}
}

// countEvents counts the history events whose detail is exactly detail.
func countEvents(log []resumeEvent, detail string) int {
	n := 0
	for _, e := range log {
		if e.detail == detail {
			n++
		}
	}
	return n
}

// A chat that ends while a pause holds its queued relaunch message drops that
// message: the queue is cleared and the history says "not resumed: chat ended"
// exactly once. Before, the message stayed queued on the ended pane.
func TestChatEndsDuringPauseDropsQueuedMessage(t *testing.T) {
	d, fakes, _ := relaunchRig(t, true, false)
	next, _ := d.m.toggleAutoResumePause()
	d.m = next
	p := &d.m.cur().panes[0]
	p.relaunchText = "continue"
	(*fakes)[0].client.Close()
	d.until("chat process to end", func(m Model) bool { return m.cur().panes[0].exited })
	p = &d.m.cur().panes[0]
	if p.relaunchText != "" {
		t.Fatalf("queued message survived the chat end: %q", p.relaunchText)
	}
	if n := countEvents(d.m.resumeLog, "not resumed: chat ended"); n != 1 {
		t.Fatalf("history has %d \"not resumed: chat ended\" events, want 1", n)
	}
	if len(*fakes) != 1 {
		t.Fatalf("an ended chat was started again: %d starts", len(*fakes))
	}
}
