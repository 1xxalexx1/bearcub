//go:build unix

package ui

import (
	"strings"
	"testing"
)

// sameBody reports whether a and b are the same cached slice, not a re-render.
func sameBody(a, b []string) bool {
	return len(a) > 0 && len(a) == len(b) && &a[0] == &b[0]
}

// sessionPaneBody renders pane 1 of the active tab at iw x ih.
func sessionPaneBody(m Model, iw, ih int) []string {
	p := m.cur().panes[0]
	return m.paneBody(p, true, iw, ih)
}

func TestBodyCacheReusesUnchangedScreen(t *testing.T) {
	m := launch(t, detectModel(catAgents))
	sess := m.cur().panes[0].sess
	m, _ = update(t, m, outputMsg{pane: 1, sess: sess, data: []byte("hello there\r\n")})

	first := sessionPaneBody(m, 30, 6)
	if !strings.Contains(first[0]+first[1], "hello there") {
		t.Fatalf("body does not show the output: %q", first)
	}
	if again := sessionPaneBody(m, 30, 6); !sameBody(first, again) {
		t.Fatal("an unchanged screen must come from the cache")
	}
}

func TestBodyCacheInvalidatedByOutput(t *testing.T) {
	m := launch(t, detectModel(catAgents))
	sess := m.cur().panes[0].sess
	m, _ = update(t, m, outputMsg{pane: 1, sess: sess, data: []byte("first\r\n")})
	before := sessionPaneBody(m, 30, 6)

	m, _ = update(t, m, outputMsg{pane: 1, sess: sess, data: []byte("second\r\n")})
	after := sessionPaneBody(m, 30, 6)
	if sameBody(before, after) {
		t.Fatal("new output must re-render the body")
	}
	if !strings.Contains(strings.Join(after, "\n"), "second") {
		t.Fatalf("body misses the new output: %q", after)
	}
}

func TestBodyCacheInvalidatedByResize(t *testing.T) {
	m := launch(t, detectModel(catAgents))
	sess := m.cur().panes[0].sess
	m, _ = update(t, m, outputMsg{pane: 1, sess: sess, data: []byte("resize me\r\n")})
	before := sessionPaneBody(m, 30, 6)

	if after := sessionPaneBody(m, 20, 4); sameBody(before, after) || len(after) != 4 {
		t.Fatalf("a new size must re-render at that size: got %d lines", len(after))
	}
}

func TestBodyCacheInvalidatedByThemeChange(t *testing.T) {
	m := launch(t, detectModel(catAgents))
	sess := m.cur().panes[0].sess
	m, _ = update(t, m, outputMsg{pane: 1, sess: sess, data: []byte("themed\r\n")})
	before := sessionPaneBody(m, 30, 6)

	m = m.applyTheme(themeMono)
	if after := sessionPaneBody(m, 30, 6); sameBody(before, after) {
		t.Fatal("a theme change must re-render the body")
	}
}

func TestBodyCacheInvalidatedByFocusChange(t *testing.T) {
	m := launch(t, detectModel(catAgents))
	p := m.cur().panes[0]
	before := m.paneBody(p, true, 30, 6)
	if after := m.paneBody(p, false, 30, 6); sameBody(before, after) {
		t.Fatal("losing focus must re-render: the cursor is only drawn on the focused pane")
	}
}

// TestOutputOrderThroughUpdate sends numbered chunks through Update and checks
// that the screen shows them in order, as the coalesced reader delivers them.
func TestOutputOrderThroughUpdate(t *testing.T) {
	m := launch(t, detectModel(catAgents))
	sess := m.cur().panes[0].sess
	for i := 1; i <= 5; i++ {
		m, _ = update(t, m, outputMsg{pane: 1, sess: sess, data: []byte(string(rune('0'+i)) + "\r\n")})
	}
	body := strings.Join(sessionPaneBody(m, 30, 10), "\n")
	last := -1
	for i := 1; i <= 5; i++ {
		pos := strings.Index(body, string(rune('0'+i)))
		if pos < 0 || pos < last {
			t.Fatalf("chunk %d missing or out of order in %q", i, body)
		}
		last = pos
	}
}
