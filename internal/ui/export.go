//go:build unix

package ui

// Transcript export (palette "export chat transcript"): the focused chat pane's
// transcript as Markdown, written to $XDG_DATA_HOME/bearcub/transcripts (default
// ~/.local/share/bearcub/transcripts). The Markdown is built in Update from the
// transcript (pure); the write runs in a Cmd and gets only strings and bytes,
// so it never reads the transcript while Update changes it.
//
// Included: user messages, agent text (raw Markdown), thoughts (collapsed),
// tool calls with title, kind and status, their diffs, plans and notices.
// Excluded: tool call output text, agent stderr and the environment. Every
// included string, from the agent or the user, goes through the token-shape
// redaction (sanitize.Redact), and diffs also mask secret-looking lines.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/chat"
	"github.com/1xxalexx1/bearcub/internal/textdiff"
)

// transcriptSavedMsg reports the result of exportCmd.
type transcriptSavedMsg struct {
	path string
	err  error
}

// transcriptDir is $XDG_DATA_HOME/bearcub/transcripts. A relative or unset
// XDG_DATA_HOME means ~/.local/share.
func transcriptDir() (string, error) {
	base := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.New("export: cannot find home directory")
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "bearcub", "transcripts"), nil
}

// transcriptFileName is <agent>-<YYYYmmdd-HHMMSS>.md. The agent part keeps only
// letters, digits, '-' and '_'.
func transcriptFileName(agent string, now time.Time) string {
	var b strings.Builder
	for _, r := range agent {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	name := b.String()
	if name == "" {
		name = "chat"
	}
	return name + "-" + now.Format("20060102-150405") + ".md"
}

// exportCmd writes data into dir as name (see writeTranscriptFile).
func exportCmd(dir, name string, data []byte) tea.Cmd {
	return func() tea.Msg {
		path, err := writeTranscriptFile(dir, name, data)
		return transcriptSavedMsg{path: path, err: err}
	}
}

// writeTranscriptFile writes data to a new file in dir and returns its path. The
// file is written under a temporary name, synced, and linked into place, so a
// reader never sees a partial file. The mode is 0600. An existing file is not
// replaced: a second transcript in the same second gets -2, -3 and so on.
// Seams for the tests: the hard link and the rename the export uses.
var (
	linkFile   = os.Link
	renameFile = os.Rename
)

func writeTranscriptFile(dir, name string, data []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("export: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".transcript-*.tmp")
	if err != nil {
		return "", fmt.Errorf("export: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once the file is linked or renamed into place

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", fmt.Errorf("export: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", fmt.Errorf("export: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("export: %w", err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return "", fmt.Errorf("export: %w", err)
	}

	base := strings.TrimSuffix(name, ".md")
	for n := 1; n <= 99; n++ {
		final := name
		if n > 1 {
			final = fmt.Sprintf("%s-%d.md", base, n)
		}
		path := filepath.Join(dir, final)
		err := linkFile(tmpName, path)
		if err == nil {
			return path, nil
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		// No hard links here. Claim the name with O_EXCL, so a file that is
		// already there (or that appears before the rename) is never replaced.
		// The rename then swaps our own empty placeholder for the temp file.
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("export: %w", err)
		}
		_ = f.Close()
		if rerr := renameFile(tmpName, path); rerr != nil {
			_ = os.Remove(path) // our placeholder only
			return "", fmt.Errorf("export: %w", rerr)
		}
		return path, nil
	}
	return "", errors.New("export: too many transcripts with this name")
}

// exportTranscript starts the export of the focused chat pane.
func (m Model) exportTranscript() (Model, tea.Cmd) {
	_, p := m.focusedPane()
	if p == nil || p.kind != kindChat || p.chat == nil {
		m.notice = "export: focus a chat pane first"
		return m, nil
	}
	dir, err := transcriptDir()
	if err != nil {
		m.notice = err.Error()
		return m, nil
	}
	cwd := p.dir
	if cwd == "" {
		cwd = m.startDir()
	}
	now := m.clock()
	md := transcriptMarkdown(chatLabel(*p), cwd, now, p.chat.t)
	m.notice = "exporting transcript…"
	return m, exportCmd(dir, transcriptFileName(p.name, now), []byte(md))
}

// transcriptMarkdown renders a transcript as Markdown. Pure: no I/O.
func transcriptMarkdown(agent, cwd string, now time.Time, t *chat.Transcript) string {
	var b strings.Builder
	b.WriteString("# bearcub chat transcript\n\n")
	fmt.Fprintf(&b, "- Agent: %s\n", oneLine(agent))
	fmt.Fprintf(&b, "- Date: %s\n", now.Format("2006-01-02 15:04:05 MST"))
	fmt.Fprintf(&b, "- Working directory: %s\n\n", oneLine(cwd))

	for _, it := range t.Items {
		switch it := it.(type) {
		case *chat.UserMessage:
			b.WriteString("## You\n\n" + block(it.Text))
		case *chat.AgentMessage:
			b.WriteString("## Agent\n\n" + block(it.Text))
		case *chat.Thought:
			b.WriteString("<details>\n<summary>Thinking</summary>\n\n" + block(it.Text) + "</details>\n\n")
		case *chat.ToolCall:
			writeToolCall(&b, it)
		case *chat.Plan:
			writePlan(&b, it)
		case *chat.Notice:
			if it.Stderr {
				continue
			}
			writeNotice(&b, it)
		}
	}
	return b.String()
}

// block is text followed by a blank line, with its trailing newlines trimmed
// and token-shaped strings masked.
func block(s string) string {
	s = redactPatterns(s)
	return strings.TrimRight(strings.ReplaceAll(s, "\r", ""), "\n") + "\n\n"
}

// oneLine collapses line breaks, for header fields and titles, and masks
// token-shaped strings.
func oneLine(s string) string {
	return redactPatterns(strings.Join(strings.Fields(strings.ReplaceAll(s, "\r", "")), " "))
}

func writeToolCall(b *strings.Builder, c *chat.ToolCall) {
	title := oneLine(c.Title)
	if title == "" {
		title = oneLine(c.Kind)
	}
	if title == "" {
		title = "tool call"
	}
	status := c.Status
	if status == "" {
		status = "unknown"
	}
	fmt.Fprintf(b, "### Tool call: %s\n\n", title)
	fmt.Fprintf(b, "- Status: %s\n", oneLine(status))
	if k := oneLine(c.Kind); k != "" {
		fmt.Fprintf(b, "- Kind: %s\n", k)
	}
	b.WriteString("\n")
	for _, d := range c.Diffs {
		writeDiff(b, d)
	}
}

// writeDiff writes one file change as a ```diff block: the whole file as one
// hunk set, with secret-looking lines masked. A change too large to diff is
// noted instead.
func writeDiff(b *strings.Builder, d chat.Diff) {
	fmt.Fprintf(b, "File: %s\n\n", oneLine(d.Path))
	old, nw := textdiff.Split(d.Old), textdiff.Split(d.New)
	if len(old)*len(nw) > diffCellCap {
		fmt.Fprintf(b, "_Diff not shown: %d -> %d lines._\n\n", len(old), len(nw))
		return
	}
	diff := textdiff.Render(textdiff.Hunks(old, nw, len(old)+len(nw)))
	if diff == "" {
		b.WriteString("_No changes._\n\n")
		return
	}
	diff = redactPatterns(textdiff.Redact(diff, []byte(d.Old), []byte(d.New)))
	fence := fenceFor(diff)
	b.WriteString(fence + "diff\n" + diff)
	if !strings.HasSuffix(diff, "\n") {
		b.WriteString("\n")
	}
	b.WriteString(fence + "\n\n")
}

// fenceFor is a backtick fence longer than any run of backticks in s.
func fenceFor(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", max(3, longest+1))
}

func writePlan(b *strings.Builder, p *chat.Plan) {
	b.WriteString("## Plan\n\n")
	for _, e := range p.Entries {
		box := "[ ]"
		switch e.Status {
		case "completed":
			box = "[x]"
		case "in_progress":
			box = "[~]"
		}
		fmt.Fprintf(b, "- %s %s\n", box, oneLine(e.Content))
	}
	b.WriteString("\n")
}

func writeNotice(b *strings.Builder, n *chat.Notice) {
	label := "Notice"
	if n.Level == chat.Error {
		label = "Error"
	}
	text := redactPatterns(strings.TrimRight(n.Text, "\n"))
	for i, line := range strings.Split(text, "\n") {
		if i == 0 {
			fmt.Fprintf(b, "> **%s:** %s\n", label, line)
		} else {
			fmt.Fprintf(b, "> %s\n", line)
		}
	}
	b.WriteString("\n")
}
