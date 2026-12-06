//go:build unix

package acp

import (
	"encoding/json"
	"testing"
)

// promptRoundTrip sends blocks through PromptBlocks and returns the prompt array the agent received.
func promptRoundTrip(t *testing.T, blocks []ContentBlock) []map[string]any {
	t.Helper()
	c, fa := newPair(t)
	ctx := testCtx(t)
	done := make(chan error, 1)
	go func() {
		stop, err := c.PromptBlocks(ctx, "sess-1", blocks)
		if err == nil && stop != StopEndTurn {
			err = errStop(stop)
		}
		done <- err
	}()
	req := fa.recv()
	if req.Method != "session/prompt" {
		t.Fatalf("method = %q, want session/prompt", req.Method)
	}
	fa.reply(req.ID, map[string]any{"stopReason": "end_turn"})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var p struct {
		SessionID string           `json:"sessionId"`
		Prompt    []map[string]any `json:"prompt"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		t.Fatal(err)
	}
	if p.SessionID != "sess-1" {
		t.Fatalf("sessionId = %q", p.SessionID)
	}
	return p.Prompt
}

type errStop StopReason

func (e errStop) Error() string { return "stop reason " + string(e) }

func TestPromptBlocksWireShapes(t *testing.T) {
	got := promptRoundTrip(t, []ContentBlock{
		TextBlock("look at @a.go"),
		EmbeddedResourceBlock("file:///w/a.go", "text/x-go", "package a\n"),
		ResourceLinkBlock("file:///w/b.md", "b.md", "text/markdown"),
		ResourceLinkBlock("file:///w/c.bin", "c.bin", ""),
	})
	if len(got) != 4 {
		t.Fatalf("blocks = %d, want 4: %v", len(got), got)
	}
	if got[0]["type"] != "text" || got[0]["text"] != "look at @a.go" {
		t.Errorf("text block = %v", got[0])
	}
	res, ok := got[1]["resource"].(map[string]any)
	if got[1]["type"] != "resource" || !ok {
		t.Fatalf("embedded block = %v", got[1])
	}
	if res["uri"] != "file:///w/a.go" || res["mimeType"] != "text/x-go" || res["text"] != "package a\n" {
		t.Errorf("embedded resource = %v", res)
	}
	if got[2]["type"] != "resource_link" || got[2]["uri"] != "file:///w/b.md" || got[2]["name"] != "b.md" || got[2]["mimeType"] != "text/markdown" {
		t.Errorf("resource_link = %v", got[2])
	}
	if _, has := got[3]["mimeType"]; has {
		t.Errorf("empty mimeType must be left out: %v", got[3])
	}
}

// The text convenience sends exactly one text block, as before.
func TestPromptTextConvenienceSendsOneTextBlock(t *testing.T) {
	c, fa := newPair(t)
	ctx := testCtx(t)
	done := make(chan error, 1)
	go func() {
		_, err := c.Prompt(ctx, "sess-1", "hello")
		done <- err
	}()
	req := fa.recv()
	fa.reply(req.ID, map[string]any{"stopReason": "end_turn"})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var p struct {
		Prompt []map[string]any `json:"prompt"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Prompt) != 1 || p.Prompt[0]["type"] != "text" || p.Prompt[0]["text"] != "hello" {
		t.Fatalf("prompt = %v", p.Prompt)
	}
}

func TestContentBlockUnknownTypeIsAnError(t *testing.T) {
	if _, err := json.Marshal(ContentBlock{Type: "image"}); err == nil {
		t.Fatal("unknown block type marshalled without error")
	}
}
