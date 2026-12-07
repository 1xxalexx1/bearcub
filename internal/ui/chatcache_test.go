//go:build unix

package ui

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/chat"
	"github.com/1xxalexx1/bearcub/internal/mdlite"
)

// refWindow is the window of a whole transcript as the pane cut it before
// transcriptWindow: avail rows, scroll rows up from the bottom, clamped.
func refWindow(lines []string, avail, scroll int) []string {
	off := min(scroll, max(0, len(lines)-avail))
	end := len(lines) - off
	start := max(0, end-avail)
	return lines[start:end]
}

// mixedTranscript has every kind of item: user messages with files, Markdown
// replies, a thought, a tool call with a diff, a plan, and notices.
func mixedTranscript(t *testing.T) *chat.Transcript {
	t.Helper()
	tr := chat.New()
	for i := 0; i < 12; i++ {
		tr.AddUserFiles(fmt.Sprintf("question %d", i), []string{"notes.txt"}[:i%2])
		tr.AppendThought(fmt.Sprintf("thinking about %d\nsecond line", i))
		tr.AppendText(fmt.Sprintf("## Answer %d\n\n", i) + mdTranscriptSample)
		if i%4 == 0 {
			tr.AddNotice(chat.Info, fmt.Sprintf("mode: step %d", i))
		}
	}
	tr.StartTool("tc1", "Edit f.txt", "edit")
	tr.AddDiff("tc1", chat.Diff{Path: "f.txt", Old: "a\nb\nc\n", New: "a\nB\nc\n"})
	tr.StartTool("tc2", "Run tests", "execute")
	tr.FinishTool("tc2", false, "ok\nall green")
	tr.AddNotice(chat.Error, "agent stderr: last line")
	return tr
}

// TestTranscriptWindowMatchesFullCut checks the window against the whole
// transcript cut as before, at several sizes, scrolls and expand states.
func TestTranscriptWindowMatchesFullCut(t *testing.T) {
	th := DefaultTheme()
	tr := mixedTranscript(t)
	for _, expand := range []bool{false, true} {
		for _, width := range []int{20, 60} {
			full := renderTranscript(th, nil, tr, width, expand)
			md := newMDCache()
			for _, avail := range []int{0, 1, 3, 17, 40, len(full), len(full) + 5} {
				for _, scroll := range []int{0, 1, 2, 9, 40, len(full) / 2, len(full), len(full) + 30} {
					got := transcriptWindow(th, md, tr, width, expand, avail, scroll)
					want := refWindow(full, avail, scroll)
					if strings.Join(got, "\n") != strings.Join(want, "\n") || len(got) != len(want) {
						t.Fatalf("width %d expand %v avail %d scroll %d:\ngot %q\nwant %q", width, expand, avail, scroll, got, want)
					}
				}
			}
		}
	}
}

// TestTranscriptWindowKeepsScrollWhileStreaming streams a reply and, after each
// chunk, checks a scrolled window against the whole transcript cut as before.
// The scroll stays in lines above the bottom, as it always did.
func TestTranscriptWindowKeepsScrollWhileStreaming(t *testing.T) {
	th := DefaultTheme()
	tr := mixedTranscript(t)
	md := newMDCache()
	reply := perfMarkdown(6 << 10)
	for i := 0; i < len(reply); i += 37 {
		tr.AppendText(reply[i:min(i+37, len(reply))])
		full := renderTranscript(th, nil, tr, 50, false)
		for _, scroll := range []int{0, 7, 120} {
			got := transcriptWindow(th, md, tr, 50, false, 12, scroll)
			want := refWindow(full, 12, scroll)
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("after %d bytes, scroll %d:\ngot %q\nwant %q", i, scroll, got, want)
			}
		}
	}
}

// TestItemCacheInvalidation checks each kind of change that must draw again:
// a width, a theme, an item revision, and expand for thoughts and tool calls.
// The lines it returns must equal a fresh render each time.
func TestItemCacheInvalidation(t *testing.T) {
	th := DefaultTheme()
	tr := chat.New()
	tr.AppendText("**first**")
	tr.AppendThought("hm")
	tr.StartTool("t1", "Read a.txt", "read")
	md := newMDCache()

	agent := tr.Items[0].(*chat.AgentMessage)
	thought := tr.Items[1].(*chat.Thought)
	tool := tr.Items[2].(*chat.ToolCall)
	same := func(what string, got []string, it chat.Item, width int, th Theme, expand bool) {
		t.Helper()
		want := itemLines(th, nil, it, width, expand)
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%s: cached %q, fresh %q", what, got, want)
		}
	}

	a := md.item(th, agent, 40, false)
	same("agent", a, agent, 40, th, false)
	if b := md.item(th, agent, 40, false); &b[0] != &a[0] {
		t.Fatal("an unchanged agent message should come from the cache")
	}
	tr.AppendText(" and *more*")
	same("agent grown", md.item(th, agent, 40, false), agent, 40, th, false)
	same("agent width 17", md.item(th, agent, 17, false), agent, 17, th, false)
	same("agent mono", md.item(MonoTheme(), agent, 17, false), agent, 17, MonoTheme(), false)
	same("agent back to default", md.item(th, agent, 17, false), agent, 17, th, false)

	if got := md.item(th, thought, 40, false); strings.Join(got, "") == "" {
		t.Fatal("collapsed thought rendered nothing")
	}
	same("thought collapsed", md.item(th, thought, 40, false), thought, 40, th, false)
	same("thought expanded", md.item(th, thought, 40, true), thought, 40, th, true)
	tr.AppendThought(" more thinking")
	same("thought grown", md.item(th, thought, 40, true), thought, 40, th, true)

	same("tool collapsed", md.item(th, tool, 40, false), tool, 40, th, false)
	tr.FinishTool("t1", false, "read 12 lines")
	same("tool finished, collapsed", md.item(th, tool, 40, false), tool, 40, th, false)
	same("tool finished, expanded", md.item(th, tool, 40, true), tool, 40, th, true)
	tr.AddDiff("t1", chat.Diff{Path: "a.txt", Old: "x\n", New: "y\n"})
	same("tool diff replaced", md.item(th, tool, 40, true), tool, 40, th, true)
}

// TestAgentStreamMatchesFullRender feeds an agent message to the cache in
// random pieces and checks the cached lines equal a full render after each one.
func TestAgentStreamMatchesFullRender(t *testing.T) {
	th := DefaultTheme()
	md := newMDCache()
	doc := perfMarkdown(8 << 10)
	tr := chat.New()
	for i := 0; i < len(doc); {
		n := 1 + (i*7+3)%23
		tr.AppendText(doc[i:min(i+n, len(doc))])
		i += n
		am := tr.Items[0].(*chat.AgentMessage)
		got := md.item(th, am, 37, false)
		want := mdlite.Render(am.Text, 37, th.Md)
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("after %d bytes: cached %d lines, full %d lines", len(am.Text), len(got), len(want))
		}
	}
}

// TestItemCacheIsPrunedOfOldItems checks that a replaced plan does not stay in
// the cache once the cache is well past the transcript.
func TestItemCacheIsPrunedOfOldItems(t *testing.T) {
	th := DefaultTheme()
	tr := chat.New()
	tr.AppendText("hi")
	md := newMDCache()
	for i := 0; i < 500; i++ {
		tr.Items = append(tr.Items[:1], &chat.Plan{Entries: []chat.PlanEntry{{Content: fmt.Sprint(i)}}})
		md.item(th, tr.Items[1], 30, false)
	}
	transcriptWindow(th, md, tr, 30, false, 5, 0)
	if n := len(md.m); n > 2*len(tr.Items)+64 {
		t.Fatalf("cache holds %d entries for %d items", n, len(tr.Items))
	}
}

// stubEvents is a chatClient whose Events channel the test fills itself.
type stubEvents struct {
	chatClient
	events chan acp.Event
}

func (s *stubEvents) Events() <-chan acp.Event { return s.events }

// TestACPBatchKeepsOrder checks that queued events come out of Next in order,
// as batches, and that the turn end queued after them comes last. The end is
// queued by the client behind the updates, so it is in the same channel.
func TestACPBatchKeepsOrder(t *testing.T) {
	st := &stubEvents{events: make(chan acp.Event, 64)}
	for i := 0; i < 10; i++ {
		st.events <- acp.SessionUpdate{Update: acp.Update{Kind: acp.UpdateAgentMessageChunk, Text: fmt.Sprint(i)}}
	}
	st.events <- acp.TurnEnd{Stop: acp.StopEndTurn}
	be := newACPBackend(st)

	var got []any
	batches := 0
	for {
		ev, ok := be.Next()
		if !ok {
			t.Fatal("stream ended before the turn end")
		}
		items := []any{ev}
		if b, isBatch := ev.(acpBatch); isBatch {
			items = b
			batches++
		}
		got = append(got, items...)
		if _, end := got[len(got)-1].(acpTurnEnd); end {
			break
		}
	}
	if len(got) != 11 {
		t.Fatalf("got %d items, want 10 events and the end", len(got))
	}
	for i := 0; i < 10; i++ {
		su, ok := got[i].(acp.SessionUpdate)
		if !ok || su.Update.Text != fmt.Sprint(i) {
			t.Fatalf("item %d is %#v: order lost", i, got[i])
		}
	}
	if end := got[10].(acpTurnEnd); end.stop != acp.StopEndTurn {
		t.Fatalf("turn end is %#v", end)
	}
	if batches == 0 {
		t.Fatal("ten queued events should come out in a batch")
	}
}

// TestACPBatchIsBounded checks a long burst comes out in batches of at most
// acpBatchMax events.
func TestACPBatchIsBounded(t *testing.T) {
	st := &stubEvents{events: make(chan acp.Event, acpBatchMax*2+5)}
	for i := 0; i < acpBatchMax*2+5; i++ {
		st.events <- acp.SessionUpdate{Update: acp.Update{Kind: acp.UpdateAgentMessageChunk, Text: "x"}}
	}
	be := newACPBackend(st)
	total := 0
	for total < acpBatchMax*2+5 {
		ev, _ := be.Next()
		b, ok := ev.(acpBatch)
		if !ok {
			b = acpBatch{ev}
		}
		if len(b) > acpBatchMax {
			t.Fatalf("batch of %d events, the limit is %d", len(b), acpBatchMax)
		}
		total += len(b)
	}
}

// TestAgentStreamAfterCutMatchesFullRender grows a message past the 4 MiB cut
// with one chunk. The cut replaces the text with a marker and its tail, so the
// cache must draw the new text, not append the tail of it to the old lines.
func TestAgentStreamAfterCutMatchesFullRender(t *testing.T) {
	th := DefaultTheme()
	md := newMDCache()
	tr := chat.New()
	tr.AppendText("hello world")
	am := tr.Items[0].(*chat.AgentMessage)
	md.item(th, am, 37, false)

	const unit = "para line of text with **bold** and `code`.\n\n"
	tr.AppendText(strings.Repeat(unit, (9<<19)/len(unit)))
	if !strings.Contains(am.Text, "earlier bytes dropped]") {
		t.Fatal("the text was not cut")
	}
	got := md.item(th, am, 37, false)
	want := mdlite.Render(stripC1(am.Text), 37, th.Md)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("after the cut: cached %d lines, full render %d lines", len(got), len(want))
	}
	if !strings.Contains(strings.Join(got, "\n"), "earlier bytes dropped") {
		t.Fatal("the cut marker is not drawn")
	}
	for i := 0; i < 100; i++ {
		tr.AppendText("more **text** after the cut\n\n")
	}
	got = md.item(th, am, 37, false)
	want = mdlite.Render(stripC1(am.Text), 37, th.Md)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("after small chunks past the cut: cached %d lines, full render %d lines", len(got), len(want))
	}
}

// thoughtText is about n bytes of reasoning: words, with a line break every
// few words, as a model writes it.
func thoughtText(n int) string {
	words := []string{"checking", "the", "tool", "output", "before", "I", "answer", "with", "a", "short", "summary", "**bold**", "`code`", "and", "`more`"}
	r := rand.New(rand.NewSource(3))
	var b strings.Builder
	for i := 1; b.Len() < n; i++ {
		b.WriteString(words[r.Intn(len(words))])
		if i%12 == 0 {
			b.WriteString("\n")
		} else {
			b.WriteString(" ")
		}
	}
	return b.String()[:n]
}

// TestExpandedThoughtStreamIsIncremental grows an expanded thought to 256 KiB
// in 3000 chunks and draws it after each one. Each draw wraps only what is new,
// so the whole stream stays well under the time bound (not checked under -race).
func TestExpandedThoughtStreamIsIncremental(t *testing.T) {
	th := DefaultTheme()
	md := newMDCache()
	const size, chunks = 256 << 10, 3000
	text := thoughtText(size)
	tr := chat.New()
	tr.AppendThought(text[:size/chunks])
	thought := tr.Items[0].(*chat.Thought)

	start := time.Now()
	for i := 1; i < chunks; i++ {
		tr.AppendThought(text[i*size/chunks : (i+1)*size/chunks])
		md.item(th, thought, 60, true)
	}
	elapsed := time.Since(start)

	got := md.item(th, thought, 60, true)
	want := itemLines(th, nil, thought, 60, true)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("streamed thought: cached %d lines, fresh %d lines", len(got), len(want))
	}
	if !raceBuild && elapsed > 2*time.Second {
		t.Fatalf("%d incremental draws took %v, want under 2s", chunks, elapsed)
	}
}
