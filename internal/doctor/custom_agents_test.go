//go:build unix

package doctor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/agents"
)

func TestCustomAgentsListedWithFoundAndNotFound(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "bearcub"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := `
[[agent]]
name = "aider"
binary = "/opt/tools/aider"

[[agent]]
name = "ghost"
binary = "ghost"

[[agent]]
name = "Bad Name"
binary = "x"
`
	if err := os.WriteFile(filepath.Join(dir, "bearcub", "config.toml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	h := healthy(t)
	d := agents.NewDetector()
	d.Timeout = h.env.Detector.Timeout
	d.LookPath = h.env.Detector.LookPath
	d.Run = h.env.Detector.Run
	h.pathsOK["/opt/tools/aider"] = true
	h.env.Detector = d
	r := h.run(t)

	c := wantStatus(t, r, "aider (custom)", OK)
	if c.Detail != "found at /opt/tools/aider" {
		t.Fatalf("aider detail %q", c.Detail)
	}
	wantStatus(t, r, "ghost (custom)", Warn)
	bad := wantStatus(t, r, "[[agent]] entries", Warn)
	if bad.Hint == "" {
		t.Fatal("config problem has no hint")
	}
}
