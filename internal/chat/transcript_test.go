//go:build unix

package chat

import (
	"encoding/json"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/acp"
)

func upd(u acp.Update) acp.SessionUpdate {
	return acp.SessionUpdate{SessionID: "s1", Update: u}
}

func chunk(kind, text string) acp.SessionUpdate {
	return upd(acp.Update{Kind: kind, Text: text})
}

func agentText(t *testing.T, items []Item, i int) string {
	t.Helper()
	m, ok := items[i].(*AgentMessage)
	if !ok {
		t.Fatalf("item %d is %T, want *AgentMessage", i, items[i])
	}
	return m.Text
}

func TestAgentChunksAccumulateIntoOneMessage(t *testing.T) {
	tr := New()
	tr.Apply(chunk(acp.UpdateAgentMessageChunk, "pon"))
	tr.Apply(chunk(acp.UpdateAgentMessageChunk, "g"))
	if len(tr.Items) != 1 || agentText(t, tr.Items, 0) != "pong" {
		t.Fatalf("items = %#v, want one AgentMessage pong", tr.Items)
	}
}

func TestEmptyChunkCreatesNothing(t *testing.T) {
	tr := New()
	tr.Apply(chunk(acp.UpdateAgentMessageChunk, ""))
	tr.Apply(chunk(acp.UpdateAgentThoughtChunk, ""))
	if len(tr.Items) != 0 {
		t.Fatalf("items = %d, want 0", len(tr.Items))
	}
}

func TestOtherItemEndsAgentMessageRun(t *testing.T) {
	tr := New()
	tr.Apply(chunk(acp.UpdateAgentMessageChunk, "one"))
	tr.Apply(chunk(acp.UpdateAgentThoughtChunk, "hmm"))
	tr.Apply(chunk(acp.UpdateAgentMessageChunk, "two"))
	if len(tr.Items) != 3 {
		t.Fatalf("items = %d, want 3", len(tr.Items))
	}
	if agentText(t, tr.Items, 0) != "one" || agentText(t, tr.Items, 2) != "two" {
		t.Fatalf("messages not kept apart: %#v", tr.Items)
	}
}

func TestThoughtChunksAccumulate(t *testing.T) {
	tr := New()
	tr.Apply(chunk(acp.UpdateAgentThoughtChunk, "let me "))
	tr.Apply(chunk(acp.UpdateAgentThoughtChunk, "think"))
	th, ok := tr.Items[0].(*Thought)
	if len(tr.Items) != 1 || !ok || th.Text != "let me think" {
		t.Fatalf("items = %#v, want one Thought", tr.Items)
	}
}

func TestUserChunkIsEchoIgnored(t *testing.T) {
	tr := New()
	tr.AddUser("hi")
	tr.Apply(chunk(acp.UpdateUserMessageChunk, "hi"))
	tr.Apply(chunk(acp.UpdateAgentMessageChunk, "yo"))
	tr.Apply(chunk(acp.UpdateUserMessageChunk, "hi"))
	if len(tr.Items) != 2 {
		t.Fatalf("items = %d, want user + agent only", len(tr.Items))
	}
	if u := tr.Items[0].(*UserMessage); u.Text != "hi" {
		t.Fatalf("user text = %q, want hi (echo must not be appended)", u.Text)
	}
}

func TestToolCallThenUpdatesMergeByID(t *testing.T) {
	tr := New()
	tr.Apply(upd(acp.Update{Kind: acp.UpdateToolCall, ToolCall: &acp.ToolCall{
		ID: "t1", Title: "Read file", Kind: "read", Status: "pending",
	}}))
	tr.Apply(upd(acp.Update{Kind: acp.UpdateToolCallUpdate, ToolCall: &acp.ToolCall{
		ID: "t1", Status: "in_progress",
	}}))
	tr.Apply(upd(acp.Update{Kind: acp.UpdateToolCallUpdate, ToolCall: &acp.ToolCall{
		ID: "t1", Status: "completed",
		Content: []acp.ToolContent{{Type: "content", Text: "42 lines"}},
	}}))
	if len(tr.Items) != 1 {
		t.Fatalf("items = %d, want 1 merged ToolCall", len(tr.Items))
	}
	c := tr.Items[0].(*ToolCall)
	if c.ID != "t1" || c.Title != "Read file" || c.Kind != "read" {
		t.Errorf("title/kind lost in merge: %+v", c)
	}
	if c.Status != "completed" {
		t.Errorf("status = %q, want completed", c.Status)
	}
	if c.Text != "42 lines" {
		t.Errorf("text = %q, want '42 lines'", c.Text)
	}
}

func TestToolCallUpdateWithoutStatusKeepsStatus(t *testing.T) {
	tr := New()
	tr.Apply(upd(acp.Update{Kind: acp.UpdateToolCall, ToolCall: &acp.ToolCall{ID: "t", Title: "x", Status: "in_progress"}}))
	tr.Apply(upd(acp.Update{Kind: acp.UpdateToolCallUpdate, ToolCall: &acp.ToolCall{ID: "t", Title: "y"}}))
	c := tr.Items[0].(*ToolCall)
	if c.Status != "in_progress" || c.Title != "y" {
		t.Fatalf("got status %q title %q, want in_progress and y", c.Status, c.Title)
	}
}

func TestToolCallDefaultsToPending(t *testing.T) {
	tr := New()
	tr.Apply(upd(acp.Update{Kind: acp.UpdateToolCall, ToolCall: &acp.ToolCall{ID: "t", Title: "x"}}))
	if c := tr.Items[0].(*ToolCall); c.Status != "pending" {
		t.Fatalf("status = %q, want pending", c.Status)
	}
}

func TestToolCallUpdateForUnknownIDCreatesCall(t *testing.T) {
	tr := New()
	tr.Apply(upd(acp.Update{Kind: acp.UpdateToolCallUpdate, ToolCall: &acp.ToolCall{ID: "late", Status: "failed"}}))
	if len(tr.Items) != 1 || tr.Items[0].(*ToolCall).Status != "failed" {
		t.Fatalf("items = %#v, want one failed ToolCall", tr.Items)
	}
}

func TestDiffContentFromJSON(t *testing.T) {
	// The diff shape comes from the wire, so go through ToolContent's JSON parser.
	var content []acp.ToolContent
	raw := `[{"type":"diff","path":"/w/a.go","oldText":"x := 1\n","newText":"x := 2\n"},
	         {"type":"content","content":{"type":"text","text":"done"}}]`
	if err := json.Unmarshal([]byte(raw), &content); err != nil {
		t.Fatal(err)
	}
	tr := New()
	tr.Apply(upd(acp.Update{Kind: acp.UpdateToolCallUpdate, ToolCall: &acp.ToolCall{ID: "e1", Status: "completed", Content: content}}))
	c := tr.Items[0].(*ToolCall)
	if len(c.Diffs) != 1 {
		t.Fatalf("diffs = %d, want 1", len(c.Diffs))
	}
	want := Diff{Path: "/w/a.go", Old: "x := 1\n", New: "x := 2\n"}
	if c.Diffs[0] != want {
		t.Errorf("diff = %+v, want %+v", c.Diffs[0], want)
	}
	if c.Text != "done" {
		t.Errorf("text = %q, want done", c.Text)
	}
}

func TestLaterContentReplacesDiffs(t *testing.T) {
	tr := New()
	tr.Apply(upd(acp.Update{Kind: acp.UpdateToolCall, ToolCall: &acp.ToolCall{ID: "d", Content: []acp.ToolContent{{Type: "diff", Path: "a", NewText: "1"}}}}))
	tr.Apply(upd(acp.Update{Kind: acp.UpdateToolCallUpdate, ToolCall: &acp.ToolCall{ID: "d", Content: []acp.ToolContent{{Type: "diff", Path: "b", NewText: "2"}}}}))
	c := tr.Items[0].(*ToolCall)
	if len(c.Diffs) != 1 || c.Diffs[0].Path != "b" {
		t.Fatalf("diffs = %+v, want only the newer one", c.Diffs)
	}
}

func TestPlanReplacesInPlace(t *testing.T) {
	tr := New()
	tr.Apply(upd(acp.Update{Kind: acp.UpdatePlan, Plan: []acp.PlanEntry{{Content: "a", Status: "pending"}}}))
	tr.Apply(chunk(acp.UpdateAgentMessageChunk, "working"))
	tr.Apply(upd(acp.Update{Kind: acp.UpdatePlan, Plan: []acp.PlanEntry{
		{Content: "a", Status: "completed"}, {Content: "b", Status: "in_progress"},
	}}))
	if len(tr.Items) != 2 {
		t.Fatalf("items = %d, want 2 (plan, message)", len(tr.Items))
	}
	p := tr.Items[0].(*Plan)
	if len(p.Entries) != 2 || p.Entries[0].Status != "completed" || p.Entries[1].Content != "b" {
		t.Fatalf("plan = %+v", p.Entries)
	}
}

func TestModeChangeSetsModeAndNotices(t *testing.T) {
	tr := New()
	tr.Apply(upd(acp.Update{Kind: acp.UpdateCurrentMode, ModeID: "auto-approve"}))
	if tr.Mode != "auto-approve" {
		t.Fatalf("mode = %q", tr.Mode)
	}
	n, ok := tr.Items[0].(*Notice)
	if !ok || n.Level != Info || n.Text != "mode: auto-approve" {
		t.Fatalf("items = %#v, want an info notice", tr.Items)
	}
}

func TestConfigOptionModeUpdateSetsMode(t *testing.T) {
	tr := New()
	tr.Apply(upd(acp.Update{Kind: configOptionUpdate, Raw: json.RawMessage(`{"sessionUpdate":"config_option_update","configOptions":[
		{"id":"model","category":"model","currentValue":"devstral"},
		{"id":"mode","category":"mode","currentValue":"accept-edits"}]}`)}))
	if tr.Mode != "accept-edits" {
		t.Fatalf("mode = %q, want accept-edits", tr.Mode)
	}
	// The same mode again (for example after set_mode succeeded) adds nothing.
	tr.SetMode("accept-edits")
	tr.Apply(upd(acp.Update{Kind: acp.UpdateCurrentMode, ModeID: "accept-edits"}))
	if len(tr.Items) != 1 {
		t.Fatalf("items = %d, want one mode notice", len(tr.Items))
	}
}

func TestUsageUpdateKeepsLatestNumbers(t *testing.T) {
	tr := New()
	tr.Apply(upd(acp.Update{Kind: "usage_update", Raw: json.RawMessage(`{"sessionUpdate":"usage_update","used":100,"size":1000}`)}))
	tr.Apply(upd(acp.Update{Kind: "usage_update", Raw: json.RawMessage(`{"sessionUpdate":"usage_update","used":250,"size":1000,"cost":{"amount":0.1}}`)}))
	if tr.Usage != (Usage{Used: 250, Size: 1000, Known: true}) {
		t.Fatalf("usage = %+v", tr.Usage)
	}
	if len(tr.Items) != 0 {
		t.Fatalf("usage must not add items, got %d", len(tr.Items))
	}
}

func TestUnknownKindsAndNonUpdatesAreIgnored(t *testing.T) {
	tr := New()
	tr.Apply(upd(acp.Update{Kind: "something_new", Raw: json.RawMessage(`{}`)}))
	tr.Apply(upd(acp.Update{Kind: acp.UpdateAvailableCommands}))
	tr.Apply(acp.Notification{Method: "x"})
	tr.Apply(nil)
	if len(tr.Items) != 0 || tr.Usage.Known || tr.Mode != "" {
		t.Fatalf("unknown input changed the transcript: %+v", tr)
	}
}

func TestAddNotice(t *testing.T) {
	tr := New()
	tr.AddNotice(Error, "boom")
	n := tr.Items[0].(*Notice)
	if n.Level != Error || n.Text != "boom" {
		t.Fatalf("notice = %+v", n)
	}
}
