package configwrite

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// lines returns n numbered lines with the given prefix.
func lines(prefix string, n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "%s %d\n", prefix, i)
	}
	return b.String()
}

// Item 5: a change whose two sides both exceed the diff limit is refused by
// makePatch, not built as an unbounded LCS table. A pure insert or delete of
// any size needs no table and is allowed.
func TestMakePatchRefusesOverLimitChange(t *testing.T) {
	pre, post := lines("old", maxDiffInput+500), lines("new", maxDiffInput+500)
	if _, err := makePatch(pre, post); err == nil {
		t.Fatal("makePatch built a table for a change over the diff limit")
	}
	if _, err := makePatch("", lines("new", 3*maxDiffInput)); err != nil {
		t.Fatalf("pure insert refused: %v", err)
	}
	if _, err := makePatch(lines("old", 3*maxDiffInput), ""); err != nil {
		t.Fatalf("pure delete refused: %v", err)
	}
	// A large file with a small change stays allowed: only the changed middle counts.
	big := lines("same", 3*maxDiffInput)
	if _, err := makePatch(big+"x\n", big+"y\n"); err != nil {
		t.Fatalf("small change in a large file refused: %v", err)
	}
}

// Plan refuses before anything is written, when a managed skill file changes
// by more than the limit.
func TestPlanRefusesOverLimitChangeWithoutWriting(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	s.Skills["review"] = canon.Skill{Name: "review", Files: map[string][]byte{
		"SKILL.md": []byte("---\nname: review\n---\n"),
		"data.txt": []byte(lines("old", maxDiffInput+500)),
	}}
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)
	data := filepath.Join(f.home, ".claude", "skills", "review", "data.txt")
	before := f.read(data)

	s.Skills["review"] = canon.Skill{Name: "review", Files: map[string][]byte{
		"SKILL.md": []byte("---\nname: review\n---\n"),
		"data.txt": []byte(lines("new", maxDiffInput+500)),
	}}
	if _, err := Plan("claude", s, f.home, f.project); err == nil || !strings.Contains(err.Error(), "diff limit") {
		t.Fatalf("Plan did not refuse over-limit change: %v", err)
	}
	if got := f.read(data); got != before {
		t.Fatal("file changed")
	}
}

// Apply refuses a crafted over-limit update before it makes a backup or writes.
func TestApplyRefusesOverLimitBeforeWrite(t *testing.T) {
	f := newFixture(t)
	p := filepath.Join(f.home, ".claude", "CLAUDE.md")
	old := lines("old", maxDiffInput+500)
	f.put(".claude/CLAUDE.md", old)
	cs := []Change{{Agent: "claude", Path: p, Kind: KindUpdate, Old: []byte(old),
		New: []byte(lines("new", maxDiffInput+500)), Owned: "instructions",
		BackupRel: ".claude/CLAUDE.md", Root: filepath.Join(f.home, ".claude")}}
	if _, err := Apply(cs, f.backup); err == nil {
		t.Fatal("Apply accepted an over-limit change")
	}
	if got := f.read(p); got != old {
		t.Fatal("file written by refused apply")
	}
	if _, err := os.Stat(f.backup); err == nil {
		t.Fatal("refused apply made a backup")
	}
}
