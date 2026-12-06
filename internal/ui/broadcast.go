//go:build unix

package ui

// Broadcast prompt (prefix b, or the palette): one prompt sent to several agent
// panes of the current tab. The box has the prompt input (a textarea, as in a
// chat pane) and a checklist of the tab's chat panes and running PTY agent
// panes. Idle chat panes start checked; PTY agent panes start unchecked (opt-in
// per send). Busy, waiting, limited or ended panes are listed but disabled.
// A chat pane gets the prompt through startTurn, the same path as a typed
// prompt, so permissions, auto-resume and limits behave as usual. A PTY pane
// gets it typed in (pty.Session.Submit: bracketed paste when the child enabled
// mode 2004, then Enter), after a y/n question when any PTY pane will get it.
// The box takes every key while open.

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const (
	bcastMaxW      = 72
	bcastInputRows = 4
	// bcastFixedRows is the box height without the checklist: borders, the
	// prompt label, the input, a separator and the checklist header.
	bcastFixedRows = 9
)

// broadcastState is the box. checked is keyed by pane ID. focusList is true
// when keys go to the checklist instead of the input. ask is the number of
// PTY agent panes the open send question (y/n) is about; 0 means no question.
type broadcastState struct {
	open      bool
	input     textarea.Model
	focusList bool
	cursor    int
	checked   map[int]bool
	ask       int
}

// bcastRow is one pane of the tab as the checklist shows it. agent is true
// for a PTY agent pane, false for a chat pane. idle means the pane can take
// the prompt now; state is the word shown for it (the reason when not idle).
type bcastRow struct {
	id    int
	label string
	idle  bool
	state string
	agent bool
}

// paneIdle reports whether a chat pane can take a new prompt now, and the
// word the checklist shows for it.
func paneIdle(p pane) (bool, string) {
	switch {
	case p.kind != kindChat || p.chat == nil:
		return false, "not a chat"
	case p.exited:
		return false, "ended"
	case !p.chat.ready:
		return false, "starting"
	case len(p.chat.perms) > 0:
		return false, "waiting"
	case p.limit != nil:
		return false, "limited"
	case p.chat.busy:
		return false, "working"
	}
	return true, "idle"
}

// agentReady reports whether a running PTY agent pane can take text now, and
// the word the checklist shows for it. A pane that is working, waiting for a
// permission, limited, or showing a y/n or numbered question is not ready: text
// typed into it would be read as an answer or cut into a running turn. Multi-line
// text needs a child that enabled bracketed paste.
func agentReady(p pane, text string) (bool, string) {
	if !p.running() {
		return false, "ended"
	}
	switch paneBadge(p) {
	case badgeWorking:
		return false, "working"
	case badgeWaiting:
		return false, "waiting"
	case badgeLimited:
		return false, "limited"
	}
	if choiceShown(screenWindow(&p)) {
		return false, "asking a question"
	}
	if strings.Contains(text, "\n") && !p.session.Emulator().BracketedPaste() {
		return false, "multi-line needs bracketed paste"
	}
	return true, "idle"
}

// chatLabel is the name of a chat pane: its agent title, else its agent name.
func chatLabel(p pane) string {
	if p.chat != nil && p.chat.title != "" {
		return p.chat.title
	}
	return p.name
}

// bcastRows lists the agent panes of the active tab, in tab order, for the
// prompt in the box. Live state, computed from the model each time.
func bcastRows(m Model) []bcastRow {
	return bcastRowsFor(m, strings.TrimSpace(m.bcast.input.Value()))
}

// bcastRowsFor lists the chat panes and running PTY agent panes of the active
// tab, in tab order, as they would take text now.
func bcastRowsFor(m Model, text string) []bcastRow {
	var out []bcastRow
	for _, p := range m.cur().panes {
		switch {
		case p.kind == kindChat && p.chat != nil:
			idle, st := paneIdle(p)
			out = append(out, bcastRow{id: p.id, label: chatLabel(p), idle: idle, state: st})
		case p.kind == kindSession && p.running():
			idle, st := agentReady(p, text)
			out = append(out, bcastRow{id: p.id, label: p.name, idle: idle, state: st, agent: true})
		}
	}
	return out
}

// openBroadcast opens the box with every idle chat pane checked. A tab with no
// chat or running agent pane gets a notice instead.
func (m Model) openBroadcast() (Model, tea.Cmd) {
	rows := bcastRowsFor(m, "")
	if len(rows) == 0 {
		m.notice = "no agent panes in this tab"
		return m, nil
	}
	in := textarea.New()
	in.ShowLineNumbers = false
	in.Prompt = "› "
	in.CharLimit = 0
	in.Placeholder = "prompt for the checked panes · enter sends"
	in.FocusedStyle = m.theme.Input
	in.BlurredStyle = m.theme.InputBlur
	in.SetHeight(bcastInputRows)
	in.SetWidth(bcastInnerW(m))
	_ = in.Focus()

	checked := map[int]bool{}
	for _, r := range rows {
		if r.idle && !r.agent {
			checked[r.id] = true
		}
	}
	m.bcast = broadcastState{open: true, input: in, checked: checked}
	return m, nil
}

// bcastBoxW is the box width on a screen w cells wide.
func bcastBoxW(w int) int { return min(bcastMaxW, w) }

// bcastInnerW is the text width inside the box.
func bcastInnerW(m Model) int { return max(1, bcastBoxW(m.width)-4) }

// bcastKey handles a key while the box is open.
func (m Model) bcastKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	b := &m.bcast
	rows := bcastRows(m)
	switch {
	case msg.Type == tea.KeyEsc:
		m.bcast = broadcastState{}
		return m, nil
	case msg.Type == tea.KeyEnter && !msg.Alt:
		return m.bcastEnter()
	case msg.Type == tea.KeyTab:
		b.focusList = !b.focusList
		if b.focusList {
			b.input.Blur()
		} else {
			_ = b.input.Focus()
		}
		return m, nil
	}
	if b.focusList {
		return m.bcastListKey(msg, rows), nil
	}
	if msg.Type == tea.KeyEnter && msg.Alt {
		b.input.InsertString("\n")
		return m, nil
	}
	b.input.SetWidth(bcastInnerW(m))
	var cmd tea.Cmd
	b.input, cmd = b.input.Update(msg)
	return m, cmd
}

// bcastListKey moves the checklist cursor, checks a pane (space) or all idle
// chat panes (a). Only idle panes can be checked.
func (m Model) bcastListKey(msg tea.KeyMsg, rows []bcastRow) Model {
	b := &m.bcast
	n := len(rows)
	switch s := msg.String(); s {
	case "up", "k":
		b.cursor--
	case "down", "j":
		b.cursor++
	case " ", "space":
		if b.cursor >= 0 && b.cursor < n && rows[b.cursor].idle {
			id := rows[b.cursor].id
			b.checked[id] = !b.checked[id]
		}
	case "a":
		// a bulk-checks the idle chat panes only: PTY agents are opt-in per send.
		allChecked := true
		for _, r := range rows {
			if r.idle && !r.agent && !b.checked[r.id] {
				allChecked = false
			}
		}
		for _, r := range rows {
			if r.idle && !r.agent {
				b.checked[r.id] = !allChecked
			}
		}
	}
	b.cursor = max(0, min(b.cursor, n-1))
	return m
}

// bcastEnter sends the prompt. When a PTY agent pane is checked and will take
// the prompt now, it asks y/n first; the box stays open with its checks until
// the answer.
func (m Model) bcastEnter() (tea.Model, tea.Cmd) {
	text := strings.TrimSpace(m.bcast.input.Value())
	if text == "" {
		return m.sendBroadcast()
	}
	n := 0
	for _, r := range bcastRowsFor(m, text) {
		if r.agent && r.idle && m.bcast.checked[r.id] {
			n++
		}
	}
	if n == 0 {
		return m.sendBroadcast()
	}
	m.bcast.ask = n
	return m, nil
}

// sendQuestion is the y/n question before a send to n PTY agent panes.
func sendQuestion(n int) string {
	return fmt.Sprintf("send to %d agent %s? y/n", n, plural(n, "pane", "panes"))
}

// sendBroadcast sends the prompt to every checked pane that is ready now. The
// readiness is checked again here, since a pane may have changed while the box
// was open: a checked pane that is busy by now is skipped and counted, with its
// reason for PTY panes. The box closes when something was sent; otherwise it
// stays open with a notice.
func (m Model) sendBroadcast() (tea.Model, tea.Cmd) {
	text := strings.TrimSpace(m.bcast.input.Value())
	if text == "" {
		m.notice = "broadcast: type a prompt first"
		return m, nil
	}
	t := m.cur()
	var cmds []tea.Cmd
	sent, busy := 0, 0
	var agentSkips []string
	for _, r := range bcastRowsFor(m, text) {
		if !m.bcast.checked[r.id] {
			continue
		}
		if !r.idle {
			if r.agent {
				agentSkips = append(agentSkips, r.label+": "+r.state)
			} else {
				busy++
			}
			continue
		}
		i := t.index(r.id)
		if i < 0 {
			continue
		}
		if r.agent {
			t.panes[i].session.Submit(text)
		} else {
			cmds = append(cmds, startTurn(&t.panes[i], text))
		}
		sent++
	}
	if sent == 0 {
		m.notice = "broadcast: no idle pane is checked" + skipNotice(busy, agentSkips)
		return m, nil
	}
	m.bcast = broadcastState{}
	m.notice = fmt.Sprintf("sent to %d %s", sent, plural(sent, "pane", "panes")) + skipNotice(busy, agentSkips)
	return m, tea.Batch(cmds...)
}

// skipNotice is the tail of the notice for checked panes that were skipped:
// busy chat panes, and PTY panes with the reason each was skipped.
func skipNotice(busy int, agents []string) string {
	switch {
	case busy == 0 && len(agents) == 0:
		return ""
	case len(agents) == 0:
		return fmt.Sprintf(", skipped %d busy", busy)
	case busy == 0:
		return fmt.Sprintf(", skipped %d (%s)", len(agents), strings.Join(agents, ", "))
	}
	return fmt.Sprintf(", skipped %d (%d busy, %s)", busy+len(agents), busy, strings.Join(agents, ", "))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// overlayBroadcast draws the box over the frame, centred above the status line.
// It returns the frame unchanged when the screen is too small for the box.
func overlayBroadcast(frame []string, m Model, w, h int) []string {
	bw := bcastBoxW(w)
	if bw < 8 || h < bcastFixedRows+2 || len(frame) != h {
		return frame
	}
	rows := bcastRows(m)
	bh := min(h-1, bcastFixedRows+max(1, len(rows)))
	box := bcastBox(m, bw, bh, rows)
	x, y := (w-bw)/2, (h-1-bh)/2
	out := append([]string(nil), frame...)
	for k, line := range box {
		out[y+k] = spliceLine(frame[y+k], x, line, w)
	}
	return out
}

// bcastBox returns the bh lines of the box, each bw cells wide.
func bcastBox(m Model, bw, bh int, rows []bcastRow) []string {
	inner := bw - 2
	th := m.theme
	b := m.bcast

	border := func(l, fill, r string) string {
		return th.PaletteBorder.Render(l + strings.Repeat(fill, inner) + r)
	}
	side := func(s string) string {
		return th.PaletteBorder.Render("│") + padCells(s, inner) + th.PaletteBorder.Render("│")
	}

	var body []string
	body = append(body, side(" prompt"))
	in := strings.Split(b.input.View(), "\n")
	for k := 0; k < bcastInputRows; k++ {
		line := ""
		if k < len(in) {
			line = in[k]
		}
		body = append(body, side(" "+line))
	}
	body = append(body, side(strings.Repeat("─", inner)))
	body = append(body, side(" panes in this tab · space check · a all idle · tab list"))

	listRows := max(0, bh-bcastFixedRows)
	if len(rows) == 0 {
		body = append(body, side(" no agent panes"))
	}
	start := 0
	if b.cursor >= listRows && listRows > 0 {
		start = b.cursor - listRows + 1
	}
	for k := start; k < len(rows) && len(body) < bh-1; k++ {
		r := rows[k]
		mark := "[ ]"
		if r.idle && b.checked[r.id] {
			mark = "[x]"
		}
		line := fmt.Sprintf(" %s %s · %s", mark, r.label, r.state)
		line = padCells(line, inner)
		switch {
		case !r.idle:
			line = th.Dim.Render(line)
		case b.focusList && k == b.cursor:
			line = th.PaletteSel.Render(line)
		}
		body = append(body, th.PaletteBorder.Render("│")+line+th.PaletteBorder.Render("│"))
	}
	for len(body) < bh-1 {
		body = append(body, side(""))
	}

	out := []string{border("╭", "─", "╮")}
	out = append(out, body[:min(len(body), bh-1)]...)
	out = append(out, border("╰", "─", "╯"))
	for i := range out {
		out[i] = padCells(ansi.Truncate(out[i], bw, ""), bw)
	}
	return out
}

// broadcastStatusText is the key hint line while the box is open.
func broadcastStatusText(m Model) string {
	if m.bcast.focusList {
		return " broadcast · list: up/down move · space check · a all idle · tab prompt · enter send · esc close"
	}
	return " broadcast · enter send · alt+enter newline · tab pane list · esc close"
}
