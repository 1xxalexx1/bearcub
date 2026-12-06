package sanitize

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

func TestShortPathTable(t *testing.T) {
	t.Setenv("HOME", "/home/alex")
	long := strings.Repeat("a", 50) + ".toml"
	cases := []struct {
		name string
		p    string
		max  int
		want string
	}{
		{"home only", "/home/alex", 80, "~"},
		{"home prefix", "/home/alex/coding/bear/config.toml", 80, "~/coding/bear/config.toml"},
		{"similar prefix is not home", "/home/alexander/x", 80, "/home/alexander/x"},
		{"middle cut keeps two tail elements", "/home/alex/coding/bear/config.toml", 22, "~/…/bear/config.toml"},
		{"middle cut keeps as many as fit", "/home/alex/coding/bear/internal/ui/config.toml", 30, "~/…/internal/ui/config.toml"},
		{"exact fit is not cut", "/home/alex/a/b", 5, "~/a/b"},
		{"one short of exact fit", "/home/alex/a/b", 4, "~/a…"},
		{"long leaf is cut at its end", "/home/alex/coding/bear/" + long, 30, "~/…/" + strings.Repeat("a", 25) + "…"},
		{"single long element", strings.Repeat("x", 50), 30, strings.Repeat("x", 29) + "…"},
		{"two elements, long leaf", "/home/alex/" + strings.Repeat("y", 50), 12, "~/" + strings.Repeat("y", 9) + "…"},
		{"wide leaf keeps whole cells", "/home/alex/工作/日本語.toml", 10, "~/…/日本…"},
		{"tiny max one", "/home/alex/coding/bear/config.toml", 1, "…"},
		{"tiny max zero", "/home/alex/coding/bear/config.toml", 0, ""},
		{"tiny max two", "/home/alex/coding/bear/config.toml", 2, "~…"},
		{"escapes and newline removed", "/home/alex/\x1b[31mred\x1b[0m/x\n.toml", 80, "~/red/x .toml"},
		{"empty", "", 10, ""},
		{"relative path fits", "bear/config.toml", 80, "bear/config.toml"},
		{"absolute without home", "/etc/bear/config.toml", 80, "/etc/bear/config.toml"},
		{"absolute middle cut", "/etc/bear/deep/config.toml", 16, "/etc/…/config.t…"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ShortPath(c.p, c.max); got != c.want {
				t.Fatalf("ShortPath(%q, %d) = %q, want %q", c.p, c.max, got, c.want)
			}
		})
	}
}

// TestShortPathBounds: for every cap, the result is at most max cells, valid
// UTF-8, and free of control characters; a path that fits is returned as is.
func TestShortPathBounds(t *testing.T) {
	t.Setenv("HOME", "/home/alex")
	paths := []string{
		"/home/alex/coding/bear/internal/ui/config.toml",
		"/home/alex/工作/日本語のファイル/設定.toml",
		"/home/alex/" + strings.Repeat("é", 40) + "/x",
		"/home/alex/a/\x1b]0;t\x07b/c",
		"/" + strings.Repeat("z", 70),
		"/home/alex/😀😀😀😀😀😀😀😀😀😀/config.toml",
	}
	for _, p := range paths {
		full := ShortPath(p, 1<<20)
		for max := 0; max <= 60; max++ {
			got := ShortPath(p, max)
			if w := ansi.StringWidth(got); w > max {
				t.Fatalf("ShortPath(%q, %d) = %q is %d cells", p, max, got, w)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("ShortPath(%q, %d) = %q is not valid UTF-8", p, max, got)
			}
			if strings.ContainsAny(got, "\x1b\x07\n") {
				t.Fatalf("ShortPath(%q, %d) = %q keeps a control", p, max, got)
			}
			if ansi.StringWidth(full) <= max && got != full {
				t.Fatalf("ShortPath(%q, %d) = %q, want the full %q", p, max, got, full)
			}
		}
	}
}
