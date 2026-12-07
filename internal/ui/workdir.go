//go:build unix

package ui

// Tab working directories (workspaces). A tab's directory is where its new
// panes start: the PTY child's cwd, the ACP session/new and session/list root,
// claude's cwd and the root of @file attachments. A tab with no directory of
// its own uses the directory bearcub started in. A pane keeps the directory it
// was launched in, even when the tab's directory changes later.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// maxDirInput bounds the typed path.
const maxDirInput = 4096

// dirListMax is how many completion candidates the status line names.
const dirListMax = 8

// dirInput is the directory prompt. newTab is true for "new tab in
// directory…", false for "set tab directory…" (the active tab). msg is the
// last error or the candidates of a completion, shown above the hint.
type dirInput struct {
	open   bool
	newTab bool
	buf    []rune
	msg    string
}

// noticePathMax is the width in cells of a path shown in a notice or a report
// line. The leaf survives the cut (see sanitize.ShortPath).
const noticePathMax = 60

// startDir is the directory bearcub started in.
func (m Model) startDir() string {
	if m.cwd != "" {
		return m.cwd
	}
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return wd
}

// tabDir is the directory new panes of t start in.
func (m Model) tabDir(t *tab) string {
	if t.dir != "" {
		return t.dir
	}
	return m.startDir()
}

// homeShort shows p with the home directory as "~". It changes nothing else.
func homeShort(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || p == "" {
		return p
	}
	switch {
	case p == home:
		return "~"
	case strings.HasPrefix(p, home+string(filepath.Separator)):
		return "~" + p[len(home):]
	}
	return p
}

// expandHome replaces a leading "~" or "~/" with the home directory.
func expandHome(raw string) (string, error) {
	if raw != "~" && !strings.HasPrefix(raw, "~/") {
		return raw, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("no home directory to expand ~ with")
	}
	return filepath.Join(home, raw[1:]), nil
}

// resolveDir turns the typed path into an absolute, cleaned directory that
// exists. Relative paths are taken from base, the tab's directory. Symlinks
// are followed: the directory is the user's own choice.
func resolveDir(raw, base string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("type a directory")
	}
	p, err := expandHome(raw)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(p) {
		if base == "" || !filepath.IsAbs(base) {
			return "", errors.New("no base directory for a relative path")
		}
		p = filepath.Join(base, p)
	}
	p = filepath.Clean(p)
	fi, err := os.Stat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("no such directory: %s", sanitize.Chrome(p))
	case err != nil:
		return "", fmt.Errorf("cannot use %s: %s", sanitize.Chrome(p), sanitize.Chrome(err.Error()))
	case !fi.IsDir():
		return "", fmt.Errorf("not a directory: %s", sanitize.Chrome(p))
	}
	return p, nil
}

// isDirEntry reports whether entry e of dir is a directory, following a symlink.
func isDirEntry(dir string, e fs.DirEntry) bool {
	if e.IsDir() {
		return true
	}
	if e.Type()&fs.ModeSymlink == 0 {
		return false
	}
	fi, err := os.Stat(filepath.Join(dir, e.Name()))
	return err == nil && fi.IsDir()
}

// completeDir completes the directory path typed so far. The part before the
// last "/" names a directory (relative to base, ~ expanded); the rest is a
// prefix of its entries. One match completes to it with a trailing "/"; several
// complete to their common prefix. It returns the new text and the matches (for
// a listing). Hidden entries need a leading "." in the typed part.
func completeDir(typed, base string) (string, []string) {
	i := strings.LastIndex(typed, "/")
	head, partial := typed[:i+1], typed[i+1:]
	look, err := expandHome(head)
	if err != nil {
		return typed, nil
	}
	switch {
	case look == "":
		look = base
	case !filepath.IsAbs(look):
		look = filepath.Join(base, look)
	}
	ents, err := os.ReadDir(look)
	if err != nil {
		return typed, nil
	}
	var names []string
	for _, e := range ents {
		name := e.Name()
		if !strings.HasPrefix(name, partial) {
			continue
		}
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(partial, ".") {
			continue
		}
		if isDirEntry(look, e) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	switch len(names) {
	case 0:
		return typed, nil
	case 1:
		return head + names[0] + "/", names
	}
	common := []rune(names[0])
	for _, n := range names[1:] {
		common = commonRunes(common, []rune(n))
	}
	return head + string(common), names
}

// commonRunes is the longest common prefix of a and b.
func commonRunes(a, b []rune) []rune {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return a[:n]
}

// openDirPrompt opens the directory prompt. A new tab starts empty; "set tab
// directory" starts from the active tab's directory.
func (m Model) openDirPrompt(newTab bool) Model {
	m.dirIn = dirInput{open: true, newTab: newTab}
	if !newTab {
		m.dirIn.buf = []rune(m.tabDir(m.cur()))
	}
	return m
}

// dirKey edits the directory prompt. Enter applies it, Esc cancels, Tab
// completes. Other keys go to the prompt and nowhere else.
func (m Model) dirKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEnter:
		return m.dirSubmit()
	case tea.KeyEsc, tea.KeyCtrlC:
		m.dirIn = dirInput{}
	case tea.KeyTab:
		base := m.tabDir(m.cur())
		text, names := completeDir(string(m.dirIn.buf), base)
		m.dirIn.buf = []rune(text)
		m.dirIn.msg = ""
		if len(names) > 1 {
			shown := names
			more := ""
			if len(shown) > dirListMax {
				shown = shown[:dirListMax]
				more = " …"
			}
			var parts []string
			for _, n := range shown {
				parts = append(parts, sanitize.Chrome(n))
			}
			m.dirIn.msg = strings.Join(parts, "  ") + more
		}
	case tea.KeyBackspace:
		if n := len(m.dirIn.buf); n > 0 {
			m.dirIn.buf = m.dirIn.buf[:n-1]
		}
		m.dirIn.msg = ""
	case tea.KeySpace:
		m.dirIn.buf = appendDirRune(m.dirIn.buf, ' ')
	case tea.KeyRunes:
		for _, r := range msg.Runes {
			m.dirIn.buf = appendDirRune(m.dirIn.buf, r)
		}
	}
	return m, nil
}

// appendDirRune adds r to the typed path if it is printable and there is room.
func appendDirRune(buf []rune, r rune) []rune {
	if len(buf) >= maxDirInput || r < ' ' || r == 0x7f || unicode.Is(unicode.Cf, r) {
		return buf
	}
	return append(buf, r)
}

// dirSubmit applies the typed directory: a new tab in it, or the active tab's
// directory set to it. An invalid path keeps the prompt open with the reason.
func (m Model) dirSubmit() (tea.Model, tea.Cmd) {
	dir, err := resolveDir(string(m.dirIn.buf), m.tabDir(m.cur()))
	if err != nil {
		m.dirIn.msg = err.Error()
		return m, nil
	}
	shown := sanitize.ShortPath(dir, noticePathMax)
	if m.dirIn.newTab {
		t := m.newTab()
		t.dir = dir
		m.tabs = append(m.tabs, t)
		m.active = len(m.tabs) - 1
		m.notice = "new tab in " + shown
	} else {
		m.cur().dir = dir
		m.notice = "new panes in this tab start in " + shown + "; running panes keep theirs"
	}
	m.dirIn = dirInput{}
	return m, nil
}

// dirStatusText is the status line while the directory prompt is open.
func dirStatusText(m Model) string {
	what := "set tab directory"
	if m.dirIn.newTab {
		what = "new tab in directory"
	}
	s := " " + what + ": " + string(m.dirIn.buf) + "▏ · tab complete · enter ok · esc cancel"
	if m.dirIn.msg != "" {
		s = " " + m.dirIn.msg + " ·" + s
	}
	return s
}
