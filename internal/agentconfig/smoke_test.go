package agentconfig

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestSmokeRealHome runs the importer against the real home directory. It is
// skipped unless BEARCUB_IMPORT_SMOKE=1. It logs counts only, never contents.
func TestSmokeRealHome(t *testing.T) {
	if os.Getenv("BEARCUB_IMPORT_SMOKE") != "1" {
		t.Skip("set BEARCUB_IMPORT_SMOKE=1 to import from the real home directory")
	}
	imp, err := New()
	if err != nil {
		t.Fatal(err)
	}
	// The package directory is two levels below the repo root.
	imp.ProjectDir = filepath.Join(imp.ProjectDir, "..", "..")

	snaps := imp.ImportAll(context.Background(), []string{"claude", "vibe", "hermes"})
	if len(snaps) != 3 {
		t.Fatalf("got %d snapshots, want 3", len(snaps))
	}
	for _, s := range snaps {
		t.Logf("%s: instructions=%d skills=%d mcp=%d warnings=%d",
			s.Agent, len(s.Instructions), len(s.Skills), len(s.MCP), len(s.Warnings))
	}
}
