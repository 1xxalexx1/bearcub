package configwrite

import (
	"os"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// ctx7 is a server bearcub wrote in an earlier version. Its definition is the
// one the home config will hold after the first apply.
func ctx7() canon.MCPServer {
	return canon.MCPServer{Name: "ctx7", Transport: "stdio", Command: "npx",
		Args: []string{"-y", "ctx7-server"}, Scope: canon.ScopeUser}
}

// writtenBy stores ctx7 as bearcub would have (user scope), applies it for
// agent, and returns the store. The caller then changes the store to what
// an older format looks like.
func writtenBy(t *testing.T, f fixture, agent string) canon.Store {
	t.Helper()
	s := f.store()
	s.MCP = map[string]canon.MCPServer{"ctx7": ctx7()}
	s.Profiles[agent] = canon.Profile{Prompts: []string{}, Skills: []string{}, MCP: []string{"ctx7"}}
	mustApply(t, mustPlan(t, agent, s, f), f.backup)
	return s
}

// TestOwnedUnknownServerIsKeptNotRemoved is the migration repro: bearcub wrote
// ctx7, the store becomes format 1 (scope unknown), and nothing removes or
// rewrites the entry until the user trusts it.
func TestOwnedUnknownServerIsKeptNotRemoved(t *testing.T) {
	for _, agent := range []string{"codex", "vibe"} {
		t.Run(agent, func(t *testing.T) {
			f := newFixture(t)
			s := writtenBy(t, f, agent)
			cfg := f.home + "/.codex/config.toml"
			if agent == "vibe" {
				cfg = f.home + "/.vibe/config.toml"
			}
			// The user has edited bearcub's entry since, so only the scope says
			// what to do with it.
			before := f.read(cfg)
			if !strings.Contains(before, "ctx7-server") {
				t.Fatalf("setup: ctx7 not written:\n%s", before)
			}
			if err := os.WriteFile(cfg, []byte(strings.Replace(before, "ctx7-server", "ctx7-server-edited", 1)), 0o644); err != nil {
				t.Fatal(err)
			}
			before = f.read(cfg)

			old := ctx7()
			old.Scope = canon.ScopeUnknown
			s.MCP["ctx7"] = old
			cs := mustPlan(t, agent, s, f)
			for _, c := range actionable(cs) {
				if c.Kind == KindDelete {
					t.Fatalf("%s: plan deletes %s", agent, c.Path)
				}
				if c.Path == cfg && c.New != nil && !strings.Contains(string(c.New), "ctx7-server-edited") {
					t.Fatalf("%s: plan drops ctx7's entry from %s:\n%s", agent, c.Path, c.New)
				}
			}
			if !hasNote(cs, "1 server(s) kept as-is until trusted: ctx7", "") {
				t.Fatalf("%s: no keep-in-place note naming ctx7: %+v", agent, cs)
			}
			mustApply(t, cs, f.backup)
			if got := f.read(cfg); !strings.Contains(got, "ctx7-server-edited") {
				t.Fatalf("%s: apply removed ctx7:\n%s", agent, got)
			}
			drift, err := Drift(agent, s, f.home, f.project)
			if err != nil || drift {
				t.Fatalf("%s: drift = %v, %v; a kept server is not drift", agent, drift, err)
			}
		})
	}
}

// TestUnknownServerMatchingHomeConfigIsNotTrusted: an unknown server whose
// definition exactly matches an entry in the home codex config is still not
// trusted. Only `bearcub config trust` makes it user-scoped, so the plan holds it
// back, and nothing is written to the home config.
func TestUnknownServerMatchingHomeConfigIsNotTrusted(t *testing.T) {
	f := newFixture(t)
	cfg := f.put(".codex/config.toml", "model = \"x\"\n\n[mcp_servers.ctx7]\ncommand = \"npx\"\nargs = [\"-y\", \"ctx7-server\"]\n")
	before := f.read(cfg)
	s := f.store()
	s.MCP = map[string]canon.MCPServer{"ctx7": {Name: "ctx7", Transport: "stdio", Command: "npx",
		Args: []string{"-y", "ctx7-server"}, Scope: canon.ScopeUnknown}}
	s.Profiles["codex"] = canon.Profile{Prompts: []string{}, Skills: []string{}, MCP: []string{"ctx7"}}

	cs := mustPlan(t, "codex", s, f)
	if !hasNote(cs, "ctx7", "scope unknown (not trusted)") {
		t.Fatalf("a home-matching unknown server was trusted: %+v", cs)
	}
	if hasNote(cs, "ctx7", "trusted: matches") || hasNote(cs, "ctx7", "trusted by") {
		t.Fatalf("a note says the home config made ctx7 trusted: %+v", cs)
	}
	mustApply(t, cs, f.backup)
	if got := f.read(cfg); got != before {
		t.Fatalf("home config changed by a plan that held the server back:\n%s", got)
	}
}

// TestProfileWithoutMCPKeyKeepsOwnedEntries: a profile file with no mcp key
// means bearcub manages no MCP for the agent now. Its entries stay, with a note.
func TestProfileWithoutMCPKeyKeepsOwnedEntries(t *testing.T) {
	f := newFixture(t)
	s := writtenBy(t, f, "codex")
	cfg := f.home + "/.codex/config.toml"
	s.Profiles["codex"] = canon.Profile{Prompts: []string{}, Skills: []string{}, MCP: nil}

	cs := mustPlan(t, "codex", s, f)
	for _, c := range actionable(cs) {
		if c.Kind == KindDelete || c.Path == cfg && strings.Contains(string(c.Old), "ctx7") && !strings.Contains(string(c.New), "ctx7") {
			t.Fatalf("a profile without an mcp key removed ctx7: %+v", c)
		}
	}
	if !hasNote(cs, "profiles/codex.toml has no mcp key: bearcub's entries are kept; set mcp = [] to remove them", "") {
		t.Fatalf("no missing-key note: %+v", cs)
	}
	mustApply(t, cs, f.backup)
	if !strings.Contains(f.read(cfg), "ctx7-server") {
		t.Fatal("apply removed ctx7 under a profile with no mcp key")
	}
}

// TestExplicitEmptyMCPListRemovesOwnedEntries: mcp = [] is the user saying
// "nothing", so the bearcub entry goes.
func TestExplicitEmptyMCPListRemovesOwnedEntries(t *testing.T) {
	f := newFixture(t)
	s := writtenBy(t, f, "codex")
	cfg := f.home + "/.codex/config.toml"
	s.Profiles["codex"] = canon.Profile{Prompts: []string{}, Skills: []string{}, MCP: []string{}}

	cs := mustPlan(t, "codex", s, f)
	mustApply(t, cs, f.backup)
	if strings.Contains(f.read(cfg), "ctx7") {
		t.Fatalf("mcp = [] did not remove ctx7:\n%s", f.read(cfg))
	}
}
