//go:build unix

package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// manyServers writes the fixture's project .mcp.json with n servers named
// srv01..srvNN. Import reads them only after P and y.
func manyServers(t *testing.T, f cfgFixture, n int) cfgFixture {
	t.Helper()
	var b strings.Builder
	b.WriteString(`{"mcpServers": {`)
	for i := 1; i <= n; i++ {
		if i > 1 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, `"srv%02d": {"command": "npx", "args": ["-y", "srv%02d-server"]}`, i, i)
	}
	b.WriteString("}}\n")
	if err := os.WriteFile(filepath.Join(f.project, ".mcp.json"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

// serverNames is srv01..srvN, the names manyServers writes.
func serverNames(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("srv%02d", i+1)
	}
	return out
}

// markShown adds the server names the frame shows now to painted.
func markShown(m Model, names []string, painted map[string]bool) {
	plain := plainView(m)
	for _, n := range names {
		if strings.Contains(plain, n) {
			painted[n] = true
		}
	}
}

// unpainted is the names not in painted.
func unpainted(names []string, painted map[string]bool) []string {
	var out []string
	for _, n := range names {
		if !painted[n] {
			out = append(out, n)
		}
	}
	return out
}

// pressYUntilSaved presses y on the import preview and checks the gate: the
// store must not exist after any press but the one that saves, and that press
// must come only after every server name was on screen before it. It returns
// the number of presses that were needed.
func pressYUntilSaved(t *testing.T, m Model, f cfgFixture, names []string, painted map[string]bool) (Model, int) {
	t.Helper()
	markShown(m, names, painted)
	for presses := 1; presses <= 100; presses++ {
		m = keyDo(t, m, keyRune('y'))
		if _, err := os.Stat(f.root); err == nil {
			if missing := unpainted(names, painted); len(missing) > 0 {
				t.Fatalf("saved on press %d with %d server(s) never on screen: %v", presses, len(missing), missing)
			}
			return m, presses
		}
		markShown(m, names, painted)
	}
	t.Fatal("the import was not saved within 100 presses of y")
	return m, 0
}

// TestConfigGateEveryServerPaintedBeforeSave: 30 project servers at three pane
// sizes. y pages through the preview; the save comes only on the y after the
// last unseen page, and every server name was on screen before it.
func TestConfigGateEveryServerPaintedBeforeSave(t *testing.T) {
	names := serverNames(30)
	for _, sz := range []struct{ w, h int }{{120, 40}, {80, 20}, {60, 20}} {
		t.Run(fmt.Sprintf("%dx%d", sz.w, sz.h), func(t *testing.T) {
			f := manyServers(t, newCfgFixture(t), 30)
			m := keyDo(t, cfgModel(t, f, sz.w, sz.h), keyRune('P'))
			for i := 0; i < 100 && cfgOf(t, m).confirm == cfgConfirmProject; i++ {
				m = keyDo(t, m, keyRune('y'))
			}
			if cfgOf(t, m).confirm != cfgConfirmImport {
				t.Fatal("the project files were not read into a preview")
			}
			painted := map[string]bool{}
			_, presses := pressYUntilSaved(t, m, f, names, painted)
			if presses < 2 {
				t.Fatalf("saved on the first y: 30 servers cannot fit one page at %dx%d", sz.w, sz.h)
			}
		})
	}
}

// TestConfigGateResizeNarrowerResetsPainted: part of the preview is painted at
// 120x40, then the pane is narrowed to 60x20. The wrap changed, so every server
// must be on screen again at the new width before the save.
func TestConfigGateResizeNarrowerResetsPainted(t *testing.T) {
	names := serverNames(30)
	f := manyServers(t, newCfgFixture(t), 30)
	m := keyDo(t, cfgModel(t, f, 120, 40), keyRune('P'))
	for i := 0; i < 100 && cfgOf(t, m).confirm == cfgConfirmProject; i++ {
		m = keyDo(t, m, keyRune('y'))
	}
	m = keyDo(t, m, keyRune('y'))
	if _, err := os.Stat(f.root); err == nil {
		t.Fatal("saved before the resize: the test needs a preview longer than two pages at 120x40")
	}
	m = sized(m, 60, 20)
	painted := map[string]bool{}
	_, presses := pressYUntilSaved(t, m, f, names, painted)
	if presses < 2 {
		t.Fatal("saved on the first y after the resize: the marks were not reset for the new wrap")
	}
}

// TestConfigTextHomeEndAreGG: home and end scroll a text view exactly as g and G.
func TestConfigTextHomeEndAreGG(t *testing.T) {
	f := manyServers(t, newCfgFixture(t), 30)
	base := keyDo(t, cfgModel(t, f, 80, 20), keyRune('P'))
	base = keyDo(t, base, keyRune('y'))
	if cfgOf(t, base).confirm == cfgConfirmNone {
		t.Fatal("no question over the preview")
	}
	gG := keyDo(t, base, keyRune('G'))
	end := keyDo(t, base, tea.KeyMsg{Type: tea.KeyEnd})
	if got, want := cfgOf(t, end).scroll, cfgOf(t, gG).scroll; got != want || got == 0 {
		t.Fatalf("end scrolled to %d, G to %d (want the same, and not the top)", got, want)
	}
	if got, want := flat(plainView(end)), flat(lastTextLine(t, end)); !strings.Contains(got, want) {
		t.Fatalf("end did not show the last line (want %q):\n%s", want, plainView(end))
	}
	top := keyDo(t, end, tea.KeyMsg{Type: tea.KeyHome})
	gg := keyDo(t, end, keyRune('g'))
	if cfgOf(t, top).scroll != 0 || cfgOf(t, gg).scroll != 0 {
		t.Fatalf("home scrolled to %d, g to %d (want both 0)", cfgOf(t, top).scroll, cfgOf(t, gg).scroll)
	}
}

// TestConfigCJKPathPaintsEveryRune: a 230-character path of CJK runes and an
// emoji, at three pane sizes. Every row is at most the pane width, every rune
// of the path is on screen at some point while the preview is paged, and no
// line of the frame is wider than the frame.
func TestConfigCJKPathPaintsEveryRune(t *testing.T) {
	th := DefaultTheme()
	path := cjkPath(230)
	for _, sz := range []struct{ w, h int }{{60, 20}, {80, 24}, {120, 40}} {
		iw := sz.w - 2
		rows := textRows(th, []string{path}, iw)
		for i, r := range rows {
			if w := lipgloss.Width(ansi.Strip(r)); w > iw {
				t.Fatalf("%dx%d: row %d is %d cells, the pane is %d: %q", sz.w, sz.h, i, w, iw, ansi.Strip(r))
			}
		}
		if joined := strings.Join(stripAll(rows), ""); joined != path {
			t.Fatalf("%dx%d: the wrapped rows do not give back the path:\n%q\nwant\n%q", sz.w, sz.h, joined, path)
		}
		// The same rows through the frame, paged the way the user pages.
		m := keyDo(t, cfgModel(t, cjkFixture(t, path), sz.w, sz.h), keyRune('P'))
		for i := 0; i < 100 && cfgOf(t, m).confirm == cfgConfirmProject; i++ {
			m = keyDo(t, m, keyRune('y'))
		}
		painted := map[rune]bool{}
		for i := 0; i < 200; i++ {
			for _, line := range strings.Split(plainView(m), "\n") {
				if lipgloss.Width(line) > sz.w {
					t.Fatalf("%dx%d: a frame line is %d cells wide: %q", sz.w, sz.h, lipgloss.Width(line), line)
				}
				for _, r := range line {
					painted[r] = true
				}
			}
			before := cfgOf(t, m).scroll
			m = keyDo(t, m, tea.KeyMsg{Type: tea.KeyPgDown})
			if cfgOf(t, m).scroll == before {
				break
			}
		}
		for _, r := range path {
			if r > 127 && !painted[r] {
				t.Fatalf("%dx%d: the rune %q of the path was never on screen", sz.w, sz.h, r)
			}
		}
	}
}

// cjkPath is a path of at least n runes: CJK runes, an emoji and ASCII, with
// no spaces (a long unbroken token).
func cjkPath(n int) string {
	p := "/home/alex"
	for utf8.RuneCountInString(p) < n {
		p += "/项目-目录🙂"
	}
	return p
}

// cjkFixture is newCfgFixture with the project moved to the CJK path and its
// .mcp.json copied there, so the preview names the path.
func cjkFixture(t *testing.T, path string) cfgFixture {
	t.Helper()
	f := newCfgFixture(t)
	dir := filepath.Join(f.project, path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(f.project, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"), src, 0o644); err != nil {
		t.Fatal(err)
	}
	f.project = dir
	return f
}

// TestWrapWordsCountsCells: wide runes count two cells and are never split;
// a break after a space is taken; joined rows give back the text.
func TestWrapWordsCountsCells(t *testing.T) {
	const s = "ab 🙂🙂🙂 cd"
	rows := wrapWords(s, 4)
	want := []string{"ab", "🙂🙂", "🙂", "cd"}
	if strings.Join(rows, "|") != strings.Join(want, "|") {
		t.Fatalf("rows %q, want %q", rows, want)
	}
	for _, r := range rows {
		if w := ansi.StringWidth(r); w > 4 {
			t.Fatalf("row %q is %d cells, want at most 4", r, w)
		}
	}
}

// TestConfigTinyPaneKeepsQuestionOrRefuses: at small sizes the apply question
// (with a long backup path) keeps its "[y/N]" on screen. When the question and
// one text row do not fit, the pane says so, and y is refused.
func TestConfigTinyPaneKeepsQuestionOrRefuses(t *testing.T) {
	th := DefaultTheme()
	q := "Apply 3 changes to 2 files? backups go to " + strings.Repeat("/long/backup/dir", 12) + " [y/N]"
	text := []string{"+ one", "- two", "# three", "[claude] four", "+ five"}
	for _, iw := range []int{20, 40} {
		for ih := 1; ih <= 8; ih++ {
			c := &configState{mode: cfgModeText, text: text, confirm: cfgConfirmApply, question: q}
			lines := configLines(th, c, iw, ih, true)
			if len(lines) != ih {
				t.Fatalf("%dx%d: got %d lines", iw, ih, len(lines))
			}
			got := strings.Join(stripAll(lines), "\n")
			body := ih
			if ih >= 3 {
				body--
			}
			need := len(wrapLines(th.Head, q, iw)) + 1
			if need > body {
				// Too small: the message is the top line, so it is always on
				// screen. The question's end shows only when there is room.
				if !strings.Contains(stripAll(lines)[0], "pane too small") {
					t.Fatalf("%dx%d: too small for the question and a row, but the top line is not the message:\n%s", iw, ih, got)
				}
				if ih >= 3 && !strings.Contains(got, "pane too small") {
					t.Fatalf("%dx%d: too small, but no notice:\n%s", iw, ih, got)
				}
				continue
			}
			if strings.Contains(got, "pane too small") {
				t.Fatalf("%dx%d: the pane fits the question and a row, yet it says too small:\n%s", iw, ih, got)
			}
			if !strings.Contains(got, "[y/N]") {
				t.Fatalf("%dx%d: the question's end is not on screen:\n%s", iw, ih, got)
			}
		}
	}
}

// TestConfigTinyPaneRefusesY: a pane too small for the question refuses y and
// keeps the question open; nothing is confirmed.
func TestConfigTinyPaneRefusesY(t *testing.T) {
	f := newCfgFixture(t)
	m := cfgModel(t, f, 60, 10)
	c := cfgOf(t, m)
	c.mode = cfgModeText
	c.text = []string{"+ one", "- two"}
	c.confirm = cfgConfirmApply
	c.question = "Apply 3 changes to 2 files? backups go to " + strings.Repeat("/long/backup/dir", 40) + " [y/N]"
	m = keyDo(t, m, keyRune('y'))
	if c := cfgOf(t, m); c.confirm != cfgConfirmApply {
		t.Fatalf("y confirmed a question the pane cannot show (confirm=%v)", c.confirm)
	}
	if got := plainView(m); !strings.Contains(got, "pane too small to review") {
		t.Fatalf("no too-small notice after y:\n%s", got)
	}
}

// TestConfigTinyPaneRefusesYAndSaysSo: at the smallest bodies (40x5 gives two
// rows, 40x4 one, 40x3 none under the border) the message is on screen, y is
// refused, and nothing is confirmed.
func TestConfigTinyPaneRefusesYAndSaysSo(t *testing.T) {
	for _, h := range []int{5, 4, 3} {
		f := newCfgFixture(t)
		m := cfgModel(t, f, 40, h)
		c := cfgOf(t, m)
		c.mode = cfgModeText
		c.text = []string{"+ one", "- two"}
		c.confirm = cfgConfirmApply
		c.question = "Apply 3 changes to 2 files? backups go to " + strings.Repeat("/long/backup/dir", 40) + " [y/N]"
		m = keyDo(t, m, keyRune('y'))
		if c := cfgOf(t, m); c.confirm != cfgConfirmApply {
			t.Fatalf("40x%d: y confirmed a question the pane cannot show", h)
		}
		if got := plainView(m); !strings.Contains(got, "pane too small") {
			t.Fatalf("40x%d: the refusal is not visible:\n%s", h, got)
		}
	}
}

// TestConfigOverlayHidesY: with the help or the palette open, y goes to the
// overlay, not to the config gate: the question stays open, nothing pages, and
// the pages drawn under the overlay are not marked as shown.
func TestConfigOverlayHidesY(t *testing.T) {
	open := map[string]func(t *testing.T, m Model) Model{
		"help": func(t *testing.T, m Model) Model {
			m, _ = press(t, m, ctrlA())
			m, _ = press(t, m, keyRune('?'))
			return m
		},
		"palette": func(t *testing.T, m Model) Model {
			m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlP})
			return m
		},
	}
	for name, openIt := range open {
		f := newCfgFixture(t)
		m := cfgModel(t, f, 60, 12)
		c := cfgOf(t, m)
		c.mode = cfgModeText
		c.text = make([]string, 60)
		for i := range c.text {
			c.text[i] = fmt.Sprintf("+ row %02d", i)
		}
		c.confirm = cfgConfirmApply
		c.question = "Apply? [y/N]"
		m = openIt(t, m)
		if !m.overlayOpen() {
			t.Fatalf("%s: overlay did not open", name)
		}
		for i := 0; i < 3; i++ {
			m = keyDo(t, m, keyRune('y'))
		}
		_ = m.View()
		c = cfgOf(t, m)
		if c.confirm != cfgConfirmApply {
			t.Fatalf("%s: y under the overlay confirmed the question", name)
		}
		if c.scroll != 0 {
			t.Fatalf("%s: y under the overlay paged the text (scroll %d)", name, c.scroll)
		}
		for r, ok := range c.seen {
			if ok {
				t.Fatalf("%s: row %d marked as shown while the overlay covers the pane", name, r)
			}
		}
	}
}
