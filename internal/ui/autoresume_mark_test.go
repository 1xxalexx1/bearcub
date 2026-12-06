//go:build unix

package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// TestMouseAndPrefixKeepBillingMark: the billing mark is cleared by text input
// only. A mouse press into the agent, the prefix byte, and arrow keys leave it set.
// Text, a paste and enter clear it.
func TestMouseAndPrefixKeepBillingMark(t *testing.T) {
	m, _ := rawCatModel(t, "\x1b[?1000h\x1b[?1006h")
	m.cur().panes[0].billing = true
	m = send(t, m, mouseClick(5, 4))
	if !m.cur().panes[0].billing {
		t.Fatal("a mouse press into the agent cleared the billing mark")
	}
	m = send(t, m, ctrlA())
	m = send(t, m, ctrlA()) // the prefix byte goes to the agent
	if !m.cur().panes[0].billing {
		t.Fatal("the prefix byte cleared the billing mark")
	}
	m = send(t, m, tea.KeyMsg{Type: tea.KeyUp})
	if !m.cur().panes[0].billing {
		t.Fatal("an arrow key cleared the billing mark")
	}
	m = send(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	if m.cur().panes[0].billing {
		t.Fatal("typed text did not clear the billing mark")
	}
}

// TestPasteAndEnterClearBillingMark: a paste and enter are text input and clear
// the mark, as typing does.
func TestPasteAndEnterClearBillingMark(t *testing.T) {
	for _, key := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune("pasted"), Paste: true},
		{Type: tea.KeyEnter},
	} {
		m, _ := rawCatModel(t, "")
		m.cur().panes[0].billing = true
		m = send(t, m, key)
		if m.cur().panes[0].billing {
			t.Fatalf("key %v did not clear the billing mark", key)
		}
	}
}

// TestBillingTagInTitle: a pane with the billing mark shows "billing seen" in its
// title at every width that holds the tag, and never overflows the width.
func TestBillingTagInTitle(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	p := pane{billing: true}
	for w := 12; w <= 80; w++ {
		got := titleFit("claude", "", p, "ctrl-a ", now, w)
		if len(got) > 0 && ansi.StringWidth(got) > w {
			t.Fatalf("width %d: title %q is wider than the width", w, got)
		}
	}
	if got := titleFit("claude", "", p, "ctrl-a ", now, 40); !strings.Contains(got, "billing seen") {
		t.Fatalf("title = %q, want the billing tag", got)
	}
	plain := pane{}
	if got := titleFit("claude", "", plain, "ctrl-a ", now, 40); strings.Contains(got, "billing") {
		t.Fatalf("title without the mark = %q", got)
	}
}

// TestAPIKeyPaneNeverAutoResumes: a pane launched with an API-key preset does not
// turn auto-resume on unless [resume] api_key_panes is set. ctrl-a R says why. A
// flag set some other way is still not allowed to fire: the fire is skipped.
func TestAPIKeyPaneNeverAutoResumes(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	p := &r.m.cur().panes[0]
	p.preset = "openrouter"
	p.autoResume = false
	r.m.resumeCfg.APIKeyPanes = false
	r.m = r.toggle(r.m)
	if p := &r.m.cur().panes[0]; p.autoResume {
		t.Fatal("ctrl-a R turned auto-resume on for an API-key pane")
	}
	if !strings.Contains(r.m.notice, "api_key_panes") {
		t.Fatalf("notice = %q, want the reason and the config key", r.m.notice)
	}

	// The flag set some other way (a restored workspace): the fire still never sends.
	r2 := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r2.stop()
	r2.m.cur().panes[0].preset = "openrouter"
	r2.m.resumeCfg.APIKeyPanes = false
	r2.exec(safetyStep{Kind: stLimit, Fam: 0, Reset: 1})
	r2.exec(stepOf(stWait))
	r2.exec(stepOf(stSettle))
	r2.exec(stepOf(stWait))
	r2.exec(stepOf(stSettle))
	if r2.fail != nil {
		t.Fatal(r2.fail)
	}
	if r2.stats.sends != 0 {
		t.Fatalf("an API-key pane sent %d resumes with api_key_panes off", r2.stats.sends)
	}
}

// TestAPIKeyPaneAutoResumesWhenAllowed: with api_key_panes = true the same pane
// may turn auto-resume on, and its usage limit fires as any pane's does.
func TestAPIKeyPaneAutoResumesWhenAllowed(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	p := &r.m.cur().panes[0]
	p.preset = "openrouter"
	p.autoResume = false
	r.m.resumeCfg.APIKeyPanes = true
	r.m = r.toggle(r.m)
	if !r.m.cur().panes[0].autoResume {
		t.Fatal("api_key_panes = true did not allow auto-resume on an API-key pane")
	}
}

// TestTitleBillingIsReadOnce: a billing title sets the mark once. Typing clears
// it, and the same title still set does not set it again at the next output
// (scrollback lines are read once in the same way).
func TestTitleBillingIsReadOnce(t *testing.T) {
	r := newSafetyRun(t, t.Name(), safetyScenario{Family: "claude", MaxAttempts: 5})
	defer r.stop()
	r.raw(stScroll, "\x1b]0;Spend limit reached.\x07output\r\n")
	if !r.m.cur().panes[0].billing {
		t.Fatal("billing title did not set the mark")
	}
	r.key(stKey, keyRune('k'))
	r.raw(stScroll, "more output\r\n")
	if r.m.cur().panes[0].billing {
		t.Fatal("the same billing title set the mark again after typing")
	}
	r.raw(stScroll, "\x1b]0;Spend limit reached again.\x07output\r\n")
	if !r.m.cur().panes[0].billing {
		t.Fatal("a new billing title did not set the mark")
	}
}
