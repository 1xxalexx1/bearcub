//go:build unix

package acp

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestInitializeRoundTrip(t *testing.T) {
	ctx := testCtx(t)
	c, fa := newPair(t)
	type result struct {
		res InitializeResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		r, err := c.Initialize(ctx)
		done <- result{r, err}
	}()

	req := fa.recv()
	if req.Method != "initialize" {
		t.Fatalf("method = %q", req.Method)
	}
	var p struct {
		ProtocolVersion    int `json:"protocolVersion"`
		ClientCapabilities struct {
			FS       struct{ ReadTextFile, WriteTextFile bool } `json:"fs"`
			Terminal bool                                       `json:"terminal"`
		} `json:"clientCapabilities"`
		ClientInfo struct {
			Name string `json:"name"`
		} `json:"clientInfo"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		t.Fatal(err)
	}
	if p.ProtocolVersion != 1 || p.ClientInfo.Name != "bearcub" || p.ClientCapabilities.Terminal ||
		p.ClientCapabilities.FS.ReadTextFile || p.ClientCapabilities.FS.WriteTextFile {
		t.Fatalf("bad initialize params: %+v", p)
	}

	fa.reply(req.ID, map[string]any{
		"protocolVersion":   1,
		"agentCapabilities": map[string]any{"loadSession": true, "promptCapabilities": map[string]any{"image": true}},
		"authMethods":       []map[string]any{{"id": "browser-auth", "name": "Sign in"}},
		"agentInfo":         map[string]any{"name": "@mistralai/mistral-vibe", "title": "Mistral Vibe", "version": "3.1.3"},
	})
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !r.res.AgentCapabilities.LoadSession || !r.res.AgentCapabilities.PromptCapabilities.Image ||
		r.res.AgentInfo.Version != "3.1.3" || r.res.AuthMethods[0].ID != "browser-auth" {
		t.Fatalf("bad result: %+v", r.res)
	}
}

func TestInitializeRejectsOtherProtocolVersion(t *testing.T) {
	ctx := testCtx(t)
	c, fa := newPair(t)
	errc := make(chan error, 1)
	go func() {
		_, err := c.Initialize(ctx)
		errc <- err
	}()
	req := fa.recv()
	fa.reply(req.ID, map[string]any{"protocolVersion": 2})
	if err := <-errc; err == nil {
		t.Fatal("expected error for protocol version 2")
	}
}

func TestNewSessionReturnsSessionID(t *testing.T) {
	ctx := testCtx(t)
	c, fa := newPair(t)
	type result struct {
		res NewSessionResult
		err error
	}
	done := make(chan result, 1)
	dir := t.TempDir()
	go func() {
		r, err := c.NewSession(ctx, dir)
		done <- result{r, err}
	}()

	req := fa.recv()
	if req.Method != "session/new" {
		t.Fatalf("method = %q", req.Method)
	}
	var p struct {
		Cwd        string          `json:"cwd"`
		MCPServers json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		t.Fatal(err)
	}
	if p.Cwd != dir || string(p.MCPServers) != "[]" {
		t.Fatalf("bad session/new params: cwd=%q mcpServers=%s", p.Cwd, p.MCPServers)
	}
	fa.reply(req.ID, map[string]any{
		"sessionId": "sess-42",
		"modes": map[string]any{
			"currentModeId":  "smart-approve",
			"availableModes": []map[string]any{{"id": "ask", "name": "Ask"}},
		},
	})
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.res.SessionID != "sess-42" || r.res.Modes == nil || r.res.Modes.CurrentModeID != "smart-approve" {
		t.Fatalf("bad result: %+v", r.res)
	}
}

func TestNewSessionRejectsRelativeCwd(t *testing.T) {
	c, _ := newPair(t)
	if _, err := c.NewSession(testCtx(t), "relative/dir"); err == nil {
		t.Fatal("expected error for relative cwd")
	}
}

func TestAuthRequiredErrorIsSurfacedWithLoginHint(t *testing.T) {
	ctx := testCtx(t)
	c, fa := newPair(t)
	errc := make(chan error, 1)
	go func() {
		_, err := c.NewSession(ctx, t.TempDir())
		errc <- err
	}()
	req := fa.recv()
	fa.replyError(req.ID, -32000, "Authentication required: auth_required")
	err := <-errc
	if err == nil || !strings.Contains(err.Error(), "vendor CLI") {
		t.Fatalf("err = %v, want login hint", err)
	}
}

func TestCancelSendsNotification(t *testing.T) {
	c, fa := newPair(t)
	if err := c.Cancel("sess-9"); err != nil {
		t.Fatal(err)
	}
	m := fa.recv()
	if m.Method != "session/cancel" || m.ID != nil {
		t.Fatalf("got method=%q id=%s, want notification", m.Method, m.ID)
	}
	var p struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(m.Params, &p)
	if p.SessionID != "sess-9" {
		t.Fatalf("sessionId = %q", p.SessionID)
	}
}

func TestStderrIsCapturedAndProcessExitIsDetected(t *testing.T) {
	c, err := Start(context.Background(), "/bin/sh", []string{"-c", "echo boom-from-child >&2; exit 3"}, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("reader did not finish after child exit")
	}
	// Done is stdout only; the stderr copy finishes when the process is waited for.
	select {
	case <-c.waitDone:
	case <-time.After(5 * time.Second):
		t.Fatal("child was not reaped")
	}
	if !strings.Contains(c.Stderr(), "boom-from-child") {
		t.Fatalf("stderr = %q", c.Stderr())
	}
}

func TestCloseKillsStuckProcess(t *testing.T) {
	c, err := Start(context.Background(), "/bin/sh", []string{"-c", "sleep 30"}, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	c.Close()
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("Close took %s, want under 5s", d)
	}
	c.Close() // second call must be harmless
	select {
	case <-c.Done():
	case <-time.After(time.Second):
		t.Fatal("reader still running after Close")
	}
}

// TestSmokeVibeACP runs the real vibe-acp. It does not call the model: no Prompt.
func TestSmokeVibeACP(t *testing.T) {
	if os.Getenv("BEARCUB_ACP_SMOKE") != "1" {
		t.Skip("set BEARCUB_ACP_SMOKE=1 to run against the installed vibe-acp")
	}
	path, err := exec.LookPath("vibe-acp")
	if err != nil {
		t.Fatalf("vibe-acp not on PATH: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dir := t.TempDir()
	c, err := Start(ctx, path, nil, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Initialize(ctx); err != nil {
		t.Fatalf("initialize: %v; stderr: %s", err, c.Stderr())
	}
	sess, err := c.NewSession(ctx, dir)
	if err != nil {
		t.Fatalf("session/new: %v; stderr: %s", err, c.Stderr())
	}
	if sess.SessionID == "" {
		t.Fatal("empty sessionId")
	}
	t.Logf("sessionId received (%d chars)", len(sess.SessionID))
}

// TestStdoutDrainedAfterChildExit is the regression test for lost trailing
// lines. The child writes 3000 notifications and exits at once. With
// cmd.StdoutPipe, cmd.Wait closed the read end while readLoop was still
// draining: 52 of 60 runs lost 38 to 289 lines. Ten runs catch that reliably
// and keep the test fast under -race (about 4s).
func TestStdoutDrainedAfterChildExit(t *testing.T) {
	const lines = 3000
	const runs = 10
	script := `i=0; while [ $i -lt 3000 ]; do echo '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"x"}}}}'; i=$((i+1)); done`
	for run := 0; run < runs; run++ {
		c, err := Start(context.Background(), "/bin/sh", []string{"-c", script}, t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		timeout := time.After(10 * time.Second)
	drain:
		for {
			select {
			case _, ok := <-c.Events():
				if !ok {
					break drain
				}
				got++
			case <-timeout:
				break drain
			}
		}
		c.Close()
		if got != lines {
			t.Fatalf("run %d: got %d of %d lines after child exit", run, got, lines)
		}
	}
}
