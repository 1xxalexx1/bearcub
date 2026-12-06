package resume

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// CheckedAgainst is the agent version each built-in limit detector's wording
// was checked against. Doctor compares it with the installed version.
//
// Each entry must be updated together with docs/agents/<name>.md when the
// detectors for that agent are re-verified against a new version.
var CheckedAgainst = map[string]string{
	"claude": "2.1.332",
	"vibe":   "3.1.3",
	"hermes": "0.23.5",
	"codex":  "0.172.0",
}

// versionRe matches an x.y.z in a version line. The leading group is a non-digit,
// non-dot byte or the start of the text; the optional v is kept in group 1, so
// "v0.23.3" can be preferred.
var versionRe = regexp.MustCompile(`(?:^|[^0-9.])(v?)(\d+)\.(\d+)\.(\d+)(?:[^0-9.]|$)`)

// exactVersionRe is a whole string that is x.y.z, with an optional v.
var exactVersionRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

// maxVersionMajor is the first major that is not a version: a major of 1000 or
// more is a year ("2026.11.30") or a build stamp, not an agent release.
const maxVersionMajor = 1000

// VersionOf returns the agent's version from its version text, such as "2.1.332"
// from "2.1.332 (Claude Code)", or "" when the text has none. name is the
// agent's name ("claude"), matched without regard to ASCII case. A bare x.y.z
// that starts the text is the version ("2.1.332 (Claude Code) node 22.1.0"). A
// version line may also carry other tools' versions ("node 18.1.0 claude
// 2.1.332"), so the x.y.z that follows name is preferred, then one written with
// a "v" ("Hermes Agent v0.23.3"), then the first one. A major of
// maxVersionMajor or more is not a version.
func VersionOf(name, text string) string {
	var cands []versionCand
	for _, m := range versionRe.FindAllStringSubmatchIndex(text, -1) {
		major, _ := strconv.Atoi(text[m[4]:m[5]])
		if major >= maxVersionMajor {
			continue
		}
		cands = append(cands, versionCand{
			start: m[4],
			end:   m[1],
			v:     text[m[4]:m[5]] + "." + text[m[6]:m[7]] + "." + text[m[8]:m[9]],
			vPre:  m[2] < m[3],
		})
	}
	if len(cands) == 0 {
		return ""
	}
	if c := cands[0]; !c.vPre && strings.TrimLeftFunc(text[:c.start], unicode.IsSpace) == "" {
		return c.v
	}
	if name != "" {
		if i := indexFold(text, name); i >= 0 {
			after := i + len(name)
			for _, c := range cands {
				if c.end > after {
					return c.v
				}
			}
		}
	}
	for _, c := range cands {
		if c.vPre {
			return c.v
		}
	}
	return cands[0].v
}

// indexFold returns the byte offset in s of the first match of sub, ignoring
// ASCII case, or -1. The offset is into s itself. Names are ASCII, so a sub with
// a non-ASCII byte never matches, and no case mapping can change the lengths
// that the offsets are counted in (U+0130 and U+212A are not folded to ASCII).
func indexFold(s, sub string) int {
	for _, c := range []byte(sub) {
		if c >= 0x80 {
			return -1
		}
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		k := 0
		for k < len(sub) && asciiLower(s[i+k]) == asciiLower(sub[k]) {
			k++
		}
		if k == len(sub) {
			return i
		}
	}
	return -1
}

func asciiLower(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// versionCand is one x.y.z in a version text: its value, where its digits
// start and where its match ends, and whether a "v" was written before it.
type versionCand struct {
	v     string
	start int
	end   int
	vPre  bool
}

// CompareVersions compares two x.y.z strings numerically: -1 when a is older
// than b, 0 when equal, 1 when newer. ok is false when either is not x.y.z.
func CompareVersions(a, b string) (cmp int, ok bool) {
	pa, okA := parseVersion(a)
	pb, okB := parseVersion(b)
	if !okA || !okB {
		return 0, false
	}
	for i := range pa {
		switch {
		case pa[i] < pb[i]:
			return -1, true
		case pa[i] > pb[i]:
			return 1, true
		}
	}
	return 0, true
}

func parseVersion(s string) ([3]int, bool) {
	var out [3]int
	m := exactVersionRe.FindStringSubmatch(s)
	if m == nil {
		return out, false
	}
	for i := range out {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
