package sanitize

import (
	"regexp"
	"strings"
)

// The generic rules Redact runs after the token shapes. They catch a secret
// that has no shape of its own: a bare 32-hex key, or a value after a
// secret-ish name. Each rule masks the last capture group of its regex.
//
// assignValue: a secret-ish name (and its closing quote), a separator, an
// opening quote, then a value of 16 or more characters that are not space or
// quote. Groups: 1 name, 2 separator, 3 quote, 4 value.
var assignValue = regexp.MustCompile(`(?i)((?:api[_-]?key|apikey|access[_-]?token|auth[_-]?token|secret|private[_-]?key|[A-Z0-9_]*_(?:API_KEY|TOKEN|SECRET|KEY))["']?)(\s*[=:]\s*|\s+)(["']?)([^\s"']{16,})`)

// passwordValue is assignValue for passwords, with a value of 8 or more.
var passwordValue = regexp.MustCompile(`(?i)((?:password|passwd)["']?)(\s*[=:]\s*|\s+)(["']?)([^\s"']{8,})`)

// queryValue: a key or token passed in a URL query. Groups: 1 the "?key=" or
// "&token=" part, 2 the value.
var queryValue = regexp.MustCompile(`(?i)([?&](?:key|api_key|token|access_token)=)([^\s&#"'<>]{16,})`)

// assignGate is a cheap test that must hold before any of the three rules above
// can match. Every name they match contains one of these words.
func assignGate(lower string) bool {
	for _, w := range []string{"key", "token", "secret", "passw", "private"} {
		if strings.Contains(lower, w) {
			return true
		}
	}
	return false
}

// assignOK is the check for an assignment match. A separator with "=" or ":"
// is always a value. A bare whitespace separator ("--api-key VALUE") needs a
// digit in the value, so prose such as "secret management strategies" is not
// masked. Groups 2 and 4 are the separator and the value in both regexes.
func assignOK(s string, m []int) bool {
	sep, val := s[m[4]:m[5]], s[m[8]:m[9]]
	return strings.ContainsAny(sep, "=:") || hasDigit(val)
}

// maskLast masks the last capture group of each match of re that ok accepts.
// A nil ok accepts every match. It returns s when nothing was masked.
func maskLast(s string, re *regexp.Regexp, ok func(string, []int) bool) string {
	idx := re.FindAllStringSubmatchIndex(s, -1)
	if len(idx) == 0 {
		return s
	}
	var b strings.Builder
	last, masked := 0, false
	for _, m := range idx {
		if ok != nil && !ok(s, m) {
			continue
		}
		g := len(m)/2 - 1
		vs, ve := m[2*g], m[2*g+1]
		b.WriteString(s[last:vs])
		b.WriteString(Redacted)
		last, masked = ve, true
	}
	if !masked {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// maskHex masks every standalone run of exactly 32 hex digits that holds both a
// digit and a letter. A run is a maximal run of ASCII letters and digits, so a
// 40-digit git SHA-1, a 64-digit sha256, a dashed UUID (its groups are 8, 4, 4,
// 4 and 12 long) and a 31- or 33-character run are not matched. A 32-character
// run of only digits or only letters is not matched either.
func maskHex(s string) string {
	var b strings.Builder
	last, masked := 0, false
	for i := 0; i < len(s); {
		if !isAlnumByte(s[i]) {
			i++
			continue
		}
		j := i
		for j < len(s) && isAlnumByte(s[j]) {
			j++
		}
		if isMixedHex32(s[i:j]) {
			b.WriteString(s[last:i])
			b.WriteString(Redacted)
			last, masked = j, true
		}
		i = j
	}
	if !masked {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// isAlnumByte reports whether c is an ASCII letter or digit.
func isAlnumByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// hasMixedHex32Token reports whether s holds a standalone alphanumeric run
// that isMixedHex32 accepts (the strict check SecretShaped applies to maskHex).
func hasMixedHex32Token(s string) bool {
	for i := 0; i < len(s); {
		if !isAlnumByte(s[i]) {
			i++
			continue
		}
		j := i
		for j < len(s) && isAlnumByte(s[j]) {
			j++
		}
		if isMixedHex32(s[i:j]) {
			return true
		}
		i = j
	}
	return false
}

// isMixedHex32 reports whether t is exactly 32 hex digits with at least one
// digit and at least one letter a-f.
func isMixedHex32(t string) bool {
	if len(t) != 32 {
		return false
	}
	letter := false
	for i := 0; i < len(t); i++ {
		c := t[i]
		switch {
		case c >= '0' && c <= '9':
		case c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
			letter = true
		default:
			return false
		}
	}
	return letter && hasDigit(t)
}
