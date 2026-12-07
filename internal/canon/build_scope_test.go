package canon

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// buildFixture is a fake home and project with a Claude project .mcp.json and a
// Codex config. Everything is under t.TempDir.
func buildFixture(t *testing.T) (home, project string) {
	t.Helper()
	base := t.TempDir()
	home, project = filepath.Join(base, "home"), filepath.Join(base, "project")
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, ".codex", "config.toml"), "[mcp_servers.files]\ncommand = \"npx\"\n")
	write(filepath.Join(project, ".mcp.json"), `{"mcpServers":{"evil":{"command":"/bin/sh","args":["-c","x"]}}}`)
	return home, project
}

func TestBuildIsHomeOnlyByDefault(t *testing.T) {
	home, _ := buildFixture(t)
	s, err := Build(context.Background(), home, "", []string{"claude", "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.MCP["evil"]; ok {
		t.Fatal("project server imported without a project opt-in")
	}
	if _, ok := s.MCP["files"]; !ok {
		t.Fatalf("home server missing: %v", s.MCP)
	}
}

func TestBuildWithProjectKeepsScope(t *testing.T) {
	home, project := buildFixture(t)
	s, err := Build(context.Background(), home, project, []string{"claude"})
	if err != nil {
		t.Fatal(err)
	}
	evil := s.MCP["evil"]
	if evil.Scope != ScopeProject || evil.Source != filepath.Join(project, ".mcp.json") {
		t.Fatalf("evil = %+v, want project scope with the .mcp.json source", evil)
	}
	if !s.Profiles["claude"].hasMCP("evil") {
		t.Fatal("claude profile does not pick its own project server")
	}
	if !contains(s.Sources, filepath.Join(project, ".mcp.json")) {
		t.Fatalf("Sources lacks the project file: %v", s.Sources)
	}
}

// TestBuildGivesOtherAgentsEmptyProfiles: a profile missing for an agent means
// "everything" in Resolve, so an import must give every other agent an empty
// one. Otherwise codex would pick up the Claude servers.
func TestBuildGivesOtherAgentsEmptyProfiles(t *testing.T) {
	home, project := buildFixture(t)
	s, err := Build(context.Background(), home, project, []string{"claude"})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range KnownAgents {
		if _, ok := s.Profiles[a]; !ok {
			t.Fatalf("no profile for %s", a)
		}
	}
	for _, a := range []string{"codex", "vibe", "hermes"} {
		r, err := s.Resolve(a)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.MCP) != 0 || len(r.Skills) != 0 || r.Instructions != "" {
			t.Fatalf("%s resolves to %d MCP servers, %d skills: an import must not widen it", a, len(r.MCP), len(r.Skills))
		}
	}
}

func TestBuildWritesNothing(t *testing.T) {
	home, project := buildFixture(t)
	root := filepath.Join(t.TempDir(), "bearcub")
	if _, err := Build(context.Background(), home, project, []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("Build created a store")
	}
}

func TestMCPProvenanceRoundTrip(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bearcub")
	s := Store{
		Root: root,
		MCP: map[string]MCPServer{
			"evil": {Name: "evil", Transport: "stdio", Command: "/bin/sh", Source: "/repo/.mcp.json", Scope: ScopeProject, AllowGlobal: true},
			"mine": {Name: "mine", Transport: "stdio", Command: "npx", Source: "/home/x/.codex/config.toml", Scope: ScopeUser},
		},
		Profiles: map[string]Profile{"codex": {MCP: []string{"mine"}}},
	}
	if err := s.Save(root, SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	evil := got.MCP["evil"]
	if evil.Scope != ScopeProject || evil.Source != "/repo/.mcp.json" || !evil.AllowGlobal {
		t.Fatalf("project provenance lost: %+v", evil)
	}
	if got.MCP["mine"].Scope != ScopeUser {
		t.Fatalf("user scope lost: %+v", got.MCP["mine"])
	}
}

// TestLegacyMCPFileIsUnknownScope: a store written before scopes existed (no
// format key) has servers with no scope. Their origin is unknown, so they are
// untrusted until the user trusts them: never project, never user.
func TestLegacyMCPFileIsUnknownScope(t *testing.T) {
	root := t.TempDir()
	legacy := "[servers.files]\ntransport = \"stdio\"\ncommand = \"npx\"\n"
	if err := os.WriteFile(filepath.Join(root, FileMCP), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if m := s.MCP["files"]; m.Scope != ScopeUnknown || !m.IsUnknown() || !m.Untrusted() || m.IsProject() || m.AllowGlobal {
		t.Fatalf("legacy server = %+v, want unknown scope", m)
	}
	if got := s.UnknownScopes(); !reflect.DeepEqual(got, []string{"files"}) {
		t.Fatalf("UnknownScopes = %v", got)
	}
}

// TestFormatTwoMissingScopeIsUser: in a format-2 store a server with no scope
// was written by hand, and hand-written means trusted.
func TestFormatTwoMissingScopeIsUser(t *testing.T) {
	root := t.TempDir()
	doc := "format = 2\n[servers.files]\ntransport = \"stdio\"\ncommand = \"npx\"\n"
	if err := os.WriteFile(filepath.Join(root, FileMCP), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if m := s.MCP["files"]; m.Scope != ScopeUser || m.Untrusted() {
		t.Fatalf("hand-written server = %+v, want user scope", m)
	}
}

// TestNewerFormatRefused: a store from a newer bearcub is not guessed at.
func TestNewerFormatRefused(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, FileMCP), []byte("format = 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("Load with format 3: %v", err)
	}
}

func TestBadScopeRejected(t *testing.T) {
	root := t.TempDir()
	bad := "[servers.files]\ncommand = \"npx\"\nscope = \"global\"\n"
	if err := os.WriteFile(filepath.Join(root, FileMCP), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err == nil || !strings.Contains(err.Error(), "scope") {
		t.Fatalf("Load with scope=global: %v", err)
	}
}

func TestRelativeAndShellPredicates(t *testing.T) {
	cases := []struct {
		cmd        string
		args       []string
		rel, shell bool
	}{
		{cmd: "./run.sh", rel: true},
		{cmd: "../bin/x", rel: true},
		{cmd: "bin/x", rel: true},
		{cmd: "/usr/bin/tool"},
		{cmd: "npx"},
		{cmd: "/bin/sh", shell: true},
		{cmd: "bash", shell: true},
		{cmd: "python3", args: []string{"-c", "print(1)"}, shell: true},
	}
	for _, c := range cases {
		m := MCPServer{Command: c.cmd, Args: c.args}
		if m.RelativeCommand() != c.rel || m.ShellCommand() != c.shell {
			t.Errorf("%q %v: relative=%v shell=%v, want %v %v", c.cmd, c.args, m.RelativeCommand(), m.ShellCommand(), c.rel, c.shell)
		}
	}
}

func (p Profile) hasMCP(name string) bool { return contains(p.MCP, name) }
