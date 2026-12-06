package sanitize

import (
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

// TestStripEscapesTable: each escape form is removed whole, with its body, and
// the text around it is kept.
func TestStripEscapesTable(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"osc bel", "\x1b]52;c;ZXZpbA==\a 1.2.3", " 1.2.3"},
		{"osc st", "\x1b]0;title\x1b\\after", "after"},
		{"osc c1 st", "\x1b]0;t\u009cafter", "after"},
		{"osc c1 introducer", "\u009d0;t\u009cafter", "after"},
		// ESC that is not ESC \ ends the string: the CSI is removed, the BEL is a
		// stray control that Text and Short drop.
		{"osc with esc inside", "\x1b]0;\x1b[31m\a", "\a"},
		{"osc esc ends string", "x\x1b]0;t\x1b[31m red", "x red"},
		{"dcs esc ends string", "x\x1bPabc\x1b7y", "xy"},
		{"osc esc at end", "x\x1b]0;t\x1b", "x"},
		{"osc esc st still terminates", "\x1b]0;t\x1b\\ok", "ok"},
		{"osc can aborts", "a\x1b]0;t\x18 red", "a red"},
		{"osc sub aborts", "a\x1b]0;t\x1a red", "a red"},
		{"dcs sub aborts", "a\x1bPq\x1aok", "aok"},
		{"apc can aborts", "\x1b_apc\x18ok", "ok"},
		{"sos sub aborts", "\x1bXsos\x1aok", "ok"},
		{"pm c1 can aborts", "\u009epm\x18x", "x"},
		{"dcs c1 sub aborts", "\u0090q\x1aok", "ok"},
		{"raw 0x9d byte is not an introducer", "a\x9d0;tb", "a\x9d0;tb"},
		{"osc unterminated", "a\x1b]0;title", "a"},
		{"csi sgr", "\x1b[31mred\x1b[0m", "red"},
		{"csi private and intermediate", "\x1b[?25l x\x1b[ q", " x"},
		{"csi c1 introducer", "\u009b31mred", "red"},
		{"csi aborted by newline", "a\x1b[3\nb", "a\nb"},
		{"csi aborted by esc", "\x1b[3\x1b[0mz", "z"},
		{"csi aborted by non-ascii", "\x1b[3é", "é"},
		{"csi unterminated", "a\x1b[31", "a"},
		{"dcs st", "\x1bPq#0;2;0\x1b\\ok", "ok"},
		{"dcs bel is body", "\x1bPq\aok\x1b\\x", "x"},
		{"dcs c1", "\u0090q\u009cok", "ok"},
		{"dcs unterminated", "x\x1bPabc", "x"},
		{"sos", "\x1bXsos\x1b\\a", "a"},
		{"sos c1", "\u0098sos\u009cd", "d"},
		{"pm", "\x1b^pm\x1b\\b", "b"},
		{"pm c1", "\u009epm\u009ce", "e"},
		{"apc", "\x1b_apc\x1b\\c", "c"},
		{"apc c1", "\u009fapc\u009cf", "f"},
		{"two byte c", "\x1bc", ""},
		{"two byte 7 and 8", "\x1b7x\x1b8", "x"},
		{"charset designator", "\x1b(Bbox", "box"},
		{"charset with digit final", "\x1b(0box", "box"},
		{"lone esc at end", "ok\x1b", "ok"},
		{"esc before newline", "a\x1b\nb", "a\nb"},
		{"esc esc csi", "\x1b\x1b[31mx", "x"},
		{"adjacent sequences", "\x1b[1m\x1b[2mX\x1b]0;t\aY", "XY"},
		{"cjk around sequence", "中\x1b7文\x1b[1m字", "中文字"},
		{"plain text untouched", "plain text, 1.2.3\n\ttabbed", "plain text, 1.2.3\n\ttabbed"},
		{"raw 0x9b byte is not an introducer", "a\x9b31mb", "a\x9b31mb"},
		{"invalid byte before removal is dropped", "\xc2\x1b[0m\x9b31m", "\x9b31m"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := stripEscapes(c.in); got != c.want {
				t.Fatalf("stripEscapes(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestEscapesThroughPublicFunctions: the rules reach Short, Chrome and Text, and
// Text keeps line breaks and tabs.
func TestEscapesThroughPublicFunctions(t *testing.T) {
	if got := Chrome("\x1b[31mred\x1b[0m"); got != "red" {
		t.Errorf("Chrome = %q, want red", got)
	}
	if got := Short("\x1b]52;c;ZXZpbA==\a 1.2.3", 80); got != "1.2.3" {
		t.Errorf("Short = %q, want 1.2.3", got)
	}
	if got := Text("a\x1b[31m\n\tb\x1b]0;t\a"); got != "a\n\tb" {
		t.Errorf("Text = %q, want %q", got, "a\n\tb")
	}
	if got := Text("漢字\x1b[1m テスト\x1b[0m 終わり"); got != "漢字 テスト 終わり" {
		t.Errorf("Text cjk = %q", got)
	}
	if got := Text("a\x1b]0;t\x18 b\x1b]0;u\x1b[1m c"); got != "a b c" {
		t.Errorf("Text with CAN and an ESC-ended string = %q, want \"a b c\"", got)
	}
	if got := Text("a\x9b31mb"); got != "a31mb" {
		t.Errorf("Text with raw 0x9b = %q, want a31mb (byte is not a CSI start)", got)
	}
	if got := Text("\xc2\x1b[0m\x9b31m"); got != "31m" {
		t.Errorf("Text with invalid bytes around a removal = %q, want 31m", got)
	}
}

// checkEscapeOutput checks what every stripped string must satisfy.
func checkEscapeOutput(t *testing.T, in string) {
	t.Helper()
	out := stripEscapes(in)
	if len(out) > len(in) {
		t.Fatalf("stripEscapes grew %q: %q", in, out)
	}
	if strings.ContainsRune(out, 0x1b) {
		t.Fatalf("stripEscapes(%q) = %q keeps ESC", in, out)
	}
	for _, r := range out {
		switch r {
		case 0x90, 0x98, 0x9b, 0x9d, 0x9e, 0x9f:
			t.Fatalf("stripEscapes(%q) = %q keeps introducer U+%04X", in, out, r)
		}
	}
	if again := stripEscapes(out); again != out {
		t.Fatalf("stripEscapes not idempotent on %q: %q then %q", in, out, again)
	}

	txt := Text(in)
	if len(txt) > len(in) {
		t.Fatalf("Text grew %q: %q", in, txt)
	}
	if !utf8.ValidString(txt) {
		t.Fatalf("Text(%q) is not valid UTF-8: %q", in, txt)
	}
	for _, r := range txt {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			t.Fatalf("Text(%q) = %q keeps control U+%04X", in, txt, r)
		}
		if unicode.Is(unicode.Cf, r) {
			t.Fatalf("Text(%q) = %q keeps format U+%04X", in, txt, r)
		}
	}
	if Text(txt) != txt {
		t.Fatalf("Text not idempotent on %q: %q then %q", in, txt, Text(txt))
	}

	sh := Short(in, MaxShort)
	if n := utf8.RuneCountInString(sh); n > MaxShort {
		t.Fatalf("Short(%q) has %d runes", in, n)
	}
	for _, r := range sh {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			t.Fatalf("Short(%q) = %q keeps U+%04X", in, sh, r)
		}
	}
	if Short(sh, MaxShort) != sh {
		t.Fatalf("Short not idempotent on %q: %q then %q", in, sh, Short(sh, MaxShort))
	}
}

// FuzzStripEscapes: no ESC or introducer survives stripEscapes, no control or
// format character survives Short and Text (Text keeps LF and tab), output is no
// longer than the input (Short may add its ellipsis), and each pass is
// idempotent.
func FuzzStripEscapes(f *testing.F) {
	seeds := []string{
		"\x1b]52;c;ZXZpbA==\a 1.2.3", "\x1b[31mred\x1b[0m", "\x1bPq\x1b\\", "\u009b31m",
		"\xc2\x1b[0m\x9b31m", "\x1b(B", "漢\x1b7字", "\x1b[", "\x1b", "a\x9bb", "\x1b]0;t\u009c",
		"\r\n\t\x1b[2K", "\xe2\x80\x1b[m\x80\x9b", "\u0090\u0098\u009e\u009f\u009d",
		"\x1b]0;t\x18 red", "x\x1b]0;t\x1b[31m red", "\x1bPq\x1a ok", "\x1b]0;\x1b", "\x1b_\x1b\x1b\\",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		checkEscapeOutput(t, s)
	})
}

// TestStripEscapesLinear: a megabyte of each opener, unterminated, stays well
// under 100 ms.
func TestStripEscapesLinear(t *testing.T) {
	for _, unit := range []string{"\x1b[", "\x1b]", "\x1bP", "\u009b", "\xc2\x9b", "\x1b(", "\x1b\x1b[0;"} {
		in := strings.Repeat(unit, (1<<20)/len(unit)+1)
		start := time.Now()
		out := Text(in)
		if d := time.Since(start); d > 100*time.Millisecond {
			t.Errorf("Text of 1 MB of %q took %v, want < 100ms", unit, d)
		}
		if out != "" && unit != "\x1b\x1b[0;" {
			t.Errorf("Text of 1 MB of %q = %d bytes, want none", unit, len(out))
		}
	}
}
