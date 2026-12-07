//go:build unix

package chat

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/1xxalexx1/bearcub/internal/acp"
)

// chunkText is the i-th 160-byte chunk: a counter, then padding.
func chunkText(i int) string {
	return fmt.Sprintf("%08d:", i) + strings.Repeat("y", 160-10) + "\n"
}

// 20k chunks of 160 bytes must append in linear time. Joining the text on each
// chunk made it quadratic, which took seconds.
func TestAgentTextAppendIsLinear(t *testing.T) {
	tr := New()
	const n = 20000
	chunks := make([]string, n)
	for i := range chunks {
		chunks[i] = chunkText(i)
	}
	limit := 100 * time.Millisecond
	if raceEnabled {
		limit = 2 * time.Second // the race detector is several times slower
	}
	start := time.Now()
	for _, c := range chunks {
		tr.AppendText(c)
	}
	if d := time.Since(start); d > limit {
		t.Fatalf("%d chunks took %s, want under %s", n, d, limit)
	}
	if got := agentText(t, tr.Items, 0); len(got) != n*160 {
		t.Fatalf("text is %d bytes, want %d", len(got), n*160)
	}
}

// Text past the cap keeps the tail and says how many bytes were dropped.
func TestAgentTextIsCappedKeepingTail(t *testing.T) {
	tr := New()
	const n = 6 << 20 / 160 // about 6 MiB in all
	total := 0
	for i := 0; i < n; i++ {
		s := chunkText(i)
		total += len(s)
		tr.AppendText(s)
	}
	got := agentText(t, tr.Items, 0)
	if len(got) > 4<<20 {
		t.Fatalf("text is %d bytes, cap is 4 MiB", len(got))
	}
	if !strings.HasPrefix(got, "[… ") {
		t.Fatalf("text does not start with the dropped marker: %q", got[:40])
	}
	marker := got[:strings.IndexByte(got, '\n')+1]
	var dropped int
	if _, err := fmt.Sscanf(marker, "[… %d earlier bytes dropped]", &dropped); err != nil {
		t.Fatalf("marker %q: %v", marker, err)
	}
	kept := got[len(marker):]
	if dropped+len(kept) != total {
		t.Fatalf("dropped %d + kept %d != %d appended", dropped, len(kept), total)
	}
	if !strings.HasSuffix(got, chunkText(n-1)) {
		t.Fatal("the newest text was not kept")
	}
	if !utf8.ValidString(got) {
		t.Fatal("cut left invalid UTF-8")
	}
}

// Cuts never split a multi-byte rune.
func TestAgentTextCutKeepsRunesWhole(t *testing.T) {
	tr := New()
	chunk := strings.Repeat("é", 1000) // 2 bytes per rune
	for i := 0; i < (5<<20)/len(chunk); i++ {
		tr.AppendText(chunk)
	}
	if got := agentText(t, tr.Items, 0); !utf8.ValidString(got) {
		t.Fatal("cut split a rune")
	}
}

func BenchmarkAgentTextAppend(b *testing.B) {
	chunks := make([]string, 20000)
	for i := range chunks {
		chunks[i] = chunkText(i)
	}
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		tr := New()
		for _, c := range chunks {
			tr.Apply(acp.SessionUpdate{SessionID: "s", Update: acp.Update{Kind: acp.UpdateAgentMessageChunk, Text: c}})
		}
	}
}

// A Dropped marker from the ACP queue shows as an error notice.
func TestDroppedMarkerBecomesErrorNotice(t *testing.T) {
	tr := New()
	tr.Apply(acp.Dropped{Count: 3})
	n, ok := tr.last().(*Notice)
	if !ok || n.Level != Error || !strings.Contains(n.Text, "3 agent events were dropped") {
		t.Fatalf("items = %#v, want an error notice for 3 dropped events", tr.Items)
	}
}
