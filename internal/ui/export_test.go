//go:build unix

package ui

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/chat"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// fixedNow is the clock the export tests use (local time).
var fixedNow = time.Date(2026, 11, 29, 14, 3, 5, 0, time.Local)

// sampleTranscript builds a transcript with every kind of item the export
// writes, plus the ones it must leave out.
func sampleTranscript() *chat.Transcript {
	t := chat.New()
	t.AddUser("fix the bug")
	t.AppendThought("pondering the bug")
	t.AppendText("Here is **the** fix.")
	t.StartTool("t1", "Edit main.go", "edit")
	t.FinishTool("t1", false, "SECRET_ENV=hunter2 tool output")
	// AddDiff after FinishTool: a tool update with content replaces the diffs.
	t.AddDiff("t1", chat.Diff{Path: "main.go", Old: "a\nb\n", New: "a\nc\n"})
	t.AddNotice(chat.Info, "mode: plan")
	t.AddNotice(chat.Error, "prompt failed: token sk-ABCDEFGHIJKLMNOPQRSTUVWX0123")
	t.AddStderr("agent stderr:\nTOKEN=zzz")
	t.Items = append(t.Items, &chat.Plan{Entries: []chat.PlanEntry{{Content: "step one", Status: "completed"}}})
	return t
}

func TestTranscriptDirHonoursAbsoluteXDGAndIgnoresRelative(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	got, err := transcriptDir()
	if err != nil || got != filepath.Join(data, "bearcub", "transcripts") {
		t.Fatalf("absolute XDG_DATA_HOME: %q, %v", got, err)
	}

	t.Setenv("XDG_DATA_HOME", "relative/share")
	got, err = transcriptDir()
	if err != nil || got != filepath.Join(home, ".local", "share", "bearcub", "transcripts") {
		t.Fatalf("relative XDG_DATA_HOME should be ignored: %q, %v", got, err)
	}

	t.Setenv("XDG_DATA_HOME", "")
	got, _ = transcriptDir()
	if got != filepath.Join(home, ".local", "share", "bearcub", "transcripts") {
		t.Fatalf("unset XDG_DATA_HOME: %q", got)
	}
}

func TestTranscriptFileNameFormat(t *testing.T) {
	if got := transcriptFileName("claude", fixedNow); got != "claude-20261129-140305.md" {
		t.Fatalf("file name = %q", got)
	}
	if got := transcriptFileName("my agent/../x", fixedNow); got != "my-agent----x-20261129-140305.md" {
		t.Fatalf("agent name not sanitised: %q", got)
	}
	if got := transcriptFileName("", fixedNow); got != "chat-20261129-140305.md" {
		t.Fatalf("empty agent name: %q", got)
	}
}

func TestTranscriptMarkdownStructure(t *testing.T) {
	md := transcriptMarkdown("claude", "/work/dir", fixedNow, sampleTranscript())
	for _, want := range []string{
		"# bearcub chat transcript",
		"- Agent: claude",
		"- Date: 2026-11-29 14:03:05",
		"- Working directory: /work/dir",
		"## You\n\nfix the bug\n",
		"## Agent\n\nHere is **the** fix.\n",
		"<details>\n<summary>Thinking</summary>\n\npondering the bug\n\n</details>",
		"### Tool call: Edit main.go\n\n- Status: completed\n- Kind: edit\n",
		"File: main.go",
		"```diff\n",
		"-b\n",
		"+c\n",
		"> **Notice:** mode: plan",
		"> **Error:** prompt failed: token ••••",
		"## Plan\n\n- [x] step one",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("transcript lacks %q:\n%s", want, md)
		}
	}
}

func TestTranscriptLeavesOutEnvStderrAndToolOutput(t *testing.T) {
	md := transcriptMarkdown("claude", "/w", fixedNow, sampleTranscript())
	for _, banned := range []string{"hunter2", "SECRET_ENV", "TOKEN=zzz", "agent stderr", "sk-ABCDEFGH", "tool output"} {
		if strings.Contains(md, banned) {
			t.Errorf("export contains %q:\n%s", banned, md)
		}
	}
}

func TestTranscriptDiffsAreRedacted(t *testing.T) {
	tr := chat.New()
	tr.StartTool("t1", "Edit config", "edit")
	tr.AddDiff("t1", chat.Diff{Path: "cfg.toml", Old: "api_key = old-secret\nname = a\n", New: "api_key = new-secret\nname = b\n"})
	md := transcriptMarkdown("vibe", "/w", fixedNow, tr)
	if strings.Contains(md, "old-secret") || strings.Contains(md, "new-secret") {
		t.Fatalf("secret lines reached the export:\n%s", md)
	}
	if !strings.Contains(md, "+api_key = <redacted>") || !strings.Contains(md, "-api_key = <redacted>") {
		t.Fatalf("secret lines not masked:\n%s", md)
	}
	if !strings.Contains(md, "+name = b") {
		t.Fatal("ordinary changed lines should stay")
	}
}

func TestTranscriptFenceLongerThanContent(t *testing.T) {
	tr := chat.New()
	tr.StartTool("t1", "Write doc", "edit")
	tr.AddDiff("t1", chat.Diff{Path: "doc.md", Old: "x\n", New: "```go\nfmt.Println()\n```\n"})
	md := transcriptMarkdown("claude", "/w", fixedNow, tr)
	if !strings.Contains(md, "````diff\n") || !strings.Contains(md, "\n````\n") {
		t.Fatalf("fence did not grow past the backticks in the diff:\n%s", md)
	}
}

func TestWriteTranscriptFileModeAndNoOverwrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "transcripts")
	p1, err := writeTranscriptFile(dir, "claude-x.md", []byte("first\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p1 != filepath.Join(dir, "claude-x.md") {
		t.Fatalf("path = %q", p1)
	}
	info, err := os.Stat(p1)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("mode = %o, want 600", mode)
	}
	p2, err := writeTranscriptFile(dir, "claude-x.md", []byte("second\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p2 != filepath.Join(dir, "claude-x-2.md") {
		t.Fatalf("second export path = %q", p2)
	}
	if b, _ := os.ReadFile(p1); string(b) != "first\n" {
		t.Fatalf("first export was overwritten: %q", b)
	}
	if b, _ := os.ReadFile(p2); string(b) != "second\n" {
		t.Fatalf("second export content %q", b)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("temporary files left behind: %v", names)
	}
}

// TestExportCommandWritesUnderXDGDataHome drives the palette entry through the
// real Cmd and the Update that handles its result.
func TestExportCommandWritesUnderXDGDataHome(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	r := newBroadcastRig(t)
	m := r.m
	m.cwd = "/work/dir"
	m.clock = func() time.Time { return fixedNow }
	m.cur().focus = r.ida
	r.pane(r.ida).chat.t.AddUser("hello export")

	m = typePalette(t, m, "export chat")
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("export did not start a write; notice %q", m.notice)
	}
	msg := cmd()
	next, _ := m.Update(msg)
	m = next.(Model)

	want := filepath.Join(data, "bearcub", "transcripts", "claude-20261129-140305.md")
	// The notice shows the path through sanitize.ShortPath: the leaf file
	// name is kept whatever the temp dir's length.
	if !strings.HasPrefix(m.notice, "transcript written to ") || !strings.HasSuffix(m.notice, "/claude-20261129-140305.md") {
		t.Fatalf("notice = %q", m.notice)
	}
	b, err := os.ReadFile(want)
	if err != nil {
		t.Fatalf("transcript not written: %v", err)
	}
	if !strings.Contains(string(b), "## You\n\nhello export") || !strings.Contains(string(b), "- Working directory: /work/dir") {
		t.Fatalf("transcript content:\n%s", b)
	}
	if info, _ := os.Stat(want); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
}

func TestExportNeedsAChatPane(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	r := newBroadcastRig(t)
	m := r.m
	m.cur().focus = r.pty
	if hasItem(m, "export chat transcript") {
		t.Fatal("export listed over a PTY pane")
	}
	m.cur().focus = r.ida
	if !hasItem(m, "export chat transcript") {
		t.Fatal("export not listed over a chat pane")
	}
	m.cur().focus = r.pty
	next, cmd := m.exportTranscript()
	if cmd != nil || next.notice != "export: focus a chat pane first" {
		t.Fatalf("PTY export: cmd=%v notice=%q", cmd, next.notice)
	}
}

// The probe is a token-shaped secret in every place the export writes agent or
// user text: messages, thoughts, tool titles and kinds, diff lines and paths,
// plan entries, notices and the header.
const exportSecret = "sk-abcdefghijklmnop1234"

func TestTranscriptMasksTokensEverywhere(t *testing.T) {
	tr := chat.New()
	tr.AddUser("use my key " + exportSecret)
	tr.Apply(acp.SessionUpdate{Update: acp.Update{Kind: acp.UpdateAgentMessageChunk, Text: "here: " + exportSecret}})
	tr.Apply(acp.SessionUpdate{Update: acp.Update{Kind: acp.UpdateAgentThoughtChunk, Text: "thinking " + exportSecret}})
	tr.StartTool("t1", "Bash: curl -H "+exportSecret, exportSecret)
	tr.AddDiff("t1", chat.Diff{Path: "x/" + exportSecret + ".go", Old: "a\n", New: "token := \"" + exportSecret + "\"\n"})
	tr.Apply(acp.SessionUpdate{Update: acp.Update{Kind: acp.UpdatePlan, Plan: []acp.PlanEntry{{Content: "rotate " + exportSecret, Status: "pending"}}}})
	tr.AddNotice(chat.Error, "failed with "+exportSecret)
	md := transcriptMarkdown("agent "+exportSecret, "/w/"+exportSecret, fixedNow, tr)
	if strings.Contains(md, exportSecret) {
		t.Fatalf("token reached the export:\n%s", md)
	}
	if !strings.Contains(md, sanitize.Redacted) {
		t.Fatalf("expected the redaction mark:\n%s", md)
	}
}

// TestTranscriptFallbackNeverReplacesAFileThatAppears forces the fallback for
// a file system without hard links. A file another writer creates at the
// target name after the export has checked it must survive: the export must
// not rename over it.
func TestTranscriptFallbackNeverReplacesAFileThatAppears(t *testing.T) {
	dir := t.TempDir()
	name := "agent-20260101-120000.md"
	dst := filepath.Join(dir, name)
	const racer = "written by someone else\n"

	origLink, origRename := linkFile, renameFile
	t.Cleanup(func() { linkFile, renameFile = origLink, origRename })
	linkFile = func(string, string) error { return syscall.EPERM }
	raced := false
	renameFile = func(from, to string) error {
		if _, err := os.Lstat(to); errors.Is(err, fs.ErrNotExist) {
			raced = true
			if err := os.WriteFile(to, []byte(racer), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return origRename(from, to)
	}

	got, err := writeTranscriptFile(dir, name, []byte("# transcript\n"))
	if err != nil {
		t.Fatal(err)
	}
	if raced {
		b, err := os.ReadFile(dst)
		if err != nil || string(b) != racer {
			t.Fatalf("the file that appeared at %s was replaced: content %q, err %v", dst, b, err)
		}
		if got == dst {
			t.Fatalf("export reported %s as its own file", dst)
		}
	}
	if b, err := os.ReadFile(got); err != nil || string(b) != "# transcript\n" {
		t.Fatalf("export at %s has content %q, err %v", got, b, err)
	}
}
