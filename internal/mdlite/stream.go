package mdlite

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// Stream renders a Markdown message that grows by appending text. Lines returns
// exactly what Render gives for all the text written so far, at the width and
// styles the Stream was made with.
//
// It is cheap to grow because a finished block is rendered once. A blank line
// outside a fenced code block ends every block (paragraph, list item, quote,
// fence), so the text before it renders the same on its own. Each write scans
// only the new complete lines, and Lines renders only the text after the last
// such blank line: the open block.
//
// Text that could change how the scan or the rendering splits it (an escape
// sequence, a C1 control, invalid UTF-8) turns the Stream into a plain full
// render per call, so the result still equals Render.
type Stream struct {
	width int
	st    Styles

	raw   []byte // all the text written
	carry []byte // an incomplete UTF-8 sequence at the end of raw, not yet checked
	clean bool   // no escape, C1 control or invalid UTF-8 so far

	scan    int  // offset in raw up to which complete lines are scanned
	fence   bool // the scan is inside a fenced code block
	fenceCh byte
	fenceN  int

	stable int      // raw[:stable] is rendered into out[:ndone]
	ndone  int      // lines of the finished blocks
	out    []string // finished lines, then the open block's lines as of the last Lines

	ok bool // out is the Lines of the current text
}

// NewStream returns an empty Stream that renders at width with st.
func NewStream(width int, st Styles) *Stream {
	if width < 1 {
		width = 1
	}
	return &Stream{width: width, st: st, clean: true}
}

// Write appends text to the message.
func (s *Stream) Write(text string) {
	if text == "" {
		return
	}
	s.raw = append(s.raw, text...)
	s.ok = false
	if !s.clean {
		return
	}
	if !s.checkText([]byte(text)) {
		s.clean = false
		return
	}
	s.scanLines()
}

// Lines returns the rendered lines of the text written so far. The slice is
// shared: it is valid until the next Write, which may reuse its storage, and a
// caller must not change it. Between Writes the same slice is returned.
func (s *Stream) Lines() []string {
	if s.ok {
		return s.out
	}
	if !s.clean {
		s.out = Render(string(s.raw), s.width, s.st)
	} else {
		tail := Render(string(s.raw[s.stable:]), s.width, s.st)
		s.out = s.out[:s.ndone]
		if s.ndone > 0 && len(tail) > 0 {
			s.out = append(s.out, "")
		}
		s.out = append(s.out, tail...)
	}
	s.ok = true
	return s.out
}

// checkText reports whether the text keeps the Stream clean. It carries an
// incomplete UTF-8 sequence from one write to the next.
func (s *Stream) checkText(p []byte) bool {
	buf := p
	if len(s.carry) > 0 {
		buf = append(s.carry, p...)
		s.carry = nil
	}
	for i := 0; i < len(buf); {
		if buf[i] < utf8.RuneSelf {
			if buf[i] == 0x1b {
				return false
			}
			i++
			continue
		}
		if !utf8.FullRune(buf[i:]) {
			s.carry = append([]byte(nil), buf[i:]...)
			return true
		}
		r, n := utf8.DecodeRune(buf[i:])
		if r == utf8.RuneError || (r >= 0x80 && r <= 0x9f) {
			return false
		}
		i += n
	}
	return true
}

// scanLines moves the scan over the complete lines written so far. A blank
// line outside a fence renders the text since the last such line.
func (s *Stream) scanLines() {
	for {
		nl := bytes.IndexByte(s.raw[s.scan:], '\n')
		if nl < 0 {
			return
		}
		end := s.scan + nl
		// The renderer sees sanitized lines, so the scan does too.
		t := strings.TrimSpace(sanitize(string(s.raw[s.scan:end])))
		s.scan = end + 1
		switch {
		case s.fence:
			if closesFence(t, s.fenceCh, s.fenceN) {
				s.fence = false
			}
		case t == "":
			s.flush()
		case isFence(t):
			s.fence = true
			s.fenceCh = t[0]
			s.fenceN = 0
			for s.fenceN < len(t) && t[s.fenceN] == s.fenceCh {
				s.fenceN++
			}
		}
	}
}

// flush renders raw[stable:scan], which ends with a blank line outside a fence.
func (s *Stream) flush() {
	seg := Render(string(s.raw[s.stable:s.scan]), s.width, s.st)
	if len(seg) > 0 {
		if s.ndone > 0 {
			s.out = append(s.out[:s.ndone], "")
		} else {
			s.out = s.out[:0]
		}
		s.out = append(s.out, seg...)
		s.ndone = len(s.out)
	}
	s.stable = s.scan
}

// closesFence reports whether the trimmed line t closes a fence opened with n
// ch characters, as fenced does.
func closesFence(t string, ch byte, n int) bool {
	return strings.HasPrefix(t, strings.Repeat(string(ch), n)) && strings.Trim(t, string(ch)) == ""
}
