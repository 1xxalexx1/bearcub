//go:build unix

package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/pty"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// shAgents is a launch list whose child is /bin/sh; pwdStart gives it the
// arguments that print its directory.
var shAgents = []agents.Agent{{Name: "sh", Binary: "sh", Path: "/bin/sh", Found: true}}

// pwdStart is the real PTY start with a child that prints its working
// directory and stays up. It records the directory each start was given.
func pwdStart(dirs *[]string) ptyStartFunc {
	return func(path, dir string, args []string, env []string, cols, rows int) (*pty.Session, error) {
		*dirs = append(*dirs, dir)
		return defaultPTYStart(path, dir, []string{"-c", "pwd; sleep 5"}, env, cols, rows)
	}
}

// typeRunes types s one rune at a time.
func typeRunes(t *testing.T, m Model, s string) Model {
	t.Helper()
	for _, r := range s {
		m, _ = press(t, m, keyRune(r))
	}
	return m
}

// openNewTabDir opens "new tab in directory…" through the palette and types
// path into it (no Enter).
func openNewTabDir(t *testing.T, m Model, path string) Model {
	t.Helper()
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune(':'))
	m = typeRunes(t, m, "new tab in directory")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.dirIn.open || !m.dirIn.newTab {
		t.Fatalf("palette did not open the new-tab directory prompt: %+v", m.dirIn)
	}
	return typeRunes(t, m, path)
}

// wsTree makes base with the directories and files the completion tests use:
// alpha/inner, beta, a hidden directory and a plain file.
func wsTree(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	for _, d := range []string{"alpha/inner", "beta", ".hidden"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return base
}

func TestLaunchRunsChildInTabDirectory(t *testing.T) {
	base := wsTree(t)
	m := detectModel(shAgents)
	m.cwd = base
	m = openNewTabDir(t, m, "alpha/inner")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	want, err := filepath.EvalSymlinks(filepath.Join(base, "alpha", "inner"))
	if err != nil {
		t.Fatal(err)
	}
	if got := m.cur().dir; got != filepath.Join(base, "alpha", "inner") {
		t.Fatalf("new tab dir = %q", got)
	}
	var dirs []string
	m.startPTY = pwdStart(&dirs)
	m = launch(t, m)
	if len(dirs) != 1 || dirs[0] != filepath.Join(base, "alpha", "inner") {
		t.Fatalf("start got dirs %q", dirs)
	}
	s := m.cur().panes[m.cur().index(m.cur().focus)].session
	if got := readUntil(t, s, want, 5*time.Second); !strings.Contains(got, want) {
		t.Fatalf("child did not print its directory %q: %q", want, got)
	}
}

func TestACPSessionAndListUseTabDirectory(t *testing.T) {
	f := newFakeACP(t, false)
	work := t.TempDir()
	list := []agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/vibe", Found: true, ACPPath: "/bin/vibe-acp"}}
	m := detectModel(list)
	m.tabs[0].dir = work
	var gotCwd string
	m.startACP = func(path, cwd string) (chatClient, error) {
		gotCwd = cwd
		return f.client, nil
	}
	d := newDriver(t, m)
	d.press(keyRune('j'))
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("chat to be ready", func(m Model) bool {
		return m.cur().panes[0].kind == kindChat && m.cur().panes[0].chat != nil && m.cur().panes[0].chat.ready
	})
	if gotCwd != work {
		t.Fatalf("agent started in %q, want %q", gotCwd, work)
	}
	for _, w := range f.drainSent(t) {
		if w.Method == "session/new" {
			var p struct {
				Cwd string `json:"cwd"`
			}
			if err := json.Unmarshal(w.Params, &p); err != nil || p.Cwd != work {
				t.Fatalf("session/new cwd = %q (%v), want %q", p.Cwd, err, work)
			}
			return
		}
	}
	t.Fatal("no session/new was sent")
}

// drainSent returns the messages the client has sent so far.
func (f *fakeACP) drainSent(t *testing.T) []wire {
	t.Helper()
	var out []wire
	for {
		select {
		case w := <-f.seen:
			out = append(out, w)
		case <-time.After(50 * time.Millisecond):
			return out
		}
	}
}

func TestAttachRootStaysAtPaneLaunchDirectory(t *testing.T) {
	f := newFakeACP(t, false)
	f.embedded = true
	a := t.TempDir()
	b := t.TempDir()
	if err := os.WriteFile(filepath.Join(a, "marker.txt"), []byte("ALPHA-CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}
	list := []agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/vibe", Found: true, ACPPath: "/bin/vibe-acp"}}
	m := detectModel(list)
	m.tabs[0].dir = a
	m.startACP = func(path, cwd string) (chatClient, error) { return f.client, nil }
	d := newDriver(t, m)
	d.press(keyRune('j'))
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("chat to be ready", func(m Model) bool {
		return m.cur().panes[0].kind == kindChat && m.cur().panes[0].chat != nil && m.cur().panes[0].chat.ready
	})
	// The tab moves on; the pane keeps the directory it was launched in.
	d.m.cur().dir = b
	if got := d.m.cur().panes[0].dir; got != a {
		t.Fatalf("pane dir = %q after the tab moved, want %q", got, a)
	}
	d.typeText("read @marker.txt")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	// The @file is read in a command; the pump delivers its result and starts the turn.
	d.until("attachment to be read", func(m Model) bool { return !m.cur().panes[0].chat.attaching })
	for _, w := range f.drainSent(t) {
		if w.Method == "session/prompt" {
			if !strings.Contains(string(w.Params), "ALPHA-CONTENT") {
				t.Fatalf("prompt did not attach the file from the pane's directory: %s", w.Params)
			}
			return
		}
	}
	t.Fatal("no session/prompt was sent")
}

func TestSetTabDirectoryAffectsNewPanesOnly(t *testing.T) {
	base := wsTree(t)
	a := filepath.Join(base, "alpha")
	m := detectModel(shAgents)
	m.cwd = base
	var dirs []string
	m.startPTY = pwdStart(&dirs)
	m = launch(t, m) // first pane, in the start directory

	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune(':'))
	m = typeRunes(t, m, "set tab directory")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.dirIn.open || m.dirIn.newTab {
		t.Fatalf("set tab directory did not open its prompt: %+v", m.dirIn)
	}
	m.dirIn.buf = []rune(a)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.dirIn.open || m.cur().dir != a {
		t.Fatalf("tab dir = %q, prompt open %v", m.cur().dir, m.dirIn.open)
	}
	if !strings.Contains(m.notice, "running panes keep theirs") {
		t.Fatalf("notice %q does not say that only new panes change", m.notice)
	}

	// A new split in the same tab launches in the new directory.
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune('|'))
	m = launch(t, m)
	if len(dirs) != 2 || dirs[0] != base || dirs[1] != a {
		t.Fatalf("start dirs = %q, want [%q %q]", dirs, base, a)
	}
	if first := m.cur().panes[0]; first.dir != base {
		t.Fatalf("first pane dir = %q, want the start directory %q", first.dir, base)
	}
}

func TestPathCompletionAndValidation(t *testing.T) {
	base := wsTree(t)
	cases := []struct {
		raw, want string
		ok        bool
	}{
		{"", "", false},
		{"  ", "", false},
		{"alpha", filepath.Join(base, "alpha"), true},
		{"alpha/inner/..", filepath.Join(base, "alpha"), true},
		{"nope", "", false},
		{"notes.txt", "", false},
	}
	for _, c := range cases {
		got, err := resolveDir(c.raw, base)
		if c.ok != (err == nil) || got != c.want {
			t.Errorf("resolveDir(%q) = %q, %v; want %q ok=%v", c.raw, got, err, c.want, c.ok)
		}
	}
	if _, err := resolveDir("alpha", ""); err == nil {
		t.Error("a relative path with no base was accepted")
	}

	t.Setenv("HOME", base)
	if got, err := resolveDir("~/beta", filepath.Join(base, "alpha")); err != nil || got != filepath.Join(base, "beta") {
		t.Errorf("~/beta = %q, %v", got, err)
	}
	if got, err := resolveDir("~", "/"); err != nil || got != base {
		t.Errorf("~ = %q, %v", got, err)
	}

	// One match completes with a slash; several complete to the common
	// prefix and are listed; hidden entries need a leading dot.
	if got, names := completeDir(base+"/al", base); got != base+"/alpha/" || !slices.Equal(names, []string{"alpha"}) {
		t.Errorf("complete al = %q %v", got, names)
	}
	if got, names := completeDir(base+"/", base); got != base+"/" || !slices.Equal(names, []string{"alpha", "beta"}) {
		t.Errorf("complete / = %q %v (hidden and files must be left out)", got, names)
	}
	if got, names := completeDir("alpha/i", base); got != "alpha/inner/" || len(names) != 1 {
		t.Errorf("relative complete = %q %v", got, names)
	}
	if got, names := completeDir(base+"/.h", base); got != base+"/.hidden/" || len(names) != 1 {
		t.Errorf("hidden complete = %q %v", got, names)
	}
	if got, names := completeDir("~/be", base); got != "~/beta/" || len(names) != 1 {
		t.Errorf("~ complete = %q %v", got, names)
	}
}

func TestDirPromptKeepsOpenOnBadPathAndCompletesWithTab(t *testing.T) {
	base := wsTree(t)
	m := detectModel(shAgents)
	m.cwd = base
	m = openNewTabDir(t, m, base+"/nope")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.dirIn.open || !strings.Contains(m.dirIn.msg, "no such directory") {
		t.Fatalf("bad path: open=%v msg=%q", m.dirIn.open, m.dirIn.msg)
	}
	if len(m.tabs) != 1 {
		t.Fatalf("a bad path made a tab: %d tabs", len(m.tabs))
	}
	// Erase the bad part and complete a name with Tab.
	for range "nope" {
		m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyTab})
	if got := string(m.dirIn.buf); got != base+"/" {
		t.Fatalf("tab over several names = %q", got)
	}
	if !strings.Contains(m.dirIn.msg, "alpha") || !strings.Contains(m.dirIn.msg, "beta") {
		t.Fatalf("candidates not listed: %q", m.dirIn.msg)
	}
	m = typeRunes(t, m, "be")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyTab})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.dirIn.open || len(m.tabs) != 2 || m.cur().dir != filepath.Join(base, "beta") {
		t.Fatalf("prompt open=%v tabs=%d dir=%q", m.dirIn.open, len(m.tabs), m.cur().dir)
	}
	if got := tabName(m.cur(), 1); got != "beta" {
		t.Fatalf("tab name %q, want the directory base name", got)
	}
	if !strings.Contains(strings.Join(tabEntries(m), ""), "2:beta") {
		t.Fatalf("tab bar lacks 2:beta: %q", tabEntries(m))
	}
}

func TestWorkspaceSavesAndRestoresTabDirectories(t *testing.T) {
	base := wsTree(t)
	file := filepath.Join(t.TempDir(), "ws.toml")
	m := detectModel(shAgents)
	m.cwd = base
	m = openNewTabDir(t, m, "beta")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m = m.WithWorkspace(file, base, nil)

	ws := m.snapshot()
	if ws.Tabs[0].Dir != "" || ws.Tabs[1].Dir != filepath.Join(base, "beta") {
		t.Fatalf("saved dirs %q %q", ws.Tabs[0].Dir, ws.Tabs[1].Dir)
	}
	if err := workspace.Save(file, *ws); err != nil {
		t.Fatal(err)
	}
	loaded, err := workspace.Load(file, base)
	if err != nil || loaded == nil {
		t.Fatalf("load: %v", err)
	}

	r := detectModel(shAgents).WithWorkspace(file, base, loaded)
	if len(r.tabs) != 2 || r.tabs[0].dir != "" || r.tabs[1].dir != filepath.Join(base, "beta") {
		t.Fatalf("restored dirs %q %q", r.tabs[0].dir, r.tabs[1].dir)
	}
	if r.notice != "" {
		t.Fatalf("unexpected notice on restore: %q", r.notice)
	}

	// A directory that is gone: the tab starts in the start directory, with a notice.
	gone := filepath.Join(base, "gone")
	loaded.Tabs[1].Dir = gone
	g := detectModel(shAgents).WithWorkspace(file, base, loaded)
	if g.tabs[1].dir != "" {
		t.Fatalf("missing dir kept: %q", g.tabs[1].dir)
	}
	// The notice shows each path through sanitize.ShortPath (noticePathMax
	// cells): a long temp dir loses its middle, and the leaf "gone" stays.
	want := fmt.Sprintf("1 saved tab directory is gone (%s): that tab starts in %s",
		sanitize.ShortPath(gone, noticePathMax), sanitize.ShortPath(base, noticePathMax))
	if g.notice != want {
		t.Fatalf("notice\n got %q\nwant %q", g.notice, want)
	}
	if !strings.Contains(g.notice, "/gone): ") {
		t.Fatalf("notice lost the leaf of the gone dir: %q", g.notice)
	}
	if got := g.tabDir(g.tabs[1]); got != base {
		t.Fatalf("fallback dir = %q, want %q", got, base)
	}
}

func TestTabDirectoryFramesShowBasenameAndSidebarLine(t *testing.T) {
	home := wsTree(t)
	t.Setenv("HOME", home)
	m := detectModel(shAgents)
	m.cwd = home
	m = openNewTabDir(t, m, "beta")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m.sidebar = true
	m = sized(m, 120, 30)
	view := checkFrame(t, m, 120, 30)
	lines := strings.Split(view, "\n")
	if !strings.Contains(ansi.Strip(lines[0]), "2:beta") {
		t.Fatalf("tab bar %q lacks the dir-named tab", ansi.Strip(lines[0]))
	}
	side := sideLines(t, m)
	if !hasLine(side, "~/beta") {
		t.Fatalf("sidebar lacks the tab directory line:\n%s", strings.Join(side, "\n"))
	}
	if !hasLine(side, "~") {
		t.Fatalf("sidebar lacks the home directory line for tab 1:\n%s", strings.Join(side, "\n"))
	}
	// The sidebar shows the directory in the sanitized form, and the same
	// frame comes back identical from the cache.
	if again := checkFrame(t, m, 120, 30); again != view {
		t.Fatal("frame changed between two views with the same state")
	}
}
