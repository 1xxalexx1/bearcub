package agentconfig

import (
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"reflect"
	"strings"
	"testing"
)

const testHint = "run with --verbose to list all"

func symlinkWarns(agent string, dangling, live int) []Warning {
	var out []Warning
	for i := 0; i < dangling; i++ {
		out = append(out, Warning{Agent: agent, Kind: WarnSymlink, Variant: "dangling",
			Subject: fmt.Sprintf("d%02d", i), Message: "dangling"})
	}
	for i := 0; i < live; i++ {
		out = append(out, Warning{Agent: agent, Kind: WarnSymlink, Variant: "live",
			Subject: fmt.Sprintf("l%02d", i), Message: "live"})
	}
	return out
}

func texts(sums []Summary) []string {
	var out []string
	for _, s := range sums {
		out = append(out, s.Text)
	}
	return out
}

func TestSummarizeGroupsMoreThanThree(t *testing.T) {
	sums := Summarize(symlinkWarns("hermes", 107, 0), SummaryOptions{Hint: testHint})
	if len(sums) != 1 {
		t.Fatalf("107 symlinks gave %d lines, want 1: %q", len(sums), texts(sums))
	}
	want := "hermes: 107 symlinks skipped (dangling: 107) — e.g. d00, d01, d02; " + testHint
	if sums[0].Text != want {
		t.Fatalf("summary = %q\nwant      %q", sums[0].Text, want)
	}
	if len(sums[0].Items) != 107 {
		t.Fatalf("group holds %d items, want 107", len(sums[0].Items))
	}
}

func TestSummarizeThreeAndFewerListedIndividually(t *testing.T) {
	for n := 1; n <= 3; n++ {
		sums := Summarize(symlinkWarns("hermes", n, 0), SummaryOptions{Hint: testHint})
		if len(sums) != n {
			t.Fatalf("%d symlinks gave %d lines: %q", n, len(sums), texts(sums))
		}
		for _, s := range sums {
			if strings.Contains(s.Text, "e.g.") {
				t.Fatalf("a singleton was grouped: %q", s.Text)
			}
		}
	}
}

func TestSummarizeNeverFoldsParseOrDenylist(t *testing.T) {
	var ws []Warning
	for i := 0; i < 5; i++ {
		ws = append(ws, Warning{Agent: "claude", Kind: WarnParse, Message: fmt.Sprintf("bad %d", i)})
		ws = append(ws, Warning{Agent: "claude", Kind: WarnDenylisted, Subject: fmt.Sprintf("auth%d", i), Message: "refused"})
	}
	sums := Summarize(ws, SummaryOptions{Hint: testHint})
	if len(sums) != 10 {
		t.Fatalf("parse errors and refusals must be listed one by one, got %d lines: %q", len(sums), texts(sums))
	}
}

func TestSummarizeBreakdownShowsEachVariant(t *testing.T) {
	sums := Summarize(symlinkWarns("hermes", 100, 7), SummaryOptions{Hint: testHint})
	if len(sums) != 1 {
		t.Fatalf("got %d lines", len(sums))
	}
	if !strings.Contains(sums[0].Text, "(dangling: 100, live: 7)") {
		t.Fatalf("no variant breakdown: %q", sums[0].Text)
	}
}

func TestSummarizeVerboseListsEveryWarning(t *testing.T) {
	ws := symlinkWarns("hermes", 107, 0)
	sums := Summarize(ws, SummaryOptions{Verbose: true, Hint: testHint})
	if len(sums) != 107 {
		t.Fatalf("verbose gave %d lines, want 107", len(sums))
	}
	for _, s := range sums {
		if len(s.Items) != 1 || strings.Contains(s.Text, "e.g.") {
			t.Fatalf("verbose line is grouped: %q", s.Text)
		}
	}
}

func TestSummarizeOrderIsStable(t *testing.T) {
	// Expected order: agent name (store-level last), then severity (errors,
	// warnings, notes), then kind. Input order is kept inside one kind.
	want := []string{
		"claude: bad yaml",
		"claude: 4 invalid entries skipped — e.g. a, x, y; " + testHint,
		"codex: user-scope Claude MCP servers not imported",
		"hermes: skill q skipped: name taken",
		"hermes: 4 symlinks skipped (dangling: 4) — e.g. d00, d01, d02; " + testHint,
		"stored: invalid store entry",
	}
	ws := []Warning{
		{Agent: "hermes", Kind: WarnSymlink, Variant: "dangling", Subject: "d00", Message: "symlink"},
		{Agent: "hermes", Kind: WarnConflict, Subject: "q", Message: "skill q skipped: name taken"},
		{Agent: "", Kind: WarnInvalid, Message: "stored: invalid store entry"},
		{Agent: "codex", Kind: WarnNotImported, Message: "user-scope Claude MCP servers not imported"},
		{Agent: "claude", Kind: WarnInvalid, Subject: "x", Message: "skill x skipped: invalid name"},
		{Agent: "claude", Kind: WarnParse, Message: "bad yaml"},
		{Agent: "claude", Kind: WarnInvalid, Subject: "y", Message: "skill y skipped: invalid name"},
		{Agent: "hermes", Kind: WarnSymlink, Variant: "dangling", Subject: "d01", Message: "symlink"},
		{Agent: "hermes", Kind: WarnSymlink, Variant: "dangling", Subject: "d02", Message: "symlink"},
		{Agent: "hermes", Kind: WarnSymlink, Variant: "dangling", Subject: "d03", Message: "symlink"},
		{Agent: "claude", Kind: WarnInvalid, Subject: "z", Message: "skill z skipped: invalid name"},
		{Agent: "claude", Kind: WarnInvalid, Subject: "a", Message: "skill a skipped: invalid name"},
	}
	// Shuffling must not change the result.
	r := rand.New(rand.NewSource(1))
	for round := 0; round < 20; round++ {
		in := append([]Warning(nil), ws...)
		r.Shuffle(len(in), func(i, j int) { in[i], in[j] = in[j], in[i] })
		got := texts(Summarize(in, SummaryOptions{Hint: testHint}))
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d:\n got %q\nwant %q", round, got, want)
		}
	}
}

// danglingFS is a fake Stat: names in dangling fail with ENOENT, every other
// name exists. It is the Lstat-ok, Stat-ENOENT case of a dangling link.
func danglingFS(dangling ...string) func(string) (fs.FileInfo, error) {
	set := map[string]bool{}
	for _, d := range dangling {
		set[d] = true
	}
	return func(name string) (fs.FileInfo, error) {
		if set[name] {
			return nil, &fs.PathError{Op: "stat", Path: name, Err: os.ErrNotExist}
		}
		return nil, nil
	}
}

func TestDanglingAndLiveSymlinksAreDistinguished(t *testing.T) {
	const skills = testHome + "/.hermes/skills"
	imp, _ := fakeImporter(map[string]string{skills + "/real/SKILL.md": "---\ndescription: r\n---\n"})
	base := imp.ReadDir
	imp.ReadDir = func(name string) ([]fs.DirEntry, error) {
		entries, err := base(name)
		if err != nil || name != skills {
			return entries, err
		}
		entries = append(entries, fakeSymlink{"gone-a"}, fakeSymlink{"gone-b"}, fakeSymlink{"alive"})
		return entries, nil
	}
	imp.Stat = danglingFS(skills+"/gone-a", skills+"/gone-b")
	s := one(t, imp, "hermes")
	if len(s.Warnings) != 3 {
		t.Fatalf("warnings = %+v", s.Warnings)
	}
	got := map[string]Warning{}
	for _, w := range s.Warnings {
		got[w.Subject] = w
	}
	for _, name := range []string{"gone-a", "gone-b"} {
		w := got[name]
		if w.Kind != WarnSymlink || w.Variant != "dangling" || !strings.Contains(w.Message, "dangling symlink (target missing)") {
			t.Errorf("%s: %+v", name, w)
		}
	}
	if w := got["alive"]; w.Kind != WarnSymlink || w.Variant != "live" || strings.Contains(w.Message, "dangling") {
		t.Errorf("alive: %+v", w)
	}
	for _, w := range s.Warnings {
		if w.Agent != "hermes" {
			t.Errorf("warning not attributed to its agent: %+v", w)
		}
	}
}

func TestSymlinkWithoutStatHasNoVariant(t *testing.T) {
	imp, _ := fakeImporter(nil)
	base := imp.ReadDir
	imp.ReadDir = func(name string) ([]fs.DirEntry, error) {
		entries, err := base(name)
		if !strings.HasSuffix(name, "/.hermes/skills") {
			return entries, err
		}
		return append(entries, fakeSymlink{"x"}), nil
	}
	s := one(t, imp, "hermes")
	if len(s.Warnings) != 1 || s.Warnings[0].Variant != "" || s.Warnings[0].Message != testHome+"/.hermes/skills/x: skill dir is a symlink, skipped" {
		t.Fatalf("warnings = %+v", s.Warnings)
	}
}

func TestDanglingLinkInsideSkillTree(t *testing.T) {
	imp, _ := fakeImporter(map[string]string{testHome + "/.claude/skills/tool/SKILL.md": "---\ndescription: t\n---\n"})
	base := imp.ReadDir
	imp.ReadDir = func(name string) ([]fs.DirEntry, error) {
		entries, err := base(name)
		if err != nil || !strings.HasSuffix(name, "/tool") {
			return entries, err
		}
		return append(entries, fakeSymlink{"ref.md"}), nil
	}
	imp.Stat = danglingFS(testHome + "/.claude/skills/tool/ref.md")
	s := one(t, imp, "claude")
	var links []Warning
	for _, w := range s.Warnings {
		if w.Kind == WarnSymlink {
			links = append(links, w)
		}
	}
	if len(links) != 1 {
		t.Fatalf("warnings = %+v", s.Warnings)
	}
	w := links[0]
	if w.Variant != "dangling" || w.Subject != "tool/ref.md" || !strings.Contains(w.Line(), "tool: skill file ref.md skipped: dangling symlink (target missing)") {
		t.Fatalf("warning = %+v (%q)", w, w.Line())
	}
}
