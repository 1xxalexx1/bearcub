//go:build unix

package ui

import (
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/agents"
)

// probe is an agent-supplied label with an OSC 52 clipboard write, a bell and a line break.
const probe = "evil\x1b]52;c;ZXZpbA==\x07\nrow"

func noControls(t *testing.T, where, s string) {
	t.Helper()
	if strings.ContainsAny(s, "\x1b\x07\n\r") {
		t.Fatalf("%s: control characters reached the screen: %q", where, s)
	}
}

func TestChatTitleFromAgentInfoIsSafe(t *testing.T) {
	noControls(t, "chat title", chatDisplayName("vibe", acp.AgentInfo{Title: probe}))
	noControls(t, "chat title from name", chatDisplayName("vibe", acp.AgentInfo{Name: probe}))
}

func TestSessionPaletteRowsAreSafe(t *testing.T) {
	m := Model{pal: palette{listing: true, agent: agents.Agent{Name: "vibe"}, sessions: []acp.SessionInfo{
		{SessionID: "s-1", Title: probe},
		{SessionID: probe},
	}}}
	for _, c := range m.sessionCommands() {
		noControls(t, "palette row", c.name)
	}
}
