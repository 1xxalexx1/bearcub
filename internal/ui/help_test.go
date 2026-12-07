//go:build unix

package ui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/presets"
)

// frameOK reports whether lines is exactly h lines of w cells each.
func frameOK(t *testing.T, lines []string, w, h int) {
	t.Helper()
	if len(lines) != h {
		t.Fatalf("frame has %d lines, want %d", len(lines), h)
	}
	for i, l := range lines {
		if got := lipgloss.Width(l); got != w {
			t.Fatalf("line %d is %d cells, want %d: %q", i, got, w, l)
		}
	}
}

// openHelpWith opens the help overlay on m and delivers the config read the
// way the runtime would.
func openHelpWith(t *testing.T, m Model) Model {
	t.Helper()
	m, cmd := press(t, m, ctrlA())
	m, cmd = press(t, m, keyRune('?'))
	if !m.help.open {
		t.Fatal("ctrl-a ? did not open the help overlay")
	}
	if cmd == nil {
		t.Fatal("opening help should read config.toml in a Cmd")
	}
	msg, ok := cmd().(helpConfigMsg)
	if !ok {
		t.Fatalf("help read returned %T", cmd())
	}
	next, _ := m.Update(msg)
	return next.(Model)
}

// TestPrefixBindingsCoverPaletteHints checks the prefix table against the
// palette registry: every "ctrl-a X" hint has a row in the help.
func TestPrefixBindingsCoverPaletteHints(t *testing.T) {
	keys := map[string]bool{}
	for _, b := range prefixBindings {
		keys[b.keys] = true
	}
	for _, c := range staticCommands() {
		if strings.HasPrefix(c.hint, prefixTag+" ") && !keys[c.hint] {
			t.Errorf("palette command %q has hint %q, missing from prefixBindings", c.name, c.hint)
		}
	}
	for _, want := range []string{prefixTag + " b", prefixTag + " ?"} {
		if !keys[want] {
			t.Errorf("prefixBindings lacks %q", want)
		}
	}
}

func TestHelpListsEveryGroupAndRegistryCommands(t *testing.T) {
	m := sized(detectModel(catAgents), 100, 60)
	body := strings.Join(helpContent(m), "\n")
	for _, want := range []string{
		"Prefix keys", "Picker", "Chat pane", "Command palette", "Broadcast", "Mouse",
		"Palette commands", "Config", "Help",
		"split vertical", "broadcast prompt to agent panes…", "export chat transcript",
		"ctrl-a :", "ctrl-a ?", "ctrl-p",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("help content lacks %q", want)
		}
	}
	// The command group comes from the same registry as the palette: each
	// command's hint appears in the help.
	for _, c := range staticCommands() {
		hint := expandPrefix(c.hint, defaultPrefixName)
		if c.hint != "" && !strings.Contains(body, hint) {
			t.Errorf("help lacks the hint %q of %q", hint, c.name)
		}
	}
}

func TestHelpOpensFromPrefixAndPaletteAndCloses(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := sized(detectModel(catAgents), 80, 24)
	m = openHelpWith(t, m)

	m, _ = press(t, m, keyRune('q'))
	if m.help.open {
		t.Fatal("q should close the help overlay")
	}

	m = openHelpWith(t, m)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.help.open {
		t.Fatal("esc should close the help overlay")
	}

	m = typePalette(t, m, "help")
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.help.open || cmd == nil {
		t.Fatal("palette help: key bindings should open the overlay")
	}
}

func TestHelpTakesEveryKey(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := sized(detectModel(catAgents), 80, 24)
	m = launch(t, m)
	m = sized(m, 80, 24)
	m = openHelpWith(t, m)
	panes := len(m.cur().panes)
	// ctrl-a x would close the pane; ctrl-a q would quit. Neither may run.
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune('x'))
	if !m.help.open || len(m.cur().panes) != panes {
		t.Fatal("ctrl-a x should be ignored while the overlay is open")
	}
	// The q that follows ctrl-a closes the overlay; it does not quit.
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune('q'))
	if m.quitting || m.help.open {
		t.Fatalf("ctrl-a q with the overlay open: quitting=%v open=%v", m.quitting, m.help.open)
	}
}

func TestHelpFrameIsExactSize(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, sz := range [][2]int{{80, 24}, {40, 10}, {100, 60}, {12, 4}, {3, 2}} {
		m := sized(detectModel(catAgents), sz[0], sz[1])
		m = openHelpWith(t, m)
		frameOK(t, strings.Split(m.View(), "\n"), sz[0], sz[1])
	}
}

func TestHelpScrollsAndClamps(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := sized(detectModel(catAgents), 80, 10)
	m = openHelpWith(t, m)
	total := len(helpContent(m))
	if total <= m.helpBodyRows() {
		t.Fatalf("content (%d lines) should overflow 8 rows", total)
	}

	view := m.View()
	if !strings.Contains(view, "Config") || strings.Contains(view, "Help  ") {
		t.Fatalf("first page should start with the config group:\n%s", view)
	}

	m, _ = press(t, m, keyRune('G'))
	last := total - m.helpBodyRows()
	if m.help.scroll != last {
		t.Fatalf("G scrolled to %d, want %d", m.help.scroll, last)
	}
	if v := m.View(); strings.Contains(v, "Config (") || !strings.Contains(v, "Help") {
		t.Fatalf("last page should show the help group:\n%s", v)
	}

	for i := 0; i < total+5; i++ {
		m, _ = press(t, m, keyRune('j'))
	}
	if m.help.scroll != last {
		t.Fatalf("scroll went past the end: %d, want %d", m.help.scroll, last)
	}
	m, _ = press(t, m, keyRune('k'))
	m, _ = press(t, m, keyRune('g'))
	if m.help.scroll != 0 {
		t.Fatalf("g should go to the top, got %d", m.help.scroll)
	}
	m, _ = press(t, m, keyRune('k'))
	if m.help.scroll != 0 {
		t.Fatalf("k at the top should stay at 0, got %d", m.help.scroll)
	}
}

func TestHelpShowsConfigFileAndSections(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "bearcub"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := "theme = \"light\"\n[notify]\nbell = false\n"
	if err := os.WriteFile(filepath.Join(dir, "bearcub", "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	m := sized(detectModel(catAgents), 120, 40)
	m = openHelpWith(t, m)
	v := m.View()
	// A long path (a long TMPDIR) is shortened to the value column by
	// sanitize.ShortPath, which cuts the middle with "…" and keeps the leaf.
	// Then the file row must start with the path's head and end with its
	// tail. Otherwise the whole path must appear, with the layout whitespace
	// removed (a wrapped value): every character must still appear in order.
	path := filepath.Join(dir, "bearcub", "config.toml")
	flatPath := strings.Join(strings.Fields(path), "")
	if row, ok := helpFileRow(v); !ok {
		t.Errorf("help has no file row:\n%s", v)
	} else if head, tail, cut := strings.Cut(strings.Join(strings.Fields(row), ""), "…"); cut {
		if head == "" || !strings.HasPrefix(flatPath, head) || !strings.HasSuffix(flatPath, tail) || !strings.HasSuffix(tail, "bearcub/config.toml") {
			t.Errorf("help file row %q does not match the config path %q", row, path)
		}
	} else if flat := strings.Join(strings.Fields(v), ""); !strings.Contains(flat, flatPath) {
		t.Errorf("help lacks the config path %q:\n%s", path, v)
	}
	for _, want := range []string{"found", "theme, notify"} {
		if !strings.Contains(v, want) {
			t.Errorf("help lacks %q:\n%s", want, v)
		}
	}
}

// helpFileRow returns the value text of the help's "file" row, the line
// that starts with the label "file".
func helpFileRow(v string) (string, bool) {
	for _, line := range strings.Split(v, "\n") {
		trimmed := strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(trimmed, "file"); ok && strings.HasPrefix(rest, " ") {
			return strings.TrimSpace(rest), true
		}
	}
	return "", false
}

func TestHelpConfigMissingAndInvalid(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	missing := readHelpConfig()
	if missing.state != "not found: defaults in use" || len(missing.sections) != 0 {
		t.Fatalf("missing config: %+v", missing)
	}
	if err := os.MkdirAll(filepath.Join(dir, "bearcub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bearcub", "config.toml"), []byte("theme = [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := readHelpConfig()
	if bad.state != "invalid TOML: defaults in use" {
		t.Fatalf("invalid config state = %q", bad.state)
	}
	if strings.Contains(bad.state, "theme") {
		t.Fatal("the TOML error must not echo the file")
	}
}

func TestHelpEffectiveSettingsFromModel(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := sized(detectModel([]agents.Agent{}), 120, 60)
	m.mouse = false
	m = openHelpWith(t, m)
	body := strings.Join(helpContent(m), "\n")
	if !strings.Contains(body, "mouse") || !strings.Contains(body, "off") {
		t.Fatalf("help should show mouse off:\n%s", body)
	}
	if !strings.Contains(body, "presets") {
		t.Fatal("help should show the presets line")
	}
}

// TestHelpRelayoutsOnResize checks that a resize keeps the help scroll inside
// the new content and that the body is wrapped to the new width at once, not
// on the next key.
func TestHelpRelayoutsOnResize(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := sized(detectModel(catAgents), 100, 60)
	m = openHelpWith(t, m)
	m, _ = press(t, m, keyRune('G'))
	if m.help.scroll == 0 {
		t.Fatal("G did not scroll to the end of the help")
	}
	m = sized(m, 100, 200)
	if want := max(0, len(helpContent(m))-m.helpBodyRows()); m.help.scroll > want {
		t.Fatalf("scroll %d is past the new end %d after a resize", m.help.scroll, want)
	}
	m = sized(m, 30, 12)
	for i, l := range helpContent(m) {
		if w := lipgloss.Width(l); w > 30 {
			t.Fatalf("content line %d is %d cells after a resize to 30", i, w)
		}
	}
	frameOK(t, strings.Split(m.View(), "\n"), 30, 12)
}

// TestHelpPresetsWording shows whether presets come from presets.toml or are
// the built-in defaults.
func TestHelpPresetsWording(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	base := sized(detectModel(catAgents), 120, 60)

	m := base
	m.presetsReady, m.presetsFromFile = true, false
	m.presets = presets.Defaults()
	if got := presetsRow(m); got != "3 built-in defaults (no presets.toml)" {
		t.Fatalf("defaults row = %q", got)
	}

	m.presetsFromFile = true
	m.presets = []presets.Preset{{Name: "one"}, {Name: "two"}}
	if got := presetsRow(m); got != "2 from presets.toml" {
		t.Fatalf("file row = %q", got)
	}

	m.presetsErr, m.presets = true, nil
	if got := presetsRow(m); !strings.Contains(got, "invalid") {
		t.Fatalf("error row = %q", got)
	}

	base.presetsReady, base.presets = true, presets.Defaults()
	m = openHelpWith(t, base)
	if txt := strings.Join(helpContent(m), "\n"); !strings.Contains(txt, "built-in defaults (no presets.toml)") {
		t.Fatalf("help does not show the defaults wording:\n%s", txt)
	}
}

// prefixHandledKeys returns the keys prefixKey's switch handles, read from the
// case clauses of model.go. A string literal in a case is a handled key.
func prefixHandledKeys(t *testing.T) map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "model.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "prefixKey" {
			return true
		}
		found = true
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			cc, ok := n.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, e := range cc.List {
				if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					k, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					keys[k] = true
				}
			}
			return true
		})
		return false
	})
	if !found {
		t.Fatal("prefixKey not found in model.go")
	}
	return keys
}

// prefixRowKeys expands the key column of prefixBindings into the names
// prefixKey switches on: "ctrl-a X" is X, "1-9" is each digit, and
// "ctrl-a ctrl-a" is "ctrl+a" (the tea.KeyMsg String form).
func prefixRowKeys() map[string]bool {
	keys := map[string]bool{}
	for _, b := range prefixBindings {
		k := strings.TrimPrefix(b.keys, prefixTag+" ")
		switch {
		case k == prefixTag:
			// The literal row: prefixKey matches the prefix key itself in
			// its switch, a case the AST walk below does not see.
		case k == "1-9":
			for d := '1'; d <= '9'; d++ {
				keys[string(d)] = true
			}
		default:
			keys[k] = true
		}
	}
	return keys
}

// TestPrefixKeysHaveHelpRows fails when prefixKey handles a key that the help
// does not list, or the help lists a key prefixKey does not handle. Arrow keys
// are handled as aliases of the h/j/k/l rows, which say so in their text.
func TestPrefixKeysHaveHelpRows(t *testing.T) {
	handled := prefixHandledKeys(t)
	rows := prefixRowKeys()
	aliases := map[string]string{"left": "h", "down": "j", "up": "k", "right": "l"}
	for k := range handled {
		if _, ok := aliases[k]; ok {
			continue
		}
		if !rows[k] {
			t.Errorf("prefixKey handles %q but prefixBindings has no row for it", k)
		}
	}
	for k := range rows {
		if !handled[k] {
			t.Errorf("prefixBindings lists %q but prefixKey does not handle it", k)
		}
	}
	for alias, target := range aliases {
		if !handled[alias] || !handled[target] {
			t.Errorf("arrow alias %q -> %q: prefixKey lacks one side", alias, target)
		}
	}
}

// Key labels are not cut at 80x24: the key column widens to the longest label.
func TestHelpKeyLabelsVisibleAt80x24(t *testing.T) {
	m := sized(detectModel(catAgents), 80, 24)
	m = openHelpWith(t, m)
	body := ansi.Strip(strings.Join(helpContent(m), "\n"))
	for _, want := range []string{"click a line, click it again", "(ctrl-p / ctrl-n)"} {
		if !strings.Contains(body, want) {
			t.Errorf("help body lacks %q (cut label?)", want)
		}
	}
}
