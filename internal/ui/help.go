//go:build unix

package ui

// The help overlay (prefix ?): every key binding, grouped, plus the config
// file and the sections in use. It takes every key while open; esc or q
// closes it, j/k and the page keys scroll it. The command group is generated
// from the palette registry (staticCommands), so command hints cannot drift.
// The prefix group is a table that a test checks against those hints. Reading
// config.toml is I/O, so it runs in a Cmd; View only renders what it got.

import (
	"errors"
	"os"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/safefile"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// keyBinding is one line of the help: the keys and what they do.
type keyBinding struct{ keys, desc string }

// prefixBindings lists every prefix key. Keys are templates: {prefix} stands
// for the configured prefix name (expandBindings). Every hint the palette shows as
// "{prefix} X" must appear here (TestPrefixBindingsCoverPaletteHints), and every
// key prefixKey handles must have a row, with no row for a key it does not
// handle (TestPrefixKeysHaveHelpRows).
var prefixBindings = []keyBinding{
	{"{prefix} |", "split side by side"},
	{"{prefix} -", "split stacked"},
	{"{prefix} h", "focus the pane to the left (arrow keys work too)"},
	{"{prefix} j", "focus the pane below"},
	{"{prefix} k", "focus the pane above"},
	{"{prefix} l", "focus the pane to the right"},
	{"{prefix} H", "grow the focused pane left (moves the divider 5%)"},
	{"{prefix} J", "grow the focused pane down"},
	{"{prefix} K", "grow the focused pane up"},
	{"{prefix} L", "grow the focused pane right"},
	{"{prefix} =", "equalise the splits of the tab"},
	{"{prefix} z", "zoom the focused pane (toggle)"},
	{"{prefix} x", "close the focused pane (y confirms when it is running)"},
	{"{prefix} r", "restart the focused pane's agent in place (y confirms when it is running)"},
	{"{prefix} c", "new tab"},
	{"{prefix} n", "next tab"},
	{"{prefix} p", "previous tab"},
	{"{prefix} 1-9", "jump to tab"},
	{"{prefix} ,", "rename the tab"},
	{"{prefix} &", "close the tab"},
	{"{prefix} <", "move the tab left (numbers follow the order)"},
	{"{prefix} >", "move the tab right"},
	{"{prefix} {", "swap the focused pane with the previous pane (layout order)"},
	{"{prefix} }", "swap the focused pane with the next pane"},
	{"{prefix} !", "break the focused pane out into a new tab (the session keeps running)"},
	{"{prefix} a", "jump to the oldest pane that needs attention"},
	{"{prefix} s", "show or hide the session sidebar"},
	{"{prefix} S", "focus the sidebar (enter or esc returns to the panes)"},
	{"{prefix} R", "toggle auto-resume after usage limits for this pane"},
	{"{prefix} [", "scrollback: enter copy mode on the focused agent pane"},
	{"{prefix} C", "config manager pane"},
	{"{prefix} b", "broadcast a prompt to the agent panes of this tab"},
	{"{prefix} :", "command palette"},
	{"{prefix} ?", "this help"},
	{"{prefix} q", "quit and stop the agents (y confirms when any is live; saves the layout)"},
	{"{prefix} {prefix}", "send a literal {prefix} to the focused agent"},
}

// helpState is the overlay: open, the scroll offset in lines, and the config
// read from the file (cfg, once loaded is true).
type helpState struct {
	open   bool
	scroll int
	loaded bool
	cfg    helpConfig
}

// helpConfig is what the help shows about config.toml: its path, whether it
// was found, and which known sections it sets.
type helpConfig struct {
	path     string
	state    string
	sections []string
}

// helpConfigMsg carries the config read by readHelpConfigCmd.
type helpConfigMsg struct{ cfg helpConfig }

// helpSections are the config.toml keys the app reads.
var helpSections = []string{"prefix", "theme", "mouse", "notify", "resume", "agent", "sidebar", "sidebar_width", "scrollback", "confirm_quit", "confirm_close", "window_title"}

// openHelp opens the overlay and starts reading config.toml.
func (m Model) openHelp() (Model, tea.Cmd) {
	m.help = helpState{open: true}
	return m, readHelpConfigCmd()
}

// readHelpConfigCmd reads config.toml off the update loop.
func readHelpConfigCmd() tea.Cmd {
	return func() tea.Msg { return helpConfigMsg{cfg: readHelpConfig()} }
}

// readHelpConfig looks at the config file. A missing file means defaults.
func readHelpConfig() helpConfig {
	path, err := resume.DefaultPath()
	if err != nil {
		return helpConfig{state: "no home directory: config.toml not located"}
	}
	c := helpConfig{path: path}
	data, err := safefile.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		c.state = "not found: defaults in use"
		return c
	case err != nil:
		c.state = "unreadable: " + err.Error()
		return c
	}
	c.state = "found"
	for _, k := range helpSections {
		_, ok, err := topLevel(string(data), k)
		if err != nil {
			c.state = "invalid TOML: defaults in use"
			c.sections = nil
			return c
		}
		if ok {
			c.sections = append(c.sections, k)
		}
	}
	return c
}

// helpKey handles a key while the overlay is open.
func (m Model) helpKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	page := max(1, m.helpBodyRows())
	last := max(0, len(helpContent(m))-page)
	switch msg.String() {
	case "esc", "q":
		m.help = helpState{}
	case "j", "down":
		m.help.scroll++
	case "k", "up":
		m.help.scroll--
	case "pgdown", "ctrl+f", " ":
		m.help.scroll += page
	case "pgup", "ctrl+b":
		m.help.scroll -= page
	case "g", "home":
		m.help.scroll = 0
	case "G", "end":
		m.help.scroll = last
	}
	m.help.scroll = max(0, min(m.help.scroll, last))
	return m, nil
}

// relayoutOverlays brings an open overlay in line with a new screen size. The
// help body wraps in View, so only its scroll offset can be out of range; the
// broadcast prompt keeps its own wrap width, which is set here.
func (m Model) relayoutOverlays() Model {
	if m.resumeView.open {
		last := max(0, m.resumeLogCount()-max(1, m.resumeLogRows()))
		m.resumeView.scroll = max(0, min(m.resumeView.scroll, last))
	}
	if m.help.open {
		last := max(0, len(helpContent(m))-max(1, m.helpBodyRows()))
		m.help.scroll = max(0, min(m.help.scroll, last))
	}
	if m.bcast.open {
		m.bcast.input.SetWidth(bcastInnerW(m))
	}
	return m
}

// helpBodyRows is the number of text rows the overlay shows: the screen less
// the title row and the status line.
func (m Model) helpBodyRows() int {
	return max(0, m.height-2)
}

// helpContent is every line of the overlay, wrapped to the screen width.
func helpContent(m Model) []string {
	w := m.width
	if w <= 0 {
		w = defaultCols
	}
	th := m.theme
	name := m.prefixName()
	var out []string
	group := func(title string, rows []keyBinding) {
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, ansi.Truncate(th.Head.Render(title), w, ""))
		keyW := helpKeyWidth(rows, w)
		for _, b := range rows {
			out = append(out, helpRow(th, b.keys, b.desc, keyW, w)...)
		}
	}

	group("Config (~/.config/bearcub/config.toml, or XDG_CONFIG_HOME)", helpConfigRows(m))

	group(expandPrefix("Prefix keys ({prefix}, then the key)", name), expandBindings(prefixBindings, name))

	group(expandPrefix("Copy mode ({prefix} [, or the wheel over an agent pane that is not in mouse mode)", name), m.dropShadowed([]keyBinding{
		{"k / j, up / down", "move the cursor one line (the view follows)"},
		{"ctrl-u", "half a page up"},
		{"ctrl-d", "half a page down"},
		{"pgup / pgdn", "a page up / down"},
		{"g / G", "oldest kept line / live screen"},
		{"wheel", "scroll the view three lines"},
		{"/", "search (case-insensitive, forward); enter finds, esc cancels"},
		{"n / N", "next / previous match (wraps)"},
		{"v", "start or end a line selection at the cursor"},
		{"y", "yank the selection, or the cursor line, to the clipboard (OSC 52)"},
		{"q / esc", "leave copy mode"},
		{"other keys", "ignored: nothing reaches the agent"},
	}))

	group("Picker (an agent list)", []keyBinding{
		{"j / k, down / up", "move the cursor"},
		{"g / G, home / end", "first / last agent line"},
		{"pgup / pgdn", "a page up / down (the pane's height in agent lines)"},
		{"enter", "start the agent on the line (chat, PTY, resume or preset line)"},
		{"click a line, click it again", "move the cursor there, then start the agent on it"},
		{"r", "rescan the agents"},
	})

	group("API-key presets pane (palette: API-key presets)", []keyBinding{
		{"j / k, down / up", "move the cursor"},
		{"s", "set the key (keyring presets): typed as bullets, enter stores, esc cancels"},
		{"d", "delete the stored key (keyring presets), after y"},
		{"t", "test: the length of the key the launch would set; the key is not shown"},
		{"l", "launch the preset in a new pane"},
		{"r", "reload presets.toml"},
		{"esc", "back to the picker"},
	})

	group(expandPrefix("Sidebar ({prefix} S to focus; config sidebar, sidebar_width)", name), []keyBinding{
		{"j / k, down / up", "move the cursor over tabs and panes"},
		{"enter", "jump to the tab and pane, and return to the panes"},
		{"esc", "return to the panes"},
		{"x", "close the selected pane (y confirms when it is running)"},
		{"r", "rename the tab of the selected row"},
		{"click a row", "jump to it"},
		{"wheel", "scroll the sidebar"},
	})

	group("Chat pane", m.dropShadowed([]keyBinding{
		{"enter", "send the input"},
		{"alt+enter", "newline in the input"},
		{"esc / ctrl-c", "cancel the running turn; with a permission box open, cancel that request"},
		{"1-9", "choose a permission option"},
		{"shift+tab", "cycle the session mode (claude: restarts the process)"},
		{"ctrl-o", "expand or collapse tool calls and thoughts"},
		{"pgup / pgdn / end", "scroll the transcript; end returns to the bottom"},
		{"ctrl-p", "command palette (a chat pane only; a PTY pane gets ctrl-p)"},
	}))

	palTitle := "Command palette ({prefix} : or ctrl-p)"
	if m.prefixTakes("ctrl-p") {
		palTitle = "Command palette ({prefix} :)"
	}
	group(expandPrefix(palTitle, name), []keyBinding{
		{"type / backspace", "filter the commands"},
		{"up / down (ctrl-p / ctrl-n)", "move the selection"},
		{"enter", "run the selected command"},
		{"esc", "close without running anything"},
	})

	group(expandPrefix("Broadcast ({prefix} b)", name), []keyBinding{
		{"enter", "send the prompt to the checked idle panes (asks y/n first when a terminal agent gets it)"},
		{"alt+enter", "newline in the prompt"},
		{"tab", "move between the prompt and the pane list"},
		{"space (list)", "check or uncheck an idle pane (terminal agents start unchecked)"},
		{"a (list)", "check every idle pane, or none if all are checked"},
		{"esc", "close without sending"},
	})

	group("Mouse (on unless config mouse = false)", []keyBinding{
		{"click a pane", "focus it"},
		{"click a tab label", "switch to that tab"},
		{"wheel", "scroll a chat or a picker"},
		{"wheel / click in a PTY", "forwarded only when the agent asked for mouse input"},
		{"shift + drag", "select text in the terminal (bypasses bearcub's mouse)"},
	})

	var cmds []keyBinding
	for _, c := range staticCommands() {
		hint := expandPrefix(c.hint, m.prefixName())
		if hint == "" {
			hint = "no key"
		}
		cmds = append(cmds, keyBinding{hint, c.name})
	}
	group("Palette commands (their hints, from the palette registry)", cmds)

	group("Help", []keyBinding{
		{"j / k, pgup / pgdn, g / G", "scroll"},
		{"esc / q", "close"},
	})
	return out
}

// helpConfigRows describes the config in use: the file, and the settings the
// running app has (effective values, from the model).
func helpConfigRows(m Model) []keyBinding {
	c := m.help.cfg
	path := c.path
	if path == "" {
		path = "(no path)"
	}
	// The file row is one line: the path is shortened to the description
	// column, so the wrap never breaks it mid-word.
	w := m.width
	if w <= 0 {
		w = defaultCols
	}
	path = sanitize.ShortPath(path, max(1, w-min(26, max(1, w/2))-1))
	sections := "none (defaults)"
	if len(c.sections) > 0 {
		sections = strings.Join(c.sections, ", ")
	}
	if !m.help.loaded {
		c.state = "reading…"
	}
	presets := presetsRow(m)
	nc := m.notifyCfg
	on := make([]string, 0, len(nc.On))
	for _, e := range nc.On {
		on = append(on, string(e))
	}
	resumeState := "off"
	if m.resumeCfg.Enabled {
		resumeState = "on"
	}
	if m.paused {
		resumeState += ", paused for all panes (palette: auto-resume: resume all)"
	}
	return []keyBinding{
		{"file", path},
		{"state", c.state},
		{"sections in file", sections},
		{"prefix", m.prefixName()},
		{"theme", m.theme.Name},
		{"mouse", onOff(m.mouse)},
		{"confirm quit", onOff(!m.confirmQuitOff) + " (confirm_quit: ask y before quitting while agents are live)"},
		{"confirm close", onOff(!m.confirmCloseOff) + " (confirm_close: ask y before closing a running pane)"},
		{"sidebar", sidebarRowText(m)},
		{"window title", onOff(!m.windowTitleOff) + " (window_title: the terminal title shows the tab and focused agent)"},
		{"scrollback", strconv.Itoa(m.scrollback) + " lines per agent pane (0 keeps none)"},
		{"notify", "bell " + onOff(nc.Bell) + ", desktop " + onOff(nc.Desktop) + ", events " + strings.Join(on, ",") + ", quiet " + strconv.Itoa(int(nc.Quiet.Seconds())) + "s"},
		{"focus tracking", onOff(nc.FocusTracking) + " (notify.focus_tracking: panes count as unwatched while the terminal is blurred)"},
		{"resume", resumeState + " (auto-resume after limits)"},
		{"presets", presets},
	}
}

// presetsRow describes the presets in use: the file's rows, the built-in
// defaults when there is no file, or nothing when the file is invalid.
func presetsRow(m Model) string {
	switch {
	case !m.presetsReady:
		return "not loaded"
	case m.presetsErr:
		return "presets.toml is invalid: none in use (see the notice)"
	case !m.presetsFromFile:
		return strconv.Itoa(len(m.presets)) + " built-in defaults (no presets.toml)"
	}
	return strconv.Itoa(len(m.presets)) + " from presets.toml"
}

// helpKeyWidth is the key column of a group: the longest label, but at most
// 40% of the width (the description wraps in what is left). Narrower than that,
// labels wrap in the column rather than being cut.
func helpKeyWidth(rows []keyBinding, width int) int {
	longest := 0
	for _, b := range rows {
		longest = max(longest, lipgloss.Width(b.keys))
	}
	return max(1, min(longest+1, width*2/5))
}

// helpRow lays out one binding: the keys in a keyW column (wrapped when longer),
// the description wrapped beside them. Continuation lines are indented to the
// description column.
func helpRow(th Theme, keys, desc string, keyW, width int) []string {
	descW := max(1, width-keyW-1)
	keyLines := wrapText(keys, max(1, keyW-1))
	lines := wrapText(desc, descW)
	n := max(len(keyLines), len(lines))
	out := make([]string, n)
	for i := range out {
		key := ""
		if i < len(keyLines) {
			key = " " + keyLines[i]
		}
		line := padCells(key, keyW) + " "
		if i < len(lines) {
			line += th.Dim.Render(lines[i])
		}
		out[i] = ansi.Truncate(line, width, "")
	}
	return out
}

// overlayHelp draws the overlay over the whole screen: a title row, the body
// from the scroll offset, and the status line (the last frame line). It returns
// h lines of w cells.
func overlayHelp(frame []string, m Model, w, h int) []string {
	if w <= 0 || h <= 0 || len(frame) != h {
		return frame
	}
	out := make([]string, h)
	for i := range out {
		out[i] = strings.Repeat(" ", w)
	}
	if h >= 2 {
		out[0] = padCells(m.theme.Head.Render(" bearcub · key bindings"), w)
	}
	body := helpContent(m)
	rows := max(0, h-2)
	start := min(m.help.scroll, max(0, len(body)-rows))
	for k := 0; k < rows; k++ {
		i := start + k
		line := ""
		if i < len(body) {
			line = body[i]
		}
		out[1+k] = padCells(line, w)
	}
	if h >= 2 {
		out[h-1] = padCells(frame[h-1], w)
	}
	if h == 1 {
		out[0] = padCells(frame[0], w)
	}
	return out
}

// helpStatusText is the key hint line while the overlay is open.
func helpStatusText(m Model) string {
	n := len(helpContent(m))
	return " help · j/k scroll · pgup/pgdn page · esc or q close · " + strconv.Itoa(m.help.scroll+1) + "/" + strconv.Itoa(max(1, n))
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
