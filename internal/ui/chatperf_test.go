//go:build unix

package ui

import (
	"fmt"
	"io"
	"math/rand"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/chat"
)

// The chat stream harness. A fake ACP agent (fakeACP, over the real acp.Client)
// streams one long Markdown reply after a history of exchanges, through the
// real chat pane. The loop below calls Update and then View for every message,
// as Bubble Tea does, and counts both.
//
// Set BEARCUB_CHAT_PERF=1 to run TestChatStreamPerf at full size and log numbers
// (see docs/features/acp-chat.md). The default is a quick run that only checks
// the reply arrives whole.

// perfMarkdown returns n bytes of agent Markdown: headings, paragraphs with
// emphasis, inline code and links, bullet and numbered lists, quotes, rules
// and fenced code blocks. It is ASCII and seeded, so every run streams the
// same text.
func perfMarkdown(n int) string {
	r := rand.New(rand.NewSource(7))
	var b strings.Builder
	for b.Len() < n {
		switch r.Intn(9) {
		case 0:
			fmt.Fprintf(&b, "## Step %d\n\n", r.Intn(1000))
		case 1, 2:
			fmt.Fprintf(&b, "This paragraph has **bold %d**, some _italic_ words, `inline_code()` and a [link %d](https://example.com/%d). It wraps across several lines of the pane so the renderer has to break it.\n\n", r.Intn(99), r.Intn(99), r.Intn(99))
		case 3:
			for i := 0; i < 3+r.Intn(4); i++ {
				fmt.Fprintf(&b, "- item %d with *emphasis* and `code`\n", i)
			}
			b.WriteString("\n")
		case 4:
			for i := 1; i <= 3+r.Intn(3); i++ {
				fmt.Fprintf(&b, "%d. numbered step with a [ref](https://example.com/s%d)\n", i, i)
			}
			b.WriteString("\n")
		case 5:
			b.WriteString("> a quoted note that explains the change in a few words\n\n")
		case 6:
			b.WriteString("```go\nfunc tower(n int) int {\n\treturn n * 2 // a line of code that is long enough to matter\n}\n```\n\n")
		case 7:
			b.WriteString("```sh\nmake test && go vet ./...\n```\n\n")
		default:
			b.WriteString("---\n\n")
		}
	}
	return b.String()[:n]
}

// perfChunks cuts s into exactly n chunks of about equal size. s is ASCII.
func perfChunks(s string, n int) []string {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, s[i*len(s)/n:(i+1)*len(s)/n])
	}
	return out
}

// perfHistory adds exchanges to the transcript before the stream starts: a user
// message and a short agent answer with a little Markdown, so the transcript
// has 2 items per exchange, as a resumed session would.
func perfHistory(c *chatState, exchanges int) {
	for i := 0; i < exchanges; i++ {
		c.t.AddUser(fmt.Sprintf("question %d: how does the ward on the north tower behave when it is cold?", i))
		c.t.AppendText(fmt.Sprintf("It depends on *the mana* (see `ward.go`, line %d).\n\n- the ward holds\n- the tower does not care\n\nSee [the notes](https://example.com/w%d).", i, i))
	}
}

// perfRun is what one streamed reply cost.
type perfRun struct {
	transport        string
	reply            int // bytes of reply
	chunks           int
	wall, cpu        time.Duration
	updates, views   int
	mallocs          uint64
	allocMB          float64
	lines            int // transcript lines at the end, at width iw
	viewEnd, viewMid time.Duration
	viewBefore       time.Duration // View with the history only, before the reply
	iw, ih           int
}

func (r perfRun) String() string {
	return fmt.Sprintf("%s: reply=%dKB chunks=%d wall=%v cpu=%v (%.0f%% of wall) updates=%d views=%d allocs=%d (%.0fMB) | transcript=%d lines at %d cols | View: history only %v, end %v, end scrolled half up %v",
		r.transport, r.reply>>10, r.chunks, r.wall.Round(time.Millisecond), r.cpu.Round(time.Millisecond), 100*r.cpu.Seconds()/r.wall.Seconds(),
		r.updates, r.views, r.mallocs, r.allocMB, r.lines, r.iw, r.viewBefore, r.viewEnd, r.viewMid)
}

// perfTransport is how the fake agent's output reaches the client. "memory" is
// an in-memory pipe: each chunk waits until it is read, so the client sees one
// message at a time. "os pipe" is a real OS pipe, as a child process's stdout
// is: the agent writes ahead and the client finds chunks queued.
type perfTransport struct {
	name string
	mk   func(t *testing.T) func() (io.ReadCloser, io.WriteCloser)
}

var perfTransports = []perfTransport{
	{"memory", func(*testing.T) func() (io.ReadCloser, io.WriteCloser) {
		return func() (io.ReadCloser, io.WriteCloser) { return io.Pipe() }
	}},
	{"os pipe", func(t *testing.T) func() (io.ReadCloser, io.WriteCloser) {
		return func() (io.ReadCloser, io.WriteCloser) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			return r, w
		}
	}},
}

// runChatStream streams reply through a fake agent after history exchanges and
// measures the drain and the View cost.
func runChatStream(t *testing.T, tr perfTransport, history int, reply string, chunks int) perfRun {
	t.Helper()
	f := newFakeACPOn(t, false, tr.mk(t))
	f.stream = perfChunks(reply, chunks)
	d := chatModel(t, f)
	const iw, ih = 118, 40
	d.m = sized(d.m, iw+2, ih+2)
	c := d.m.cur().panes[0].chat
	perfHistory(c, history)

	var r perfRun
	r.transport = tr.name
	r.reply, r.chunks, r.iw, r.ih = len(reply), len(f.stream), iw, ih

	th := d.m.theme
	var ms0, ms1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&ms0)
	cpu0, _ := rusage(nil)
	t0 := time.Now()
	for i := 0; i < 50; i++ {
		_ = d.m.View()
	}
	r.viewBefore = time.Since(t0) / 50

	c.input.SetValue("stream")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	deadline := time.After(30 * time.Minute)
	begin := time.Now()
	// The turn end is queued behind the last chunk, so busy clears only after
	// the whole reply is applied. The check on the text stays as a guard.
	whole := func() bool {
		last, ok := c.t.Items[len(c.t.Items)-1].(*chat.AgentMessage)
		return ok && len(last.Text) == len(reply)
	}
	for c.busy || !c.done || !whole() {
		select {
		case msg := <-d.msgs:
			next, cmd := d.m.Update(msg)
			d.m = next.(Model)
			d.run(cmd)
			r.updates++
			_ = d.m.View()
			r.views++
		case <-deadline:
			t.Fatalf("stream did not finish; view:\n%s", d.m.View())
		}
	}
	r.wall = time.Since(begin)
	cpu1, _ := rusage(nil)
	r.cpu = cpu1 - cpu0
	runtime.ReadMemStats(&ms1)
	r.mallocs = ms1.Mallocs - ms0.Mallocs
	r.allocMB = float64(ms1.TotalAlloc-ms0.TotalAlloc) / (1 << 20)

	last, ok := c.t.Items[len(c.t.Items)-1].(*chat.AgentMessage)
	if !ok || last.Text != reply {
		t.Fatalf("reply did not arrive whole: %d bytes, want %d", len(last.Text), len(reply))
	}
	r.lines = len(renderTranscript(th, nil, c.t, iw, false))

	const n = 200
	t0 = time.Now()
	for i := 0; i < n; i++ {
		_ = d.m.View()
	}
	r.viewEnd = time.Since(t0) / n
	c.scroll = r.lines / 2
	t0 = time.Now()
	for i := 0; i < n; i++ {
		_ = d.m.View()
	}
	r.viewMid = time.Since(t0) / n
	c.scroll = 0
	return r
}

// TestChatStreamDrainsWholeReply is the quick check: a small history and a
// reply of a few KB reach the transcript whole.
func TestChatStreamDrainsWholeReply(t *testing.T) {
	reply := perfMarkdown(20 << 10)
	for _, tr := range perfTransports {
		r := runChatStream(t, tr, 20, reply, 400)
		t.Logf("quick: %s", r)
	}
}

// TestChatStreamPerf is the full measurement: 1000 exchanges (2000 messages) of
// history, then a 200KB reply in 4000 chunks. It runs only with BEARCUB_CHAT_PERF=1.
func TestChatStreamPerf(t *testing.T) {
	if os.Getenv("BEARCUB_CHAT_PERF") == "" {
		t.Skip("set BEARCUB_CHAT_PERF=1 to measure the full stream")
	}
	exchanges := 1000
	if v := os.Getenv("BEARCUB_CHAT_PERF_EXCHANGES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			t.Fatalf("BEARCUB_CHAT_PERF_EXCHANGES=%q is not a count", v)
		}
		exchanges = n
	}
	reply := perfMarkdown(200 << 10)
	for _, tr := range perfTransports {
		r := runChatStream(t, tr, exchanges, reply, 4000)
		t.Logf("full: exchanges=%d %s", exchanges, r)
	}
}
