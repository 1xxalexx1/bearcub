package agentconfig

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// diskImporter returns an Importer whose home is a fresh temp dir with the
// given files (slash paths relative to home).
func diskImporter(t *testing.T, files map[string]string) *Importer {
	t.Helper()
	home := t.TempDir()
	for rel, body := range files {
		p := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &Importer{Home: home, ReadFile: os.ReadFile, ReadDir: os.ReadDir}
}

func importSkills(t *testing.T, imp *Importer, agent string) Snapshot {
	t.Helper()
	snaps := imp.ImportAll(context.Background(), []string{agent})
	if len(snaps) != 1 {
		t.Fatalf("ImportAll returned %d snapshots", len(snaps))
	}
	return snaps[0]
}

func skillNamed(t *testing.T, s Snapshot, name string) Skill {
	t.Helper()
	for _, sk := range s.Skills {
		if sk.Name == name {
			return sk
		}
	}
	t.Fatalf("no skill %q in %+v", name, s.Skills)
	return Skill{}
}

func fileSet(sk Skill) []string {
	var out []string
	for k := range sk.Files {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// countWarnings counts warnings whose message mentions sub.
func countWarnings(s Snapshot, sub string) int {
	n := 0
	for _, w := range s.Warnings {
		if strings.Contains(w.Message, sub) {
			n++
		}
	}
	return n
}

// nestedHermesTree has SKILL.md at three levels under a category directory,
// plus a SKILL.md-less category and a sibling skill.
func nestedHermesTree() map[string]string {
	const root = ".hermes/skills/"
	return map[string]string{
		root + "outer/SKILL.md":                 "---\nname: outer\n---\n",
		root + "outer/own.md":                   "outer own",
		root + "outer/mid/SKILL.md":             "---\nname: mid\n---\n",
		root + "outer/mid/mid.md":               "mid own",
		root + "outer/mid/inner/SKILL.md":       "---\nname: inner\n---\n",
		root + "outer/mid/inner/inner.md":       "inner own",
		root + "cat/github/SKILL.md":            "---\nname: github\n---\n",
		root + "cat/github/refs/notes.md":       "github notes",
		root + "cat/.archive/old/SKILL.md":      "---\nname: old\n---\n",
		root + "cat/github/refs/.hidden/x.txt":  "hidden",
		root + "outer/mid/inner/scripts/run.sh": "echo run",
	}
}

func TestHermesNestedSkillsOwnTheirFilesOnce(t *testing.T) {
	imp := diskImporter(t, nestedHermesTree())
	s := importSkills(t, imp, "hermes")

	want := map[string][]string{
		"outer":  {"SKILL.md", "own.md"},
		"mid":    {"SKILL.md", "mid.md"},
		"inner":  {"SKILL.md", "inner.md", "scripts/run.sh"},
		"github": {"SKILL.md", "refs/notes.md"},
	}
	if len(s.Skills) != len(want) {
		t.Fatalf("skills = %d, want %d: %+v", len(s.Skills), len(want), s.Skills)
	}
	for name, files := range want {
		got := fileSet(skillNamed(t, s, name))
		if !sameStrings(got, files) {
			t.Errorf("skill %s files = %v, want %v", name, got, files)
		}
	}
	if len(s.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", s.Warnings)
	}
}

func TestHermesNestedWarningsEmittedOnce(t *testing.T) {
	files := nestedHermesTree()
	files[".hermes/skills/outer/mid/inner/token.txt"] = "sk-live-0123456789abcdef"
	imp := diskImporter(t, files)
	s := importSkills(t, imp, "hermes")

	if n := countWarnings(s, "token.txt"); n != 1 {
		t.Fatalf("denylist warning for token.txt emitted %d times, want 1: %v", n, s.Warnings)
	}
	// The warning belongs to the innermost skill that holds the file.
	for _, w := range s.Warnings {
		if strings.Contains(w.Message, "token.txt") && !strings.Contains(w.Message, "/outer/mid/inner:") {
			t.Errorf("warning attributed to the wrong skill: %q", w.Message)
		}
	}
	if got := fileSet(skillNamed(t, s, "inner")); !sameStrings(got, []string{"SKILL.md", "inner.md", "scripts/run.sh"}) {
		t.Errorf("inner files = %v", got)
	}
}

func TestTooLargeFileSkipsOnlyInnermostSkill(t *testing.T) {
	files := nestedHermesTree()
	files[".hermes/skills/outer/mid/inner/big.bin"] = strings.Repeat("x", maxSkillFileBytes+1)
	imp := diskImporter(t, files)
	s := importSkills(t, imp, "hermes")

	if n := countWarnings(s, "larger than"); n != 1 {
		t.Errorf("size warning emitted %d times, want 1: %v", n, s.Warnings)
	}
	for _, sk := range s.Skills {
		if sk.Name == "inner" {
			t.Errorf("inner skill imported despite oversize file")
		}
	}
	for _, name := range []string{"outer", "mid"} {
		if sk := skillNamed(t, s, name); sk.Files["SKILL.md"] == nil {
			t.Errorf("%s lost its SKILL.md", name)
		}
	}
	if got := fileSet(skillNamed(t, s, "mid")); !sameStrings(got, []string{"SKILL.md", "mid.md"}) {
		t.Errorf("mid files = %v", got)
	}
	if got := fileSet(skillNamed(t, s, "outer")); !sameStrings(got, []string{"SKILL.md", "own.md"}) {
		t.Errorf("outer files = %v", got)
	}
}

func TestNestedSkillBeyondScanDepthStaysInParent(t *testing.T) {
	// Hermes scans five levels below its skills dir. outer is depth 1, so
	// d (depth 5) is a skill of its own, and e (depth 6) is not scanned and
	// therefore remains part of d.
	imp := diskImporter(t, map[string]string{
		".hermes/skills/outer/a/b/c/d/SKILL.md":       "---\nname: d\n---\n",
		".hermes/skills/outer/a/b/c/d/e/SKILL.md":     "---\nname: e\n---\n",
		".hermes/skills/outer/a/b/c/d/e/e.md":         "e",
		".hermes/skills/outer/a/b/c/d/d.md":           "d",
		".hermes/skills/outer/a/b/c/d/e/SKILL.md.bak": "x",
	})
	s := importSkills(t, imp, "hermes")
	if len(s.Skills) != 1 {
		t.Fatalf("skills = %+v", s.Skills)
	}
	if got := fileSet(skillNamed(t, s, "d")); !sameStrings(got, []string{"SKILL.md", "d.md", "e/SKILL.md", "e/SKILL.md.bak", "e/e.md"}) {
		t.Errorf("d files = %v", got)
	}
}

func TestClaudeNestedSkillFileStaysInParent(t *testing.T) {
	// Claude scans one level only, so a SKILL.md deeper down is not a skill
	// for it and its files must remain part of the parent.
	imp := diskImporter(t, map[string]string{
		".claude/skills/outer/SKILL.md":        "---\nname: outer\n---\n",
		".claude/skills/outer/nested/SKILL.md": "---\nname: nested\n---\n",
		".claude/skills/outer/nested/x.md":     "x",
	})
	s := importSkills(t, imp, "claude")
	if len(s.Skills) != 1 {
		t.Fatalf("skills = %+v", s.Skills)
	}
	if got := fileSet(skillNamed(t, s, "outer")); !sameStrings(got, []string{"SKILL.md", "nested/SKILL.md", "nested/x.md"}) {
		t.Errorf("outer files = %v", got)
	}
}
