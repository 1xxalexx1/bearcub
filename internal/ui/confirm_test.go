//go:build unix

package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// setBusyChat turns pane i of the active tab into a chat pane with a turn running.
func setBusyChat(m Model, i int) Model {
	p := &m.cur().panes[i]
	*p = pane{id: p.id, kind: kindChat, name: "chat", sess: p.sess, chat: newChatState(m.theme)}
	p.chat.busy = true
	return m
}

// pressKeys sends each key to the model and returns the last command.
func pressKeys(t *testing.T, m Model, keys ...tea.KeyMsg) (Model, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	for _, k := range keys {
		m, cmd = press(t, m, k)
	}
	return m, cmd
}

func TestQuitAsksWhenAgentsAreLive(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m = prefixed(t, m, '|')
	m = setBusyChat(m, 1)
	m, cmd := pressKeys(t, m, ctrlA(), keyRune('q'))
	if cmd != nil {
		t.Fatal("quit with live panes must ask first, not return a command")
	}
	if !m.quitAsk || m.quitting {
		t.Fatalf("quitAsk = %v quitting = %v, want prompt open", m.quitAsk, m.quitting)
	}
	if want := "quit bearcub and stop 2 agents (1 working)? y/n"; m.activeQuestion() != want {
		t.Fatalf("question = %q, want %q", m.activeQuestion(), want)
	}
}

func TestQuitPromptYQuitsAndStopsAgents(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	cat := m.cur().panes[0].session
	m, _ = pressKeys(t, m, ctrlA(), keyRune('q'))
	m, cmd := press(t, m, keyRune('y'))
	m = finishQuit(t, m, cmd)
	assertSessionOver(t, cat)
	if m.quitAsk {
		t.Fatal("prompt still open after y")
	}
}

func TestQuitPromptOtherKeysCancel(t *testing.T) {
	keys := []tea.KeyMsg{
		keyRune('n'),
		keyRune('Y'),
		keyRune('x'),
		ctrlA(),
		{Type: tea.KeyEsc},
		{Type: tea.KeyEnter},
	}
	for _, k := range keys {
		m := detectModel(catAgents)
		m = launch(t, m)
		m, _ = pressKeys(t, m, ctrlA(), keyRune('q'))
		m, cmd := press(t, m, k)
		if cmd != nil {
			t.Fatalf("key %q returned a command; it must cancel", k.String())
		}
		if m.quitAsk || m.quitting || m.notice != "quit cancelled" {
			t.Fatalf("key %q: quitAsk=%v quitting=%v notice=%q", k.String(), m.quitAsk, m.quitting, m.notice)
		}
		if !m.cur().panes[0].running() {
			t.Fatalf("key %q stopped the agent", k.String())
		}
	}
}

func TestQuitPromptPasteCancels(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m, _ = pressKeys(t, m, ctrlA(), keyRune('q'))
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("yes"), Paste: true})
	if cmd != nil || m.quitAsk || m.quitting || m.notice != "quit cancelled" {
		t.Fatalf("paste must cancel the prompt: cmd=%v quitAsk=%v quitting=%v notice=%q", cmd != nil, m.quitAsk, m.quitting, m.notice)
	}
	if !m.cur().panes[0].running() {
		t.Fatal("agent stopped by a cancelled close")
	}
}

func TestQuitWithoutLivePanesDoesNotAsk(t *testing.T) {
	m := detectModel(catAgents)
	m, cmd := pressKeys(t, m, ctrlA(), keyRune('q'))
	if m.quitAsk {
		t.Fatal("no live pane: the prompt must not open")
	}
	finishQuit(t, m, cmd)
}

func TestConfirmQuitOffQuitsAtOnce(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	cat := m.cur().panes[0].session
	m.confirmQuitOff = true
	m, cmd := pressKeys(t, m, ctrlA(), keyRune('q'))
	finishQuit(t, m, cmd)
	assertSessionOver(t, cat)
}

func TestQuitPromptFrameAt80x24(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m = prefixed(t, m, 'q')
	lines := strings.Split(checkFrame(t, m, 80, 24), "\n")
	want := " quit bearcub and stop 1 agent (0 working)? y/n ·"
	if got := ansi.Strip(lines[len(lines)-1]); !strings.HasPrefix(got, want) {
		t.Fatalf("status line = %q, want prefix %q", got, want)
	}
}

func TestTermSignalDoesNotPromptQuit(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	next, cmd := m.Update(tea.QuitMsg{})
	if next.(Model).quitAsk || cmd != nil {
		t.Fatal("a QuitMsg (SIGTERM) must not open the quit prompt")
	}
}

func TestCtrlAXAsksForRunningPane(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	cat := m.cur().panes[0].session
	m = prefixed(t, m, '|')
	m = prefixed(t, m, 'h') // back to the running pane
	m = prefixed(t, m, 'x')
	if len(m.cur().panes) != 2 || m.closeAsk.pane != 1 {
		t.Fatalf("close of a running pane must ask first (panes=%d ask=%+v)", len(m.cur().panes), m.closeAsk)
	}
	if want := closeQuestion(m.cur().panes[0]); m.activeQuestion() != want {
		t.Fatalf("question = %q, want %q", m.activeQuestion(), want)
	}
	m, _ = press(t, m, keyRune('n'))
	if len(m.cur().panes) != 2 || m.closeAsk.pane != 0 || m.notice != "close cancelled" {
		t.Fatalf("n must cancel the close (panes=%d notice=%q)", len(m.cur().panes), m.notice)
	}
	if !m.cur().panes[0].running() {
		t.Fatal("agent stopped by a cancelled close")
	}

	m = prefixed(t, m, 'x')
	m, cmd := press(t, m, keyRune('y'))
	if len(m.cur().panes) != 1 || m.cur().panes[0].id != 2 {
		t.Fatalf("y must close pane 1 (panes=%+v)", m.cur().panes)
	}
	runBatch(cmd)
	assertSessionOver(t, cat)
}

func TestCtrlAXClosesPickerAndExitedPaneNow(t *testing.T) {
	m := detectModel(catAgents)
	m = prefixed(t, m, '|') // pane 2 is a picker, focused
	m = prefixed(t, m, 'x')
	if len(m.cur().panes) != 1 || m.closeAsk.pane != 0 {
		t.Fatalf("a picker must close at once (panes=%d ask=%+v)", len(m.cur().panes), m.closeAsk)
	}
	m = launch(t, m)
	m.cur().panes[0].exited = true
	m = prefixed(t, m, 'x')
	if m.closeAsk.pane != 0 || m.cur().panes[0].kind != kindPicker {
		t.Fatalf("an exited pane must close at once (ask=%+v kind=%v)", m.closeAsk, m.cur().panes[0].kind)
	}
}

func TestConfirmCloseOffClosesRunningPaneAtOnce(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	cat := m.cur().panes[0].session
	m.confirmCloseOff = true
	m, cmd := pressKeys(t, m, ctrlA(), keyRune('x'))
	if m.closeAsk.pane != 0 {
		t.Fatal("confirm_close off must not ask")
	}
	runBatch(cmd)
	assertSessionOver(t, cat)
}

func TestClosePromptPasteCancels(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m = prefixed(t, m, 'x')
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y"), Paste: true})
	if m.closeAsk.pane != 0 || m.notice != "close cancelled" || len(m.cur().panes) != 1 {
		t.Fatalf("paste must cancel the close (ask=%+v notice=%q)", m.closeAsk, m.notice)
	}
	if !m.cur().panes[0].running() {
		t.Fatal("agent stopped by a cancelled close")
	}
}

func TestConfirmFromTOML(t *testing.T) {
	cases := []struct {
		name          string
		src           string
		quit, close   bool
		wantErrorText bool
	}{
		{"absent", "", true, true, false},
		{"quit off", "confirm_quit = false\n", false, true, false},
		{"both off", "confirm_close = false\nconfirm_quit = false\n", false, false, false},
		{"bad type keeps true", "confirm_quit = \"no\"\nconfirm_close = false\n", true, false, true},
		{"invalid TOML", "confirm_quit = [\n", true, true, true},
	}
	for _, c := range cases {
		got, err := ConfirmFromTOML(c.src)
		if got.quit != c.quit || got.close != c.close || (err != nil) != c.wantErrorText {
			t.Errorf("%s: got %+v err=%v, want quit=%v close=%v err=%v", c.name, got, err, c.quit, c.close, c.wantErrorText)
		}
	}
}
