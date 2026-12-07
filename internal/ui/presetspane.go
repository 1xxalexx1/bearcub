//go:build unix

package ui

// The API-key presets pane (kindPresets, palette "API-key presets"). It lists
// presets.toml with each preset's agent, key source, key status, model and env
// names, and runs set, delete, test, launch and reload on the selected row.
//
// Keys: the key typed for `s` is held in presetsState.input only while it is
// typed. It is shown as one bullet per rune, and wiped when stored or
// cancelled. Nothing in this file puts a key in a notice, a message field, a
// Cmd result, the view or a log: a store Cmd gets the key by value and returns
// only the preset name and a safe result line. Status is an existence check
// (presets.CheckKey) and never returns the value. Store I/O runs in Cmds; the
// view reads cached state only.

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/keycli"
	"github.com/1xxalexx1/bearcub/internal/layout"
	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/secrets"
)

// presetsMode is what the keys do in the pane.
type presetsMode int

const (
	presetsList             presetsMode = iota
	presetsTyping                       // masked key entry for target
	presetsConfirmDelete                // y deletes the stored key for target
	presetsConfirmOverwrite             // y opens masked entry to replace the stored key for target
)

// presetsMask is the fixed placeholder shown for typed input. It does not
// change with the input length, so the frame does not reveal the key length.
const presetsMask = "••••••••"

// presetsMaxKey caps the typed key, in runes. It matches the keycli limit
// (8192 bytes), so a key that `bearcub key set` accepts can be typed here too.
// The buffer is allocated at this size once, see add.
const presetsMaxKey = 8192

// presetsState is the pane state. The pointer lives in pane.pres.
type presetsState struct {
	cursor int
	mode   presetsMode
	// target is the preset the typing or delete question is about. The
	// cursor does not move while a question is open, but the name is kept
	// so a result always names the row it was asked for.
	target string
	// input is the key being typed. Only set in presetsTyping.
	input []rune
	// status maps a preset name to its key status label; a missing entry
	// reads as "checking…".
	status    map[string]string
	notice    string
	noticeErr bool
}

// wipe clears the typed key. It is called on store, cancel, close and
// release, so no copy of the key outlives the entry. It zeroes the whole
// backing array, not only the used part.
func (s *presetsState) wipe() {
	buf := s.input[:cap(s.input)]
	for i := range buf {
		buf[i] = 0
	}
	s.input = nil
}

// add appends one typed rune to the fixed buffer. The buffer is allocated once
// at its full cap, so an append never reallocates and never leaves an unzeroed
// copy of the key behind. Input past the cap is refused with a notice.
func (s *presetsState) add(r rune) {
	if s.input == nil {
		s.input = make([]rune, 0, presetsMaxKey)
	}
	if len(s.input) >= presetsMaxKey {
		s.setNotice(fmt.Sprintf("key is longer than %d characters; the rest is not kept", presetsMaxKey), true)
		return
	}
	s.input = append(s.input, r)
}

func (s *presetsState) setNotice(text string, isErr bool) {
	s.notice, s.noticeErr = text, isErr
}

// Messages. None of them has a field that can carry a key.
type presetsStatusMsg struct {
	pane   int
	status map[string]string
}

type presetsReloadMsg struct {
	pane   int
	loaded presetsLoadedMsg
	status map[string]string
}

// presetsActionMsg is the result of set, delete or test. text is a fixed
// line; err is an error from keycli, presets or secrets, which never holds a
// value. refresh asks for the status of preset to be read again.
type presetsActionMsg struct {
	pane    int
	preset  string
	text    string
	err     error
	refresh bool
}

// isEnvPreset reports whether p reads its key from an env var.
func isEnvPreset(p presets.Preset) bool { return strings.HasPrefix(p.Key, "env:") }

// envVarOf is the env var name of an env preset.
func envVarOf(p presets.Preset) string { return strings.TrimPrefix(p.Key, "env:") }

// keyStatusLabel is the status word for p: "set", "missing", "keyring
// unavailable" or "env VAR unset". It reads the key and drops it.
func keyStatusLabel(p presets.Preset, store secrets.Store, environ []string) string {
	err := presets.CheckKey(p, store, environ)
	switch {
	case err == nil:
		return "set"
	case errors.Is(err, presets.ErrKeyStore):
		return "keyring unavailable"
	case isEnvPreset(p):
		return "env " + envVarOf(p) + " unset"
	}
	return "missing"
}

// statusMap reads the status of every preset in list.
func statusMap(list []presets.Preset, store secrets.Store, environ []string) map[string]string {
	out := make(map[string]string, len(list))
	for _, p := range list {
		out[p.Name] = keyStatusLabel(p, store, environ)
	}
	return out
}

// presetStatusCmd reads the status of list for pane id. The result is merged
// into the pane's map.
func presetStatusCmd(id int, list []presets.Preset, store secrets.Store, environ []string) tea.Cmd {
	if len(list) == 0 {
		return nil
	}
	return func() tea.Msg {
		return presetsStatusMsg{pane: id, status: statusMap(list, store, environ)}
	}
}

// presetsReloadCmd reads presets.toml at path and the statuses of its rows.
func presetsReloadCmd(id int, path string, store secrets.Store, environ []string) tea.Cmd {
	return func() tea.Msg {
		loaded := readPresets(path)
		return presetsReloadMsg{pane: id, loaded: loaded, status: statusMap(loaded.list, store, environ)}
	}
}

// presetSetCmd stores key for p. key is given by value and dropped after the
// store call; the result carries no part of it.
func presetSetCmd(id int, name string, store secrets.Store, key string) tea.Cmd {
	return func() tea.Msg {
		_, err := keycli.StoreKey(store, name, key)
		return presetsActionMsg{pane: id, preset: name, text: "stored the key for " + name, err: err, refresh: true}
	}
}

// presetDeleteCmd removes the stored key for name.
func presetDeleteCmd(id int, name string, store secrets.Store) tea.Cmd {
	return func() tea.Msg {
		removed, err := keycli.DeleteKey(store, name)
		text := "deleted the stored key for " + name
		if !removed && err == nil {
			text = "no key stored for " + name + "; nothing to delete"
		}
		return presetsActionMsg{pane: id, preset: name, text: text, err: err, refresh: true}
	}
}

// presetTestCmd resolves p's child environment and reports the length of the
// key it would get. The length is the only thing reported.
func presetTestCmd(id int, p presets.Preset, store secrets.Store, environ []string) tea.Cmd {
	return func() tea.Msg {
		n, err := presets.KeyLength(p, store, environ)
		if err != nil {
			return presetsActionMsg{pane: id, preset: p.Name, err: presetKeyErr(p, err)}
		}
		text := fmt.Sprintf("ok: %s would be set (%d chars)", p.KeyEnv, n)
		return presetsActionMsg{pane: id, preset: p.Name, text: text}
	}
}

// presetsPane returns the state of pane id, or nil when it is gone or is not
// a presets pane.
func (m Model) presetsPane(id int) *presetsState {
	t, i := m.locate(id)
	if t == nil || i < 0 || t.panes[i].kind != kindPresets {
		return nil
	}
	return t.panes[i].pres
}

// presetStore is the store the pane uses; the real program's keyring when
// none was injected.
func (m Model) presetStore() secrets.Store {
	if m.keys == nil {
		return secrets.Keyring{}
	}
	return m.keys
}

// presetEnviron is the environment the key is resolved in.
func (m Model) presetEnviron() []string {
	if m.environ == nil {
		return os.Environ()
	}
	return m.environ
}

// presetAt returns the preset on row i, if any.
func (m Model) presetAt(i int) (presets.Preset, bool) {
	if i < 0 || i >= len(m.presets) {
		return presets.Preset{}, false
	}
	return m.presets[i], true
}

// refreshPresetPanes asks every presets pane for the statuses of the loaded
// presets. Called when presets.toml is read, so an open pane is not left
// with the list it had before.
func (m Model) refreshPresetPanes() tea.Cmd {
	var cmds []tea.Cmd
	for _, t := range m.tabs {
		for _, p := range t.panes {
			if p.kind == kindPresets {
				cmds = append(cmds, presetStatusCmd(p.id, m.presets, m.presetStore(), m.presetEnviron()))
			}
		}
	}
	return tea.Batch(cmds...)
}

// openPresets turns the focused pane into the presets pane. As with the config
// manager, a picker is used as it is and any other pane is split first.
func (m Model) openPresets() (Model, tea.Cmd) {
	t := m.cur()
	i := t.index(t.focus)
	if i < 0 || t.panes[i].kind == kindPresets {
		return m, nil
	}
	var splitCmd tea.Cmd
	if t.panes[i].kind != kindPicker {
		before := m.nextPane
		next, cmd := m.split(layout.Vertical)
		m = next.(Model)
		splitCmd = cmd
		if m.nextPane == before {
			return m, splitCmd
		}
		t = m.cur()
		i = t.index(t.focus)
	}
	id := t.panes[i].id
	t.panes[i] = pane{id: id, kind: kindPresets, pres: &presetsState{}}
	return m, tea.Batch(splitCmd, presetStatusCmd(id, m.presets, m.presetStore(), m.presetEnviron()))
}

// presetsKey handles a key for the presets pane at index i of the active tab.
func (m Model) presetsKey(i int, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	t := m.cur()
	s := t.panes[i].pres
	id := t.panes[i].id
	if s == nil {
		return m, nil
	}
	switch s.mode {
	case presetsTyping:
		return m.presetsTypingKey(id, s, msg)
	case presetsConfirmOverwrite:
		// Only y goes on to entry; any other key cancels.
		if msg.String() == "y" {
			s.wipe()
			s.mode = presetsTyping
			s.setNotice("typing the new key for "+s.target+" (hidden)", false)
			return m, nil
		}
		s.mode = presetsList
		s.setNotice("kept the stored key", false)
		return m, nil
	case presetsConfirmDelete:
		if msg.String() == "y" {
			s.mode = presetsList
			return m, presetDeleteCmd(id, s.target, m.presetStore())
		}
		s.mode = presetsList
		s.setNotice("kept the stored key", false)
		return m, nil
	}
	if msg.Paste {
		// A paste only means something while a key is being typed.
		return m, nil
	}

	n := len(m.presets)
	s.cursor = min(max(s.cursor, 0), max(n-1, 0))
	sel, hasSel := m.presetAt(s.cursor)
	switch msg.String() {
	case "esc":
		return m.toPicker(i)
	case "up", "k":
		s.cursor = max(0, s.cursor-1)
		return m, nil
	case "down", "j":
		s.cursor = min(max(n-1, 0), s.cursor+1)
		return m, nil
	case "r":
		s.setNotice("reading presets.toml…", false)
		return m, presetsReloadCmd(id, m.presetPath, m.presetStore(), m.presetEnviron())
	}
	if !hasSel {
		s.setNotice("no presets in presets.toml", true)
		return m, nil
	}
	switch msg.String() {
	case "s":
		if isEnvPreset(sel) {
			s.setNotice(sel.Name+" reads its key from "+sel.Key+"; export "+envVarOf(sel)+" in your shell", true)
			return m, nil
		}
		if s.status[sel.Name] == "set" {
			s.mode, s.target = presetsConfirmOverwrite, sel.Name
			s.setNotice("replace the stored key for "+sel.Name+"? y/n", false)
			return m, nil
		}
		s.wipe()
		s.mode, s.target = presetsTyping, sel.Name
		s.setNotice("typing the key for "+sel.Name+" (hidden)", false)
	case "d":
		if isEnvPreset(sel) {
			s.setNotice(sel.Name+" reads its key from "+sel.Key+"; unset "+envVarOf(sel)+" in your shell", true)
			return m, nil
		}
		s.mode, s.target = presetsConfirmDelete, sel.Name
		s.setNotice("delete the stored key for "+sel.Name+"? [y/N]", false)
	case "t":
		s.setNotice("testing "+sel.Name+"…", false)
		return m, presetTestCmd(id, sel, m.presetStore(), m.presetEnviron())
	case "l":
		ag, found := presetAgent(m.agents, sel)
		if !found || !ag.Found {
			s.setNotice(presetMissing(sel)+"; nothing launched", true)
			return m, nil
		}
		pr := sel
		return m.launchInSplit(pickRow{agent: ag, preset: &pr})
	}
	return m, nil
}

// presetsTypingKey edits the masked key. Enter stores it and wipes the buffer;
// esc wipes it and cancels. Nothing else reads the typed text.
func (m Model) presetsTypingKey(id int, s *presetsState, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		s.wipe()
		s.mode = presetsList
		s.setNotice("cancelled; nothing stored", false)
	case tea.KeyEnter:
		key := string(s.input)
		name := s.target
		s.wipe()
		s.mode = presetsList
		s.setNotice("storing the key for "+name+"…", false)
		return m, presetSetCmd(id, name, m.presetStore(), key)
	case tea.KeyBackspace:
		if n := len(s.input); n > 0 {
			s.input[n-1] = 0
			s.input = s.input[:n-1]
		}
	case tea.KeySpace:
		s.add(' ')
	case tea.KeyRunes:
		// A paste with a line break or a control or format character (an escape
		// sequence, a bidi override) is refused whole. The buffer is wiped so
		// nothing half-pasted is kept. The notice never names the text.
		runes := msg.Runes
		if msg.Paste {
			runes = withoutTrailingNewline(runes)
		}
		if presetsUnsafeRunes(runes) {
			s.wipe()
			s.setNotice("key not changed: paste contained a line break or control characters", true)
			return m, nil
		}
		for _, r := range runes {
			s.add(r)
		}
	}
	return m, nil
}

// withoutTrailingNewline drops one trailing "\n" or "\r\n": a key copied with its
// line end is still that key. Any other line break stays and is refused.
func withoutTrailingNewline(rs []rune) []rune {
	switch {
	case len(rs) >= 2 && rs[len(rs)-2] == '\r' && rs[len(rs)-1] == '\n':
		return rs[:len(rs)-2]
	case len(rs) >= 1 && rs[len(rs)-1] == '\n':
		return rs[:len(rs)-1]
	}
	return rs
}

// presetsUnsafeRunes reports whether rs holds a control character (C0, C1, DEL,
// including CR, LF and TAB) or a Unicode format character.
func presetsUnsafeRunes(rs []rune) bool {
	for _, r := range rs {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return true
		}
	}
	return false
}

// handlePresetsStatus merges a status read into its pane.
func (m Model) handlePresetsStatus(msg presetsStatusMsg) (tea.Model, tea.Cmd) {
	s := m.presetsPane(msg.pane)
	if s == nil {
		return m, nil
	}
	if s.status == nil {
		s.status = map[string]string{}
	}
	for k, v := range msg.status {
		s.status[k] = v
	}
	return m, nil
}

// handlePresetsReload applies a reload of presets.toml, then the statuses of
// the new rows.
func (m Model) handlePresetsReload(msg presetsReloadMsg) (tea.Model, tea.Cmd) {
	next, cmd := m.handlePresetsLoaded(msg.loaded)
	m = next.(Model)
	s := m.presetsPane(msg.pane)
	if s == nil {
		return m, cmd
	}
	s.status = msg.status
	s.cursor = min(max(s.cursor, 0), max(len(m.presets)-1, 0))
	if msg.loaded.err != nil {
		s.setNotice("presets.toml is not usable; see the notice", true)
	} else {
		s.setNotice(fmt.Sprintf("reloaded %d preset(s)", len(m.presets)), false)
	}
	return m, cmd
}

// handlePresetsAction shows the result of set, delete or test, and reads the
// status of the preset again when it changed.
func (m Model) handlePresetsAction(msg presetsActionMsg) (tea.Model, tea.Cmd) {
	s := m.presetsPane(msg.pane)
	if s == nil {
		return m, nil
	}
	if msg.err != nil {
		s.setNotice(msg.err.Error(), true)
	} else {
		s.setNotice(msg.text, false)
	}
	if !msg.refresh {
		return m, nil
	}
	p, ok := m.presetByName(msg.preset)
	if !ok {
		return m, nil
	}
	return m, presetStatusCmd(msg.pane, []presets.Preset{p}, m.presetStore(), m.presetEnviron())
}

// presetKeyErr maps a resolve error to the words the launch uses, so the
// test and the launch say the same thing. It never contains a value.
func presetKeyErr(p presets.Preset, err error) error {
	switch {
	case errors.Is(err, presets.ErrKeyNotSet):
		return fmt.Errorf("preset %s: key not set — %s", p.Name, presets.KeySource(p))
	case errors.Is(err, presets.ErrKeyStore):
		return fmt.Errorf("preset %s: keyring unavailable, the key was not read", p.Name)
	}
	return err
}

// presetsLines renders the pane body in iw x ih cells, scrolled so the
// cursor row is visible. Footer lines (notice, prompt, keys) are kept.
func presetsLines(th Theme, list []presets.Preset, ag []agents.Agent, ready bool, s *presetsState, iw, ih int) []string {
	if s == nil || iw <= 0 || ih <= 0 {
		return nil
	}
	var footer []string
	if s.notice != "" {
		style := th.Dim
		if s.noticeErr {
			style = th.Err
		}
		footer = append(footer, wrapLines(style, s.notice, iw)...)
	}
	switch s.mode {
	case presetsTyping:
		// The bullets are fixed in number: the length of the key is not shown.
		footer = append(footer, truncate("Key for "+s.target+": "+presetsMask, iw))
		footer = append(footer, truncate("typing hidden · enter stores it · esc cancels", iw))
	case presetsConfirmDelete:
		footer = append(footer, truncate("y deletes the stored key · n or esc keeps it", iw))
	default:
		footer = append(footer, truncate("s set key · d delete · t test · l launch · r reload · esc picker", iw))
	}

	var items []string             // flat lines of all rows
	ends := make([]int, len(list)) // ends[k] is the line after row k's block
	var body []string
	switch {
	case !ready:
		body = []string{"presets.toml is loading…"}
	case len(list) == 0:
		body = []string{"no presets in presets.toml (or the file is not usable: see the notice)"}
	}
	for k, p := range list {
		marker := "  "
		if k == s.cursor {
			marker = "> "
		}
		agentWord := "not found"
		if p.Custom {
			agentWord = "custom agent not found"
		}
		if a, ok := presetAgent(ag, p); ok && a.Found {
			agentWord = "found"
		} else if ok && a.Reason != "" {
			agentWord = a.Reason
		}
		status, ok := s.status[p.Name]
		if !ok {
			status = "checking…"
		}
		items = append(items,
			marker+p.Name+"  agent "+p.Agent+" ("+agentWord+")",
			"    key "+p.Key+" · "+status)
		if p.Model != "" || len(presets.EnvNames(p)) > 0 {
			detail := "    "
			if p.Model != "" {
				detail += "model " + p.Model
			}
			if names := presets.EnvNames(p); len(names) > 0 {
				if p.Model != "" {
					detail += " · "
				}
				detail += "env " + strings.Join(names, ", ")
			}
			items = append(items, detail)
		}
		ends[k] = len(items)
	}
	if len(body) > 0 {
		items = body
	}

	avail := ih - len(footer)
	if avail < 0 {
		avail = 0
		footer = footer[len(footer)-ih:]
	}
	var lines []string
	if avail > 0 && len(items) > 0 {
		// Scroll so the cursor row shows: its block is at start[cursor].
		top := 0
		if len(list) > 0 && s.cursor < len(ends) && ends[s.cursor] > avail {
			top = ends[s.cursor] - avail
		}
		top = min(top, max(len(items)-avail, 0))
		stop := min(top+avail, len(items))
		for _, l := range items[top:stop] {
			lines = append(lines, truncate(l, iw))
		}
	}
	for len(lines) < avail {
		lines = append(lines, "")
	}
	return append(lines, footer...)
}

// presetsStatusText is the status line while the presets pane is focused.
func presetsStatusText(p pane) string {
	s := p.pres
	switch {
	case s == nil:
		return " presets"
	case s.mode == presetsTyping:
		return " typing a key (hidden): enter stores it · esc cancels"
	case s.mode == presetsConfirmOverwrite:
		return " replace the stored key? y replaces it · any other key keeps it"
	case s.mode == presetsConfirmDelete:
		return " y deletes the stored key · n or esc keeps it"
	}
	return " presets: j/k move · s set key · d delete · t test · l launch · r reload · esc picker"
}
