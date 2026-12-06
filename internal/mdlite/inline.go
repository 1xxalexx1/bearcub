package mdlite

import (
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// flags are the emphasis a span of text carries.
type flags struct {
	bold, italic, code, link bool
}

// span is a run of text with its flags. Unescaped markup never appears in a
// span's text.
type span struct {
	text string
	f    flags
}

// parseInline splits text into spans. Markup that is not closed on the same
// line is kept as literal text, so a partial message never loses characters.
func parseInline(s string, f flags) []span {
	cl := indexClosers(s)
	var out []span
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			out = append(out, span{lit.String(), f})
			lit.Reset()
		}
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && isPunct(s[i+1]):
			lit.WriteByte(s[i+1])
			i += 2

		case c == '`':
			n := runLen(s, i, '`')
			if end := cl.closingBackticks(i+n, n); end >= 0 {
				flush()
				out = append(out, span{s[i+n : end], flags{code: true}})
				i = end + n
				continue
			}
			lit.WriteString(s[i : i+n])
			i += n

		case (c == '*' || c == '_') && i+1 < len(s) && s[i+1] == c:
			if end := cl.closingDouble(i+2, c); end >= 0 {
				flush()
				g := f
				g.bold = true
				out = append(out, parseInline(s[i+2:end], g)...)
				i = end + 2
				continue
			}
			lit.WriteString(s[i : i+2])
			i += 2

		case c == '*' || c == '_':
			if end := cl.closingSingle(s, i, c); end >= 0 {
				flush()
				g := f
				g.italic = true
				out = append(out, parseInline(s[i+1:end], g)...)
				i = end + 1
				continue
			}
			lit.WriteByte(c)
			i++

		case c == '[':
			if text, url, end, ok := cl.link(s, i); ok {
				flush()
				g := f
				g.link = true
				out = append(out, parseInline(text, g)...)
				out = append(out, span{" (" + url + ")", f})
				i = end
				continue
			}
			lit.WriteByte(c)
			i++

		default:
			lit.WriteByte(c)
			i++
		}
	}
	flush()
	return out
}

func isPunct(c byte) bool { return strings.IndexByte("\\`*_[]()#+-.!", c) >= 0 }

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

func runLen(s string, i int, c byte) int {
	n := 0
	for i+n < len(s) && s[i+n] == c {
		n++
	}
	return n
}

// closers holds, for one string, the positions where each closing delimiter
// could be. Building it is one linear pass; each lookup is a binary search. An
// unmatched opener then costs O(log n) instead of a scan to the end of the
// line, which kept long lines with many openers quadratic. Plain arrays rather
// than maps: parseInline runs once per span, so this is on a hot path.
type closers struct {
	single [2][]int // valid closers of a single *, [0], or _, [1]
	double [2][]int // valid closers of a double ** or __, same indexes
	ticks  map[int][]int
	bytes  [4][]int // positions of ] ) space and tab, see byteSlot
}

// byteSlot is the index in closers.bytes of a delimiter byte, or -1.
func byteSlot(c byte) int {
	switch c {
	case ']':
		return 0
	case ')':
		return 1
	case ' ':
		return 2
	case '\t':
		return 3
	}
	return -1
}

// markSlot is the index in closers.single and closers.double of * (0) or _ (1).
func markSlot(c byte) int {
	if c == '_' {
		return 1
	}
	return 0
}

// indexClosers builds the closers of s. The validity rules are those the
// closing searches apply one position at a time.
func indexClosers(s string) *closers {
	cl := &closers{}
	for j := 0; j < len(s); j++ {
		c := s[j]
		switch {
		case c == '`':
			n := runLen(s, j, '`')
			if cl.ticks == nil {
				cl.ticks = map[int][]int{}
			}
			cl.ticks[n] = append(cl.ticks[n], j)
			j += n - 1
		case c == '*' || c == '_':
			k := markSlot(c)
			if j > 0 && s[j-1] != ' ' && s[j-1] != c {
				if j+1 >= len(s) || s[j+1] != c {
					if c != '_' || j+1 >= len(s) || !isAlnum(s[j+1]) {
						cl.single[k] = append(cl.single[k], j)
					}
				}
			}
			if j > 0 && s[j-1] != ' ' && j+1 < len(s) && s[j+1] == c {
				if c == '*' || j+2 >= len(s) || !isAlnum(s[j+2]) {
					cl.double[k] = append(cl.double[k], j)
				}
			}
		default:
			if k := byteSlot(c); k >= 0 {
				cl.bytes[k] = append(cl.bytes[k], j)
			}
		}
	}
	return cl
}

// first returns the first position in list that is at or after from, or -1.
func first(list []int, from int) int {
	i := sort.SearchInts(list, from)
	if i < len(list) {
		return list[i]
	}
	return -1
}

// closingBackticks returns the index of the next run of exactly n backticks
// at or after from, or -1.
func (cl *closers) closingBackticks(from, n int) int {
	return first(cl.ticks[n], from)
}

// closingDouble finds the closing ** or __ for an opener that ends before from.
// The closer must follow a non-space, and for _ must not be inside a word.
func (cl *closers) closingDouble(from int, c byte) int {
	return first(cl.double[markSlot(c)], from+1)
}

// closingSingle finds the closing * or _ for the opener at s[open]. The opener
// must be followed by a non-space and not be part of a double marker; for _
// it must not start inside a word. It returns -1 when there is no closer.
func (cl *closers) closingSingle(s string, open int, c byte) int {
	if open+1 >= len(s) || s[open+1] == ' ' || s[open+1] == c {
		return -1
	}
	if c == '_' && open > 0 && isAlnum(s[open-1]) {
		return -1
	}
	return first(cl.single[markSlot(c)], open+2)
}

// link parses [text](url) at s[i]. It returns the text, the url, the index
// after the closing parenthesis and whether the link is complete.
func (cl *closers) link(s string, i int) (text, url string, end int, ok bool) {
	rb := first(cl.bytes[0], i+1)
	if rb < 0 {
		return "", "", 0, false
	}
	if rb+1 >= len(s) || s[rb+1] != '(' {
		return "", "", 0, false
	}
	rp := first(cl.bytes[1], rb+2)
	if rp < 0 {
		return "", "", 0, false
	}
	url = s[rb+2 : rp]
	if url == "" {
		return "", "", 0, false
	}
	if sp := first(cl.bytes[2], rb+2); sp >= 0 && sp < rp {
		return "", "", 0, false
	}
	if tb := first(cl.bytes[3], rb+2); tb >= 0 && tb < rp {
		return "", "", 0, false
	}
	return s[i+1 : rb], url, rp + 1, true
}

// part is a piece of a word drawn in one style.
type part struct {
	text  string
	style *lipgloss.Style // shared by the parts of one span; nil when plain
	plain bool            // unstyled text: written as is, without a style render
}

// word is a run of non-space text, as styled parts.
type word []part

func (w word) width() int {
	n := 0
	for _, p := range w {
		n += ansi.StringWidth(p.text)
	}
	return n
}

// spanStyle is the style for a span: base with the span's emphasis on top.
func spanStyle(st Styles, base lipgloss.Style, f flags) lipgloss.Style {
	if f.code {
		return st.Code.Inherit(base)
	}
	s := base
	if f.bold {
		s = st.Bold.Inherit(s)
	}
	if f.italic {
		s = st.Italic.Inherit(s)
	}
	if f.link {
		s = st.Link.Inherit(s)
	}
	return s
}

// spansToWords splits spans at spaces. A word may span several spans, such as
// "**bold**text".
func spansToWords(spans []span, st Styles, base lipgloss.Style) []word {
	var words []word
	var cur word
	for _, sp := range spans {
		style := spanStyle(st, base, sp.f)
		shared := &style // one allocation per span, not a copy of the style per word
		for k, seg := range strings.Split(sp.text, " ") {
			if k > 0 && len(cur) > 0 {
				words = append(words, cur)
				cur = nil
			}
			if seg != "" {
				cur = append(cur, part{text: seg, style: shared})
			}
		}
	}
	if len(cur) > 0 {
		words = append(words, cur)
	}
	return words
}

// wrapWords lays words out in lines of at most width cells, separated by one
// space. A word wider than a line is broken at cell boundaries.
func wrapWords(words []word, width int) [][]part {
	var lines [][]part
	var cur []part
	curW := 0
	space := part{text: " ", plain: true}
	for _, w := range words {
		ww := w.width()
		sp := 0
		if curW > 0 {
			sp = 1
		}
		if curW+sp+ww <= width {
			if sp == 1 {
				cur = append(cur, space)
			}
			cur = append(cur, w...)
			curW += sp + ww
			continue
		}
		if curW > 0 {
			lines = append(lines, cur)
			cur, curW = nil, 0
		}
		if ww <= width {
			cur, curW = append(cur, w...), ww
			continue
		}
		pieces := breakWord(w, width)
		for k, p := range pieces {
			if k < len(pieces)-1 {
				lines = append(lines, p)
			} else {
				cur, curW = p, word(p).width()
			}
		}
	}
	if len(cur) > 0 || len(lines) == 0 {
		lines = append(lines, cur)
	}
	return lines
}

// breakWord splits an over-wide word into pieces of at most width cells. The
// cut points come from ansi.Hardwrap on the plain text, so wide and combining
// characters are not split.
func breakWord(w word, width int) [][]part {
	var plain strings.Builder
	for _, p := range w {
		plain.WriteString(p.text)
	}
	text := plain.String()
	var pieces [][]part
	pos := 0
	for _, chunk := range strings.Split(ansi.Hardwrap(text, width, true), "\n") {
		if chunk == "" {
			continue
		}
		pieces = append(pieces, slice(w, pos, pos+len(chunk)))
		pos += len(chunk)
	}
	return pieces
}

// slice returns the parts of w between byte offsets from and to of its text.
func slice(w word, from, to int) []part {
	var out []part
	off := 0
	for _, p := range w {
		end := off + len(p.text)
		lo, hi := max(from, off), min(to, end)
		if lo < hi {
			out = append(out, part{text: p.text[lo-off : hi-off], style: p.style, plain: p.plain})
		}
		off = end
	}
	return out
}
