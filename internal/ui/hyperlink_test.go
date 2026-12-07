//go:build unix

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
)

// hyperlinkAgents is a fake agent that prints body (a printf format) and then
// stays alive, so its pane shows the output and keeps running.
func hyperlinkAgents(t *testing.T, body string) []agents.Agent {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	path := filepath.Join(t.TempDir(), "linky")
	script := "#!/bin/sh\nprintf '" + body + "'\nsleep 30\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return []agents.Agent{{Name: "linky", Binary: "linky", Path: path, Found: true}}
}

// pumpChildOutput applies the child's events to m, as the program does, until
// the frame shows want or the time is up.
func pumpChildOutput(t *testing.T, m Model, want string) Model {
	t.Helper()
	p := m.cur().panes[0]
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(ansi.Strip(m.View()), want) {
			return m
		}
		msg := nextEventCmd(p.id, p.sess, p.session)()
		m, _ = update(t, m, msg)
	}
	t.Fatalf("frame never showed %q:\n%s", want, ansi.Strip(m.View()))
	return m
}

// TestHyperlinkFromChildDoesNotReachFrame: a hostile child can point visible
// text at any URL with OSC 8. The frame keeps the text and none of the
// sequence, closed or unclosed, and no other string sequence.
func TestHyperlinkFromChildDoesNotReachFrame(t *testing.T) {
	cases := map[string]string{
		"BEL closed":  `\033]8;;https://evil.example/\007click me\033]8;;\007\n`,
		"ST closed":   `\033]8;;javascript:alert(1)\033\\click me\033]8;;\033\\\n`,
		"unclosed":    `\033]8;;https://evil.example/\007click me\n`,
		"other OSC":   `\033]0;title\007\033]52;c;ZXZpbA==\007click me\n`,
		"dcs and apc": `\033Pq#0\033\\\033_x\033\\click me\n`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			m := detectModel(hyperlinkAgents(t, body))
			m = launch(t, m)
			m = pumpChildOutput(t, m, "click me")
			raw := m.View()
			for _, bad := range []string{"]8;", "evil.example", "javascript:", "\x1b]", "\x1bP", "\x1b_", "\x1b^", "\x1bX", "]52;", "\x9d"} {
				if strings.Contains(raw, bad) {
					t.Fatalf("frame contains %q", bad)
				}
			}
		})
	}
}
