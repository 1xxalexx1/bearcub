//go:build unix

package doctor

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/agents"
)

// withVersions makes each binary (by base name) print the given version line.
// A binary missing from the map fails its version call.
func withVersions(h *fakeHost, versions map[string]string) {
	h.env.Detector.Run = func(_ context.Context, path string, _ ...string) ([]byte, error) {
		v, ok := versions[filepath.Base(path)]
		if !ok {
			return nil, errors.New("exit status 1")
		}
		return []byte(v + "\n"), nil
	}
}

// addHermes adds a built-in hermes spec, found on PATH.
func addHermes(h *fakeHost) {
	h.env.Detector.Specs = append(h.env.Detector.Specs,
		agents.Spec{Name: "hermes", Binary: "hermes", VersionArgs: []string{"--version"}})
	h.pathsOK["hermes"] = true
}

// wordingChecks returns the auto-resume wording lines, keyed by check name.
func wordingChecks(r Report) map[string]Check {
	out := map[string]Check{}
	for _, c := range r.Checks {
		if strings.HasSuffix(c.Name, " auto-resume") {
			out[c.Name] = c
		}
	}
	return out
}

func TestWordingCheckEqualNewerOlder(t *testing.T) {
	h := healthy(t)
	addHermes(h)
	withVersions(h, map[string]string{
		"claude": "2.1.332 (Claude Code)",
		"vibe":   "vibe 3.2.0",
		"codex":  "codex-cli 0.171.0",
		"hermes": "Hermes Agent v0.23.3",
	})
	h.pathsOK["codex"] = true
	r := h.run(t)

	c := wantStatus(t, r, "claude auto-resume", OK)
	if c.Detail != "wording checked against 2.1.332" {
		t.Errorf("equal detail %q", c.Detail)
	}

	c = wantStatus(t, r, "vibe auto-resume", Warn)
	want := "vibe 3.2.0 is newer than the version bearcub's limit wording was checked against (3.1.3); auto-resume may miss a limit"
	if c.Detail != want {
		t.Errorf("newer detail %q, want %q", c.Detail, want)
	}
	if c.Hint != "check a real limit screen with `bearcub limit-check --agent vibe`" {
		t.Errorf("newer hint %q does not point at the agent doc", c.Hint)
	}

	c = wantStatus(t, r, "codex auto-resume", Info)
	if !strings.Contains(c.Detail, "0.172.0") || !strings.Contains(c.Detail, "0.171.0") {
		t.Errorf("older detail %q lacks both versions", c.Detail)
	}
	wantStatus(t, r, "hermes auto-resume", Info)
}

func TestWordingCheckNewerDoesNotChangeExitCode(t *testing.T) {
	h := healthy(t)
	withVersions(h, map[string]string{"claude": "2.9.0 (Claude Code)", "vibe": "vibe 3.1.3"})
	r := h.run(t)
	wantStatus(t, r, "claude auto-resume", Warn)
	if r.Failed() || r.ExitCode() != 0 {
		t.Fatalf("a newer agent gave exit %d, want 0", r.ExitCode())
	}
}

func TestWordingCheckUnknownAndMissingGiveNoLine(t *testing.T) {
	h := healthy(t)
	// claude: version text with no x.y.z; vibe: no version call (VersionArgs nil);
	// codex: not on PATH; bare: no table entry at all.
	withVersions(h, map[string]string{"claude": "Claude Code (build unknown)", "vibe": "vibe 3.1.3"})
	h.env.Detector.Specs[1].VersionArgs = nil
	h.pathsOK["codex"] = false
	r := h.run(t)
	for _, name := range []string{"claude auto-resume", "vibe auto-resume", "codex auto-resume", "bare auto-resume"} {
		if _, ok := wordingChecks(r)[name]; ok {
			t.Errorf("unexpected wording line %q", name)
		}
	}
	wantStatus(t, r, "codex", Warn)
}

func TestWordingCheckVersionCallFailsGivesNoLine(t *testing.T) {
	h := healthy(t)
	withVersions(h, map[string]string{"vibe": "vibe 3.1.3"}) // claude's call fails
	r := h.run(t)
	wantStatus(t, r, "claude", Warn)
	if _, ok := wordingChecks(r)["claude auto-resume"]; ok {
		t.Fatal("a failed version call still produced a wording line")
	}
}

func TestWordingCheckSkipsCustomAgents(t *testing.T) {
	h := healthy(t)
	h.pathsOK["claude-x"] = true
	h.env.Detector.Specs = append(h.env.Detector.Specs,
		agents.Spec{Name: "claude", Binary: "claude-x", VersionArgs: []string{"--version"}, Custom: true})
	withVersions(h, map[string]string{"claude": "2.1.332 (Claude Code)", "claude-x": "claude 9.9.9"})
	r := h.run(t)
	wording := wordingChecks(r)
	if len(wording) != 1 {
		t.Fatalf("want one wording line (built-in claude only), got %d: %v", len(wording), wording)
	}
	wantStatus(t, r, "claude auto-resume", OK)
}

func TestWordingLineRendersWithoutFailing(t *testing.T) {
	h := healthy(t)
	withVersions(h, map[string]string{"vibe": "vibe 3.2.0"})
	r := h.run(t)
	var b strings.Builder
	if err := r.Render(&b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "auto-resume may miss a limit") {
		t.Fatalf("rendered output lacks the newer warning:\n%s", b.String())
	}
}
