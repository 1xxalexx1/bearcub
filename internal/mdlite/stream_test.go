package mdlite

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

// testStyles gives every style a colour, so a wrong style shows in the output.
var testStyles = Styles{
	H1: lipgloss.NewStyle().Bold(true), H2: lipgloss.NewStyle().Underline(true), H3: lipgloss.NewStyle().Italic(true),
	Bold: lipgloss.NewStyle().Bold(true), Italic: lipgloss.NewStyle().Italic(true),
	Code: lipgloss.NewStyle().Reverse(true), Block: lipgloss.NewStyle().Foreground(lipgloss.Color("2")),
	Lang: lipgloss.NewStyle().Faint(true), Link: lipgloss.NewStyle().Underline(true),
	Bullet: lipgloss.NewStyle().Foreground(lipgloss.Color("3")), Quote: lipgloss.NewStyle().Italic(true),
	Gutter: lipgloss.NewStyle().Faint(true), Rule: lipgloss.NewStyle().Faint(true),
}

// fixtureDocs are the Markdown documents the Stream must render like Render.
// They include every construct, streaming prefixes, and the shapes that end a
// block in a different place: lazy list lines, quotes, unclosed fences and
// blank lines inside fences.
func fixtureDocs() map[string]string {
	return map[string]string{
		"sample": "# Plan\n\nHere is **what changed** and why, with `inline code` and an _italic_ aside. " +
			"The explanation keeps going for a while so it wraps across several rows of the pane.\n\n" +
			"- read the config\n- write the **new** key\n  - keep the old one as a fallback\n\n" +
			"1. run the tests\n2. check the frame\n\n" +
			"> the gutter should mark this quote as a quote\n> and a second quoted line\n\n" +
			"---\n\n" +
			"```go\nfunc Render() string {\n\n    return \"a code line that is longer than the pane is wide\"\n}\n```\n\n" +
			"See [the notes](https://example.com/notes) for more.\n",
		"fence-open":  "Intro.\n\n```sh\nmake\n\nstill code\n\n> not a quote inside code\n",
		"fence-tilde": "~~~\nline one\n```\nnot closed by backticks\n~~~\n\nafter\n\n~~~~\nlonger fence\n~~~\n~~~~\n",
		"lists":       "- a\n  lazy continuation\n- b\n\n  indented after blank\n\n1) one\n2) two with `code`\n   more\n\n* star\n+ plus\n",
		"quotes":      "> one\n>\n> two\n\n> > nested\n> back\n\nplain after\n",
		"headings":    "# H1\n## H2\n### H3\n#### literal\n\n#\n# \n\ntext\n# heading right after text\n",
		"spaces":      "para with trailing  \n\n   \n\t\ttabbed code?\n\n \nnbsp line\n",
		"unicode":     "Zltútý kňúž ✓ done \U0001F43B\n\n```\nčau\n```\nété © 2026\n",
		"long":        strings.Repeat("a very long word-ish sentence with **bold** and _emphasis_ and `code` spans ", 40),
	}
}

// randomDoc builds a seeded Markdown document from a small grammar, so the
// tests cover shapes nobody wrote by hand.
func randomDoc(seed int64, blocks int) string {
	r := rand.New(rand.NewSource(seed))
	words := []string{"alpha", "beta", "**bold**", "_it_", "`x`", "[l](http://u)", "čech", "✓", "a*b", "snake_case", "\\*"}
	word := func() string { return words[r.Intn(len(words))] }
	var b strings.Builder
	for i := 0; i < blocks; i++ {
		switch r.Intn(10) {
		case 0:
			fmt.Fprintf(&b, "%s %s\n\n", strings.Repeat("#", 1+r.Intn(4)), word())
		case 1, 2, 3:
			for k := 0; k < 1+r.Intn(4); k++ {
				fmt.Fprintf(&b, "%s %s %s\n", word(), word(), word())
			}
			b.WriteString("\n")
		case 4:
			for k := 0; k < 1+r.Intn(4); k++ {
				marker := []string{"- ", "* ", "+ ", "1. ", "2) ", "  - ", "   "}[r.Intn(7)]
				fmt.Fprintf(&b, "%s%s %s\n", marker, word(), word())
			}
			b.WriteString("\n")
		case 5:
			for k := 0; k < 1+r.Intn(3); k++ {
				fmt.Fprintf(&b, ">%s %s\n", []string{"", " "}[r.Intn(2)], word())
			}
			b.WriteString("\n")
		case 6:
			fence := []string{"```", "~~~", "````"}[r.Intn(3)]
			fmt.Fprintf(&b, "%s go\n", fence)
			for k := 0; k < r.Intn(5); k++ {
				b.WriteString([]string{"code " + word(), "", "   ", "```not closed", "> quoted in code"}[r.Intn(5)] + "\n")
			}
			if r.Intn(4) > 0 {
				fmt.Fprintf(&b, "%s\n", fence)
			}
			b.WriteString("\n")
		case 7:
			b.WriteString("---\n\n")
		case 8:
			b.WriteString("\n\n\n")
		default:
			fmt.Fprintf(&b, "%s\n%s\n\n", word(), word())
		}
	}
	return b.String()
}

// feed writes doc to s in pieces of random length (1 to maxPiece bytes, cut
// at any byte, so a piece may split a UTF-8 sequence) and checks Lines against
// Render after every piece, or after every check-th piece for long documents.
func feed(t *testing.T, name string, doc string, width int, seed int64, maxPiece, check int) {
	t.Helper()
	r := rand.New(rand.NewSource(seed))
	s := NewStream(width, testStyles)
	pos, piece := 0, 0
	for pos < len(doc) {
		n := 1 + r.Intn(maxPiece)
		end := min(pos+n, len(doc))
		s.Write(doc[pos:end])
		pos = end
		piece++
		if piece%check != 0 && pos != len(doc) {
			continue
		}
		want := Render(doc[:pos], width, testStyles)
		got := s.Lines()
		if strings.Join(got, "\n") != strings.Join(want, "\n") || len(got) != len(want) {
			t.Fatalf("%s width %d seed %d after %d bytes (piece %d):\nstream:\n%s\nfull:\n%s",
				name, width, seed, pos, piece, dump(got), dump(want))
		}
	}
}

func dump(lines []string) string {
	var b strings.Builder
	for _, l := range lines {
		fmt.Fprintf(&b, "%q\n", l)
	}
	return b.String()
}

// TestStreamMatchesRenderOnFixtures writes each fixture in random pieces, at
// several widths and with several seeds, and compares Lines with Render after
// every piece.
func TestStreamMatchesRenderOnFixtures(t *testing.T) {
	for name, doc := range fixtureDocs() {
		check := 1
		if len(doc) > 2000 {
			check = 7 // every piece of a long document would make the test quadratic
		}
		for _, w := range []int{10, 24, 80} {
			for seed := int64(1); seed <= 6; seed++ {
				feed(t, name, doc, w, seed, 9, check)
			}
		}
	}
}

// TestStreamMatchesRenderOnRandomDocs is the fixed-seed fuzz run: random
// documents from the grammar, cut into random pieces (some long, some one byte).
func TestStreamMatchesRenderOnRandomDocs(t *testing.T) {
	for seed := int64(1); seed <= 40; seed++ {
		doc := randomDoc(seed, 30)
		for _, w := range []int{12, 40} {
			feed(t, fmt.Sprintf("random-%d", seed), doc, w, seed, 13, 3)
		}
		feed(t, fmt.Sprintf("random-%d-long-pieces", seed), doc, 33, seed+100, 200, 1)
	}
}

// TestStreamLongDocument checks a document of about 200KB in random pieces,
// every 50th write, so the check stays cheap.
func TestStreamLongDocument(t *testing.T) {
	var b strings.Builder
	for seed := int64(1); b.Len() < 200<<10; seed++ {
		b.WriteString(randomDoc(seed, 20))
	}
	feed(t, "long", b.String(), 80, 3, 400, 50)
}

// TestStreamUncleanTextFallsBack writes text with an escape sequence, a C1
// control, invalid UTF-8 and a bare newline after an invalid lead byte. Lines
// must still equal Render, and a Stream that saw such text must not keep
// splitting it.
func TestStreamUncleanTextFallsBack(t *testing.T) {
	docs := []string{
		"before\n\n\x1b[31mred\x1b[0m\n\nafter\n",
		"para\n\nosc \x1b]0;title\n\nstill osc\x07\nafter\n",
		"a\n\nc1 \u009b31m text\n\nb\n",
		"one\n\nbad \xe2\n\ntwo\n",
		"x\n\n```\n\x1b[1m\n```\n\ny\n",
	}
	for i, d := range docs {
		for seed := int64(1); seed <= 4; seed++ {
			feed(t, fmt.Sprintf("unclean-%d", i), d, 20, seed, 5, 1)
		}
	}
}

// TestStreamKeepsRenderedBlocks checks the point of the Stream: a finished
// block is not rendered again, so writing after it adds only the open block.
func TestStreamKeepsRenderedBlocks(t *testing.T) {
	s := NewStream(40, testStyles)
	s.Write("first paragraph.\n\n")
	s.Lines()
	done := s.ndone
	if done == 0 {
		t.Fatal("a finished paragraph should be rendered into the finished lines")
	}
	s.Write("second")
	s.Lines()
	if s.ndone != done || s.stable != len("first paragraph.\n\n") {
		t.Fatalf("writing inside the open block changed the finished blocks: done %d -> %d, stable %d", done, s.ndone, s.stable)
	}
	s.Write(" paragraph\n\n")
	if s.stable != len("first paragraph.\n\nsecond paragraph\n\n") {
		t.Fatalf("a blank line should finish the block, stable %d", s.stable)
	}
}

// TestStreamLinesAreCachedUntilWrite checks that Lines returns the same slice
// until the next Write, and that the Write is shown after it.
func TestStreamLinesAreCachedUntilWrite(t *testing.T) {
	s := NewStream(40, testStyles)
	s.Write("hello **there**\n")
	a := s.Lines()
	b := s.Lines()
	if &a[0] != &b[0] {
		t.Fatal("unchanged text should return the cached lines")
	}
	s.Write(" more")
	c := s.Lines()
	if got, want := strings.Join(c, "\n"), strings.Join(Render("hello **there**\n more", 40, testStyles), "\n"); got != want {
		t.Fatalf("after a write: %q, want %q", got, want)
	}
}

// TestStreamWidthBelowOne treats a width below 1 as 1, as Render does.
func TestStreamWidthBelowOne(t *testing.T) {
	feed(t, "narrow", fixtureDocs()["sample"], 0, 1, 7, 1)
}

// TestStreamEmptyWrite does nothing and renders nothing.
func TestStreamEmptyWrite(t *testing.T) {
	s := NewStream(20, testStyles)
	s.Write("")
	if got := s.Lines(); len(got) != 0 {
		t.Fatalf("empty stream rendered %q", got)
	}
}

// BenchmarkStreamVsRender is the cost of one streamed chunk: appending a
// short piece to a 200KB reply and asking for its lines, against rendering the
// whole reply again.
func BenchmarkStreamVsRender(b *testing.B) {
	var sb strings.Builder
	for seed := int64(1); sb.Len() < 200<<10; seed++ {
		sb.WriteString(randomDoc(seed, 20))
	}
	doc := sb.String()[:200<<10]
	b.Run("stream-per-chunk", func(b *testing.B) {
		s := NewStream(80, testStyles)
		s.Write(doc)
		s.Lines()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			s.Write("a 50 byte chunk of the open paragraph, **bold** too.\n")
			s.Lines()
		}
	})
	b.Run("render-whole", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			Render(doc, 80, testStyles)
		}
	})
}
