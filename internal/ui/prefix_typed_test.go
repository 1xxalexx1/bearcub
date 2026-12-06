//go:build unix

package ui

import "testing"

// A doubled prefix key (ctrl-a ctrl-a) sends the prefix byte to the agent, so it
// is input to the agent like any other key: it cancels a pending resume.
func TestDoubledPrefixByteCancelsPendingResume(t *testing.T) {
	m, _, s := resumeModel(claudeAgents, guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("usage limit reached"))
	if p := m.cur().panes[0]; p.limit == nil || !p.limit.scheduled {
		t.Fatal("precondition: the copy did not arm")
	}
	base := len(s.msgs)
	m, _ = press(t, m, ctrlA())
	m, _ = press(t, m, ctrlA())
	if p := m.cur().panes[0]; p.limit != nil {
		t.Fatalf("the doubled prefix byte was sent to the agent but did not cancel the pending resume: limit %+v", p.limit)
	}
	if m.notice != "auto-resume cancelled: you typed in this pane" {
		t.Fatalf("notice = %q", m.notice)
	}
	_ = base
}
