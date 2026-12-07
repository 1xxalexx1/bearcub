package configwrite

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// Item 4: a user's literal env value under the name of a bearcub "${NAME}"
// reference survives a rewrite of the server entry.
func TestClaudeEnvLiteralSurvivesArgsChange(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)
	mcp := filepath.Join(f.project, ".mcp.json")

	// The user replaces bearcub's reference with a literal of their own.
	var root map[string]any
	if err := json.Unmarshal([]byte(f.read(mcp)), &root); err != nil {
		t.Fatal(err)
	}
	servers := root["mcpServers"].(map[string]any)
	entry := servers["files"].(map[string]any)
	entry["env"] = map[string]any{"FS_ROOT": "/home/me/notes"}
	b, _ := json.MarshalIndent(root, "", "  ")
	if err := os.WriteFile(mcp, b, 0o644); err != nil {
		t.Fatal(err)
	}

	// The canonical args change; the env name stays wanted.
	s.MCP["files"] = canon.MCPServer{Name: "files", Transport: "stdio", Command: "npx",
		Args: []string{"-y", "fs-server", "--readonly"}, EnvKeys: []string{"FS_ROOT"}}
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)

	e := claudeEntry(t, f, "files")
	env, _ := e["env"].(map[string]any)
	if env["FS_ROOT"] != "/home/me/notes" {
		t.Fatalf("user literal env overwritten: %+v", e["env"])
	}
	if args, _ := e["args"].([]any); len(args) != 3 {
		t.Fatalf("args change not written: %+v", e["args"])
	}
	if got := actionable(mustPlan(t, "claude", s, f)); len(got) != 0 {
		t.Fatalf("second plan not empty: %+v", got)
	}
}

// A bearcub reference is still written and still removed when the server stops
// asking for it.
func TestClaudeEnvBearReferenceStillManaged(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)
	if env, _ := claudeEntry(t, f, "files")["env"].(map[string]any); env["FS_ROOT"] != "${FS_ROOT}" {
		t.Fatalf("bearcub reference not written: %+v", env)
	}
	s.MCP["files"] = canon.MCPServer{Name: "files", Transport: "stdio", Command: "npx",
		Args: []string{"-y", "fs-server"}}
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)
	if env, ok := claudeEntry(t, f, "files")["env"]; ok {
		t.Fatalf("bearcub reference not removed: %+v", env)
	}
}
