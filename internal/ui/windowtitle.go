//go:build unix

package ui

// Window title: the outer terminal's title (set with tea.SetWindowTitle, OSC 2)
// reads "bearcub · <tab> · <focused agent>", with "● " in front while any pane
// needs attention. The title is computed after every message and a Cmd is
// issued only when the string changes (Update, attention.go). Agent-supplied
// parts (tab names, agent names, the child's own OSC title) go through
// sanitize, so no escape or control byte reaches the terminal.
//
// Config: top-level `window_title` (default true). False never touches the
// title. Quit clears it to "" so the terminal shows its own default.

import (
	"errors"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/safefile"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

const (
	windowTitleBase   = "bearcub"
	windowTitleSep    = " · "
	windowTitleMarker = "● "
	// childTitleMax caps the child's own title in the window title, in runes.
	childTitleMax = 60
	// childTitleScan is how many runes of the child's raw title are read at
	// all. A child can set a title of any length, and sanitize.Short walks
	// every rune it is given, so the raw title is cut first; four runes per
	// shown rune keeps room for spaces and control bytes that sanitize drops.
	childTitleScan = 4 * childTitleMax
)

// loadWindowTitleSetting reads the top-level window_title key. Tests replace it.
var loadWindowTitleSetting = readWindowTitleSetting

// readWindowTitleSetting returns window_title from config.toml: true when unset.
// A missing config file is not an error.
func readWindowTitleSetting() (bool, error) {
	path, err := resume.DefaultPath()
	if err != nil {
		return true, err
	}
	data, err := safefile.ReadFile(path)
	if os.IsNotExist(err) {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	return WindowTitleFromTOML(string(data))
}

// WindowTitleFromTOML reads the top-level window_title key (true or false).
// Absent means true.
func WindowTitleFromTOML(src string) (bool, error) {
	v, ok, err := topLevel(src, "window_title")
	if err != nil || !ok {
		return true, err
	}
	b, ok := v.(bool)
	if !ok {
		return true, errors.New("config: window_title must be true or false")
	}
	return b, nil
}

// windowTitleText is the title the window should show now. It is "" when the
// setting is off, and after quit (finish clears it, and it stays cleared).
func (m Model) windowTitleText() string {
	if m.windowTitleOff || m.finished || len(m.tabs) == 0 {
		return ""
	}
	parts := []string{windowTitleBase}
	parts = append(parts, sanitize.Chrome(tabName(m.cur(), m.active)))
	if _, p := m.focusedPane(); p != nil {
		if part := paneTitlePart(*p); part != "" {
			parts = append(parts, part)
		}
	}
	title := strings.Join(parts, windowTitleSep)
	if m.anyNeedsAttention() {
		title = windowTitleMarker + title
	}
	return title
}

// paneTitlePart is the agent part of the title for pane p: its sanitized name,
// and for a running PTY pane whose child set a window title, that title too.
// The child's title is token-masked (sanitize.Redact) before it is cut. It runs
// on every Update, so its work is bounded: at most childTitleScan runes of the
// child's title are read, whatever the child sent.
func paneTitlePart(p pane) string {
	name := sanitize.Chrome(p.name)
	if name == "" || (p.kind != kindSession && p.kind != kindChat) {
		return ""
	}
	if p.running() {
		raw := firstRunes(p.session.Emulator().Title(), childTitleScan)
		// Redact before Short: a token cut by the cap would no longer match.
		if child := sanitize.Short(sanitize.Redact(raw), childTitleMax); child != "" {
			return name + ": " + child
		}
	}
	return name
}

// firstRunes is the longest prefix of s that holds at most n runes. It stops
// reading at the (n+1)th rune, so its cost does not depend on len(s).
func firstRunes(s string, n int) string {
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}

// anyNeedsAttention reports whether a pane of any tab needs the user.
func (m Model) anyNeedsAttention() bool {
	for _, t := range m.tabs {
		for _, p := range t.panes {
			if needsAttention(p) {
				return true
			}
		}
	}
	return false
}

// syncWindowTitle stores the title the window should show and returns the
// Cmd that sets it, or nil when it has not changed since the last Cmd.
func (m *Model) syncWindowTitle() tea.Cmd {
	title := m.windowTitleText()
	if title == m.windowTitle {
		return nil
	}
	m.windowTitle = title
	return tea.SetWindowTitle(title)
}
