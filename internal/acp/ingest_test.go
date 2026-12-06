//go:build unix

package acp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// probe is an agent-supplied label with an OSC 52 clipboard write, a bell and a line break.
const probe = "evil\x1b]52;c;ZXZpbA==\x07\nrow"

func assertClean(t *testing.T, where, s string) {
	t.Helper()
	if strings.ContainsAny(s, "\x1b\x07\n\r") {
		t.Fatalf("%s: control characters survived: %q", where, s)
	}
}

func TestInitializeTitleIsSanitized(t *testing.T) {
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
		"agentInfo":       map[string]any{"name": probe, "title": probe, "version": probe},
	})
	r := <-done
	assertClean(t, "agentInfo.title", r.AgentInfo.Title)
	assertClean(t, "agentInfo.name", r.AgentInfo.Name)
	assertClean(t, "agentInfo.version", r.AgentInfo.Version)
}

func TestNewSessionModeNamesAreSanitized(t *testing.T) {
	ctx := testCtx(t)
	c, fa := newPair(t)
	done := make(chan NewSessionResult, 1)
	go func() {
		r, _ := c.NewSession(ctx, t.TempDir())
		done <- r
	}()
	req := fa.recv()
	fa.reply(req.ID, map[string]any{
		"sessionId": "s-1",
		"modes": map[string]any{
			"currentModeId":  "ask",
			"availableModes": []map[string]any{{"id": "ask", "name": probe, "description": probe}},
		},
	})
	r := <-done
	if r.Modes == nil {
		t.Fatal("no modes")
	}
	assertClean(t, "mode name", r.Modes.AvailableModes[0].Name)
	assertClean(t, "mode description", r.Modes.AvailableModes[0].Description)
	if r.Modes.AvailableModes[0].ID != "ask" {
		t.Fatal("mode ID must stay as the agent sent it")
	}
}

func TestListSessionsTitleIsSanitizedAndCwdFiltered(t *testing.T) {
	ctx := testCtx(t)
	c, fa := newPair(t)
	dir := t.TempDir()
	other := t.TempDir()
	done := make(chan []SessionInfo, 1)
	go func() {
		l, _ := c.ListSessions(ctx, dir)
		done <- l
	}()
	req := fa.recv()
	fa.reply(req.ID, map[string]any{"sessions": []map[string]any{
		{"sessionId": "mine", "cwd": dir, "title": probe},
		{"sessionId": "theirs", "cwd": other, "title": "elsewhere"},
		{"sessionId": "nocwd", "title": "no cwd reported"},
	}})
	l := <-done
	if len(l) != 2 {
		t.Fatalf("got %d sessions, want 2 (other cwd dropped): %+v", len(l), l)
	}
	for _, s := range l {
		if s.SessionID == "theirs" {
			t.Fatal("session from another cwd was kept")
		}
	}
	assertClean(t, "session title", l[0].Title)
}

func TestUpdateFieldsAreSanitized(t *testing.T) {
	raws := map[string]string{
		"tool_call": `{"sessionUpdate":"tool_call","toolCallId":"t1","title":` + jsonString(probe) + `,"kind":` + jsonString(probe) + `,"status":"pending"}`,
		"plan":      `{"sessionUpdate":"plan","entries":[{"content":` + jsonString(probe) + `,"priority":"high","status":"pending"}]}`,
		"commands":  `{"sessionUpdate":"available_commands_update","availableCommands":[{"name":` + jsonString(probe) + `,"description":` + jsonString(probe) + `}]}`,
		"mode":      `{"sessionUpdate":"current_mode_update","currentModeId":` + jsonString(probe) + `}`,
	}
	for name, raw := range raws {
		u := parseUpdate(json.RawMessage(raw))
		switch {
		case u.ToolCall != nil:
			assertClean(t, name+" title", u.ToolCall.Title)
			assertClean(t, name+" kind", u.ToolCall.Kind)
		case u.Plan != nil:
			assertClean(t, name, u.Plan[0].Content)
		case u.AvailableCommands != nil:
			assertClean(t, name+" name", u.AvailableCommands[0].Name)
			assertClean(t, name+" description", u.AvailableCommands[0].Description)
		case u.ModeID != "":
			assertClean(t, name, u.ModeID)
		default:
			t.Fatalf("%s: no typed field", name)
		}
	}
}

func TestPermissionBoxFieldsAreSanitized(t *testing.T) {
	ctx := testCtx(t)
	c, fa := newPair(t)
	_ = ctx
	fa.request(rawID(42), "session/request_permission", map[string]any{
		"sessionId": "s-1",
		"toolCall":  map[string]any{"toolCallId": "t1", "title": probe, "kind": probe},
		"options":   []map[string]any{{"optionId": "allow", "name": probe, "kind": "allow_once"}},
	})
	pr, ok := nextEvent(t, c).(PermissionRequest)
	if !ok {
		t.Fatal("not a permission request")
	}
	assertClean(t, "tool title", pr.ToolCall.Title)
	assertClean(t, "tool kind", pr.ToolCall.Kind)
	assertClean(t, "option name", pr.Options[0].Name)
	if pr.Options[0].ID != "allow" {
		t.Fatal("option ID must stay as the agent sent it")
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// A tab directory reached through a symlink matches the resolved path the
// agent reports, and an unrelated directory is still filtered out.
func TestCleanSessionsMatchesThroughSymlink(t *testing.T) {
	real := t.TempDir()
	resolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "tab")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	other := t.TempDir()
	list := []SessionInfo{
		{SessionID: "s-1", Cwd: resolved, Title: "here"},
		{SessionID: "s-2", Cwd: other, Title: "elsewhere"},
	}
	got := cleanSessions(list, link)
	if len(got) != 1 || got[0].SessionID != "s-1" {
		t.Fatalf("cleanSessions through symlink = %+v, want only s-1", got)
	}
}
