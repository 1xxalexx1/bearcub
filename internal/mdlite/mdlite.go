// Package mdlite renders a small subset of Markdown into styled, wrapped
// terminal lines. It is pure: no Bubble Tea and no I/O. The input may be a
// partial, streaming message, so anything not closed or not recognised is
// shown as literal text.
//
// Supported: ATX headings (# to ###), paragraphs with soft wrap, **bold**,
// *italic* and _italic_, `inline code`, fenced code blocks (never wrapped),
// bullet lists (-, *, +), numbered lists with a hanging indent, blockquotes,
// horizontal rules and [text](url), shown as "text (url)".
package mdlite

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Styles is the style set for each kind of text. A zero Style draws plain
// text, so a caller may leave any field unset.
type Styles struct {
	H1, H2, H3 lipgloss.Style // headings
	Bold       lipgloss.Style
	Italic     lipgloss.Style
	Code       lipgloss.Style // inline `code`
	Block      lipgloss.Style // text of a fenced code block
	Lang       lipgloss.Style // the language label above a code block
	Link       lipgloss.Style // the text of a link (the url is plain)
	Bullet     lipgloss.Style // list markers
	Quote      lipgloss.Style // text inside a blockquote
	Gutter     lipgloss.Style // the "│ " before code and quote lines
	Rule       lipgloss.Style // horizontal rules
}

// Render returns the lines of src wrapped to at most width cells. Every
// returned line is no wider than width, whatever the input. A width below 1
// is treated as 1.
func Render(src string, width int, st Styles) []string {
	if width < 1 {
		width = 1
	}
	lines := strings.Split(sanitize(src), "\n")
	out := renderBlocks(lines, width, st, lipgloss.Style{})
	for i, l := range out {
		if ansi.StringWidth(l) > width {
			out[i] = ansi.Truncate(l, width, "")
		}
	}
	return out
}

// sanitize removes escape sequences and control characters, expands tabs and
// drops carriage returns, so the agent's text cannot change terminal state.
func sanitize(s string) string {
	s = ansi.Strip(s)
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r == '\n' || (r >= 0x20 && r != 0x7f) {
			return r
		}
		return -1
	}, s)
}

var (
	bulletRe  = regexp.MustCompile(`^( *)([-*+]) +(.*)$`)
	orderedRe = regexp.MustCompile(`^( *)(\d{1,9})([.)]) +(.*)$`)
)

// renderBlocks renders block-level Markdown. base is applied to paragraph and
// list text (the quote style inside a blockquote).
func renderBlocks(lines []string, width int, st Styles, base lipgloss.Style) []string {
	var out []string
	blank := false
	// emit adds a block. A block with no lines (an empty quote, say) is
	// invisible: it adds no separator and keeps the blank state, so the
	// separator before the next block is the same with or without it.
	emit := func(ls ...string) {
		if len(ls) == 0 {
			return
		}
		if blank && len(out) > 0 {
			out = append(out, "")
		}
		blank = false
		out = append(out, ls...)
	}
	for i := 0; i < len(lines); {
		line := lines[i]
		t := strings.TrimSpace(line)
		switch {
		case t == "":
			blank = true
			i++

		case isFence(t):
			lang, body, next := fenced(lines, i)
			var block []string
			if lang != "" {
				block = append(block, st.Lang.Render(lang))
			}
			for _, c := range body {
				block = append(block, st.Gutter.Render("│ ")+st.Block.Render(ansi.Truncate(c, max(1, width-2), "…")))
			}
			emit(block...)
			i = next

		case isRule(t):
			emit(st.Rule.Render(strings.Repeat("─", width)))
			i++

		case headingLevel(t) > 0:
			lvl, text := headingLevel(t), strings.TrimSpace(strings.TrimLeft(t, "#"))
			hs := st.H3
			switch lvl {
			case 1:
				hs = st.H1
			case 2:
				hs = st.H2
			}
			emit(inlineLines(text, width, st, base.Inherit(hs))...)
			i++

		case t[0] == '>':
			var inner []string
			j := i
			for ; j < len(lines); j++ {
				lt := strings.TrimLeft(lines[j], " ")
				if !strings.HasPrefix(lt, ">") {
					break
				}
				inner = append(inner, strings.TrimPrefix(strings.TrimPrefix(lt, ">"), " "))
			}
			quoted := renderBlocks(inner, max(1, width-2), st, base.Inherit(st.Quote))
			var block []string
			for _, q := range quoted {
				block = append(block, st.Gutter.Render("│ ")+q)
			}
			emit(block...)
			i = j

		case isListItem(line):
			i = listItem(lines, i, width, st, base, emit)

		default:
			var parts []string
			j := i
			for ; j < len(lines) && !isBlank(lines[j]) && !isBlockStart(lines[j]); j++ {
				parts = append(parts, strings.TrimSpace(lines[j]))
			}
			emit(inlineLines(strings.Join(parts, " "), width, st, base)...)
			i = j
		}
	}
	return out
}

// listItem renders the item at lines[i] and the lines that continue it, and
// returns the index of the first line after it.
func listItem(lines []string, i, width int, st Styles, base lipgloss.Style, emit func(...string)) int {
	line := lines[i]
	var indent, marker, text string
	if m := bulletRe.FindStringSubmatch(line); m != nil {
		indent, text = m[1], m[3]
		marker = st.Bullet.Render("•") + " "
	} else {
		m := orderedRe.FindStringSubmatch(line)
		indent, text = m[1], m[4]
		marker = st.Bullet.Render(m[2]+m[3]) + " "
	}
	markerW := ansi.StringWidth(ansi.Strip(marker))
	pad := min(len(indent), width/2)
	first := strings.Repeat(" ", pad) + marker
	rest := strings.Repeat(" ", pad+markerW)

	j := i + 1
	for ; j < len(lines) && !isBlank(lines[j]) && !isBlockStart(lines[j]); j++ {
		text += " " + strings.TrimSpace(lines[j])
	}
	body := inlineLines(text, max(1, width-pad-markerW), st, base)
	block := make([]string, len(body))
	for k, l := range body {
		pre := rest
		if k == 0 {
			pre = first
		}
		block[k] = pre + l
	}
	emit(block...)
	return j
}

// inlineLines parses the inline markup of text and wraps it to width.
func inlineLines(text string, width int, st Styles, base lipgloss.Style) []string {
	spans := parseInline(text, flags{})
	words := spansToWords(spans, st, base)
	lines := wrapWords(words, width)
	out := make([]string, len(lines))
	for i, l := range lines {
		var b strings.Builder
		for _, p := range l {
			switch {
			case p.plain:
				b.WriteString(p.text)
			case p.text != "":
				b.WriteString(p.style.Render(p.text))
			}
		}
		out[i] = b.String()
	}
	return out
}

func isBlank(s string) bool { return strings.TrimSpace(s) == "" }

func isFence(t string) bool { return strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") }

// fenced returns the info string, the body lines and the index after the
// closing fence. A fence that never closes runs to the end of the input, so a
// streaming message shows its code as code as it arrives.
func fenced(lines []string, i int) (lang string, body []string, next int) {
	t := strings.TrimSpace(lines[i])
	ch := t[0]
	n := 0
	for n < len(t) && t[n] == ch {
		n++
	}
	lang = strings.TrimSpace(t[n:])
	for j := i + 1; j < len(lines); j++ {
		c := strings.TrimSpace(lines[j])
		if strings.HasPrefix(c, strings.Repeat(string(ch), n)) && strings.Trim(c, string(ch)) == "" {
			return lang, body, j + 1
		}
		body = append(body, lines[j])
	}
	return lang, body, len(lines)
}

// LastCodeBlock returns the body of the last fenced code block in src: the
// lines between the fences, joined with newlines, without the info string (the
// language tag). A fence closes on a line of at least its own length of the
// same character, so a longer fence can hold a shorter one. A block that never
// closes runs to the end of src. ok is false when src has no fenced block.
func LastCodeBlock(src string) (body string, ok bool) {
	lines := strings.Split(src, "\n")
	var last []string
	for i := 0; i < len(lines); {
		if !isFence(strings.TrimSpace(lines[i])) {
			i++
			continue
		}
		_, b, next := fenced(lines, i)
		last, ok = b, true
		i = next
	}
	return strings.Join(last, "\n"), ok
}

// isRule reports a horizontal rule: three or more of the same -, * or _,
// with optional spaces between them.
func isRule(t string) bool {
	s := strings.ReplaceAll(t, " ", "")
	if len(s) < 3 {
		return false
	}
	for _, r := range s {
		if r != rune(s[0]) || (r != '-' && r != '*' && r != '_') {
			return false
		}
	}
	return true
}

// headingLevel returns 1 to 3 for an ATX heading with text, 0 otherwise.
func headingLevel(t string) int {
	n := 0
	for n < len(t) && t[n] == '#' {
		n++
	}
	if n < 1 || n > 3 || len(t) <= n || t[n] != ' ' || strings.TrimSpace(t[n:]) == "" {
		return 0
	}
	return n
}

func isListItem(line string) bool {
	return bulletRe.MatchString(line) || orderedRe.MatchString(line)
}

// isBlockStart reports whether line starts a block, so it ends a paragraph or
// a list item.
func isBlockStart(line string) bool {
	t := strings.TrimSpace(line)
	return isFence(t) || isRule(t) || headingLevel(t) > 0 || strings.HasPrefix(t, ">") || isListItem(line)
}
