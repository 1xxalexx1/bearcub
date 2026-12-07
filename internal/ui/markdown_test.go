//go:build unix

package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/chat"
)

// mdTranscriptSample is a long agent message with every Markdown construct.
const mdTranscriptSample = "# Plan\n\n" +
	"Here is **what changed** and why, with `inline code` and an _italic_ aside. " +
	"The explanation keeps going for a while so it wraps across several rows of the pane.\n\n" +
	"- read the config\n- write the **new** key\n  - keep the old one as a fallback\n\n" +
	"1. run the tests\n2. check the frame\n\n" +
	"> the gutter should mark this quote as a quote\n\n" +
	"---\n\n" +
	"```go\nfunc Render() string {\n    return \"a code line that is longer than the pane is wide\"\n}\n```\n\n" +
	"See [the notes](https://example.com/notes) for more.\n"

// mdChunks streams mdTranscriptSample in pieces, as an agent does.
var mdChunks = func() []string {
	var out []string
	s := mdTranscriptSample
	for len(s) > 0 {
		n := min(37, len(s))
		out = append(out, s[:n])
		s = s[n:]
	}
	return out
}()

// mdTranscript is a transcript of n user and agent exchanges, the agent side
// Markdown.
func mdTranscript(n int) *chat.Transcript {
	tr := chat.New()
	for i := 0; i < n; i++ {
		tr.AddUser(fmt.Sprintf("question %d", i))
		tr.AppendText(fmt.Sprintf("## Answer %d\n\n", i) + mdTranscriptSample)
	}
	return tr
}

func TestMarkdownTranscriptRendersStructure(t *testing.T) {
	tr := transcriptWith(t, acp.Update{Kind: acp.UpdateAgentMessageChunk, Text: mdTranscriptSample})
	out := plain(renderTranscript(DefaultTheme(), newMDCache(), tr, 60, false))
	for _, want := range []string{"Plan\n", "what changed", "• read the config", "1. run the tests", "│ the gutter", "────", "│ func Render() string {", "the notes (https://example.com/notes)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("rendered transcript lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "**") || strings.Contains(out, "```") {
		t.Fatalf("markup leaked into the transcript:\n%s", out)
	}
}

func TestMonoMarkdownHasNoColourCodes(t *testing.T) {
	withTrueColor(t)
	tr := transcriptWith(t, acp.Update{Kind: acp.UpdateAgentMessageChunk, Text: mdTranscriptSample})
	mono := strings.Join(renderTranscript(MonoTheme(), nil, tr, 60, false), "\n")
	if colorSGR.MatchString(mono) {
		t.Fatalf("mono transcript has colour codes: %q", mono)
	}
	def := strings.Join(renderTranscript(DefaultTheme(), nil, tr, 60, false), "\n")
	if !colorSGR.MatchString(def) {
		t.Fatalf("default theme should colour its Markdown")
	}
}

func TestMarkdownCacheReusesUntilTheTextChanges(t *testing.T) {
	tr := transcriptWith(t, acp.Update{Kind: acp.UpdateAgentMessageChunk, Text: "**first**"})
	md := newMDCache()
	th := DefaultTheme()
	a := md.agent(th, tr.Items[0].(*chat.AgentMessage), 40)
	b := md.agent(th, tr.Items[0].(*chat.AgentMessage), 40)
	if &a[0] != &b[0] {
		t.Fatal("same item, width and theme should reuse the cached lines")
	}
	tr.AppendText(" and more")
	c := md.agent(th, tr.Items[0].(*chat.AgentMessage), 40)
	if got := plain(c); got != "first and more" {
		t.Fatalf("new chunk not rendered: %q", got)
	}
	if d := md.agent(th, tr.Items[0].(*chat.AgentMessage), 20); &d[0] == &c[0] {
		t.Fatal("a new width must re-render")
	}
	if e := md.agent(MonoTheme(), tr.Items[0].(*chat.AgentMessage), 40); &e[0] == &c[0] {
		t.Fatal("a new theme must re-render")
	}
}

func TestToolCallDiffShowsHunksWithContext(t *testing.T) {
	var old, nw []string
	for i := 0; i < 30; i++ {
		old = append(old, fmt.Sprintf("line %d", i))
		nw = append(nw, fmt.Sprintf("line %d", i))
	}
	nw[3] = "changed early"
	nw[25] = "changed late"
	tr := transcriptWith(t,
		acp.Update{Kind: acp.UpdateToolCall, ToolCall: &acp.ToolCall{ID: "t1", Title: "Edit f.txt", Status: "pending"}},
		acp.Update{Kind: acp.UpdateToolCallUpdate, ToolCall: &acp.ToolCall{ID: "t1", Status: "completed",
			Content: []acp.ToolContent{{Type: "diff", Path: "f.txt", OldText: strings.Join(old, "\n"), NewText: strings.Join(nw, "\n")}}}},
	)
	out := plain(renderTranscript(DefaultTheme(), nil, tr, 60, true))
	if n := strings.Count(out, "@@ -"); n != 2 {
		t.Fatalf("want two hunks, got %d:\n%s", n, out)
	}
	for _, want := range []string{"-line 3", "+changed early", " line 2", " line 4", "-line 25", "+changed late"} {
		if !strings.Contains(out, want) {
			t.Fatalf("diff lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "line 10") {
		t.Fatalf("far-away unchanged lines shown:\n%s", out)
	}
}

func TestMarkdownTranscriptFrameIsExact(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f)
	d.typeText("markdown")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("markdown reply", func(m Model) bool { return strings.Contains(m.View(), "the notes") })
	for _, sz := range [][2]int{{80, 24}, {60, 20}, {40, 12}, {30, 8}} {
		d.m = sized(d.m, sz[0], sz[1])
		checkFrame(t, d.m, sz[0], sz[1])
	}
}

// BenchmarkTranscript500 renders a 500-message transcript (250 exchanges) at
// 80 columns: uncached, as every frame did before the Markdown cache, and
// cached, as frames do now once the messages have been rendered.
func BenchmarkTranscript500(b *testing.B) {
	tr := mdTranscript(250)
	th := DefaultTheme()
	b.Run("uncached", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			renderTranscript(th, nil, tr, 80, false)
		}
	})
	b.Run("cached", func(b *testing.B) {
		md := newMDCache()
		renderTranscript(th, md, tr, 80, false)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			renderTranscript(th, md, tr, 80, false)
		}
	})
}
