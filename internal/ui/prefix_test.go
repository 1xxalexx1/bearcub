//go:build unix

package ui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// withPrefix sets the prefix key the next New reads, and restores the loader.
func withPrefix(t *testing.T, name string) {
	t.Helper()
	p, err := parsePrefix(name)
	if err != nil {
		t.Fatal(err)
	}
	prev := loadPrefixSetting
	loadPrefixSetting = func() (prefixSpec, error) { return p, nil }
	t.Cleanup(func() { loadPrefixSetting = prev })
}

func TestParsePrefixAccepts(t *testing.T) {
	cases := []struct {
		in, name, key string
		b             byte
	}{
		{"ctrl-a", "ctrl-a", "ctrl+a", 0x01},
		{"ctrl-b", "ctrl-b", "ctrl+b", 0x02},
		{"ctrl-p", "ctrl-p", "ctrl+p", 0x10},
		{"ctrl-z", "ctrl-z", "ctrl+z", 0x1a},
		{"  CTRL-B ", "ctrl-b", "ctrl+b", 0x02},
		{"ctrl-]", "ctrl-]", "ctrl+]", 0x1d},
		{`ctrl-\`, `ctrl-\`, `ctrl+\`, 0x1c},
	}
	for _, c := range cases {
		p, err := parsePrefix(c.in)
		if err != nil {
			t.Errorf("parsePrefix(%q): %v", c.in, err)
			continue
		}
		if p.name != c.name || p.key != c.key || p.b != c.b {
			t.Errorf("parsePrefix(%q) = %+v, want name %q key %q byte %#x", c.in, p, c.name, c.key, c.b)
		}
	}
}

func TestParsePrefixRejects(t *testing.T) {
	for _, in := range []string{
		"ctrl-c", "ctrl-h", "ctrl-i", "ctrl-j", "ctrl-m", "ctrl-[",
		"ctrl-space", "ctrl-@", "ctrl-1", "ctrl-", "ctrl-ab", "b", "", "alt-a", "ctrl+b",
	} {
		if p, err := parsePrefix(in); err == nil {
			t.Errorf("parsePrefix(%q) accepted as %+v", in, p)
		}
	}
}

func TestPrefixFromTOML(t *testing.T) {
	p, err := PrefixFromTOML("")
	if err != nil || p.name != defaultPrefixName {
		t.Fatalf("unset: %+v, %v", p, err)
	}
	p, err = PrefixFromTOML("mouse = false\nprefix = \"ctrl-b\"\n")
	if err != nil || p.name != "ctrl-b" || p.b != 2 {
		t.Fatalf("ctrl-b: %+v, %v", p, err)
	}
	for src, want := range map[string]string{
		"prefix = \"ctrl-c\"\n":     "collides with interrupt",
		"prefix = \"ctrl-[\"\n":     "collides with escape",
		"prefix = \"ctrl-space\"\n": "same byte as ctrl-@",
		"prefix = 3\n":              "must be a string",
		"prefix = \"\"\n":           "not a control key",
		"prefix = \n":               "invalid TOML",
	} {
		p, err := PrefixFromTOML(src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err %v, want %q", src, err, want)
		}
		if p != defaultPrefix {
			t.Errorf("%q: got %+v, want ctrl-a", src, p)
		}
		if err != nil && !strings.Contains(err.Error(), "using ctrl-a") && !strings.Contains(err.Error(), "invalid") {
			t.Errorf("%q: error should say ctrl-a is used: %v", src, err)
		}
	}
}

func TestNewReportsInvalidPrefixAndUsesCtrlA(t *testing.T) {
	prev := loadPrefixSetting
	t.Cleanup(func() { loadPrefixSetting = prev })
	loadPrefixSetting = func() (prefixSpec, error) { return PrefixFromTOML("prefix = \"ctrl-c\"\n") }
	m := New(stubDetector{})
	if m.prefixName() != "ctrl-a" {
		t.Fatalf("prefix = %q, want ctrl-a", m.prefixName())
	}
	if !strings.Contains(m.notice, "config: ") || !strings.Contains(m.notice, "ctrl-c") {
		t.Fatalf("notice = %q", m.notice)
	}
}

func TestZeroModelUsesCtrlA(t *testing.T) {
	var m Model
	if m.prefixName() != "ctrl-a" || m.prefixCfg().key != "ctrl+a" {
		t.Fatalf("zero model prefix = %+v", m.prefixCfg())
	}
}

func TestPrefixCtrlBSplits(t *testing.T) {
	withPrefix(t, "ctrl-b")
	m := detectModel(catAgents)
	if len(m.cur().panes) != 1 {
		t.Fatalf("panes = %d before split", len(m.cur().panes))
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlB})
	m, _ = press(t, m, keyRune('|'))
	if len(m.cur().panes) != 2 {
		t.Fatalf("ctrl-b | gave %d panes, want 2", len(m.cur().panes))
	}
}

func TestPrefixCtrlAGoesToChildWhenPrefixIsCtrlB(t *testing.T) {
	withPrefix(t, "ctrl-b")
	m := launch(t, detectModel(catAgents))
	cat := m.cur().panes[0].session
	m, _ = press(t, m, ctrlA())
	if m.prefix {
		t.Fatal("ctrl-a armed the prefix while the prefix is ctrl-b")
	}
	if !waitForOutput(cat, "\x01", "^A") {
		t.Fatal("child did not receive ctrl-a (0x01)")
	}
}

func TestPrefixCtrlBTwiceSendsLiteralCtrlB(t *testing.T) {
	withPrefix(t, "ctrl-b")
	m := launch(t, detectModel(catAgents))
	cat := m.cur().panes[0].session
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlB})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlB})
	if m.prefix {
		t.Fatal("prefix should clear after the literal")
	}
	if !waitForOutput(cat, "\x02", "^B") {
		t.Fatal("child did not receive ctrl-b (0x02)")
	}
}

func TestPrefixTextShowsConfiguredName(t *testing.T) {
	withPrefix(t, "ctrl-b")
	m := sized(detectModel(catAgents), 100, 30)
	if got := statusText(m); !strings.Contains(got, "ctrl-b then: | side · - stacked") || strings.Contains(got, "ctrl-a") {
		t.Fatalf("picker status = %q", got)
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlB})
	if got := statusText(m); !strings.HasPrefix(got, " ctrl-b … | side · - stacked") {
		t.Fatalf("armed status = %q", got)
	}

	// Help: the prefix table, its title, and the config row.
	body := strings.Join(helpContent(m), "\n")
	for _, want := range []string{"Prefix keys (ctrl-b, then the key)", "ctrl-b |", "ctrl-b ctrl-b", "send a literal ctrl-b"} {
		if !strings.Contains(body, want) {
			t.Errorf("help lacks %q", want)
		}
	}
	if strings.Contains(body, "ctrl-a") {
		t.Error("help still names ctrl-a")
	}
	found := false
	for _, b := range helpConfigRows(m) {
		found = found || (b.keys == "prefix" && b.desc == "ctrl-b")
	}
	if !found {
		t.Error("help config section lacks prefix ctrl-b")
	}

	// Palette: typed filter, then the hint column.
	m = sized(detectModel(catAgents), 100, 30)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlB})
	m, _ = press(t, m, keyRune(':'))
	for _, r := range "split" {
		m, _ = press(t, m, keyRune(r))
	}
	if v := m.View(); !strings.Contains(v, "ctrl-b |") || strings.Contains(v, "ctrl-a") {
		t.Errorf("palette view lacks ctrl-b hint or names ctrl-a:\n%s", v)
	}
}

func TestPrefixFrameAt100x30(t *testing.T) {
	withPrefix(t, "ctrl-b")
	m := sized(detectModel(catAgents), 100, 30)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlB})
	lines := strings.Split(m.View(), "\n")
	frameOK(t, lines, 100, 30)
	status := ansi.Strip(lines[len(lines)-1])
	if !strings.HasPrefix(status, " ctrl-b … | side · - stacked · h/j/k/l move") {
		t.Fatalf("status row = %q", status)
	}
	if strings.Contains(m.View(), "ctrl-a") {
		t.Fatal("frame still names ctrl-a")
	}
}

// TestNoLiteralCtrlAInUI scans the ui package's non-test source for string
// literals naming the default prefix. The name belongs in prefix.go only; UI
// text is written with {prefix} and expanded from the configured key.
func TestNoLiteralCtrlAInUI(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "prefix.go" {
			continue
		}
		checked++
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(s, "ctrl-a") || strings.Contains(s, "ctrl+a") {
				t.Errorf("%s: %s hard-codes the prefix; use {prefix} or m.prefixName()", fset.Position(lit.Pos()), lit.Value)
			}
			return true
		})
	}
	if checked == 0 {
		t.Fatal("no source files scanned")
	}
}
