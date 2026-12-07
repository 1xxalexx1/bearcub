//go:build unix

package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/resume"
)

// hermesModel is a model whose only agent is hermes with an ACP entrypoint,
// and whose chat starts the fake agent f.
func hermesModel(t *testing.T, f *fakeACP) *driver {
	t.Helper()
	list := []agents.Agent{{Name: "hermes", Binary: "hermes", Path: "/bin/hermes", Found: true, ACPPath: "/bin/hermes-acp"}}
	m := detectModel(list)
	m.startACP = func(path, cwd string) (chatClient, error) {
		if path != "/bin/hermes-acp" {
			t.Errorf("started %q, want /bin/hermes-acp", path)
		}
		return f.client, nil
	}
	d := newDriver(t, m)
	d.press(keyRune('j')) // onto the chat row
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	return d
}

// sentMethods drains every message the client has sent so far.
func (f *fakeACP) sentMethods() []string {
	var methods []string
	for {
		select {
		case m := <-f.seen:
			if m.Method != "" {
				methods = append(methods, m.Method)
			}
		case <-time.After(20 * time.Millisecond):
			return methods
		}
	}
}

func TestRegistryGivesHermesACPBinary(t *testing.T) {
	for _, s := range agents.Registry {
		if s.Name == "hermes" && s.ACPBinary != "hermes-acp" {
			t.Fatalf("hermes ACPBinary = %q, want hermes-acp", s.ACPBinary)
		}
	}
}

func TestHermesPickerRowIsChatACP(t *testing.T) {
	m := detectModel([]agents.Agent{{Name: "hermes", Binary: "hermes", Path: "/bin/hermes", Found: true, ACPPath: "/bin/hermes-acp"}})
	if v := m.View(); !strings.Contains(v, "hermes · chat (acp)") {
		t.Fatalf("picker has no hermes chat row:\n%s", v)
	}
}

// The open-chat flow is initialize and session/new only. bearcub never calls
// authenticate: login happens inside the vendor CLI (AGENTS.md rule 5).
func TestOpenHermesChatNeverAuthenticates(t *testing.T) {
	f := newFakeACP(t, false)
	f.noTitle = true
	f.agentName = "hermes-agent"
	d := hermesModel(t, f)
	d.until("hermes chat ready", func(m Model) bool {
		p := m.cur().panes[0]
		return p.kind == kindChat && p.chat != nil && p.chat.ready
	})
	methods := f.sentMethods()
	want := []string{"initialize", "session/new"}
	if strings.Join(methods, ",") != strings.Join(want, ",") {
		t.Fatalf("client sent %v, want %v", methods, want)
	}
	for _, m := range methods {
		if m == "authenticate" {
			t.Fatal("client sent authenticate")
		}
	}
}

func TestHermesTitleUsesPerAgentNameAndMode(t *testing.T) {
	f := newFakeACP(t, false)
	f.noTitle = true
	f.agentName = "hermes-agent"
	d := hermesModel(t, f)
	d.until("title", func(m Model) bool { return strings.Contains(m.View(), "Hermes · chat · smart-approve") })
	if v := d.m.View(); strings.Contains(v, "hermes-agent") {
		t.Fatalf("title shows agentInfo.name although a display name exists:\n%s", v)
	}
}

func TestHermesTitleUsesAgentInfoTitleWhenPresent(t *testing.T) {
	f := newFakeACP(t, false)
	f.agentName = "hermes-agent"
	d := hermesModel(t, f)
	d.until("title", func(m Model) bool { return strings.Contains(m.View(), "Mistral Vibe · chat") })
}

func TestHermesSessionAuthErrorShowsLoginHint(t *testing.T) {
	f := newFakeACP(t, false)
	f.noTitle = true
	f.agentName = "hermes-agent"
	f.sessionAuthFail = true
	d := hermesModel(t, f)
	d.until("login hint", func(m Model) bool { return strings.Contains(m.View(), "Not logged in.") })
	if v := d.m.View(); !strings.Contains(v, "Run `hermes` yourself to sign in.") {
		t.Fatalf("login hint does not name hermes:\n%s", v)
	}
	for _, m := range f.sentMethods() {
		if m == "authenticate" {
			t.Fatal("client sent authenticate after an auth error")
		}
	}
}

// hermesExhausted is the final message of an exhausted hermes turn: the
// exhausted_copy shape (agent/turn_failure_copy.py:214, :439) with the provider
// label in front and the raw provider text after it.
const hermesExhausted = "OpenRouter rate-limited every one of 5 attempts — its usage limit resets in ~5h. Send /retry after that, or switch models with /model.\n\nProvider said: HTTP 429: Rate limit exceeded"

// hermesChatReady opens the hermes chat, waits until it is ready, and turns
// auto-resume on with the scheduler recorded.
func hermesChatReady(t *testing.T, f *fakeACP) (*driver, *scheduled) {
	t.Helper()
	d := hermesModel(t, f)
	d.until("hermes chat ready", func(m Model) bool {
		return m.cur().panes[0].kind == kindChat && m.cur().panes[0].chat != nil && m.cur().panes[0].chat.ready
	})
	var s scheduled
	d.m.after = recordAfter(&s)
	d.m.resumeCfg = resume.Defaults()
	d.m.resumeCfg.Enabled = true
	d.press(ctrlA())
	d.press(keyRune('R'))
	return d, &s
}

// sendAndWait types text as the prompt and waits until the turn has ended.
func sendAndWait(d *driver, text string) {
	d.typeText(text)
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("turn to end", func(m Model) bool {
		c := m.cur().panes[0].chat
		return c != nil && !c.busy
	})
}

// TestHermesFinalMessageLimitArmsResume: over ACP the exhausted copy arrives as
// the turn's final agent message with stopReason end_turn (acp_adapter/server.py:
// 1049-1050, :1076). The pane arms a resume for the reset in the copy.
func TestHermesFinalMessageLimitArmsResume(t *testing.T) {
	f := newFakeACP(t, false)
	d, s := hermesChatReady(t, f)
	f.stream = []string{hermesExhausted}
	sendAndWait(d, "stream")
	p := d.m.cur().panes[0]
	if p.limit == nil || p.limit.spend || !p.limit.scheduled {
		t.Fatalf("exhausted copy in the final message did not arm a resume: %+v", p.limit)
	}
	if wait := p.limit.at.Sub(d.m.clock()); wait < 4*time.Hour {
		t.Fatalf("resume in %v, want about the 5h the copy names", wait)
	}
	if len(s.durs) == 0 {
		t.Fatal("no tick was scheduled")
	}
}

// TestHermesNormalAnswersDoNotArm: a final message that discusses limits, a
// copy inside a code block, a quoted copy and ordinary limit prose do not arm.
func TestHermesNormalAnswersDoNotArm(t *testing.T) {
	cases := []struct {
		name, text string
	}{
		{"prose mid-text", "If a provider rate-limited every one of 5 attempts, Hermes prints its usage limit resets in ~5h. Send /retry after that."},
		{"copy in a code block", "Here is the line Hermes prints:\n```\n" + hermesExhausted + "\n```\nThat is all."},
		{"quoted copy", "> " + hermesExhausted},
		{"ordinary limit prose", "I added a rate limit of 100 requests per minute. The retry loop will try again in a moment, and the counter resets 12:00 every day."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeACP(t, false)
			d, s := hermesChatReady(t, f)
			f.stream = []string{c.text}
			sendAndWait(d, "stream")
			if p := d.m.cur().panes[0]; p.limit != nil {
				t.Fatalf("armed on a normal answer: %+v", p.limit)
			}
			if len(s.durs) != 0 {
				t.Fatalf("tick scheduled on a normal answer: %v", s.durs)
			}
		})
	}
}

// TestHermesLimitBeforeToolCallDoesNotArm: the copy is not the turn's final
// content when a tool call follows it, so the message is not read.
func TestHermesLimitBeforeToolCallDoesNotArm(t *testing.T) {
	f := newFakeACP(t, false)
	d, s := hermesChatReady(t, f)
	f.stream = []string{hermesExhausted}
	f.streamTail = []map[string]any{{"sessionUpdate": "tool_call", "toolCallId": "tc-after", "title": "Run ls", "kind": "execute", "status": "completed"}}
	sendAndWait(d, "stream")
	if p := d.m.cur().panes[0]; p.limit != nil || len(s.durs) != 0 {
		t.Fatalf("copy followed by a tool call armed: limit %+v, durs %v", p.limit, s.durs)
	}
}

// TestVibeFinalMessageCopyDoesNotArm: only agents flagged in resume.agentTable
// read their final message. The same text in a vibe chat changes nothing.
func TestVibeFinalMessageCopyDoesNotArm(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatReady(t, f)
	var s scheduled
	d.m.after = recordAfter(&s)
	d.m.resumeCfg = resume.Defaults()
	d.m.resumeCfg.Enabled = true
	d.press(ctrlA())
	d.press(keyRune('R'))
	f.stream = []string{hermesExhausted}
	sendAndWait(d, "stream")
	if p := d.m.cur().panes[0]; p.limit != nil || len(s.durs) != 0 {
		t.Fatalf("vibe final message armed a resume: limit %+v, durs %v", p.limit, s.durs)
	}
}

// TestChatSpendInTurnMakesLimitSpend: a billing line earlier in the turn makes
// the usage limit of the same turn a spend cap, never resumed. The turn has
// a tool call between the two messages, so this is the turn, not one message.
func TestChatSpendInTurnMakesLimitSpend(t *testing.T) {
	f := newFakeACP(t, false)
	d, s := hermesChatReady(t, f)
	sendAndWait(d, "spend-then-limit")
	p := d.m.cur().panes[0]
	if p.limit == nil || !p.limit.spend {
		t.Fatalf("billing earlier in the turn did not make the limit a spend cap: %+v", p.limit)
	}
	if len(s.durs) != 0 {
		t.Fatalf("spend cap scheduled a resume: %v", s.durs)
	}
}

// TestChatSpendInTurnMakesErrorLimitSpend: the same rule on the error path (the
// turn fails with a usage limit after a billing line).
func TestChatSpendInTurnMakesErrorLimitSpend(t *testing.T) {
	f := newFakeACP(t, false)
	d, s := hermesChatReady(t, f)
	sendAndWait(d, "spend-then-error")
	if p := d.m.cur().panes[0]; p.limit == nil || !p.limit.spend || len(s.durs) != 0 {
		t.Fatalf("billing then usage limit: limit %+v, durs %v", p.limit, s.durs)
	}
}

// TestChatUsageLimitAloneStillResumes: with no spend line in the turn, a usage
// limit error still arms a resume.
func TestChatUsageLimitAloneStillResumes(t *testing.T) {
	f := newFakeACP(t, false)
	d, s := hermesChatReady(t, f)
	sendAndWait(d, "limit-error")
	if p := d.m.cur().panes[0]; p.limit == nil || p.limit.spend || len(s.durs) == 0 {
		t.Fatalf("usage limit alone did not arm: limit %+v, durs %v", p.limit, s.durs)
	}
}
