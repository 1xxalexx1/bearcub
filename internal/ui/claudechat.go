//go:build unix

package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/chat"
	"github.com/1xxalexx1/bearcub/internal/claudejson"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// Claude stream-json panes. One claude process stays up across turns. Its
// events map onto the transcript; a Result event ends the turn. If the process
// has ended, the next prompt starts it again with --resume <session_id>, and a
// shift+tab mode change restarts it the same way with the new --permission-mode.

// claudeStartCmd starts claude for a new stream-json pane. The pane is ready
// once the process is running; the session and model come with its init event.
func claudeStartCmd(pane, sess int, l claudeLaunch) tea.Cmd {
	return func() tea.Msg {
		o := claudeOptions(l.resumeID, "")
		// A resume-last chat starts claude with --continue; later restarts use --resume.
		o.Continue = l.continueLast
		be, err := l.start(l.path, l.dir, o)
		if err != nil {
			return chatStartedMsg{pane: pane, sess: sess, err: err}
		}
		return chatStartedMsg{pane: pane, sess: sess, client: be, info: acp.AgentInfo{Title: "Claude Code"}}
	}
}

// claudeRestartCmd starts claude again, resuming session resume in permission
// mode mode. old, if set, is closed first. text, if set, is sent as the first
// prompt of the new process.
func claudeRestartCmd(pane, sess int, l claudeLaunch, resume, mode string, old chatBackend, text string) tea.Cmd {
	return func() tea.Msg {
		if old != nil {
			old.Close()
		}
		be, err := l.start(l.path, l.dir, claudeOptions(resume, mode))
		if err != nil {
			return chatRestartedMsg{pane: pane, sess: sess, err: err}
		}
		if text != "" {
			if _, _, err := be.Prompt(text); err != nil {
				be.Close()
				return chatRestartedMsg{pane: pane, sess: sess, err: err}
			}
		}
		return chatRestartedMsg{pane: pane, sess: sess, be: be}
	}
}

// claudeEvent applies one claude event to pane p. Text is checked for usage
// limits as it arrives.
func (m *Model) claudeEvent(p *pane, ev claudejson.Event) tea.Cmd {
	c := p.chat
	switch ev := ev.(type) {
	case claudejson.Init:
		if ev.Model != "" {
			c.model = ev.Model
		}
		if ev.SessionID != "" {
			c.sessionID = ev.SessionID
		}
		c.t.ApplyClaude(ev)
	case claudejson.Result:
		return m.claudeTurnEnd(p, ev)
	case claudejson.TextDelta, claudejson.Text:
		// Model prose: shown, never scanned for limits.
		c.t.ApplyClaude(ev)
	case claudejson.Thinking, claudejson.ToolUse, claudejson.ToolResult:
		c.t.ApplyClaude(ev)
	case claudejson.Raw:
		if ev.Err != nil {
			c.t.AddNotice(chat.Error, "stream: "+ev.Err.Error())
		}
	}
	return nil
}

// claudeTurnEnd ends the running turn with its result. An error result is a
// failure and is checked for a usage limit; anything else is done.
func (m *Model) claudeTurnEnd(p *pane, r claudejson.Result) tea.Cmd {
	c := p.chat
	if r.SessionID != "" {
		c.sessionID = r.SessionID
	}
	c.busy = false
	c.cost = turnSummary(r)
	if r.DecodeErr != nil {
		// The turn still ends; say which part of its result did not read.
		c.t.AddNotice(chat.Error, "result partly unreadable: "+sanitize.Short(redactPatterns(r.DecodeErr.Error()), 200))
	}
	if !r.IsError && (r.Subtype == "" || r.Subtype == "success") {
		c.done = true
		return nil
	}
	c.failed = true
	reason := r.Subtype
	if reason == "" {
		reason = "error"
	}
	msg := "turn failed (" + reason + ")"
	if r.Result != "" {
		msg += ": " + r.Result
	}
	c.t.AddNotice(chat.Error, msg)
	if hit, ok := m.resumeCfg.Detect(m.resumeName(p), r.Result, m.clock(), p.name); ok {
		return m.chatLimit(p, hit, r.Result)
	}
	return nil
}

// claudeEnded handles the end of a claude process. It is not a pane exit: the
// pane keeps its transcript and the next prompt starts claude again. A non-zero
// exit is a failure and is checked for a usage limit, with its stderr.
func (m *Model) claudeEnded(p *pane, msg chatEndedMsg) tea.Cmd {
	c := p.chat
	c.client = nil
	c.busy = false
	c.perms = nil
	if msg.err == nil {
		c.t.AddNotice(chat.Info, "claude process ended: the next message starts it again with --resume")
		return nil
	}
	c.failed = true
	c.t.AddNotice(chat.Error, "claude process exited: "+redactPatterns(msg.err.Error()))
	addStderrTail(c.t, msg.stderr)
	if hit, ok := m.resumeCfg.Detect(m.resumeName(p), msg.err.Error()+"\n"+msg.stderr, m.clock(), p.name); ok {
		return m.chatLimit(p, hit, msg.err.Error()+"\n"+msg.stderr)
	}
	return nil
}

// cycleClaudeMode moves to the next claude permission mode. While a turn runs
// it refuses. With a live process it restarts that process with --resume and
// the new --permission-mode. Without one, the mode applies to the next start.
func (m Model) cycleClaudeMode(i int) (tea.Model, tea.Cmd) {
	p := &m.cur().panes[i]
	c := p.chat
	next := nextClaudeMode(c.t.Mode)
	switch {
	case c.busy:
		m.notice = "wait for the turn to finish, or esc to cancel it"
		return m, nil
	case c.client == nil:
		c.t.SetMode(next)
		m.notice = "mode " + next + " applies when claude starts again"
		return m, nil
	case c.sessionID == "":
		m.notice = "claude has no session yet"
		return m, nil
	}
	c.t.SetMode(next)
	old := c.client
	c.client = nil // the old process's last events are dropped from here on
	return m, claudeRestartCmd(p.id, p.sess, *c.claude, c.sessionID, next, old, "")
}

// turnSummary is the footer text for a finished claude turn, or "" when the
// result carried no cost or usage.
func turnSummary(r claudejson.Result) string {
	u := r.Usage
	if r.TotalCostUSD == 0 && u == (claudejson.Usage{}) {
		return ""
	}
	in := u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
	return fmt.Sprintf("last turn $%.4f · %s in · %s out", r.TotalCostUSD, tokens(in), tokens(u.OutputTokens))
}

// claudeTitleBase is the claude pane title without the auto-resume part:
// "Claude Code · chat · <model> · <permission mode>", then a spinner during a turn.
func claudeTitleBase(c *chatState) string {
	parts := []string{"Claude Code", "chat"}
	if c.model != "" {
		parts = append(parts, sanitize.Chrome(c.model))
	}
	if mode := sanitize.Chrome(c.t.Mode); mode != "" {
		parts = append(parts, mode)
	}
	s := strings.Join(parts, " · ")
	switch {
	case !c.ready:
		s += " · starting…"
	case c.client == nil && !c.busy:
		s += " · not running"
	}
	if c.busy {
		s += " · working… " + spinnerFrames[c.spin%len(spinnerFrames)]
	}
	return s
}
