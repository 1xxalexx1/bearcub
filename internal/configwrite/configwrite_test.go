package configwrite

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// fixture is a fake home, project and canonical root, all under t.TempDir().
type fixture struct {
	t       *testing.T
	home    string
	project string
	root    string
	backup  string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	base := t.TempDir()
	f := fixture{
		t:       t,
		home:    filepath.Join(base, "home"),
		project: filepath.Join(base, "project"),
		root:    filepath.Join(base, "bearcub"),
	}
	f.backup = filepath.Join(f.root, canon.DirBackups)
	for _, d := range []string{f.home, f.project} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f fixture) put(rel, content string) string {
	f.t.Helper()
	p := filepath.Join(f.home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f fixture) read(p string) string {
	f.t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func (f fixture) exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// store returns a canonical store rooted at the fixture's root, with a
// prompt, a skill and an MCP server. Every known agent's profile lists every
// name, so everything is included (a missing profile means nothing now).
func (f fixture) store() canon.Store {
	s := canon.Store{
		Root:    f.root,
		Prompts: map[string]string{"base": "Be terse.\n", "style": "Use Go idioms."},
		Skills: map[string]canon.Skill{
			"review": {Name: "review", Files: map[string][]byte{
				"SKILL.md":       []byte("---\nname: review\n---\nReview carefully.\n"),
				"scripts/run.sh": []byte("echo run\n"),
			}},
		},
		MCP: map[string]canon.MCPServer{
			"files": {Name: "files", Transport: "stdio", Command: "npx",
				Args: []string{"-y", "fs-server"}, EnvKeys: []string{"FS_ROOT"}, Scope: canon.ScopeUser},
		},
	}
	s.Profiles = allProfiles(s)
	return s
}

// allProfiles gives every known agent a profile that lists every prompt, skill
// and MCP server of s.
func allProfiles(s canon.Store) map[string]canon.Profile {
	out := map[string]canon.Profile{}
	for _, a := range canon.KnownAgents {
		out[a] = canon.Profile{Prompts: keysOf(s.Prompts), Skills: keysOf(s.Skills), MCP: keysOf(s.MCP)}
	}
	return out
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// actionable keeps the changes that would touch disk or block an apply.
func actionable(cs []Change) []Change {
	var out []Change
	for _, c := range cs {
		switch c.Kind {
		case KindCreate, KindUpdate, KindDelete, KindConflict:
			out = append(out, c)
		}
	}
	return out
}

func mustPlan(t *testing.T, agent string, s canon.Store, f fixture) []Change {
	t.Helper()
	cs, err := Plan(agent, s, f.home, f.project)
	if err != nil {
		t.Fatalf("Plan(%s): %v", agent, err)
	}
	return cs
}

func mustApply(t *testing.T, cs []Change, backup string) {
	t.Helper()
	if _, err := Apply(cs, backup); err != nil {
		t.Fatalf("Apply: %v", err)
	}
}

func TestBlockAppendKeepsExistingBytes(t *testing.T) {
	f := newFixture(t)
	orig := "# My rules\r\n\nkeep   this  \n\ttrailing text without newline"
	p := f.put(".claude/CLAUDE.md", orig)

	mustApply(t, mustPlan(t, "claude", f.store(), f), f.backup)

	got := f.read(p)
	want := orig + "\n\n" + canon.BlockBegin + "\nBe terse.\n\nUse Go idioms.\n" + canon.BlockEnd + "\n"
	if got != want {
		t.Fatalf("append result mismatch\ngot:\n%q\nwant:\n%q", got, want)
	}
}

func TestBlockReplaceKeepsSurroundingBytes(t *testing.T) {
	f := newFixture(t)
	before := "intro \t line\n\n"
	after := "\n# tail   \n  indented\n"
	p := f.put(".codex/AGENTS.md", before+canon.BlockBegin+"\nold text\n"+canon.BlockEnd+"\n"+after)

	mustApply(t, mustPlan(t, "codex", f.store(), f), f.backup)

	got := f.read(p)
	if !strings.HasPrefix(got, before) {
		t.Fatalf("prefix changed: %q", got)
	}
	if !strings.HasSuffix(got, after) {
		t.Fatalf("suffix changed: %q", got)
	}
	if strings.Contains(got, "old text") {
		t.Fatalf("old block text survived: %q", got)
	}
	if strings.Count(got, canon.BlockBegin) != 1 || strings.Count(got, canon.BlockEnd) != 1 {
		t.Fatalf("expected exactly one block: %q", got)
	}
}

func TestBlockMalformedIsAnError(t *testing.T) {
	f := newFixture(t)
	f.put(".vibe/AGENTS.md", "x\n"+canon.BlockBegin+"\nno end marker\n")
	if _, err := Plan("vibe", f.store(), f.home, f.project); err == nil {
		t.Fatal("expected error for a begin marker without an end marker")
	}
}

func TestBlockEmptyBodyRemovesBlock(t *testing.T) {
	f := newFixture(t)
	p := f.put(".hermes/SOUL.md", "persona\n\n"+canon.BlockBegin+"\nx\n"+canon.BlockEnd+"\n")
	s := f.store()
	s.Prompts = map[string]string{}
	s.Profiles = allProfiles(s)
	mustApply(t, mustPlan(t, "hermes", s, f), f.backup)
	if got := f.read(p); got != "persona\n\n" {
		t.Fatalf("block not removed cleanly: %q", got)
	}
}

func TestIdempotentAfterApply(t *testing.T) {
	f := newFixture(t)
	f.put(".codex/config.toml", "model = \"m\"\n")
	f.put(".claude/CLAUDE.md", "mine\n")
	s := f.store()

	mustApply(t, mustPlan(t, "claude", s, f), f.backup)
	mustApply(t, mustPlan(t, "codex", s, f), f.backup)

	for _, agent := range []string{"claude", "codex"} {
		if cs := actionable(mustPlan(t, agent, s, f)); len(cs) != 0 {
			t.Fatalf("%s: second plan not empty: %+v", agent, cs)
		}
	}
}

func TestCodexTOMLPreservesOutsideManagedTable(t *testing.T) {
	f := newFixture(t)
	orig := "# my codex config\nmodel = \"x\"  # keep\n\n[profiles.fast]\nmodel = \"small\"   # spacing\n\n[mcp_servers.keep]\ncommand = \"keeper\"\n"
	p := f.put(".codex/config.toml", orig)

	mustApply(t, mustPlan(t, "codex", f.store(), f), f.backup)

	got := f.read(p)
	if !strings.HasPrefix(got, orig) {
		t.Fatalf("existing content was not kept byte for byte:\n%s", got)
	}
	added := strings.TrimPrefix(got, orig)
	for _, want := range []string{"[mcp_servers.files]", `command = "npx"`, `args = ["-y", "fs-server"]`, `env_vars = ["FS_ROOT"]`} {
		if !strings.Contains(added, want) {
			t.Fatalf("added section missing %q:\n%s", want, added)
		}
	}
}

func TestCodexOwnedTableUpdateLeavesOtherSections(t *testing.T) {
	f := newFixture(t)
	p := f.put(".codex/config.toml", "[mcp_servers.files]\ncommand = \"old\"\n\n# notes on other\n[other]\nx = 1  # keep\n")
	s := f.store()
	// Seed the ownership record as if bearcub had written the entry before.
	// Without it the existing entry is a conflict, which is tested elsewhere.
	seedOwned(t, f, "codex", p, []string{"files"})

	cs := mustPlan(t, "codex", s, f)
	mustApply(t, cs, f.backup)

	got := f.read(p)
	if strings.Contains(got, `command = "old"`) {
		t.Fatalf("owned entry was not updated:\n%s", got)
	}
	if !strings.Contains(got, "# notes on other\n[other]\nx = 1  # keep\n") {
		t.Fatalf("section outside the owned table changed:\n%s", got)
	}
}

func seedOwned(t *testing.T, f fixture, agent, target string, names []string) {
	t.Helper()
	data, err := encodeOwned(target, names)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.root, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ownedFile(f.root, agent), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMCPConflictWithUnownedServer(t *testing.T) {
	f := newFixture(t)
	p := f.put(".codex/config.toml", "[mcp_servers.files]\ncommand = \"someone-else\"\n")
	before := f.read(p)

	cs := mustPlan(t, "codex", f.store(), f)
	var conflicts int
	for _, c := range cs {
		if c.Kind == KindConflict {
			conflicts++
		}
	}
	if conflicts != 1 {
		t.Fatalf("want 1 conflict, got %d: %+v", conflicts, cs)
	}
	if _, err := Apply(cs, f.backup); err == nil {
		t.Fatal("Apply must refuse a batch with a conflict")
	}
	if f.read(p) != before {
		t.Fatal("conflicting file was modified")
	}
}

func TestMCPRemovalOnlyTouchesOwnedEntries(t *testing.T) {
	f := newFixture(t)
	p := f.put(".codex/config.toml", "[mcp_servers.keep]\ncommand = \"keeper\"\n")
	s := f.store()
	mustApply(t, mustPlan(t, "codex", s, f), f.backup) // adopt "files" (no conflict, record written)

	s.MCP = map[string]canon.MCPServer{}
	s.Profiles = allProfiles(s)
	mustApply(t, mustPlan(t, "codex", s, f), f.backup)

	got := f.read(p)
	if strings.Contains(got, "files") {
		t.Fatalf("owned server not removed:\n%s", got)
	}
	if !strings.Contains(got, "[mcp_servers.keep]\ncommand = \"keeper\"\n") {
		t.Fatalf("unowned server changed:\n%s", got)
	}
}

func TestSkillConflictWithUnmanagedDir(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.home, ".claude", "skills", "review")
	f.put(".claude/skills/review/SKILL.md", "my own skill\n")

	cs := mustPlan(t, "claude", f.store(), f)
	var found bool
	for _, c := range cs {
		if c.Kind == KindConflict && c.Path == dir {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected conflict at %s, got %+v", dir, cs)
	}
	if _, err := Apply(cs, f.backup); err == nil {
		t.Fatal("Apply must refuse a skill conflict")
	}
	if got := f.read(filepath.Join(dir, "SKILL.md")); got != "my own skill\n" {
		t.Fatalf("unmanaged skill changed: %q", got)
	}
}

func TestSkillLifecycle(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	skills := filepath.Join(f.home, ".codex", "skills")
	mustApply(t, mustPlan(t, "codex", s, f), f.backup)

	run := filepath.Join(skills, "review", "scripts", "run.sh")
	if got := f.read(run); got != "echo run\n" {
		t.Fatalf("skill file not written: %q", got)
	}
	if !f.exists(filepath.Join(skills, "review", MarkerName)) {
		t.Fatal("marker file missing")
	}

	// An unmanaged neighbour must survive the removal below.
	f.put(".codex/skills/other/SKILL.md", "hand made\n")

	delete(s.Skills, "review")
	s.Profiles = allProfiles(s)
	mustApply(t, mustPlan(t, "codex", s, f), f.backup)
	if f.exists(filepath.Join(skills, "review")) {
		t.Fatal("managed skill dir not removed")
	}
	if !f.exists(filepath.Join(skills, "other", "SKILL.md")) {
		t.Fatal("unmanaged skill was removed")
	}
}

func TestDenylistRefusesCredentialFiles(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	s.Skills["review"] = canon.Skill{Name: "review", Files: map[string][]byte{
		"SKILL.md":  []byte("ok"),
		"token.txt": []byte("nope"),
	}}
	if _, err := Plan("claude", s, f.home, f.project); err == nil {
		t.Fatal("Plan must refuse a denylisted file name")
	}

	auth := filepath.Join(f.home, ".codex", "auth.json")
	_, err := Apply([]Change{{Agent: "codex", Path: auth, Kind: KindCreate, New: []byte("{}"), BackupRel: ".codex/auth.json"}}, f.backup)
	if err == nil || f.exists(auth) {
		t.Fatal("Apply must refuse a denylisted target")
	}
}

func TestSymlinkTargetRefused(t *testing.T) {
	f := newFixture(t)
	real := f.put("elsewhere/notes.md", "keep me\n")
	link := filepath.Join(f.home, ".claude", "CLAUDE.md")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Plan("claude", f.store(), f.home, f.project); err == nil {
		t.Fatal("Plan must refuse a symlinked instruction file")
	}
	if f.read(real) != "keep me\n" {
		t.Fatal("symlink target changed")
	}
}

func TestBackupAndRestoreReturnsExactBytes(t *testing.T) {
	f := newFixture(t)
	orig := "original\r\nbytes\x00 end"
	claudeMD := f.put(".claude/CLAUDE.md", orig)
	if err := os.Chmod(claudeMD, 0o600); err != nil {
		t.Fatal(err)
	}
	s := f.store()

	mustApply(t, mustPlan(t, "claude", s, f), f.backup)
	if f.read(claudeMD) == orig {
		t.Fatal("apply did not change the file")
	}

	entries, err := os.ReadDir(f.backup)
	if err != nil || len(entries) != 1 {
		t.Fatalf("want one backup dir, got %d (%v)", len(entries), err)
	}
	ts := entries[0].Name()
	// The backup is a reverse patch, not a copy of the file.
	if saved, err := os.ReadFile(filepath.Join(f.backup, ts, "claude", ".claude", "CLAUDE.md")); err == nil {
		t.Fatalf("whole-file copy written to the backup: %q", saved)
	}
	if _, err := os.Stat(filepath.Join(f.backup, ts, "claude", ".claude", "CLAUDE.md"+patchSuffix)); err != nil {
		t.Fatalf("no reverse patch for CLAUDE.md: %v", err)
	}

	if err := Restore(f.backup, ts); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := f.read(claudeMD); got != orig {
		t.Fatalf("restore did not return exact bytes: %q", got)
	}
	info, _ := os.Stat(claudeMD)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode not preserved: %v", info.Mode().Perm())
	}
	if f.exists(filepath.Join(f.home, ".claude", "skills")) {
		t.Fatal("created skills dir not removed on restore")
	}
	if f.exists(filepath.Join(f.home, ".claude", "skills", "review")) {
		t.Fatal("created skill still present after restore")
	}
	if f.exists(filepath.Join(f.project, ".mcp.json")) {
		t.Fatal("created project file still present")
	}
}

func TestRestoreRemovesCreatedFiles(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	mustApply(t, mustPlan(t, "codex", s, f), f.backup)
	ts := onlyBackup(t, f)
	if !f.exists(filepath.Join(f.home, ".codex", "AGENTS.md")) {
		t.Fatal("expected AGENTS.md to be created")
	}
	if err := Restore(f.backup, ts); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(f.home, ".codex", "AGENTS.md"),
		filepath.Join(f.home, ".codex", "config.toml"),
		filepath.Join(f.home, ".codex", "skills"),
	} {
		if f.exists(p) {
			t.Fatalf("%s should not exist after restore", p)
		}
	}
}

func onlyBackup(t *testing.T, f fixture) string {
	t.Helper()
	entries, err := os.ReadDir(f.backup)
	if err != nil || len(entries) != 1 {
		t.Fatalf("want one backup dir, got %d (%v)", len(entries), err)
	}
	return entries[0].Name()
}

func TestApplyRollsBackOnFailure(t *testing.T) {
	f := newFixture(t)
	blocker := f.put("blocker", "a regular file, not a directory\n")
	good := filepath.Join(f.home, ".claude", "CLAUDE.md")
	bad := filepath.Join(blocker, "sub", "x.md")
	cs := []Change{
		{Agent: "claude", Path: good, Kind: KindCreate, New: []byte("hello\n"), BackupRel: ".claude/CLAUDE.md"},
		{Agent: "claude", Path: bad, Kind: KindCreate, New: []byte("x"), BackupRel: "blocker/sub/x.md"},
	}
	if _, err := Apply(cs, f.backup); err == nil {
		t.Fatal("expected Apply to fail")
	}
	if f.exists(good) {
		t.Fatal("first change was not rolled back")
	}
	if f.read(blocker) != "a regular file, not a directory\n" {
		t.Fatal("unrelated file changed")
	}
}

func TestDriftDetection(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	mustApply(t, mustPlan(t, "claude", s, f), f.backup)

	drift, err := Drift("claude", s, f.home, f.project)
	if err != nil || drift {
		t.Fatalf("fresh apply should not drift: %v %v", drift, err)
	}

	p := filepath.Join(f.home, ".claude", "CLAUDE.md")
	// Editing outside the markers is not drift.
	f.put(".claude/CLAUDE.md", "my edit above\n"+f.read(p))
	if drift, _ := Drift("claude", s, f.home, f.project); drift {
		t.Fatal("edit outside the block should not count as drift")
	}

	// Editing inside the block is drift.
	edited := strings.Replace(f.read(p), "Be terse.", "Be verbose.", 1)
	f.put(".claude/CLAUDE.md", edited)
	if drift, _ := Drift("claude", s, f.home, f.project); !drift {
		t.Fatal("edit inside the block should be drift")
	}
}

func TestClaudeMCPProjectFileKeepsOtherKeys(t *testing.T) {
	f := newFixture(t)
	mcp := filepath.Join(f.project, ".mcp.json")
	if err := os.WriteFile(mcp, []byte(`{"other": {"x": 1}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s := f.store()
	cs := mustPlan(t, "claude", s, f)
	mustApply(t, cs, f.backup)

	got := f.read(mcp)
	if !strings.Contains(got, `"other"`) || !strings.Contains(got, `"x": 1`) {
		t.Fatalf("unrelated JSON key lost: %s", got)
	}
	if !strings.Contains(got, `"FS_ROOT": "${FS_ROOT}"`) {
		t.Fatalf("env should be a reference, got: %s", got)
	}
	if strings.Contains(got, "secret") {
		t.Fatal("unexpected value")
	}
	if cs := actionable(mustPlan(t, "claude", s, f)); len(cs) != 0 {
		t.Fatalf("second plan not empty: %+v", cs)
	}
}

func TestUnsupportedNotes(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	for _, agent := range []string{"hermes"} {
		cs := mustPlan(t, agent, s, f)
		var unsup int
		for _, c := range cs {
			if c.Kind == KindUnsupported {
				unsup++
			}
			if c.Path != "" && strings.Contains(c.Path, "mcp") {
				t.Fatalf("%s: MCP file touched: %s", agent, c.Path)
			}
		}
		if unsup == 0 {
			t.Fatalf("%s: expected an unsupported note for MCP", agent)
		}
	}
	cs := mustPlan(t, "claude", s, f)
	var userScope bool
	for _, c := range cs {
		if c.Kind == KindUnsupported && strings.Contains(c.Reason, "~/.claude.json") {
			userScope = true
		}
	}
	if !userScope {
		t.Fatal("claude user-scope MCP must be reported unsupported")
	}
}

func TestPlanNeverWrites(t *testing.T) {
	f := newFixture(t)
	f.put(".claude/CLAUDE.md", "before\n")
	mustPlan(t, "claude", f.store(), f)
	mustPlan(t, "codex", f.store(), f)
	if f.read(filepath.Join(f.home, ".claude", "CLAUDE.md")) != "before\n" {
		t.Fatal("Plan modified a file")
	}
	if f.exists(f.root) {
		t.Fatal("Plan created the canonical root")
	}
}

func TestDiffUnified(t *testing.T) {
	c := Change{Path: "/x/CLAUDE.md", Kind: KindUpdate,
		Old: []byte("a\nb\nc\nd\ne\nf\ng\n"), New: []byte("a\nb\nC\nd\ne\nf\ng\n")}
	out := Diff(c)
	for _, want := range []string{"--- a/x/CLAUDE.md", "+++ b/x/CLAUDE.md", "@@ -1,6 +1,6 @@", "-c\n", "+C\n", " a\n"} {
		if !strings.Contains(out, want) {
			t.Fatalf("diff missing %q:\n%s", want, out)
		}
	}
	if Diff(Change{Path: "p", Kind: KindUpdate, Old: []byte("same\n"), New: []byte("same\n")}) != "" {
		t.Fatal("identical content should give an empty diff")
	}
}

func TestDiffCreateAndCap(t *testing.T) {
	create := Diff(Change{Path: "/n", Kind: KindCreate, New: []byte("x\n")})
	if !strings.Contains(create, "--- /dev/null") {
		t.Fatalf("create diff should come from /dev/null:\n%s", create)
	}

	var a, b bytes.Buffer
	for i := 0; i < 1500; i++ {
		a.WriteString("line old\n")
		b.WriteString("line new\n")
	}
	out := Diff(Change{Path: "/big", Kind: KindUpdate, Old: a.Bytes(), New: b.Bytes()})
	if n := strings.Count(out, "\n"); n > maxDiffLines+10 {
		t.Fatalf("diff not capped: %d lines", n)
	}
	if !strings.Contains(out, "more diff lines not shown") {
		t.Fatal("cap should say how much was cut")
	}

	huge := bytes.Repeat([]byte("x\n"), maxDiffInput+1)
	if out := Diff(Change{Path: "/h", Kind: KindUpdate, Old: huge, New: []byte("y\n")}); !strings.Contains(out, "diff not shown") {
		t.Fatalf("oversized input should not be diffed: %q", out)
	}
}

func TestReplaceBlockPureFunction(t *testing.T) {
	got, err := replaceBlock([]byte("a\n"), "body")
	if err != nil {
		t.Fatal(err)
	}
	want := "a\n\n" + canon.BlockBegin + "\nbody\n" + canon.BlockEnd + "\n"
	if string(got) != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if _, err := replaceBlock(nil, canon.BlockEnd); err == nil {
		t.Fatal("body containing a marker must be refused")
	}
}
