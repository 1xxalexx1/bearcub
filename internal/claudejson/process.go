//go:build unix

package claudejson

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// MaxLineBytes is the longest output line kept. Longer lines are skipped and
	// reported as Raw with Err set to ErrLineTooLong.
	MaxLineBytes = 16 << 20
	stderrMax    = 64 << 10
	closeGrace   = 2 * time.Second
	killGrace    = 2 * time.Second
	// drainGrace is how long output may keep flowing after the child has
	// exited, and how long a pipe may stay open after it. A grandchild that
	// inherited the pipes can hold them open forever.
	drainGrace = time.Second
	// maxReplies bounds the control answers waiting to be written.
	maxReplies = 64
)

// ErrClosed is returned by SendUser after Close.
var ErrClosed = errors.New("claudejson: process closed")

// ErrLineTooLong is set on the Raw event for an output line over MaxLineBytes.
var ErrLineTooLong = fmt.Errorf("claudejson: output line over %d bytes skipped", MaxLineBytes)

// permissionModes are the --permission-mode choices listed by claude --help.
var permissionModes = []string{"acceptEdits", "auto", "bypassPermissions", "manual", "dontAsk", "plan"}

// Options are the optional flags for Start. The zero value runs the user's
// configured defaults.
type Options struct {
	// Model is passed as --model (an alias such as "sonnet" or a full name).
	Model string
	// PermissionMode is passed as --permission-mode. Empty keeps the user's
	// configured mode.
	PermissionMode string
	// PermissionPrompts is passed as --permission-prompts ("host" or "none").
	// Empty leaves the CLI default (host).
	PermissionPrompts string
	// DisablePartialMessages drops --include-partial-messages. Partial messages
	// are on by default, so the UI gets TextDelta events.
	DisablePartialMessages bool
	// SessionID is passed as --session-id (must be a UUID).
	SessionID string
	// Resume is passed as --resume <id>.
	Resume string
	// Continue is passed as --continue. It cannot be combined with Resume.
	Continue bool
}

// buildArgs returns the argv (without the program name) for opts.
func buildArgs(o Options) ([]string, error) {
	args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"}
	if !o.DisablePartialMessages {
		args = append(args, "--include-partial-messages")
	}
	if o.PermissionMode != "" {
		if !contains(permissionModes, o.PermissionMode) {
			return nil, fmt.Errorf("claudejson: unknown permission mode %q", o.PermissionMode)
		}
		args = append(args, "--permission-mode", o.PermissionMode)
	}
	switch o.PermissionPrompts {
	case "", "host", "none":
		if o.PermissionPrompts != "" {
			args = append(args, "--permission-prompts", o.PermissionPrompts)
		}
	default:
		return nil, fmt.Errorf("claudejson: unknown permission prompts target %q", o.PermissionPrompts)
	}
	for name, v := range map[string]string{"model": o.Model, "resume": o.Resume, "session-id": o.SessionID} {
		if strings.HasPrefix(v, "-") {
			return nil, fmt.Errorf("claudejson: %s value %q looks like a flag", name, v)
		}
	}
	if o.Model != "" {
		args = append(args, "--model", o.Model)
	}
	if o.Resume != "" && o.Continue {
		return nil, errors.New("claudejson: Resume and Continue cannot both be set")
	}
	if o.Resume != "" {
		args = append(args, "--resume", o.Resume)
	}
	if o.Continue {
		args = append(args, "--continue")
	}
	if o.SessionID != "" {
		args = append(args, "--session-id", o.SessionID)
	}
	return args, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Process is one running claude child in stream-json mode.
type Process struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *os.File // read end of the child's stdout
	stderr *tailBuffer
	// stderrR is the read end of the child's stderr, copied into stderr by a
	// goroutine that signals stderrDone at EOF. The pipes are os.Files, not
	// cmd.StdoutPipe or a io.Writer, so cmd.Wait does not wait for the copy.
	stderrR    *os.File
	stderrDone chan struct{}
	watch      *watchedReader

	events   chan Event
	quit     chan struct{}
	readDone chan struct{} // closed when readLoop returns
	waitDone chan struct{}
	waitErr  error
	// replies holds the control answers to write to stdin. Writing them from
	// a goroutine keeps the reader from blocking on a child that is not
	// reading its input.
	replies chan []byte

	closed    atomic.Bool
	writeMu   sync.Mutex
	closeOnce sync.Once
	// reaped is set as soon as cmd.Wait returns; the pid (and its group) may
	// then be reused, so signalGroup must not send. Guarded by reapMu.
	reapMu sync.Mutex
	reaped bool
}

// watchedReader records when a Read started. bufio calls Read only when it has
// no buffered input, so a Read in progress means the reader has caught up.
type watchedReader struct {
	f     *os.File
	since atomic.Int64 // UnixNano when the Read in progress began; 0 when idle
}

func (w *watchedReader) Read(b []byte) (int, error) {
	w.since.Store(time.Now().UnixNano())
	defer w.since.Store(0)
	return w.f.Read(b)
}

// blockedFor is how long the current Read has been waiting for input.
func (w *watchedReader) blockedFor() time.Duration {
	s := w.since.Load()
	if s == 0 {
		return 0
	}
	return time.Since(time.Unix(0, s))
}

// Start runs path (the claude binary) in dir with env. A nil or empty env is
// inherited; otherwise env is used as given. Nothing is added to or removed from
// it, so ANTHROPIC_API_KEY and login state pass through as the user set them.
// The child gets its own process group so Close can stop its whole tree. ctx is
// only checked before starting.
func Start(ctx context.Context, path, dir string, env []string, opts Options) (*Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	args, err := buildArgs(opts)
	if err != nil {
		return nil, err
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("claudejson: stdout pipe: %w", err)
	}
	er, ew, err := os.Pipe()
	if err != nil {
		pr.Close()
		pw.Close()
		return nil, fmt.Errorf("claudejson: stderr pipe: %w", err)
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		pr.Close()
		pw.Close()
		er.Close()
		ew.Close()
		return nil, fmt.Errorf("claudejson: stdin pipe: %w", err)
	}
	// os.Pipe rather than StdoutPipe or an io.Writer: cmd.Wait would close a
	// StdoutPipe while the reader may still be draining it, and would wait for
	// a copy goroutine that a grandchild holding the pipe keeps alive.
	cmd.Stdout = pw
	cmd.Stderr = ew
	stderr := &tailBuffer{max: stderrMax}
	if err := cmd.Start(); err != nil {
		stdin.Close()
		pr.Close()
		pw.Close()
		er.Close()
		ew.Close()
		return nil, fmt.Errorf("claudejson: start %s: %w", path, err)
	}
	pw.Close()
	ew.Close()

	p := &Process{
		cmd:        cmd,
		stdin:      stdin,
		stdout:     pr,
		stderr:     stderr,
		stderrR:    er,
		stderrDone: make(chan struct{}),
		watch:      &watchedReader{f: pr},
		events:     make(chan Event, 64),
		quit:       make(chan struct{}),
		readDone:   make(chan struct{}),
		waitDone:   make(chan struct{}),
		replies:    make(chan []byte, maxReplies),
	}
	go func() {
		_, _ = io.Copy(stderr, er)
		close(p.stderrDone)
	}()
	go p.readLoop()
	go p.writeReplies()
	go p.reap()
	return p, nil
}

// reap waits for the child, then makes sure the pipes end. It runs once per Process.
func (p *Process) reap() {
	err := p.cmd.Wait()
	p.reapMu.Lock()
	p.reaped = true
	p.reapMu.Unlock()
	p.waitErr = err
	// Stderr is complete before the child counts as done, so Stderr() after
	// Done has everything the child wrote.
	select {
	case <-p.stderrDone:
	case <-time.After(drainGrace):
	}
	_ = p.stderrR.Close()
	close(p.waitDone)
	p.drain()
}

// drain closes the stdout read end once the child is gone and no more output
// can come from it. A grandchild that holds the pipe would keep readLoop
// waiting forever. The pipe is closed only while readLoop waits for input (so
// nothing buffered in the pipe is lost), and only after it has waited for
// drainGrace.
func (p *Process) drain() {
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-p.readDone:
			return
		case <-p.quit:
			return
		case <-t.C:
			if p.watch.blockedFor() >= drainGrace {
				_ = p.stdout.Close()
				return
			}
		}
	}
}

// writeReplies writes the queued control answers to stdin until the output ends or Close.
func (p *Process) writeReplies() {
	for {
		select {
		case b := <-p.replies:
			p.writeMu.Lock()
			_, _ = p.stdin.Write(b)
			p.writeMu.Unlock()
		case <-p.readDone:
			return // the child's output has ended, so no more requests can come
		case <-p.quit:
			return
		}
	}
}

// Events returns the decoded output in order. It is closed when the child's
// output ends (the child exited or Close was called).
func (p *Process) Events() <-chan Event { return p.events }

// Done is closed when the child has exited.
func (p *Process) Done() <-chan struct{} { return p.waitDone }

// ExitErr returns the child's exit error once it has exited: nil for exit 0 and
// while the child still runs.
func (p *Process) ExitErr() error {
	select {
	case <-p.waitDone:
		return p.waitErr
	default:
		return nil
	}
}

// Stderr returns the last 64KB the child wrote to stderr.
func (p *Process) Stderr() string { return p.stderr.String() }

// SendUser sends one user message as a stream-json input line.
func (p *Process) SendUser(text string) error {
	line, err := userLine(text)
	if err != nil {
		return err
	}
	if p.closed.Load() {
		return ErrClosed
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_, err = p.stdin.Write(line)
	return err
}

// Interrupt sends SIGINT to the child's process group. The claude --help text
// lists no control_request interrupt for stream-json input, so the signal is the
// only mechanism here. Unverified against a real run.
func (p *Process) Interrupt() error {
	p.reapMu.Lock()
	defer p.reapMu.Unlock()
	if p.cmd.Process == nil {
		return errors.New("claudejson: process not started")
	}
	if p.reaped {
		return ErrClosed
	}
	return syscall.Kill(-p.cmd.Process.Pid, syscall.SIGINT)
}

// Close closes stdin and waits 2s for the child to exit. If it has not, it
// sends SIGTERM to the group, waits 2s more, then sends SIGKILL. Output still
// pending is dropped, and Events closes. Safe to call more than once.
func (p *Process) Close() {
	p.closeOnce.Do(func() {
		p.closed.Store(true)
		_ = p.stdin.Close()
		if !p.waitFor(closeGrace) {
			p.signalGroup(syscall.SIGTERM)
			if !p.waitFor(killGrace) {
				p.signalGroup(syscall.SIGKILL)
				<-p.waitDone
			}
		}
		close(p.quit)
		// A grandchild may still hold the pipe; closing our end ends readLoop.
		_ = p.stdout.Close()
	})
}

func (p *Process) waitFor(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-p.waitDone:
		return true
	case <-t.C:
		return false
	}
}

func (p *Process) signalGroup(sig syscall.Signal) {
	p.reapMu.Lock()
	defer p.reapMu.Unlock()
	if p.reaped || p.cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-p.cmd.Process.Pid, sig); err != nil {
		_ = p.cmd.Process.Signal(sig)
	}
}

func (p *Process) readLoop() {
	defer close(p.events)
	defer close(p.readDone)
	defer p.stdout.Close()
	br := bufio.NewReaderSize(p.watch, 64<<10)
	dec := NewDecoder()
	for {
		line, tooLong, err := readLine(br, MaxLineBytes)
		var evs []Event
		switch {
		case tooLong:
			evs = []Event{Raw{Err: ErrLineTooLong}}
		case len(line) > 0:
			p.answerControl(line)
			evs = dec.Decode(line)
		}
		for _, ev := range evs {
			select {
			case p.events <- ev:
			case <-p.quit:
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// answerControl queues the answer to a control_request. A full reply queue
// drops the answer: a child that floods requests then waits for its own answers.
func (p *Process) answerControl(line []byte) {
	b, ok := controlReply(line)
	if !ok {
		return
	}
	select {
	case p.replies <- b:
	default:
	}
}

// readLine reads one newline-terminated line of at most max bytes. A longer
// line is consumed and reported with tooLong set. At EOF a partial last line is
// returned with a nil error; the next call returns the EOF.
func readLine(r *bufio.Reader, max int) (line []byte, tooLong bool, err error) {
	var buf []byte
	for {
		chunk, rerr := r.ReadSlice('\n')
		if !tooLong {
			if len(buf)+len(chunk) > max {
				tooLong = true
				buf = nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		switch {
		case rerr == bufio.ErrBufferFull:
			continue
		case rerr == io.EOF:
			if len(buf) == 0 && !tooLong {
				return nil, false, io.EOF
			}
			return trimNewline(buf), tooLong, nil
		case rerr != nil:
			return nil, false, rerr
		}
		return trimNewline(buf), tooLong, nil
	}
}

func trimNewline(b []byte) []byte {
	return bytes.TrimRight(b, "\r\n")
}

// userLine is the stream-json input line for one user text message.
func userLine(text string) ([]byte, error) {
	type textBlock struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	type message struct {
		Role    string      `json:"role"`
		Content []textBlock `json:"content"`
	}
	type userMsg struct {
		Type    string  `json:"type"`
		Message message `json:"message"`
	}
	b, err := json.Marshal(userMsg{
		Type:    "user",
		Message: message{Role: "user", Content: []textBlock{{Type: "text", Text: text}}},
	})
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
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
