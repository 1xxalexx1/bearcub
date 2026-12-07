package configwrite

import (
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// A plan is a snapshot. A file edited between Plan and Apply (the user sat at
// the confirm prompt) must not be overwritten.

func TestApplyRefusesEditedFileAfterPlan(t *testing.T) {
	f := newFixture(t)
	p := f.put(".claude/CLAUDE.md", "My rules\n")
	cs := mustPlan(t, "claude", f.store(), f)
	f.put(".claude/CLAUDE.md", "My rules\nedited while the prompt was open\n")

	_, err := Apply(cs, f.backup)
	if err == nil || !strings.Contains(err.Error(), p+" changed since the plan; run plan again") {
		t.Fatalf("want stale-plan error naming %s, got %v", p, err)
	}
	if got := f.read(p); got != "My rules\nedited while the prompt was open\n" {
		t.Fatalf("edit was overwritten: %q", got)
	}
	if left, _ := ListBackups(f.backup); len(left) != 0 {
		t.Fatalf("refused apply left a backup behind: %v", left)
	}
}

func TestApplyStaleFileAbortsWholeBatch(t *testing.T) {
	f := newFixture(t)
	claude := f.put(".claude/CLAUDE.md", "Claude rules\n")
	codex := f.put(".codex/config.toml", "model = \"o\"\n")
	cs, err := PlanAgents(f.store(), []string{"claude", "codex"}, f.home, f.project)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(actionable(cs)); n < 2 {
		t.Fatalf("want changes for two files, got %+v", actionable(cs))
	}
	f.put(".codex/config.toml", "model = \"edited\"\n")

	if _, err := Apply(cs, f.backup); err == nil {
		t.Fatal("Apply must refuse the stale batch")
	}
	if got := f.read(claude); got != "Claude rules\n" {
		t.Fatalf("file written before the stale check failed: %q", got)
	}
	if got := f.read(codex); got != "model = \"edited\"\n" {
		t.Fatalf("stale file was overwritten: %q", got)
	}
}

func TestApplyRefusesCreatedFileAfterPlan(t *testing.T) {
	f := newFixture(t)
	p := f.home + "/.claude/CLAUDE.md"
	cs := mustPlan(t, "claude", f.store(), f)
	if f.exists(p) {
		t.Fatal("fixture should start without CLAUDE.md")
	}
	f.put(".claude/CLAUDE.md", "appeared after the plan\n")

	if _, err := Apply(cs, f.backup); err == nil {
		t.Fatal("a file that appeared after the plan must not be overwritten")
	}
	if got := f.read(p); got != "appeared after the plan\n" {
		t.Fatalf("file was overwritten: %q", got)
	}
}

func TestApplyRefusesEditedFileBeingDeleted(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)

	s.Skills = map[string]canon.Skill{}
	s.Profiles = allProfiles(s)
	cs := mustPlan(t, "claude", s, f)
	var file string
	for _, c := range cs {
		if c.Kind == KindDelete && !c.Dir && strings.HasSuffix(c.Path, "SKILL.md") {
			file = c.Path
		}
	}
	if file == "" {
		t.Fatalf("no skill file delete planned: %+v", cs)
	}
	f.put(strings.TrimPrefix(file, f.home+"/"), "---\nname: review\n---\nthe user rewrote this\n")

	if _, err := Apply(cs, f.backup); err == nil {
		t.Fatal("a skill file edited after the plan must not be deleted")
	}
	if !strings.Contains(f.read(file), "the user rewrote this") {
		t.Fatal("edited skill file was deleted")
	}
}

func TestApplyUnchangedPlanStillApplies(t *testing.T) {
	f := newFixture(t)
	p := f.put(".claude/CLAUDE.md", "My rules\n")
	cs := mustPlan(t, "claude", f.store(), f)
	ts, err := Apply(cs, f.backup)
	if err != nil {
		t.Fatalf("unchanged plan refused: %v", err)
	}
	if ts == "" || f.read(p) == "My rules\n" {
		t.Fatalf("plan not applied (ts=%q)", ts)
	}
}

// A marker pair inside a TOML value must not be taken for bearcub's region.

func TestVibeMarkersInsideStringRefused(t *testing.T) {
	f := newFixture(t)
	content := vibeOriginal + "\n[[mcp_servers]]\nname = \"doc\"\ntransport = \"stdio\"\ncommand = \"d\"\n" +
		"description = \"\"\"\n" + vibeBegin + "\n" + vibeEnd + "\n\"\"\"\n"
	p := f.put(".vibe/config.toml", content)

	if _, err := Plan("vibe", vibeOnly(f), f.home, f.project); err == nil {
		t.Fatal("plan must be refused when markers sit inside a value")
	} else if !strings.Contains(err.Error(), "bearcub markers found inside a value; edit config.toml by hand") {
		t.Fatalf("wrong refusal: %v", err)
	}
	if f.read(p) != content {
		t.Fatal("file changed")
	}
}

func TestVibeMarkersWithTextInsideStringRefused(t *testing.T) {
	f := newFixture(t)
	content := vibeOriginal + "\n[[mcp_servers]]\nname = \"doc\"\ntransport = \"stdio\"\ncommand = \"d\"\n" +
		"description = \"\"\"\n" + vibeBegin + "\nlooks like text\n" + vibeEnd + "\n\"\"\"\n"
	p := f.put(".vibe/config.toml", content)

	if _, err := Plan("vibe", vibeOnly(f), f.home, f.project); err == nil {
		t.Fatal("plan must be refused when a marked string holds text")
	}
	if f.read(p) != content {
		t.Fatal("file changed")
	}
}
