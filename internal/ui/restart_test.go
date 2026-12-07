//go:build unix

package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/claudejson"
	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/pty"
	"github.com/1xxalexx1/bearcub/internal/secrets"
)

// restartScript writes a fake agent that records its PID in pidFile and then
// waits (exec sleep, so the PID is the child's). It is started by its shebang.
func restartScript(t *testing.T, pidFile string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hermes")
	body := "#!/bin/sh\necho $$ > " + pidFile + "\nexec sleep 60\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// readPID waits until the fake agent has written its PID, and returns it.
func readPID(t *testing.T, pidFile string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the fake agent never wrote its PID")
	return 0
}

// alive reports whether a process with pid exists and has not been reaped.
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || !errors.Is(err, syscall.ESRCH)
}

// pressRestart presses {prefix} r and returns the model and the command it started.
func pressRestart(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	m, _ = press(t, m, ctrlA())
	return press(t, m, keyRune('r'))
}

// settle runs cmd the way the program would and applies the launches it reports.
func settle(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for _, msg := range collect(cmd) {
		if sm, ok := msg.(startedMsg); ok {
			m = applyStarted(t, m, sm)
		}
	}
	return m
}

// exitFocused reports that the child of the focused pane exited, as the
// program does when the child's exit event arrives.
func exitFocused(t *testing.T, m Model) Model {
	t.Helper()
	p := m.cur().panes[m.cur().index(m.cur().focus)]
	next, _ := m.Update(exitMsg{pane: p.id, sess: p.sess, code: 0})
	return next.(Model)
}

// focusedPaneOf returns the focused pane of the active tab.
func focusedPaneOf(m Model) pane {
	t := m.cur()
	return t.panes[t.index(t.focus)]
}

// TestRestartExitedPTYPaneStartsSameAgentAgain: an exited pane restarts at
// once, with the same agent and a new launch and session.
func TestRestartExitedPTYPaneStartsSameAgentAgain(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	path := restartScript(t, pidFile)
	m := detectModel([]agents.Agent{{Name: "hermes", Binary: "hermes", Path: path, Found: true}})
	m = launch(t, m)
	first := readPID(t, pidFile)
	before := focusedPaneOf(m)
	m = exitFocused(t, m)
	if !focusedPaneOf(m).exited {
		t.Fatal("pane did not exit")
	}

	if err := os.Remove(pidFile); err != nil {
		t.Fatal(err)
	}
	m, cmd := pressRestart(t, m)
	if m.restartAsk.pane != 0 {
		t.Fatal("an exited pane must restart without asking")
	}
	m = settle(t, m, cmd)

	p := focusedPaneOf(m)
	if p.exited || p.session == nil || p.session == before.session {
		t.Fatalf("pane not restarted: exited=%v session=%p (was %p)", p.exited, p.session, before.session)
	}
	if p.kind != kindSession || p.name != "hermes" || p.id != before.id {
		t.Fatalf("pane = kind %v name %q id %d, want the same hermes pane %d", p.kind, p.name, p.id, before.id)
	}
	if p.sess <= before.sess {
		t.Fatalf("launch number did not move on: %d after %d", p.sess, before.sess)
	}
	if second := readPID(t, pidFile); second == first {
		t.Fatalf("the restarted agent has the old PID %d", first)
	}
	if m.notice != "restarted hermes" {
		t.Fatalf("notice = %q", m.notice)
	}
}

// TestRestartRunningPaneAsksThenYesStopsOldChild: a running pane asks first;
// y stops the old child and starts a new one in the same pane.
func TestRestartRunningPaneAsksThenYesStopsOldChild(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	path := restartScript(t, pidFile)
	m := detectModel([]agents.Agent{{Name: "hermes", Binary: "hermes", Path: path, Found: true}})
	m = launch(t, m)
	old := readPID(t, pidFile)
	before := focusedPaneOf(m)

	if err := os.Remove(pidFile); err != nil {
		t.Fatal(err)
	}
	m, cmd := pressRestart(t, m)
	if cmd != nil {
		t.Fatal("the prompt must not start anything")
	}
	if m.restartAsk.pane != before.id {
		t.Fatalf("no restart prompt for pane %d: %+v", before.id, m.restartAsk)
	}
	if q := m.activeQuestion(); q != "restart hermes? the running agent is stopped. y/n" {
		t.Fatalf("question = %q", q)
	}
	if focusedPaneOf(m).sess != before.sess {
		t.Fatal("the prompt changed the pane before the answer")
	}

	m, cmd = press(t, m, keyRune('y'))
	if m.restartAsk.pane != 0 {
		t.Fatal("the answer must close the prompt")
	}
	m = settle(t, m, cmd)
	if alive(old) {
		t.Fatalf("old child %d is still running after restart", old)
	}
	p := focusedPaneOf(m)
	if p.session == nil || p.session == before.session || p.id != before.id {
		t.Fatal("the pane does not hold the new session")
	}
	if fresh := readPID(t, pidFile); fresh == old {
		t.Fatalf("the new child has the old PID %d", old)
	}
}

// TestRestartRunningPaneNoKeepsChild: any answer other than y keeps the child.
func TestRestartRunningPaneNoKeepsChild(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	path := restartScript(t, pidFile)
	m := detectModel([]agents.Agent{{Name: "hermes", Binary: "hermes", Path: path, Found: true}})
	m = launch(t, m)
	pid := readPID(t, pidFile)
	before := focusedPaneOf(m)

	m, _ = pressRestart(t, m)
	m, cmd := press(t, m, keyRune('n'))
	if cmd != nil {
		t.Fatal("a cancelled restart must not start or stop anything")
	}
	if m.restartAsk.pane != 0 || m.notice != "restart cancelled" {
		t.Fatalf("cancel: ask=%+v notice=%q", m.restartAsk, m.notice)
	}
	p := focusedPaneOf(m)
	if p.session != before.session || p.sess != before.sess || !alive(pid) {
		t.Fatal("cancel must keep the running child and its launch")
	}
}

// TestRestartPromptIsStaleAfterRelaunch: a relaunch (a new launch number)
// between the question and y cancels the restart.
func TestRestartPromptIsStaleAfterRelaunch(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	path := restartScript(t, pidFile)
	m := detectModel([]agents.Agent{{Name: "hermes", Binary: "hermes", Path: path, Found: true}})
	m = launch(t, m)
	pid := readPID(t, pidFile)
	before := focusedPaneOf(m)

	m, _ = pressRestart(t, m)
	m.cur().panes[m.cur().index(m.cur().focus)].sess = before.sess + 100
	m, cmd := press(t, m, keyRune('y'))
	if cmd != nil {
		t.Fatal("a stale restart must not run")
	}
	if m.notice != "restart cancelled: the pane changed" {
		t.Fatalf("notice = %q", m.notice)
	}
	if !alive(pid) || focusedPaneOf(m).session != before.session {
		t.Fatal("a stale restart must keep the child")
	}
}

// TestRestartWithoutConfirmCloseDoesNotAsk: confirm_close off restarts a
// running pane at once.
func TestRestartWithoutConfirmCloseDoesNotAsk(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	path := restartScript(t, pidFile)
	m := detectModel([]agents.Agent{{Name: "hermes", Binary: "hermes", Path: path, Found: true}})
	m = launch(t, m)
	old := readPID(t, pidFile)
	before := focusedPaneOf(m)
	m.confirmCloseOff = true

	m, cmd := pressRestart(t, m)
	if m.restartAsk.pane != 0 {
		t.Fatal("confirm_close off must not ask")
	}
	m = settle(t, m, cmd)
	if focusedPaneOf(m).session == before.session || alive(old) {
		t.Fatal("restart did not replace the running child")
	}
}

// TestRestartPickerSaysNothingToRestart: a picker, and a pane that went back
// to a picker, have nothing to restart.
func TestRestartPickerSaysNothingToRestart(t *testing.T) {
	m := detectModel(catAgents)
	m, cmd := pressRestart(t, m)
	if cmd != nil || m.notice != "nothing to restart" || m.restartAsk.pane != 0 {
		t.Fatalf("picker: cmd=%v notice=%q ask=%+v", cmd, m.notice, m.restartAsk)
	}

	m = launch(t, m)
	m = exitFocused(t, m)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter}) // back to the picker
	if focusedPaneOf(m).kind != kindPicker {
		t.Fatal("enter on an exited pane must return to the picker")
	}
	m, cmd = pressRestart(t, m)
	if cmd != nil || m.notice != "nothing to restart" {
		t.Fatalf("after picker: cmd=%v notice=%q", cmd, m.notice)
	}
}

// TestRestartPresetPaneFetchesKeyAgain: a preset pane restarts through the
// preset launch, and the key is read from the store again, not kept.
func TestRestartPresetPaneFetchesKeyAgain(t *testing.T) {
	const env = "BEARCUB_TEST_KEY"
	pidFile := filepath.Join(t.TempDir(), "pid")
	path := restartScript(t, pidFile)
	store := secrets.NewMemory()
	if err := store.Set("hermes-or", "restart-key-one"); err != nil {
		t.Fatal(err)
	}
	ps := []presets.Preset{{Name: "hermes-or", Agent: "hermes", KeyEnv: env, Key: presets.KeyKeyring, Args: []string{"--yolo"}}}
	m := presetModel(t, []agents.Agent{hermesAgent(path)}, ps, store, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()})
	var gotEnv, gotArgs []string
	m.startPTY = func(p, dir string, args []string, environ []string, cols, rows int) (*pty.Session, error) {
		gotEnv, gotArgs = environ, args
		return defaultPTYStart(p, dir, args, environ, cols, rows)
	}
	m = selectPreset(t, m, "hermes-or")
	m, msg := startPreset(t, m)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	m = applyStarted(t, m, msg)
	if !envHas(gotEnv, env+"=restart-key-one") {
		t.Fatal("first launch does not carry the stored key")
	}
	before := focusedPaneOf(m)
	m = exitFocused(t, m)

	if err := store.Set("hermes-or", "restart-key-two"); err != nil {
		t.Fatal(err)
	}
	m, cmd := pressRestart(t, m)
	m = settle(t, m, cmd)
	if !envHas(gotEnv, env+"=restart-key-two") || envHas(gotEnv, env+"=restart-key-one") {
		t.Fatalf("restart did not fetch the key again: env has key-two=%v", envHas(gotEnv, env+"=restart-key-two"))
	}
	if len(gotArgs) != 1 || gotArgs[0] != "--yolo" {
		t.Fatalf("args = %v, want the preset's own args", gotArgs)
	}
	p := focusedPaneOf(m)
	if p.preset != "hermes-or" || p.session == before.session || p.id != before.id {
		t.Fatalf("preset pane after restart: preset=%q id=%d", p.preset, p.id)
	}
}

// TestRestartMissingAgentLeavesPaneAlone: when the agent is not found now,
// the pane keeps its exited state and says why.
func TestRestartMissingAgentLeavesPaneAlone(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	path := restartScript(t, pidFile)
	m := detectModel([]agents.Agent{{Name: "hermes", Binary: "hermes", Path: path, Found: true}})
	m = launch(t, m)
	m = exitFocused(t, m)
	before := focusedPaneOf(m)
	m.agents = nil

	m, cmd := pressRestart(t, m)
	if cmd != nil || m.notice != "restart hermes: hermes not found" {
		t.Fatalf("notice = %q cmd=%v", m.notice, cmd)
	}
	p := focusedPaneOf(m)
	if !p.exited || p.sess != before.sess || p.launch == nil {
		t.Fatal("a failed restart must leave the exited pane as it was")
	}
}

// TestRestartChatPaneStartsNewTranscript: an ACP chat pane restarts with a
// fresh client and transcript. Its live client asks first.
func TestRestartChatPaneStartsNewTranscript(t *testing.T) {
	start, fakes := resumableFakes(t, false, nil)
	m := presetModel(t, []agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/vibe", Found: true, ACPPath: "/bin/vibe-acp"}}, nil, secrets.NewMemory(), nil)
	m.startACP = start
	d := newDriver(t, m)
	d.press(keyRune('j')) // onto the ACP chat row
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	ready := func(m Model) bool {
		p := m.cur().panes[0]
		return p.kind == kindChat && p.chat != nil && p.chat.ready
	}
	d.until("chat to be ready", ready)
	oldChat, oldSess := d.m.cur().panes[0].chat, d.m.cur().panes[0].sess

	d.press(ctrlA())
	d.press(keyRune('r'))
	if d.m.restartAsk.pane == 0 {
		t.Fatal("a live chat must ask before restarting")
	}
	d.press(keyRune('y'))
	d.until("restarted chat to be ready", func(m Model) bool {
		p := m.cur().panes[0]
		return ready(m) && p.sess != oldSess && p.chat != oldChat
	})
	p := d.m.cur().panes[0]
	if p.name != "vibe" || p.launch == nil || p.launch.kind != rowACP {
		t.Fatalf("restarted chat: name=%q launch=%+v", p.name, p.launch)
	}
	if n := len(*fakes); n != 2 {
		t.Fatalf("started %d ACP agents, want 2 (one per launch)", n)
	}
}

// TestRestartKeepsPaneIDFocusZoomAndAutoResume: the layout does not change,
// and the auto-resume flag is kept across the new launch.
func TestRestartKeepsPaneIDFocusZoomAndAutoResume(t *testing.T) {
	m, cat, _ := splitCatAndPicker(t)
	m = prefixed(t, m, 'z')
	m = prefixed(t, m, 'R')
	if !focusedPaneOf(m).autoResume || !m.cur().zoom {
		t.Fatal("setup: auto-resume and zoom must be on")
	}
	tb := m.cur()
	focus := tb.focus
	m = exitFocused(t, m)

	m, cmd := pressRestart(t, m)
	m = settle(t, m, cmd)
	if tb != m.cur() || m.cur().focus != focus || m.cur().focus != cat || !m.cur().zoom {
		t.Fatalf("layout changed: focus=%d zoom=%v", m.cur().focus, m.cur().zoom)
	}
	p := focusedPaneOf(m)
	if p.id != cat || !p.autoResume || p.exited || p.session == nil {
		t.Fatalf("pane after restart: id=%d autoResume=%v exited=%v", p.id, p.autoResume, p.exited)
	}
}

// TestRestartPaletteEntryRestartsPane: the palette runs the same restart.
func TestRestartPaletteEntryRestartsPane(t *testing.T) {
	m := launch(t, detectModel(catAgents))
	before := focusedPaneOf(m)
	m = exitFocused(t, m)

	m = openPaletteWith(t, m, "restart agent")
	m, cmd := pickPalette(t, m, "restart agent in this pane")
	m = settle(t, m, cmd)
	if p := focusedPaneOf(m); p.session == nil || p.session == before.session {
		t.Fatal("the palette entry did not restart the pane")
	}
}

// TestRestartMouseCancelsPrompt: a click while the restart prompt waits
// cancels it and moves nothing.
func TestRestartMouseCancelsPrompt(t *testing.T) {
	m, cat, picker := splitCatAndPicker(t)
	m.mouse = true
	m, _ = pressRestart(t, m)
	if m.restartAsk.pane != cat {
		t.Fatalf("no restart prompt: %+v", m.restartAsk)
	}
	m, cmd := update(t, m, clickAt(t, m, picker))
	if m.restartAsk.pane != 0 || m.notice != "restart cancelled" || cmd != nil {
		t.Fatalf("click: ask=%+v notice=%q", m.restartAsk, m.notice)
	}
	if m.cur().focus != cat {
		t.Fatalf("a click during the prompt moved focus to %d", m.cur().focus)
	}
}

// waitSession waits until the pane's chat has been restarted and is ready again.
func waitChatReady(t *testing.T, d *driver, oldChat *chatState) {
	t.Helper()
	d.until("restarted chat to be ready", func(m Model) bool {
		p := m.cur().panes[0]
		return p.kind == kindChat && p.chat != nil && p.chat.ready && p.chat != oldChat
	})
}

// TestRestartACPChatResumesItsSession: an ACP chat that advertises session/load
// restarts by loading the session it has now, not the one its picker line named.
func TestRestartACPChatResumesItsSession(t *testing.T) {
	loaded := make(chan string, 2)
	start, _ := resumableFakes(t, true, loaded)
	m := presetModel(t, []agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/vibe", Found: true, ACPPath: "/bin/vibe-acp"}}, nil, secrets.NewMemory(), nil)
	m.startACP = start
	d := newDriver(t, m)
	d.press(keyRune('j'))
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("chat ready", func(m Model) bool {
		p := m.cur().panes[0]
		return p.kind == kindChat && p.chat != nil && p.chat.ready
	})
	oldChat := d.m.cur().panes[0].chat
	if oldChat.sessionID != fakeSession {
		t.Fatalf("session = %q, want %q", oldChat.sessionID, fakeSession)
	}

	d.press(ctrlA())
	d.press(keyRune('r'))
	if q := d.m.activeQuestion(); q != "restart vibe? the running agent is stopped and the chat resumes. y/n" {
		t.Errorf("question = %q", q)
	}
	d.press(keyRune('y'))
	waitChatReady(t, d, oldChat)
	select {
	case sid := <-loaded:
		if sid != fakeSession {
			t.Fatalf("session/load for %q, want %q", sid, fakeSession)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the restart did not load the chat's session (session/load)")
	}
	if got := d.m.cur().panes[0].chat.sessionID; got != fakeSession {
		t.Fatalf("restarted chat session = %q", got)
	}
}

// TestRestartACPChatWithoutLoadStartsOver: an agent that does not offer
// session/load starts the chat fresh, and the question says so.
func TestRestartACPChatWithoutLoadStartsOver(t *testing.T) {
	loaded := make(chan string, 2)
	start, _ := resumableFakes(t, false, loaded)
	m := presetModel(t, []agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/vibe", Found: true, ACPPath: "/bin/vibe-acp"}}, nil, secrets.NewMemory(), nil)
	m.startACP = start
	d := newDriver(t, m)
	d.press(keyRune('j'))
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("chat ready", func(m Model) bool {
		p := m.cur().panes[0]
		return p.kind == kindChat && p.chat != nil && p.chat.ready
	})
	oldChat := d.m.cur().panes[0].chat

	d.press(ctrlA())
	d.press(keyRune('r'))
	if q := d.m.activeQuestion(); q != "restart vibe? the running agent is stopped and the chat starts over. y/n" {
		t.Errorf("question = %q", q)
	}
	d.press(keyRune('y'))
	waitChatReady(t, d, oldChat)
	select {
	case sid := <-loaded:
		t.Fatalf("session/load for %q sent to an agent without loadSession", sid)
	default:
	}
	if d.m.notice != "restarted vibe: started a new chat" {
		t.Fatalf("notice = %q", d.m.notice)
	}
}

// TestRestartClaudeChatResumesItsSession: a live stream-json chat restarts
// claude with --resume <its session id>.
func TestRestartClaudeChatResumesItsSession(t *testing.T) {
	rig := &claudeRig{t: t}
	d := claudeDriver(t, rig, nil)
	_, f := rig.count()
	f.emit(claudejson.Init{SessionID: "sess-1", Model: "m", PermissionMode: "default"})
	d.until("init", func(m Model) bool { return m.cur().panes[0].chat.sessionID == "sess-1" })
	oldChat := pane0(d).chat

	d.press(ctrlA())
	d.press(keyRune('r'))
	if q := d.m.activeQuestion(); q != "restart claude? the running agent is stopped and the chat resumes. y/n" {
		t.Errorf("question = %q", q)
	}
	d.press(keyRune('y'))
	waitChatReady(t, d, oldChat)
	starts, _ := rig.count()
	if starts != 2 {
		t.Fatalf("claude started %d times, want 2", starts)
	}
	if o := rig.opts(1); o.Resume != "sess-1" || o.Continue {
		t.Fatalf("restart options = %+v, want Resume sess-1 and no Continue", o)
	}
}

// TestRestartEndedClaudeChatResumesWithoutAsking: a chat whose claude process
// has ended is not live, so restart does not ask; it resumes its session.
func TestRestartEndedClaudeChatResumesWithoutAsking(t *testing.T) {
	rig := &claudeRig{t: t}
	d := claudeDriver(t, rig, nil)
	_, f := rig.count()
	f.emit(claudejson.Init{SessionID: "sess-1", PermissionMode: "default"})
	d.until("init", func(m Model) bool { return m.cur().panes[0].chat.sessionID == "sess-1" })
	f.exit(nil, "")
	d.until("process ended", func(m Model) bool { return m.cur().panes[0].chat.client == nil })
	oldChat := pane0(d).chat

	d.press(ctrlA())
	d.press(keyRune('r'))
	if d.m.restartAsk.pane != 0 {
		t.Fatal("an ended chat must restart without asking")
	}
	waitChatReady(t, d, oldChat)
	if o := rig.opts(1); o.Resume != "sess-1" {
		t.Fatalf("restart options = %+v, want Resume sess-1", o)
	}
	if d.m.notice != "restarted claude: resumed the chat" {
		t.Fatalf("notice = %q", d.m.notice)
	}
}

// TestRestartEndedClaudeChatWithoutSessionStartsNew: with no session id to
// resume, the chat starts over and says so.
func TestRestartEndedClaudeChatWithoutSessionStartsNew(t *testing.T) {
	rig := &claudeRig{t: t}
	d := claudeDriver(t, rig, nil)
	_, f := rig.count()
	f.exit(nil, "")
	d.until("process ended", func(m Model) bool { return m.cur().panes[0].chat.client == nil })
	oldChat := pane0(d).chat

	d.press(ctrlA())
	d.press(keyRune('r'))
	waitChatReady(t, d, oldChat)
	if o := rig.opts(1); o.Resume != "" || o.Continue {
		t.Fatalf("restart options = %+v, want a new chat", o)
	}
	if !strings.Contains(d.m.notice, "started a new chat") {
		t.Fatalf("notice = %q, want it to say the chat started a new one", d.m.notice)
	}
}

// TestRestartPresetBeforePresetsLoadSaysSo: before presets.toml has been read,
// a preset pane's restart waits; it does not say the preset is gone.
func TestRestartPresetBeforePresetsLoadSaysSo(t *testing.T) {
	const env = "BEARCUB_TEST_KEY"
	pidFile := filepath.Join(t.TempDir(), "pid")
	path := restartScript(t, pidFile)
	store := secrets.NewMemory()
	if err := store.Set("hermes-or", "k"); err != nil {
		t.Fatal(err)
	}
	ps := []presets.Preset{{Name: "hermes-or", Agent: "hermes", KeyEnv: env, Key: presets.KeyKeyring}}
	m := presetModel(t, []agents.Agent{hermesAgent(path)}, ps, store, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()})
	m = selectPreset(t, m, "hermes-or")
	m, msg := startPreset(t, m)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	m = applyStarted(t, m, msg)
	m = exitFocused(t, m)

	m.presetsReady = false
	m, cmd := pressRestart(t, m)
	if cmd != nil || m.notice != "restart hermes: presets are still loading, try again" {
		t.Fatalf("before load: cmd=%v notice=%q", cmd, m.notice)
	}
	if !focusedPaneOf(m).exited {
		t.Fatal("a restart that waits must leave the pane as it was")
	}
}

// TestRestartPresetWithBadPresetsFileSaysSo: a presets.toml that failed to
// parse is named as the reason, not as a missing preset.
func TestRestartPresetWithBadPresetsFileSaysSo(t *testing.T) {
	const env = "BEARCUB_TEST_KEY"
	pidFile := filepath.Join(t.TempDir(), "pid")
	path := restartScript(t, pidFile)
	store := secrets.NewMemory()
	if err := store.Set("hermes-or", "k"); err != nil {
		t.Fatal(err)
	}
	ps := []presets.Preset{{Name: "hermes-or", Agent: "hermes", KeyEnv: env, Key: presets.KeyKeyring}}
	m := presetModel(t, []agents.Agent{hermesAgent(path)}, ps, store, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()})
	m = selectPreset(t, m, "hermes-or")
	m, msg := startPreset(t, m)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	m = applyStarted(t, m, msg)
	m = exitFocused(t, m)

	next, _ := m.handlePresetsLoaded(presetsLoadedMsg{err: errors.New("line 3: unknown key")})
	m = next.(Model)
	m, cmd := pressRestart(t, m)
	if cmd != nil || m.notice != "restart hermes: presets.toml has an error: line 3: unknown key" {
		t.Fatalf("bad file: cmd=%v notice=%q", cmd, m.notice)
	}
}
