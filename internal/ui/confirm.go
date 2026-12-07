//go:build unix

package ui

// Confirmation before {prefix} q quits and {prefix} x closes a running pane.
// Config: top-level confirm_quit and confirm_close, both true by default. A
// prompt owns the keyboard until it is answered: y does the action, any other
// key cancels it, and a paste cancels it. The answering key is never sent to a
// pane.

import (
	"errors"
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/safefile"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// loadConfirmSetting reads confirm_quit and confirm_close. Tests replace it so
// they never read the real config file.
var loadConfirmSetting = readConfirmSetting

// confirmSetting holds the two switches. true means the prompt is shown.
type confirmSetting struct{ quit, close bool }

// confirmDefaults is the setting when config.toml does not change it.
func confirmDefaults() confirmSetting { return confirmSetting{quit: true, close: true} }

// readConfirmSetting returns the confirm switches from config.toml. A missing
// file means the defaults.
func readConfirmSetting() (confirmSetting, error) {
	path, err := resume.DefaultPath()
	if err != nil {
		return confirmDefaults(), err
	}
	data, err := safefile.ReadFile(path)
	if os.IsNotExist(err) {
		return confirmDefaults(), nil
	}
	if err != nil {
		return confirmDefaults(), err
	}
	return ConfirmFromTOML(string(data))
}

// ConfirmFromTOML reads the top-level confirm_quit and confirm_close keys
// (true or false). Absent means true. A key with a bad value stays true and
// the error says which key; it does not echo the file.
func ConfirmFromTOML(src string) (confirmSetting, error) {
	c := confirmDefaults()
	var bad error
	keys := []struct {
		name string
		dst  *bool
	}{{"confirm_quit", &c.quit}, {"confirm_close", &c.close}}
	for _, k := range keys {
		v, ok, err := topLevel(src, k.name)
		if err != nil {
			return confirmDefaults(), err
		}
		if !ok {
			continue
		}
		b, isBool := v.(bool)
		if !isBool {
			*k.dst = true
			if bad == nil {
				bad = errors.New("config: " + k.name + " must be true or false")
			}
			continue
		}
		*k.dst = b
	}
	return c, bad
}

// chatLive reports whether a chat pane has a turn running or a backend process.
func chatLive(p pane) bool {
	return p.kind == kindChat && !p.exited && p.chat != nil && (p.chat.busy || p.chat.client != nil)
}

// paneLive reports whether a pane has an agent process that quit would stop: a
// running PTY child, or a live chat.
func paneLive(p pane) bool {
	return p.running() || chatLive(p)
}

// paneWorking reports whether a live pane is busy: a PTY child that produced
// output recently (its badge is working), or a chat with a turn running.
func paneWorking(p pane) bool {
	return (p.running() && p.state == badgeWorking) || (p.kind == kindChat && p.chat != nil && p.chat.busy)
}

// paneRunning is what closing asks about: a running PTY child, or a chat with
// a turn running. The sidebar x and {prefix} x use it.
func paneRunning(p pane) bool {
	return p.running() || (p.kind == kindChat && p.chat != nil && p.chat.busy)
}

// closeQuestion is the close prompt for pane p.
func closeQuestion(p pane) string {
	return "close the running pane " + sanitize.Chrome(panePlainName(p)) + "? y closes it, any other key cancels"
}

// restartQuestion is the restart prompt for pane p, a live agent. A chat says
// whether the restart resumes its session or starts over.
func restartQuestion(p pane) string {
	name := sanitize.Chrome(panePlainName(p))
	if p.kind == kindChat {
		if chatResumeID(p) != "" {
			return "restart " + name + "? the running agent is stopped and the chat resumes. y/n"
		}
		return "restart " + name + "? the running agent is stopped and the chat starts over. y/n"
	}
	return "restart " + name + "? the running agent is stopped. y/n"
}

// quitQuestion is the quit prompt for live agents, of which working are busy.
func quitQuestion(live, working int) string {
	return fmt.Sprintf("quit bearcub and stop %d %s (%d working)? y/n", live, plural(live, "agent", "agents"), working)
}

// tabQuestion is the close prompt for tab t, the tab at position i.
func tabQuestion(t *tab, i int) string {
	n := runningIn(t)
	return fmt.Sprintf("close tab %s and stop %d %s? y/n", sanitize.Chrome(tabName(t, i)), n, plural(n, "agent", "agents"))
}

// closeRef is a close prompt's target: the pane (tab and pane ID, as
// sideTarget) and the launch of it that was asked about. pane 0 means no
// prompt. A relaunch of the pane (auto-resume) gets a new launch number, so
// a y after it cancels.
type closeRef struct {
	sideTarget
	sess int
}

// tabAskRef is the tab-close prompt: the tab itself, by pointer, and its
// position when it was asked about. A nil tab means no prompt.
type tabAskRef struct {
	tab   *tab
	index int
}

// liveCounts counts the live panes in all tabs, and how many of them are working.
func (m Model) liveCounts() (live, working int) {
	for _, t := range m.tabs {
		for _, p := range t.panes {
			if paneLive(p) {
				live++
				if paneWorking(p) {
					working++
				}
			}
		}
	}
	return live, working
}

// runningIn counts the panes of t that paneRunning: what closing the tab asks about.
func runningIn(t *tab) int {
	n := 0
	for _, p := range t.panes {
		if paneRunning(p) {
			n++
		}
	}
	return n
}

// askQuit is {prefix} q. With live panes and confirm_quit on, it asks first;
// otherwise it quits now.
func (m Model) askQuit() (tea.Model, tea.Cmd) {
	live, _ := m.liveCounts()
	if m.quitting || live == 0 || m.confirmQuitOff {
		return m.quit()
	}
	m.quitAsk = true
	return m, nil
}

// askCloseFocused is {prefix} x. A running pane asks first when confirm_close
// is on, as the sidebar x does; other panes close now.
func (m Model) askCloseFocused() (tea.Model, tea.Cmd) {
	t := m.cur()
	i := t.index(t.focus)
	if i < 0 || m.confirmCloseOff || !paneRunning(t.panes[i]) {
		return m.closeFocused()
	}
	m.closeAsk = closeRef{sideTarget: sideTarget{tab: m.active, pane: t.focus}, sess: t.panes[i].sess}
	return m, nil
}

// askCloseTab is {prefix} &. A tab with a running pane asks first when
// confirm_close is on; any other tab closes now.
func (m Model) askCloseTab() (tea.Model, tea.Cmd) {
	t := m.cur()
	if m.confirmCloseOff || runningIn(t) == 0 {
		return m.closeTab()
	}
	m.tabAsk = tabAskRef{tab: t, index: m.active}
	return m, nil
}

// activeQuestion is the question of the prompt that is open, or "" when none
// is. It is drawn from the prompt state, so no notice hides it.
func (m Model) activeQuestion() string {
	switch {
	case m.bcast.ask > 0:
		return sendQuestion(m.bcast.ask)
	case m.quitAsk:
		return quitQuestion(m.liveCounts())
	case m.tabAsk.tab != nil:
		return tabQuestion(m.tabAsk.tab, m.tabAsk.index)
	case m.restartAsk.pane != 0:
		if p, ok := m.paneOf(m.restartAsk.sideTarget); ok {
			return restartQuestion(p)
		}
	case m.closeAsk.pane != 0:
		if p, ok := m.paneOf(m.closeAsk.sideTarget); ok {
			return closeQuestion(p)
		}
	case m.sideConfirm.pane != 0:
		if p, ok := m.paneOf(m.sideConfirm.sideTarget); ok {
			return closeQuestion(p)
		}
	}
	return ""
}

// cancelPrompt cancels the open prompt, if any, with its notice. A mouse event
// does this: it is an answer of no.
func (m Model) cancelPrompt() Model {
	switch {
	case m.bcast.ask > 0:
		m.bcast.ask = 0
		m.notice = "send cancelled"
	case m.quitAsk:
		m.quitAsk = false
		m.notice = "quit cancelled"
	case m.tabAsk.tab != nil, m.closeAsk.pane != 0:
		m.tabAsk = tabAskRef{}
		m.closeAsk = closeRef{}
		m.notice = "close cancelled"
	case m.restartAsk.pane != 0:
		m.restartAsk = closeRef{}
		m.notice = "restart cancelled"
	case m.sideConfirm.pane != 0:
		m.sideConfirm = closeRef{}
		m.notice = "close cancelled"
	case m.layoutAsk.kind != askNone:
		m.layoutAsk = layoutAsk{}
		m.notice = "layout cancelled"
	}
	return m
}

// askKey answers an open quit or close prompt. y does the action. The prefix
// key cancels the prompt and arms the prefix, so the next key is a prefix
// command. Any other key, and a paste, cancels it. The answering key is never
// sent to a pane.
func (m Model) askKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.bcast.ask > 0 {
		// The broadcast question: y sends (the box re-checks every pane), any
		// other key, and a paste, keeps the box open unsent.
		m.bcast.ask = 0
		if !msg.Paste && msg.String() == "y" {
			return m.sendBroadcast()
		}
		m.notice = "send cancelled"
		return m, nil
	}
	quit, ref, tref, rst := m.quitAsk, m.closeAsk, m.tabAsk, m.restartAsk
	m.quitAsk = false
	m.closeAsk = closeRef{}
	m.tabAsk = tabAskRef{}
	m.restartAsk = closeRef{}
	if !msg.Paste && msg.String() == m.prefixCfg().key {
		m.prefix = true
		m.notice = "close cancelled"
		if quit {
			m.notice = "quit cancelled"
		}
		if rst.pane != 0 {
			m.notice = "restart cancelled"
		}
		return m, nil
	}
	yes := !msg.Paste && msg.String() == "y"
	switch {
	case quit:
		if yes {
			return m.quit()
		}
		m.notice = "quit cancelled"
		return m, nil
	case tref.tab != nil:
		if !yes {
			m.notice = "close cancelled"
			return m, nil
		}
		if !m.tabStillAsked(tref) {
			m.notice = "close cancelled: the tab changed"
			return m, nil
		}
		return m.closeTab()
	}
	if rst.pane != 0 {
		if !yes {
			m.notice = "restart cancelled"
			return m, nil
		}
		if !m.restartStillAsked(rst) {
			m.notice = "restart cancelled: the pane changed"
			return m, nil
		}
		ti := rst.tab
		return m.restartPane(ti, m.tabs[ti].index(rst.pane))
	}
	if !yes {
		m.notice = "close cancelled"
		return m, nil
	}
	if !m.closeStillAsked(ref) {
		m.notice = "close cancelled: the pane changed"
		return m, nil
	}
	return m.closeSidePane(ref.sideTarget)
}
