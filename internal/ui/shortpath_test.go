//go:build unix

package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// deepHome is a home directory and a long config path under it: the leaf is
// the part a notice must keep.
func deepHome(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", "/home/alex")
	t.Setenv("USERPROFILE", "/home/alex")
	return "/home/alex/" + strings.Repeat("nested-dir/", 5)
}

// TestPadCellsEllipsis: a cut ends with "…" and the result is exactly n cells.
func TestPadCellsEllipsis(t *testing.T) {
	cases := []struct {
		in, want string
		n        int
	}{
		{"abcdefghij", "abcd…", 5},
		{"ab", "ab   ", 5},
		{"abcde", "abcde", 5},
		{"日本語", "日… ", 4},
		{"abc", "", 0},
	}
	for _, c := range cases {
		got := padCells(c.in, c.n)
		if got != c.want {
			t.Errorf("padCells(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
		if w := lipgloss.Width(got); c.n > 0 && w != c.n {
			t.Errorf("padCells(%q, %d) is %d cells", c.in, c.n, w)
		}
	}
}

// TestHelpFileRowOneLine: the config file row is one line that keeps the
// leaf, and the row after it is not a continuation of the path.
func TestHelpFileRowOneLine(t *testing.T) {
	dir := deepHome(t)
	m := detectModel(catAgents)
	m.help = helpState{open: true, loaded: true, cfg: helpConfig{path: dir + "config.toml", state: "found"}}
	lines := helpContent(m)
	for i, l := range lines {
		plain := ansi.Strip(l)
		if !strings.HasPrefix(strings.TrimSpace(plain), "file") {
			continue
		}
		if !strings.Contains(plain, "~/…/") || !strings.HasSuffix(strings.TrimSpace(plain), "/config.toml") {
			t.Fatalf("file row = %q, want a shortened path ending in /config.toml", plain)
		}
		if i+1 < len(lines) && !strings.HasPrefix(strings.TrimSpace(ansi.Strip(lines[i+1])), "state") {
			t.Fatalf("file row wrapped: next line %q", ansi.Strip(lines[i+1]))
		}
		if w := ansi.StringWidth(l); w > m.width {
			t.Fatalf("file row is %d cells on a %d-cell screen", w, m.width)
		}
		return
	}
	t.Fatal("no file row in the help")
}

// TestImportNoticeAndReportKeepLeaf: the import status row and the report's
// first line show the store root shortened, with its leaf kept.
func TestImportNoticeAndReportKeepLeaf(t *testing.T) {
	root := deepHome(t) + "canon"
	note := importNotice(root)
	if !strings.HasPrefix(note, "imported into ~/…/") || !strings.HasSuffix(note, "/canon") {
		t.Fatalf("importNotice = %q", note)
	}
	if w := ansi.StringWidth(note); w > len("imported into ")+noticePathMax {
		t.Fatalf("importNotice is %d cells", w)
	}
	report := importReport(root, canon.Store{}, false)
	if !strings.HasPrefix(report[0], "Imported into ~/…/") || !strings.HasSuffix(report[0], "/canon") {
		t.Fatalf("report title = %q", report[0])
	}
}
