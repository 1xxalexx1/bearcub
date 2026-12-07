//go:build unix

package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

func TestRedactPatterns(t *testing.T) {
	cases := map[string]string{
		"key sk-proj-AbCdEf0123456789xyz here": "key •••• here",
		"token ghp_0123456789abcdefghijKL":     "token ••••",
		"Authorization: Bearer abc.def-123":    "Authorization: ••••",
		"plain text, no secrets":               "plain text, no secrets",
		"sk-short":                             "sk-short",
	}
	for in, want := range cases {
		if got := redactPatterns(in); got != want {
			t.Errorf("redactPatterns(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestChatStderrTokenIsNotShown is the regression test for a child that prints
// an API key to stderr and exits 1. Before the fix the stderr tail showed the
// key in the transcript. The child is a real process, with no bearcub-injected
// env, so the key is only what the child itself prints.
func TestChatStderrTokenIsNotShown(t *testing.T) {
	const key = "sk-test-AbCdEf0123456789XyZ"
	const marker = "agent-failed"
	script := "echo " + marker + " Bearer s3cr3t-token-value " + key + " >&2; exit 1"
	m := detectModel([]agents.Agent{{Name: "vibe", Binary: "vibe", Path: "/bin/vibe", Found: true, ACPPath: "/bin/vibe-acp"}})
	m.startACP = func(path, cwd string) (chatClient, error) {
		c, err := acp.Start(context.Background(), "/bin/sh", []string{"-c", script}, cwd, nil)
		if err != nil {
			return nil, err
		}
		// Wait until the stderr copy has the text, so the failure path reads it.
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(c.Stderr(), marker) && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		return c, nil
	}
	d := newDriver(t, m)
	d.press(keyRune('j'))
	d.press(tea.KeyMsg{Type: tea.KeyEnter})
	d.until("stderr shown", func(m Model) bool { return strings.Contains(m.View(), marker) })
	v := d.m.View()
	for _, secret := range []string{key, "s3cr3t-token-value"} {
		if strings.Contains(v, secret) {
			t.Fatalf("view shows child token %q:\n%s", secret, v)
		}
	}
	if !strings.Contains(v, sanitize.Redacted) {
		t.Fatalf("expected the redaction mark in the stderr tail:\n%s", v)
	}
}
