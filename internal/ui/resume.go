//go:build unix

package ui

// Resuming earlier sessions (M8). Three ways, each through the CLI's own flags:
//   - PTY: "<agent> · resume last" runs the registry's ResumeArgs (for example
//     claude --continue, hermes --continue). bearcub does not pick a session.
//   - claude stream-json: "resume claude chat (last session)" starts claude with
//     --continue (Options.Continue).
//   - ACP: "resume <agent> chat…" asks the agent for its sessions in this
//     directory (session/list), lists them in the palette, and loads the one
//     chosen (session/load). Only offered when the agent advertised both
//     loadSession and session/list.

import (
	"context"
	"errors"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/layout"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// sessionsListedMsg reports the sessions an ACP agent has in the working directory.
type sessionsListedMsg struct {
	agent    agents.Agent
	sessions []acp.SessionInfo
	err      error
}

// sessionsListCmd starts agent's ACP binary, initializes it, asks for its
// sessions in dir and stops it again. No prompt is sent.
func sessionsListCmd(start startFunc, agent agents.Agent, dir string) tea.Cmd {
	return func() tea.Msg {
		c, err := start(agent.ACPPath, dir)
		if err != nil {
			return sessionsListedMsg{agent: agent, err: err}
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(context.Background(), chatStartTimeout)
		defer cancel()
		info, err := c.Initialize(ctx)
		if err != nil {
			return sessionsListedMsg{agent: agent, err: err}
		}
		switch {
		case !info.AgentCapabilities.LoadSession:
			return sessionsListedMsg{agent: agent, err: errors.New("the agent does not offer session/load")}
		case !acp.CanListSessions(info):
			return sessionsListedMsg{agent: agent, err: errors.New("the agent does not offer session/list")}
		}
		list, err := c.ListSessions(ctx, dir)
		return sessionsListedMsg{agent: agent, sessions: list, err: err}
	}
}

// handleSessionsListed opens the palette on the sessions that were listed.
func (m Model) handleSessionsListed(msg sessionsListedMsg) (tea.Model, tea.Cmd) {
	name := msg.agent.Name
	if msg.err != nil {
		m.notice = "resume " + name + ": " + msg.err.Error()
		return m, nil
	}
	if len(msg.sessions) == 0 {
		m.notice = "resume " + name + ": no sessions in this directory"
		return m, nil
	}
	m.pal = palette{open: true, listing: true, sessions: msg.sessions, agent: msg.agent}
	return m, nil
}

// chatResumeCmd starts an ACP agent, initializes it and loads session sid in
// cwd (session/load) instead of creating a new one. The history comes back as
// session/update events, which the chat pane shows like any other output.
func chatResumeCmd(pane, sess int, path, sid, dir string, start startFunc) tea.Cmd {
	return func() tea.Msg {
		c, err := start(path, dir)
		if err != nil {
			return chatStartedMsg{pane: pane, sess: sess, err: err}
		}
		be := newACPBackend(c)
		ctx, cancel := context.WithTimeout(context.Background(), chatStartTimeout)
		defer cancel()
		info, err := c.Initialize(ctx)
		if err != nil {
			return chatStartedMsg{pane: pane, sess: sess, client: be, err: err}
		}
		res, err := c.LoadSession(ctx, sid, dir)
		if err != nil {
			return chatStartedMsg{pane: pane, sess: sess, client: be, err: err}
		}
		be.sid = sid
		return chatStartedMsg{pane: pane, sess: sess, client: be, sessionID: sid, canLoad: info.AgentCapabilities.LoadSession, info: info.AgentInfo, caps: info.AgentCapabilities.PromptCapabilities, modes: res.Modes}
	}
}

// sessionCommands is the palette while it lists sessions: one entry per
// session, which opens it in a new split.
func (m Model) sessionCommands() []command {
	var cmds []command
	agent := m.pal.agent
	for _, s := range m.pal.sessions {
		s := s
		title := sanitize.Chrome(s.Title)
		if title == "" {
			title = sanitize.Chrome(s.SessionID)
		}
		hint := ""
		if t, err := time.Parse(time.RFC3339, s.UpdatedAt); err == nil {
			hint = t.Format("2006-01-02 15:04")
		}
		cmds = append(cmds, command{
			name: "resume " + agent.Name + " chat: " + title,
			hint: hint,
			run: func(m Model) (Model, tea.Cmd) {
				return m.launchResumeSession(agent, s.SessionID)
			},
		})
	}
	return cmds
}

// launchResumeSession opens session sid of agent in a new split and loads it.
func (m Model) launchResumeSession(agent agents.Agent, sid string) (Model, tea.Cmd) {
	before := m.nextPane
	next, splitCmd := m.split(layout.Vertical)
	m = next.(Model)
	if m.nextPane == before {
		return m, splitCmd
	}
	i := m.cur().index(m.cur().focus)
	launchCmd := m.launchRow(m.active, i, pickRow{agent: agent, kind: rowACP, session: sid})
	return m, tea.Batch(splitCmd, launchCmd)
}
