package textdiff

import (
	"regexp"
	"strings"
)

// Redact masks diff lines that come from the agent's own config files. Those
// files can hold env values or headers that the importer deliberately dropped,
// so the configwrite diff is masked here before it leaves the package. The masking is by
// line content: a line is masked when it is an assignment inside an env or
// headers table (TOML section or JSON object), an inline env/headers table, or
// an assignment whose key looks like a secret. Over-masking is accepted.

const masked = "<redacted>"

var (
	secretKeyRe  = regexp.MustCompile(`(?i)(token|secret|passw|api[_-]?key|auth|bearer|credential)`)
	envHeaderRe  = regexp.MustCompile(`^"?(env|headers|http_headers)"?\s*[=:]\s*[{]`)
	envTableHdr  = regexp.MustCompile(`(?i)(^|\.)(env|headers|http_headers)\]$`)
	sepRe        = regexp.MustCompile(`[=:]`)
	diffPrefixOK = func(s string) bool {
		return strings.HasPrefix(s, "+") || strings.HasPrefix(s, "-") || strings.HasPrefix(s, " ")
	}
)

// sensitiveLines returns the trimmed text of every line in src that must be
// masked.
func sensitiveLines(src []byte) map[string]bool {
	out := map[string]bool{}
	inTable := false // inside a [..env] or [..headers] TOML table
	jsonDepth := 0   // >0 while inside a JSON env/headers object
	for _, raw := range strings.Split(string(src), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			inTable = envTableHdr.MatchString(line)
			continue
		}
		sens := false
		if jsonDepth == 0 && envHeaderRe.MatchString(line) {
			sens = true
			jsonDepth = strings.Count(line, "{") - strings.Count(line, "}")
			if jsonDepth < 0 {
				jsonDepth = 0
			}
		} else if jsonDepth > 0 {
			sens = sepRe.MatchString(line)
			jsonDepth += strings.Count(line, "{") - strings.Count(line, "}")
			if jsonDepth < 0 {
				jsonDepth = 0
			}
		}
		if inTable && sepRe.MatchString(line) {
			sens = true
		}
		if !sens && sepRe.MatchString(line) {
			if i := sepRe.FindStringIndex(line); i != nil && secretKeyRe.MatchString(line[:i[0]]) {
				sens = true
			}
		}
		if sens {
			out[line] = true
		}
	}
	return out
}

// Redact masks the sensitive lines of a rendered diff. old and new are the two
// file versions the diff was made from. Diff headers and hunk markers are left
// alone.
func Redact(diff string, old, new []byte) string {
	if diff == "" {
		return diff
	}
	sens := sensitiveLines(old)
	for k := range sensitiveLines(new) {
		sens[k] = true
	}
	if len(sens) == 0 {
		return diff
	}
	lines := strings.SplitAfter(diff, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "---") || strings.HasPrefix(l, "+++") || strings.HasPrefix(l, "@@") || !diffPrefixOK(l) {
			continue
		}
		body := strings.TrimRight(l[1:], "\r\n")
		trimmed := strings.TrimSpace(body)
		if !sens[trimmed] {
			continue
		}
		lines[i] = maskLine(l[:1], trimmed) + eol(l)
	}
	return strings.Join(lines, "")
}

// maskLine keeps the key and separator of an assignment and replaces the
// value. A line with no separator is masked whole.
func maskLine(prefix, trimmed string) string {
	loc := sepRe.FindStringIndex(trimmed)
	if loc == nil {
		return prefix + masked
	}
	return prefix + strings.TrimRight(trimmed[:loc[1]], " ") + " " + masked
}

func eol(l string) string {
	if strings.HasSuffix(l, "\n") {
		return "\n"
	}
	return ""
}
