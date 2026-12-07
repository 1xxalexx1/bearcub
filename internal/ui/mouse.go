//go:build unix

package ui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/layout"
	"github.com/1xxalexx1/bearcub/internal/pty"
)

// mouseWheelLines is how many transcript lines one wheel notch scrolls a chat pane.
const mouseWheelLines = 3

// MouseOn reports whether mouse capture is wanted: the config `mouse` key, or
// the palette toggle. The program enables it at start (see cmd/bearcub).
func (m Model) MouseOn() bool { return m.mouse }

// toggleMouse turns mouse capture on or off for this run. Off gives the
// terminal back its own selection and wheel; the palette command is the only
// way to change it at run time.
func (m Model) toggleMouse() (Model, tea.Cmd) {
	m.mouse = !m.mouse
	if m.mouse {
		m.notice = "mouse on"
		return m, tea.EnableMouseCellMotion
	}
	m.notice = "mouse off (shift-drag selects text)"
	return m, tea.DisableMouse
}

// handleMouse routes a mouse event. While a quit or close prompt is open, an
// event cancels the prompt and goes nowhere. It is ignored while mouse capture
// is off, and while quitting, the palette or the rename prompt is open. A press or
// wheel on the sidebar column goes to the sidebar; everything else is shifted
// left by the column's width first.
//
// On the focused PTY pane, with the child in a mouse mode, an event inside the
// pane's content goes to the child, in the child's coordinates. Everything
// else is bearcub's: a left press focuses the pane under it (or switches tab on
// the tab bar), and the wheel scrolls a chat transcript or moves a picker's
// cursor.
func (m Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.quitAsk || m.closeAsk.pane != 0 || m.tabAsk.tab != nil || m.restartAsk.pane != 0 || m.sideConfirm.pane != 0 || m.bcast.ask > 0 {
		// An open prompt takes the mouse as no: it is cancelled, and the event goes nowhere.
		return m.cancelPrompt(), nil
	}
	if !m.mouse || m.quitting || m.pal.open || m.renaming || m.dirIn.open || m.help.open || m.resumeView.open || m.bcast.open {
		return m, nil
	}
	t := m.cur()
	if msg.Action == tea.MouseActionPress {
		t.swallow = false // a new press starts afresh, even if a release was lost
	}
	if t.swallow {
		// The rest of a press that only focused a pane: drag and release are not the child's.
		if msg.Action == tea.MouseActionRelease {
			t.swallow = false
		}
		return m, nil
	}
	_, h := m.size()
	top := tabRows(h)
	if side := m.sideCols(); side > 0 {
		if msg.X < side && msg.Y < h-1 {
			return m.sideMouse(msg)
		}
		// The panes and the tab bar are drawn right of the sidebar column.
		msg.X -= side
	}
	if top == 1 && msg.Y == 0 {
		if pressLeft(msg) {
			if i, ok := tabAt(m, m.bounds().W, msg.X); ok {
				m.active = i
			}
		}
		return m, nil
	}
	y := msg.Y - top
	if y < 0 || y >= m.bounds().H {
		return m, nil // the status line, or outside the screen
	}
	id, r, ok := paneAt(m.visibleRects(), msg.X, y)
	if !ok {
		return m, nil
	}
	i := t.index(id)
	p := &t.panes[i]

	inside := msg.X > r.X && msg.X < r.X+r.W-1 && y > r.Y && y < r.Y+r.H-1
	if id == t.focus && inside && p.running() && p.session.Emulator().MouseMode() {
		if ev, ok := childMouse(msg, msg.X-(r.X+1), y-(r.Y+1)); ok {
			if b := p.session.Emulator().EncodeMouse(ev); len(b) > 0 {
				// A press the agent receives is input, as a key is. A wheel turn is not:
				// it scrolls, and the pending resume stays.
				if msg.Action == tea.MouseActionPress && !tea.MouseEvent(msg).IsWheel() {
					m.typedInPane(p)
				}
				p.session.Input(b)
			}
			return m, nil
		}
	}

	switch {
	case pressLeft(msg):
		wasFocused := t.focus == id
		if !wasFocused {
			t.swallow = true
		}
		t.focus = id
		cmd := m.syncSizes()
		if p.kind == kindPicker {
			if c := m.pickerPress(i, r, msg.X, y, wasFocused); c != nil {
				cmd = tea.Batch(cmd, c)
			}
		}
		return m, cmd
	case tea.MouseEvent(msg).IsWheel() && msg.Action == tea.MouseActionPress:
		up := msg.Button == tea.MouseButtonWheelUp
		switch {
		case p.kind == kindChat && p.chat != nil:
			if up {
				p.chat.scroll += mouseWheelLines
			} else {
				p.chat.scroll = max(0, p.chat.scroll-mouseWheelLines)
			}
		case p.kind == kindPicker:
			dir := 1
			if up {
				dir = -1
			}
			rows := m.rows()
			p.selectRow(rows, moveCursor(rows, resolveCursor(rows, *p), dir))
		case p.kind == kindSession:
			return m.sessionWheel(id, up), nil
		}
	}
	return m, nil
}

// pickerPress handles a left press on picker pane i of the active tab, whose
// border-inclusive rect is r and whose press is at (x, y) in the pane area. A
// press on an agent line moves the cursor there. A press on the line the cursor
// already rests on, in a pane that already had focus, launches it, as Enter
// does. The divider, the header, hint and notice lines, and the border do
// nothing here. Focus is the caller's business.
func (m *Model) pickerPress(i int, r layout.Rect, x, y int, wasFocused bool) tea.Cmd {
	if x <= r.X || x >= r.X+r.W-1 || y <= r.Y || y >= r.Y+r.H-1 {
		return nil
	}
	p := &m.cur().panes[i]
	ri, ok := m.pickerRowAt(*p, max(1, r.W-2), max(1, r.H-2), y-(r.Y+1))
	if !ok {
		return nil
	}
	if wasFocused && resolveCursor(m.rows(), *p) == ri {
		return m.launch(i)
	}
	p.selectRow(m.rows(), ri)
	return nil
}

// pickerRowAt is the index in m.rows() of the agent line drawn on line of a
// picker pane (0 is the top inner line) in ih lines of inner width iw. It
// follows the same scrolling as pickerLines. It reports false for a line that
// is not an agent line, or one below the pane's bottom.
func (m Model) pickerRowAt(p pane, iw, ih, line int) (int, bool) {
	if line < 0 || line >= ih {
		return 0, false
	}
	pl := m.pickerList(p, iw)
	idx := pickerWindow(len(pl.lines), pl.cursorLine, ih) + line
	if idx >= len(pl.lines) {
		return 0, false
	}
	ri := pl.rowAt[idx]
	return ri, ri >= 0
}

// pressLeft reports a left button press.
func pressLeft(msg tea.MouseMsg) bool {
	return msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft
}

// paneAt returns the pane whose rect (border included) covers cell (x, y) of
// the pane area.
func paneAt(rects map[int]layout.Rect, x, y int) (int, layout.Rect, bool) {
	for id, r := range rects {
		if x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H {
			return id, r, true
		}
	}
	return 0, layout.Rect{}, false
}

// childMouse turns a Bubble Tea mouse event into the child's event at cell
// (x, y) of the child's screen. It reports false for buttons a terminal does
// not report (the sideways wheel, back and forward).
func childMouse(msg tea.MouseMsg, x, y int) (pty.MouseEvent, bool) {
	ev := pty.MouseEvent{X: x, Y: y}
	switch msg.Action {
	case tea.MouseActionPress:
		ev.Action = pty.MousePress
	case tea.MouseActionRelease:
		ev.Action = pty.MouseRelease
	case tea.MouseActionMotion:
		ev.Action = pty.MouseMotion
	}
	switch msg.Button {
	case tea.MouseButtonNone:
		ev.Button = pty.MouseNone
	case tea.MouseButtonLeft:
		ev.Button = pty.MouseLeft
	case tea.MouseButtonMiddle:
		ev.Button = pty.MouseMiddle
	case tea.MouseButtonRight:
		ev.Button = pty.MouseRight
	case tea.MouseButtonWheelUp:
		ev.Button = pty.MouseWheelUp
	case tea.MouseButtonWheelDown:
		ev.Button = pty.MouseWheelDown
	default:
		return pty.MouseEvent{}, false
	}
	return ev, true
}

// resize moves the divider on the focused pane's edge facing d, in the active
// tab. Zoom shows one pane, so resizing is refused while zoomed.
func (m Model) resize(d layout.Direction) (tea.Model, tea.Cmd) {
	t := m.cur()
	if t.zoom {
		m.notice = "unzoom to resize"
		return m, nil
	}
	root, ok := layout.Resize(t.root, m.bounds(), t.focus, d)
	if !ok {
		return m, nil
	}
	t.root = root
	cmd := m.syncSizes()
	return m, cmd
}

// equalise gives every pane of the active tab an equal share of the splits
// that contain it.
func (m Model) equalise() (tea.Model, tea.Cmd) {
	t := m.cur()
	t.root = layout.Equalize(t.root, m.bounds())
	cmd := m.syncSizes()
	return m, cmd
}
