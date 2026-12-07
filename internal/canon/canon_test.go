package canon

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/agentconfig"
)

func sampleStore(root string) Store {
	return Store{
		Root:    root,
		Prompts: map[string]string{"base": "Be terse.\n\n", "style": "Use Go idioms.\n", "extra": "Unused by codex.\n"},
		Skills: map[string]Skill{
			"review": {Name: "review", Files: map[string][]byte{
				FileSkill:        []byte("---\nname: review\n---\nBody\n"),
				"scripts/run.sh": []byte("echo hi\n"),
			}},
		},
		MCP: map[string]MCPServer{
			"files": {Name: "files", Transport: "stdio", Command: "npx", Args: []string{"-y", "fs"}, EnvKeys: []string{"FS_ROOT"}, Scope: ScopeUser},
			"web":   {Name: "web", Transport: "http", URL: "https://example.test/mcp", Scope: ScopeUser},
		},
		Profiles: map[string]Profile{
			"codex": {Prompts: []string{"style", "base"}, Skills: []string{}, MCP: []string{"web"}},
		},
	}
}

// TestResolveMissingProfileIsNothing: a missing profile gives nothing for
// every kind. It must not widen to "everything" (that let a project's server
// reach an agent that had no profile of its own).
func TestResolveMissingProfileIsNothing(t *testing.T) {
	s := sampleStore("")
	delete(s.Profiles, "codex")
	r, err := s.Resolve("codex")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.PromptNames) != 0 || r.Instructions != "" || len(r.Skills) != 0 || len(r.MCP) != 0 {
		t.Fatalf("missing profile resolved to something: %+v", r)
	}
}

// TestResolveMissingKeyIsNothingOfThatKind: a profile without an mcp key gets
// its prompts and skills and no MCP servers.
func TestResolveMissingKeyIsNothingOfThatKind(t *testing.T) {
	s := sampleStore("")
	s.Profiles["claude"] = Profile{Prompts: []string{"base"}, Skills: []string{"review"}}
	r, err := s.Resolve("claude")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.PromptNames, []string{"base"}) || len(r.Skills) != 1 || len(r.MCP) != 0 {
		t.Fatalf("prompts %v skills %d mcp %d", r.PromptNames, len(r.Skills), len(r.MCP))
	}
}

func TestResolveRespectsListedOrderAndEmptyLists(t *testing.T) {
	s := sampleStore("")
	r, err := s.Resolve("codex")
	if err != nil {
		t.Fatal(err)
	}
	if want := "Use Go idioms.\n\nBe terse.\n"; r.Instructions != want {
		t.Fatalf("instructions %q want %q", r.Instructions, want)
	}
	if len(r.Skills) != 0 {
		t.Fatalf("empty skills list should give none, got %d", len(r.Skills))
	}
	if len(r.MCP) != 1 || r.MCP[0].Name != "web" {
		t.Fatalf("mcp: %+v", r.MCP)
	}
}

func TestResolveUnknownNameIsAnError(t *testing.T) {
	s := sampleStore("")
	s.Profiles["codex"] = Profile{Prompts: []string{"nope"}}
	if _, err := s.Resolve("codex"); err == nil {
		t.Fatal("unknown prompt should be an error")
	}
	s.Profiles["codex"] = Profile{MCP: []string{"missing"}}
	if _, err := s.Resolve("codex"); err == nil {
		t.Fatal("unknown MCP server should be an error")
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bearcub")
	s := sampleStore(root)
	if err := s.Save(root, SaveOptions{}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(root)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !reflect.DeepEqual(got.Prompts, s.Prompts) {
		t.Fatalf("prompts differ: %#v", got.Prompts)
	}
	if !reflect.DeepEqual(got.Skills, s.Skills) {
		t.Fatalf("skills differ: %#v", got.Skills)
	}
	if !reflect.DeepEqual(got.MCP, s.MCP) {
		t.Fatalf("mcp differ:\n%#v\nwant\n%#v", got.MCP, s.MCP)
	}
	if !reflect.DeepEqual(got.Profiles["codex"], s.Profiles["codex"]) {
		t.Fatalf("profile differ: %#v", got.Profiles["codex"])
	}
	if _, ok := got.Profiles["claude"]; ok {
		t.Fatal("no profile was saved for claude")
	}
}

func TestSaveRefusesOverwriteUnlessAsked(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bearcub")
	s := sampleStore(root)
	if err := s.Save(root, SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(root, DirPrompts, "base.md"))

	s.Prompts["base"] = "changed\n"
	if err := s.Save(root, SaveOptions{}); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Fatalf("expected refusal, got %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, DirPrompts, "base.md")); string(got) != string(before) {
		t.Fatal("refused save still wrote a file")
	}
	if err := s.Save(root, SaveOptions{Overwrite: true}); err != nil {
		t.Fatalf("Overwrite save: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, DirPrompts, "base.md")); string(got) != "changed\n" {
		t.Fatalf("overwrite did not replace: %q", got)
	}
}

func TestSaveRefusesPartialWriteOnConflict(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bearcub")
	s := sampleStore(root)
	// A file deep in the set already exists: nothing else may be written.
	if err := os.MkdirAll(filepath.Join(root, DirProfiles), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, DirProfiles, "codex.toml"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(root, SaveOptions{}); err == nil {
		t.Fatal("expected refusal")
	}
	if _, err := os.Stat(filepath.Join(root, DirPrompts)); !os.IsNotExist(err) {
		t.Fatal("prompts were written despite a refused save")
	}
}

func TestLoadMissingRootIsEmpty(t *testing.T) {
	s, err := Load(filepath.Join(t.TempDir(), "absent"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(s.Prompts)+len(s.Skills)+len(s.MCP)+len(s.Profiles) != 0 {
		t.Fatal("expected an empty store")
	}
}

func TestLoadRejectsMalformedMCPAndBadNames(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, FileMCP), []byte("[servers.x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err == nil {
		t.Fatal("malformed mcp.toml must be an error")
	}

	root2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(root2, FileMCP), []byte("[servers.\"bad.name\"]\ncommand = \"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root2); err == nil {
		t.Fatal("dotted MCP name must be refused")
	}
}

func TestLoadSkipsSkillWithoutSKILLMD(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, DirSkills, "empty")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Skills["empty"]; ok {
		t.Fatal("skill without SKILL.md should be skipped")
	}
	if len(s.Warnings) == 0 {
		t.Fatal("expected a warning")
	}
}

func TestValidateRejectsTraversalInSkillFiles(t *testing.T) {
	s := Store{Skills: map[string]Skill{"ok": {Name: "ok", Files: map[string][]byte{
		FileSkill: []byte("x"), "../escape": []byte("y"),
	}}}}
	if err := s.Validate(); err == nil {
		t.Fatal("path traversal in skill files must be refused")
	}
}

func TestFromSnapshotsImportsAndRenames(t *testing.T) {
	snaps := []agentconfig.Snapshot{
		{
			Agent: "claude",
			Instructions: []agentconfig.Instruction{
				{Path: "/h/.claude/CLAUDE.md", Scope: agentconfig.ScopeUser,
					Content: "mine\n" + BlockBegin + "\nold bearcub text\n" + BlockEnd + "\n"},
				{Path: "/p/CLAUDE.md", Scope: agentconfig.ScopeProject, Content: "repo rules\n"},
			},
			Skills: []agentconfig.Skill{
				{Name: "review", Content: "---\nname: review\n---\nA\n"},
			},
			MCP: []agentconfig.MCPServer{
				{Name: "files", Transport: "stdio", Command: "npx", Args: []string{"-y", "fs"}, EnvKeys: []string{"FS_ROOT"}, Source: "/p/.mcp.json"},
			},
			Warnings: []agentconfig.Warning{{Kind: agentconfig.WarnNotImported, Message: "user-scope Claude MCP servers not imported"}},
		},
		{
			Agent: "codex",
			Skills: []agentconfig.Skill{
				{Name: "review", Content: "---\nname: review\n---\nDIFFERENT\n"},
			},
			MCP: []agentconfig.MCPServer{
				{Name: "files", Transport: "stdio", Command: "uvx", Source: "/h/.codex/config.toml"},
			},
		},
	}
	s := FromSnapshots(snaps)

	if got := s.Prompts["claude-instructions"]; got != "mine\n" {
		t.Fatalf("instructions not stripped of old block: %q", got)
	}
	if _, ok := s.Prompts["claude-instructions"]; !ok || len(s.Prompts) != 1 {
		t.Fatalf("project-scope instructions must not be imported: %v", s.Prompts)
	}
	if _, ok := s.Skills["review"]; !ok {
		t.Fatal("first review skill should keep its name")
	}
	if _, ok := s.Skills["codex-review"]; !ok {
		t.Fatalf("differing skill should be renamed: %v", keys(s.Skills))
	}
	if s.MCP["files"].Command != "npx" || s.MCP["codex-files"].Command != "uvx" {
		t.Fatalf("mcp rename wrong: %+v", s.MCP)
	}
	if !reflect.DeepEqual(s.Profiles["claude"].Skills, []string{"review"}) {
		t.Fatalf("claude profile skills: %v", s.Profiles["claude"].Skills)
	}
	if !reflect.DeepEqual(s.Profiles["codex"].Skills, []string{"codex-review"}) {
		t.Fatalf("codex profile skills: %v", s.Profiles["codex"].Skills)
	}
	if s.Profiles["codex"].Prompts == nil || len(s.Profiles["codex"].Prompts) != 0 {
		t.Fatal("imported profile should list an explicit empty prompts array")
	}
	if len(s.Warnings) < 2 {
		t.Fatalf("expected warnings for project scope and renames, got %v", s.Warnings)
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("imported store invalid: %v", err)
	}
}

func TestFindBlockRules(t *testing.T) {
	if _, _, found, err := FindBlock("plain text\n"); found || err != nil {
		t.Fatalf("no markers: found=%v err=%v", found, err)
	}
	start, end, found, err := FindBlock("a\n" + BlockBegin + "\nb\n" + BlockEnd + "\nc")
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if got := "a\n" + BlockBegin + "\nb\n" + BlockEnd + "\nc"; got[start:end] != BlockBegin+"\nb\n"+BlockEnd+"\n" {
		t.Fatalf("bad span: %q", got[start:end])
	}
	if _, _, _, err := FindBlock(BlockEnd + "\n" + BlockBegin + "\n"); err == nil {
		t.Fatal("end before begin must be an error")
	}
	if _, _, _, err := FindBlock(BlockBegin + "\n" + BlockBegin + "\n" + BlockEnd + "\n"); err == nil {
		t.Fatal("repeated begin must be an error")
	}
	if got := StripBlock("x\n" + BlockBegin + "\ny\n" + BlockEnd + "\nz\n"); got != "x\nz\n" {
		t.Fatalf("StripBlock: %q", got)
	}
}

func TestWriteFileAtomicSetsMode(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f.txt")
	if err := WriteFileAtomic(p, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v err %v", info.Mode().Perm(), err)
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	if len(entries) != 1 {
		t.Fatalf("temp file left behind: %d entries", len(entries))
	}
}

func keys[V any](m map[string]V) []string { return sortedKeys(m) }
