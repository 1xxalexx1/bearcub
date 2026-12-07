//go:build unix

package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// isolateLimitConfig points XDG_CONFIG_HOME at a path with no config.toml, so the
// developer's own [resume] and [[agent]] entries never apply. The path stays in the repo.
func isolateLimitConfig(t *testing.T) {
	t.Helper()
	abs, err := filepath.Abs("limitcheck-no-config")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", abs)
}

func TestDispatchLimitCheck(t *testing.T) {
	isolateLimitConfig(t)
	var out, errw bytes.Buffer
	in := strings.NewReader("  ⎿  You've hit your limit · resets 3pm\n")
	code, handled := dispatch([]string{"limit-check", "--agent", "claude", "--now", "2026-11-30T14:00:00Z", "--tz", "UTC", "--exit-code"}, in, &out, &errw)
	if !handled {
		t.Fatal("limit-check was not handled by dispatch")
	}
	if code != 3 {
		t.Fatalf("exit %d, want 3 (stdout %q, stderr %q)", code, out.String(), errw.String())
	}
	if !strings.HasPrefix(out.String(), "limit: would resume at 2026-11-30T15:01:00Z") {
		t.Fatalf("verdict: %q", out.String())
	}
}

func TestDispatchLimitCheckUsage(t *testing.T) {
	isolateLimitConfig(t)
	var out, errw bytes.Buffer
	code, handled := dispatch([]string{"limit-check"}, strings.NewReader(""), &out, &errw)
	if !handled || code != 2 {
		t.Fatalf("missing --agent: handled %v, exit %d", handled, code)
	}
}

func TestUsageMentionsLimitCheck(t *testing.T) {
	if !strings.Contains(usageText, "bearcub limit-check --agent NAME") {
		t.Fatalf("help text does not list limit-check:\n%s", usageText)
	}
}
