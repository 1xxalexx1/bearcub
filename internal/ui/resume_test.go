//go:build unix

package ui

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/claudejson"
	"github.com/1xxalexx1/bearcub/internal/pty"
	"github.com/1xxalexx1/bearcub/internal/secrets"
)

// msgsOf runs cmd and returns its messages. A batch runs each of its commands,
// so only use it where none of them blocks (no session reader, no tick).
func msgsOf(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	b, ok := msg.(tea.BatchMsg)
	if !ok {
		return []tea.Msg{msg}
	}
	var out []tea.Msg
	for _, c := range b {
		if c != nil {
			out = append(out, c())
		}
	}
	return out
}

// pickPalette moves the palette cursor to the entry called name and presses enter.
func pickPalette(t *testing.T, m Model, name string) (Model, tea.Cmd) {
	t.Helper()
	for i, c := range paletteItems(m) {
		if c.name == name {
			m.pal.cursor = i
			return press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
		}
	}
	t.Fatalf("palette has no entry %q; entries: %v", name, paletteNames(paletteItems(m)))
	return m, nil
}

func TestResumeLastPTYRowRunsRegistryFlags(t *testing.T) {
	path := writeFakeAgent(t, "claude")
	m := presetModel(t, []agents.Agent{{Name: "claude", Binary: "claude", Path: path, Found: true, ResumeArgs: []string{"--continue"}}}, nil, secrets.NewMemory(), []string{"PATH=" + os.Getenv("PATH")})
	found := false
	for i, r := range m.rows() {
		if r.label() == "claude · resume last" {
			m.cur().panes[0].selectRow(m.rows(), i)
			found = true
		}
	}
	if !found {
		t.Fatalf("no resume row in %v", labels(m))
	}
	var gotArgs []string
	m.startPTY = func(p, dir string, args []string, env []string, cols, rows int) (*pty.Session, error) {
		gotArgs = args
		return defaultPTYStart(p, dir, args, env, cols, rows)
	}
	_, msg := startPreset(t, m)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	applyStarted(t, m, msg)
	if len(gotArgs) != 1 || gotArgs[0] != "--continue" {
		t.Fatalf("args = %v, want [--continue]", gotArgs)
	}
}

func TestNoResumeRowWithoutRegistryFlags(t *testing.T) {
	for _, r := range pickerRows([]agents.Agent{{Name: "codex", Binary: "codex", Found: true}}) {
		if r.resume {
			t.Fatal("codex has no resume flags, so it must have no resume row")
		}
	}
}

func TestClaudeChatResumeLastPassesContinue(t *testing.T) {
	path := writeFakeAgent(t, "claude")
	m := presetModel(t, []agents.Agent{{Name: "claude", Binary: "claude", Path: path, Found: true, StreamJSON: true}}, nil, secrets.NewMemory(), nil)
	var got claudejson.Options
	m.startClaude = func(p, cwd string, o claudejson.Options) (chatBackend, error) {
		got = o
		return nil, errors.New("stub: not started")
	}
	m = openPaletteWith(t, m, "resume claude chat")
	m, cmd := pickPalette(t, m, "resume claude chat (last session) in this pane")
	if cmd == nil {
		t.Fatal("entry did not start a launch")
	}
	for _, msg := range msgsOf(cmd) {
		if cs, ok := msg.(chatStartedMsg); ok {
			next, _ := m.Update(cs)
			m = next.(Model)
		}
	}
	if !got.Continue || got.Resume != "" {
		t.Fatalf("options = %+v, want Continue only", got)
	}
}

// resumableFakes returns a startACP that makes a new resumable fake agent for
// each start (the session probe closes its own), and the fakes it made.
func resumableFakes(t *testing.T, resumable bool, loaded chan string) (func(string, string) (chatClient, error), *[]*fakeACP) {
	var fakes []*fakeACP
	start := func(path, cwd string) (chatClient, error) {
		f := newFakeACP(t, false)
		f.resumable = resumable
		f.loaded = loaded
		fakes = append(fakes, f)
		return f.client, nil
	}
	return start, &fakes
}

func TestACPResumeListsSessionsAndLoadsOne(t *testing.T) {
	loaded := make(chan string, 2)
	start, _ := resumableFakes(t, true, loaded)
	m := presetModel(t, []agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/true", ACPPath: "/bin/vibe-acp", Found: true}}, nil, secrets.NewMemory(), nil)
	m.startACP = start

	m = openPaletteWith(t, m, "resume vibe chat")
	m, cmd := pickPalette(t, m, "resume vibe chat…")
	if cmd == nil {
		t.Fatal("listing did not start")
	}
	// The probe starts the agent, initializes it and lists its sessions.
	next, _ := m.Update(cmd())
	m = next.(Model)
	if !m.pal.listing || len(m.pal.sessions) != 1 {
		t.Fatalf("palette not listing sessions: listing=%v sessions=%v", m.pal.listing, m.pal.sessions)
	}
	items := paletteItems(m)
	if len(items) != 1 || items[0].name != "resume vibe chat: Fix the tower" {
		t.Fatalf("session entries = %v", paletteNames(items))
	}
	if !strings.Contains(m.View(), "Fix the tower") {
		t.Fatalf("session list not drawn:\n%s", m.View())
	}

	// Enter loads the chosen session in a new split.
	before := len(m.cur().panes)
	m, cmd = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.cur().panes) != before+1 {
		t.Fatalf("panes = %d, want a new split", len(m.cur().panes))
	}
	for _, msg := range msgsOf(cmd) {
		if cs, ok := msg.(chatStartedMsg); ok {
			next, _ := m.Update(cs)
			m = next.(Model)
		}
	}
	select {
	case sid := <-loaded:
		if sid != "old-1" {
			t.Fatalf("session/load for %q, want old-1", sid)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session/load was never sent")
	}
	p := m.cur().panes[m.cur().index(m.cur().focus)]
	if p.kind != kindChat || p.chat == nil || p.chat.sessionID != "old-1" {
		t.Fatalf("pane is not the loaded session: kind=%v chat=%+v", p.kind, p.chat)
	}
}

func TestACPResumeNeedsSessionList(t *testing.T) {
	start, _ := resumableFakes(t, false, nil)
	m := presetModel(t, []agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/true", ACPPath: "/bin/vibe-acp", Found: true}}, nil, secrets.NewMemory(), nil)
	m.startACP = start
	m = openPaletteWith(t, m, "resume vibe chat")
	m, cmd := pickPalette(t, m, "resume vibe chat…")
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.pal.listing {
		t.Fatal("palette must not list sessions for an agent without session/list")
	}
	if !strings.Contains(m.notice, "does not offer session/load") {
		t.Fatalf("notice = %q", m.notice)
	}
}
