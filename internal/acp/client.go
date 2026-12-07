//go:build unix

package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// ProtocolVersion is the ACP protocol version this client speaks.
const ProtocolVersion = 1

// ClientName and ClientVersion are sent in initialize.clientInfo.
const ClientName = "bearcub"

// ClientVersion can be set by main before Initialize.
var ClientVersion = "dev"

const (
	stderrTailBytes = 64 << 10
	closeGrace      = 2 * time.Second
	killGrace       = 2 * time.Second
	// drainGrace is how long the pipes may stay open after the child has
	// exited. A grandchild that inherited them can keep them open forever.
	drainGrace = time.Second
)

// errAgentExited is the cause of a turn or call that the agent's exit cut off
// while a grandchild still held its stdout open.
var errAgentExited = errors.New("agent exited")

// ErrAuthRequired is returned when the agent refuses to work until the user logs in.
// bearcub never performs login itself (ToS rule 5).
var ErrAuthRequired = errors.New("acp: agent needs login: run the vendor CLI (for vibe: `vibe`) and sign in there, then retry")

// StopReason is the stopReason returned by session/prompt.
type StopReason string

const (
	StopEndTurn         StopReason = "end_turn"
	StopMaxTokens       StopReason = "max_tokens"
	StopMaxTurnRequests StopReason = "max_turn_requests"
	StopRefusal         StopReason = "refusal"
	StopCancelled       StopReason = "cancelled"
)

// Client is a Conn plus the agent process that owns its pipes.
type Client struct {
	*Conn

	cmd    *exec.Cmd
	stdout *os.File // read end of the child's stdout; closed by Close
	// stderrR is the read end of the child's stderr. A goroutine copies it
	// into stderr and closes stderrDone at EOF. It is an os.File, not an
	// io.Writer handed to exec, so cmd.Wait does not wait for the copy.
	stderrR    *os.File
	stderr     *tailBuffer
	stderrDone chan struct{}
	waitDone   chan struct{}
	waitErr    error
	closeOnce  sync.Once
	// reaped is set as soon as cmd.Wait returns; the pid (and its group) may
	// then be reused, so signalGroup must not send. Guarded by mu.
	mu     sync.Mutex
	reaped bool
}

// Start launches path with args in dir. env nil or empty inherits the
// environment. stdout is a pipe (vibe-acp crashes on a regular file). The
// child gets its own process group so Close can kill its whole tree. ctx is
// only checked before starting; it does not kill the child later.
func Start(ctx context.Context, path string, args []string, dir string, env []string) (*Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("acp: stdin pipe: %w", err)
	}
	// os.Pipe rather than StdoutPipe: cmd.Wait closes a StdoutPipe's read
	// end as soon as the child exits, which can drop lines the reader has not
	// consumed yet. With os.Pipe, Wait leaves the read end alone and the reader
	// drains to EOF. Stderr is an os.Pipe for the same reason, see Client.
	pr, pw, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("acp: stdout pipe: %w", err)
	}
	er, ew, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		_ = pr.Close()
		_ = pw.Close()
		return nil, fmt.Errorf("acp: stderr pipe: %w", err)
	}
	cmd.Stdout = pw
	cmd.Stderr = ew
	stderr := &tailBuffer{max: stderrTailBytes}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = pr.Close()
		_ = pw.Close()
		_ = er.Close()
		_ = ew.Close()
		return nil, fmt.Errorf("acp: start %s: %w", path, err)
	}
	// The child holds its own copies; EOF on pr and er means the child is gone.
	_ = pw.Close()
	_ = ew.Close()
	c := &Client{
		cmd: cmd, stdout: pr, stderrR: er, stderr: stderr,
		stderrDone: make(chan struct{}), waitDone: make(chan struct{}),
	}
	c.Conn = NewConn(pr, stdin)
	go func() {
		_, _ = io.Copy(stderr, er)
		close(c.stderrDone)
	}()
	go c.reap()
	return c, nil
}

// reap waits for the child, then makes sure both pipes end. It runs once per Client.
func (c *Client) reap() {
	err := c.cmd.Wait()
	c.mu.Lock()
	c.reaped = true
	c.waitErr = err
	c.mu.Unlock()

	// Let the readers reach EOF: stdout so no reply is lost, stderr so Stderr
	// is complete. A grandchild that holds a pipe keeps it open, so each wait
	// is capped at drainGrace; then the pipe is closed. The turn of a stdout
	// still open ends with errAgentExited.
	timer := time.NewTimer(drainGrace)
	defer timer.Stop()
	stdoutDone, stderrDone := c.Conn.Done(), c.stderrDone
	for stdoutDone != nil || stderrDone != nil {
		select {
		case <-stdoutDone:
			stdoutDone = nil
		case <-stderrDone:
			stderrDone = nil
		case <-timer.C:
			stdoutDone, stderrDone = nil, nil
		}
	}
	select {
	case <-c.Conn.Done():
	default:
		c.Conn.failPending(errAgentExited)
	}
	_ = c.stdout.Close()
	_ = c.stderrR.Close()
	close(c.waitDone)
}

// Stderr returns the last 64KB the child wrote to stderr. Use it for error display only.
func (c *Client) Stderr() string {
	if c.stderr == nil {
		return ""
	}
	return c.stderr.String()
}

// Close closes stdin, waits up to 2s for exit, then SIGTERM, then SIGKILL after
// another 2s. Close returns at most drainGrace after the child is gone, even
// when a grandchild holds its pipes. Safe to call more than once.
func (c *Client) Close() {
	c.closeOnce.Do(func() {
		_ = c.Conn.Close() // fails pending calls, closes stdin
		if c.cmd == nil {
			_ = c.Conn.Close()
			return
		}
		if !c.waitFor(closeGrace) {
			c.signalGroup(syscall.SIGTERM)
			if !c.waitFor(killGrace) {
				c.signalGroup(syscall.SIGKILL)
				<-c.waitDone
			}
		}
		_ = c.Conn.Close()
		// A grandchild may still hold the pipe open, so the reader can outlive
		// the child. Closing our read end unblocks it.
		_ = c.stdout.Close()
	})
}

func (c *Client) waitFor(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-c.waitDone:
		return true
	case <-t.C:
		return false
	}
}

func (c *Client) signalGroup(sig syscall.Signal) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reaped || c.cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-c.cmd.Process.Pid, sig); err != nil {
		_ = c.cmd.Process.Signal(sig)
	}
}

// Initialize performs the initialize handshake. It advertises no fs or terminal support.
func (c *Client) Initialize(ctx context.Context) (InitializeResult, error) {
	params := map[string]any{
		"protocolVersion": ProtocolVersion,
		"clientCapabilities": map[string]any{
			"fs":       map[string]bool{"readTextFile": false, "writeTextFile": false},
			"terminal": false,
		},
		"clientInfo": map[string]string{"name": ClientName, "version": ClientVersion},
	}
	var res InitializeResult
	if err := c.Call(ctx, "initialize", params, &res); err != nil {
		return res, wrapAuth(err)
	}
	if res.ProtocolVersion != ProtocolVersion {
		return res, fmt.Errorf("acp: agent speaks protocol %d, client speaks %d", res.ProtocolVersion, ProtocolVersion)
	}
	res.AgentInfo = cleanAgentInfo(res.AgentInfo)
	return res, nil
}

// NewSession creates a session rooted at cwd, which must be absolute.
func (c *Client) NewSession(ctx context.Context, cwd string) (NewSessionResult, error) {
	var res NewSessionResult
	if !filepath.IsAbs(cwd) {
		return res, fmt.Errorf("acp: session cwd must be absolute, got %q", cwd)
	}
	params := map[string]any{"cwd": cwd, "mcpServers": []any{}}
	if err := c.Call(ctx, "session/new", params, &res); err != nil {
		return res, wrapAuth(err)
	}
	if res.SessionID == "" {
		return res, errors.New("acp: session/new returned no sessionId")
	}
	cleanModes(res.Modes)
	return res, nil
}

// CanListSessions reports whether the agent advertised session/list in its
// initialize answer.
func CanListSessions(res InitializeResult) bool {
	return res.AgentCapabilities.SessionCapabilities.List != nil
}

// maxSessionPages bounds how many session/list pages ListSessions follows.
const maxSessionPages = 20

// ListSessions asks for the sessions rooted at cwd (session/list), following
// nextCursor for up to maxSessionPages pages. Call it only when CanListSessions
// is true.
func (c *Client) ListSessions(ctx context.Context, cwd string) ([]SessionInfo, error) {
	if !filepath.IsAbs(cwd) {
		return nil, fmt.Errorf("acp: session cwd must be absolute, got %q", cwd)
	}
	var all []SessionInfo
	cursor := ""
	for page := 0; page < maxSessionPages; page++ {
		params := map[string]any{"cwd": cwd}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var res ListSessionsResult
		if err := c.Call(ctx, "session/list", params, &res); err != nil {
			return all, wrapAuth(err)
		}
		all = append(all, cleanSessions(res.Sessions, cwd)...)
		if res.NextCursor == "" || res.NextCursor == cursor {
			break
		}
		cursor = res.NextCursor
	}
	return all, nil
}

// LoadSession reopens session sessionID rooted at cwd (session/load). The
// agent replays the history as session/update events before it answers.
func (c *Client) LoadSession(ctx context.Context, sessionID, cwd string) (LoadSessionResult, error) {
	var res LoadSessionResult
	if sessionID == "" {
		return res, errors.New("acp: session/load needs a sessionId")
	}
	if !filepath.IsAbs(cwd) {
		return res, fmt.Errorf("acp: session cwd must be absolute, got %q", cwd)
	}
	params := map[string]any{"sessionId": sessionID, "cwd": cwd, "mcpServers": []any{}}
	if err := c.Call(ctx, "session/load", params, &res); err != nil {
		return res, wrapAuth(err)
	}
	cleanModes(res.Modes)
	return res, nil
}

// Prompt sends one user text turn and blocks until the agent ends the turn.
// Streamed output arrives on Events meanwhile. If ctx ends first, Prompt returns
// ctx's error; the turn keeps running until Cancel is sent.
func (c *Client) Prompt(ctx context.Context, sessionID, text string) (StopReason, error) {
	return c.PromptBlocks(ctx, sessionID, []ContentBlock{TextBlock(text)})
}

// PromptBlocks is Prompt with any mix of content blocks. Embedded resources
// need the agent's promptCapabilities.embeddedContext; the caller checks it.
func (c *Client) PromptBlocks(ctx context.Context, sessionID string, blocks []ContentBlock) (StopReason, error) {
	params := map[string]any{
		"sessionId": sessionID,
		"prompt":    blocks,
	}
	var res struct {
		StopReason StopReason `json:"stopReason"`
	}
	if err := c.Call(ctx, "session/prompt", params, &res); err != nil {
		return "", wrapAuth(err)
	}
	return res.StopReason, nil
}

// StartPrompt sends a session/prompt and returns at once. The turn's outcome
// comes on Events as a TurnEnd, queued after the turn's last update, so the
// consumer never sees the end before the text. A failed send or a dead agent
// ends the turn with a TurnEnd carrying the error.
func (c *Client) StartPrompt(sessionID string, blocks []ContentBlock) {
	params := map[string]any{"sessionId": sessionID, "prompt": blocks}
	c.Start("session/prompt", params, func(result json.RawMessage, err error) Event {
		end := TurnEnd{SessionID: sessionID, Err: wrapAuth(err)}
		if end.Err != nil {
			return end
		}
		var res struct {
			StopReason StopReason `json:"stopReason"`
		}
		if len(result) > 0 {
			if err := json.Unmarshal(result, &res); err != nil {
				end.Err = fmt.Errorf("acp: decode session/prompt result: %w", err)
				return end
			}
		}
		end.Stop = res.StopReason
		return end
	})
}

// Cancel asks the agent to stop the running turn. Its Prompt then returns StopCancelled.
func (c *Client) Cancel(sessionID string) error {
	return c.Notify("session/cancel", map[string]any{"sessionId": sessionID})
}

// SetMode switches the session's mode (for vibe: ask, accept-edits, smart-approve, auto-approve).
func (c *Client) SetMode(ctx context.Context, sessionID, modeID string) error {
	params := map[string]any{"sessionId": sessionID, "modeId": modeID}
	return wrapAuth(c.Call(ctx, "session/set_mode", params, nil))
}

func wrapAuth(err error) error {
	var rpc *RPCError
	if errors.As(err, &rpc) && isAuthError(rpc) {
		return fmt.Errorf("%w (agent said: %s)", ErrAuthRequired, rpc.Message)
	}
	return err
}

// tailBuffer keeps the last max bytes written to it, starting at a line. When
// bytes are dropped from the head, the partial line that is left at the head
// is dropped as well, up to and including its first newline: a key cut in
// half at the head would otherwise reach the screen unmasked. If the kept
// window holds no newline, nothing is kept but the "line too long" marker.
type tailBuffer struct {
	mu       sync.Mutex
	max      int
	buf      []byte
	cut      bool // bytes were dropped from the head
	skipping bool // the head is a partial line; discard through its newline
}

// tailTooLong is what String shows when the window holds only the end of a
// line that was cut at the head and has no newline yet.
const tailTooLong = "… (stderr line too long)"

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	trimmed := len(t.buf)+len(p) > t.max
	if len(p) >= t.max {
		t.buf = append(t.buf[:0], p[len(p)-t.max:]...)
	} else {
		t.buf = append(t.buf, p...)
		if over := len(t.buf) - t.max; over > 0 {
			t.buf = append(t.buf[:0], t.buf[over:]...)
		}
	}
	if trimmed {
		t.cut = true
		t.skipping = true
	}
	if t.skipping {
		if i := bytes.IndexByte(t.buf, '\n'); i >= 0 {
			t.buf = append(t.buf[:0], t.buf[i+1:]...)
			t.skipping = false
		} else {
			t.buf = t.buf[:0]
		}
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case !t.cut:
		return string(t.buf)
	case t.skipping:
		return tailTooLong
	default:
		return "…\n" + string(t.buf)
	}
}

var _ io.Writer = (*tailBuffer)(nil)
