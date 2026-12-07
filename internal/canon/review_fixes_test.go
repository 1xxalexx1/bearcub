package canon

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fakeSecret = "sk-ant-api03-FAKEFAKEFAKEFAKEFAKE1234"

func modeOf(t *testing.T, p string) fs.FileMode {
	t.Helper()
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// Item 6: files are 0600 and directories 0700.
func TestSavePrivateModes(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bearcub")
	s := newStore(root)
	s.Prompts["base"] = "Be terse.\n"
	s.Skills["review"] = Skill{Name: "review", Files: map[string][]byte{FileSkill: []byte("---\nname: review\n---\n")}}
	s.Profiles["claude"] = Profile{Prompts: []string{"base"}}
	if err := s.Save(root, SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"prompts/base.md", "skills/review/SKILL.md", "profiles/claude.toml"} {
		if got := modeOf(t, filepath.Join(root, p)); got != 0o600 {
			t.Errorf("%s mode %o, want 600", p, got)
		}
	}
	for _, d := range []string{"prompts", "skills", "skills/review", "profiles"} {
		if got := modeOf(t, filepath.Join(root, d)); got != 0o700 {
			t.Errorf("%s dir mode %o, want 700", d, got)
		}
	}
}

// Item 6: an existing 0644 file is tightened on its next write, by Save and
// by SetInProfile.
func TestExistingFilesTightenOnWrite(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bearcub")
	s := newStore(root)
	s.Prompts["base"] = "one\n"
	s.Profiles["claude"] = Profile{Prompts: []string{"base"}}
	if err := s.Save(root, SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	loose := filepath.Join(root, "prompts", "base.md")
	profile := filepath.Join(root, "profiles", "claude.toml")
	for _, p := range []string{loose, profile} {
		if err := os.Chmod(p, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s.Prompts["base"] = "two\n"
	if err := s.Save(root, SaveOptions{Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	if got := modeOf(t, loose); got != 0o600 {
		t.Fatalf("Save kept mode %o on overwrite", got)
	}
	if err := SetInProfile(root, "claude", KindPrompts, "base", false); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(profile, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetInProfile(root, "claude", KindPrompts, "base", true); err != nil {
		t.Fatal(err)
	}
	if got := modeOf(t, profile); got != 0o600 {
		t.Fatalf("SetInProfile kept mode %o", got)
	}
}

// Item 4: an overwrite copies each replaced file to backups/import-<ts>/
// before writing, and the copy keeps the old bytes, privately.
func TestOverwriteBacksUpReplacedFiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bearcub")
	s := newStore(root)
	s.Prompts["base"] = "from the first save\n"
	if err := s.Save(root, SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	edited := filepath.Join(root, "prompts", "base.md")
	if err := os.WriteFile(edited, []byte("the user edited this\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s.Prompts["base"] = "from the import\n"
	if err := s.Save(root, SaveOptions{Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(edited); string(got) != "from the import\n" {
		t.Fatalf("file not replaced: %q", got)
	}
	dirs, _ := filepath.Glob(filepath.Join(root, "backups", "import-*"))
	if len(dirs) != 1 {
		t.Fatalf("want one import backup dir, got %v", dirs)
	}
	copyPath := filepath.Join(dirs[0], "prompts", "base.md")
	got, err := os.ReadFile(copyPath)
	if err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if string(got) != "the user edited this\n" {
		t.Fatalf("backup has wrong bytes: %q", got)
	}
	if m := modeOf(t, copyPath); m != 0o600 {
		t.Fatalf("backup mode %o, want 600", m)
	}
	if m := modeOf(t, filepath.Join(dirs[0], "prompts")); m != 0o700 {
		t.Fatalf("backup dir mode %o, want 700", m)
	}
}

// Item 4: a store file with secret-shaped text stops the overwrite before any
// copy or write, and the error does not print the secret.
func TestOverwriteRefusesSecretInStoreFile(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bearcub")
	s := newStore(root)
	s.Prompts["base"] = "clean\n"
	if err := s.Save(root, SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	hand := filepath.Join(root, "prompts", "base.md")
	secret := "line one\nkey: " + fakeSecret + "\n"
	if err := os.WriteFile(hand, []byte(secret), 0o644); err != nil {
		t.Fatal(err)
	}

	s.Prompts["base"] = "from the import\n"
	err := s.Save(root, SaveOptions{Overwrite: true})
	if err == nil {
		t.Fatal("overwrite accepted a secret in a store file")
	}
	if !strings.Contains(err.Error(), "prompts/base.md") || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("error lacks file and line: %v", err)
	}
	if strings.Contains(err.Error(), "FAKEFAKE") {
		t.Fatalf("error prints the secret: %v", err)
	}
	if got, _ := os.ReadFile(hand); string(got) != secret {
		t.Fatal("file was overwritten")
	}
	if _, err := os.Stat(filepath.Join(root, "backups")); !os.IsNotExist(err) {
		t.Fatal("a backup was made of a secret-bearing file")
	}
}

// Item 4: Import with overwrite reports each backed-up file as a notice.
func TestImportOverwriteReportsBackups(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	root := filepath.Join(t.TempDir(), "bearcub")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", "CLAUDE.md"), []byte("Be terse.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := Import(context.Background(), home, project, []string{"claude"}, root, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Prompts) == 0 {
		t.Fatal("import made no prompt")
	}
	for name := range st.Prompts {
		p := filepath.Join(root, "prompts", name+".md")
		if err := os.WriteFile(p, []byte("hand edit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st, err = Import(context.Background(), home, project, []string{"claude"}, root, true)
	if err != nil {
		t.Fatal(err)
	}
	var notices []string
	for _, w := range st.Warnings {
		if strings.HasPrefix(w.Message, "backed up prompts/") {
			notices = append(notices, w.Message)
		}
	}
	if len(notices) == 0 {
		t.Fatalf("no backup notice in warnings: %+v", st.Warnings)
	}
}
