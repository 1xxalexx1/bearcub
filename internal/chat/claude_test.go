//go:build unix

package chat

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/claudejson"
)

func TestToolTitleSummarisesInput(t *testing.T) {
	cases := []struct {
		name, input, want string
	}{
		{"Bash", `{"command":"go test   ./...\n"}`, "Bash: go test ./..."},
		{"Edit", `{"file_path":"internal/x.go","old_string":"a","new_string":"b"}`, "Edit: internal/x.go"},
		{"Grep", `{"pattern":"TODO"}`, "Grep: TODO"},
		{"Frobnicate", `{"x":1}`, "Frobnicate"},
		{"Bash", `{"command":""}`, "Bash"},
		{"Bash", `not json`, "Bash"},
	}
	for _, c := range cases {
		if got := ToolTitle(c.name, json.RawMessage(c.input)); got != c.want {
			t.Errorf("ToolTitle(%s, %s) = %q, want %q", c.name, c.input, got, c.want)
		}
	}
}

func TestToolTitleTruncatesLongCommand(t *testing.T) {
	long := strings.Repeat("x", 300)
	got := ToolTitle("Bash", json.RawMessage(`{"command":"`+long+`"}`))
	if n := len([]rune(got)); n > len("Bash: ")+maxTitleRunes+1 {
		t.Fatalf("title has %d runes, want at most %d", n, len("Bash: ")+maxTitleRunes+1)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated title %q has no ellipsis", got)
	}
}

func TestApplyClaudeTextThinkingAndTools(t *testing.T) {
	tr := New()
	tr.ApplyClaude(claudejson.Init{PermissionMode: "acceptEdits"})
	if tr.Mode != "acceptEdits" {
		t.Fatalf("mode = %q", tr.Mode)
	}
	tr.ApplyClaude(claudejson.TextDelta{Text: "he"})
	tr.ApplyClaude(claudejson.TextDelta{Text: "llo"})
	tr.ApplyClaude(claudejson.Thinking{Text: "hmm"})
	tr.ApplyClaude(claudejson.ToolUse{ID: "t1", Name: "Bash", Input: json.RawMessage(`{"command":"ls"}`)})
	tr.ApplyClaude(claudejson.ToolResult{ToolUseID: "t1", Content: "a.go"})
	tr.ApplyClaude(claudejson.ToolUse{ID: "t2", Name: "Bash", Input: json.RawMessage(`{"command":"false"}`)})
	tr.ApplyClaude(claudejson.ToolResult{ToolUseID: "t2", IsError: true, Content: "exit 1"})

	if len(tr.Items) != 4 {
		t.Fatalf("items = %d, want 4: %#v", len(tr.Items), tr.Items)
	}
	if m, ok := tr.Items[0].(*AgentMessage); !ok || m.Text != "hello" {
		t.Errorf("item 0 = %#v, want agent text hello", tr.Items[0])
	}
	if th, ok := tr.Items[1].(*Thought); !ok || th.Text != "hmm" {
		t.Errorf("item 1 = %#v, want thought", tr.Items[1])
	}
	c1, ok := tr.Items[2].(*ToolCall)
	if !ok || c1.Title != "Bash: ls" || c1.Status != "completed" || c1.Text != "a.go" {
		t.Errorf("tool 1 = %#v", tr.Items[2])
	}
	c2, ok := tr.Items[3].(*ToolCall)
	if !ok || c2.Status != "failed" || c2.Text != "exit 1" {
		t.Errorf("tool 2 = %#v", tr.Items[3])
	}
}

func TestApplyClaudeStartedToolIsInProgress(t *testing.T) {
	tr := New()
	tr.ApplyClaude(claudejson.ToolUse{ID: "t1", Name: "Read", Input: json.RawMessage(`{"file_path":"a.go"}`)})
	c := tr.Items[0].(*ToolCall)
	if c.Status != "in_progress" || c.Title != "Read: a.go" {
		t.Fatalf("tool = %#v", c)
	}
}

func TestApplyClaudeEditBecomesDiff(t *testing.T) {
	tr := New()
	tr.ApplyClaude(claudejson.ToolUse{ID: "e1", Name: "Edit",
		Input: json.RawMessage(`{"file_path":"x.go","old_string":"a\nb","new_string":"a\nc"}`)})
	c := tr.Items[0].(*ToolCall)
	if len(c.Diffs) != 1 || c.Diffs[0].Path != "x.go" || c.Diffs[0].Old != "a\nb" || c.Diffs[0].New != "a\nc" {
		t.Fatalf("diffs = %#v", c.Diffs)
	}
}

func TestApplyClaudeIgnoresResultAndRaw(t *testing.T) {
	tr := New()
	tr.ApplyClaude(claudejson.Result{Subtype: "success"})
	tr.ApplyClaude(claudejson.Raw{Type: "x"})
	if len(tr.Items) != 0 {
		t.Fatalf("items = %#v, want none", tr.Items)
	}
}
