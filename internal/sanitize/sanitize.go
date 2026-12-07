// Package sanitize makes text from an agent safe to show in bearcub's chrome
// (titles, pane labels, names, menu rows, permission boxes, notify-send) and
// masks token-shaped secrets before text is written to a file.
//
// Agent-supplied short strings go through Short at ingestion, so nothing with
// an escape sequence, a line break or a bidi override reaches the screen. Escape
// sequences are removed whole, with their bodies, before the per-rune filter.
// Redact is for text that may echo a secret: stderr, error text, and the
// transcript export. It is aggressive: it masks every token-shaped match,
// placeholders included, because over-masking is harmless there.
// SecretShaped is the precise detector for content that must not be refused by
// accident (skill import). It applies the same shapes with stricter bodies.
//
// Pure: no I/O.
package sanitize

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxShort is the rune cap for chrome strings (see Short).
const MaxShort = 80

// ellipsis marks a cut string.
const ellipsis = "…"

// Short returns s as one line of at most max runes. Escape sequences (see
// stripEscapes) are removed with their bodies, so "\x1b[31mred" is "red".
// Control characters (C0, C1, DEL, ESC and BEL included) and format
// characters (Unicode Cf, such as bidi overrides and zero-width joiners) are
// dropped. Line breaks, tabs and other separators, including U+2028 and
// U+2029, become spaces, runs of spaces collapse to one, and the result is
// trimmed. A cut string ends with "…" and is still at most max runes long.
func Short(s string, max int) string {
	if max <= 0 {
		return ""
	}
	var out []rune
	space := false
	for _, r := range stripEscapes(s) {
		switch {
		case unicode.IsSpace(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r):
			space = true
			continue
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			continue
		}
		if space && len(out) > 0 {
			out = append(out, ' ')
		}
		space = false
		out = append(out, r)
	}
	if len(out) <= max {
		return string(out)
	}
	if max == 1 {
		return ellipsis
	}
	cut := out[:max-1]
	for len(cut) > 0 && cut[len(cut)-1] == ' ' {
		cut = cut[:len(cut)-1]
	}
	return string(cut) + ellipsis
}

// Chrome is Short with the default cap of MaxShort runes.
func Chrome(s string) string { return Short(s, MaxShort) }

// Redacted is what a token-shaped string is replaced with.
const Redacted = "••••"

// shape is one token shape. re has two groups: group 1 is text kept as it is
// (the boundary before a token, or "name=" before a value) and group 2 is the
// token that gets masked. strict is the precise check SecretShaped applies on
// top of the match; Redact masks every match and ignores it.
type shape struct {
	re     *regexp.Regexp
	strict func(tok string) bool
	// lits are lowercase literals; the shape can only match a text that
	// contains one of them (ASCII case-insensitively). Redact and SecretShaped
	// skip a shape whose literals are all absent, which is most shapes on most
	// text.
	lits []string
	// gate, when set, is a stricter test on lower than the literals alone.
	gate func(lower string) bool
}

// boundary is the group before a token: the start of the text, or any
// character that is not a letter or digit. "-", "_", quotes, "=" and spaces may
// precede a token, so "key-sk-...", "OPENAI_KEY_sk-..." and "x-AKIA..." are
// found, while "task-execution" holds no "sk-" token (its body is too short)
// and "xghp_..." is not a ghp_ token.
const boundary = `(^|[^A-Za-z0-9])`

// hasDigit reports whether s contains an ASCII digit.
func hasDigit(s string) bool {
	return strings.ContainsAny(s, "0123456789")
}

// tokenBody is the part of tok after its last '-' or '_' separator, so that
// "ghp_xxxx" and "sk-proj-xxxx" are judged on their "xxxx".
func tokenBody(tok string) string {
	if i := strings.LastIndexAny(tok, "-_"); i >= 0 {
		return tok[i+1:]
	}
	return tok
}

// placeholderBody matches a whole value that is a documentation placeholder:
// a run of x, a run of asterisks, "your...", an angle-bracket or brace
// template, or a shell variable reference.
var placeholderBody = regexp.MustCompile(`(?i)^(x{4,}|\*+|your.*|<.*>|\{.*\}|\$\{?[A-Za-z_][A-Za-z0-9_]*\}?)$`)

// elided are marks that a value is a shortened or templated example rather
// than a whole secret: "eyJhbG...NiJ9", "sk-...", "***".
var elided = []string{"...", "\u2026", "***"}

// trailingPunct is what a token value may end with in prose or in quotes
// ("Bearer abc...", "\"Bearer abc\";"). It is stripped before the Bearer check.
const trailingPunct = ".,;:)*\"'"

// uniSpace is the set of characters unicode.IsSpace accepts, as an RE2 class
// body. RE2's \s and \S cover ASCII only, so the Bearer and aws shapes use this
// class instead, and a separator that strings.Fields splits on is also one the
// regex sees.
const uniSpace = `\t\n\v\f\r \x{85}\x{A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}`

// hasElision reports whether v contains an elision mark.
func hasElision(v string) bool {
	for _, m := range elided {
		if strings.Contains(v, m) {
			return true
		}
	}
	return false
}

// keyLead reports whether prefix (the text before a placeholder-looking last
// segment) holds at least 20 ASCII letters and digits in mixed classes. Such a
// high-entropy lead makes the whole value a real key, whatever its suffix says.
func keyLead(prefix string) bool {
	n := 0
	var upper, lower, digit bool
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
		switch {
		case c >= 'A' && c <= 'Z':
			upper = true
		case c >= 'a' && c <= 'z':
			lower = true
		case c >= '0' && c <= '9':
			digit = true
		default:
			continue
		}
		n++
	}
	classes := 0
	for _, b := range []bool{upper, lower, digit} {
		if b {
			classes++
		}
	}
	return n >= 20 && classes >= 2
}

// isPlaceholder reports whether v (a token, or the value of a Bearer or aws
// assignment) is a placeholder for SecretShaped. An elision mark anywhere in v
// makes it one. Otherwise the whole value, or its body after the last separator,
// must match a placeholder form, and the text before that body must not hold a
// high-entropy lead: "sk-proj-AbCd...-yourkeyhere" is a key, "ghp_xxxx" is not.
// A word such as "example" or "placeholder" counts only when v has no digit, so
// a real-looking key that happens to contain the word stays flagged.
func isPlaceholder(v string) bool {
	if hasElision(v) {
		return true
	}
	trimmed := strings.Trim(v, "\"'`,;()[]")
	body := tokenBody(trimmed)
	if placeholderBody.MatchString(trimmed) || placeholderBody.MatchString(body) {
		return !keyLead(trimmed[:len(trimmed)-len(body)])
	}
	if hasDigit(v) {
		return false
	}
	lower := strings.ToLower(v)
	return strings.Contains(lower, "example") || strings.Contains(lower, "placeholder")
}

// notPlaceholder is the strict check for token shapes that need no digit rule.
func notPlaceholder(tok string) bool { return !isPlaceholder(tok) }

// skKey is the strict check for sk- keys: a body of at least 20 characters
// with a digit, and not a placeholder.
func skKey(tok string) bool {
	body := tok[len("sk-"):]
	return len(body) >= 20 && hasDigit(body) && notPlaceholder(tok)
}

// bearerRe matches a whole Bearer token (group 1 is the value). The separator
// and the value use the same Unicode space set, so the value is the run after
// the last separator the match took.
var bearerRe = regexp.MustCompile(`(?i)^bearer[` + uniSpace + `]+([^` + uniSpace + `]+)`)

// bearerValue is the strict check for a Bearer credential: a value of at least
// 16 characters with a digit, and not a placeholder. Trailing punctuation
// ("...", "***", quotes, ";") is not part of the value, so "Bearer <token>..."
// is judged on <token>. "Bearer token auth" prose is left alone.
func bearerValue(tok string) bool {
	m := bearerRe.FindStringSubmatch(tok)
	if m == nil {
		return false
	}
	v := strings.TrimRight(m[1], trailingPunct)
	return len(v) >= 16 && hasDigit(v) && notPlaceholder(v)
}

// shapes are the token shapes Redact masks and SecretShaped checks: OpenAI,
// Anthropic and OpenRouter style sk- keys (sk-proj-, sk-ant-, sk-or-v1-),
// GitHub tokens (ghp_, gho_, ghu_, ghs_, ghr_, github_pat_), Slack xox tokens,
// Google API keys (AIza), Stripe live and test secrets, JSON Web Tokens, AWS
// access key ids (AKIA...) and AWS secret access key assignments, and Bearer
// credentials (any case). Redact is aggressive on purpose: display and export
// masking may over-mask, but must not miss.
var shapes = []shape{
	{regexp.MustCompile(boundary + `(sk-[A-Za-z0-9_-]{16,})`), skKey, []string{"sk-"}, nil},
	{regexp.MustCompile(boundary + `(gh[pousr]_[A-Za-z0-9]{20,})`), notPlaceholder, []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_"}, nil},
	{regexp.MustCompile(boundary + `(github_pat_[A-Za-z0-9_]{20,})`), notPlaceholder, []string{"github_pat_"}, nil},
	{regexp.MustCompile(boundary + `(xox[abposr]-[0-9A-Za-z-]{10,})`), notPlaceholder, []string{"xox"}, nil},
	{regexp.MustCompile(boundary + `(AIza[0-9A-Za-z_-]{35,})`), notPlaceholder, []string{"aiza"}, nil},
	{regexp.MustCompile(boundary + `([sr]k_(?:live|test)_[0-9A-Za-z]{16,})`), notPlaceholder, []string{"sk_live_", "sk_test_", "rk_live_", "rk_test_"}, nil},
	{regexp.MustCompile(boundary + `(eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,})`), notPlaceholder, []string{"eyj"}, nil},
	{regexp.MustCompile(boundary + `(AKIA[0-9A-Z]{16})`), notPlaceholder, []string{"akia"}, nil},
	{regexp.MustCompile(`(?i)(aws_secret_access_key["']?[` + uniSpace + `]*[=:][` + uniSpace + `]*)([^` + uniSpace + `]+)`), notPlaceholder, []string{"aws_secret_access_key"}, nil},
	{regexp.MustCompile(`(?i)` + boundary + `(bearer[` + uniSpace + `]+[^` + uniSpace + `]+)`), bearerValue, []string{"bearer"}, bearerSpaced},
}

// Redact replaces every token-shaped string in s with Redacted. It is for
// display and export (stderr, error text, the transcript export, preset
// values), so it masks every match, placeholders included. After the shapes it
// applies the generic rules in assign.go: a value after a secret-ish name, a
// key in a URL query, and a standalone 32-hex run.
func Redact(s string) string {
	lower := strings.ToLower(s)
	for _, sh := range shapes {
		if !mayMatch(lower, sh) {
			continue
		}
		if t := maskMatches(s, sh, func(string) bool { return true }); t != s {
			s = t
			lower = strings.ToLower(s)
		}
	}
	if assignGate(lower) {
		s = maskLast(s, assignValue, assignOK)
		s = maskLast(s, passwordValue, assignOK)
		s = maskLast(s, queryValue, nil)
	}
	return maskHex(s)
}

// mayMatch reports whether lower (the lowercased text) holds a literal of sh.
// A false answer is exact: the shape cannot match, so skipping it changes
// nothing. A true answer only means the regex has to run.
func mayMatch(lower string, sh shape) bool {
	for _, l := range sh.lits {
		if strings.Contains(lower, l) {
			return sh.gate == nil || sh.gate(lower)
		}
	}
	return false
}

// bearerSpaced reports whether lower holds "bearer" followed by a character
// that the Bearer shape accepts as a separator. Only then does its regex run.
func bearerSpaced(lower string) bool {
	for i := 0; ; {
		j := strings.Index(lower[i:], "bearer")
		if j < 0 {
			return false
		}
		k := i + j + len("bearer")
		if k < len(lower) {
			if r, _ := utf8.DecodeRuneInString(lower[k:]); unicode.IsSpace(r) {
				return true
			}
		}
		i = k
	}
}

// SecretShaped reports whether s holds a token shape that passes the strict
// checks: sk- bodies of 20 or more characters with a digit, Bearer values of
// 16 or more with a digit, a standalone 32-hex run with a digit and a letter
// a-f, and no placeholder. It is the precise detector for
// skill import, where an ordinary file must not be refused by accident.
func SecretShaped(s string) bool {
	lower := strings.ToLower(s)
	for _, sh := range shapes {
		if mayMatch(lower, sh) && maskMatches(s, sh, sh.strict) != s {
			return true
		}
	}
	return hasMixedHex32Token(s)
}

// maskMatches masks the token (group 2) of each match of sh whose token passes
// ok, and returns s when nothing was masked.
func maskMatches(s string, sh shape, ok func(string) bool) string {
	idx := sh.re.FindAllStringSubmatchIndex(s, -1)
	if len(idx) == 0 {
		return s
	}
	var b strings.Builder
	last, masked := 0, false
	for _, m := range idx {
		ts, te := m[4], m[5]
		if !ok(s[ts:te]) {
			continue
		}
		b.WriteString(s[last:ts])
		b.WriteString(Redacted)
		last, masked = te, true
	}
	if !masked {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// isEscapeIntro reports whether r starts an escape sequence: ESC, or the C1
// introducers for DCS, SOS, CSI, OSC, PM and APC. A C1 introducer only counts
// when it decodes as one; a raw byte 0x9b in invalid UTF-8 is RuneError.
func isEscapeIntro(r rune) bool {
	switch r {
	case 0x1b, 0x90, 0x98, 0x9b, 0x9d, 0x9e, 0x9f:
		return true
	}
	return false
}

// mayHaveEscape is a fast pre-check for stripEscapes: it reports false only when
// s holds no ESC and no C1 introducer, so the common case costs one scan.
func mayHaveEscape(s string) bool {
	if strings.IndexByte(s, 0x1b) >= 0 {
		return true
	}
	if strings.IndexByte(s, 0xc2) < 0 {
		return false // every C1 character is encoded as C2 xx
	}
	for _, r := range []rune{0x90, 0x98, 0x9b, 0x9d, 0x9e, 0x9f} {
		if strings.ContainsRune(s, r) {
			return true
		}
	}
	return false
}

// stripEscapes removes whole escape sequences from s in one linear pass, so
// that a sequence leaves no printable body behind ("\x1b]52;c;ZXZpbA==\a 1.2.3"
// is " 1.2.3"). Recognised forms, after ESC or a C1 introducer:
//   - CSI (ESC [ or U+009B): parameter and intermediate bytes 0x20-0x3f, then
//     a final byte 0x40-0x7e.
//   - OSC (ESC ] or U+009D): body up to BEL, ESC \ or U+009C.
//   - DCS, SOS, PM, APC (ESC P, ESC X, ESC ^, ESC _, or U+0090, U+0098,
//     U+009E, U+009F): body up to ESC \ or U+009C.
//   - Any other ESC followed by intermediate bytes 0x20-0x2f and a final byte
//     0x30-0x7e (ESC c, ESC 7, ESC ( B).
//
// A string body ends at its terminator, or at CAN (0x18) or SUB (0x1a), which
// abort it and are removed with it. An ESC in a string body that is not ESC \
// ends the string before the ESC, and that ESC starts the next sequence, as in
// the VT parser. The text after an abort is kept. A string cut off by the end
// of s, a CSI cut off there, or a two-byte escape cut off there, is dropped to
// the end. An ESC or CSI followed by a byte that cannot continue it ends the
// sequence before that byte, which is kept. A lone ESC is dropped. Every byte
// is read once, so the pass is linear.
//
// Invalid UTF-8 bytes stay as they are, and each one is decoded alone, so none
// of them can start a C1 introducer. This is deliberate: a raw 8-bit 0x9b or
// 0x9d in invalid UTF-8 is not a C1 control to a UTF-8 terminal either. When a
// sequence is removed, the invalid bytes directly before it are removed too:
// otherwise the bytes on either side
// could join into a valid character, and a second pass would find a new
// sequence. The output has no ESC and no C1 introducer, and f(f(s)) == f(s).
// Pure; the output is a subsequence of s.
func stripEscapes(s string) string {
	if !mayHaveEscape(s) {
		return s
	}
	var out []byte
	removed := false
	start := 0    // s[start:] is not yet in out
	validEnd := 0 // end of the last valid character, or of the last removal
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if isEscapeIntro(r) {
			end := seqEnd(s, i, r, n)
			if !removed {
				out, removed = make([]byte, 0, len(s)), true
			}
			out = append(out, s[start:validEnd]...)
			start, validEnd, i = end, end, end
			continue
		}
		if r != utf8.RuneError || n != 1 {
			validEnd = i + n
		}
		i += n
	}
	if !removed {
		return s
	}
	return string(append(out, s[start:]...))
}

// seqEnd returns the end of the escape sequence that starts at s[i]. r is the
// character there (ESC or a C1 introducer) and n its size in bytes. The
// sequence is s[i:end], and end > i always.
func seqEnd(s string, i int, r rune, n int) int {
	j := i + n
	switch r {
	case 0x9b:
		return csiEnd(s, j)
	case 0x9d:
		return strEnd(s, j, true)
	case 0x90, 0x98, 0x9e, 0x9f:
		return strEnd(s, j, false)
	}
	if j >= len(s) {
		return len(s) // lone ESC at the end
	}
	switch s[j] {
	case '[':
		return csiEnd(s, j+1)
	case ']':
		return strEnd(s, j+1, true)
	case 'P', 'X', '^', '_':
		return strEnd(s, j+1, false)
	}
	return escFinalEnd(s, j)
}

// csiEnd returns the end of a CSI whose parameters start at s[j]: bytes
// 0x20-0x3f are skipped and a byte 0x40-0x7e ends it. Any other byte ends the
// sequence before it, and the end of s ends it too.
func csiEnd(s string, j int) int {
	for ; j < len(s); j++ {
		switch c := s[j]; {
		case c >= 0x20 && c <= 0x3f:
		case c >= 0x40 && c <= 0x7e:
			return j + 1
		default:
			return j
		}
	}
	return j
}

// strEnd returns the end of a string-type sequence whose body starts at s[j].
// It ends after BEL (only when bel is set), after ESC \, or after U+009C
// (C2 9C). CAN and SUB end it after themselves, so the text after them is kept.
// An ESC that is not ESC \ ends it before the ESC, which starts the next
// sequence. Reaching the end of s ends it there.
func strEnd(s string, j int, bel bool) int {
	for ; j < len(s); j++ {
		switch c := s[j]; {
		case bel && c == 0x07:
			return j + 1
		case c == 0x18 || c == 0x1a:
			return j + 1
		case c == 0x1b:
			if j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
			return j
		case c == 0xc2 && j+1 < len(s) && s[j+1] == 0x9c:
			return j + 2
		}
	}
	return j
}

// escFinalEnd returns the end of an ESC that is followed by s[j] (the byte
// after the ESC): intermediate bytes 0x20-0x2f, then one final byte 0x30-0x7e.
// A byte that is neither ends the sequence before it, so a bare ESC ends at j.
func escFinalEnd(s string, j int) int {
	for ; j < len(s); j++ {
		switch c := s[j]; {
		case c >= 0x20 && c <= 0x2f:
		case c >= 0x30 && c <= 0x7e:
			return j + 1
		default:
			return j
		}
	}
	return j
}

// Text returns s as multi-line plain text for the clipboard. Escape sequences
// are removed with their bodies first (see stripEscapes). Line feeds and tabs
// are kept; CRLF and CR become LF. Every other control character (C0, C1, DEL,
// ESC, BEL) and format character (Unicode Cf) is dropped. Pure.
func Text(s string) string {
	s = stripEscapes(s)
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		i += n
		switch {
		case r == '\r':
			if i < len(s) && s[i] == '\n' {
				continue // CRLF: the LF that follows is kept
			}
			b.WriteByte('\n')
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			continue
		case r == utf8.RuneError && n == 1:
			continue // invalid UTF-8 byte
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
