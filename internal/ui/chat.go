//go:build unix

package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/chat"
	"github.com/1xxalexx1/bearcub/internal/claudejson"
	"github.com/1xxalexx1/bearcub/internal/notify"
	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// chatClient is the part of *acp.Client a chat pane uses. Tests put a fake
// agent behind it.
type chatClient interface {
	Initialize(ctx context.Context) (acp.InitializeResult, error)
	NewSession(ctx context.Context, cwd string) (acp.NewSessionResult, error)
	Prompt(ctx context.Context, sessionID, text string) (acp.StopReason, error)
	// StartPrompt sends a session/prompt; its end arrives on Events as a TurnEnd.
	StartPrompt(sessionID string, blocks []acp.ContentBlock)
	ListSessions(ctx context.Context, cwd string) ([]acp.SessionInfo, error)
	LoadSession(ctx context.Context, sessionID, cwd string) (acp.LoadSessionResult, error)
	Cancel(sessionID string) error
	SetMode(ctx context.Context, sessionID, modeID string) error
	Events() <-chan acp.Event
	Err() error
	Stderr() string
	Close()
}

// startFunc starts an ACP agent process in cwd, its working directory.
type startFunc func(path, cwd string) (chatClient, error)

// startACPProcess is the real startFunc: the agent's own ACP binary, with the
// user's environment (nil env is inherited).
func startACPProcess(path, cwd string) (chatClient, error) {
	c, err := acp.Start(context.Background(), path, nil, cwd, nil)
	if err != nil {
		return nil, err
	}
	return c, nil
}

const (
	chatStartTimeout = 30 * time.Second
	chatCallTimeout  = 10 * time.Second
	chatInputRows    = 3
	chatTick         = 120 * time.Millisecond
	chatStderrLines  = 8
)

// chatState is what a chat pane holds besides its pane fields. The transcript
// is built by chat.Apply; the rest is UI state.
type chatState struct {
	client    chatBackend // nil until the process has started, and after a claude process ends
	attaching bool        // an ACP prompt is being built from @file tokens (attachCmd)
	sessionID string
	canLoad   bool // the agent advertised session/load, so a restart can resume sessionID
	ready     bool // initialize and session/new succeeded
	title     string
	modes     []acp.SessionMode
	t         *chat.Transcript
	md        *mdCache // rendered Markdown of agent messages, by item
	input     textarea.Model
	busy      bool // a session/prompt is running
	// retry is the label of a provider retry the agent is making in this turn
	// ("retrying · rate limited (HTTP 429)"), "" when none. retryLogged: the
	// history already has this turn's "agent retrying" event.
	retry       string
	retryLogged bool
	done        bool // the last turn ended with end_turn; cleared when the user types
	failed      bool // a start, a prompt or the process failed; cleared by the next prompt
	perms       []acp.PermissionRequest
	// permFull: v opened the first request in full, scrolled by permScroll lines.
	permFull   bool
	permScroll int
	scroll     int  // lines above the bottom; 0 follows new output
	expand     bool // ctrl-o: expand tool calls and thoughts
	spin       int
	// caps are the agent's prompt capabilities (embeddedContext decides how @file
	// attachments are sent). commands are the slash commands of the latest
	// available_commands_update.
	caps     acp.PromptCapabilities
	commands []acp.AvailableCommand
	// Completion popup: popupOff is set by esc and cleared by typing. sel is the
	// highlighted row. files is the last walk of the working directory.
	popupOff  bool
	sel       int
	files     []string
	filesAt   time.Time
	filesBusy bool
	// claude is set for a stream-json pane: how to start claude again.
	claude *claudeLaunch
	model  string // claude: model name from the init event
	cost   string // claude: footer text of the last turn
}

func newChatState(th Theme) *chatState {
	in := textarea.New()
	in.ShowLineNumbers = false
	in.Prompt = "› "
	in.CharLimit = 0
	in.Placeholder = inputPlaceholder(0)
	c := &chatState{t: chat.New(), input: in, md: newMDCache()}
	c.setStyles(th)
	return c
}

// setStyles gives the input area the theme's styles. It changes state, so it
// runs on a theme switch, not in View. The textarea keeps a pointer to the
// style it uses, so the fields are set in place and Blur is called when the
// area is not focused.
func (c *chatState) setStyles(th Theme) {
	c.input.FocusedStyle = th.Input
	c.input.BlurredStyle = th.InputBlur
	if !c.input.Focused() {
		c.input.Blur()
	}
}

// resize sizes the input area to the pane's inner width.
func (c *chatState) resize(cols int) {
	c.input.SetWidth(cols)
	c.input.Placeholder = inputPlaceholder(cols)
	c.fitInput()
}

// inputPlaceholder is the input's hint when it is empty: the full text when it
// fits the pane's width, shorter text on a narrow pane (cols is the pane's
// inner width; 0 means no limit).
func inputPlaceholder(cols int) string {
	switch {
	case cols == 0 || cols-2 >= len("enter sends · alt+enter newline"):
		return "enter sends · alt+enter newline"
	case cols-2 >= len("enter send · alt+enter nl"):
		return "enter send · alt+enter nl"
	}
	return "enter send"
}

// fitInput sets the input's height to its content: one row when it is empty,
// one per line of text (wrapped at the input width) up to chatInputRows.
func (c *chatState) fitInput() {
	if rows := inputRows(c.input.Value(), c.input.Width()); rows != c.input.Height() {
		c.input.SetHeight(rows)
	}
}

// inputRows is the number of rows the text of an input of width cells takes,
// clamped to [1, chatInputRows].
func inputRows(value string, width int) int {
	n := 0
	for _, line := range strings.Split(value, "\n") {
		n += max(1, len(wrapText(line, width)))
	}
	return max(1, min(n, chatInputRows))
}

// shutdown returns the work that stops the agent: cancel a running turn,
// then close the client. It captures what it needs, so it can run later.
func (c *chatState) shutdown() func() {
	be, busy := c.client, c.busy
	return func() {
		if be == nil {
			return
		}
		if busy {
			_ = be.Cancel()
		}
		be.Close()
	}
}

// Messages from the chat commands. Each carries the pane and launch IDs, like
// the PTY messages, so late results for a closed pane are dropped.
type chatStartedMsg struct {
	pane, sess int
	client     chatBackend
	sessionID  string
	canLoad    bool // the agent advertised session/load
	info       acp.AgentInfo
	caps       acp.PromptCapabilities
	modes      *acp.SessionModes
	err        error
}

// chatEventMsg is one event from backend be. Events from a backend the pane no
// longer uses (after a claude restart) are dropped.
type chatEventMsg struct {
	pane, sess int
	be         chatBackend
	ev         any
}

// chatEndedMsg reports that backend be's event stream ended (its process exited).
type chatEndedMsg struct {
	pane, sess int
	be         chatBackend
	err        error
	stderr     string
}

// chatPromptMsg reports the result of a prompt. An async prompt (stream-json)
// only reports a write error; its turn ends with the stream's result event.
type chatPromptMsg struct {
	pane, sess int
	stop       acp.StopReason
	async      bool
	err        error
}

// chatRestartedMsg reports a claude process started again (after a mode change
// or a prompt to a process that had ended). be is nil when the start failed.
type chatRestartedMsg struct {
	pane, sess int
	be         chatBackend
	err        error
}

type chatTickMsg struct{ pane, sess int }

// chatModeMsg reports that the agent accepted a mode change. The agent may
// also report it in an update; the transcript ignores the repeat.
type chatModeMsg struct {
	pane, sess int
	mode       string
}

// chatNoticeMsg carries a failure from a command that has no other result.
type chatNoticeMsg struct {
	pane, sess int
	text       string
}

// chatStartCmd starts an ACP agent, initializes it and opens a session rooted
// at dir, the pane's directory.
func chatStartCmd(pane, sess int, path, dir string, start startFunc) tea.Cmd {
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
		ns, err := c.NewSession(ctx, dir)
		if err != nil {
			return chatStartedMsg{pane: pane, sess: sess, client: be, err: err}
		}
		be.sid = ns.SessionID
		return chatStartedMsg{pane: pane, sess: sess, client: be, sessionID: ns.SessionID, canLoad: info.AgentCapabilities.LoadSession, info: info.AgentInfo, caps: info.AgentCapabilities.PromptCapabilities, modes: ns.Modes}
	}
}

// chatNextCmd waits for the next event from backend be. The caller re-arms it
// after each event, so there is one reader at a time.
func chatNextCmd(pane, sess int, be chatBackend) tea.Cmd {
	return func() tea.Msg {
		ev, ok := be.Next()
		if !ok {
			// Close waits for the process, so its stderr is complete before it is read.
			be.Close()
			return chatEndedMsg{pane: pane, sess: sess, be: be, err: be.Err(), stderr: be.Stderr()}
		}
		return chatEventMsg{pane: pane, sess: sess, be: be, ev: ev}
	}
}

// chatPromptCmd sends one user turn. For ACP it blocks until the turn ends.
func chatPromptCmd(pane, sess int, be chatBackend, text string) tea.Cmd {
	return func() tea.Msg {
		stop, async, err := be.Prompt(text)
		return chatPromptMsg{pane: pane, sess: sess, stop: stop, async: async, err: err}
	}
}

// chatPromptBlocksCmd sends one user turn made of content blocks (an ACP pane
// with @file attachments). It blocks until the turn ends, like chatPromptCmd.
func chatPromptBlocksCmd(pane, sess int, be chatBackend, blocks []acp.ContentBlock) tea.Cmd {
	return func() tea.Msg {
		bp, ok := be.(blockPrompter)
		if !ok {
			return chatPromptMsg{pane: pane, sess: sess, err: errors.New("this agent cannot take attachments")}
		}
		stop, async, err := bp.PromptBlocks(blocks)
		return chatPromptMsg{pane: pane, sess: sess, stop: stop, async: async, err: err}
	}
}

// chatCancelCmd asks the running turn to stop.
func chatCancelCmd(pane, sess int, be chatBackend) tea.Cmd {
	return func() tea.Msg {
		if err := be.Cancel(); err != nil {
			return chatNoticeMsg{pane: pane, sess: sess, text: "cancel failed: " + err.Error()}
		}
		return nil
	}
}

// chatModeCmd switches the session's mode.
func chatModeCmd(pane, sess int, be chatBackend, mode string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), chatCallTimeout)
		defer cancel()
		if err := be.SetMode(ctx, mode); err != nil {
			return chatNoticeMsg{pane: pane, sess: sess, text: "mode change failed: " + err.Error()}
		}
		return chatModeMsg{pane: pane, sess: sess, mode: mode}
	}
}

// chatRespondCmd answers a permission request with the option optionID. It is
// never a cancel: a cancel is chatCancelPermCmd.
func chatRespondCmd(pane, sess int, req acp.PermissionRequest, optionID string) tea.Cmd {
	return func() tea.Msg {
		if err := req.Respond(optionID); err != nil {
			return chatNoticeMsg{pane: pane, sess: sess, text: "permission reply failed: " + err.Error()}
		}
		return nil
	}
}

// chatCancelPermCmd answers a permission request with the cancelled outcome.
func chatCancelPermCmd(pane, sess int, req acp.PermissionRequest) tea.Cmd {
	return func() tea.Msg {
		if err := req.Cancel(); err != nil {
			return chatNoticeMsg{pane: pane, sess: sess, text: "permission reply failed: " + err.Error()}
		}
		return nil
	}
}

func chatTickCmd(pane, sess int) tea.Cmd {
	return tea.Tick(chatTick, func(time.Time) tea.Msg { return chatTickMsg{pane: pane, sess: sess} })
}

// chatPane returns the chat pane in any tab that is running launch sess, or nil.
func (m Model) chatPane(id, sess int) *pane {
	t, i := m.locate(id)
	if t == nil {
		return nil
	}
	p := &t.panes[i]
	if p.kind != kindChat || p.sess != sess || p.chat == nil {
		return nil
	}
	return p
}

// handleChatStarted stores the agent, or marks the pane as failed. A result
// for a launch that has moved on, or any result during quit, closes the client.
func (m Model) handleChatStarted(msg chatStartedMsg) (tea.Model, tea.Cmd) {
	p := m.chatPane(msg.pane, msg.sess)
	if p == nil || !p.starting {
		if msg.client != nil {
			cl := msg.client
			cmd := m.retire(cl.Close)
			return m, cmd
		}
		cmd := m.maybeFinish()
		return m, cmd
	}
	p.starting = false
	c := p.chat
	c.client = msg.client
	if msg.err != nil {
		p.exited = true
		c.failed = true
		addFailure(p, msg.err)
		if p.relaunchText != "" {
			m.notice = "auto-resume: " + p.name + " did not start, message not sent"
			p.relaunchText = ""
			m.logResume(p, evSkipped, "relaunch failed: the new process did not start, message not sent")
		}
		cmd := m.maybeFinish()
		return m, cmd
	}
	c.sessionID = msg.sessionID
	c.canLoad = msg.canLoad
	c.caps = msg.caps
	c.title = chatDisplayName(p.name, msg.info)
	if msg.modes != nil {
		c.modes = msg.modes.AvailableModes
		c.t.Mode = msg.modes.CurrentModeID
	}
	c.ready = true
	_ = c.input.Focus()
	if m.quitting {
		// Quit is waiting for this launch, or has finished without it. Either
		// way the client must be closed.
		stop := m.retire(c.client.Close)
		return m, tea.Batch(stop, m.maybeFinish())
	}
	if p.relaunchText != "" {
		// An auto-resume relaunch: the message goes in as the first prompt, unless
		// auto-resume was turned off while the process started. While the session
		// is paused it is held until unpause (autopause.go, heldSendMsg).
		if m.paused {
			m.logResume(p, evHeld, "paused")
		} else if cmd, sent := m.sendQueued(p); sent {
			return m, tea.Batch(chatNextCmd(p.id, p.sess, c.client), cmd)
		}
	}
	return m, chatNextCmd(p.id, p.sess, c.client)
}

// sendQueued sends the queued auto-resume relaunch message of ready chat p as its
// first prompt. It drops the message, with a history event, when auto-resume was
// turned off. sent is true when a prompt was started (cmd runs it).
func (m *Model) sendQueued(p *pane) (cmd tea.Cmd, sent bool) {
	text := p.relaunchText
	p.relaunchText = ""
	if !p.autoResume {
		m.logResume(p, evSkipped, "auto-resume was turned off before the relaunch started: not sent")
		return nil, false
	}
	m.notice = fmt.Sprintf("auto-resume: sent %q to %s", text, p.name)
	m.logResume(p, evFired, fmt.Sprintf("sent %q (%s)", text, m.attemptText(p)))
	notifyPane(p, attnResumed, notify.SentDetail(text))
	return startTurn(p, text), true
}

// addFailure writes the error, and the last lines of the agent's stderr, into the transcript.
func addFailure(p *pane, err error) {
	c := p.chat
	c.t.AddNotice(chat.Error, failureText(p.name, err))
	if c.client != nil {
		addStderrTail(c.t, c.client.Stderr())
	}
}

// loginHints is the login instruction for agents whose vendor CLI needs more
// than its own name. Other agents get "Run `<name>` yourself to sign in.".
var loginHints = map[string]string{
	"vibe": "Not logged in. Run `vibe` (or `vibe-acp --setup`) yourself to sign in.",
}

// agentDisplayNames is the title for agents that do not send agentInfo.title.
var agentDisplayNames = map[string]string{
	"hermes": "Hermes",
}

// failureText is the message for an agent error. A login problem gets the
// instruction to log in through the vendor CLI.
func failureText(name string, err error) string {
	if errors.Is(err, acp.ErrAuthRequired) {
		if hint, ok := loginHints[name]; ok {
			return hint
		}
		return "Not logged in. Run `" + name + "` yourself to sign in."
	}
	return "agent error: " + redactPatterns(err.Error())
}

// chatDisplayName is the name shown in a chat pane's title: agentInfo.title,
// then the per-agent display name, then agentInfo.name.
func chatDisplayName(name string, info acp.AgentInfo) string {
	if info.Title != "" {
		return sanitize.Chrome(info.Title)
	}
	if d, ok := agentDisplayNames[name]; ok {
		return d
	}
	return sanitize.Chrome(info.Name)
}

func addStderrTail(t *chat.Transcript, stderr string) {
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(redactPatterns(stderr)), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return
	}
	if len(lines) > chatStderrLines {
		lines = lines[len(lines)-chatStderrLines:]
	}
	t.AddStderr("agent stderr:\n" + strings.Join(lines, "\n"))
}

// handleChatEvent applies one event and re-arms the reader. Events from a
// backend the pane no longer uses, or for a pane that moved on, are dropped.
func (m Model) handleChatEvent(msg chatEventMsg) (tea.Model, tea.Cmd) {
	p := m.chatPane(msg.pane, msg.sess)
	if p == nil || p.chat.client != msg.be {
		return m, nil
	}
	var cmds []tea.Cmd
	if b, ok := msg.ev.(acpBatch); ok {
		for _, ev := range b {
			cmds = append(cmds, m.applyChatEvent(p, ev))
		}
	} else {
		cmds = append(cmds, m.applyChatEvent(p, msg.ev))
	}
	cmds = append(cmds, chatNextCmd(p.id, p.sess, msg.be))
	return m, tea.Batch(cmds...)
}

// applyChatEvent applies one event (or one turn end) to pane p and returns the
// command it asks for, if any.
func (m *Model) applyChatEvent(p *pane, ev any) tea.Cmd {
	if p.chat.claude != nil {
		cev, ok := ev.(claudejson.Event)
		if !ok {
			return nil
		}
		return m.claudeEvent(p, cev)
	}
	if end, ok := ev.(acpTurnEnd); ok {
		return m.endTurn(p, end.stop, end.err)
	}
	ae, ok := ev.(acp.Event)
	if !ok {
		return nil
	}
	if pr, ok := ae.(acp.PermissionRequest); ok {
		return admitPermission(p, pr)
	}
	if su, ok := ae.(acp.SessionUpdate); ok && p.chat.sessionID != "" && su.SessionID != p.chat.sessionID {
		// Output of another session is not this pane's.
		return nil
	}
	if rt, ok := ae.(acp.Retrying); ok {
		m.agentRetrying(p, rt)
		return nil
	}
	if su, ok := ae.(acp.SessionUpdate); ok && su.Update.Kind == acp.UpdateAvailableCommands {
		// The latest list replaces the earlier ones.
		p.chat.commands = append([]acp.AvailableCommand(nil), su.Update.AvailableCommands...)
	}
	if su, ok := ae.(acp.SessionUpdate); ok && streamsContent(su.Update.Kind) {
		// The agent is streaming again, so its retry is over.
		p.chat.retry = ""
	}
	// Agent message text is never scanned for limits: it is model prose.
	p.chat.t.Apply(ae)
	return nil
}

// admitPermission queues a permission request of ACP pane p for the user's
// answer. The agent is blocked until it is answered, so a request that the user
// cannot answer is cancelled at once, with a notice: one for another session,
// one that arrives when no turn runs, and one with no option to choose.
// Options without an optionId are left out; they cannot be chosen, and a
// choice of one is never sent as a cancel.
func admitPermission(p *pane, pr acp.PermissionRequest) tea.Cmd {
	c := p.chat
	cancel := func(why string) tea.Cmd {
		c.t.AddNotice(chat.Error, why+": cancelled")
		return chatCancelPermCmd(p.id, p.sess, pr)
	}
	if c.sessionID != "" && pr.SessionID != c.sessionID {
		return cancel("permission request for another session")
	}
	if !c.busy {
		return cancel("permission request outside a turn")
	}
	opts := make([]acp.PermissionOption, 0, len(pr.Options))
	for _, o := range pr.Options {
		if o.ID != "" {
			opts = append(opts, o)
		}
	}
	if dropped := len(pr.Options) - len(opts); dropped > 0 {
		c.t.AddNotice(chat.Error, fmt.Sprintf("%d permission option(s) without an id left out", dropped))
	}
	if len(opts) == 0 {
		return cancel("permission request has no usable option")
	}
	pr.Options = opts
	if len(c.perms) == 0 {
		c.clearPermView()
	}
	c.perms = append(c.perms, pr)
	return nil
}

// clearPermView closes the full view of a permission request.
func (c *chatState) clearPermView() {
	c.permFull = false
	c.permScroll = 0
}

// popPerm removes the first permission request, once it is answered.
func (c *chatState) popPerm() {
	c.perms = c.perms[1:]
	c.clearPermView()
}

// streamsContent reports whether a session update kind is agent output, which
// ends a provider retry.
func streamsContent(kind string) bool {
	switch kind {
	case acp.UpdateAgentMessageChunk, acp.UpdateAgentThoughtChunk, acp.UpdateToolCall, acp.UpdateToolCallUpdate:
		return true
	}
	return false
}

// agentRetrying shows a provider retry the agent is making on its own, for the
// running turn of pane p. A notice for another session, or one that arrives
// while no turn runs, is ignored. The first retry of a turn is one history
// event. Bearcub takes no action: no limit, no resume, no notification.
func (m *Model) agentRetrying(p *pane, rt acp.Retrying) {
	c := p.chat
	if !c.busy || rt.SessionID != c.sessionID {
		return
	}
	c.retry = retryLabel(rt.Category, rt.Detail)
	if c.retryLogged {
		return
	}
	c.retryLogged = true
	m.logResume(p, evRetrying, c.retry+": the agent handles it, bearcub does nothing")
}

// retryLabel is the status text of a retry: "retrying · rate limited (HTTP 429)".
// The category is humanised (underscores become spaces); an empty category
// leaves the detail alone.
func retryLabel(category, detail string) string {
	label := "retrying"
	if cat := strings.ReplaceAll(category, "_", " "); cat != "" {
		label += " · " + cat
	}
	if detail != "" {
		label += " (" + detail + ")"
	}
	return label
}

// handleChatEnded marks the chat as ended. An ACP agent that ended is done: the
// pane is released by enter or close. A claude process that ended is not: the
// next prompt starts it again with --resume.
func (m Model) handleChatEnded(msg chatEndedMsg) (tea.Model, tea.Cmd) {
	p := m.chatPane(msg.pane, msg.sess)
	if p == nil || p.chat.client != msg.be {
		return m, nil
	}
	if p.relaunchText != "" {
		// A relaunch message the chat never sent (held by a pause, or still
		// starting) ends with the chat: it is not sent to a new process.
		p.relaunchText = ""
		m.logResume(p, evSkipped, "not resumed: chat ended")
	}
	if p.chat.claude != nil {
		cmd := m.claudeEnded(p, msg)
		return m, cmd
	}
	c := p.chat
	p.exited = true
	c.busy = false
	c.retry = ""
	c.perms = nil
	if msg.err == nil || errors.Is(msg.err, io.EOF) {
		c.t.AddNotice(chat.Error, "agent process ended")
	} else {
		c.failed = true
		c.t.AddNotice(chat.Error, failureText(p.name, msg.err))
	}
	addStderrTail(c.t, msg.stderr)
	return m, nil
}

// handleChatPrompt ends the busy state for a prompt that failed to start, or
// for a synchronous prompt. A stream-json prompt, and an ACP prompt (async), end
// through their event stream instead, so the end comes after the text.
func (m Model) handleChatPrompt(msg chatPromptMsg) (tea.Model, tea.Cmd) {
	p := m.chatPane(msg.pane, msg.sess)
	if p == nil {
		return m, nil
	}
	if msg.async && msg.err == nil {
		return m, nil
	}
	scan := m.endTurn(p, msg.stop, msg.err)
	return m, scan
}

// endTurn ends the busy state of pane p and records how its turn stopped. A
// cancelled turn leaves the badge idle; any other stop reason is done, and a
// failure is an error. It returns the limit scan command, if the failure was one.
func (m *Model) endTurn(p *pane, stop acp.StopReason, err error) tea.Cmd {
	c := p.chat
	c.busy = false
	c.retry = ""
	var scan tea.Cmd
	// The turn is over, so its permission prompts go too. Any request the agent
	// still waits on is answered with the cancelled outcome.
	drop := dropPerms(p)
	switch {
	case err != nil:
		c.failed = true
		c.t.AddNotice(chat.Error, "prompt failed: "+err.Error())
		if hit, ok := m.resumeCfg.Detect(m.resumeName(p), err.Error(), m.clock(), p.name); ok {
			scan = m.chatLimit(p, hit, err.Error())
		}
	case stop == acp.StopCancelled:
		c.t.AddNotice(chat.Info, "stopped: "+string(stop))
	case stop == acp.StopEndTurn:
		c.done = true
		// An agent whose limit copy is its final message (resume.LimitInMessage)
		// is read here, when that message is the turn's last content.
		if msg, ok := finalAgentText(c.t); ok {
			if hit, ok := m.resumeCfg.DetectMessage(m.resumeName(p), msg, m.clock()); ok {
				scan = m.chatLimit(p, hit, "")
			}
		}
	default:
		c.done = true
		c.t.AddNotice(chat.Info, "stopped: "+string(stop))
	}
	return tea.Batch(scan, drop)
}

// finalAgentText returns the text of the turn's last agent message when that
// message is the turn's final content: only notices may follow it. A tool call,
// a thought or a plan after the message, or a turn with no message, gives false.
func finalAgentText(t *chat.Transcript) (string, bool) {
	for i := len(t.Items) - 1; i >= 0; i-- {
		switch item := t.Items[i].(type) {
		case *chat.Notice:
			continue
		case *chat.AgentMessage:
			return item.Text, true
		default:
			return "", false
		}
	}
	return "", false
}

// turnText is the agent text of the current chat turn: every agent message
// since the last message the user sent, joined by newlines.
func turnText(t *chat.Transcript) string {
	var parts []string
	for i := len(t.Items) - 1; i >= 0; i-- {
		switch item := t.Items[i].(type) {
		case *chat.UserMessage:
			return strings.Join(parts, "\n")
		case *chat.AgentMessage:
			parts = append([]string{item.Text}, parts...)
		}
	}
	return strings.Join(parts, "\n")
}

// chatLimit starts the limit episode for a hit in chat pane p. A usage limit
// in the same turn as a spend line (the turn's agent text, or extra, the error
// text) is a spend cap: waiting does not clear it, so it is never resumed.
func (m *Model) chatLimit(p *pane, hit resume.Hit, extra string) tea.Cmd {
	if hit.Kind != resume.KindSpend && resume.HasSpend(m.resumeName(p), turnText(p.chat.t)+"\n"+extra) {
		hit.Kind = resume.KindSpend
	}
	return m.noteLimit(p, hit)
}

// dropPerms clears the permission prompts of pane p. Each request still open is
// answered with the ACP "cancelled" outcome, as the cancel path does, so the
// agent is not left waiting. The prompts are gone from the pane at once, so a
// digit key cannot answer one afterwards.
func dropPerms(p *pane) tea.Cmd {
	c := p.chat
	if len(c.perms) == 0 {
		return nil
	}
	cmds := make([]tea.Cmd, 0, len(c.perms))
	for _, req := range c.perms {
		cmds = append(cmds, chatCancelPermCmd(p.id, p.sess, req))
	}
	c.perms = nil
	c.clearPermView()
	return tea.Batch(cmds...)
}

// turnBlocked reports whether no turn can run on chat pane p because its agent
// has exited. It then clears the busy and attaching states and says so in the
// transcript. A claude pane with no process is not blocked: its next prompt
// starts the process again.
func turnBlocked(p *pane) bool {
	c := p.chat
	if !p.exited && (c.claude != nil || c.client != nil) {
		return false
	}
	c.busy = false
	c.attaching = false
	c.t.AddNotice(chat.Error, "not sent: the agent has exited")
	return true
}

func (m Model) handleChatTick(msg chatTickMsg) (tea.Model, tea.Cmd) {
	p := m.chatPane(msg.pane, msg.sess)
	if p == nil || !p.chat.busy {
		return m, nil
	}
	p.chat.spin++
	return m, chatTickCmd(msg.pane, msg.sess)
}

// handleChatRestarted stores a claude process that was started again and reads
// its events. A start that failed ends the turn with an error.
func (m Model) handleChatRestarted(msg chatRestartedMsg) (tea.Model, tea.Cmd) {
	p := m.chatPane(msg.pane, msg.sess)
	if p == nil || m.quitting {
		if msg.be == nil {
			return m, nil
		}
		return m, m.retire(msg.be.Close)
	}
	c := p.chat
	if msg.err != nil {
		c.client = nil
		c.busy = false
		c.failed = true
		c.t.AddNotice(chat.Error, "claude could not start: "+msg.err.Error())
		return m, nil
	}
	c.client = msg.be
	return m, chatNextCmd(p.id, p.sess, msg.be)
}

func (m Model) handleChatMode(msg chatModeMsg) (tea.Model, tea.Cmd) {
	if p := m.chatPane(msg.pane, msg.sess); p != nil {
		p.chat.t.SetMode(msg.mode)
	}
	return m, nil
}

func (m Model) handleChatNotice(msg chatNoticeMsg) (tea.Model, tea.Cmd) {
	if p := m.chatPane(msg.pane, msg.sess); p != nil {
		p.chat.t.AddNotice(chat.Error, msg.text)
	}
	return m, nil
}

// chatKey handles a key for a running chat pane of the active tab. Prefix keys
// were already handled by the caller. The input is sized to its text after
// every key, so it grows and shrinks as the user types.
func (m Model) chatKey(i int, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	next, cmd := m.chatKeyPress(i, msg)
	if nm, ok := next.(Model); ok && i < len(nm.cur().panes) {
		if c := nm.cur().panes[i].chat; c != nil {
			c.fitInput()
		}
	}
	return next, cmd
}

// chatKeyPress is chatKey before the input is sized.
func (m Model) chatKeyPress(i int, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := &m.cur().panes[i]
	c := p.chat
	if p.relaunchText != "" {
		// A relaunch is queued and has not sent its message yet: a key typed
		// here cancels it. The key itself is still dropped while not ready.
		p.relaunchText = ""
		m.notice = "auto-resume cancelled: you typed in this pane"
		m.logResume(p, evSkipped, "you typed in this pane: queued relaunch cancelled")
	}
	if !c.ready {
		return m, nil
	}
	if len(c.perms) > 0 {
		return m.permissionKey(i, msg)
	}
	if p.limit != nil && (msg.Paste || msg.Type == tea.KeyRunes || msg.Type == tea.KeyBackspace || msg.Type == tea.KeyEnter) {
		m.typedInPane(p)
	}
	if msg.Paste {
		c.done = false
		var cmd tea.Cmd
		c.input, cmd = c.input.Update(msg)
		return m, tea.Batch(cmd, c.scanFiles(p.id, p.sess, p.dir, c.input.Value(), m.clock()))
	}
	if ps := c.popupFor(c.input.Value()); ps.kind != popupNone {
		switch msg.Type {
		case tea.KeyUp:
			c.sel = max(0, c.sel-1)
			return m, nil
		case tea.KeyDown:
			c.sel = min(max(0, len(ps.items)-1), c.sel+1)
			return m, nil
		case tea.KeyTab:
			if len(ps.items) > 0 {
				c.input.SetValue(completeToken(c.input.Value(), ps, ps.items[min(c.sel, len(ps.items)-1)]))
				c.sel = 0
			}
			return m, nil
		case tea.KeyEsc:
			c.popupOff = true
			return m, nil
		}
	}
	page := max(1, p.rows-1)
	switch msg.Type {
	case tea.KeyEsc, tea.KeyCtrlC:
		if c.busy {
			return m, chatCancelCmd(p.id, p.sess, c.client)
		}
		return m, nil
	case tea.KeyShiftTab:
		return m.cycleMode(i)
	case tea.KeyCtrlO:
		c.expand = !c.expand
		return m, nil
	case tea.KeyPgUp:
		c.scroll += page
		return m, nil
	case tea.KeyPgDown:
		c.scroll = max(0, c.scroll-page)
		return m, nil
	case tea.KeyEnd:
		c.scroll = 0
		return m, nil
	case tea.KeyEnter:
		if msg.Alt {
			c.done = false
			c.input.InsertString("\n")
			return m, nil
		}
		return m.sendPrompt(i)
	}
	c.done = false
	c.popupOff = false
	c.sel = 0
	var cmd tea.Cmd
	c.input, cmd = c.input.Update(msg)
	return m, tea.Batch(cmd, c.scanFiles(p.id, p.sess, p.dir, c.input.Value(), m.clock()))
}

// scanFiles starts a walk of the working directory when the input is typing a
// path and the file list is missing or stale. The result comes back as a
// fileListMsg.
func (c *chatState) scanFiles(pane, sess int, dir, value string, now time.Time) tea.Cmd {
	if !c.needsFileScan(value, now) {
		return nil
	}
	c.filesBusy = true
	return fileListCmd(pane, sess, dir)
}

// handleFileList stores a finished walk for the pane it was started for.
func (m Model) handleFileList(msg fileListMsg) (tea.Model, tea.Cmd) {
	p := m.chatPane(msg.pane, msg.sess)
	if p == nil {
		return m, nil
	}
	c := p.chat
	c.files = msg.files
	c.filesAt = m.clock()
	c.filesBusy = false
	if msg.truncated {
		m.notice = "file list cut at 5000 files: type more of the path"
	}
	return m, nil
}

// sendPrompt sends the input as a new turn. It refuses while a turn runs.
func (m Model) sendPrompt(i int) (tea.Model, tea.Cmd) {
	p := &m.cur().panes[i]
	c := p.chat
	text := strings.TrimSpace(c.input.Value())
	if text == "" {
		return m, nil
	}
	if c.attaching {
		m.notice = "still reading attachments"
		return m, nil
	}
	if c.busy {
		m.notice = "still working: esc cancels the turn"
		return m, nil
	}
	c.input.Reset()
	c.popupOff = false
	c.sel = 0
	if c.claude != nil {
		return m, startTurn(p, text)
	}
	// ACP: @file tokens become content blocks. Nothing is attached to a
	// stream-json pane; claude reads @ mentions itself. Reading the files runs
	// in a tea.Cmd; handleAttachReady starts the turn when it is done.
	if !strings.Contains(text, "@") {
		return m, startTurnBlocks(p, text, nil, nil)
	}
	c.attaching = true
	return m, attachCmd(p.id, p.sess, text, p.dir, c.caps)
}

// handleAttachReady starts the ACP turn once its attachments are built. The
// pane may have closed meanwhile, in which case nothing is sent.
func (m Model) handleAttachReady(msg attachReadyMsg) (tea.Model, tea.Cmd) {
	p := m.chatPane(msg.pane, msg.sess)
	if p == nil {
		return m, nil
	}
	c := p.chat
	c.attaching = false
	if turnBlocked(p) {
		return m, nil
	}
	var blocks []acp.ContentBlock
	if len(msg.att.files) > 0 {
		blocks = msg.att.blocks
	}
	for _, n := range msg.att.notices {
		c.t.AddNotice(chat.Info, n)
	}
	return m, startTurnBlocks(p, msg.text, msg.att.files, blocks)
}

// cycleMode moves to the next of the session's modes. A claude pane has its
// own cycle (cycleClaudeMode).
func (m Model) cycleMode(i int) (tea.Model, tea.Cmd) {
	p := &m.cur().panes[i]
	c := p.chat
	if c.claude != nil {
		return m.cycleClaudeMode(i)
	}
	if len(c.modes) == 0 {
		m.notice = "this agent has no modes"
		return m, nil
	}
	next := c.modes[0].ID
	for k, md := range c.modes {
		if md.ID == c.t.Mode {
			next = c.modes[(k+1)%len(c.modes)].ID
			break
		}
	}
	return m, chatModeCmd(p.id, p.sess, c.client, next)
}

// permissionKey answers the first pending permission request. Keys 1-9 pick
// an option, Esc cancels, v shows the whole request (up and down scroll it).
// Nothing is approved on its own.
func (m Model) permissionKey(i int, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := &m.cur().panes[i]
	c := p.chat
	req := c.perms[0]
	page := max(1, p.rows-1)
	switch msg.Type {
	case tea.KeyEsc:
		c.popPerm()
		return m, chatCancelPermCmd(p.id, p.sess, req)
	case tea.KeyUp:
		if c.permFull {
			c.permScroll = max(0, c.permScroll-1)
		}
		return m, nil
	case tea.KeyDown:
		if c.permFull {
			c.permScroll++
		}
		return m, nil
	case tea.KeyPgUp:
		if c.permFull {
			c.permScroll += page
		}
		return m, nil
	case tea.KeyPgDown:
		if c.permFull {
			c.permScroll = max(0, c.permScroll-page)
		}
		return m, nil
	}
	if msg.Type != tea.KeyRunes || len(msg.Runes) != 1 {
		return m, nil
	}
	r := msg.Runes[0]
	if r == 'v' {
		c.permFull = !c.permFull
		c.permScroll = 0
		return m, nil
	}
	if r < '1' || r > '9' || int(r-'1') >= len(req.Options) {
		return m, nil
	}
	c.popPerm()
	return m, chatRespondCmd(p.id, p.sess, req, req.Options[r-'1'].ID)
}
