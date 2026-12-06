package canon

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// seedStore writes a small store under t.TempDir() and returns its root.
func seedStore(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	s := newStore(root)
	s.Prompts["base"] = "be brief\n"
	s.Skills["alpha"] = Skill{Name: "alpha", Files: map[string][]byte{FileSkill: []byte("a")}}
	s.Skills["beta"] = Skill{Name: "beta", Files: map[string][]byte{FileSkill: []byte("b")}}
	s.MCP["fs"] = MCPServer{Name: "fs", Transport: "stdio", Command: "npx"}
	s.Profiles["claude"] = Profile{Prompts: []string{"base"}}
	if err := s.Save(root, SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	return root
}

// TestSetInProfileAbsentKeyMeansNothing: an absent key is nothing of that kind,
// so the first include writes a list with just that name.
func TestSetInProfileAbsentKeyMeansNothing(t *testing.T) {
	root := seedStore(t)
	if err := SetInProfile(root, "claude", KindSkills, "alpha", true); err != nil {
		t.Fatal(err)
	}
	s, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Profiles["claude"].Skills; !reflect.DeepEqual(got, []string{"alpha"}) {
		t.Fatalf("skills = %v, want [alpha]", got)
	}
	if got := s.Profiles["claude"].Prompts; !reflect.DeepEqual(got, []string{"base"}) {
		t.Fatalf("prompts changed to %v", got)
	}
	if err := SetInProfile(root, "claude", KindSkills, "beta", true); err != nil {
		t.Fatal(err)
	}
	if err := SetInProfile(root, "claude", KindSkills, "alpha", false); err != nil {
		t.Fatal(err)
	}
	s, _ = Load(root)
	if got := s.Profiles["claude"].Skills; !reflect.DeepEqual(got, []string{"beta"}) {
		t.Fatalf("skills after toggles = %v, want [beta]", got)
	}
}

func TestSetInProfileNewAgentAndUnknownName(t *testing.T) {
	root := seedStore(t)
	if err := SetInProfile(root, "vibe", KindMCP, "fs", false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, DirProfiles, "vibe.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "mcp = []") {
		t.Fatalf("vibe profile:\n%s", data)
	}
	if err := SetInProfile(root, "vibe", KindSkills, "missing", true); err == nil {
		t.Fatal("unknown skill name was accepted")
	}
	if err := SetInProfile(root, "../evil", KindSkills, "alpha", true); err == nil {
		t.Fatal("bad agent name was accepted")
	}
}
