package sanitize

import (
	"os"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// ShortPath returns the filesystem path p as one line of at most max display
// cells, for notices and help rows where the leaf is the useful part. p is
// cleaned like Chrome (escapes, control and format characters, line breaks),
// then the home directory prefix becomes "~". If the result is still wider
// than max, the middle is dropped: the first element and as many trailing
// elements as fit stay, joined by "/…/" ("~/…/bearcub/config.toml"). A single
// element that does not fit is cut at its end with "…". Cuts never split a rune
// or a wide character, and the result is never wider than max.
//
// The home directory is read from $HOME (os.UserHomeDir); nothing else is
// touched.
func ShortPath(p string, max int) string {
	if max <= 0 {
		return ""
	}
	s := Short(p, utf8.RuneCountInString(p))
	s = tildeHome(s)
	if ansi.StringWidth(s) <= max {
		return s
	}
	return cutMiddle(s, max)
}

// tildeHome replaces a leading home directory in s with "~". s is already
// clean. A home of "/" or "" is never replaced.
func tildeHome(s string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return s
	}
	h := Short(home, utf8.RuneCountInString(home))
	if h == "" || h == "/" {
		return s
	}
	if s == h || strings.HasPrefix(s, h+"/") {
		return "~" + s[len(h):]
	}
	return s
}

// cutMiddle shortens s, wider than max cells and at least max 1, to max cells.
func cutMiddle(s string, max int) string {
	lead := ""
	rest := s
	if strings.HasPrefix(s, "/") {
		lead, rest = "/", s[1:]
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 3 {
		// Nothing between the first element and the leaf: cut at the end.
		return ansi.Truncate(s, max, "…")
	}
	head := lead + parts[0]
	// The longest tail that fits. The tail of len(parts)-1 would drop nothing,
	// so it is not tried.
	for k := len(parts) - 2; k >= 1; k-- {
		cand := head + "/…/" + strings.Join(parts[len(parts)-k:], "/")
		if ansi.StringWidth(cand) <= max {
			return cand
		}
	}
	// Even the leaf alone does not fit: keep the head and cut the leaf.
	leaf := parts[len(parts)-1]
	pre := head + "/…/"
	if budget := max - ansi.StringWidth(pre); budget >= 2 {
		return pre + ansi.Truncate(leaf, budget, "…")
	}
	return ansi.Truncate(s, max, "…")
}
