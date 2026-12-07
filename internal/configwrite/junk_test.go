package configwrite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

const reviewSkillMD = "---\nname: review\n---\nReview carefully.\n"

// putReviewSkill writes the target copy of the review skill from f.store().
func putReviewSkill(f fixture) {
	f.put(".claude/skills/review/SKILL.md", reviewSkillMD)
	f.put(".claude/skills/review/scripts/run.sh", "echo run\n")
}

func skillChanges(cs []Change, sub string) []Change {
	var out []Change
	for _, c := range cs {
		if strings.Contains(c.Path, sub) {
			out = append(out, c)
		}
	}
	return out
}

// Junk on the target side (hidden dirs, __pycache__, node_modules, also
// nested) must not stop an identical skill from being adopted, and must
// survive apply and restore.
func TestAdoptIgnoresTargetJunk(t *testing.T) {
	f := newFixture(t)
	putReviewSkill(f)
	junk := []string{
		f.put(".claude/skills/review/.git/HEAD", "ref: refs/heads/main\n"),
		f.put(".claude/skills/review/scripts/__pycache__/run.cpython-311.pyc", "pyc"),
		f.put(".claude/skills/review/node_modules/pkg/index.js", "module.exports = 1\n"),
		f.put(".claude/skills/review/scripts/.cache/deep/x.txt", "cached\n"),
	}
	cs := mustPlan(t, "claude", f.store(), f)
	for _, c := range skillChanges(cs, "skills/review") {
		if c.Kind == KindConflict {
			t.Fatalf("junk stopped adoption: %s", c.Reason)
		}
	}
	marker := filepath.Join(f.home, ".claude", "skills", "review", MarkerName)
	var adopt *Change
	for i := range cs {
		if cs[i].Path == marker && cs[i].Kind == KindCreate {
			adopt = &cs[i]
		}
	}
	if adopt == nil {
		t.Fatal("no marker create: identical skill not adopted")
	}
	if n := len(actionable(skillChanges(cs, "skills/review"))); n != 1 {
		t.Fatalf("adopting an identical skill should write only the marker, got %d skill changes", n)
	}

	ts, err := Apply(cs, f.backup)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	for _, p := range junk {
		if !f.exists(p) {
			t.Fatalf("apply removed junk file %s", filepath.Base(p))
		}
	}
	if !f.exists(marker) {
		t.Fatal("marker not written")
	}

	// Second plan: managed now, junk is left alone, nothing to delete.
	for _, c := range skillChanges(mustPlan(t, "claude", f.store(), f), "skills/review") {
		if c.Kind == KindDelete {
			t.Fatalf("managed sync would delete %s", filepath.Base(c.Path))
		}
	}

	// Restore puts the tree back: marker gone, junk and skill files intact.
	if err := Restore(f.backup, ts); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if f.exists(marker) {
		t.Fatal("restore left the marker behind")
	}
	for _, p := range junk {
		if !f.exists(p) {
			t.Fatalf("restore removed junk file %s", filepath.Base(p))
		}
	}
	if got := f.read(filepath.Join(f.home, ".claude", "skills", "review", "SKILL.md")); got != reviewSkillMD {
		t.Fatalf("SKILL.md changed by restore: %q", got)
	}
	// Back to the pre-apply state: the same identical skill is adoptable again.
	if n := len(actionable(mustPlan(t, "claude", f.store(), f))); n == 0 {
		t.Fatal("after restore the skill is no longer planned for adoption")
	}
}

// A real extra file (not junk, including a hidden file at the top level) still
// makes the skill a conflict.
func TestAdoptStillConflictsOnRealExtraFile(t *testing.T) {
	for _, extra := range []string{"notes.md", ".notes.md", "scripts/.hidden.sh"} {
		t.Run(extra, func(t *testing.T) {
			f := newFixture(t)
			putReviewSkill(f)
			f.put(".claude/skills/review/"+extra, "extra content\n")
			for _, c := range skillChanges(mustPlan(t, "claude", f.store(), f), "skills/review") {
				if c.Kind == KindCreate && strings.HasSuffix(c.Path, MarkerName) {
					t.Fatal("skill with a real extra file was adopted")
				}
			}
		})
	}
}

// A managed skill that holds junk, and that left the profile, is a conflict:
// the junk is not bearcub's to delete.
func TestRemovalOfManagedSkillKeepsJunk(t *testing.T) {
	f := newFixture(t)
	mustApply(t, mustPlan(t, "claude", f.store(), f), f.backup)
	jp := f.put(".claude/skills/review/.git/HEAD", "ref\n")
	s := f.store()
	s.Profiles = map[string]canon.Profile{"claude": {Skills: []string{}}}
	cs := mustPlan(t, "claude", s, f)
	var sawConflict bool
	for _, c := range cs {
		if c.Kind == KindDelete && strings.Contains(c.Path, "skills/review") {
			t.Fatalf("removal plans to delete %s", filepath.Base(c.Path))
		}
		if c.Kind == KindConflict && strings.Contains(c.Path, "skills/review") {
			sawConflict = true
		}
	}
	if !sawConflict {
		t.Fatal("managed skill with junk not reported as a conflict on removal")
	}
	if _, err := os.Stat(jp); err != nil {
		t.Fatalf("junk file gone after planning: %v", err)
	}
}
