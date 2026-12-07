//go:build unix

package ui

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/chat"
)

// chatFixture is a model whose focused pane is a chat pane holding items.
func chatFixture(t *testing.T, items ...chat.Item) Model {
	t.Helper()
	m := detectModel(catAgents)
	tr := chat.New()
	tr.Items = items
	tb := m.cur()
	tb.panes = []pane{{id: 1, kind: kindChat, chat: &chatState{t: tr}}}
	tb.focus = 1
	return m
}

// runPalette types name into the palette, presses enter and returns the model
// and the clipboard sequence the command wrote.
func runPalette(t *testing.T, m Model, name string) (Model, string) {
	t.Helper()
	var out bytes.Buffer
	m.clipOut = &out
	m = typePalette(t, m, name)
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil {
		cmd()
	}
	return m, out.String()
}

// paletteCmd is the listed command called name, or nil.
func paletteCmd(m Model, name string) *command {
	for _, c := range paletteItems(m) {
		if c.name == name {
			return &c
		}
	}
	return nil
}

const sgrReply = "# Title\n\n**bold** `x` \x1b[31mred\x1b[0m \x1b]0;t\x07end\n"

func TestCopyLastReplyPayloadIsPlainMarkdownSource(t *testing.T) {
	m := chatFixture(t,
		&chat.AgentMessage{Text: "older reply\n"},
		&chat.UserMessage{Text: "question"},
		&chat.AgentMessage{Text: sgrReply},
	)
	m, seq := runPalette(t, m, "copy last agent reply")
	want := "# Title\n\n**bold** `x` red end"
	if got := decodeOSC52(t, seq); got != want {
		t.Fatalf("clipboard = %q, want %q", got, want)
	}
	if !strings.HasPrefix(seq, "\x1b]52;c;"+base64.StdEncoding.EncodeToString([]byte(want))) {
		t.Fatalf("payload is not base64 of the plain text: %q", seq)
	}
	if want := "copied 3 lines (your terminal must allow OSC 52)"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
}

func TestClipboardTextCapIsAtLineBoundary(t *testing.T) {
	var b strings.Builder
	for i := 0; b.Len() < 2*clipboardCap; i++ {
		b.WriteString(strings.Repeat("x", 90) + "\n") // 91 bytes a line
	}
	text, cut := clipboardText(b.String())
	if !cut {
		t.Fatal("a text over the cap must report the cut")
	}
	if len(text) > clipboardCap {
		t.Fatalf("payload is %d bytes, cap is %d", len(text), clipboardCap)
	}
	if strings.HasSuffix(text, "\n") {
		t.Fatal("payload ends with a line break")
	}
	// Every kept line is whole, and the next line would not have fitted.
	for _, line := range strings.Split(text, "\n") {
		if line != strings.Repeat("x", 90) {
			t.Fatalf("cut inside a line: %q", line)
		}
	}
	if len(text)+1+91 <= clipboardCap {
		t.Fatalf("cut is short: %d bytes kept, one more line fits", len(text))
	}
}

func TestClipboardTextCapOnOneLongLineStaysValidUTF8(t *testing.T) {
	text, cut := clipboardText(strings.Repeat("€", 30000)) // 3 bytes a rune
	if !cut || len(text) > clipboardCap || !utf8.ValidString(text) {
		t.Fatalf("cut=%v len=%d valid=%v", cut, len(text), utf8.ValidString(text))
	}
}

func TestCopyNoticeSaysWhenCut(t *testing.T) {
	long := strings.Repeat("y", clipboardCap+10) + "\nlast"
	m := chatFixture(t, &chat.AgentMessage{Text: long})
	m, seq := runPalette(t, m, "copy last agent reply")
	if len(decodeOSC52(t, seq)) > clipboardCap {
		t.Fatal("payload over the cap")
	}
	if !strings.HasSuffix(m.notice, "; cut to 64 KiB") {
		t.Fatalf("notice = %q, want the cut said", m.notice)
	}
}

func TestCopyLastCodeBlockTakesLatestReplyThatHasOne(t *testing.T) {
	m := chatFixture(t,
		&chat.AgentMessage{Text: "```go\nfirst()\n```"},
		&chat.AgentMessage{Text: "```\nsecond\nblock\n```\nthen a sentence"},
		&chat.AgentMessage{Text: "no code in the latest reply"},
	)
	m, seq := runPalette(t, m, "copy last code block")
	if got := decodeOSC52(t, seq); got != "second\nblock" {
		t.Fatalf("clipboard = %q, want the body of the last block", got)
	}
	if want := "copied 2 lines (your terminal must allow OSC 52)"; m.notice != want {
		t.Fatalf("notice = %q", m.notice)
	}
}

func TestCopyLastCodeBlockUnterminatedRunsToEnd(t *testing.T) {
	m := chatFixture(t, &chat.AgentMessage{Text: "```python\nprint(1)\nprint(2)"})
	_, seq := runPalette(t, m, "copy last code block")
	if got := decodeOSC52(t, seq); got != "print(1)\nprint(2)" {
		t.Fatalf("clipboard = %q", got)
	}
}

func TestCopyCommandsDisabledWithReason(t *testing.T) {
	// A PTY pane is focused: both commands are listed and say why they cannot run.
	m := copyFixture(t)
	for _, name := range []string{"copy last agent reply", "copy last code block"} {
		c := paletteCmd(typePalette(t, m, name), name)
		if c == nil || c.hint != "focus a chat pane" {
			t.Fatalf("%s on a PTY pane: %+v, want hint %q", name, c, "focus a chat pane")
		}
	}
	m, seq := runPalette(t, m, "copy last agent reply")
	if seq != "" {
		t.Fatalf("a disabled copy wrote to the terminal: %q", seq)
	}
	if want := "copy last agent reply: focus a chat pane"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}

	// A chat with no agent message yet: the reply copy says so, and the
	// palette lists the code copy with the same reason.
	m = chatFixture(t, &chat.UserMessage{Text: "hi"})
	if c := paletteCmd(typePalette(t, m, "copy last agent reply"), "copy last agent reply"); c == nil || c.hint != "no agent reply yet" {
		t.Fatalf("reply copy without an agent message: %+v", c)
	}
	if c := paletteCmd(typePalette(t, m, "copy last code block"), "copy last code block"); c == nil || c.hint != "no agent reply yet" {
		t.Fatalf("code copy without an agent message: %+v", c)
	}

	// Agent replies with no code block: the reply copy is enabled, the code copy is not.
	m = chatFixture(t, &chat.AgentMessage{Text: "just prose"})
	if c := paletteCmd(typePalette(t, m, "copy last agent reply"), "copy last agent reply"); c == nil || c.hint != "" {
		t.Fatalf("reply copy with a reply: %+v, want enabled", c)
	}
	if c := paletteCmd(typePalette(t, m, "copy last code block"), "copy last code block"); c == nil || c.hint != "no code block in the agent replies" {
		t.Fatalf("code copy without a block: %+v", c)
	}
	m, seq = runPalette(t, m, "copy last code block")
	if seq != "" || !strings.Contains(m.notice, "no code block in the agent replies") {
		t.Fatalf("disabled code copy: seq=%q notice=%q", seq, m.notice)
	}
}

func TestCopyCommandsAreListedInPalette(t *testing.T) {
	m := chatFixture(t, &chat.AgentMessage{Text: "```\nx\n```"})
	for _, name := range []string{"copy last agent reply", "copy last code block"} {
		if !hasItem(typePalette(t, m, "copy last"), name) {
			t.Fatalf("palette does not list %q", name)
		}
	}
}
