package canon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTrustMCPKeepsSourceAndNamesEveryMissingServer: the source is kept with the
// note after it, and a call with unknown names lists all of them, changing
// nothing.
func TestTrustMCPKeepsSourceAndNamesEveryMissingServer(t *testing.T) {
	root := t.TempDir()
	doc := "[servers.evil]\ncommand = \"sh\"\nsource = \"/old/config.toml\"\n"
	if err := os.WriteFile(filepath.Join(root, FileMCP), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := TrustMCP(root, []string{"evil", "nope", "gone"}, trustDay); err == nil ||
		!strings.Contains(err.Error(), `"nope", "gone"`) {
		t.Fatalf("missing names not listed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, FileMCP))
	if err != nil || string(got) != doc {
		t.Fatalf("a refused trust changed mcp.toml: %v\n%s", err, got)
	}
	out, err := TrustMCP(root, []string{"evil"}, trustDay)
	if err != nil {
		t.Fatal(err)
	}
	if want := "/old/config.toml; trusted by user 2026-11-30"; out[0].Source != want {
		t.Fatalf("source = %q, want %q", out[0].Source, want)
	}
}

// TestMergeForcedSubsetKeepsEverythingElse: a forced import for codex keeps the
// hand-written server, vibe's profile, and renames a codex server whose name
// is taken by a different definition.
func TestMergeForcedSubsetKeepsEverythingElse(t *testing.T) {
	existing := newStore("/root")
	existing.MCP["mine"] = MCPServer{Name: "mine", Transport: "stdio", Command: "tool", Scope: ScopeUser}
	existing.MCP["files"] = MCPServer{Name: "files", Transport: "stdio", Command: "old", Scope: ScopeUser}
	existing.Profiles["vibe"] = Profile{Prompts: []string{}, Skills: []string{}, MCP: []string{"mine"}}

	fresh := newStore("")
	fresh.MCP["files"] = MCPServer{Name: "files", Transport: "stdio", Command: "new", Scope: ScopeUser}
	fresh.Profiles["codex"] = Profile{Prompts: []string{}, Skills: []string{}, MCP: []string{"files"}}

	merged, removed := MergeForced(existing, fresh, []string{"codex"})
	if len(removed) != 0 {
		t.Fatalf("subset merge removed %v", removed)
	}
	if _, ok := merged.MCP["mine"]; !ok {
		t.Fatal("hand-written server dropped")
	}
	if merged.MCP["files"].Command != "old" {
		t.Fatal("existing server overwritten by a different definition")
	}
	if merged.MCP["codex-files"].Command != "new" || merged.Profiles["codex"].MCP[0] != "codex-files" {
		t.Fatalf("renamed server or codex profile wrong: %+v", merged.Profiles["codex"])
	}
	if got := merged.Profiles["vibe"].MCP; len(got) != 1 || got[0] != "mine" {
		t.Fatalf("vibe profile changed: %v", got)
	}
	if len(merged.Warnings) == 0 {
		t.Fatal("the rename gave no warning")
	}
}

// TestMergeForcedFullReportsRemovals: a full forced import is the fresh store,
// and lists the servers it drops.
func TestMergeForcedFullReportsRemovals(t *testing.T) {
	existing := newStore("/root")
	existing.MCP["mine"] = MCPServer{Name: "mine", Transport: "stdio", Command: "tool", Scope: ScopeUser}
	fresh := newStore("")
	merged, removed := MergeForced(existing, fresh, KnownAgents)
	if len(merged.MCP) != 0 || len(removed) != 1 || removed[0] != "mine" {
		t.Fatalf("merged = %v, removed = %v", merged.MCP, removed)
	}
}
