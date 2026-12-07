package configwrite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// Item 1: a file in a managed skill that the marker does not record must not
// be overwritten, even when the store now has a file with the same name.
func TestSkillUnrecordedFileIsConflictNotOverwritten(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)

	dir := filepath.Join(f.home, ".claude", "skills", "review")
	notes := filepath.Join(dir, "notes.md")
	f.put(".claude/skills/review/notes.md", "my own notes\n")

	s.Skills["review"] = canon.Skill{Name: "review", Files: map[string][]byte{
		"SKILL.md":       []byte("---\nname: review\n---\nReview harder.\n"),
		"scripts/run.sh": []byte("echo run\n"),
		"notes.md":       []byte("store notes\n"),
	}}
	cs := mustPlan(t, "claude", s, f)

	var conflict *Change
	for i := range cs {
		c := &cs[i]
		if c.Path == notes {
			if c.Kind != KindConflict {
				t.Fatalf("notes.md planned as %s, want conflict: %+v", c.Kind, c)
			}
			conflict = c
		}
	}
	if conflict == nil {
		t.Fatalf("no change for notes.md: %+v", cs)
	}
	want := "notes.md exists and was not written by bearcub; rename or remove it, or delete it to let bearcub write the store version"
	if conflict.Reason != want {
		t.Fatalf("reason = %q, want %q", conflict.Reason, want)
	}
	if strings.Contains(conflict.Reason, "store notes") || strings.Contains(conflict.Reason, "my own notes") {
		t.Fatalf("reason shows file content: %q", conflict.Reason)
	}
	// The rest of the skill still applies.
	var sawSkill bool
	for _, c := range cs {
		if c.Path == filepath.Join(dir, "SKILL.md") && c.Kind == KindUpdate {
			sawSkill = true
		}
	}
	if !sawSkill {
		t.Fatalf("SKILL.md update missing from plan: %+v", cs)
	}
	if _, err := Apply(cs, f.backup); err == nil {
		t.Fatal("Apply must refuse while the conflict stands")
	}
	if got := f.read(notes); got != "my own notes\n" {
		t.Fatalf("unrecorded file overwritten: %q", got)
	}

	// The marker must not claim the skipped file, so a later plan still conflicts.
	if got := f.read(filepath.Join(dir, MarkerName)); strings.Contains(got, "notes.md") {
		t.Fatalf("marker records the skipped file:\n%s", got)
	}
	if c := findConflict(mustPlan(t, "claude", s, f), notes); c == nil {
		t.Fatal("second plan lost the conflict")
	}

	// Once the user removes the file, bearcub writes the store version.
	if err := os.Remove(notes); err != nil {
		t.Fatal(err)
	}
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)
	if got := f.read(notes); got != "store notes\n" {
		t.Fatalf("store version not written after removal: %q", got)
	}
}

func findConflict(cs []Change, p string) *Change {
	for i := range cs {
		if cs[i].Path == p && cs[i].Kind == KindConflict {
			return &cs[i]
		}
	}
	return nil
}
