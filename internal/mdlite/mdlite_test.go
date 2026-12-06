package mdlite

import (
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// sampleDoc is a long message with every construct, wide and combining
// characters included. The width tests and the streaming tests use it.
const sampleDoc = "# Heading one\n\n" +
	"## Heading two\n\n### Heading three\n\n" +
	"A paragraph with **bold words**, *italic words*, _underscored italics_, `inline code spans` and a [link to the docs](https://example.com/docs/a/very/long/path) that keeps going so it wraps across several lines of the terminal.\n\n" +
	"Wide text: 漢字テキストはとても長い文章でして、端末の幅で折り返す必要があります。 emoji 🙂🙂🙂 and combining ééé letters.\n\n" +
	"- first bullet with a fairly long line of words that has to wrap onto the next row\n" +
	"* second bullet\n" +
	"+ third bullet\n\n" +
	"1. numbered item with more words than fit on one terminal row at narrow widths\n" +
	"2) second numbered item\n\n" +
	"> a quoted paragraph with **emphasis** that wraps inside the gutter as well\n> second quoted line\n\n" +
	"---\n\n" +
	"```go\nfunc main() {\n    fmt.Println(\"a code line that is much longer than any of the widths we test with here\")\n}\n```\n\n" +
	"Closing text with a superlongwordwithoutanyspacesthatmustbebrokenacrosslines in it.\n"

// plainStyles are zero styles: the output is the plain text.
var plainStyles = Styles{}

// emphasis draws bold, underline and reverse only, so the SGR codes are easy to find.
var emphasis = Styles{
	H1:     lipgloss.NewStyle().Bold(true).Underline(true),
	H2:     lipgloss.NewStyle().Bold(true),
	H3:     lipgloss.NewStyle().Underline(true),
	Bold:   lipgloss.NewStyle().Bold(true),
	Italic: lipgloss.NewStyle().Underline(true),
	Code:   lipgloss.NewStyle().Reverse(true),
	Link:   lipgloss.NewStyle().Underline(true),
	Block:  lipgloss.NewStyle(),
	Gutter: lipgloss.NewStyle(),
	Rule:   lipgloss.NewStyle(),
}

// colorSGR matches a 256-colour or truecolour foreground or background.
var colorSGR = regexp.MustCompile(`\x1b\[[0-9;]*(38|48);[25];`)

// withTrueColor forces 24-bit output so emphasis SGR codes would show.
func withTrueColor(t *testing.T) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(0)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
}

func plain(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = ansi.Strip(l)
	}
	return out
}

func TestConstructs(t *testing.T) {
	cases := []struct {
		name, src string
		width     int
		want      []string
	}{
		{"h1", "# Title", 40, []string{"Title"}},
		{"h2", "## Two words", 40, []string{"Two words"}},
		{"h3", "### Three", 40, []string{"Three"}},
		{"four hashes stay literal", "#### four", 40, []string{"#### four"}},
		{"hash without space is text", "#hashtag", 40, []string{"#hashtag"}},
		{"soft wrap joins lines", "one\ntwo", 40, []string{"one two"}},
		{"blank line splits paragraphs", "one\n\ntwo", 40, []string{"one", "", "two"}},
		{"bold", "a **bold** word", 40, []string{"a bold word"}},
		{"italic star", "an *it* word", 40, []string{"an it word"}},
		{"italic underscore", "an _it_ word", 40, []string{"an it word"}},
		{"snake case is not italic", "snake_case_name here", 40, []string{"snake_case_name here"}},
		{"lone star is literal", "2 * 3 * 4", 40, []string{"2 * 3 * 4"}},
		{"unclosed bold is literal", "**unclosed bold", 40, []string{"**unclosed bold"}},
		{"unclosed italic is literal", "*open", 40, []string{"*open"}},
		{"inline code", "run `x := 1` now", 40, []string{"run x := 1 now"}},
		{"double backtick code", "``a`b``", 40, []string{"a`b"}},
		{"unclosed backtick is literal", "`open code", 40, []string{"`open code"}},
		{"link", "see [go](https://go.dev)", 40, []string{"see go (https://go.dev)"}},
		{"unclosed link is literal", "[go](https://go.dev", 40, []string{"[go](https://go.dev"}},
		{"escaped star", `\*not\* italic`, 40, []string{"*not* italic"}},
		{"bullets of each marker", "- a\n* b\n+ c", 40, []string{"• a", "• b", "• c"}},
		{"numbered keeps its number", "1. one\n2) two", 40, []string{"1. one", "2) two"}},
		{"quote with gutter", "> q\n> r", 40, []string{"│ q r"}},
		{"rule fills the width", "---", 12, []string{"────────────"}},
		{"fenced code with language", "```go\nx := 1\n```", 40, []string{"go", "│ x := 1"}},
		{"fenced code keeps indentation", "```\n    indented\n```", 40, []string{"│     indented"}},
		{"unclosed fence runs to the end", "```\ncode a\ncode b", 40, []string{"│ code a", "│ code b"}},
		{"empty input", "", 40, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := plain(Render(c.src, c.width, plainStyles))
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Fatalf("Render(%q, %d) =\n%q\nwant\n%q", c.src, c.width, got, c.want)
			}
		})
	}
}

func TestBulletHangingIndentWraps(t *testing.T) {
	got := plain(Render("- aaa bbb ccc ddd", 12, plainStyles))
	want := []string{"• aaa bbb", "  ccc ddd"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestNestedBulletIsIndented(t *testing.T) {
	got := plain(Render("- top\n  - nested", 40, plainStyles))
	if len(got) != 2 || got[1] != "  • nested" {
		t.Fatalf("nested bullet = %q", got)
	}
}

func TestCodeLinesAreNeverWrappedButTruncated(t *testing.T) {
	src := "```\n    " + strings.Repeat("x", 80) + "\n```"
	got := Render(src, 20, plainStyles)
	if len(got) != 1 {
		t.Fatalf("code block wrapped into %d lines: %q", len(got), plain(got))
	}
	line := ansi.Strip(got[0])
	if !strings.HasPrefix(line, "│     xxx") || !strings.HasSuffix(line, "…") {
		t.Fatalf("code line = %q, want indentation kept and an ellipsis", line)
	}
	if w := ansi.StringWidth(line); w > 20 {
		t.Fatalf("code line is %d cells, want at most 20", w)
	}
}

func TestStreamingPrefixesNeverPanicAndStayInWidth(t *testing.T) {
	for i := range sampleDoc {
		if i > 0 && sampleDoc[i]&0xC0 == 0x80 {
			continue // not a rune boundary
		}
		for _, w := range []int{12, 40} {
			for _, l := range Render(sampleDoc[:i], w, emphasis) {
				if ansi.StringWidth(l) > w {
					t.Fatalf("prefix %d at width %d: line %q is too wide", i, w, ansi.Strip(l))
				}
			}
		}
	}
}

func TestUnclosedFenceInStreamIsCode(t *testing.T) {
	got := plain(Render("text\n\n```python\nprint(1)\nprint(2)", 40, plainStyles))
	want := []string{"text", "", "python", "│ print(1)", "│ print(2)"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got %q want %q", got, want)
	}
}

// TestWidthNeverExceeded renders the sample document at every width from 10
// to 120, with plain and emphasis styles, and checks no line is wider than the
// width.
func TestWidthNeverExceeded(t *testing.T) {
	for _, st := range []Styles{plainStyles, emphasis} {
		for w := 10; w <= 120; w++ {
			lines := Render(sampleDoc, w, st)
			if len(lines) == 0 {
				t.Fatalf("width %d: no lines", w)
			}
			for _, l := range lines {
				if got := ansi.StringWidth(l); got > w {
					t.Fatalf("width %d: line is %d cells: %q", w, got, ansi.Strip(l))
				}
			}
		}
	}
}

func TestWidthBelowOneIsSafe(t *testing.T) {
	for _, l := range Render(sampleDoc, 0, plainStyles) {
		if ansi.StringWidth(l) > 1 {
			t.Fatalf("width 0 gave %q", ansi.Strip(l))
		}
	}
}

func TestEmphasisIsStyledWithTrueColor(t *testing.T) {
	withTrueColor(t)
	got := strings.Join(Render("**bold** and `code`", 40, emphasis), "\n")
	if !strings.Contains(got, "\x1b[1m") || !strings.Contains(got, "\x1b[7m") {
		t.Fatalf("bold or reverse SGR missing: %q", got)
	}
}

// TestMonoStylesHaveNoColourCodes uses only bold, underline and reverse, as the
// mono theme does, on the whole sample document.
func TestMonoStylesHaveNoColourCodes(t *testing.T) {
	withTrueColor(t)
	out := strings.Join(Render(sampleDoc, 60, emphasis), "\n")
	if colorSGR.MatchString(out) {
		t.Fatalf("colour SGR in mono output: %q", out)
	}
}

func TestControlCharactersAreStripped(t *testing.T) {
	got := plain(Render("ok\x1b]0;pwned\x07 done\x1b[31m red\x1b[0m", 40, plainStyles))
	if strings.Contains(strings.Join(got, ""), "pwned") || strings.Contains(strings.Join(got, ""), "\x1b") {
		t.Fatalf("escape sequences survived: %q", got)
	}
}

func TestLastCodeBlock(t *testing.T) {
	cases := []struct {
		name, src, want string
		ok              bool
	}{
		{"no fence", "plain text\n- item", "", false},
		{"one block, language tag dropped", "x\n```go\nfmt.Println()\n```\ny", "fmt.Println()", true},
		{"last of two wins", "```\nfirst\n```\ntext\n```sh\nsecond\n```", "second", true},
		{"tilde fence", "~~~\na\n~~~", "a", true},
		{"longer fence holds a shorter one", "````md\n```go\ninner\n```\n````", "```go\ninner\n```", true},
		{"other fence char does not close", "```\na\n~~~\nb\n```", "a\n~~~\nb", true},
		{"unterminated runs to the end", "intro\n```\nlong\ncode", "long\ncode", true},
		{"empty block", "```\n```", "", true},
		{"closer needs the opener's length", "````\na\n```\nb\n````", "a\n```\nb", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := LastCodeBlock(c.src)
			if got != c.want || ok != c.ok {
				t.Fatalf("LastCodeBlock = %q, %v; want %q, %v", got, ok, c.want, c.ok)
			}
		})
	}
}
