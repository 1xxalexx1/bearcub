//go:build unix

package ui

// API-key presets in the UI (M4). presets.toml is read by a command at start.
// A preset row launches the agent on a PTY with the preset's key in the
// child's environment only. The key is resolved inside the start command and
// passed straight to the PTY start; it is never kept in Model, pane, notices,
// the workspace file or a log.

import (
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/secrets"
)

// presetsLoadedMsg carries the result of reading presets.toml.
type presetsLoadedMsg struct {
	list []presets.Preset
	err  error
	// fromFile is true when presets.toml exists; false means the built-in
	// defaults were used.
	fromFile bool
}

// loadPresetsCmd reads and validates the presets file at path (off the update loop).
func loadPresetsCmd(path string) tea.Cmd {
	return func() tea.Msg { return readPresets(path) }
}

// readPresets reads and validates presets.toml at path. It is I/O, so it runs
// in a Cmd.
func readPresets(path string) presetsLoadedMsg {
	list, err := presets.Load(path)
	_, statErr := os.Stat(path)
	return presetsLoadedMsg{list: list, err: err, fromFile: statErr == nil}
}

// handlePresetsLoaded stores the presets and relaunches the panes that were
// waiting for them. A load error leaves no presets, with a notice.
func (m Model) handlePresetsLoaded(msg presetsLoadedMsg) (tea.Model, tea.Cmd) {
	m.presetsReady = true
	m.presets = msg.list
	m.presetsFromFile = msg.fromFile
	m.presetsErr = msg.err != nil
	m.presetsErrMsg = ""
	if msg.err != nil {
		m.presetsErrMsg = msg.err.Error()
		m.presets = nil
		m.notice = "presets: " + msg.err.Error()
	}
	m.syncPickers()
	cmd := tea.Batch(m.relaunchPending(), m.refreshPresetPanes())
	return m, cmd
}

// relaunchPreset starts the preset pane i of tab ti names in w. A preset that
// is gone from presets.toml, or an agent that is not found, leaves a picker
// with the reason.
func (m *Model) relaunchPreset(ti, i int, w *restoreSpec) tea.Cmd {
	t := m.tabs[ti]
	pr, ok := m.presetByName(w.preset)
	if !ok {
		t.panes[i].err = "could not restart preset " + w.preset + ": not in presets.toml"
		return nil
	}
	ag, ok := presetAgent(m.agents, pr)
	if !ok || !ag.Found {
		t.panes[i].err = "could not restart preset " + w.preset + ": " + presetMissing(pr)
		return nil
	}
	if !presetIdentityMatches(pr, ag, w.custom) {
		t.panes[i].err = "could not restart preset " + w.preset + ": it now runs a different agent (check custom in presets.toml)"
		return nil
	}
	cmd := m.launchRow(ti, i, pickRow{agent: ag, preset: &pr})
	t.panes[i].autoResume = w.auto && m.resumeCfg.APIKeyPanes
	t.panes[i].billing = w.billing
	return cmd
}

// presetByName returns the loaded preset called name.
func (m Model) presetByName(name string) (presets.Preset, bool) {
	for _, p := range m.presets {
		if p.Name == name {
			return p, true
		}
	}
	return presets.Preset{}, false
}

// presetEnv is the child environment for preset p: environ (or the user's
// environment when nil) with the key set. Its errors name the preset and say
// how to fix it, and never contain the key.
func presetEnv(p presets.Preset, store secrets.Store, environ []string) ([]string, error) {
	if environ == nil {
		environ = os.Environ()
	}
	if store == nil {
		store = secrets.Keyring{}
	}
	env, err := presets.Resolve(p, store, environ)
	if err != nil {
		return nil, presetKeyErr(p, err)
	}
	if !hasEnv(env, "TERM") {
		env = append(env, "TERM=xterm-256color")
	}
	return env, nil
}

// hasEnv reports whether environ has a non-empty NAME=value entry.
func hasEnv(environ []string, name string) bool {
	v, found := "", false
	prefix := name + "="
	for _, kv := range environ {
		if strings.HasPrefix(kv, prefix) {
			v, found = kv[len(prefix):], true
		}
	}
	return found && v != ""
}

// presetStartCmd starts agent path on a PTY with preset p. args are the
// agent's arguments after the preset's own (extra, for example the resume
// flag). The environment is resolved here, inside the command.
func presetStartCmd(start ptyStartFunc, store secrets.Store, environ []string, pane, sess int, name, path, dir string, p presets.Preset, extra []string, cols, rows int) tea.Cmd {
	return func() tea.Msg {
		env, err := presetEnv(p, store, environ)
		if err != nil {
			return startedMsg{pane: pane, sess: sess, name: name, err: err, shown: true}
		}
		args := append(presets.LaunchArgs(p), extra...)
		s, err := start(path, dir, args, env, cols, rows)
		return startedMsg{pane: pane, sess: sess, name: name, session: s, err: err}
	}
}

// presetLaunchCmd starts preset pr for pane p with the model's store and
// environment. path is the agent binary; the child runs in the pane's directory.
func (m Model) presetLaunchCmd(p *pane, path string, pr presets.Preset, extra []string, cols, rows int) tea.Cmd {
	return presetStartCmd(m.startPTY, m.keys, m.environ, p.id, p.sess, p.name, path, p.dir, pr, extra, cols, rows)
}
