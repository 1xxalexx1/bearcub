//go:build unix

package acp

import (
	"encoding/json"
	"testing"
)

// TestListSessionsFollowsCursorAndSendsCwd answers two session/list pages.
func TestListSessionsFollowsCursorAndSendsCwd(t *testing.T) {
	ctx := testCtx(t)
	c, fa := newPair(t)
	dir := t.TempDir()
	type result struct {
		list []SessionInfo
		err  error
	}
	done := make(chan result, 1)
	go func() {
		l, err := c.ListSessions(ctx, dir)
		done <- result{l, err}
	}()

	req := fa.recv()
	if req.Method != "session/list" {
		t.Fatalf("method = %q", req.Method)
	}
	var p map[string]any
	if err := json.Unmarshal(req.Params, &p); err != nil {
		t.Fatal(err)
	}
	if p["cwd"] != dir {
		t.Fatalf("cwd = %v, want %s", p["cwd"], dir)
	}
	if _, ok := p["cursor"]; ok {
		t.Fatal("first page must not send a cursor")
	}
	fa.reply(req.ID, map[string]any{
		"sessions":   []map[string]any{{"sessionId": "s-1", "cwd": dir, "title": "first"}},
		"nextCursor": "c2",
	})

	req = fa.recv()
	if err := json.Unmarshal(req.Params, &p); err != nil {
		t.Fatal(err)
	}
	if p["cursor"] != "c2" {
		t.Fatalf("second page cursor = %v", p["cursor"])
	}
	fa.reply(req.ID, map[string]any{
		"sessions": []map[string]any{{"sessionId": "s-2", "cwd": dir, "title": "second", "updatedAt": "2026-11-28T10:00:00Z"}},
	})

	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	if len(r.list) != 2 || r.list[0].SessionID != "s-1" || r.list[1].Title != "second" || r.list[1].UpdatedAt == "" {
		t.Fatalf("bad list: %+v", r.list)
	}
}

func TestListSessionsRejectsRelativeCwd(t *testing.T) {
	c, _ := newPair(t)
	if _, err := c.ListSessions(testCtx(t), "relative/dir"); err == nil {
		t.Fatal("relative cwd must be refused before anything is sent")
	}
}

func TestLoadSessionSendsIDAndCwd(t *testing.T) {
	ctx := testCtx(t)
	c, fa := newPair(t)
	dir := t.TempDir()
	type result struct {
		res LoadSessionResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		r, err := c.LoadSession(ctx, "s-9", dir)
		done <- result{r, err}
	}()

	req := fa.recv()
	if req.Method != "session/load" {
		t.Fatalf("method = %q", req.Method)
	}
	var p struct {
		SessionID  string          `json:"sessionId"`
		Cwd        string          `json:"cwd"`
		MCPServers json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		t.Fatal(err)
	}
	if p.SessionID != "s-9" || p.Cwd != dir || string(p.MCPServers) != "[]" {
		t.Fatalf("bad session/load params: %+v", p)
	}
	fa.reply(req.ID, map[string]any{"modes": map[string]any{"currentModeId": "default", "availableModes": []any{}}})
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.res.Modes == nil || r.res.Modes.CurrentModeID != "default" {
		t.Fatalf("bad result: %+v", r.res)
	}
}

func TestLoadSessionRequiresID(t *testing.T) {
	c, _ := newPair(t)
	if _, err := c.LoadSession(testCtx(t), "", t.TempDir()); err == nil {
		t.Fatal("empty session id must be refused")
	}
}

func TestInitializeAdvertisesSessionList(t *testing.T) {
	ctx := testCtx(t)
	c, fa := newPair(t)
	done := make(chan InitializeResult, 1)
	go func() {
		r, _ := c.Initialize(ctx)
		done <- r
	}()
	req := fa.recv()
	fa.reply(req.ID, map[string]any{
		"protocolVersion": ProtocolVersion,
		"agentCapabilities": map[string]any{
			"loadSession":         true,
			"sessionCapabilities": map[string]any{"list": map[string]any{}, "resume": map[string]any{}},
		},
	})
	r := <-done
	if !r.AgentCapabilities.LoadSession || !CanListSessions(r) {
		t.Fatalf("capabilities not read: %+v", r.AgentCapabilities)
	}

	c2, fa2 := newPair(t)
	go func() {
		r, _ := c2.Initialize(ctx)
		done <- r
	}()
	req = fa2.recv()
	fa2.reply(req.ID, map[string]any{"protocolVersion": ProtocolVersion, "agentCapabilities": map[string]any{}})
	if r := <-done; CanListSessions(r) {
		t.Fatal("no sessionCapabilities.list must not count as list support")
	}
}
