//go:build unix

package ui

import (
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/chat"
)

// hasC1 reports whether s holds a C1 control character (U+0080..U+009F).
func hasC1(s string) bool {
	for _, r := range s {
		if r >= 0x80 && r <= 0x9f {
			return true
		}
	}
	return false
}

// Raw output is checked, not the plain text: ansi.Strip would hide an OSC
// sequence that the terminal would act on.
func TestToolDiffPathAndLinesAreSanitized(t *testing.T) {
	osc := "\x1b]52;c;SGVsbG8=\x07"
	d := chat.Diff{
		Path: "/tmp/x" + osc + "/evil.txt",
		Old:  "keep\n" + "old" + osc + "\n",
		New:  "new\u0085\x9b31m" + osc + "\n",
	}
	raw := strings.Join(diffBlock(DefaultTheme(), []chat.Diff{d}, 80, true), "\n")
	for _, bad := range []string{"\x1b]", "\x07", "52;c", "SGVs"} {
		if strings.Contains(raw, bad) {
			t.Errorf("diff output holds %q: %q", bad, raw)
		}
	}
	if hasC1(raw) {
		t.Errorf("diff output holds a C1 control: %q", raw)
	}
	if !strings.Contains(raw, "evil.txt") || !strings.Contains(raw, "new") {
		t.Errorf("diff text was dropped, not only the escapes: %q", raw)
	}
}

func TestClaudeTitleSanitizesTheMode(t *testing.T) {
	c := &chatState{t: chat.New(), ready: true, model: "opus"}
	c.t.Mode = "\x1b]0;pwned\x07plan\u202e"
	title := claudeTitleBase(c)
	if strings.Contains(title, "\x1b") || strings.Contains(title, "pwned") || strings.ContainsRune(title, '\u202e') {
		t.Fatalf("claude title holds escape text: %q", title)
	}
	if !strings.Contains(title, "plan") {
		t.Fatalf("claude title lost the mode: %q", title)
	}
}

func TestC1ControlsAreStrippedFromAgentMarkdown(t *testing.T) {
	th := DefaultTheme()
	tr := transcriptWith(t, acp.Update{Kind: acp.UpdateAgentMessageChunk, Text: "a\u0085b\u009bc\u009f d **bold\u0090**"})
	if out := strings.Join(renderTranscript(th, nil, tr, 60, false), "\n"); hasC1(out) {
		t.Fatalf("C1 control in agent text without a cache: %q", out)
	}
	if out := strings.Join(renderTranscript(th, newMDCache(), tr, 60, false), "\n"); hasC1(out) {
		t.Fatalf("C1 control in agent text: %q", out)
	}
}

// The streamed path renders each chunk as it arrives: a C1 control in a later
// chunk must not reach the screen either.
func TestC1ControlsAreStrippedFromStreamedAgentText(t *testing.T) {
	th := DefaultTheme()
	tr := transcriptWith(t, acp.Update{Kind: acp.UpdateAgentMessageChunk, Text: "first part "})
	md := newMDCache()
	renderTranscript(th, md, tr, 60, false)
	tr.Apply(acp.SessionUpdate{SessionID: "s", Update: acp.Update{Kind: acp.UpdateAgentMessageChunk, Text: "second\u0084 part"}})
	out := strings.Join(renderTranscript(th, md, tr, 60, false), "\n")
	if hasC1(out) || !strings.Contains(out, "second part") {
		t.Fatalf("streamed text: %q", out)
	}
}

func TestC1ControlsAreStrippedFromOtherChatText(t *testing.T) {
	th := DefaultTheme()
	tr := chat.New()
	tr.AddNotice(chat.Info, "notice \u0090text")
	tr.Apply(acp.SessionUpdate{SessionID: "s", Update: acp.Update{Kind: acp.UpdateAgentThoughtChunk, Text: "thought\u009d"}})
	out := strings.Join(renderTranscript(th, newMDCache(), tr, 60, true), "\n")
	if hasC1(out) {
		t.Fatalf("C1 control in notice or thought: %q", out)
	}
}
