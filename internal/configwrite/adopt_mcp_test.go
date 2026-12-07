package configwrite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

const codexIdenticalFiles = "[mcp_servers.files]\ncommand = \"npx\"\nargs = [\"-y\", \"fs-server\"]\nenv_vars = [\"FS_ROOT\"]\n"

const claudeIdenticalFiles = `{
  "mcpServers": {
    "files": {
      "type": "stdio",
      "command": "npx",
      "args": ["-y", "fs-server"],
      "env": {"FS_ROOT": "${FS_ROOT}"}
    }
  }
}
`

// onlyMCP is the fixture store with the prompt and skill removed, so a plan
// holds only MCP changes.
func onlyMCP(f fixture) canon.Store {
	s := f.store()
	s.Prompts = map[string]string{}
	s.Skills = map[string]canon.Skill{}
	s.Profiles = allProfiles(s)
	return s
}

// adoptChange returns the ownership-record change that adopts an entry.
func adoptChange(t *testing.T, cs []Change, ownedPath string) Change {
	t.Helper()
	var found []Change
	for _, c := range cs {
		if c.Path == ownedPath {
			found = append(found, c)
		}
	}
	if len(found) != 1 || found[0].Owned != adoptOwned {
		t.Fatalf("want one adopt change on %s, got %+v", ownedPath, cs)
	}
	return found[0]
}

func TestCodexIdenticalMCPAdopted(t *testing.T) {
	f := newFixture(t)
	p := f.put(".codex/config.toml", codexIdenticalFiles)
	before := f.read(p)
	s := onlyMCP(f)

	cs := mustPlan(t, "codex", s, f)
	if len(actionable(cs)) != 1 {
		t.Fatalf("want only the ownership record to change, got %+v", actionable(cs))
	}
	adoptChange(t, cs, ownedFile(f.root, "codex"))

	mustApply(t, cs, f.backup)
	if got := f.read(p); got != before {
		t.Fatalf("agent file changed on adoption:\n%s", got)
	}
	if !f.exists(ownedFile(f.root, "codex")) {
		t.Fatal("ownership record not written")
	}
	if left := actionable(mustPlan(t, "codex", s, f)); len(left) != 0 {
		t.Fatalf("second plan not empty: %+v", left)
	}

	// Ownership is real: dropping the server from the profile removes it.
	s.MCP = map[string]canon.MCPServer{}
	s.Profiles = allProfiles(s)
	mustApply(t, mustPlan(t, "codex", s, f), f.backup)
	if strings.Contains(f.read(p), "mcp_servers") {
		t.Fatalf("adopted server not removed after it left the profile:\n%s", f.read(p))
	}
}

func TestClaudeIdenticalMCPAdopted(t *testing.T) {
	f := newFixture(t)
	mcp := filepath.Join(f.project, ".mcp.json")
	if err := os.WriteFile(mcp, []byte(claudeIdenticalFiles), 0o644); err != nil {
		t.Fatal(err)
	}
	s := onlyMCP(f)

	cs := mustPlan(t, "claude", s, f)
	if len(actionable(cs)) != 1 {
		t.Fatalf("want only the ownership record to change, got %+v", actionable(cs))
	}
	adoptChange(t, cs, ownedFile(f.root, "claude"))

	mustApply(t, cs, f.backup)
	if got := f.read(mcp); got != claudeIdenticalFiles {
		t.Fatalf(".mcp.json changed on adoption:\n%s", got)
	}
	if left := actionable(mustPlan(t, "claude", s, f)); len(left) != 0 {
		t.Fatalf("second plan not empty: %+v", left)
	}
}

func TestMCPDifferentArgsStillConflicts(t *testing.T) {
	cases := []struct {
		agent, rel, content string
	}{
		{"codex", ".codex/config.toml", strings.Replace(codexIdenticalFiles, "fs-server", "other-server", 1)},
		{"claude", "", strings.Replace(claudeIdenticalFiles, "fs-server", "other-server", 1)},
	}
	for _, tc := range cases {
		t.Run(tc.agent, func(t *testing.T) {
			f := newFixture(t)
			var p string
			if tc.agent == "codex" {
				p = f.put(tc.rel, tc.content)
			} else {
				p = filepath.Join(f.project, ".mcp.json")
				if err := os.WriteFile(p, []byte(tc.content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			before := f.read(p)
			cs := mustPlan(t, tc.agent, f.store(), f)
			_, conflicts, _ := SplitChanges(cs)
			if len(conflicts) != 1 {
				t.Fatalf("want 1 conflict, got %+v", cs)
			}
			if _, err := Apply(cs, f.backup); err == nil {
				t.Fatal("Apply must refuse a conflicting batch")
			}
			if f.read(p) != before || f.exists(ownedFile(f.root, tc.agent)) {
				t.Fatal("conflicting server was adopted or the file changed")
			}
		})
	}
}

func TestMCPAdoptionRestoreRevertsOwnership(t *testing.T) {
	f := newFixture(t)
	p := f.put(".codex/config.toml", codexIdenticalFiles)
	before := f.read(p)
	// A record from an earlier apply exists and must come back on restore.
	seedOwned(t, f, "codex", p, []string{"earlier"})
	sidecar := ownedFile(f.root, "codex")
	seeded := f.read(sidecar)

	ts, err := Apply(mustPlan(t, "codex", onlyMCP(f), f), f.backup)
	if err != nil || ts == "" {
		t.Fatalf("Apply: ts=%q err=%v", ts, err)
	}
	if f.read(sidecar) == seeded {
		t.Fatal("adoption did not update the ownership record")
	}
	if _, err := os.Stat(filepath.Join(f.backup, ts, "codex", "_canon", "state", "codex.owned.toml"+patchSuffix)); err != nil {
		t.Fatalf("ownership record change not backed up: %v", err)
	}

	if err := Restore(f.backup, ts); err != nil {
		t.Fatal(err)
	}
	if f.read(sidecar) != seeded {
		t.Fatalf("restore did not revert ownership:\n%s", f.read(sidecar))
	}
	if f.read(p) != before {
		t.Fatal("restore changed the agent file")
	}
	adoptChange(t, mustPlan(t, "codex", onlyMCP(f), f), sidecar)
}

func TestMCPAdoptionRestoreRemovesNewRecord(t *testing.T) {
	f := newFixture(t)
	f.put(".codex/config.toml", codexIdenticalFiles)
	ts, err := Apply(mustPlan(t, "codex", onlyMCP(f), f), f.backup)
	if err != nil || ts == "" {
		t.Fatalf("Apply: ts=%q err=%v", ts, err)
	}
	if err := Restore(f.backup, ts); err != nil {
		t.Fatal(err)
	}
	if f.exists(ownedFile(f.root, "codex")) {
		t.Fatal("restore left the ownership record behind")
	}
}

// Identity compares env by variable name, so an env table with the same name
// is adopted; an extra setting such as enabled = false is a conflict.
func TestCodexIdentityRules(t *testing.T) {
	envTable := "[mcp_servers.files]\ncommand = \"npx\"\nargs = [\"-y\", \"fs-server\"]\n\n[mcp_servers.files.env]\nFS_ROOT = \"/some/path\"\n"
	extra := codexIdenticalFiles + "enabled = false\n"
	for _, tc := range []struct {
		name, content string
		adopt         bool
	}{
		{"env table by name", envTable, true},
		{"extra key", extra, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.put(".codex/config.toml", tc.content)
			cs := mustPlan(t, "codex", onlyMCP(f), f)
			_, conflicts, _ := SplitChanges(cs)
			if tc.adopt != (len(conflicts) == 0) {
				t.Fatalf("adopt=%v, conflicts=%+v", tc.adopt, conflicts)
			}
		})
	}
}
