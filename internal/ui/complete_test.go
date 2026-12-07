//go:build unix

package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/chat"
)

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// realDir is dir with symlinks resolved, the form attachments are compared in.
func realDir(t *testing.T, dir string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestActiveTokenAndRanking(t *testing.T) {
	cases := map[string]string{"": "", "/he": "/he", "run /he": "/he", "a\n@src/m": "@src/m", "x ": ""}
	for in, want := range cases {
		if got := activeToken(in); got != want {
			t.Errorf("activeToken(%q) = %q, want %q", in, got, want)
		}
	}
	files := []string{"zeta.go", "main.go", "cmd/main_test.go", "domain/model.go"}
	got := rankMatches(files, func(s string) string { return s }, "ma")
	// Prefix matches first (main.go), then subsequence matches in their order.
	if len(got) != 3 || got[0] != "main.go" {
		t.Fatalf("rankMatches(ma) = %v", got)
	}
	if got := rankMatches(files, func(s string) string { return s }, ""); len(got) != len(files) {
		t.Fatalf("empty query keeps all items: %v", got)
	}
}

func testCommands() []acp.AvailableCommand {
	return []acp.AvailableCommand{
		{Name: "help", Description: "show help"},
		{Name: "history", Description: "show history", Input: &struct {
			Hint string `json:"hint"`
		}{Hint: "count"}},
		{Name: "compact", Description: "shrink context"},
	}
}

func TestPopupForSlashCommands(t *testing.T) {
	c := newChatState(DefaultTheme())
	c.ready = true
	c.commands = testCommands()

	ps := c.popupFor("/")
	if ps.kind != popupSlash || len(ps.items) != 3 {
		t.Fatalf("popup for \"/\": %+v", ps)
	}
	// Prefix matches first: "/h" finds help and history, in that order.
	ps = c.popupFor("/h")
	if len(ps.items) != 2 || ps.items[0].insert != "/help " || ps.items[1].hint != "count" {
		t.Fatalf("popup for \"/h\": %+v", ps.items)
	}
	// Subsequence: "/ct" finds compact.
	if ps = c.popupFor("/ct"); len(ps.items) != 1 || ps.items[0].label != "/compact" {
		t.Fatalf("subsequence popup: %+v", ps.items)
	}
	// No match, a space after the name, text not starting with "/", and a claude pane: no popup.
	for _, v := range []string{"/zzz", "/help now", "hello /h"} {
		if ps := c.popupFor(v); ps.kind != popupNone {
			t.Errorf("popupFor(%q) = %+v, want none", v, ps)
		}
	}
	c.claude = &claudeLaunch{}
	if ps := c.popupFor("/"); ps.kind != popupNone {
		t.Errorf("claude pane shows slash commands: %+v", ps)
	}
	c.claude = nil
	c.popupOff = true
	if ps := c.popupFor("/"); ps.kind != popupNone {
		t.Errorf("closed popup still shown: %+v", ps)
	}
}

func TestCompleteTokenReplacesOnlyTheToken(t *testing.T) {
	c := newChatState(DefaultTheme())
	c.ready = true
	c.commands = testCommands()
	ps := c.popupFor("/hi")
	if got := completeToken("/hi", ps, ps.items[0]); got != "/history " {
		t.Errorf("completeToken = %q", got)
	}
	c.filesAt = time.Now()
	c.files = []string{"src/a.go"}
	ps = c.popupFor("look at @sr")
	if got := completeToken("look at @sr", ps, ps.items[0]); got != "look at @src/a.go " {
		t.Errorf("file completion = %q", got)
	}
}

func TestPopupForFilesLoadingAndEmpty(t *testing.T) {
	c := newChatState(DefaultTheme())
	c.ready = true
	if ps := c.popupFor("@a"); ps.kind != popupFile || !ps.loading {
		t.Fatalf("unscanned list: %+v", ps)
	}
	c.filesAt = time.Now()
	c.files = []string{"a.txt", "b.txt"}
	if ps := c.popupFor("@b"); len(ps.items) != 1 || ps.items[0].insert != "@b.txt " {
		t.Fatalf("file popup: %+v", ps)
	}
	if ps := c.popupFor("@zz"); ps.kind != popupNone {
		t.Fatalf("no match should show no popup: %+v", ps)
	}
}

func TestNeedsFileScanIsRateLimited(t *testing.T) {
	c := newChatState(DefaultTheme())
	now := time.Now()
	if !c.needsFileScan("@", now) || c.needsFileScan("plain", now) {
		t.Fatal("scan should start only on a path token")
	}
	c.filesAt = now
	if c.needsFileScan("@", now.Add(10*time.Second)) {
		t.Fatal("fresh list rescanned")
	}
	if !c.needsFileScan("@", now.Add(31*time.Second)) {
		t.Fatal("list older than 30s not rescanned")
	}
	c.filesBusy = true
	if c.needsFileScan("@", now.Add(time.Hour)) {
		t.Fatal("scan started while one runs")
	}
}

func TestWalkFilesSkipsJunkAndDenied(t *testing.T) {
	root := realDir(t, t.TempDir())
	outside := filepath.Join(t.TempDir(), "secret-outside.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, root, "a.go", "a")
	writeTestFile(t, root, "sub/b.go", "b")
	writeTestFile(t, root, ".git/config", "x")
	writeTestFile(t, root, "node_modules/pkg/index.js", "x")
	writeTestFile(t, root, ".hidden/y.txt", "x")
	writeTestFile(t, root, ".env", "KEY=1")
	writeTestFile(t, root, "auth.json", "{}")
	writeTestFile(t, root, "notes/token.txt", "x")
	writeTestFile(t, root, "my file.txt", "space")
	if err := os.Symlink(outside, filepath.Join(root, "link.go")); err != nil {
		t.Fatal(err)
	}
	files, trunc := walkFiles(root, 100)
	if trunc {
		t.Error("walk reported truncation for a small tree")
	}
	want := "a.go sub/b.go"
	if got := strings.Join(files, " "); got != want {
		t.Fatalf("walkFiles = %q, want %q", got, want)
	}
}

func TestWalkFilesCap(t *testing.T) {
	root := realDir(t, t.TempDir())
	for _, n := range []string{"1.txt", "2.txt", "3.txt", "4.txt", "5.txt"} {
		writeTestFile(t, root, n, "x")
	}
	files, trunc := walkFiles(root, 3)
	if len(files) != 3 || !trunc {
		t.Fatalf("cap 3: got %d files, truncated %v", len(files), trunc)
	}
}

func TestResolveAttachRefusesEscapes(t *testing.T) {
	root := realDir(t, t.TempDir())
	outsideDir := realDir(t, t.TempDir())
	writeTestFile(t, root, "in.txt", "inside")
	writeTestFile(t, outsideDir, "out.txt", "outside")
	writeTestFile(t, root, ".env", "KEY=1")
	if err := os.Symlink(filepath.Join(outsideDir, "out.txt"), filepath.Join(root, "linkout.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "in.txt"), filepath.Join(root, "linkin.txt")); err != nil {
		t.Fatal(err)
	}
	refused := []string{"../" + filepath.Base(outsideDir) + "/out.txt", "a/../in.txt", "linkout.txt", ".env", "missing.txt", "", filepath.Join(outsideDir, "out.txt")}
	for _, rel := range refused {
		if _, err := resolveAttach(root, rel); err == nil {
			t.Errorf("resolveAttach(%q) allowed", rel)
		}
	}
	if _, err := resolveAttach(root, "linkin.txt"); err != errSymlink {
		t.Errorf("symlink inside the project: err = %v, want refused as a symlink", err)
	}
	if _, err := resolveAttach(root, "."); err == nil {
		t.Error("a directory was accepted")
	}
}

func TestBuildPromptBlocksEmbedded(t *testing.T) {
	root := realDir(t, t.TempDir())
	writeTestFile(t, root, "a.go", "package a\n")
	caps := acp.PromptCapabilities{EmbeddedContext: true}
	att := buildPromptBlocks("read @a.go please", root, caps)
	if len(att.blocks) != 2 || att.blocks[0].Type != acp.BlockText || att.blocks[0].Text != "read @a.go please" {
		t.Fatalf("blocks = %+v", att.blocks)
	}
	b := att.blocks[1]
	if b.Type != acp.BlockResource || b.URI != "file://"+filepath.Join(root, "a.go") || b.Text != "package a\n" || b.MimeType == "" {
		t.Fatalf("embedded block = %+v", b)
	}
	if len(att.files) != 1 || att.files[0] != "a.go" || len(att.notices) != 0 {
		t.Fatalf("files %v notices %v", att.files, att.notices)
	}
	// The same token twice attaches once; no @ means only the text block.
	if att := buildPromptBlocks("@a.go @a.go", root, caps); len(att.blocks) != 2 {
		t.Errorf("duplicate token attached twice: %d blocks", len(att.blocks))
	}
	if att := buildPromptBlocks("no mention here", root, caps); len(att.blocks) != 1 || len(att.files) != 0 {
		t.Errorf("plain text changed: %+v", att)
	}
}

func TestBuildPromptBlocksResourceLinkFallback(t *testing.T) {
	root := realDir(t, t.TempDir())
	writeTestFile(t, root, "docs/readme.md", "# hi")
	att := buildPromptBlocks("see @docs/readme.md", root, acp.PromptCapabilities{})
	if len(att.blocks) != 2 {
		t.Fatalf("blocks = %+v", att.blocks)
	}
	b := att.blocks[1]
	if b.Type != acp.BlockResourceLink || b.URI != "file://"+filepath.Join(root, "docs", "readme.md") || b.Name != "readme.md" || b.MimeType == "" {
		t.Fatalf("resource_link = %+v", b)
	}
	if b.Text != "" {
		t.Error("resource_link carries content")
	}
}

func TestBuildPromptBlocksCapsAndRefusals(t *testing.T) {
	root := realDir(t, t.TempDir())
	writeTestFile(t, root, "big.txt", strings.Repeat("x", attachFileCap+1))
	writeTestFile(t, root, "bin.dat", "ab\x00cd")
	writeTestFile(t, root, ".env", "KEY=1")
	for i := 0; i < 5; i++ {
		writeTestFile(t, root, "chunk"+string(rune('a'+i))+".txt", strings.Repeat("y", 250<<10))
	}
	caps := acp.PromptCapabilities{EmbeddedContext: true}

	att := buildPromptBlocks("@big.txt @bin.dat @.env @../x @nope.txt", root, caps)
	if len(att.blocks) != 1 || len(att.files) != 0 {
		t.Fatalf("refused files were attached: %+v", att)
	}
	if len(att.notices) != 5 {
		t.Fatalf("want a notice per refused token, got %v", att.notices)
	}
	if !strings.Contains(strings.Join(att.notices, "\n"), "over 256 KB") {
		t.Errorf("no size notice: %v", att.notices)
	}

	// Five 250 KB files: four fit under 1 MB, the fifth is refused.
	att = buildPromptBlocks("@chunka.txt @chunkb.txt @chunkc.txt @chunkd.txt @chunke.txt", root, caps)
	if len(att.files) != 4 {
		t.Fatalf("total cap: attached %d files, want 4", len(att.files))
	}
	if len(att.notices) != 1 || !strings.Contains(att.notices[0], "1 MB") {
		t.Errorf("total cap notice: %v", att.notices)
	}
}

func TestSlashPopupRendersAndSelects(t *testing.T) {
	th := DefaultTheme()
	c := newChatState(th)
	c.ready = true
	c.commands = testCommands()
	c.input.SetValue("/")
	lines := popupLines(th, c, 80, 8)
	if len(lines) != 3 {
		t.Fatalf("popup rows = %d, want 3", len(lines))
	}
	for _, want := range []string{"/help", "show help", "count"} {
		if !strings.Contains(strings.Join(lines, "\n"), want) {
			t.Errorf("popup missing %q:\n%s", want, strings.Join(lines, "\n"))
		}
	}
	// Eight rows at most, and the selection stays visible.
	many := make([]acp.AvailableCommand, 20)
	for i := range many {
		many[i] = acp.AvailableCommand{Name: "cmd" + string(rune('a'+i)), Description: "d"}
	}
	c.commands = many
	c.sel = 15
	lines = popupLines(th, c, 80, 20)
	if len(lines) != popupRows {
		t.Fatalf("popup rows = %d, want %d", len(lines), popupRows)
	}
	if !strings.Contains(lines[len(lines)-1], "cmdp") {
		t.Errorf("selected row not in view: %q", lines[len(lines)-1])
	}
	// No room for a row: no popup.
	if got := popupLines(th, c, 80, 0); got != nil {
		t.Errorf("popup in zero rows: %v", got)
	}
}

// fileChatModel opens an ACP chat in a fresh working directory with the given files.
func fileChatModel(t *testing.T, f *fakeACP, files map[string]string) *driver {
	t.Helper()
	root := t.TempDir()
	for rel, body := range files {
		writeTestFile(t, root, rel, body)
	}
	t.Chdir(root)
	d := chatModel(t, f)
	d.until("chat ready", func(m Model) bool { return m.cur().panes[0].chat.ready })
	return d
}

func TestSlashPopupFromAgentCommands(t *testing.T) {
	f := newFakeACP(t, false)
	f.commands = []map[string]any{
		{"name": "help", "description": "show help"},
		{"name": "history", "description": "show history", "input": map[string]any{"hint": "count"}},
	}
	d := fileChatModel(t, f, nil)
	d.until("commands received", func(m Model) bool { return len(m.cur().panes[0].chat.commands) == 2 })

	d.press(keyRune('/'))
	if v := d.m.View(); !strings.Contains(v, "/help") || !strings.Contains(v, "show history") {
		t.Fatalf("popup missing after /:\n%s", v)
	}
	d.press(tea.KeyMsg{Type: tea.KeyDown})
	if sel := d.m.cur().panes[0].chat.sel; sel != 1 {
		t.Fatalf("down: sel = %d", sel)
	}
	d.press(tea.KeyMsg{Type: tea.KeyDown})
	d.press(tea.KeyMsg{Type: tea.KeyDown})
	if sel := d.m.cur().panes[0].chat.sel; sel != 1 {
		t.Fatalf("selection past the end: sel = %d", sel)
	}
	d.press(tea.KeyMsg{Type: tea.KeyUp})
	if sel := d.m.cur().panes[0].chat.sel; sel != 0 {
		t.Fatalf("up: sel = %d", sel)
	}
	d.press(tea.KeyMsg{Type: tea.KeyDown})
	d.press(tea.KeyMsg{Type: tea.KeyTab})
	if got := d.m.cur().panes[0].chat.input.Value(); got != "/history " {
		t.Fatalf("tab completed to %q", got)
	}
	if v := d.m.View(); strings.Contains(v, "show history") {
		t.Errorf("popup still open after completion:\n%s", v)
	}
}

func TestEscClosesPopupNotTurn(t *testing.T) {
	f := newFakeACP(t, false)
	f.commands = []map[string]any{{"name": "help", "description": "show help"}}
	d := fileChatModel(t, f, nil)
	d.until("commands received", func(m Model) bool { return len(m.cur().panes[0].chat.commands) == 1 })

	d.typeText("slow")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("turn running", func(m Model) bool { return m.cur().panes[0].chat.busy })
	d.press(tea.KeyMsg{Type: tea.KeyBackspace})
	d.press(keyRune('/'))
	d.until("popup open", func(m Model) bool { return strings.Contains(m.View(), "show help") })

	d.press(tea.KeyMsg{Type: tea.KeyEsc})
	if strings.Contains(d.m.View(), "show help") {
		t.Fatal("esc did not close the popup")
	}
	if !d.m.cur().panes[0].chat.busy {
		t.Fatal("esc on the popup ended the turn")
	}
	select {
	case <-f.cancels:
		t.Fatal("session/cancel was sent for esc on the popup")
	default:
	}
	// Typing again brings the popup back.
	d.press(keyRune('h'))
	if !strings.Contains(d.m.View(), "show help") {
		t.Fatal("popup did not come back after typing")
	}
	// A second esc with no popup cancels the turn as before.
	d.press(tea.KeyMsg{Type: tea.KeyEsc})
	d.press(tea.KeyMsg{Type: tea.KeyEsc})
	f.waitSeen("session/cancel", func(m wire) bool { return m.Method == "session/cancel" })
}

func TestFileAtPopupAndTab(t *testing.T) {
	f := newFakeACP(t, false)
	d := fileChatModel(t, f, map[string]string{"src/main.go": "package main\n", "README.md": "hi"})
	d.typeText("@ma")
	d.until("file popup", func(m Model) bool { return strings.Contains(m.View(), "src/main.go") })
	d.press(tea.KeyMsg{Type: tea.KeyTab})
	if got := d.m.cur().panes[0].chat.input.Value(); got != "@src/main.go " {
		t.Fatalf("tab completed to %q", got)
	}
}

func TestSendEmbedsFileWhenCapabilityAdvertised(t *testing.T) {
	f := newFakeACP(t, false)
	f.embedded = true
	d := fileChatModel(t, f, map[string]string{"a.go": "package a\n"})
	d.typeText("attach @a.go")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("attachments built and turn started", func(m Model) bool { return !m.cur().panes[0].chat.attaching })
	prompt := promptBlocksSeen(t, f)
	if len(prompt) != 2 || prompt[0]["type"] != "text" || prompt[1]["type"] != "resource" {
		t.Fatalf("blocks = %v", prompt)
	}
	res := prompt[1]["resource"].(map[string]any)
	if res["text"] != "package a\n" || !strings.HasPrefix(res["uri"].(string), "file:///") {
		t.Errorf("resource = %v", res)
	}
	d.until("file chip shown", func(m Model) bool { return strings.Contains(m.View(), "@a.go") })
}

func TestSendLinksFileWithoutCapability(t *testing.T) {
	f := newFakeACP(t, false)
	d := fileChatModel(t, f, map[string]string{"a.go": "package a\n"})
	d.typeText("attach @a.go")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("attachments built and turn started", func(m Model) bool { return !m.cur().panes[0].chat.attaching })
	prompt := promptBlocksSeen(t, f)
	if len(prompt) != 2 || prompt[1]["type"] != "resource_link" || prompt[1]["name"] != "a.go" {
		t.Fatalf("blocks = %v", prompt)
	}
	if _, has := prompt[1]["text"]; has {
		t.Error("resource_link carries file text")
	}
}

func TestSendRefusesCredentialFileWithNotice(t *testing.T) {
	f := newFakeACP(t, false)
	f.embedded = true
	d := fileChatModel(t, f, map[string]string{".env": "KEY=1", "ok.txt": "fine"})
	d.typeText("attach @.env")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("attachments built and turn started", func(m Model) bool { return !m.cur().panes[0].chat.attaching })
	prompt := promptBlocksSeen(t, f)
	if len(prompt) != 1 {
		t.Fatalf("refused file was sent: %v", prompt)
	}
	d.until("refusal notice", func(m Model) bool { return strings.Contains(m.View(), "not attached") })
}

// promptBlocksSeen waits for the session/prompt the client sent and returns its blocks.
func promptBlocksSeen(t *testing.T, f *fakeACP) []map[string]any {
	t.Helper()
	m := f.waitMethod("session/prompt")
	var p struct {
		Prompt []map[string]any `json:"prompt"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		t.Fatal(err)
	}
	return p.Prompt
}

// The popup must not change the frame size: chatLines returns exactly ih lines
// with the popup open, at small heights too.
func TestPopupKeepsFrameExact(t *testing.T) {
	f := newFakeACP(t, false)
	f.commands = []map[string]any{
		{"name": "help", "description": "show help"}, {"name": "history", "description": "show history"},
		{"name": "hi2", "description": "x"}, {"name": "hi3", "description": "y"},
		{"name": "hi4", "description": "z"}, {"name": "hi5", "description": "w"},
	}
	d := fileChatModel(t, f, nil)
	d.until("commands received", func(m Model) bool { return len(m.cur().panes[0].chat.commands) == 6 })
	d.press(keyRune('/'))
	th := DefaultTheme()
	p := d.m.cur().panes[0]
	for _, ih := range []int{4, 5, 6, 8, 12, 20} {
		for _, iw := range []int{20, 40, 80} {
			p.chat.resize(iw)
			lines := chatLines(th, p, iw, ih)
			if len(lines) != ih {
				t.Errorf("iw %d ih %d: got %d lines", iw, ih, len(lines))
			}
			for _, l := range lines {
				if w := lipgloss.Width(l); w > iw {
					t.Errorf("iw %d ih %d: line of %d cells: %q", iw, ih, w, l)
				}
			}
		}
	}
	if strings.Count(strings.Join(chatLines(th, p, 80, 20), "\n"), "show help") != 1 {
		t.Error("popup row missing at ih 20")
	}
}

// A claude pane sends its text untouched: sendPrompt takes the claude branch,
// which never builds blocks, so the transcript shows the text as typed with no files.
func TestClaudeSendLeavesAtTextAlone(t *testing.T) {
	t.Chdir(t.TempDir())
	writeTestFile(t, ".", "a.go", "package a\n")
	c := newChatState(DefaultTheme())
	c.ready = true
	c.claude = &claudeLaunch{}
	c.caps = acp.PromptCapabilities{EmbeddedContext: true}
	p := &pane{chat: c, name: "claude", id: 1, sess: 1}
	startTurn(p, "look at @a.go")
	if len(c.t.Items) != 1 {
		t.Fatalf("items = %d", len(c.t.Items))
	}
	um, ok := c.t.Items[0].(*chat.UserMessage)
	if !ok || um.Text != "look at @a.go" || len(um.Files) != 0 {
		t.Fatalf("claude user message = %+v", c.t.Items[0])
	}
}

// Attached files show as chips under the user's message in the transcript.
func TestUserMessageShowsFileChips(t *testing.T) {
	th := DefaultTheme()
	it := &chat.UserMessage{Text: "explain", Files: []string{"a.go", "docs/b.md"}}
	out := strings.Join(itemLines(th, nil, it, 60, false), "\n")
	if !strings.Contains(out, "@a.go") || !strings.Contains(out, "@docs/b.md") || !strings.Contains(out, "explain") {
		t.Fatalf("user message with chips:\n%s", out)
	}
}

// Every path the popup walker lists must be accepted by resolveAttach, and the
// allowlisted hidden names must still be offered.
func TestWalkFilesMatchesAttach(t *testing.T) {
	root := realDir(t, t.TempDir())
	for _, rel := range []string{
		"main.go",
		"sub/util.go",
		".github/workflows/ci.yml",
		".github/dependabot.yml",
		".gitignore",
		".editorconfig",
		".golangci.yml",
		".env",
		".env.local",
		".hidden/y.txt",
		"sub/.secret-dir/z.txt",
		"sub/.npmrc",
		"auth.json",
		"keys.json",
		"id_rsa",
		"tokens/x.txt",
		"credentials/plain.txt",
		".aws/config",
		".ssh/known_hosts",
		".config/gh/hosts.yml",
		"gh/hosts.yml",
		"notes/api_key.txt",
	} {
		writeTestFile(t, root, rel, "x")
	}
	files, _ := walkFiles(root, 100)
	listed := map[string]bool{}
	for _, f := range files {
		listed[f] = true
		if _, err := resolveAttach(root, f); err != nil {
			t.Errorf("walker listed %q but resolveAttach refuses it: %v", f, err)
		}
	}
	for _, want := range []string{"main.go", "sub/util.go", ".github/workflows/ci.yml", ".github/dependabot.yml", ".gitignore", ".editorconfig", ".golangci.yml"} {
		if !listed[want] {
			t.Errorf("walker did not list allowlisted %q", want)
		}
	}
	for _, bad := range []string{".env", ".env.local", ".hidden/y.txt", "sub/.secret-dir/z.txt", "sub/.npmrc", "auth.json", "keys.json", "id_rsa", "tokens/x.txt", "credentials/plain.txt", ".aws/config", ".ssh/known_hosts", ".config/gh/hosts.yml", "gh/hosts.yml", "notes/api_key.txt"} {
		if listed[bad] {
			t.Errorf("walker listed refused path %q", bad)
		}
	}
}

// A lone "/" in an ACP pane whose agent advertised no commands shows a one-line
// note; typing on keeps the "/" as text (a path such as /tmp still works).
func TestLoneSlashWithoutCommandsShowsNoteAndKeepsText(t *testing.T) {
	c := newChatState(DefaultTheme())
	c.ready = true
	c.input.SetValue("/")
	ps := c.popupFor("/")
	if ps.note != noSlashNote {
		t.Fatalf("popupFor(\"/\") note = %q, want %q", ps.note, noSlashNote)
	}
	for _, w := range []int{60, 40} {
		if got := popupLines(DefaultTheme(), c, w, 8); len(got) != 1 || !strings.Contains(ansi.Strip(got[0]), noSlashNote) {
			t.Fatalf("width %d: popup lines %q", w, got)
		}
	}
	c.input.SetValue("/tmp")
	if ps := c.popupFor("/tmp"); ps.kind != popupNone {
		t.Fatalf("/tmp shows a popup: %+v", ps)
	}
}

func TestLoneSlashWithoutCommandsInPane(t *testing.T) {
	f := newFakeACP(t, false)
	d := fileChatModel(t, f, nil)
	d.press(keyRune('/'))
	if v := d.m.View(); !strings.Contains(v, noSlashNote) {
		t.Fatalf("no note after /:\n%s", v)
	}
	if got := d.m.cur().panes[0].chat.input.Value(); got != "/" {
		t.Fatalf("input after / = %q", got)
	}
	d.typeText("tmp")
	if got := d.m.cur().panes[0].chat.input.Value(); got != "/tmp" {
		t.Fatalf("input after /tmp = %q", got)
	}
	if v := d.m.View(); strings.Contains(v, noSlashNote) {
		t.Fatalf("note still shown after typing on:\n%s", v)
	}
}
