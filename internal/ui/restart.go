//go:build unix

package ui

// {prefix} r restarts the focused pane's agent in place. The pane keeps its
// ID, layout, focus and zoom, and its auto-resume state (flag, attempts, last
// fire, typed-past copies; see armGate in autoresume.go). It starts the same
// line it was launched from (pane.launch, with the preset by name), in the
// tab's directory as a new launch would. A chat resumes its current session
// when it has one and the agent can resume it (chatResumeID); otherwise it
// starts over. A running agent is stopped, so it asks first unless
// confirm_close is off (confirm.go has the prompt).

import (
	tea "github.com/charmbracelet/bubbletea"
)

// restartFocused is {prefix} r. A pane with no launch (a picker, or the
// config and presets panes) has nothing to restart. A live agent asks first.
func (m Model) restartFocused() (tea.Model, tea.Cmd) {
	t := m.cur()
	i := t.index(t.focus)
	if i < 0 {
		return m, nil
	}
	p := t.panes[i]
	if p.launch == nil {
		if p.want != nil && p.want.preset != "" && !m.presetsReady {
			// A restored preset pane is launched once presets.toml has been read.
			m.notice = "restart " + p.want.agent + ": presets are still loading, try again"
			return m, nil
		}
		m.notice = "nothing to restart"
		return m, nil
	}
	if p.starting {
		m.notice = "restart: " + p.name + " is still starting"
		return m, nil
	}
	if paneLive(p) && !m.confirmCloseOff {
		m.restartAsk = closeRef{sideTarget: sideTarget{tab: m.active, pane: t.focus}, sess: p.sess}
		return m, nil
	}
	return m.restartPane(m.active, i)
}

// restartStillAsked reports whether the pane a restart prompt asked about is
// still the same launch. A relaunch (auto-resume) or a pane that went away
// makes the answer stale.
func (m Model) restartStillAsked(ref closeRef) bool {
	p, ok := m.paneOf(ref.sideTarget)
	return ok && p.sess == ref.sess && p.launch != nil
}

// chatResumeID is the session a restart of chat pane p resumes, or "" when the
// chat starts over: it has no session yet, or its agent cannot resume one. An
// ACP agent must have advertised session/load; claude resumes by session id.
func chatResumeID(p pane) string {
	if p.kind != kindChat || p.chat == nil || p.launch == nil || p.chat.sessionID == "" {
		return ""
	}
	switch p.launch.kind {
	case rowACP:
		if !p.chat.canLoad {
			return ""
		}
	case rowStream:
	default:
		return ""
	}
	return p.chat.sessionID
}

// restartRow finds again the line pane p was launched from. A preset is read
// from presets.toml now, so its key is fetched anew. A chat resumes the session
// it has now (chatResumeID), not the one its picker line named. The reason is
// returned when the line cannot be launched now; the pane is then left alone.
func (m Model) restartRow(p pane) (pickRow, string) {
	s := p.launch
	ag, ok := findAgentKind(m.agents, s.agent, s.custom)
	if !ok {
		return pickRow{}, s.agent + " not found"
	}
	r := pickRow{agent: ag, kind: s.kind, resume: s.resume, session: s.session}
	if p.kind == kindChat {
		r.resume = false
		r.session = chatResumeID(p)
	}
	if p.preset != "" {
		switch {
		case !m.presetsReady:
			return pickRow{}, "presets are still loading, try again"
		case m.presetsErr:
			return pickRow{}, "presets.toml has an error: " + m.presetsErrMsg
		}
		pr, ok := m.presetByName(p.preset)
		if !ok {
			return pickRow{}, "preset " + p.preset + " is no longer in presets.toml"
		}
		pa, ok := presetAgent(m.agents, pr)
		if !ok || !pa.Found {
			return pickRow{}, presetMissing(pr)
		}
		if !presetIdentityMatches(pr, pa, s.custom) {
			return pickRow{}, "preset " + p.preset + " now runs a different agent (check custom in presets.toml)"
		}
		r.agent = pa
		r.preset = &pr
	}
	if !r.found() {
		return pickRow{}, s.agent + " not found"
	}
	return r, ""
}

// restartPane starts the agent of pane i of tab ti again in that pane. The
// old session is stopped through the usual release path, and the pane is
// rebuilt by launchRow: a new launch number, a new emulator or transcript,
// and no attention, copy mode or auto-resume episode left over. Only the
// auto-resume flag carries over.
func (m Model) restartPane(ti, i int) (tea.Model, tea.Cmd) {
	t := m.tabs[ti]
	p := t.panes[i]
	r, why := m.restartRow(p)
	if why != "" {
		m.notice = "restart " + p.name + ": " + why
		return m, nil
	}
	// The pane slot keeps its resume state: the flag, the attempt count, when the
	// last resume fired (the cooldown) and the copies the user typed past. A pending
	// episode is not kept: the agent is new, and its screen is read again.
	auto, attempts, last, lastAtt, cancelled := p.autoResume, p.attempts, p.lastFire, p.lastAttempt, p.cancelled
	var stopCmd tea.Cmd
	if stop := p.release(); stop != nil {
		stopCmd = m.retire(stop)
	}
	startCmd := m.launchRow(ti, i, r)
	np := &m.tabs[ti].panes[i]
	np.autoResume, np.attempts, np.lastFire, np.lastAttempt, np.cancelled = auto, attempts, last, lastAtt, cancelled
	m.notice = "restarted " + p.name
	if p.kind == kindChat {
		if r.session != "" {
			m.notice += ": resumed the chat"
		} else {
			m.notice += ": started a new chat"
		}
	}
	return m, tea.Batch(stopCmd, startCmd)
}
