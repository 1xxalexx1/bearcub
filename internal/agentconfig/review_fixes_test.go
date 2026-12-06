package agentconfig

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fakeSecret = "sk-ant-api03-FAKEFAKEFAKEFAKEFAKE1234"

// importFrom runs the real importer over a fake home and project.
func importFrom(t *testing.T, home, project, agent string) Snapshot {
	t.Helper()
	imp := &Importer{Home: home, ProjectDir: project, ReadFile: os.ReadFile, ReadDir: os.ReadDir, Stat: os.Stat}
	snaps := imp.ImportAll(context.Background(), []string{agent})
	if len(snaps) != 1 {
		t.Fatalf("want one snapshot, got %d", len(snaps))
	}
	return snaps[0]
}

// Item 5: a secret-shaped command is dropped with a warning, for a .mcp.json
// server and a Codex server alike. The secret is never in a warning.
func TestSecretCommandServerDropped(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	mcp := `{"mcpServers": {
		"bad": {"command": "/opt/` + fakeSecret + `/run"},
		"badbase": {"command": "tools/` + fakeSecret + `"},
		"ok": {"command": "npx", "args": ["-y", "fs"]}}}`
	if err := os.WriteFile(filepath.Join(project, ".mcp.json"), []byte(mcp), 0o644); err != nil {
		t.Fatal(err)
	}
	snap := importFrom(t, home, project, "claude")
	names := map[string]bool{}
	for _, m := range snap.MCP {
		names[m.Name] = true
	}
	if names["bad"] || names["badbase"] {
		t.Fatalf("secret-shaped command imported: %+v", snap.MCP)
	}
	if !names["ok"] {
		t.Fatalf("clean server dropped: %+v", snap.MCP)
	}
	assertNoSecret(t, snap.Warnings)
	if !warnedSubject(snap.Warnings, "bad") {
		t.Fatalf("no warning for the dropped server: %+v", snap.Warnings)
	}
}

func TestSecretCommandServerDroppedCodex(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	toml := "[mcp_servers.bad]\ncommand = \"/opt/" + fakeSecret + "/run\"\n\n[mcp_servers.ok]\ncommand = \"npx\"\n"
	if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	snap := importFrom(t, home, t.TempDir(), "codex")
	for _, m := range snap.MCP {
		if m.Name == "bad" {
			t.Fatalf("secret-shaped command imported: %+v", m)
		}
	}
	if len(snap.MCP) != 1 || snap.MCP[0].Name != "ok" {
		t.Fatalf("want only the clean server, got %+v", snap.MCP)
	}
	assertNoSecret(t, snap.Warnings)
	if !warnedSubject(snap.Warnings, "bad") {
		t.Fatalf("no warning for the dropped server: %+v", snap.Warnings)
	}
}

// Item 3 on the import side: a duplicate key in .mcp.json is a warning, and the
// servers are not imported from a file whose text is ambiguous.
func TestImportDuplicateJSONKeyWarns(t *testing.T) {
	project := t.TempDir()
	body := `{"mcpServers": {"a": {"command": "x"}}, "mcpServers": {"b": {"command": "y"}}}`
	if err := os.WriteFile(filepath.Join(project, ".mcp.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	snap := importFrom(t, t.TempDir(), project, "claude")
	if len(snap.MCP) != 0 {
		t.Fatalf("servers imported from duplicate-key file: %+v", snap.MCP)
	}
	if !warnedText(snap.Warnings, `duplicate key "mcpServers"`) {
		t.Fatalf("no duplicate-key warning: %+v", snap.Warnings)
	}
}

// Item 8 support: SecretLine reports the line, never the text.
func TestSecretLineNumbers(t *testing.T) {
	data := []byte("one\ntwo\nthree " + fakeSecret + "\n")
	line, ok := SecretLine("SKILL.md", data)
	if !ok || line != 3 {
		t.Fatalf("want line 3, got %d %v", line, ok)
	}
	if _, ok := SecretLine("SKILL.md", []byte("plain text\n")); ok {
		t.Fatal("plain text flagged")
	}
}

func assertNoSecret(t *testing.T, ws []Warning) {
	t.Helper()
	for _, w := range ws {
		if strings.Contains(w.Message, "FAKEFAKE") || strings.Contains(w.Subject, "FAKEFAKE") {
			t.Fatalf("secret printed in warning: %+v", w)
		}
	}
}

func warnedSubject(ws []Warning, subject string) bool {
	for _, w := range ws {
		if w.Subject == subject {
			return true
		}
	}
	return false
}

func warnedText(ws []Warning, text string) bool {
	for _, w := range ws {
		if strings.Contains(w.Message, text) {
			return true
		}
	}
	return false
}
