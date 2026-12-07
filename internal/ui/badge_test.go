//go:build unix

package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
)

// t0 is the fake clock's start. Tests move it forward; nothing sleeps.
var t0 = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

// withClock makes m read the time from *now.
func withClock(m Model, now *time.Time) Model {
	m.clock = func() time.Time { return *now }
	return m
}

func TestPriorityOrderIsWaitingErrorWorkingDoneIdle(t *testing.T) {
	order := []badge{badgeIdle, badgeDone, badgeWorking, badgeError, badgeWaiting}
	for i := 1; i < len(order); i++ {
		if order[i] <= order[i-1] {
			t.Fatalf("badge %d must outrank %d", order[i], order[i-1])
		}
	}
}

func TestTabAggregateIsHighestPaneBadge(t *testing.T) {
	cases := []struct {
		name   string
		states []badge
		want   badge
	}{
		{"no panes beyond idle", nil, badgeIdle},
		{"done beats idle", []badge{badgeIdle, badgeDone}, badgeDone},
		{"working beats done", []badge{badgeDone, badgeWorking, badgeIdle}, badgeWorking},
		{"error beats working", []badge{badgeWorking, badgeError}, badgeError},
		{"waiting beats error", []badge{badgeError, badgeWaiting, badgeWorking}, badgeWaiting},
		{"order of panes does not matter", []badge{badgeWaiting, badgeDone}, badgeWaiting},
	}
	for _, c := range cases {
		tb := &tab{}
		for i, b := range c.states {
			tb.panes = append(tb.panes, pane{id: i + 1, kind: kindSession, state: b})
		}
		if got := tabBadge(tb); got != c.want {
			t.Errorf("%s: aggregate = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPTYBadgeFollowsOutputWithFakeClock(t *testing.T) {
	now := t0
	m := withClock(detectModel(catAgents), &now)
	m = launch(t, m)
	sess := m.cur().panes[0].sess
	if paneBadge(m.cur().panes[0]) != badgeIdle {
		t.Fatal("a fresh PTY pane is idle")
	}

	m, _ = update(t, m, outputMsg{pane: 1, sess: sess, data: []byte("x\r\n")})
	if paneBadge(m.cur().panes[0]) != badgeWorking {
		t.Fatal("output must make the pane working")
	}

	now = now.Add(1400 * time.Millisecond)
	m, _ = update(t, m, ptyTickMsg{})
	if paneBadge(m.cur().panes[0]) != badgeWorking {
		t.Fatal("1.4s after output the pane is still working")
	}

	now = now.Add(200 * time.Millisecond) // 1.6s after output
	m, cmd := update(t, m, ptyTickMsg{})
	if paneBadge(m.cur().panes[0]) != badgeIdle {
		t.Fatal("1.6s after output the pane is idle")
	}
	if cmd != nil || m.ticking {
		t.Fatal("the tick stops once no PTY pane is working, even with a child alive")
	}
}

func TestPTYBadgeFromExitCode(t *testing.T) {
	for _, c := range []struct {
		code int
		want badge
	}{{0, badgeDone}, {3, badgeError}} {
		m := launch(t, detectModel(catAgents))
		sess := m.cur().panes[0].sess
		m, _ = update(t, m, exitMsg{pane: 1, sess: sess, code: c.code})
		if got := paneBadge(m.cur().panes[0]); got != c.want {
			t.Errorf("exit %d: badge = %v, want %v", c.code, got, c.want)
		}
	}
}

func TestPTYTickOnlyRunsWhileOutputFlows(t *testing.T) {
	now := t0
	m := withClock(detectModel(catAgents), &now)
	if cmd := m.armTick(); cmd != nil {
		t.Fatal("no tick without a PTY child")
	}
	// A live child that prints nothing is idle: no tick, so no wake-ups.
	m = launch(t, m)
	if m.ticking {
		t.Fatal("starting a PTY child must not arm the tick while it is idle")
	}
	sess := m.cur().panes[0].sess
	m, _ = update(t, m, outputMsg{pane: 1, sess: sess, data: []byte("x\r\n")})
	if !m.ticking {
		t.Fatal("output that starts work must arm the tick")
	}
	m, _ = update(t, m, outputMsg{pane: 1, sess: sess, data: []byte("y\r\n")})
	if !m.ticking {
		t.Fatal("more output while the tick is pending must keep it pending")
	}
	m, _ = update(t, m, exitMsg{pane: 1, sess: sess, code: 0})
	m, cmd := update(t, m, ptyTickMsg{})
	if cmd != nil || m.ticking {
		t.Fatal("the tick must stop once no PTY child is working")
	}
}

func TestPTYBadgeInBackgroundTabTicks(t *testing.T) {
	now := t0
	m := withClock(detectModel(catAgents), &now)
	m = launch(t, m)
	sess := m.tabs[0].panes[0].sess
	m = prefixed(t, m, 'c') // tab 2 is active; tab 1's child keeps its badge
	m, _ = update(t, m, outputMsg{pane: 1, sess: sess, data: []byte("bg\r\n")})
	now = now.Add(2 * time.Second)
	m, _ = update(t, m, ptyTickMsg{})
	if paneBadge(m.tabs[0].panes[0]) != badgeIdle {
		t.Fatal("background panes get the same idle decay")
	}
}

// chatReady returns the driver for a vibe chat, ready and idle.
func chatReady(t *testing.T, f *fakeACP) *driver {
	t.Helper()
	d := chatModel(t, f)
	if got := paneBadge(d.m.cur().panes[0]); got != badgeIdle {
		t.Fatalf("a ready chat is idle, got %v", got)
	}
	return d
}

func chatBadgeOf(d *driver) badge { return paneBadge(d.m.cur().panes[0]) }

func TestChatBadgeTransitions(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatReady(t, f)

	d.typeText("slow")
	if chatBadgeOf(d) != badgeIdle {
		t.Fatal("typing alone keeps the chat idle")
	}
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	if chatBadgeOf(d) != badgeWorking {
		t.Fatalf("a running prompt is working, got %v", chatBadgeOf(d))
	}
	d.until("streamed text", func(m Model) bool { return strings.Contains(m.View(), "working on it") })

	d.press(tea.KeyMsg{Type: tea.KeyEsc})
	d.until("cancel to finish", func(m Model) bool { return !m.cur().panes[0].chat.busy })
	if chatBadgeOf(d) != badgeIdle {
		t.Fatalf("a cancelled turn leaves the chat idle, got %v", chatBadgeOf(d))
	}

	d.typeText("ping")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("end_turn", func(m Model) bool { return !m.cur().panes[0].chat.busy })
	if chatBadgeOf(d) != badgeDone {
		t.Fatalf("after end_turn the chat is done, got %v", chatBadgeOf(d))
	}

	d.typeText("x")
	if chatBadgeOf(d) != badgeIdle {
		t.Fatalf("done stays until the user types, then idle; got %v", chatBadgeOf(d))
	}
}

func TestChatWaitingWhilePermissionBoxIsOpen(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatReady(t, f)
	d.typeText("perm")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("permission box", func(m Model) bool { return len(m.cur().panes[0].chat.perms) == 1 })
	if chatBadgeOf(d) != badgeWaiting {
		t.Fatalf("an open permission box is waiting, got %v", chatBadgeOf(d))
	}
	d.press(keyRune('1'))
	d.until("turn to finish", func(m Model) bool { return !m.cur().panes[0].chat.busy })
	if chatBadgeOf(d) != badgeDone {
		t.Fatalf("after answering and end_turn the chat is done, got %v", chatBadgeOf(d))
	}
}

func TestChatErrorOnPromptFailureThenClearsOnNextPrompt(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatReady(t, f)
	d.typeText("boom")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("prompt failure", func(m Model) bool { return !m.cur().panes[0].chat.busy })
	if chatBadgeOf(d) != badgeError {
		t.Fatalf("a failed prompt is an error, got %v", chatBadgeOf(d))
	}
	d.typeText("ping")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	if chatBadgeOf(d) == badgeError {
		t.Fatal("a new prompt clears the error")
	}
	d.until("end_turn", func(m Model) bool { return !m.cur().panes[0].chat.busy })
}

func TestChatErrorWhenAgentFailsToStart(t *testing.T) {
	f := newFakeACP(t, true) // initialize is refused: not logged in
	m := detectModel(vibeAgents())
	m.startACP = func(path, cwd string) (chatClient, error) { return f.client, nil }
	d := newDriver(t, m)
	d.press(keyRune('j'))
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("login hint", func(m Model) bool { return strings.Contains(m.View(), "Not logged in.") })
	if chatBadgeOf(d) != badgeError {
		t.Fatalf("a chat that could not start is an error, got %v", chatBadgeOf(d))
	}
}

func TestTabBarFlagsBackgroundTabWaiting(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatReady(t, f)
	d.typeText("perm")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("permission box", func(m Model) bool { return len(m.cur().panes[0].chat.perms) == 1 })
	d.press(ctrlA())
	d.press(keyRune('c')) // tab 1 waits in the background
	if tabBadge(d.m.tabs[0]) != badgeWaiting {
		t.Fatalf("background tab aggregate = %v, want waiting", tabBadge(d.m.tabs[0]))
	}
	bar := tabBar(d.m, 80)
	if !strings.Contains(stripANSI(bar), "1:vibe") {
		t.Fatalf("tab bar %q should show the flagged tab", stripANSI(bar))
	}
	if !strings.Contains(bar, DefaultTheme().TabFlag.Render(" 1:vibe ")) {
		t.Fatalf("tab bar does not use the waiting style for tab 1:\n%q", bar)
	}
	d.press(ctrlA())
	d.press(keyRune('1')) // back to tab 1 to answer the permission
	d.press(keyRune('1'))
	d.until("turn to finish", func(m Model) bool { return !m.cur().panes[0].chat.busy })
}

// vibeAgents is the list the chat tests use: a vibe with an ACP binary.
func vibeAgents() []agents.Agent {
	return []agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/vibe", Found: true, ACPPath: "/bin/vibe-acp"}}
}
