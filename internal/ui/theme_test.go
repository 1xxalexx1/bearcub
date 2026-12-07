//go:build unix

package ui

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
)

// The tests run without a terminal, so lipgloss renders no colour unless a
// test forces a profile. The constants passed to lipgloss.SetColorProfile are
// termenv.TrueColor (0) and termenv.ANSI256 (1); the test binary does not
// import termenv itself.

// Tests never read the user's config.toml or NO_COLOR: New gets the default
// theme unless a test sets it up.
func init() {
	loadThemeSettings = func() (string, bool, error) { return "", false, nil }
	loadMouseSetting = func() (bool, error) { return true, nil }
}

// withTrueColor forces 24-bit colour for the test and restores the profile after.
func withTrueColor(t *testing.T) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(0)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
}

// withANSI256 forces 256-colour output for the test and restores the profile after.
func withANSI256(t *testing.T) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(1)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
}

// colorSGR matches an SGR sequence that sets a 256-colour or truecolour foreground or background.
var colorSGR = regexp.MustCompile(`\x1b\[[0-9;]*(38|48);[25];`)

// themeModel is a model with one chat pane (vibe over the fake agent) next to a
// picker, in an 80x24 window.
func themeModel(t *testing.T) *driver {
	t.Helper()
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	d.press(ctrlA())
	d.press(keyRune('|')) // split: a picker beside the chat
	return d
}

// frameLines checks the frame is exactly w x h cells and returns its lines.
func frameLines(t *testing.T, v string, w, h int) []string {
	t.Helper()
	lines := strings.Split(v, "\n")
	if len(lines) != h {
		t.Fatalf("frame has %d lines, want %d", len(lines), h)
	}
	for i, l := range lines {
		if got := lipgloss.Width(l); got != w {
			t.Fatalf("line %d is %d cells wide, want %d: %q", i, got, w, ansi.Strip(l))
		}
	}
	return lines
}

func TestEveryThemeRendersAnExactFrame(t *testing.T) {
	withTrueColor(t)
	d := themeModel(t)
	plain := ""
	for _, name := range themeNames {
		th, ok := themeByName(name)
		if !ok {
			t.Fatalf("theme %q is not built in", name)
		}
		m := d.m.applyTheme(th.Name)
		if m.theme.Name != name {
			t.Fatalf("applyTheme(%q) gave theme %q", name, m.theme.Name)
		}
		v := m.View()
		lines := frameLines(t, v, 80, 24)
		if !strings.Contains(ansi.Strip(v), "vibe · chat") {
			t.Fatalf("%s: chat pane title missing:\n%s", name, ansi.Strip(v))
		}
		// Themes change styles only: the characters on screen are the same.
		text := strings.Join(lines, "\n")
		stripped := ansi.Strip(text)
		if plain == "" {
			plain = stripped
		} else if stripped != plain {
			t.Fatalf("%s: text differs from the default theme:\n%s\n--- default:\n%s", name, stripped, plain)
		}
	}
}

func TestThemesDifferInColour(t *testing.T) {
	withTrueColor(t)
	d := themeModel(t)
	seen := map[string]string{}
	for _, name := range []string{themeDefault, themeLight} {
		seen[name] = d.m.applyTheme(name).View()
	}
	if seen[themeDefault] == seen[themeLight] {
		t.Fatal("light and default render identically")
	}
	if !colorSGR.MatchString(seen[themeDefault]) || !colorSGR.MatchString(seen[themeLight]) {
		t.Fatal("default and light should emit colour codes")
	}
}

func TestMonoHasNoColourCodes(t *testing.T) {
	withANSI256(t)
	d := themeModel(t)
	m := d.m.applyTheme(themeMono)
	// The palette is open too: it has its own styles.
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, keyRune(':'))
	for _, v := range []string{m.View(), d.m.applyTheme(themeMono).View()} {
		if colorSGR.MatchString(v) {
			t.Fatalf("mono output has a colour code:\n%q", v)
		}
		if strings.Contains(v, "38;5") || strings.Contains(v, "48;5") || strings.Contains(v, "38;2") {
			t.Fatalf("mono output has a colour SGR:\n%q", v)
		}
	}
	if !strings.Contains(d.m.applyTheme(themeDefault).View(), "38;5;") {
		t.Fatal("control: the default theme should emit a 256-colour code under this profile")
	}
}

func TestMonoKeepsEmphasis(t *testing.T) {
	withANSI256(t)
	d := themeModel(t)
	v := d.m.applyTheme(themeMono).View()
	if !strings.Contains(v, "\x1b[1m") || !strings.Contains(v, "\x1b[7m") {
		t.Fatalf("mono should still use bold and reverse for emphasis:\n%q", v)
	}
}

// configDir points XDG_CONFIG_HOME at a fresh directory with config.toml content.
func configDir(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if content != "" {
		if err := os.MkdirAll(filepath.Join(dir, "bearcub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "bearcub", "config.toml"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestThemeNameFromConfig(t *testing.T) {
	cases := []struct {
		src, want string
		wantErr   bool
	}{
		{"", "", false},
		{"theme = \"light\"\n", "light", false},
		{"theme = \"mono\"\n[resume]\nenabled = true\n", "mono", false},
		{"[resume]\nenabled = true\ntheme = \"mono\"\n", "", false},
		{"theme = 3\n", "", true},
		{"theme = \n", "", true},
	}
	for _, c := range cases {
		got, err := ThemeNameFromTOML(c.src)
		if (err != nil) != c.wantErr || got != c.want {
			t.Fatalf("ThemeNameFromTOML(%q) = %q, %v; want %q, error %v", c.src, got, err, c.want, c.wantErr)
		}
	}
}

func TestConfigThemeSelectsTheme(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	configDir(t, "theme = \"light\"\n")
	name, noColor, err := readThemeSettings()
	if err != nil || noColor || name != "light" {
		t.Fatalf("readThemeSettings = %q, %v, %v", name, noColor, err)
	}
	if th, notice := resolveTheme(name, noColor); th.Name != "light" || notice != "" {
		t.Fatalf("resolve = %q, %q", th.Name, notice)
	}
}

func TestUnknownThemeNameFallsBackWithNotice(t *testing.T) {
	th, notice := resolveTheme("neon", false)
	if th.Name != themeDefault {
		t.Fatalf("unknown theme gave %q, want default", th.Name)
	}
	if !strings.Contains(notice, "unknown theme") || !strings.Contains(notice, "neon") {
		t.Fatalf("notice = %q", notice)
	}
}

func TestNoColorForcesMonoEvenWithAConfiguredTheme(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	configDir(t, "theme = \"light\"\n")
	prev := loadThemeSettings
	loadThemeSettings = readThemeSettings
	t.Cleanup(func() { loadThemeSettings = prev })

	m := New(stubDetector{})
	if m.theme.Name != themeMono || !m.noColor {
		t.Fatalf("NO_COLOR gave theme %q (noColor %v), want mono", m.theme.Name, m.noColor)
	}
	// The palette cannot undo it either.
	m = m.applyTheme(themeLight)
	if m.theme.Name != themeMono || !strings.Contains(m.notice, "NO_COLOR") {
		t.Fatalf("palette under NO_COLOR gave %q, notice %q", m.theme.Name, m.notice)
	}
}

func TestPaletteSwitchesThemeLiveWithoutSaving(t *testing.T) {
	withTrueColor(t)
	dir := configDir(t, "")
	f := newFakeACP(t, false)
	m := chatModel(t, f).m
	before := m.View()

	m = typePalette(t, m, "theme: light")
	if !hasItem(m, "theme: light") {
		t.Fatal("palette does not list theme: light")
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.theme.Name != themeLight {
		t.Fatalf("theme after palette = %q, want light", m.theme.Name)
	}
	if m.View() == before {
		t.Fatal("palette switch did not change the colours of the frame")
	}
	if _, err := os.Stat(filepath.Join(dir, "bearcub", "config.toml")); err == nil {
		t.Fatal("palette switch wrote config.toml")
	}
	m = typePalette(t, m, "theme: mono")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.theme.Name != themeMono {
		t.Fatalf("theme after second switch = %q, want mono", m.theme.Name)
	}
}

// keep agents imported for the detector helpers used above
var _ = agents.Registry
