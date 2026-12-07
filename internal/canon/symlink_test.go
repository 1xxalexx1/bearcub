package canon

import (
	"os"
	"path/filepath"
	"testing"
)

// Save must not write through a symlinked directory below its root. The root
// itself may be a symlink.
func TestSaveRefusesSymlinkedParentBelowRoot(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	root := filepath.Join(base, "bearcub")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, DirPrompts)); err != nil {
		t.Fatal(err)
	}
	s := Store{Prompts: map[string]string{"base": "Be terse.\n"}}
	if err := s.Save(root, SaveOptions{}); err == nil {
		t.Fatal("Save must refuse a prompts dir that is a symlink")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("Save wrote through the symlink: %d entries", len(entries))
	}
}

func TestSymlinkedRootIsAllowed(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "dotfiles-bearcub")
	link := filepath.Join(base, "bearcub")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	s := Store{Prompts: map[string]string{"base": "Be terse.\n"}}
	if err := s.Save(link, SaveOptions{}); err != nil {
		t.Fatalf("a symlinked root must be allowed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(real, DirPrompts, "base.md")); err != nil {
		t.Fatalf("prompt not written under the resolved root: %v", err)
	}
}

// A redacted server survives a save and load round trip, so configwrite keeps
// skipping it after the store is reloaded.
func TestRedactedFlagRoundTrip(t *testing.T) {
	root := t.TempDir()
	s := Store{MCP: map[string]MCPServer{
		"gateway": {Name: "gateway", Transport: "stdio", Command: "gw", Args: []string{"--header", "Authorization: <redacted>"}, Redacted: true},
		"plain":   {Name: "plain", Transport: "stdio", Command: "p"},
	}}
	if err := s.Save(root, SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if !got.MCP["gateway"].Redacted || got.MCP["plain"].Redacted {
		t.Fatalf("Redacted did not round trip: %+v", got.MCP)
	}
}
