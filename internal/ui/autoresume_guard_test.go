//go:build unix

package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/resume"
)

// The guards that bound auto-resume whatever the freshness heuristic decides:
// a typed-past copy stays shut for an hour, a copy seen within ten minutes of a
// resume is shown and not armed, copies are one by their phrase, a copy absent
// through a long quiet stretch is forgotten, and a custom agent that runs claude
// reads with the claude rules.

// guardCfg is the enabled default config.
func guardCfg() resume.Config {
	cfg := resume.Defaults()
	cfg.Enabled = true
	return cfg
}

// guardBoxFrame is a claude screen whose input box has rows text rows. A box
// that grows pushes the limit copy up out of the status area.
func guardBoxFrame(text string, rows int) []string {
	lines := []string{"banner", "banner", "banner", "banner", text, ""}
	lines = append(lines, "╭──────────────╮")
	for range rows {
		lines = append(lines, "│ > draft      │")
	}
	return append(lines, "╰──────────────╯", "? for shortcuts", "Sonnet · bearcub")
}

// guardSpinnerFrame is a claude screen with a working line, as the agent draws it
// while it runs a tool; k changes the seconds shown.
func guardSpinnerFrame(k int) []string {
	return []string{"banner", "banner", "banner", "banner", fmt.Sprintf("✻ Working… (%ds)", k+1), "", "╭──╮", "│ >│", "╰──╯", "? for shortcuts", "Sonnet · bearcub"}
}

// guardLogged reports whether the resume history of m has a line with detail text.
func guardLogged(m Model, text string) bool {
	for _, e := range m.resumeLog {
		if strings.Contains(e.detail, text) {
			return true
		}
	}
	return false
}

// Guard 1: a copy the user typed past is not armed again on this pane while the
// box grows past the status area and shrinks back with the draft.
func TestGuardTypedPastCopyStaysShutWhenTheBoxGrowsAndShrinks(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	if m.cur().panes[0].limit == nil {
		t.Fatal("the first copy did not arm")
	}
	m, _ = press(t, m, keyRune('f'))
	if m.cur().panes[0].limit != nil {
		t.Fatal("typing did not cancel the pending resume")
	}
	base := len(s.msgs)
	for k := range 10 {
		m = redraw(t, m, guardBoxFrame("usage limit reached", k+2))
		*now = now.Add(400 * time.Millisecond)
	}
	m = redraw(t, m, guardBoxFrame("usage limit reached", 1))
	if p := m.cur().panes[0]; p.limit != nil || len(s.msgs) != base {
		t.Fatalf("the typed-past copy re-armed: limit %+v, new resumes %d", p.limit, len(s.msgs)-base)
	}
}

// Guard 1: turning auto-resume off and on clears the typed-past record, so the
// copy arms again once it has left the status area.
func TestGuardToggleClearsTheTypedPastRecord(t *testing.T) {
	m, now, _ := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m, _ = press(t, m, keyRune('f'))
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	if m.cur().panes[0].limit != nil {
		t.Fatal("the typed-past copy re-armed within the hour")
	}
	m = cancelByToggle(t, m)
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	if m.cur().panes[0].limit == nil {
		t.Fatal("after toggling auto-resume off and on, the copy did not arm")
	}
}

// Guard 2: after a resume fires on a PTY pane, the same copy that comes back after
// a spinner pushed it out is shown as limited and not armed. No second send.
func TestGuardPostFireCooldownStopsASecondSend(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	if p := m.cur().panes[0]; p.attempts != 1 {
		t.Fatalf("the resume did not fire: attempts %d", p.attempts)
	}
	base := len(s.msgs)
	for k := range 8 {
		m = redraw(t, m, guardSpinnerFrame(k))
		*now = now.Add(500 * time.Millisecond)
	}
	m = redraw(t, m, claudeFrame("usage limit reached"))
	p := m.cur().panes[0]
	if got := len(s.msgs) - base; got != 0 {
		t.Fatalf("%d resumes scheduled within 10m of a fire, want 0", got)
	}
	if p.waiting() || p.attempts != 1 {
		t.Fatalf("a second send is armed: limit %+v, attempts %d", p.limit, p.attempts)
	}
	if p.limit == nil || paneBadge(p) != badgeLimited {
		t.Fatalf("the copy within 10m of a fire is not shown as limited: limit %+v", p.limit)
	}
	if !guardLogged(m, "limit seen again within 10m of a resume: not re-armed") {
		t.Fatal("no log line for the copy within 10m of a fire")
	}
}

// Guard 2: the same copy is shown once, and the log line is written once.
func TestGuardPostFireCooldownLogsOnce(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	for k := range 3 {
		m = pushOutOfStatus(t, m, now)
		m = raw(t, m, fmt.Sprintf("usage limit reached again %d\r\n", k))
	}
	n := 0
	for _, e := range m.resumeLog {
		if strings.Contains(e.detail, "limit seen again within 10m of a resume") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the cooldown line was logged %d times, want 1", n)
	}
}

// Guard 2: the limited badge of a copy within the cooldown is an event, so the
// desktop notification goes out through the normal attention path.
func TestGuardPostFireCooldownNotifiesLimit(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m, calls := recordDesktop(m)
	m.termFocused = false
	m = startClaude(t, m)
	m = screen(t, m, "usage limit reached\r\n")
	m = fireOnce(t, m, s, now)
	*calls = nil
	*now = now.Add(time.Minute) // past quiet_seconds since the fire
	m = pushOutOfStatus(t, m, now)
	m, c := rawNotify(t, m, "usage limit reached\r\n")
	collect(c)
	title, body := notifiedBody(t, *calls)
	if title != "bearcub: limit" || !strings.HasPrefix(body, "claude in ") {
		t.Fatalf("notification = %q / %q", title, body)
	}
}

// Guard 2: the cooldown is ten minutes. A copy after it arms as a new episode.
func TestGuardCopyArmsAgainAfterTheCooldown(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	m = fireOnce(t, m, s, now)
	*now = now.Add(10 * time.Minute)
	m = pushOutOfStatus(t, m, now)
	m = raw(t, m, "usage limit reached\r\n")
	if m.cur().panes[0].limit == nil || !m.cur().panes[0].waiting() {
		t.Fatal("a copy ten minutes after a fire did not arm")
	}
}

// Guard 2: a rewrapped copy after a fire (the phrase on one line, the reset on the
// next) is the same copy and does not send again.
func TestGuardRewrapAfterFireDoesNotSendAgain(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached · resets 3pm"))
	m = fireOnce(t, m, s, now)
	base := len(s.msgs)
	m = redraw(t, m, claudeFrame("usage limit reached ·\nresets 3pm"))
	if got := len(s.msgs) - base; got != 0 || m.cur().panes[0].waiting() {
		t.Fatalf("the rewrapped copy scheduled %d resumes", got)
	}
}

// Guard 4: a limit printed after a long quiet stretch arms. The copy was erased
// while the episode waited, the wait ended with its line gone, the pane was quiet
// for ten minutes (the countdown tick sees it), and then the copy was printed
// again. A scan alone would take it for the copy it saw before.
func TestGuardQuietExpiryArmsAPrintAfterALongQuiet(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached · resets 3pm"))
	if m.cur().panes[0].limit == nil {
		t.Fatal("the copy did not arm")
	}
	m = redraw(t, m, claudeFrame(""))
	m = deliver(m, s.msgs[len(s.msgs)-1])
	if m.cur().panes[0].limit != nil {
		t.Fatal("the wait with its line gone was not ended")
	}
	*now = now.Add(10 * time.Minute)
	next, _ := m.Update(countdownMsg{})
	m = next.(Model)
	m = redraw(t, m, claudeFrame("usage limit reached · resets 3pm"))
	if m.cur().panes[0].limit == nil {
		t.Fatal("a limit printed after ten quiet minutes did not arm")
	}
}

// Guard 4: the same, but the copy is printed while the agent is still printing
// (no quiet): the countdown tick does not forget it, so it is not a new copy.
func TestGuardQuietExpiryNeedsAQuietPane(t *testing.T) {
	m, now, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached · resets 3pm"))
	m = redraw(t, m, claudeFrame(""))
	m = deliver(m, s.msgs[len(s.msgs)-1])
	*now = now.Add(time.Second)
	m = raw(t, m, "still printing\r\n")
	next, _ := m.Update(countdownMsg{})
	m = next.(Model)
	m = redraw(t, m, claudeFrame("usage limit reached · resets 3pm"))
	if m.cur().panes[0].limit != nil {
		t.Fatal("a copy redrawn while the pane still prints was taken for a new copy")
	}
}

// Guard 5: a custom agent whose binary is claude reads with the claude rules, by
// its binary, whatever its pane name: a tool-result 429 line does not arm.
func TestGuardCustomClaudeBinaryUsesClaudeRules(t *testing.T) {
	for _, name := range []string{"Claude", "claude-work"} {
		list := []agents.Agent{{Name: name, Binary: "claude", Path: "/bin/cat", Found: true, Custom: true, ResumeArgs: []string{"--continue"}}}
		m, _, s := resumeModel(list, guardCfg())
		m = startClaude(t, m)
		m = redraw(t, m, claudeFrame("⎿  Error: 429 Too Many Requests from fetch tool"))
		if len(s.msgs) != 0 || m.cur().panes[0].limit != nil {
			t.Fatalf("%s (binary claude): a tool-result 429 line armed a resume", name)
		}
		m = redraw(t, m, claudeFrame("API Error: 429 Too Many Requests"))
		if m.cur().panes[0].limit == nil {
			t.Fatalf("%s (binary claude): claude's own API Error 429 line did not arm", name)
		}
	}
}

// Guard 5: the family is the binary, so a custom agent named "claude-tool" that
// runs another binary is not read as claude. (A custom agent named exactly
// "claude" is refused by config, so the name rule of resumeFamily is not reached
// from config.toml.)
func TestGuardCustomNameClaudeWithOtherBinaryIsNotClaude(t *testing.T) {
	list := []agents.Agent{{Name: "claude-tool", Binary: "mytool", Path: "/bin/cat", Found: true, Custom: true}}
	m, _, _ := resumeModel(list, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("⎿  Error: 429 Too Many Requests from fetch tool"))
	if m.cur().panes[0].limit == nil {
		t.Fatal("a custom agent running mytool was read with the claude rules")
	}
}
