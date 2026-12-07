//go:build unix

package pty

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// hermesStatusFrame is a synthetic reduction of what hermes draws at the
// bottom of a 100x23 screen: a body, then at row 23 an OSC title whose text
// contains U+2713 (E2 9C 93, so the byte 0x9C is inside the title), then the
// status line. Nothing here is personal; the real capture has paths and ids.
const hermesStatusFrame = "\x1b[?1049h\x1b[H\x1b[2J" +
	"\x1b[1;1H Hermes body line" +
	"\x1b[21;1H\x1b]1;✓\x07\x1b]2;✓ TITLE-MARKER · ~/coding/bearcub\x07" +
	"\x1b[22;1H\x1b[38;5;109m ❯ Try \"how does the config loader work?\"\x1b[39m" +
	"\x1b[23;1H\x1b[38;5;78m ─ ready │ sonnet 5.5 │ 0s │ voice off\x1b[39m" +
	"\x1b[23;75H\x1b[38;5;60m─ ~/coding/bearcub (main)"

func TestEmulatorOSCTitleWithUTF8ContinuationByte(t *testing.T) {
	e := NewEmulator(100, 23)
	defer e.Close()
	go func() {
		buf := make([]byte, 1024)
		for {
			if _, err := e.Replies().Read(buf); err != nil {
				return
			}
		}
	}()
	if _, err := e.Write([]byte(hermesStatusFrame)); err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(ansi.Strip(e.Render()), "\n")
	if len(lines) != 23 {
		t.Fatalf("render has %d lines, want 23", len(lines))
	}
	for i, l := range lines {
		if w := lipgloss.Width(l); w > 100 {
			t.Errorf("line %d is %d cells wide, want <= 100: %q", i, w, l)
		}
	}
	if strings.Contains(ansi.Strip(e.Render()), "TITLE-MARKER") {
		t.Errorf("OSC title leaked onto the screen:\n%s", ansi.Strip(e.Render()))
	}
	last := lines[22]
	if !strings.HasPrefix(last, " ─ ready │ sonnet 5.5 │ 0s │ voice off") {
		t.Errorf("status row = %q", last)
	}
	if !strings.HasSuffix(strings.TrimRight(last, " "), "─ ~/coding/bearcub (main)") {
		t.Errorf("status row lost its right side: %q", last)
	}
	if !strings.Contains(lines[21], ` ❯ Try "how does the config loader work?"`) {
		t.Errorf("prompt row = %q", lines[21])
	}
}

func TestEmulatorApplicationCursorKeysMode(t *testing.T) {
	e := NewEmulator(80, 24)
	defer e.Close()
	go func() {
		buf := make([]byte, 1024)
		for {
			if _, err := e.Replies().Read(buf); err != nil {
				return
			}
		}
	}()
	if e.ApplicationCursorKeys() {
		t.Fatal("DECCKM should be off by default")
	}
	// Split the set sequence across two writes: the parser must keep state.
	_, _ = e.Write([]byte("\x1b[?1"))
	_, _ = e.Write([]byte("h"))
	if !e.ApplicationCursorKeys() {
		t.Fatal("CSI ?1h should enable application cursor keys")
	}
	_, _ = e.Write([]byte("\x1b[?1l"))
	if e.ApplicationCursorKeys() {
		t.Fatal("CSI ?1l should disable application cursor keys")
	}
}

func TestPromptBytes(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		bracketed bool
		want      string
	}{
		{"bracketed", "hello", true, "\x1b[200~hello\x1b[201~\r"},
		{"plain single line", "hello", false, "hello\r"},
		{"bracketed keeps newlines", "a\nb", true, "\x1b[200~a\nb\x1b[201~\r"},
		{"escape cannot end the paste", "a\x1b[201~b", true, "\x1b[200~a[201~b\x1b[201~\r"},
		{"CR is stripped", "a\rb", false, "ab\r"},
		{"C0 and DEL stripped, tab kept", "a\x01\tb\x7f", false, "a\tb\r"},
	}
	for _, c := range cases {
		if got := string(PromptBytes(c.text, c.bracketed)); got != c.want {
			t.Errorf("%s: PromptBytes = %q, want %q", c.name, got, c.want)
		}
	}
}

// hostileLinks is what a hostile child can print: an OSC 8 hyperlink with a
// BEL and an ST terminator, an unclosed one, and the other string sequences
// (DCS, APC, PM, SOS) around visible text.
const hostileLinks = "\x1b]8;;https://evil.example/x\aclick me\x1b]8;;\a after\r\n" +
	"\x1b]8;;javascript:alert(1)\x1b\\st me\x1b]8;;\x1b\\ end\r\n" +
	"\x1b]8;;https://unclosed.example\aopen link\r\n" +
	"\x1bPq#0;2;0;0;0\x1b\\dcs\x1b_apc\x1b\\\x1b^pm\x1b\\\x1bXsos\x1b\\ok\r\n" +
	"\x1b[1;31mred\x1b[0m\r\n"

// stringSeqMarkers are the introducers of OSC, DCS, SOS, PM and APC. None may
// appear in rendered output: the frame is the terminal's, not the child's.
var stringSeqMarkers = []string{"\x1b]", "\x1bP", "\x1bX", "\x1b^", "\x1b_", "\x9d", "\x90", "\x98", "\x9e", "\x9f"}

func TestRenderDropsHyperlinksAndStringSequences(t *testing.T) {
	e := NewEmulator(60, 6)
	defer e.Close()
	if _, err := e.Write([]byte(hostileLinks)); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{"Render": e.Render(), "Text": e.Text()} {
		for _, m := range stringSeqMarkers {
			if strings.Contains(out, m) {
				t.Errorf("%s contains %q: %q", name, m, out)
			}
		}
		if strings.Contains(out, "evil.example") || strings.Contains(out, "javascript:") {
			t.Errorf("%s leaks a hyperlink target: %q", name, out)
		}
		for _, want := range []string{"click me", "st me", "open link", "dcs", "ok", "red"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s lost visible text %q: %q", name, want, out)
			}
		}
	}
	if !strings.Contains(e.Render(), "\x1b[") {
		t.Errorf("SGR was stripped too: %q", e.Render())
	}
}

func TestRenderKeepsOnlySGR(t *testing.T) {
	e := NewEmulator(20, 2)
	defer e.Close()
	// CSI K (erase) and CSI 2 C (cursor forward) are not styling; the render must not carry them.
	if _, err := e.Write([]byte("\x1b[1;32mgreen\x1b[0m\x1b[2Cx\x1b[K")); err != nil {
		t.Fatal(err)
	}
	for _, seq := range csiSeqs(e.Render()) {
		if !strings.HasSuffix(seq, "m") {
			t.Errorf("render carries non-SGR CSI %q", seq)
		}
	}
}

// csiSeqs returns every CSI sequence in s.
func csiSeqs(s string) []string {
	var out []string
	for i := 0; i+1 < len(s); i++ {
		if s[i] != 0x1b || s[i+1] != '[' {
			continue
		}
		j := i + 2
		for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
			j++
		}
		if j < len(s) {
			out = append(out, s[i:j+1])
			i = j
		}
	}
	return out
}

func TestScrollbackRowStyledDropsHyperlinks(t *testing.T) {
	e := NewEmulator(20, 2)
	defer e.Close()
	e.SetScrollbackLimit(10)
	if _, err := e.Write([]byte("\x1b]8;;https://evil.example\aclick me\x1b]8;;\a\r\nnext\r\nlast\r\n")); err != nil {
		t.Fatal(err)
	}
	if e.ScrollbackLen() == 0 {
		t.Fatal("no history")
	}
	styled, plain := e.ScrollbackRow(0)
	if strings.Contains(styled, "]8;") || strings.Contains(styled, "evil.example") || !strings.Contains(styled, "click me") {
		t.Errorf("styled history row = %q", styled)
	}
	if plain != "click me" {
		t.Errorf("plain history row = %q", plain)
	}
}

// RowWrapped marks a row that autowrap carried on from, and not a row that ended
// with a line break, even when the row is full width.
func TestRowWrappedMarksAutowrapOnly(t *testing.T) {
	e := NewEmulator(28, 6)
	defer e.Close()
	e.Write([]byte("You've hit your limit · resets 3pm\r\n"))
	e.Write([]byte("0123456789012345678901234567\r\n"))
	e.Write([]byte("next"))
	if !e.RowWrapped(0) {
		t.Error("row 0 is a soft wrap, RowWrapped = false")
	}
	if e.RowWrapped(1) {
		t.Error("row 1 ends with a line break but RowWrapped = true")
	}
	if e.RowWrapped(-1) || e.RowWrapped(99) {
		t.Error("out-of-range rows must be false")
	}
}
