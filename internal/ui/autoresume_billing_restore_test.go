//go:build unix

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// writeFakeClaude writes a stand-in for the claude binary: a shell script that
// execs cat, so the PTY is real and reads back. Nothing real is launched.
func writeFakeClaude(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexec /bin/cat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestBillingMarkSurvivesSaveAndRestore runs the real quit save and the real
// restore. A pane marked billing_seen is saved, then restored: the mark is set,
// the title says "billing seen", a usage-limit copy does not arm, and typing
// clears the mark, after which the same copy arms (so the first result is the
// mark's doing, not a detector that never arms).
func TestBillingMarkSurvivesSaveAndRestore(t *testing.T) {
	fake := writeFakeClaude(t)
	list := []agents.Agent{{Name: "claude", Binary: "claude", Path: fake, Found: true, ResumeArgs: []string{"--continue"}}}
	cfg := resume.Defaults()
	cfg.Enabled = true
	cwd := t.TempDir()
	file := filepath.Join(t.TempDir(), "w.toml")

	// Save: a running claude pane sees billing text in its title (read once).
	m, _, _ := resumeModel(list, cfg)
	m = m.WithWorkspace(file, cwd, nil)
	m = startClaude(t, m)
	m = raw(t, m, "\x1b]0;Spend limit reached.\x07output\r\n")
	if !m.cur().panes[0].billing {
		t.Fatal("setup: the billing title did not set the mark")
	}
	next, cmd := m.quit()
	m = finishQuit(t, next.(Model), cmd)
	assertSessionOver(t, m.cur().panes[0].session)

	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("workspace not saved: %v", err)
	}
	if !strings.Contains(string(data), "billing_seen = true") {
		t.Fatalf("saved workspace lacks billing_seen:\n%s", data)
	}
	ws, err := workspace.Load(file, cwd)
	if err != nil || ws == nil {
		t.Fatalf("load saved workspace: %v", err)
	}
	if n := ws.Tabs[0].Root; !n.Billing || !n.AutoResume {
		t.Fatalf("loaded pane billing=%v auto=%v, want both true", n.Billing, n.AutoResume)
	}

	// Restore: the saved file through the real restore and relaunch path.
	m, _, _ = resumeModel(list, cfg)
	m = sized(m.WithWorkspace("", cwd, ws), 80, 24)
	m, cmd = update(t, m, detectedMsg{scan: m.scan, agents: list})
	for _, msg := range collect(cmd) {
		if st, ok := msg.(startedMsg); ok {
			m, _ = update(t, m, st)
		}
	}
	t.Cleanup(func() {
		for _, t := range m.tabs {
			for _, p := range t.panes {
				if f := p.release(); f != nil {
					f()
				}
			}
		}
	})
	p := m.cur().panes[0]
	if p.session == nil {
		t.Fatal("restored pane did not start its agent")
	}
	if !p.billing {
		t.Fatal("restored pane lost the billing mark")
	}
	if !strings.Contains(m.View(), billingTag) {
		t.Fatalf("restored pane does not show %q:\n%s", billingTag, m.View())
	}

	// A usage-limit copy does not arm while the mark is set.
	m = screen(t, m, "Claude usage limit reached. Your limit will reset at 3pm\r\n")
	if p := m.cur().panes[0]; p.limit != nil && (p.limit.scheduled || !p.limit.spend) {
		t.Fatalf("usage limit armed on a billing pane: %+v", p.limit)
	}

	// Typing clears the mark and the tag.
	m = send(t, m, keyRune('x'))
	if m.cur().panes[0].billing {
		t.Fatal("typing did not clear the restored billing mark")
	}
	if strings.Contains(m.View(), billingTag) {
		t.Fatalf("the tag is still shown after typing:\n%s", m.View())
	}

	// Control: the same copy arms on a fresh pane without the mark, so the
	// result above comes from the mark and not from a detector that never arms.
	fresh, _, _ := resumeModel(list, cfg)
	fresh = startClaude(t, fresh)
	fresh = screen(t, fresh, "Claude usage limit reached. Your limit will reset at 3pm\r\n")
	if p := fresh.cur().panes[0]; p.limit == nil || !p.limit.scheduled {
		t.Fatalf("control: a pane without the mark did not arm: %+v", p.limit)
	}
}
