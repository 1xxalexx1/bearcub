package configwrite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// redactedStore returns the fixture store with a server whose args lost their
// secrets at import time.
func redactedStore(f fixture) canon.Store {
	s := f.store()
	s.MCP["gateway"] = canon.MCPServer{Name: "gateway", Transport: "stdio", Command: "gw",
		Args: []string{"--header", "Authorization: <redacted>"}, Redacted: true}
	s.Profiles = allProfiles(s)
	return s
}

func findNote(cs []Change, sub string) bool {
	for _, c := range cs {
		if c.Kind == KindUnsupported && strings.Contains(c.Reason, sub) {
			return true
		}
	}
	return false
}

func TestRedactedServerIsNotWrittenCodex(t *testing.T) {
	f := newFixture(t)
	s := redactedStore(f)
	cs := mustPlan(t, "codex", s, f)
	for _, c := range cs {
		if strings.Contains(string(c.New), "<redacted>") {
			t.Fatalf("plan would write <redacted> into %s", c.Path)
		}
	}
	if !findNote(cs, "gateway: server has redacted secrets in args; manage it in the agent's own config") {
		t.Fatalf("no skip note for the redacted server: %+v", cs)
	}
}

func TestRedactedServerKeepsUserEntry(t *testing.T) {
	f := newFixture(t)
	user := "[mcp_servers.gateway]\ncommand = \"user-gw\"\nargs = [\"--header\", \"Authorization: Bearer live\"]\n"
	cfg := f.put(".codex/config.toml", user)
	cs := mustPlan(t, "codex", redactedStore(f), f)
	for _, c := range cs {
		if c.Kind == KindConflict {
			t.Fatalf("a skipped server must not become a conflict: %s", c.Reason)
		}
		if c.Path == cfg && (c.Kind == KindUpdate) && !strings.Contains(string(c.New), `command = "user-gw"`) {
			t.Fatal("the user's gateway entry was changed")
		}
	}
	mustApply(t, cs, f.backup)
	if got := f.read(cfg); !strings.Contains(got, `command = "user-gw"`) || strings.Contains(got, "<redacted>") {
		t.Fatalf("user's gateway entry damaged:\n%s", got)
	}
}

func TestRedactedOwnedServerIsNotRemoved(t *testing.T) {
	f := newFixture(t)
	cfg := filepath.Join(f.home, ".codex", "config.toml")
	// bearcub wrote gateway while it was plain, so the ownership record lists it.
	plain := f.store()
	plain.MCP["gateway"] = canon.MCPServer{Name: "gateway", Transport: "stdio", Command: "gw"}
	plain.Profiles = allProfiles(plain)
	mustApply(t, mustPlan(t, "codex", plain, f), f.backup)
	if !strings.Contains(f.read(cfg), "[mcp_servers.gateway]") {
		t.Fatal("setup: gateway was not written")
	}

	// Now the same server comes back with redacted args. It must stay put.
	cs := mustPlan(t, "codex", redactedStore(f), f)
	if !findNote(cs, "gateway: server has redacted secrets in args") {
		t.Fatalf("no skip note: %+v", cs)
	}
	mustApply(t, cs, f.backup)
	got := f.read(cfg)
	if !strings.Contains(got, "[mcp_servers.gateway]") || !strings.Contains(got, `command = "gw"`) {
		t.Fatalf("owned redacted server was removed or rewritten:\n%s", got)
	}
}

func TestRedactedServerIsNotWrittenClaude(t *testing.T) {
	f := newFixture(t)
	mcp := f.put("project/.mcp.json", `{"mcpServers": {"gateway": {"command": "user-gw"}}}`)
	cs := mustPlan(t, "claude", redactedStore(f), f)
	for _, c := range cs {
		if c.Kind == KindConflict {
			t.Fatalf("skipped server became a conflict: %s", c.Reason)
		}
		if strings.Contains(string(c.New), "<redacted>") {
			t.Fatalf("plan would write <redacted> into %s", c.Path)
		}
	}
	if !findNote(cs, "gateway: server has redacted secrets in args") {
		t.Fatal("no skip note for claude")
	}
	mustApply(t, cs, f.backup)
	if got := f.read(mcp); !strings.Contains(got, "user-gw") {
		t.Fatalf(".mcp.json lost the user's gateway: %s", got)
	}
}

// A symlinked top-level agent directory is the normal dotfiles setup: it is
// the root, so writes through it are allowed.
func TestSymlinkedAgentRootIsAllowed(t *testing.T) {
	f := newFixture(t)
	dots := filepath.Join(filepath.Dir(f.home), "dotfiles", "claude")
	if err := os.MkdirAll(dots, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dots, filepath.Join(f.home, ".claude")); err != nil {
		t.Fatal(err)
	}
	s := f.store()
	cs := mustPlan(t, "claude", s, f)
	mustApply(t, cs, f.backup)
	if _, err := os.Stat(filepath.Join(dots, "CLAUDE.md")); err != nil {
		t.Fatalf("instructions not written through the symlinked root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dots, "skills", "review", "SKILL.md")); err != nil {
		t.Fatalf("skill not written through the symlinked root: %v", err)
	}
}

// A symlinked directory below the root is refused, and nothing is written.
func TestSymlinkedSkillParentRefused(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(filepath.Dir(f.home), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	if _, err := Plan("claude", f.store(), f.home, f.project); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("Plan through a symlinked skills dir: err = %v", err)
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatalf("something was written through the symlink: %d entries", len(entries))
	}
}

func TestSymlinkedStateDirRefused(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(filepath.Dir(f.home), "outside-state")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.root, canon.DirState)); err != nil {
		t.Fatal(err)
	}
	if _, err := Plan("codex", f.store(), f.home, f.project); err == nil {
		t.Fatal("Plan must refuse an ownership record written through a symlinked state dir")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatal("ownership record written through the symlink")
	}
}

func TestApplyRefusesSymlinkBelowRoot(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(filepath.Dir(f.home), "outside-apply")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(f.home, ".claude", "skills", "x", "SKILL.md")
	cs := []Change{{Agent: "claude", Path: target, Kind: KindCreate, New: []byte("x"),
		BackupRel: ".claude/skills/x/SKILL.md", Root: filepath.Join(f.home, ".claude")}}
	if _, err := Apply(cs, f.backup); err == nil {
		t.Fatal("Apply must refuse a write through a symlinked parent")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatal("write went through the symlink")
	}
}

func TestApplyRefusesChangeWithoutRoot(t *testing.T) {
	f := newFixture(t)
	target := filepath.Join(f.home, ".claude", "CLAUDE.md")
	cs := []Change{{Agent: "claude", Path: target, Kind: KindCreate, New: []byte("x"), BackupRel: ".claude/CLAUDE.md"}}
	if _, err := Apply(cs, f.backup); err == nil || f.exists(target) {
		t.Fatalf("Apply must refuse a write with no root: err=%v", err)
	}
}

func TestBackupRootSymlinkRefused(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(filepath.Dir(f.home), "outside-backup")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, f.backup); err != nil {
		t.Fatal(err)
	}
	cs := mustPlan(t, "codex", f.store(), f)
	if _, err := Apply(cs, f.backup); err == nil {
		t.Fatal("Apply must refuse a backup root that is a symlink")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatal("backup written through the symlink")
	}
	if f.exists(filepath.Join(f.home, ".codex", "AGENTS.md")) {
		t.Fatal("nothing should be written when the backup cannot be kept")
	}
}

// Plan does not trust a hand-built store: names and paths that escape the
// skill or MCP directories are refused before any change is made.
func TestPlanRejectsUnsafeNames(t *testing.T) {
	cases := map[string]func(*canon.Store){
		"skill name escapes": func(s *canon.Store) {
			s.Skills["../evil"] = canon.Skill{Name: "../evil", Files: map[string][]byte{"SKILL.md": []byte("x")}}
		},
		"absolute skill name": func(s *canon.Store) {
			s.Skills["/tmp/evil"] = canon.Skill{Name: "/tmp/evil", Files: map[string][]byte{"SKILL.md": []byte("x")}}
		},
		"file path escapes": func(s *canon.Store) {
			sk := s.Skills["review"]
			sk.Files = map[string][]byte{"SKILL.md": []byte("x"), "../../escape.txt": []byte("x")}
			s.Skills["review"] = sk
		},
		"file path has NUL": func(s *canon.Store) {
			sk := s.Skills["review"]
			sk.Files = map[string][]byte{"SKILL.md": []byte("x"), "a\x00b": []byte("x")}
			s.Skills["review"] = sk
		},
		"MCP name escapes": func(s *canon.Store) {
			s.MCP["../x"] = canon.MCPServer{Name: "../x", Transport: "stdio", Command: "c"}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			s := f.store()
			mutate(&s)
			s.Profiles = allProfiles(s)
			for _, agent := range []string{"claude", "codex"} {
				if _, err := Plan(agent, s, f.home, f.project); err == nil {
					t.Fatalf("Plan(%s) accepted %s", agent, name)
				}
			}
			if f.exists(filepath.Join(f.home, ".claude", "evil")) || f.exists(filepath.Join(f.home, ".claude", "escape.txt")) {
				t.Fatal("something was written")
			}
		})
	}
}

// A backup whose patch is missing refuses the whole restore before anything is
// written. The error names the file, and the manifest stays so the restore can
// be retried once the backup is back.
func TestRestoreRefusesWhenPatchMissing(t *testing.T) {
	f := newFixture(t)
	claudeMD := f.put(".claude/CLAUDE.md", "claude original\n")
	agentsMD := f.put(".codex/AGENTS.md", "codex original\n")
	s := f.store()
	cs := append(mustPlan(t, "claude", s, f), mustPlan(t, "codex", s, f)...)
	mustApply(t, cs, f.backup)
	ts := onlyBackup(t, f)
	claudeAfter := f.read(claudeMD)
	agentsAfter := f.read(agentsMD)

	// Delete the patch of CLAUDE.md.
	var removed bool
	err := filepath.Walk(filepath.Join(f.backup, ts), func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && filepath.Base(p) == "CLAUDE.md"+patchSuffix {
			removed = true
			return os.Remove(p)
		}
		return err
	})
	if err != nil || !removed {
		t.Fatalf("could not remove the CLAUDE.md patch: %v", err)
	}

	err = Restore(f.backup, ts)
	if err == nil {
		t.Fatal("Restore must report the missing patch")
	}
	if !strings.Contains(err.Error(), claudeMD) {
		t.Fatalf("error does not name the failed path %s: %v", claudeMD, err)
	}
	if f.read(claudeMD) != claudeAfter || f.read(agentsMD) != agentsAfter {
		t.Fatal("a refused restore must write nothing")
	}
	if _, err := os.Stat(filepath.Join(f.backup, ts, manifestName)); err != nil {
		t.Fatalf("manifest must stay so the restore can be retried: %v", err)
	}
}
