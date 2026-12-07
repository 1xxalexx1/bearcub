//go:build unix

package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// addDanglingHermes gives the fake home a Hermes skills folder with n links
// whose targets do not exist, as copied from another machine.
func addDanglingHermes(t *testing.T, f cfgFixture, n int) {
	t.Helper()
	skills := filepath.Join(f.home, ".hermes", "skills")
	if err := os.MkdirAll(skills, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("dangling-%02d", i)
		if err := os.Symlink("/Users/elsewhere/.hermes/skills/"+name, filepath.Join(skills, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConfigImportReportGroupsAndVToggles(t *testing.T) {
	f := newCfgFixture(t)
	addDanglingHermes(t, f, 10)
	m := cfgModel(t, f, 100, 30)
	m = importProject(t, m)

	got := plainView(m)
	if !strings.Contains(got, "hermes: 10 symlinks skipped (dangling: 10) — e.g. dangling-00, dangling-01, dangling-02") {
		t.Fatalf("grouped summary missing:\n%s", got)
	}
	if strings.Contains(got, "dangling-05") {
		t.Fatalf("grouped view lists the links one by one:\n%s", got)
	}
	if !strings.Contains(got, "v to list all") {
		t.Fatalf("no hint for v:\n%s", got)
	}

	m = keyDo(t, m, keyRune('v'))
	// The list is longer than the pane, so check the report lines themselves.
	if all := strings.Join(cfgOf(t, m).text, "\n"); !strings.Contains(all, "dangling-09") || strings.Contains(all, "e.g.") {
		t.Fatalf("v did not list every warning:\n%s", all)
	}
	if !strings.Contains(cfgOf(t, m).notice, "every one") {
		t.Fatalf("no notice after v: %q", cfgOf(t, m).notice)
	}

	m = keyDo(t, m, keyRune('v'))
	if got := plainView(m); !strings.Contains(got, "e.g. dangling-00") {
		t.Fatalf("second v did not group again:\n%s", got)
	}
}

func TestConfigVDoesNothingOutsideImportReport(t *testing.T) {
	f := newCfgFixture(t)
	m := cfgModel(t, f, 100, 30)
	m = importProject(t, m)
	m = keyDo(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	before := cfgOf(t, m).verbose
	m = keyDo(t, m, keyRune('v'))
	if cfgOf(t, m).verbose != before {
		t.Fatal("v toggled warnings from the tree")
	}
}

// TestConfigImportFrameWithGroupedWarning pins the whole frame of the import
// report with a grouped warning. The two instruction files that would add
// long warnings with temp paths are removed. The canonical root is relative
// to the working directory, so the frame shows "bearcub" whatever the temp
// directory is: an absolute root would wrap across the frame, and its length
// would depend on TMPDIR.
func TestConfigImportFrameWithGroupedWarning(t *testing.T) {
	f := newCfgFixture(t)
	addDanglingHermes(t, f, 10)
	for _, rel := range []string{".claude/CLAUDE.md", ".vibe/AGENTS.md"} {
		if err := os.Remove(filepath.Join(f.home, rel)); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(filepath.Dir(f.root))
	f.root = filepath.Base(f.root)
	m := cfgModel(t, f, 100, 30)
	m = importProject(t, m)
	assertFrame(t, plainView(m), wantImportFrame)
}

// assertFrame compares a frame with want line by line, and checks that every
// box line is exactly the frame width.
func assertFrame(t *testing.T, got, want string) {
	t.Helper()
	gl, wl := strings.Split(got, "\n"), strings.Split(want, "\n")
	fail := func(format string, args ...any) {
		t.Helper()
		t.Fatalf(format+"\n--- got ---\n%s\n--- want ---\n%s", append(args, got, want)...)
	}
	if len(gl) != len(wl) {
		fail("frame has %d lines, want %d", len(gl), len(wl))
	}
	width := 0
	for _, l := range wl {
		if strings.HasPrefix(l, "┌") {
			width = ansi.StringWidth(l)
			break
		}
	}
	if width == 0 {
		t.Fatal("want frame has no top border")
	}
	for i := range wl {
		if gl[i] != wl[i] {
			fail("line %d differs: %q vs %q", i+1, gl[i], wl[i])
		}
		if strings.HasPrefix(wl[i], "│") || strings.HasPrefix(wl[i], "┌") || strings.HasPrefix(wl[i], "└") {
			if w := ansi.StringWidth(gl[i]); w != width {
				fail("line %d is %d wide, frame is %d", i+1, w, width)
			}
		}
	}
}

// wantImportFrame is the normalized 100x30 frame of the import report.
const wantImportFrame = ` 1:tab 1 ●                                                                                          
┌ ● config manager ────────────────────────────────────────────────────────────────────────────────┐
│Imported into bearcub                                                                             │
│                                                                                                  │
│  claude  0 instruction(s), 2 skill(s), 1 MCP server(s)                                           │
│  codex   0 instruction(s), 0 skill(s), 0 MCP server(s)                                           │
│  vibe    0 instruction(s), 0 skill(s), 0 MCP server(s)                                           │
│  hermes  0 instruction(s), 0 skill(s), 0 MCP server(s)                                           │
│                                                                                                  │
│Warnings:                                                                                         │
│  - claude: user-scope Claude MCP servers not imported (stored alongside account data in          │
│~/.claude.json)                                                                                   │
│  - hermes: 10 symlinks skipped (dangling: 10) — e.g. dangling-00, dangling-01, dangling-02; press│
│v to list all                                                                                     │
│                                                                                                  │
│                                                                                                  │
│                                                                                                  │
│                                                                                                  │
│                                                                                                  │
│                                                                                                  │
│                                                                                                  │
│                                                                                                  │
│                                                                                                  │
│                                                                                                  │
│                                                                                                  │
│                                                                                                  │
│                                                                                                  │
│ imported into bearcub                                                                            │
└ tab column · esc picker ─────────────────────────────────────────────────────────────────────────┘
 config: j/k move · enter expand · tab column · x toggle · p plan · a apply · u backups · r drift · `

// writeUserConfig points XDG_CONFIG_HOME at a temp dir holding config.toml
// with src, and makes New read the real confirm and window title loaders
// (TestMain stubs them). The stubs come back when the test ends.
func writeUserConfig(t *testing.T, src string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "bearcub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bearcub", "config.toml"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	oldConfirm, oldTitle := loadConfirmSetting, loadWindowTitleSetting
	loadConfirmSetting, loadWindowTitleSetting = readConfirmSetting, readWindowTitleSetting
	t.Cleanup(func() { loadConfirmSetting, loadWindowTitleSetting = oldConfirm, oldTitle })
}

// TestNewReportsEveryConfigError: a bad confirm_quit and a bad window_title in
// the same file are both in the start notice. The old code kept only the last
// loader's error.
func TestNewReportsEveryConfigError(t *testing.T) {
	writeUserConfig(t, "confirm_quit = \"no\"\nwindow_title = \"x\"\n")
	m := New(stubDetector{})
	want := "config: confirm_quit must be true or false; config: window_title must be true or false"
	if m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
}

// TestNewShowsSharedParseErrorOnce: every loader reads the same file, so a
// file that does not parse gives the same error from each. It is shown once.
func TestNewShowsSharedParseErrorOnce(t *testing.T) {
	writeUserConfig(t, "confirm_quit = [\n")
	m := New(stubDetector{})
	if strings.Count(m.notice, "config: ") != 1 || strings.Contains(m.notice, "config: config:") {
		t.Fatalf("notice = %q, want one config message", m.notice)
	}
}
