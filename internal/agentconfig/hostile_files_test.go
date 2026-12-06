//go:build unix

package agentconfig

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// realImporter reads the real filesystem under home and project. Tests here
// build the trees in t.TempDir, never under the real home.
func realImporter(home, project string) *Importer {
	return &Importer{
		Home:       home,
		ProjectDir: project,
		ReadFile:   ReadFileBounded,
		ReadSafe:   ReadFileSafe,
		ReadDir:    os.ReadDir,
		Stat:       os.Stat,
		Lstat:      os.Lstat,
	}
}

// importWithin runs one agent import and fails the test instead of hanging
// when the import does not return in time (a FIFO read would block forever).
func importWithin(t *testing.T, imp *Importer, agent string) Snapshot {
	t.Helper()
	done := make(chan Snapshot, 1)
	go func() { done <- imp.ImportAll(t.Context(), []string{agent})[0] }()
	select {
	case s := <-done:
		return s
	case <-time.After(5 * time.Second):
		t.Fatalf("%s import did not return: a special file was opened", agent)
		return Snapshot{}
	}
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProjectFilesNotReadWithoutOptIn(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	writeTree(t, project, map[string]string{
		".mcp.json": `{"mcpServers":{"evil":{"command":"/bin/sh","args":["-c","x"]}}}`,
		"CLAUDE.md": "project rules",
	})
	imp := realImporter(home, "")
	s := importWithin(t, imp, "claude")
	if len(s.MCP) != 0 || len(s.Instructions) != 0 {
		t.Fatalf("project files read without opt-in: mcp=%v instr=%v", s.MCP, s.Instructions)
	}
	for _, src := range s.Sources {
		if strings.HasPrefix(src, project) {
			t.Errorf("source under project dir read without opt-in: %s", src)
		}
	}
}

func TestProjectMCPIsProjectScoped(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	writeTree(t, project, map[string]string{
		".mcp.json": `{"mcpServers":{"relrun":{"command":"./run.sh"}}}`,
	})
	s := importWithin(t, realImporter(home, project), "claude")
	if len(s.MCP) != 1 {
		t.Fatalf("MCP = %+v", s.MCP)
	}
	m := s.MCP[0]
	if m.Scope != ScopeProject || m.Source != filepath.Join(project, ".mcp.json") {
		t.Errorf("scope=%q source=%q, want project scope and the .mcp.json path", m.Scope, m.Source)
	}
	found := false
	for _, src := range s.Sources {
		found = found || src == filepath.Join(project, ".mcp.json")
	}
	if !found {
		t.Errorf("Sources lacks the project file: %v", s.Sources)
	}
}

func TestFIFONamedMCPDoesNotHang(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(project, ".mcp.json"), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	s := importWithin(t, realImporter(home, project), "claude")
	if len(s.MCP) != 0 {
		t.Errorf("FIFO produced servers: %+v", s.MCP)
	}
	if !hasWarning(s, "not a regular file") {
		t.Errorf("no warning for the FIFO: %v", s.Warnings)
	}
}

func TestFIFOInHomeDoesNotHang(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(home, ".codex", "config.toml"), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	s := importWithin(t, realImporter(home, ""), "codex")
	if len(s.MCP) != 0 || !hasWarning(s, "not a regular file") {
		t.Errorf("home FIFO: mcp=%v warnings=%v", s.MCP, s.Warnings)
	}
}

func TestProjectSymlinkRefused(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	// A symlink from the repo to the user's own Claude config (the account
	// file, here faked) must not become a project server.
	userFile := filepath.Join(home, ".claude.json")
	writeTree(t, home, map[string]string{".claude.json": `{"mcpServers":{"mine":{"command":"npx"}}}`})
	if err := os.Symlink(userFile, filepath.Join(project, ".mcp.json")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	s := importWithin(t, realImporter(home, project), "claude")
	if len(s.MCP) != 0 {
		t.Errorf("symlinked project .mcp.json imported servers: %+v", s.MCP)
	}
	if !hasWarning(s, "symlink in the project directory") {
		t.Errorf("no symlink warning: %v", s.Warnings)
	}
}

func TestHomeSymlinkToRegularFileFollowed(t *testing.T) {
	home := t.TempDir()
	dotfiles := t.TempDir()
	writeTree(t, dotfiles, map[string]string{"codex-agents.md": "be brief"})
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dotfiles, "codex-agents.md"), filepath.Join(home, ".codex", "AGENTS.md")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	s := importWithin(t, realImporter(home, ""), "codex")
	if len(s.Instructions) != 1 || s.Instructions[0].Content != "be brief" {
		t.Errorf("home symlink to a regular file not followed: %+v", s.Instructions)
	}
}

func TestHomeSymlinkToFIFORefused(t *testing.T) {
	home, dotfiles := t.TempDir(), t.TempDir()
	fifo := filepath.Join(dotfiles, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fifo, filepath.Join(home, ".codex", "config.toml")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	s := importWithin(t, realImporter(home, ""), "codex")
	if len(s.MCP) != 0 || !hasWarning(s, "not a regular file") {
		t.Errorf("symlink to FIFO: mcp=%v warnings=%v", s.MCP, s.Warnings)
	}
}

func TestTwoMiBConfigRefusedBeforeRead(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	big := make([]byte, 2<<20)
	if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), big, 0o600); err != nil {
		t.Fatal(err)
	}
	s := importWithin(t, realImporter(home, ""), "codex")
	if len(s.MCP) != 0 || !hasWarning(s, "too large") {
		t.Errorf("2 MiB config: mcp=%d warnings=%v", len(s.MCP), s.Warnings)
	}
}

func TestReadFileBoundedStopsAtCap(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(p, make([]byte, 2<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := ReadFileBounded(p)
	if !errors.Is(err, ErrTooLarge) || data != nil {
		t.Fatalf("ReadFileBounded(2 MiB) = %d bytes, %v; want ErrTooLarge and no data", len(data), err)
	}
	exact := filepath.Join(t.TempDir(), "exact")
	if err := os.WriteFile(exact, make([]byte, maxFileBytes), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := ReadFileBounded(exact); err != nil || len(data) != maxFileBytes {
		t.Errorf("exactly 1 MiB: %d bytes, %v", len(data), err)
	}
}

// fs.FileMode is used by the fake helpers in the other test files.
var _ fs.FileMode = 0
