package configwrite

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// fakeSecret is a secret-shaped token that is not a real key.
const fakeSecret = "sk-ant-api03-FAKEFAKEFAKEFAKEFAKE1234"

// claudeEntry decodes one server from .mcp.json as a generic map.
func claudeEntry(t *testing.T, f fixture, name string) map[string]any {
	t.Helper()
	var root struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(f.read(filepath.Join(f.project, ".mcp.json"))), &root); err != nil {
		t.Fatalf("decode .mcp.json: %v", err)
	}
	e, ok := root.MCPServers[name]
	if !ok {
		t.Fatalf("server %q missing from .mcp.json", name)
	}
	return e
}

// Item 1: "mcpServers": null used to leave a nil map, and the first write panicked.
func TestClaudeMCPNullServersIsEmpty(t *testing.T) {
	f := newFixture(t)
	mcp := filepath.Join(f.project, ".mcp.json")
	if err := os.MkdirAll(f.project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mcp, []byte(`{"mcpServers": null}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s := f.store()

	cs := mustPlan(t, "claude", s, f)
	if got := actionable(cs); len(got) == 0 {
		t.Fatal("null mcpServers: want the server written")
	}
	mustApply(t, cs, f.backup)
	if e := claudeEntry(t, f, "files"); e["command"] != "npx" {
		t.Fatalf("server not written as an object: %+v", e)
	}
	if _, err := Drift("claude", s, f.home, f.project); err != nil {
		t.Fatalf("Drift: %v", err)
	}
	if got := actionable(mustPlan(t, "claude", s, f)); len(got) != 0 {
		t.Fatalf("second plan not empty: %+v", got)
	}
}

func TestClaudeMCPNullEntryIsConflictNotPanic(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.project, ".mcp.json"), []byte(`{"mcpServers": {"files": null}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cs := mustPlan(t, "claude", f.store(), f)
	var conflicts int
	for _, c := range cs {
		if c.Kind == KindConflict && strings.Contains(c.Reason, "files") {
			conflicts++
		}
	}
	if conflicts != 1 {
		t.Fatalf("want one conflict for the null entry, got %+v", cs)
	}
}

// Item 2: a user-added key on a bearcub-owned entry survives a rewrite.
func TestClaudeOwnedEntryKeepsUserKeys(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)

	// The user adds a header and an unrelated key to the entry bearcub wrote.
	mcp := filepath.Join(f.project, ".mcp.json")
	var root map[string]any
	if err := json.Unmarshal([]byte(f.read(mcp)), &root); err != nil {
		t.Fatal(err)
	}
	entry := root["mcpServers"].(map[string]any)["files"].(map[string]any)
	entry["headers"] = map[string]any{"Authorization": "Bearer " + fakeSecret}
	entry["oauthNote"] = "keep me"
	b, _ := json.MarshalIndent(root, "", "  ")
	if err := os.WriteFile(mcp, b, 0o644); err != nil {
		t.Fatal(err)
	}

	// Bearcub changes a managed field: the args.
	s.MCP["files"] = canon.MCPServer{Name: "files", Transport: "stdio", Command: "npx",
		Args: []string{"-y", "fs-server-v2"}, EnvKeys: []string{"FS_ROOT"}}
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)

	e := claudeEntry(t, f, "files")
	if h, _ := e["headers"].(map[string]any); h["Authorization"] != "Bearer "+fakeSecret {
		t.Fatalf("user Authorization header lost: %+v", e)
	}
	if e["oauthNote"] != "keep me" {
		t.Fatalf("user key lost: %+v", e)
	}
	if args, _ := e["args"].([]any); len(args) != 2 || args[1] != "fs-server-v2" {
		t.Fatalf("managed args not updated: %+v", e)
	}
	if got := actionable(mustPlan(t, "claude", s, f)); len(got) != 0 {
		t.Fatalf("second plan not empty: %+v", got)
	}
}

// Item 2: the same for Codex, where the user keeps http_headers.
func TestCodexOwnedEntryKeepsUserKeys(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	s.MCP = map[string]canon.MCPServer{"remote": {Name: "remote", Transport: "http", URL: "https://mcp.example.test/v1"}}
	s.Profiles = allProfiles(s)
	mustApply(t, mustPlan(t, "codex", s, f), f.backup)

	cfg := filepath.Join(f.home, ".codex", "config.toml")
	text := f.read(cfg) + "\n[mcp_servers.remote.http_headers]\nAuthorization = \"Bearer " + fakeSecret + "\"\n"
	if err := os.WriteFile(cfg, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}

	s.MCP["remote"] = canon.MCPServer{Name: "remote", Transport: "http", URL: "https://mcp.example.test/v2"}
	mustApply(t, mustPlan(t, "codex", s, f), f.backup)

	got := f.read(cfg)
	if !strings.Contains(got, `url = "https://mcp.example.test/v2"`) {
		t.Fatalf("managed url not updated:\n%s", got)
	}
	if !strings.Contains(got, `Authorization = "Bearer `+fakeSecret+`"`) {
		t.Fatalf("user Authorization header lost:\n%s", got)
	}
	if got := actionable(mustPlan(t, "codex", s, f)); len(got) != 0 {
		t.Fatalf("second plan not empty: %+v", got)
	}
}

// Item 2: a stdio server that becomes http drops its command, args and env_vars.
func TestCodexOwnedStdioToHTTPDropsManagedKeys(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	mustApply(t, mustPlan(t, "codex", s, f), f.backup)
	s.MCP["files"] = canon.MCPServer{Name: "files", Transport: "http", URL: "https://mcp.example.test/v1"}
	mustApply(t, mustPlan(t, "codex", s, f), f.backup)
	got := f.read(filepath.Join(f.home, ".codex", "config.toml"))
	for _, gone := range []string{"command", "args", "env_vars"} {
		if strings.Contains(got, gone+" =") {
			t.Fatalf("managed key %s not removed:\n%s", gone, got)
		}
	}
}

// Item 3: a duplicate key in .mcp.json is refused, and the error names it.
func TestClaudeMCPDuplicateKeyRefused(t *testing.T) {
	cases := map[string]struct{ body, want string }{
		"top level": {`{"mcpServers": {}, "mcpServers": {"files": {"command": "npx"}}}`, `"mcpServers"`},
		"nested":    {`{"mcpServers": {"files": {"command": "a", "command": "b"}}}`, `"mcpServers.files.command"`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			if err := os.MkdirAll(f.project, 0o755); err != nil {
				t.Fatal(err)
			}
			mcp := filepath.Join(f.project, ".mcp.json")
			if err := os.WriteFile(mcp, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Plan("claude", f.store(), f.home, f.project)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want duplicate-key error naming %s, got %v", tc.want, err)
			}
			if f.read(mcp) != tc.body {
				t.Fatal(".mcp.json was touched")
			}
		})
	}
}

// Item 7: a file the user added to a bearcub-managed skill survives apply, and
// the plan says so.
func TestSkillUserFileKeptOnApply(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)

	notes := f.put(".claude/skills/review/notes.txt", "my own notes\n")
	cs := mustPlan(t, "claude", s, f)
	for _, c := range cs {
		if c.Kind == KindDelete && strings.HasSuffix(c.Path, "notes.txt") {
			t.Fatalf("user file planned for deletion: %+v", c)
		}
	}
	kept := false
	for _, c := range cs {
		if c.Kind == KindUnsupported && c.Reason == "kept: notes.txt (not from the store)" {
			kept = true
		}
	}
	if !kept {
		t.Fatalf("plan does not report the kept file: %+v", cs)
	}
	mustApply(t, cs, f.backup)
	if got := f.read(notes); got != "my own notes\n" {
		t.Fatalf("user file changed: %q", got)
	}
}

// Item 7: a file bearcub wrote and later dropped from the store is deleted, but
// a user file in a removed skill is kept.
func TestSkillDeletesOnlyFilesBeartWrote(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	s.Skills["review"] = canon.Skill{Name: "review", Files: map[string][]byte{
		"SKILL.md":     []byte("---\nname: review\n---\nReview.\n"),
		"extra.md":     []byte("from the store\n"),
		"scripts/x.sh": []byte("echo x\n"),
	}}
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)
	extra := filepath.Join(f.home, ".claude", "skills", "review", "extra.md")
	if !f.exists(extra) {
		t.Fatal("store file not written")
	}

	// Dropped from the store: bearcub wrote it, so it goes.
	delete(s.Skills["review"].Files, "extra.md")
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)
	if f.exists(extra) {
		t.Fatal("file bearcub wrote was not removed after the store dropped it")
	}

	// The whole skill leaves the profile; a user file inside it stays.
	userFile := f.put(".claude/skills/review/mine.md", "mine\n")
	delete(s.Skills, "review")
	s.Profiles = allProfiles(s)
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)
	if !f.exists(userFile) {
		t.Fatal("user file in a removed managed skill was deleted")
	}
	if f.exists(filepath.Join(f.home, ".claude", "skills", "review", "SKILL.md")) {
		t.Fatal("bearcub file in a removed skill was kept")
	}
}

// Item 8: store text that looks like a secret is refused at Plan, with the
// file and line, and the secret is not printed.
func TestStoreSecretRefusedAtPlan(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	s.Skills["review"] = canon.Skill{Name: "review", Files: map[string][]byte{
		"SKILL.md": []byte("---\nname: review\n---\nUse this key: " + fakeSecret + "\n"),
	}}
	_, err := Plan("claude", s, f.home, f.project)
	if err == nil {
		t.Fatal("Plan accepted a secret in the store")
	}
	msg := err.Error()
	if !strings.Contains(msg, "skills/review/SKILL.md") || !strings.Contains(msg, "line 4") {
		t.Fatalf("error lacks file and line: %v", err)
	}
	if strings.Contains(msg, fakeSecret) || strings.Contains(msg, "FAKEFAKE") {
		t.Fatalf("error prints the secret: %v", err)
	}
	if f.exists(filepath.Join(f.home, ".claude", "skills")) {
		t.Fatal("something was written")
	}
}
