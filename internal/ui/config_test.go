//go:build unix

package ui

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// cfgFixture is a fake home, project and XDG config dir, all under t.TempDir().
// HOME and XDG_CONFIG_HOME point at them too, so nothing reaches the real ones.
type cfgFixture struct {
	home, project, root string
}

func newCfgFixture(t *testing.T) cfgFixture {
	t.Helper()
	home, project, xdg := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, ".claude", "CLAUDE.md"), "# Mine\n\nBe brief.\n")
	write(filepath.Join(home, ".claude", "skills", "alpha", "SKILL.md"), "---\nname: alpha\ndescription: first\n---\nAlpha body\n")
	write(filepath.Join(home, ".claude", "skills", "beta", "SKILL.md"), "---\nname: beta\ndescription: second\n---\nBeta body\n")
	write(filepath.Join(home, ".vibe", "AGENTS.md"), "Vibe notes\n")
	write(filepath.Join(project, ".mcp.json"), `{"mcpServers": {"fs": {"command": "npx", "args": ["-y", "fs-server"], "env": {"TOKEN": "sekret-value"}}}}`+"\n")
	return cfgFixture{home: home, project: project, root: filepath.Join(xdg, "bearcub")}
}

// pump runs cmd and feeds every message it produces back into the model,
// until no command is left. Commands here do file I/O only, so this returns.
func pump(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for i := 0; cmd != nil && i < 50; i++ {
		var next []tea.Cmd
		for _, msg := range collect(cmd) {
			var c tea.Cmd
			m, c = update(t, m, msg)
			next = append(next, c)
		}
		cmd = tea.Batch(next...)
	}
	if cmd != nil {
		t.Fatal("commands did not settle")
	}
	return m
}

// cfgModel opens the config manager with ctrl-a C at w x h and waits for the load.
func cfgModel(t *testing.T, f cfgFixture, w, h int) Model {
	t.Helper()
	m := New(stubDetector{})
	m.cfgEnv = configEnv{Home: f.home, Project: f.project, CanonRoot: f.root}
	m = sized(m, w, h)
	m, _ = press(t, m, ctrlA())
	m, cmd := press(t, m, keyRune('C'))
	return pump(t, m, cmd)
}

// keyDo sends one key and runs the commands it starts.
func keyDo(t *testing.T, m Model, k tea.KeyMsg) Model {
	t.Helper()
	m, cmd := press(t, m, k)
	return pump(t, m, cmd)
}

// cfgOf returns the state of the config pane in the active tab.
func cfgOf(t *testing.T, m Model) *configState {
	t.Helper()
	for _, p := range m.cur().panes {
		if p.kind == kindConfig {
			return p.cfg
		}
	}
	t.Fatal("no config pane in the active tab")
	return nil
}

// cfgSelect moves the tree cursor onto the agent or item called name in group.
func cfgSelect(t *testing.T, m Model, group, name string) Model {
	t.Helper()
	c := cfgOf(t, m)
	for i, r := range c.rows {
		if r.group == group && r.name == name && (r.kind == cfgRowItem || r.kind == cfgRowAgent) {
			c.cursor = i
			return m
		}
	}
	t.Fatalf("no tree row %s/%s", group, name)
	return m
}

// cfgDropFS takes the project MCP server fs out of claude's profile. Import
// reads it from the project's .mcp.json, and Apply refuses to write a server
// bearcub did not write, so the apply tests drop it first.
func cfgDropFS(t *testing.T, m Model) Model {
	t.Helper()
	m = cfgSelect(t, m, canon.KindMCP, "fs")
	m = keyDo(t, m, tea.KeyMsg{Type: tea.KeyTab})
	m = keyDo(t, m, keyRune('x'))
	return keyDo(t, m, tea.KeyMsg{Type: tea.KeyTab})
}

// plainView is the plain text of the frame.
func plainView(m Model) string { return ansi.Strip(m.View()) }

// flat drops the frame borders, spaces and line breaks, so a path that the
// modal wrapped over several rows is one string again. The result does not
// depend on how long the path is or where it wraps.
func flat(s string) string {
	return strings.NewReplacer("│", "", " ", "", "\n", "").Replace(s)
}

// snapshotTree maps every regular file under dir (relative path) to its bytes.
func snapshotTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(dir, p)
			out[rel] = string(data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestConfigOpenWithoutStoreShowsImportHint(t *testing.T) {
	f := newCfgFixture(t)
	m := cfgModel(t, f, 100, 30)
	if got := plainView(m); !strings.Contains(got, "No canonical store yet — press i to import from your agents") {
		t.Fatalf("no import hint:\n%s", got)
	}
	if _, err := os.Stat(f.root); !os.IsNotExist(err) {
		t.Fatalf("opening the pane must not create the store, stat err %v", err)
	}
}

func TestConfigImportWritesOnlyCanonRootAndShowsCounts(t *testing.T) {
	f := newCfgFixture(t)
	before := snapshotTree(t, f.home)
	m := cfgModel(t, f, 100, 30)
	m = importProject(t, m)

	got := plainView(m)
	for _, want := range []string{"Imported into", "claude", "1 instruction(s), 2 skill(s), 1 MCP server(s)", "vibe"} {
		if !strings.Contains(got, want) {
			t.Fatalf("import report lacks %q:\n%s", want, got)
		}
	}
	m = keyDo(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if got := plainView(m); !strings.Contains(got, "Skills (2)") || !strings.Contains(got, "MCP (1)") {
		t.Fatalf("tree does not show counts:\n%s", got)
	}
	if !snapshotEqual(snapshotTree(t, f.home), before) {
		t.Fatal("import changed the agent's home")
	}
	if _, err := os.Stat(filepath.Join(f.root, canon.DirPrompts, "claude-instructions.md")); err != nil {
		t.Fatalf("store not written under canon root: %v", err)
	}
}

func snapshotEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestConfigToggleSkillUpdatesProfile(t *testing.T) {
	f := newCfgFixture(t)
	m := cfgModel(t, f, 100, 30)
	m = importProject(t, m)
	m = keyDo(t, m, tea.KeyMsg{Type: tea.KeyEsc})

	m = cfgSelect(t, m, canon.KindSkills, "beta")
	m = keyDo(t, m, tea.KeyMsg{Type: tea.KeyTab})
	m = keyDo(t, m, keyRune('x'))

	s, err := canon.Load(f.root)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Profiles["claude"].Skills; len(got) != 1 || got[0] != "alpha" {
		t.Fatalf("claude skills after toggle = %v, want [alpha]", got)
	}
	data, err := os.ReadFile(filepath.Join(f.root, canon.DirProfiles, "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `skills = ["alpha"]`) {
		t.Fatalf("profile file:\n%s", data)
	}
	if !strings.Contains(plainView(m), "beta") {
		t.Fatal("beta vanished from the tree")
	}
	// Toggling back on restores the list.
	m = keyDo(t, m, keyRune('x'))
	s, _ = canon.Load(f.root)
	if got := s.Profiles["claude"].Skills; len(got) != 2 {
		t.Fatalf("claude skills after second toggle = %v, want both", got)
	}
}

func TestConfigPlanShowsDiffWithoutWriting(t *testing.T) {
	f := newCfgFixture(t)
	before := snapshotTree(t, f.home)
	m := cfgModel(t, f, 100, 30)
	m = importProject(t, m)
	m = keyDo(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	m = keyDo(t, m, keyRune('p'))

	got := plainView(m)
	if !strings.Contains(got, "conflict") {
		t.Fatalf("project MCP server fs should show as a conflict before it is dropped:\n%s", got)
	}
	for _, want := range []string{"plan for claude, codex, vibe, hermes", "[claude] update", "bearcub:begin", "conflict"} {
		if !strings.Contains(got, want) {
			t.Fatalf("plan view lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "sekret-value") {
		t.Fatal("plan printed an env value")
	}
	if !snapshotEqual(snapshotTree(t, f.home), before) {
		t.Fatal("plan wrote into the home directory")
	}
}

func TestConfigApplyNeedsY(t *testing.T) {
	f := newCfgFixture(t)
	before := snapshotTree(t, f.home)
	m := cfgModel(t, f, 100, 30)
	m = importProject(t, m)
	m = keyDo(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	m = cfgDropFS(t, m)

	m = keyDo(t, m, keyRune('a'))
	if got := plainView(m); !strings.Contains(got, "Apply ") || !strings.Contains(got, "[y/N]") {
		t.Fatalf("no confirm question:\n%s", got)
	}
	m = keyDo(t, m, keyRune('n'))
	if !snapshotEqual(snapshotTree(t, f.home), before) {
		t.Fatal("n wrote into the home directory")
	}
	if _, err := os.Stat(filepath.Join(f.root, canon.DirBackups)); !os.IsNotExist(err) {
		t.Fatal("n created a backup")
	}

	m = keyDo(t, m, keyRune('a'))
	m = confirmYes(t, m)
	data, _ := os.ReadFile(filepath.Join(f.home, ".claude", "CLAUDE.md"))
	if !strings.Contains(string(data), "bearcub:begin") {
		t.Fatalf("y did not apply:\n%s", data)
	}
	if got := plainView(m); !strings.Contains(got, "backup ") {
		t.Fatalf("no backup timestamp shown:\n%s", got)
	}
}

func TestConfigRestoreReturnsOriginalBytes(t *testing.T) {
	f := newCfgFixture(t)
	before := snapshotTree(t, f.home)
	beforeProject := snapshotTree(t, f.project)
	m := cfgModel(t, f, 100, 30)
	m = importProject(t, m)
	m = keyDo(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	m = cfgDropFS(t, m)
	m = keyDo(t, m, keyRune('a'))
	m = confirmYes(t, m)
	if snapshotEqual(snapshotTree(t, f.home), before) {
		t.Fatal("apply changed nothing; the restore check would prove nothing")
	}

	m = keyDo(t, m, keyRune('u'))
	m = keyDo(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if got := plainView(m); !strings.Contains(got, "Restore backup") {
		t.Fatalf("no restore question:\n%s", got)
	}
	m = confirmYes(t, m)

	if !snapshotEqual(snapshotTree(t, f.home), before) {
		t.Fatal("restore did not return the home directory to its original bytes")
	}
	if !snapshotEqual(snapshotTree(t, f.project), beforeProject) {
		t.Fatal("restore did not return the project's .mcp.json to its original bytes")
	}
	if !bytes.Contains(mustRead(t, filepath.Join(f.project, ".mcp.json")), []byte("sekret-value")) {
		t.Fatal("original .mcp.json lost its env value")
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestConfigDriftBadgeAfterHandEdit(t *testing.T) {
	f := newCfgFixture(t)
	m := cfgModel(t, f, 100, 30)
	m = importProject(t, m)
	m = keyDo(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	m = cfgDropFS(t, m)
	m = keyDo(t, m, keyRune('a'))
	m = confirmYes(t, m)
	if got := plainView(m); strings.Contains(got, "claude drift") || !strings.Contains(got, "claude in sync") {
		t.Fatalf("expected in sync right after apply:\n%s", got)
	}

	claude := filepath.Join(f.home, ".claude", "CLAUDE.md")
	data := mustRead(t, claude)
	edited := strings.Replace(string(data), "Be brief.", "Be very brief.", 1)
	if edited == string(data) {
		t.Fatal("hand edit did not change the block")
	}
	if err := os.WriteFile(claude, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	m = keyDo(t, m, keyRune('r'))
	if got := plainView(m); !strings.Contains(got, "claude drift") {
		t.Fatalf("no drift badge after hand edit:\n%s", got)
	}
}

func TestConfigFrameSize(t *testing.T) {
	for _, sz := range []struct{ w, h int }{{100, 30}, {40, 12}} {
		f := newCfgFixture(t)
		m := cfgModel(t, f, sz.w, sz.h)
		m = importProject(t, m)
		m = keyDo(t, m, tea.KeyMsg{Type: tea.KeyEsc})
		for _, stage := range []string{"with store", "in details"} {
			if stage == "in details" {
				m = keyDo(t, m, tea.KeyMsg{Type: tea.KeyTab})
				m = cfgSelect(t, m, canon.KindSkills, "alpha")
			}
			lines := strings.Split(m.View(), "\n")
			if len(lines) != sz.h {
				t.Fatalf("%dx%d %s: %d lines", sz.w, sz.h, stage, len(lines))
			}
			for i, l := range lines {
				if w := lipgloss.Width(l); w != sz.w {
					t.Fatalf("%dx%d %s: line %d is %d cells, want %d: %q", sz.w, sz.h, stage, i, w, sz.w, ansi.Strip(l))
				}
			}
		}
	}
}

// cfgUnseenRows is how many wrapped rows of the open text view have no mark
// yet. It renders first, so the page on screen now is marked.
func cfgUnseenRows(t *testing.T, m Model) int {
	t.Helper()
	_ = m.View()
	n := 0
	for _, ok := range cfgOf(t, m).seen {
		if !ok {
			n++
		}
	}
	return n
}

// confirmYes answers y to a question the way a user does. Over a text view y
// is pressed until every row has been paged through (each y shows the next page),
// and one more y confirms.
func confirmYes(t *testing.T, m Model) Model {
	t.Helper()
	for i := 0; i < 500; i++ {
		c := cfgOf(t, m)
		if c.confirm == cfgConfirmNone || c.mode != cfgModeText || cfgUnseenRows(t, m) == 0 {
			break
		}
		m = keyDo(t, m, keyRune('y'))
	}
	return keyDo(t, m, keyRune('y'))
}

// importHome imports the home files: i shows the preview, y saves it.
func importHome(t *testing.T, m Model) Model {
	t.Helper()
	m = keyDo(t, m, keyRune('i'))
	return confirmYes(t, m)
}

// importProject imports the home files and the project files: P lists the
// project files, y reads them, and the preview then needs y to be saved.
func importProject(t *testing.T, m Model) Model {
	t.Helper()
	m = keyDo(t, m, keyRune('P'))
	m = confirmYes(t, m)
	m = confirmYes(t, m)
	return m
}

// TestConfigImportIsHomeOnlyByDefault: i reads the home files. The project's
// .mcp.json (the fixture's "fs" server) is not in the import.
func TestConfigImportIsHomeOnlyByDefault(t *testing.T) {
	f := newCfgFixture(t)
	m := importHome(t, cfgModel(t, f, 100, 30))
	if got := cfgOf(t, m).store.MCP; len(got) != 0 {
		t.Fatalf("home-only import brought project servers: %v", got)
	}
}

// TestConfigImportPreviewThenDeclineWritesNothing: the preview is shown, n
// cancels it, and no store is created.
func TestConfigImportPreviewThenDeclineWritesNothing(t *testing.T) {
	f := newCfgFixture(t)
	m := cfgModel(t, f, 100, 30)
	m = keyDo(t, m, keyRune('i'))
	if got := plainView(m); !strings.Contains(got, "Save this import?") {
		t.Fatalf("no confirmation before the save:\n%s", got)
	}
	m = keyDo(t, m, keyRune('n'))
	if got := plainView(m); !strings.Contains(got, "aborted; nothing written") {
		t.Fatalf("decline not reported:\n%s", got)
	}
	if _, err := os.Stat(f.root); !os.IsNotExist(err) {
		t.Fatalf("declined import created the store (stat err %v)", err)
	}
}

// TestConfigProjectFilesListedBeforeRead: P names the project files and asks
// first. Declining reads nothing.
func TestConfigProjectFilesListedBeforeRead(t *testing.T) {
	f := newCfgFixture(t)
	m := keyDo(t, cfgModel(t, f, 100, 30), keyRune('P'))
	got := plainView(m)
	if !strings.Contains(got, "Read these project files?") || !strings.Contains(flat(got), flat(filepath.Join(f.project, ".mcp.json"))) {
		t.Fatalf("project files not listed before reading:\n%s", got)
	}
	m = keyDo(t, m, keyRune('n'))
	if _, err := os.Stat(f.root); !os.IsNotExist(err) {
		t.Fatalf("declined project read created the store (stat err %v)", err)
	}
}

// TestConfigProjectPreviewNamesSource: after y on the project files, the
// preview names each project server and its file, marked as project scope.
func TestConfigProjectPreviewNamesSource(t *testing.T) {
	f := newCfgFixture(t)
	// The preview lists the files read before the MCP servers, and each path
	// wraps to the pane width. Source paths are capped at 200 runes, so 60
	// rows fit the whole preview whatever TMPDIR is.
	m := keyDo(t, cfgModel(t, f, 100, 60), keyRune('P'))
	m = confirmYes(t, m)
	got := plainView(m)
	if !strings.Contains(got, "(project)") || !strings.Contains(got, "fs") {
		t.Fatalf("preview lacks the project server:\n%s", got)
	}
	m = keyDo(t, m, keyRune('n'))
	if _, err := os.Stat(f.root); !os.IsNotExist(err) {
		t.Fatal("declined preview created the store")
	}
}

// longProject moves the fixture's project into a directory whose path is at
// least n characters long, and writes the same .mcp.json there. Import reads
// the project servers from it, and their source paths wrap in the preview.
func longProject(t *testing.T, f cfgFixture, n int) cfgFixture {
	t.Helper()
	p := f.project
	for len(p) < n {
		p = filepath.Join(p, "project-dir-segment")
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(f.project, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, ".mcp.json"), src, 0o644); err != nil {
		t.Fatal(err)
	}
	f.project = p
	return f
}

// lastTextLine is the last non-blank line of the open text view.
func lastTextLine(t *testing.T, m Model) string {
	t.Helper()
	c := cfgOf(t, m)
	for i := len(c.text) - 1; i >= 0; i-- {
		if strings.TrimSpace(c.text[i]) != "" {
			return c.text[i]
		}
	}
	t.Fatal("the text view is empty")
	return ""
}

// projectServerLine is the preview line of the project server fs.
func projectServerLine(t *testing.T, m Model) string {
	t.Helper()
	for _, l := range cfgOf(t, m).text {
		if strings.Contains(l, "(project)") {
			return l
		}
	}
	t.Fatal("the preview has no project server line")
	return ""
}

// TestConfigImportLongPathMCPSectionReachable: with a 230-character project
// path the preview wraps. Paging down must bring the project server's line
// (its last row, "(project)") on screen, and the end of the preview must be
// on screen at the bottom.
func TestConfigImportLongPathMCPSectionReachable(t *testing.T) {
	const marker = "(project)"
	for _, h := range []int{20, 30} {
		f := longProject(t, newCfgFixture(t), 230)
		m := keyDo(t, cfgModel(t, f, 80, h), keyRune('P'))
		m = keyDo(t, m, keyRune('y'))
		end := flat(lastTextLine(t, m))

		seen := strings.Contains(flat(plainView(m)), marker)
		for i := 0; i < 200; i++ {
			before := cfgOf(t, m).scroll
			m = keyDo(t, m, tea.KeyMsg{Type: tea.KeyPgDown})
			if strings.Contains(flat(plainView(m)), marker) {
				seen = true
			}
			if cfgOf(t, m).scroll == before {
				break
			}
		}
		if !seen {
			t.Fatalf("h=%d: the project server (%s) was never on screen while paging down:\n%s", h, marker, plainView(m))
		}
		m = keyDo(t, m, keyRune('G'))
		if got := flat(plainView(m)); !strings.Contains(got, end) {
			t.Fatalf("h=%d: the end of the preview is not on screen at the bottom (want %q):\n%s", h, end, plainView(m))
		}
	}
}

// TestConfigImportShowsMoreBelowAndYScrollsFirst: with rows not yet paged
// through, the notice says how many are left. Each y pages to the first unseen row and
// does not save; only the y after the last unseen page saves.
func TestConfigImportShowsMoreBelowAndYScrollsFirst(t *testing.T) {
	f := longProject(t, newCfgFixture(t), 230)
	m := keyDo(t, cfgModel(t, f, 80, 20), keyRune('P'))
	m = keyDo(t, m, keyRune('y'))
	if got := plainView(m); !strings.Contains(got, "rows left to page through · y shows the next page") {
		t.Fatalf("no unseen-rows notice with content under the fold:\n%s", got)
	}
	for cfgUnseenRows(t, m) > 0 {
		m = keyDo(t, m, keyRune('y'))
		if cfgOf(t, m).confirm != cfgConfirmImport {
			t.Fatal("the question closed before the save")
		}
		if _, err := os.Stat(f.root); !os.IsNotExist(err) {
			t.Fatal("y with rows still unseen wrote the store")
		}
	}
	if got := plainView(m); !strings.Contains(got, "every row paged through") {
		t.Fatalf("no all-shown notice after the last page:\n%s", got)
	}
	m = keyDo(t, m, keyRune('y'))
	if _, err := os.Stat(f.root); err != nil {
		t.Fatalf("y after the last page did not save the import: %v", err)
	}
}
