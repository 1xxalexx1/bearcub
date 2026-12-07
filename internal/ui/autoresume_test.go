//go:build unix

package ui

import (
	"fmt"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/notify"
	"github.com/1xxalexx1/bearcub/internal/pty"
	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// TestMain keeps the tests away from the user's real config.toml.
func TestMain(m *testing.M) {
	loadResumeConfig = func() (resume.Config, error) { return resume.Defaults(), nil }
	// Notifications: no BEL to the test output, no notify-send, no config file.
	loadNotifyConfig = func() (notify.Config, error) { return notify.Defaults(), nil }
	// Window title: on by default, never the real config file.
	loadWindowTitleSetting = func() (bool, error) { return true, nil }
	// The sidebar is hidden by default and 24 columns wide, as with no config.
	loadSidebarSetting = func() (bool, int, error) { return false, sideWidthDefault, nil }
	// Scrollback: the default cap, never the real config file.
	loadScrollbackSetting = func() (int, error) { return scrollbackDefault, nil }
	// The prefix key: ctrl-a, never the real config file.
	loadPrefixSetting = func() (prefixSpec, error) { return defaultPrefix, nil }
	// Confirmations: both on, never the real config file.
	loadConfirmSetting = func() (confirmSetting, error) { return confirmDefaults(), nil }
	defaultBellOut = io.Discard
	defaultLookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	defaultRunNotify = func(path string, args ...string) error {
		panic("tests must not run notify-send: " + path)
	}
	m.Run()
}

// scheduled records the delays the model asked for, and the messages. The
// countdown tick is counted in ticks, not in durs, so lastDelay still sees the
// resume.
type scheduled struct {
	durs  []time.Duration
	msgs  []resumeMsg
	ticks int
}

// recordAfter replaces the model's scheduler. It returns nil, so no timer runs.
func recordAfter(s *scheduled) func(time.Duration, tea.Msg) tea.Cmd {
	return func(d time.Duration, msg tea.Msg) tea.Cmd {
		switch msg.(type) {
		case countdownMsg:
			s.ticks++
			return nil
		}
		s.durs = append(s.durs, d)
		if rm, ok := msg.(resumeMsg); ok {
			s.msgs = append(s.msgs, rm)
		}
		return nil
	}
}

// resumeModel is a sized model with agents, a fake clock at t0 (12:00 UTC)
// and a recording scheduler.
func resumeModel(list []agents.Agent, cfg resume.Config) (Model, *time.Time, *scheduled) {
	now := t0
	s := &scheduled{}
	m := withClock(detectModel(list), &now)
	m.resumeCfg = cfg
	m.after = recordAfter(s)
	return m, &now, s
}

// claudeAgents is a claude that runs /bin/cat, so the PTY is real and reads back.
// claudeAgents is a detected claude: detection copies its registry resume flags.
var claudeAgents = []agents.Agent{{Name: "claude", Binary: "claude", Path: "/bin/cat", Found: true, ResumeArgs: []string{"--continue"}}}

// startClaude launches the picker's agent in pane 1 through the real start path.
func startClaude(t *testing.T, m Model) Model {
	t.Helper()
	return launch(t, m)
}

// screen feeds text to the first pane's PTY, as if the agent printed it, after
// moving down so the text lands so the text sits low in a 20-row pane.
func screen(t *testing.T, m Model, text string) Model {
	t.Helper()
	return raw(t, m, strings.Repeat("\r\n", 8)+text)
}

// raw feeds bytes to the first pane as child output, with no padding.
func raw(t *testing.T, m Model, data string) Model {
	t.Helper()
	p := &m.cur().panes[0]
	next, _ := m.Update(outputMsg{pane: p.id, sess: p.sess, data: []byte(data)})
	return next.(Model)
}

// lastDelay is the delay of the most recent scheduled tick.
func lastDelay(t *testing.T, s *scheduled) time.Duration {
	t.Helper()
	if len(s.durs) == 0 {
		t.Fatal("no tick was scheduled")
	}
	return s.durs[len(s.durs)-1]
}

func TestClaudeLimitOnScreenArmsTickForResetPlusJitter(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	if !m.cur().panes[0].autoResume {
		t.Fatal("new panes start with auto-resume from cfg.enabled")
	}
	m = screen(t, m, "Claude usage limit reached. Your limit will reset at 3pm\r\n")

	p := m.cur().panes[0]
	if p.limit == nil || !p.limit.scheduled {
		t.Fatalf("limit not armed: %+v", p.limit)
	}
	if paneBadge(p) != badgeLimited {
		t.Fatalf("badge = %v, want limited", paneBadge(p))
	}
	// 15:00 is three hours after 12:00, plus the 60s jitter.
	if got, want := lastDelay(t, s), 3*time.Hour+time.Minute; got != want {
		t.Fatalf("delay = %v, want %v", got, want)
	}
	if title := paneTitle(p, defaultPrefixName, t0, 200); !strings.Contains(title, "limit · resumes 15:01") || !strings.Contains(title, "⟳") {
		t.Fatalf("title %q does not show the resume time and the auto-resume mark", title)
	}
}

func TestFiringResumeWritesMessageToPTYAndOldTextDoesNotRetrigger(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "Claude usage limit reached. Your limit will reset at 3pm\r\n")
	p := m.cur().panes[0]
	sess := p.session

	// The first fire only starts measuring the idle screen: nothing is typed yet.
	next, cmd := m.Update(s.msgs[len(s.msgs)-1])
	m = next.(Model)
	if cmd != nil {
		t.Fatal("a PTY resume needs no command")
	}
	if m.cur().panes[0].limit == nil || m.cur().panes[0].attempts != 0 {
		t.Fatal("the first look must not fire or count an attempt")
	}
	// Five seconds later the screen is still unchanged: now it fires.
	*now = now.Add(ptyIdleFor)
	next, _ = m.Update(s.msgs[len(s.msgs)-1])
	m = next.(Model)
	if m.cur().panes[0].limit != nil {
		t.Fatal("the episode ends when the resume fires")
	}
	// cat echoes what it reads, so the message shows up on the PTY.
	if !waitForOutput(sess, "continue") {
		t.Fatal("the message was not typed into the agent's PTY")
	}

	// The same limit line is still on screen: it must not start a new episode.
	m = raw(t, m, "x\r\n")
	if m.cur().panes[0].limit != nil {
		t.Fatal("old text on screen re-triggered a limit")
	}
	// Arm, then the first look (no attempt). The fire itself schedules nothing.
	if len(s.durs) != 2 {
		t.Fatalf("ticks scheduled = %d, want 2", len(s.durs))
	}
}

func TestToggleOffCancelsPendingEpisode(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached, resets 3pm\r\n")
	ep := m.cur().panes[0].limit.id

	m = prefixed(t, m, 'R')
	if m.cur().panes[0].autoResume || m.cur().panes[0].limit != nil {
		t.Fatal("ctrl-a R while pending must cancel the episode")
	}
	// The tick for the cancelled episode is stale and must do nothing.
	next, _ := m.Update(resumeMsg{pane: 1, episode: ep})
	m = next.(Model)
	if m.cur().panes[0].attempts != 0 {
		t.Fatal("a stale tick fired")
	}
	_ = s
}

func TestManualLimitShowsBadgeAndNoticeThenToggleOnArms(t *testing.T) {
	cfg := resume.Defaults() // auto-resume off
	m, _, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached, resets 3pm\r\n")
	p := m.cur().panes[0]
	if paneBadge(p) != badgeLimited || len(s.durs) != 0 {
		t.Fatalf("manual limit: badge %v, ticks %d", paneBadge(p), len(s.durs))
	}
	if !strings.Contains(m.notice, "ctrl-a R to auto-resume") {
		t.Fatalf("notice = %q", m.notice)
	}
	m = prefixed(t, m, 'R')
	if len(s.durs) != 1 || !m.cur().panes[0].limit.scheduled {
		t.Fatal("turning auto-resume on must arm the pending limit")
	}
}

func TestTypingIntoAgentClearsManualLimit(t *testing.T) {
	m, _, _ := resumeModel(claudeAgents, resume.Defaults())
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached\r\n")
	if m.cur().panes[0].limit == nil {
		t.Fatal("no limit recorded")
	}
	m, _ = press(t, m, keyRune('a'))
	if m.cur().panes[0].limit != nil {
		t.Fatal("a key sent to the agent should clear a manual limit")
	}
}

func TestLimitInTopLinesOutsideScanWindowIsIgnored(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, _ := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	var b strings.Builder
	b.WriteString("usage limit reached\r\n")
	for i := 0; i < 30; i++ {
		b.WriteString("filler line\r\n")
	}
	m = screen(t, m, b.String())
	if m.cur().panes[0].limit != nil {
		t.Fatal("a limit above the last 15 non-empty lines must not be scanned")
	}
}

func TestExitedAfterLimitRelaunchesWithResumeFlag(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(claudeAgents, cfg)
	var calls []string
	var gotArgs [][]string
	m.startPTY = func(path, dir string, args []string, env []string, cols, rows int) (*pty.Session, error) {
		calls = append(calls, path)
		gotArgs = append(gotArgs, args)
		return pty.Start("/bin/cat", cols, rows)
	}
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached, resets 3pm\r\n")
	p := m.cur().panes[0]
	next, _ := m.Update(exitMsg{pane: p.id, sess: p.sess, code: 1})
	m = next.(Model)
	if !m.cur().panes[0].exited {
		t.Fatal("pane should show the exit")
	}

	next, cmd := m.Update(s.msgs[len(s.msgs)-1])
	m = next.(Model)
	var started *startedMsg
	for _, msg := range collect(cmd) {
		if sm, ok := msg.(startedMsg); ok {
			started = &sm
		}
	}
	if started == nil {
		t.Fatal("relaunch did not start an agent")
	}
	t.Cleanup(func() { started.session.Stop(time.Second) })
	next, _ = m.Update(*started)
	m = next.(Model)

	if len(calls) != 2 {
		t.Fatalf("starts = %d, want 2 (launch and relaunch)", len(calls))
	}
	if calls[1] != claudeAgents[0].Path {
		t.Fatalf("relaunch path = %q, want the detected binary %q", calls[1], claudeAgents[0].Path)
	}
	if strings.Join(gotArgs[1], " ") != "--continue" {
		t.Fatalf("relaunch args = %v, want [--continue]", gotArgs[1])
	}
	np := m.cur().panes[0]
	if np.exited || np.session == nil || np.limit != nil || !np.autoResume {
		t.Fatalf("pane after relaunch: exited=%v session=%v limit=%v auto=%v", np.exited, np.session != nil, np.limit, np.autoResume)
	}
	if np.attempts != 1 {
		t.Fatalf("attempts = %d, want 1", np.attempts)
	}
}

func TestRelaunchWithoutKnownFlagStartsFreshWithNotice(t *testing.T) {
	// codex has no registry resume flag (hermes and claude do).
	list := []agents.Agent{{Name: "codex", Binary: "codex", Path: "/bin/cat", Found: true}}
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(list, cfg)
	var gotArgs [][]string
	m.startPTY = func(path, dir string, args []string, env []string, cols, rows int) (*pty.Session, error) {
		gotArgs = append(gotArgs, args)
		return pty.Start("/bin/cat", cols, rows)
	}
	m = launch(t, m)
	// Codex's own limit copy arrives on its error cell ("■ ", notices.rs:363-367).
	m = screen(t, m, "■ usage limit reached, try again in 2 minutes\r\n")
	p := m.cur().panes[0]
	next, _ := m.Update(exitMsg{pane: p.id, sess: p.sess, code: 1})
	m = next.(Model)
	next, cmd := m.Update(s.msgs[len(s.msgs)-1])
	m = next.(Model)
	for _, msg := range collect(cmd) {
		if sm, ok := msg.(startedMsg); ok {
			t.Cleanup(func() { sm.session.Stop(time.Second) })
		}
	}
	if !strings.Contains(m.notice, "no known resume flag") {
		t.Fatalf("notice = %q", m.notice)
	}
}

func TestMaxAttemptsGivesUp(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	cfg.MaxAttempts = 2
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)

	// Two fires are allowed. Each fire is two resume ticks: the first look at the
	// idle screen, then the fire 5s later. Each fire is followed by a new limit line.
	m = screen(t, m, "usage limit reached\r\n")
	for i := 1; i <= 2; i++ {
		next, _ := m.Update(s.msgs[len(s.msgs)-1])
		m = next.(Model)
		*now = now.Add(ptyIdleFor)
		next, _ = m.Update(s.msgs[len(s.msgs)-1])
		m = next.(Model)
		// The next copy comes after the post-fire cooldown, and after the fired
		// copy has left the status area (a copy is one copy by its phrase).
		*now = now.Add(10 * time.Minute)
		m = pushOutOfStatus(t, m, now)
		m = screen(t, m, fmt.Sprintf("usage limit reached again (%d)\r\n", i))
	}
	p := m.cur().panes[0]
	if p.limit == nil || !p.limit.gaveUp {
		t.Fatalf("after %d attempts the pane should give up, limit=%+v", p.attempts, p.limit)
	}
	if !strings.Contains(paneTitle(p, defaultPrefixName, t0, 200), "auto-resume gave up") {
		t.Fatalf("title %q", paneTitle(p, defaultPrefixName, t0, 200))
	}
	// The arms (no reset time, so the fallback) are 30m, then 60m. The other
	// ticks are the 5s idle checks.
	var arms []time.Duration
	for _, d := range s.durs {
		if d != ptyIdleFor {
			arms = append(arms, d)
		}
	}
	if len(arms) != 2 || arms[0] != 30*time.Minute || arms[1] != time.Hour {
		t.Fatalf("arm delays = %v, want [30m 1h]", arms)
	}
}

func TestFallbackWaitWhenNoResetTime(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached\r\n")
	if got := lastDelay(t, s); got != 30*time.Minute {
		t.Fatalf("delay = %v, want the 30m fallback", got)
	}
}

// TestChatVibeBudgetIsSpendNotResumed: Vibe's "Vibe budget exhausted." is the
// 402 billing answer (mistralai_vibe_local_harness/vibe/_completion.py:1001-1003),
// a spend cap. Waiting does not refill it, so the pane is marked and nothing is
// scheduled.
func TestChatVibeBudgetIsSpendNotResumed(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatReady(t, f)
	var s scheduled
	d.m.after = recordAfter(&s)
	d.m.resumeCfg = resume.Defaults()
	d.m.resumeCfg.Enabled = true
	d.press(ctrlA())
	d.press(keyRune('R')) // auto-resume on (no limit yet, so nothing armed)

	d.typeText("budget")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("budget spend recorded", func(m Model) bool { return m.cur().panes[0].limit != nil })
	if p := d.m.cur().panes[0]; p.limit == nil || !p.limit.spend {
		t.Fatalf("budget text not recorded as a spend cap: %+v", p.limit)
	}
	if len(s.durs) != 0 {
		t.Fatalf("spend cap scheduled a resume: durs %v", s.durs)
	}
	if d.m.notice != "spend limit: auto-resume skipped" {
		t.Fatalf("notice = %q", d.m.notice)
	}
}

func TestCheckFrameWithAutoResumeIsExactSize(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, _ := resumeModel(claudeAgents, cfg)
	m = sized(m, 80, 24)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached, resets 3pm\r\n")
	checkFrame(t, m, 80, 24)
}

func TestWorkspaceRestoresAutoResumeFlag(t *testing.T) {
	cfg := resume.Defaults()
	m, _, _ := resumeModel(claudeAgents, cfg)
	cwd := "/work/dir"
	ws := &workspace.Workspace{Path: cwd, Tabs: []workspace.Tab{{Root: &workspace.Node{Kind: workspace.KindPTY, Agent: "claude", AutoResume: true}}}}
	m = m.WithWorkspace("", cwd, ws)
	m = detectedWith(t, m, claudeAgents)
	t.Cleanup(func() {
		for _, p := range m.cur().panes {
			if f := p.release(); f != nil {
				f()
			}
		}
	})
	if !m.cur().panes[0].autoResume {
		t.Fatal("restored pane lost its auto-resume flag")
	}
	snap := m.snapshot()
	if !snap.Tabs[0].Root.AutoResume {
		t.Fatal("snapshot dropped the auto-resume flag")
	}
}

func TestPickerBurstOfKeysAppliesEachKey(t *testing.T) {
	list := []agents.Agent{
		{Name: "a", Binary: "a", Path: "/bin/a", Found: true},
		{Name: "b", Binary: "b", Path: "/bin/b", Found: true},
		{Name: "c", Binary: "c", Path: "/bin/c", Found: true},
	}
	m := detectModel(list)
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("jj")})
	m = next.(Model)
	if c := selIndex(m); c != 2 {
		t.Fatalf("cursor after \"jj\" = %d, want 2", c)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("kjkq")})
	m = next.(Model)
	if c := selIndex(m); c != 1 {
		t.Fatalf("cursor after \"kjkq\" = %d, want 1", c)
	}
}

func TestLimitInMostlyEmptyPaneIsCaught(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	// No padding: the message is the only text on a 20-row pane.
	m = raw(t, m, "usage limit reached, resets 3pm\r\n")
	if m.cur().panes[0].limit == nil || len(s.durs) != 1 {
		t.Fatal("a limit on an otherwise empty pane must be detected")
	}
}

// Agent prose that mentions limits, retries and reset times is shown, and
// never arms auto-resume: only error results, RPC errors and notices do.
func TestAgentProseMentioningLimitsDoesNotArm(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatReady(t, f)
	var s scheduled
	d.m.after = recordAfter(&s)
	d.m.resumeCfg = resume.Defaults()
	d.m.resumeCfg.Enabled = true
	d.press(ctrlA())
	d.press(keyRune('R'))

	d.typeText("prose")
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("prose turn to finish", func(m Model) bool { return !m.cur().panes[0].chat.busy })
	if d.m.cur().panes[0].limit != nil || len(s.durs) != 0 {
		t.Fatalf("agent prose armed auto-resume: limit=%+v ticks=%v", d.m.cur().panes[0].limit, s.durs)
	}
	if !strings.Contains(d.m.View(), "rate limit of 100") {
		t.Fatal("the prose is still shown in the transcript")
	}
}

// The PTY fire types only into an agent whose screen has been unchanged for
// ptyIdleFor. A screen that changed in between defers the resume.
func TestPTYFireDeferredWhileOutputIsActive(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached, resets 3pm\r\n")
	msg := s.msgs[len(s.msgs)-1]
	next, _ := m.Update(msg) // first look
	m = next.(Model)

	m = raw(t, m, "still printing\r\n") // the agent is busy
	*now = now.Add(ptyIdleFor)
	next, _ = m.Update(msg)
	m = next.(Model)
	p := m.cur().panes[0]
	if p.limit == nil {
		t.Fatal("the resume fired while the agent was printing")
	}
	if p.attempts != 1 {
		t.Fatalf("attempts = %d, want 1 (the busy check counts)", p.attempts)
	}
	if !p.limit.scheduled || p.limit.quietAt.IsZero() {
		t.Fatalf("the resume must be rescheduled: %+v", p.limit)
	}
	if got := lastDelay(t, s); got != ptyIdleFor {
		t.Fatalf("recheck delay = %v, want %v", got, ptyIdleFor)
	}
}

// The fire re-scans the window: a limit line that is gone cancels the resume.
func TestPTYFireCancelsWhenLimitLineIsGone(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached, resets 3pm\r\n")
	msg := s.msgs[len(s.msgs)-1]
	next, _ := m.Update(msg) // first look
	m = next.(Model)

	m = raw(t, m, "\x1b[2J\x1b[Hcleared by the user\r\n")
	*now = now.Add(ptyIdleFor)
	next, _ = m.Update(msg)
	m = next.(Model)
	p := m.cur().panes[0]
	if p.limit != nil {
		t.Fatalf("resume still pending after the limit line went: %+v", p.limit)
	}
	if p.attempts != 0 {
		t.Fatalf("a cancelled resume must not count an attempt, attempts = %d", p.attempts)
	}
	if !strings.Contains(m.notice, "cancelled") {
		t.Fatalf("notice = %q", m.notice)
	}
}

// A clock that redraws every second, with nothing else changing, is idle: the
// resume fires after ptyIdleFor, as for a static screen.
func TestPTYClockRedrawIsIdle(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached, resets 3pm\r\nelapsed 00:00:01\r\n")
	msg := s.msgs[len(s.msgs)-1]
	next, _ := m.Update(msg) // first look
	m = next.(Model)

	for sec := 2; sec <= int(ptyIdleFor/time.Second)+1; sec++ {
		// Rewrite the clock line in place: up one row, clear it, print the new time.
		m = raw(t, m, fmt.Sprintf("\x1b[1A\r\x1b[Kelapsed 00:00:%02d\r\n", sec))
		*now = now.Add(time.Second)
		next, _ = m.Update(msg)
		m = next.(Model)
		if sec-1 < int(ptyIdleFor/time.Second) {
			if p := m.cur().panes[0]; p.limit == nil {
				t.Fatalf("resume fired after %ds, before the idle time", sec-1)
			}
		}
	}
	p := m.cur().panes[0]
	if p.limit != nil {
		t.Fatalf("a static screen with a moving clock was not idle: %+v", p.limit)
	}
	if !strings.Contains(m.notice, "auto-resume: sent") {
		t.Fatalf("notice = %q, want the resume to be sent", m.notice)
	}
	if p.attempts != 1 {
		t.Fatalf("attempts = %d, want 1", p.attempts)
	}
}

// Spinner frames that turn in place are idle too; the check does not count them
// as printing.
func TestPTYSpinnerRedrawIsIdle(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached, resets 3pm\r\n⠋ working\r\n")
	msg := s.msgs[len(s.msgs)-1]
	next, _ := m.Update(msg) // first look
	m = next.(Model)

	frames := []string{"⠙", "⠹", "⠸", "⠼", "⠴"}
	for _, f := range frames {
		m = raw(t, m, "\x1b[1A\r\x1b[K"+f+" working\r\n")
		*now = now.Add(time.Second)
		next, _ = m.Update(msg)
		m = next.(Model)
	}
	if p := m.cur().panes[0]; p.limit != nil {
		t.Fatalf("a spinner redraw kept the screen busy: %+v", p.limit)
	}
}

func TestTypingCancelsScheduledResumeWithNotice(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached, resets 3pm\r\n")
	ep := m.cur().panes[0].limit.id

	m, _ = press(t, m, keyRune('a'))
	if m.cur().panes[0].limit != nil {
		t.Fatal("typing must cancel the scheduled resume")
	}
	if want := "auto-resume cancelled: you typed in this pane"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
	// The tick of the cancelled episode fires later: it must do nothing.
	next, _ := m.Update(resumeMsg{pane: 1, episode: ep})
	m = next.(Model)
	if p := m.cur().panes[0]; p.attempts != 0 || p.limit != nil {
		t.Fatalf("stale tick acted: attempts %d, limit %+v", p.attempts, p.limit)
	}
	// The same copy still on screen does not re-arm (no new line printed).
	m = raw(t, m, "\r\n")
	if m.cur().panes[0].limit != nil {
		t.Fatal("the still-visible limit line re-armed after the cancel")
	}
	// Output pushes the copy out of the status area. The copy the user typed past
	// does not arm again on this pane within the hour (typedInPane).
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached, resets 3pm\r\n")
	if m.cur().panes[0].limit != nil {
		t.Fatal("a limit line printed again after the cancel re-armed within the hour")
	}
	// After the hour the same copy arms a new episode with its own id.
	*now = now.Add(episodeGap)
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached, resets 3pm\r\n")
	if l := m.cur().panes[0].limit; l == nil || !l.scheduled || l.id == ep {
		t.Fatalf("a re-printed limit line after an hour did not arm a new episode: %+v", l)
	}
	if s.msgs[len(s.msgs)-1].episode == ep {
		t.Fatal("the new episode reused the old id")
	}
}

func TestChoicePromptBlocksAutoResume(t *testing.T) {
	for _, prompt := range []string{"Proceed? [y/n]", "Continue (y/n)", "❯ 1. Yes\r\n  2. No, exit"} {
		t.Run(prompt, func(t *testing.T) {
			cfg := resume.Defaults()
			cfg.Enabled = true
			m, now, s := resumeModel(claudeAgents, cfg)
			m = startClaude(t, m)
			m = screen(t, m, "usage limit reached\r\n"+prompt+"\r\n")
			if m.cur().panes[0].limit == nil {
				t.Fatal("limit not recorded")
			}
			next, _ := m.Update(s.msgs[len(s.msgs)-1])
			m = next.(Model)
			*now = now.Add(ptyIdleFor)
			next, _ = m.Update(s.msgs[len(s.msgs)-1])
			m = next.(Model)
			p := m.cur().panes[0]
			if p.limit != nil || p.attempts != 0 {
				t.Fatalf("resume went ahead over a choice prompt: limit %+v attempts %d", p.limit, p.attempts)
			}
			if !strings.Contains(m.notice, "not sent") || !strings.Contains(m.notice, "choice prompt") {
				t.Fatalf("notice = %q", m.notice)
			}
		})
	}
}

func TestChatTypingCancelsScheduledResume(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatReady(t, f)
	var s scheduled
	d.m.after = recordAfter(&s)
	d.m.resumeCfg = resume.Defaults()
	d.m.resumeCfg.Enabled = true
	d.press(ctrlA())
	d.press(keyRune('R'))
	p := &d.m.cur().panes[0]
	p.limit = &limitState{id: 42, scheduled: true, at: t0.Add(time.Hour)}
	d.press(keyRune('h'))
	if d.m.cur().panes[0].limit != nil {
		t.Fatal("typing in a chat pane must cancel its scheduled resume")
	}
}

func TestFingerprintClockAndSpinnerAreIdleButCountersAreNot(t *testing.T) {
	idle := [][2]string{
		{"Working 00:12:05 · 1.4s", "Working 00:12:09 · 2.0s"},
		{"elapsed 1m 23s", "elapsed 1m 24s"},
		{"⠋ Thinking 12:01", "⠙ Thinking 12:02"},
	}
	for _, pair := range idle {
		if a, b := fingerprintLines([]string{pair[0]}), fingerprintLines([]string{pair[1]}); a != b {
			t.Errorf("clock/spinner redraw changed the fingerprint: %q vs %q", a, b)
		}
	}
	if a, b := fingerprintLines([]string{"3 of 9 files"}), fingerprintLines([]string{"4 of 9 files"}); a == b {
		t.Error("a counter that moved looked idle")
	}
}

// Re-arming an episode that already has a tick in flight leaves one chain: the
// old tick is dropped, and only the new one can fire.
func TestRearmDropsOldTick(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached, resets 3pm\r\n")
	old := m.cur().panes[0].limit.id
	oldTick := resumeMsg{pane: m.cur().panes[0].id, episode: old}

	p := &m.cur().panes[0]
	m.arm(p)
	if p.limit.id == old {
		t.Fatal("re-arm kept the episode id, so the old tick would still count")
	}
	next, _ := m.Update(oldTick)
	m = next.(Model)
	if p := m.cur().panes[0]; p.limit == nil || !p.limit.quietAt.IsZero() || p.attempts != 0 {
		t.Fatalf("the old tick acted after a re-arm: limit %+v attempts %d", p.limit, p.attempts)
	}
	if len(s.msgs) < 2 || s.msgs[len(s.msgs)-1].episode != m.cur().panes[0].limit.id {
		t.Fatal("the re-armed tick was not scheduled for the current episode")
	}
}

// A spend cap marks the pane but never schedules a resume, even with
// auto-resume on, and turning auto-resume on does not arm it either.
func TestSpendLimitNeverSchedules(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "You've hit your monthly spend limit\r\n")
	p := m.cur().panes[0]
	if p.limit == nil || !p.limit.spend {
		t.Fatalf("spend limit not recorded: %+v", p.limit)
	}
	if len(s.durs) != 0 || len(s.msgs) != 0 {
		t.Fatalf("spend limit scheduled: durs %v", s.durs)
	}
	if m.notice != "spend limit: auto-resume skipped" {
		t.Fatalf("notice = %q", m.notice)
	}
	if title := paneTitle(p, defaultPrefixName, t0, 200); !strings.Contains(title, "spend limit · auto-resume skipped") {
		t.Fatalf("title %q does not show the spend state", title)
	}
	m = prefixed(t, m, 'R') // toggle off
	m = prefixed(t, m, 'R') // toggle on again
	if len(s.durs) != 0 || m.cur().panes[0].limit == nil || !m.cur().panes[0].limit.spend {
		t.Fatalf("toggling must not arm a spend limit: durs %v", s.durs)
	}
}

// recordDesktop turns on desktop notifications for m and records the
// notify-send runs instead of making them. The returned slice grows as the
// commands of the returned messages are run with collect.
func recordDesktop(m Model) (Model, *[]runCall) {
	var calls []runCall
	m.notifyCfg.Desktop = true
	m.runNotify = func(path string, args ...string) error {
		calls = append(calls, runCall{path, args})
		return nil
	}
	m.lookPath = func(string) (string, error) { return "/fake/bin/notify-send", nil }
	return m, &calls
}

// rawNotify is raw, but it returns only the attention pass's command: the
// notifications for the output. The pane's own reader command is left out, since
// running it would wait for the next output of the PTY.
func rawNotify(t *testing.T, m Model, data string) (Model, tea.Cmd) {
	t.Helper()
	p := &m.cur().panes[0]
	next, _ := m.update(outputMsg{pane: p.id, sess: p.sess, data: []byte(data)})
	nm := next.(Model)
	return nm, nm.attend()
}

// notifiedBody is the body of the one notification a run of cmd sent, with its
// title. It fails when the count is not one.
func notifiedBody(t *testing.T, calls []runCall) (title, body string) {
	t.Helper()
	if len(calls) != 1 {
		t.Fatalf("notifications = %d, want 1: %v", len(calls), calls)
	}
	return calls[0].args[2], calls[0].args[3]
}

// A fired resume with the window blurred notifies "resumed" with the message sent.
func TestResumeFiredNotifiesResumedWithMessage(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m, calls := recordDesktop(m)
	m.termFocused = false
	m = startClaude(t, m)
	m = screen(t, m, "Claude usage limit reached. Your limit will reset at 3pm\r\n")
	*now = now.Add(time.Minute) // past quiet_seconds: the limit notice set the pane's quiet period
	next, _ := m.Update(s.msgs[len(s.msgs)-1])
	m = next.(Model)
	*now = now.Add(ptyIdleFor)
	next, cmd := m.Update(s.msgs[len(s.msgs)-1])
	m = next.(Model)
	collect(cmd)
	title, body := notifiedBody(t, *calls)
	if title != "bearcub: resumed" || !strings.HasPrefix(body, "claude in ") || !strings.HasSuffix(body, `: sent "continue"`) {
		t.Fatalf("notification = %q / %q", title, body)
	}
}

// A visible, focused pane that the user is looking at does not notify its resume.
func TestResumeFiredInFocusedPaneDoesNotNotify(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m, calls := recordDesktop(m)
	m = startClaude(t, m)
	m = screen(t, m, "Claude usage limit reached. Your limit will reset at 3pm\r\n")
	next, _ := m.Update(s.msgs[len(s.msgs)-1])
	m = next.(Model)
	*now = now.Add(ptyIdleFor)
	next, cmd := m.Update(s.msgs[len(s.msgs)-1])
	m = next.(Model)
	collect(cmd)
	if len(*calls) != 0 {
		t.Fatalf("a pane the user is looking at notified: %v", *calls)
	}
}

// max_attempts reached notifies "gave_up" with the attempt count, once.
func TestResumeGiveUpNotifiesGaveUp(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	cfg.MaxAttempts = 2
	m, now, s := resumeModel(claudeAgents, cfg)
	m, calls := recordDesktop(m)
	m.termFocused = false
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached\r\n")
	for i := 1; i <= 2; i++ {
		*now = now.Add(time.Minute) // past quiet_seconds between notices
		next, _ := m.Update(s.msgs[len(s.msgs)-1])
		m = next.(Model)
		*now = now.Add(ptyIdleFor)
		next, _ = m.Update(s.msgs[len(s.msgs)-1])
		m = next.(Model)
		*now = now.Add(10 * time.Minute) // the fire is a notice too, and the next copy is after the cooldown
		m = pushOutOfStatus(t, m, now)
		var cmd tea.Cmd
		m, cmd = rawNotify(t, m, fmt.Sprintf("usage limit reached again (%d)\r\n", i))
		collect(cmd)
		if i == 1 {
			*calls = nil // only the second, final give-up is under test
		}
	}
	title, body := notifiedBody(t, *calls)
	if title != "bearcub: gave_up" || !strings.HasSuffix(body, ": auto-resume gave up after 2 attempts") {
		t.Fatalf("notification = %q / %q", title, body)
	}
}

// A spend cap gives one notice, "gave_up", and not a second "limit" notice for
// the same screen.
func TestSpendCapNotifiesOnceAsGaveUp(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, _ := resumeModel(claudeAgents, cfg)
	m, calls := recordDesktop(m)
	m.termFocused = false
	m = startClaude(t, m)
	m, cmd := rawNotify(t, m, strings.Repeat("\r\n", 8)+"You've hit your monthly spend limit\r\n")
	collect(cmd)
	title, body := notifiedBody(t, *calls)
	if title != "bearcub: gave_up" || !strings.HasSuffix(body, ": spend cap, not resumed") {
		t.Fatalf("notification = %q / %q", title, body)
	}
}

// With on = ["resumed"] only, a spend cap sends nothing.
func TestGaveUpOffInConfigSendsNothing(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, _ := resumeModel(claudeAgents, cfg)
	m, calls := recordDesktop(m)
	m.notifyCfg.On = []notify.Event{notify.Resumed}
	m.termFocused = false
	m = startClaude(t, m)
	m, cmd := rawNotify(t, m, strings.Repeat("\r\n", 8)+"You've hit your monthly spend limit\r\n")
	collect(cmd)
	if len(*calls) != 0 {
		t.Fatalf("gave_up notified although it is off: %v", *calls)
	}
}

// A PTY pane arms only on a limit line in its status area: the last
// statusAreaLines (8) counted lines, where border-only lines do not count. A
// limit line printed higher up (more output came after it) is not an event,
// even though it is still in the scan window. The limit is the 9th counted line
// from the bottom here: 8 output lines below it. (It was 7 below it before the
// count moved from 6 to 8 lines, so 7 would now be inside the area.)
func TestPTYLimitOutsideStatusAreaDoesNotArm(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached, resets 3pm\r\n"+strings.Repeat("output line\r\n", 8))
	if p := m.cur().panes[0]; p.limit != nil {
		t.Fatalf("limit eight lines up armed a resume: %+v", p.limit)
	}
	if len(s.durs) != 0 {
		t.Fatalf("a tick was scheduled: %v", s.durs)
	}
}

// The same line inside the status area (five lines of output below it) arms.
func TestPTYLimitInStatusAreaArms(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, _ := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached, resets 3pm\r\n"+strings.Repeat("output line\r\n", 5))
	if p := m.cur().panes[0]; p.limit == nil {
		t.Fatal("limit in the status area did not arm")
	}
}

// claudeScreen is a Claude-like screen: the limit line, a blank, extra lines of
// output, then the input box (top border, prompt, bottom border) and two footer
// lines. Below the limit line there are extra+3 counted lines (the prompt and
// the two footers; the borders do not count).
func claudeScreen(extra int) string {
	return "usage limit reached, resets 3pm\r\n\r\n" +
		strings.Repeat("output line\r\n", extra) +
		"╭──────────────────────────────────╮\r\n" +
		"│ >                                │\r\n" +
		"╰──────────────────────────────────╯\r\n" +
		"? for shortcuts\r\n" +
		"Sonnet · bearcub · 12% context"
}

// A Claude-like screen arms: with 4 lines of output between the limit line and
// the box, the limit is the 8th counted line from the bottom (the prompt, the
// two footers and the 4 output lines are the 7 counted lines below it).
func TestPTYLimitAboveClaudeInputBoxArms(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = raw(t, m, claudeScreen(4))
	if p := m.cur().panes[0]; p.limit == nil || len(s.durs) == 0 {
		t.Fatalf("limit above the input box did not arm: limit %+v durs %v", p.limit, s.durs)
	}
}

// The same screen with 5 lines of output: the limit line is the 9th counted line
// from the bottom, outside the status area, so it does not arm. The limit line
// is checked to be on screen, so the negative result is not a scrolled-off line.
func TestPTYLimitNineCountedLinesUpDoesNotArm(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = raw(t, m, claudeScreen(5))
	if !strings.Contains(m.cur().panes[0].session.Emulator().Text(), "usage limit reached") {
		t.Fatal("test screen does not show the limit line")
	}
	if p := m.cur().panes[0]; p.limit != nil || len(s.durs) != 0 {
		t.Fatalf("limit nine counted lines up armed a resume: %+v durs %v", p.limit, s.durs)
	}
}

// Border-only lines do not count toward the status area: the limit line sits
// above 7 counted lines, each followed by a rule, so the window holds 14 lines
// below it but only 7 counted. It is the 8th counted line and arms.
func TestPTYBorderLinesDoNotCountTowardStatusArea(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	text := "usage limit reached, resets 3pm\r\n"
	for range 7 {
		text += "output line\r\n├──────────────┤\r\n"
	}
	m = raw(t, m, text)
	if p := m.cur().panes[0]; p.limit == nil || len(s.durs) == 0 {
		t.Fatalf("limit above 7 counted lines and rules did not arm: limit %+v durs %v", p.limit, s.durs)
	}
}

// Printed text on a PTY screen is not a limit: an indented line, a list item and
// a table row that hold the phrase do not arm a resume.
func TestPTYPrintedLimitTextDoesNotArm(t *testing.T) {
	for _, line := range []string{"    usage limit reached", "- usage limit reached", "| usage limit reached | 429 |"} {
		cfg := resume.Defaults()
		cfg.Enabled = true
		m, _, s := resumeModel(claudeAgents, cfg)
		m = startClaude(t, m)
		m = screen(t, m, line+"\r\n")
		if p := m.cur().panes[0]; p.limit != nil || len(s.durs) != 0 {
			t.Fatalf("printed %q armed a resume: limit=%+v durs=%v", line, p.limit, s.durs)
		}
	}
}

// hermesPTYAgents is a detected hermes that runs /bin/cat, so the PTY is real.
var hermesPTYAgents = []agents.Agent{{Name: "hermes", Binary: "hermes", Path: "/bin/cat", Found: true, ResumeArgs: []string{"--continue"}}}

// A usage limit is a resume, and it stays one when no spend line is on the
// screen (the billing wall rule must not catch every limit).
func TestUsageLimitAloneStillResumes(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached, resets 3pm\r\n")
	p := m.cur().panes[0]
	if p.limit == nil || p.limit.spend {
		t.Fatalf("usage limit alone: limit %+v", p.limit)
	}
	sess := p.session
	next, _ := m.Update(s.msgs[len(s.msgs)-1]) // first look
	m = next.(Model)
	*now = now.Add(ptyIdleFor)
	next, _ = m.Update(s.msgs[len(s.msgs)-1])
	m = next.(Model)
	if m.cur().panes[0].limit != nil {
		t.Fatal("usage limit alone was not resumed")
	}
	if !waitForOutput(sess, "continue") {
		t.Fatal("the resume message was not typed")
	}
}

// A billing line above the status area, seen on the screen, and then a usage
// limit in the status area: the episode is a spend cap and is never scheduled.
// The usage line is hermes's own clock line (turn_failure_copy.py:459).
func TestPTYBillingAboveStatusAreaMakesLimitSpend(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(hermesPTYAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "Billing or credits exhausted: HTTP 402\r\n"+strings.Repeat("output line\r\n", 8))
	if p := m.cur().panes[0]; p.limit != nil {
		t.Fatalf("billing line above the status area armed a resume: %+v", p.limit)
	}
	m = raw(t, m, "Limit resets at 15:42 (in 2h 05m).\r\n")
	p := m.cur().panes[0]
	if p.limit == nil || !p.limit.spend {
		t.Fatalf("usage limit on a screen with a billing line: limit %+v, want spend", p.limit)
	}
	if len(s.durs) != 0 {
		t.Fatalf("spend cap scheduled a resume: durs %v", s.durs)
	}
	if m.notice != "spend limit: auto-resume skipped" {
		t.Fatalf("notice = %q", m.notice)
	}
}

// A billing line that appears after the resume was armed: at fire time the
// episode gives up as a spend cap, and nothing is typed. The first look alone
// is enough, because the check runs before the idle measuring.
func TestPTYBillingAfterArmingGivesUpAtFire(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, s := resumeModel(hermesPTYAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "Limit resets at 15:42 (in 2h 05m).\r\n")
	if p := m.cur().panes[0]; p.limit == nil || p.limit.spend || !p.limit.scheduled {
		t.Fatalf("usage limit did not arm: %+v", p.limit)
	}
	msg := s.msgs[len(s.msgs)-1]
	m = raw(t, m, "Billing or credits exhausted: HTTP 402\r\n")
	next, _ := m.Update(msg)
	m = next.(Model)
	p := m.cur().panes[0]
	if p.limit == nil || !p.limit.spend || p.limit.scheduled || p.limit.held {
		t.Fatalf("billing line at fire time: limit %+v, want a spend cap that is not scheduled", p.limit)
	}
	if p.attempts != 0 {
		t.Fatalf("a spend cap at fire time counted an attempt: %d", p.attempts)
	}
	if !strings.Contains(paneTitle(p, defaultPrefixName, t0, 200), "spend limit") {
		t.Fatalf("title does not show the spend cap")
	}
}

// A limit line printed again after it left the status area arms a new episode.
// While a copy of the text stays in the status area, a re-print does not.
func TestRePrintedLimitLineArmsNewEpisode(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, _ := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached, resets 3pm\r\n")
	if m.cur().panes[0].limit == nil {
		t.Fatal("the first copy did not arm")
	}
	// The user typed, so the episode ends. The copy is still in the status area.
	m = cancelByToggle(t, m)
	m = raw(t, m, "x\r\n")
	m = raw(t, m, "usage limit reached, resets 3pm\r\n")
	if m.cur().panes[0].limit != nil {
		t.Fatal("a copy still in the status area re-armed")
	}
	// Output pushes that copy out of the status area; the next print is new.
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached, resets 3pm\r\n")
	if m.cur().panes[0].limit == nil {
		t.Fatal("a limit line printed again after it left the status area did not arm a new episode")
	}
}

// cancelByToggle ends the pending episode of the focused pane by turning
// auto-resume off and on again. Unlike typing, it leaves no typed-past record, so
// the tests can reach a later copy. The copy itself stays on screen.
func cancelByToggle(t *testing.T, m Model) Model {
	t.Helper()
	next, _ := m.toggleAutoResume()
	m = next.(Model)
	next, _ = m.toggleAutoResume()
	return next.(Model)
}

// pushOutOfStatus prints enough output to move the limit copy out of the status
// area, then lets the absence window pass: a second scan, 2.5s of wall time later.
func pushOutOfStatus(t *testing.T, m Model, now *time.Time) Model {
	t.Helper()
	m = raw(t, m, strings.Repeat("filler\r\n", statusAreaLines))
	*now = now.Add(limitAbsentFor + 500*time.Millisecond)
	return raw(t, m, "more output\r\n")
}

// claudeFrame is a claude screen: a banner, the text lines, a blank, and the
// input box with its footer. The limit line sits in the status area.
func claudeFrame(text string) []string {
	lines := []string{"banner", "banner", "banner", "banner"}
	lines = append(lines, strings.Split(text, "\n")...)
	return append(lines, "", "╭──────────────╮", "│ >            │", "╰──────────────╯", "? for shortcuts", "Sonnet · bearcub")
}

// redraw writes a frame the way Ink does: from the home position, each line
// cleared and written again, and the rest of the screen erased.
func redraw(t *testing.T, m Model, lines []string) Model {
	t.Helper()
	var b strings.Builder
	b.WriteString("\x1b[H")
	for _, l := range lines {
		b.WriteString("\x1b[2K" + l + "\r\n")
	}
	b.WriteString("\x1b[J")
	return raw(t, m, b.String())
}

// ghostFrame writes a frame below what is on the screen, leaving the old copy
// visible, the way a redraw without an erase does.
func ghostFrame(t *testing.T, m Model, lines []string) Model {
	t.Helper()
	return raw(t, m, strings.Join(lines, "\r\n")+"\r\n")
}

// fireOnce takes the pending resume of pane 0 to its fire: the first look starts
// the idle measurement, then the clock moves ptyIdleFor and the next look types
// the message. The recorded scheduler keeps the latest tick in s.msgs.
func fireOnce(t *testing.T, m Model, s *scheduled, now *time.Time) Model {
	t.Helper()
	deliver := func(msg tea.Msg) Model {
		next, _ := m.Update(msg)
		return next.(Model)
	}
	m = deliver(s.msgs[len(s.msgs)-1])
	*now = now.Add(ptyIdleFor)
	return deliver(s.msgs[len(s.msgs)-1])
}

// The row-shift redraw is the agent's own repaint: the same limit copy moves by a
// row, or a ghost copy is left above it. After the resume fired, neither may arm
// again, or bearcub types the message into a live agent once per redraw.
func TestRowShiftRedrawAfterFireArmsNothing(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	if len(s.msgs) != 1 || m.cur().panes[0].limit == nil {
		t.Fatalf("the limit did not arm once: %d ticks", len(s.msgs))
	}
	m = fireOnce(t, m, s, now)
	if p := m.cur().panes[0]; p.limit != nil || p.attempts != 1 {
		t.Fatalf("the resume did not fire: limit %+v, attempts %d", p.limit, p.attempts)
	}
	base := len(s.msgs)
	for k := range 10 {
		lines := claudeFrame("usage limit reached")
		if k%2 == 1 {
			lines = append([]string{""}, lines...)
		}
		m = redraw(t, m, lines)
	}
	if got := len(s.msgs) - base; got != 0 || m.cur().panes[0].limit != nil {
		t.Fatalf("10 row-shift redraws re-armed %d times, want 0", got)
	}
}

// A ghost duplicate: each redraw leaves the old copy visible and prints a new one.
func TestGhostDuplicateRedrawAfterFireArmsNothing(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	base := len(s.msgs)
	for range 10 {
		m = ghostFrame(t, m, claudeFrame("usage limit reached"))
	}
	if got := len(s.msgs) - base; got != 0 || m.cur().panes[0].limit != nil {
		t.Fatalf("10 ghost-duplicate redraws re-armed %d times, want 0", got)
	}
}

// A clear screen (erase and home) scanned blank forgets the copy, so the same
// text printed again after it is a new episode.
func TestClearedScreenThenReprintArmsNewEpisode(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, _ := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = cancelByToggle(t, m)
	m = raw(t, m, "\x1b[2J\x1b[H")
	// The screen stays clear past the absence window, over a second blank scan.
	*now = now.Add(limitAbsentFor + 500*time.Millisecond)
	m = raw(t, m, "\x1b[2J\x1b[H")
	m = redraw(t, m, claudeFrame("usage limit reached"))
	if m.cur().panes[0].limit == nil {
		t.Fatal("the reprint after a blank screen did not arm a new episode")
	}
}

// After a fire the same copy stays on screen and the agent is idle: no arm. The
// attempt cap is the one in noteLimit: a copy printed again after it left the
// status area is refused once max_attempts fires have been made.
func TestFiredCopyStaysQuietAndAttemptCapHolds(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	cfg.MaxAttempts = 1
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	base := len(s.msgs)
	for range 3 {
		m = raw(t, m, "\r\n")
	}
	if got := len(s.msgs) - base; got != 0 || m.cur().panes[0].limit != nil {
		t.Fatalf("the fired copy re-armed %d times while idle, want 0", got)
	}
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	if p := m.cur().panes[0]; p.limit == nil || !p.limit.gaveUp || len(s.msgs) != base {
		t.Fatalf("after the cap, a new copy: limit %+v, ticks %d (base %d), want gave up with no tick", p.limit, len(s.msgs), base)
	}
}

// The same still-visible copy never arms again, not even after the screen has
// scrolled under it: the copy keeps its line number while it moves up.
func TestStillVisibleLimitLineDoesNotRearm(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, _ := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = raw(t, m, strings.Repeat("filler\r\n", 30))
	m = raw(t, m, "usage limit reached, resets 3pm\r\n")
	if m.cur().panes[0].limit == nil {
		t.Fatal("the limit line at the bottom did not arm")
	}
	m.typedInPane(&m.cur().panes[0])
	m = raw(t, m, "x\r\n")
	if m.cur().panes[0].limit != nil {
		t.Fatal("the same visible copy re-armed")
	}
	// Scroll the screen by a line: the copy moves up one row, and it is still the same copy.
	m = raw(t, m, "\r\n\r\n")
	if m.cur().panes[0].limit != nil {
		t.Fatal("the same copy re-armed after the screen scrolled under it")
	}
}

// A reset more than eight days ahead is ignored, and the log says the fallback
// wait is used instead.
func TestFarResetIsLoggedAndFallsBack(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, _, _ := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached · resets Dec 1, 2030, 9am\r\n")
	p := m.cur().panes[0]
	if p.limit == nil {
		t.Fatal("the limit did not arm")
	}
	if p.limit.known {
		t.Fatal("a reset 8+ days ahead was used")
	}
	found := false
	for _, e := range m.resumeLog {
		if strings.Contains(e.detail, "reset time too far ahead, using fallback") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no log line for the far reset: %+v", m.resumeLog)
	}
}

// A frame erased and rewritten in two PTY reads: the scan between them sees an
// empty status area. The copy is not forgotten by one blank scan, so the rewrite
// is the same copy and does not arm, ten times over.
func TestSplitFrameRedrawAfterFireArmsNothing(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	base := len(s.msgs)
	for range 10 {
		m = raw(t, m, "\x1b[H\x1b[J")
		*now = now.Add(100 * time.Millisecond)
		m = redraw(t, m, claudeFrame("usage limit reached"))
		*now = now.Add(100 * time.Millisecond)
	}
	if got := len(s.msgs) - base; got != 0 || m.cur().panes[0].limit != nil {
		t.Fatalf("10 split-frame redraws re-armed %d times, want 0", got)
	}
}

// A copy is forgotten only after 2.5s of wall time absent AND two scans in a row.
// One blank scan, or two blank scans at the same instant, is not enough; the
// reprint after the window arms a new episode.
func TestAbsenceNeedsTwoScansAndWallTime(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, _ := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = cancelByToggle(t, m)
	// One blank scan long after the copy was seen: still not forgotten.
	m = raw(t, m, "\x1b[2J\x1b[H")
	*now = now.Add(time.Minute)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	if m.cur().panes[0].limit != nil {
		t.Fatal("one blank scan forgot the copy")
	}
	// Two blank scans at the same instant: two scans, no wall time.
	m = raw(t, m, "\x1b[2J\x1b[H")
	m = raw(t, m, "\x1b[2J\x1b[H")
	m = redraw(t, m, claudeFrame("usage limit reached"))
	if m.cur().panes[0].limit != nil {
		t.Fatal("two blank scans with no wall time forgot the copy")
	}
	// Absent 2.5s across two scans: forgotten, so the reprint arms.
	m = raw(t, m, "\x1b[2J\x1b[H")
	*now = now.Add(limitAbsentFor + 500*time.Millisecond)
	m = raw(t, m, "\x1b[2J\x1b[H")
	m = redraw(t, m, claudeFrame("usage limit reached"))
	if m.cur().panes[0].limit == nil {
		t.Fatal("a copy absent 2.5s across two scans, then printed again, did not arm")
	}
}

// narrow sets the emulator of the first pane to cols columns, so the lines the
// agent prints are soft-wrapped at that width the way a narrow pane draws them.
func narrow(t *testing.T, m Model, cols int) Model {
	t.Helper()
	m.cur().panes[0].session.Emulator().Resize(cols, 40)
	return m
}

// A limit line that a narrow pane soft-wraps keeps its reset time: the reset is
// read from the joined line, not lost at the row break ("…rese" / "ts 3pm").
func TestSoftWrappedLimitLineKeepsItsResetTime(t *testing.T) {
	for _, tc := range []struct {
		cols int
		text string
	}{
		{28, "You've hit your limit · resets in 2m"},
		{28, "You've hit your limit · resets 3pm"},
		{30, "You've hit your limit · resets in 2m"},
		{30, "You've hit your limit · resets 3pm"},
	} {
		m, _, _ := resumeModel(claudeAgents, guardCfg())
		m = startClaude(t, m)
		m = narrow(t, m, tc.cols)
		m = redraw(t, m, claudeFrame(tc.text))
		p := m.cur().panes[0]
		if p.limit == nil || !p.limit.known {
			t.Errorf("%d columns, %q: limit %+v, want a parsed reset time (known)", tc.cols, tc.text, p.limit)
		}
	}
}

// Widening a pane re-wraps the limit line onto one row. The same copy is not new:
// it does not arm again, and the reset read at the narrow width is kept.
func TestResizeRewrapOfArmedLimitDoesNotRearm(t *testing.T) {
	m, _, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = narrow(t, m, 28)
	m = redraw(t, m, claudeFrame("You've hit your limit · resets in 2m"))
	p := m.cur().panes[0]
	if p.limit == nil || !p.limit.known {
		t.Fatalf("narrow copy: limit %+v, want an armed reset (known)", p.limit)
	}
	id, durs := p.limit.id, len(s.durs)
	m = narrow(t, m, 80)
	m = redraw(t, m, claudeFrame("You've hit your limit · resets in 2m"))
	p = m.cur().panes[0]
	if p.limit == nil || p.limit.id != id || len(s.durs) != durs {
		t.Fatalf("widened copy re-armed: limit %+v, schedules %d -> %d", p.limit, durs, len(s.durs))
	}
}

// A full-width row that ends with a real line break is not a soft wrap: the next
// row is a separate line and is not joined to it. "rese" alone has no reset.
func TestFullWidthRowWithLineBreakIsNotJoined(t *testing.T) {
	m, _, _ := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = narrow(t, m, 28)
	m = redraw(t, m, claudeFrame("You've hit your limit · rese\nts 3pm"))
	p := m.cur().panes[0]
	if p.limit == nil || p.limit.known {
		t.Fatalf("separate rows were joined: limit %+v, want a fallback (not known)", p.limit)
	}
}

// A copy the user typed past is skipped with a notice that says what re-arms it,
// and the pane title says "typed past" until the copy arms or the toggle clears it.
func TestTypedPastSkipNoticesAndShowsInTitle(t *testing.T) {
	m, now, _ := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m, _ = press(t, m, keyRune('f'))
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	p := m.cur().panes[0]
	if p.limit != nil {
		t.Fatal("the typed-past copy re-armed")
	}
	want := "auto-resume: this limit was typed past earlier; not re-armed · ctrl-a R twice clears that, then a new copy arms"
	if m.notice != want {
		t.Fatalf("notice = %q\n want %q", m.notice, want)
	}
	if title := paneTitle(p, defaultPrefixName, m.clock(), 200); !strings.Contains(title, "typed past") {
		t.Fatalf("title %q does not say typed past", title)
	}
	m = cancelByToggle(t, m)
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	p = m.cur().panes[0]
	if p.limit == nil {
		t.Fatal("after the toggle the copy did not arm")
	}
	if title := paneTitle(p, defaultPrefixName, m.clock(), 200); strings.Contains(title, "typed past") {
		t.Fatalf("title after the copy armed still says typed past: %q", title)
	}
}

// resumeSuffixFit keeps the resume time whenever any room for it exists, and
// drops the countdown first. A pane that waits 34 minutes is the test case.
func TestResumeSuffixFitDegradesInSteps(t *testing.T) {
	now := time.Date(2026, 11, 30, 14, 0, 0, 0, time.UTC)
	waiting := pane{autoResume: true, limit: &limitState{scheduled: true, at: now.Add(34 * time.Minute)}}
	cases := []struct {
		width int
		want  string
	}{
		{40, " · limit · resumes 14:34 · ⟳ 34m00s"},
		{24, " · limit 14:34 ⟳"},
		{16, " · limit 14:34 ⟳"},
		{10, " · ⟳ 14:34"},
		{8, " · 14:34"},
		{4, " · ⟳"},
		{2, ""},
	}
	for _, c := range cases {
		if got := resumeSuffixFit(waiting, defaultPrefixName, now, c.width); got != c.want {
			t.Errorf("width %d: %q, want %q", c.width, got, c.want)
		}
	}
	// Auto-resume off: the label and its time, then the time alone.
	off := pane{limit: &limitState{scheduled: true, at: now.Add(34 * time.Minute)}}
	for _, c := range []struct {
		width int
		want  string
	}{{40, " · limit · resumes 14:34"}, {16, " · limit 14:34"}, {8, " · 14:34"}, {4, ""}} {
		if got := resumeSuffixFit(off, defaultPrefixName, now, c.width); got != c.want {
			t.Errorf("auto-resume off, width %d: %q, want %q", c.width, got, c.want)
		}
	}
	// No resume due: the label is shortened, the mark stays.
	hit := pane{autoResume: true, limit: &limitState{spend: true}}
	if got := resumeSuffixFit(hit, defaultPrefixName, now, 16); got != " · spend cap ⟳" {
		t.Errorf("spend cap at 16: %q", got)
	}
	if got := resumeSuffixFit(hit, defaultPrefixName, now, 40); got != " · spend limit · auto-resume skipped · ⟳" {
		t.Errorf("spend cap at 40: %q", got)
	}
}

// titleFit gives the resume suffix priority over the status word: " · running"
// drops first, then the suffix shrinks. Widths 16, 24 and 40 are the test points.
func TestTitleFitKeepsResumeSuffixOverRunning(t *testing.T) {
	now := time.Date(2026, 11, 30, 14, 0, 0, 0, time.UTC)
	p := pane{autoResume: true, limit: &limitState{scheduled: true, at: now.Add(34 * time.Minute)}}
	for _, c := range []struct {
		width int
		want  string
	}{
		{60, "claude · running · limit · resumes 14:34 · ⟳ 34m00s"},
		{46, "claude · limit · resumes 14:34 · ⟳ 34m00s"},
		{40, "claude · limit 14:34 ⟳"},
		{24, "claude · limit 14:34 ⟳"},
		{16, "claude · ⟳ 14:34"},
	} {
		got := titleFit("claude", " · running", p, defaultPrefixName, now, c.width)
		if got != c.want {
			t.Errorf("width %d: %q, want %q", c.width, got, c.want)
		}
		if w := ansi.StringWidth(got); w > c.width {
			t.Errorf("width %d: title is %d cells", c.width, w)
		}
	}
	// Without a limit the status word stays when it fits.
	if got := titleFit("claude", " · running", pane{}, defaultPrefixName, now, 40); got != "claude · running" {
		t.Errorf("no limit: %q", got)
	}
}
