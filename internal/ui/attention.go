//go:build unix

package ui

// Attention: telling the user which pane needs them. Each pane's badge is
// mapped to an attention kind after every message. A change into waiting,
// limited, done or error is an event. An event for a pane the user is not
// looking at (not the focused pane of the active tab) is delivered through
// the enabled channels: the BEL, notify-send, and the unseen flag that
// underlines the tab. Delivery is rate limited per pane (config `quiet_seconds`).
// Nothing here runs I/O directly: channels are tea.Cmd values.

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/notify"
	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/pty"
	"github.com/1xxalexx1/bearcub/internal/resume"
)

// attention is the attention kind of a pane. attnNone means nothing to report.
type attention int

const (
	attnNone attention = iota
	attnWaiting
	attnLimited
	attnDone
	attnError
	attnResumed // auto-resume sent its message or relaunched the agent
	attnGaveUp  // auto-resume stopped: max attempts or a spend cap
)

// ptyIdleDoneAfter is how long a PTY agent must have been working, without a
// pause, before going idle counts as done (config pty_idle_done).
const ptyIdleDoneAfter = 20 * time.Second

// notifyTimeout bounds one desktop notification run.
const notifyTimeout = 5 * time.Second

// Defaults used by New. Tests replace them so they never make a sound, never
// read the user's config and never run the real notify-send.
var (
	defaultBellOut   io.Writer = os.Stdout
	defaultLookPath            = exec.LookPath
	defaultRunNotify           = runNotifySend
)

// loadNotifyConfig reads the [notify] section. Tests replace it.
var loadNotifyConfig = readNotifyConfig

// readNotifyConfig reads [notify] from config.toml. A missing file gives the defaults.
func readNotifyConfig() (notify.Config, error) {
	path, err := resume.DefaultPath()
	if err != nil {
		return notify.Defaults(), err
	}
	data, err := presets.ReadCapped(path)
	if errors.Is(err, fs.ErrNotExist) {
		return notify.Defaults(), nil
	}
	if err != nil {
		return notify.Defaults(), err
	}
	return notify.Parse(string(data))
}

// attentionOf maps a badge to the attention kind it reports.
func attentionOf(b badge) attention {
	switch b {
	case badgeWaiting:
		return attnWaiting
	case badgeLimited:
		return attnLimited
	case badgeError:
		return attnError
	case badgeDone:
		return attnDone
	}
	return attnNone
}

// event is the config event kind for a.
func (a attention) event() notify.Event {
	switch a {
	case attnWaiting:
		return notify.Waiting
	case attnDone:
		return notify.Done
	case attnError:
		return notify.Error
	case attnResumed:
		return notify.Resumed
	case attnGaveUp:
		return notify.GaveUp
	}
	return notify.Limit
}

// notifyPane queues an explicit event for p. The attention pass after the
// current message raises it (attend). body is the detail after "agent in tab".
func notifyPane(p *pane, k attention, body string) {
	p.note, p.noteBody = k, body
}

// Update handles a message and then the attention pass: every pane whose
// attention kind changed, or that has an explicit event, is announced.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	before := m.focusedSession()
	next, cmd := m.update(msg)
	nm := next.(Model)
	nm.reportPaneFocus(before)
	extra := nm.attend()
	title := nm.syncWindowTitle()
	count := nm.armCountdown()
	if extra == nil && title == nil && count == nil {
		return nm, cmd
	}
	return nm, tea.Batch(cmd, extra, title, count)
}

// visibleFocused reports whether pane id of tab ti is the focused pane of the
// active tab.
func (m Model) visibleFocused(ti int, t *tab, id int) bool {
	return ti == m.active && id == t.focus
}

// looking reports whether the user is looking at pane id of tab ti: it is the
// focused pane of the active tab and the terminal window has focus. A blurred
// window is not looked at, so its visible pane notifies like a background one.
func (m Model) looking(ti int, t *tab, id int) bool {
	return m.termFocused && m.visibleFocused(ti, t, id)
}

// FocusTrackingOn reports whether focus reporting is asked for (config
// focus_tracking). The program options turn it on with the terminal.
func (m Model) FocusTrackingOn() bool { return m.notifyCfg.FocusTracking }

// terminalFocus records a focus change of the terminal window. The attention
// pass that follows marks the visible pane as seen on focus. The focused pane
// gets CSI I or CSI O if its child asked for focus events. A terminal that
// never reports focus never gets here.
func (m Model) terminalFocus(focused bool) (tea.Model, tea.Cmd) {
	m.termFocused = focused
	if s := m.focusedSession(); s != nil {
		sendFocus(s, focused)
	}
	return m, nil
}

// focusedSession is the session of the focused pane of the active tab when
// that pane is running, else nil.
func (m Model) focusedSession() *pty.Session {
	if _, p := m.focusedPane(); p != nil && p.running() {
		return p.session
	}
	return nil
}

// sendFocus sends CSI I (focused) or CSI O to s, only when its child turned on
// focus event reporting (DECSET 1004).
func sendFocus(s *pty.Session, focused bool) {
	e := s.Emulator()
	if !e.FocusReportingEnabled() {
		return
	}
	if focused {
		e.Focus()
	} else {
		e.Blur()
	}
}

// reportPaneFocus is the one place that reports a pane switch to children. It
// runs after every message. When the focused PTY pane changed from prev while
// the terminal has focus, the old child gets CSI O and the new one CSI I, each
// only if it asked for 1004. A pane closed by the change gets nothing. While
// the terminal is blurred the focused child already got CSI O from the blur,
// so nothing is sent.
func (m Model) reportPaneFocus(prev *pty.Session) {
	cur := m.focusedSession()
	if prev == cur || !m.termFocused {
		return
	}
	if prev != nil && m.runningSession(prev) {
		sendFocus(prev, false)
	}
	if cur != nil {
		sendFocus(cur, true)
	}
}

// runningSession reports whether s is the session of a running pane still in
// the model.
func (m Model) runningSession(s *pty.Session) bool {
	for _, t := range m.tabs {
		for _, p := range t.panes {
			if p.session == s && p.running() {
				return true
			}
		}
	}
	return false
}

// attend runs the attention pass over every pane of every tab. A queued
// explicit event (notifyPane) is announced first, then the badge change of the
// same pass, if any. A queued gave_up subsumes a same-pass change to limited,
// but only when the gave_up announce actually went out (not off in `on`, not
// quiet-limited, not seen): then the give-up is the one notice. Otherwise the
// limit is announced as usual, so the user hears about it. The pane's attn and
// unseen state follow the limit change either way. A queued resumed subsumes nothing.
func (m *Model) attend() tea.Cmd {
	now := m.clock()
	var cmds []tea.Cmd
	for ti, t := range m.tabs {
		for pi := range t.panes {
			p := &t.panes[pi]
			seen := m.looking(ti, t, p.id)
			if seen {
				p.unseen = false
			}
			k := attentionOf(paneBadge(*p))
			changed := k != p.attn
			if changed {
				p.attn, p.attnAt = k, now
			}
			subsumed := false
			if p.note != attnNone {
				cmd, sent := m.announce(t, ti, p, p.note, seen, p.noteBody)
				cmds = append(cmds, cmd)
				subsumed = sent && p.note == attnGaveUp && k == attnLimited
				p.note, p.noteBody = attnNone, ""
			}
			if changed && k != attnNone && !subsumed {
				cmd, _ := m.announce(t, ti, p, k, seen, "")
				cmds = append(cmds, cmd)
			}
		}
	}
	return tea.Batch(cmds...)
}

// announce handles one event for pane p of tab t (index ti). A done or error
// the user has not seen is flagged on the tab until they visit the pane. The
// channels run only for a pane that is not visible and focused, and only when
// the event kind is enabled and the pane is outside its quiet period for that
// kind. detail is the text after "agent in tab" in a desktop notification. sent
// reports whether the event went out: a channel was run for it.
func (m *Model) announce(t *tab, ti int, p *pane, k attention, seen bool, detail string) (cmd tea.Cmd, sent bool) {
	if seen {
		return nil, false
	}
	if k == attnDone || k == attnError {
		p.unseen = true
	}
	ev := k.event()
	if !m.notifyCfg.Enabled(ev) || !m.notifyLimit.Allow(p.id, ev, m.clock()) {
		return nil, false
	}
	detail = notify.WithSuppressed(detail, m.notifyLimit.TakeSuppressed())
	var cmds []tea.Cmd
	if m.notifyCfg.Bell {
		cmds = append(cmds, bellCmd(m.bellOut))
	}
	if m.notifyCfg.Desktop {
		prog, ok := notify.Select(m.goos, m.lookPath)
		if !ok {
			m.notice = "notify: no desktop notifier on PATH (" + notify.BackendName(m.goos) + ")"
		} else {
			title, body := notify.MessageDetail(p.name, tabName(t, ti), ev, detail)
			run := m.runNotify
			args := prog.Args(title, body)
			path := prog.Path
			cmds = append(cmds, runCmd(func() { _ = run(path, args...) }))
		}
	}
	return tea.Batch(cmds...), len(cmds) > 0
}

// bellCmd writes one BEL byte to w. BEL is a control character that moves no
// cursor and draws nothing, and it cannot occur inside a UTF-8 sequence. Bubble
// Tea's renderer writes whole frames of cursor moves and SGR codes, so a BEL
// written between or inside those writes is ignored by the terminal instead of
// corrupting the frame. Nothing else is written.
func bellCmd(w io.Writer) tea.Cmd {
	return runCmd(func() { _, _ = w.Write([]byte{'\a'}) })
}

// runNotifySend runs a desktop notification program (notify-send or osascript)
// with args and no shell. Its output is dropped.
func runNotifySend(path string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), notifyTimeout)
	defer cancel()
	return exec.CommandContext(ctx, path, args...).Run()
}

// needsAttention reports whether a pane is waiting for the user: a permission
// prompt or a limit is open, or a done or error has not been seen.
func needsAttention(p pane) bool {
	return p.unseen || p.attn == attnWaiting || p.attn == attnLimited
}

// tabUnseen reports whether any pane of t has an unseen done or error.
func tabUnseen(t *tab) bool {
	for _, p := range t.panes {
		if p.unseen {
			return true
		}
	}
	return false
}

// jumpAttention switches to the oldest pane that needs attention and focuses
// it. The pane the user is already looking at is skipped. With nothing to
// jump to it says so.
func (m Model) jumpAttention() (tea.Model, tea.Cmd) {
	bt, bp := -1, -1
	for ti, t := range m.tabs {
		for pi, p := range t.panes {
			if !needsAttention(p) || m.looking(ti, t, p.id) {
				continue
			}
			if bt < 0 || p.attnAt.Before(m.tabs[bt].panes[bp].attnAt) {
				bt, bp = ti, pi
			}
		}
	}
	if bt < 0 {
		m.notice = "nothing needs attention"
		return m, nil
	}
	t := m.tabs[bt]
	m.active = bt
	t.focus = t.panes[bp].id
	cmd := m.syncSizes()
	return m, cmd
}
