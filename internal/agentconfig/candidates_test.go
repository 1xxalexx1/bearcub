package agentconfig

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeHomeWithEverything writes one file or directory per candidate path, plus
// a skill inside each skill directory, under t.TempDir.
func fakeHomeWithEverything(t *testing.T) (home, project string) {
	t.Helper()
	home, project = t.TempDir(), t.TempDir()
	put := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(home, ".claude", "CLAUDE.md"), "be brief\n")
	put(filepath.Join(home, ".claude", "skills", "review", "SKILL.md"), "---\nname: review\n---\nreview\n")
	put(filepath.Join(home, ".codex", "AGENTS.md"), "codex rules\n")
	put(filepath.Join(home, ".codex", "skills", "lint", "SKILL.md"), "---\nname: lint\n---\nlint\n")
	put(filepath.Join(home, ".codex", "config.toml"), "model = \"x\"\n")
	put(filepath.Join(home, ".vibe", "AGENTS.md"), "vibe rules\n")
	put(filepath.Join(home, ".vibe", "config.toml"), "[[mcp_servers]]\nname = \"a\"\n")
	put(filepath.Join(home, ".hermes", "SOUL.md"), "soul\n")
	put(filepath.Join(home, ".hermes", "skills", "ops", "SKILL.md"), "---\nname: ops\n---\nops\n")
	put(filepath.Join(home, ".hermes", "config.yaml"), "mcp_servers: {}\n")
	put(filepath.Join(project, "CLAUDE.md"), "project rules\n")
	put(filepath.Join(project, ".mcp.json"), `{"mcpServers":{}}`)
	return home, project
}

func TestCandidatesListTypeSizeAndScope(t *testing.T) {
	home, project := fakeHomeWithEverything(t)
	cs := Candidates(home, project, []string{"claude", "codex"})
	byPath := map[string]Candidate{}
	for _, c := range cs {
		byPath[c.Path] = c
	}
	mcp := byPath[filepath.Join(project, ".mcp.json")]
	if mcp.Kind != "file" || mcp.Scope != ScopeProject || mcp.Size != int64(len(`{"mcpServers":{}}`)) {
		t.Fatalf(".mcp.json candidate: %+v", mcp)
	}
	skills := byPath[filepath.Join(home, ".claude", "skills")]
	if skills.Kind != "dir" || skills.Scope != ScopeUser {
		t.Fatalf("skills candidate: %+v", skills)
	}
	if _, ok := byPath[filepath.Join(home, ".vibe", "config.toml")]; ok {
		t.Fatal("a vibe path was listed for an import of claude and codex")
	}
}

func TestCandidatesSkipProjectWithoutClaude(t *testing.T) {
	home, project := fakeHomeWithEverything(t)
	for _, c := range Candidates(home, project, []string{"codex", "vibe", "hermes"}) {
		if c.Scope == ScopeProject {
			t.Fatalf("project path listed without a claude import: %+v", c)
		}
	}
}

func TestCandidatesMissingAndSymlinkKinds(t *testing.T) {
	home, _ := fakeHomeWithEverything(t)
	if err := os.Remove(filepath.Join(home, ".codex", "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, ".vibe", "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".hermes", "SOUL.md"), filepath.Join(home, ".vibe", "AGENTS.md")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	cs := Candidates(home, "", []string{"codex", "vibe"})
	for _, c := range cs {
		if c.Path == filepath.Join(home, ".codex", "AGENTS.md") {
			t.Fatal("a missing file was listed")
		}
		if c.Path == filepath.Join(home, ".vibe", "AGENTS.md") && c.Kind != "symlink" {
			t.Fatalf("symlink kind = %q", c.Kind)
		}
	}
}

// TestCandidatesCoverWhatImportReads keeps the list honest: every file the
// importer reads is a candidate, or is inside a candidate skill directory.
func TestCandidatesCoverWhatImportReads(t *testing.T) {
	home, project := fakeHomeWithEverything(t)
	agents := []string{"claude", "codex", "vibe", "hermes"}
	imp := &Importer{Home: home, ProjectDir: project, ReadSafe: ReadFileSafe, ReadDir: os.ReadDir, Stat: os.Stat, Lstat: os.Lstat}
	imp.ImportAll(context.Background(), agents)
	if len(imp.read) == 0 {
		t.Fatal("the import read nothing; the fixture is wrong")
	}
	var roots []string
	for _, c := range Candidates(home, project, agents) {
		roots = append(roots, c.Path)
	}
	for _, p := range imp.read {
		covered := false
		for _, r := range roots {
			if p == r || strings.HasPrefix(p, r+string(filepath.Separator)) {
				covered = true
			}
		}
		if !covered {
			t.Errorf("import read %s, which the candidate list does not show", p)
		}
	}
}
