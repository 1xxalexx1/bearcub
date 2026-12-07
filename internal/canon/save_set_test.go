package canon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Item 6: Save writes the store as a set. A failure part-way through the
// renames removes the temp files and puts back every file already renamed.
func TestSaveRollsBackWhenRenameFails(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bearcub")
	prompts := filepath.Join(root, "prompts")
	if err := os.MkdirAll(prompts, 0o700); err != nil {
		t.Fatal(err)
	}
	a := filepath.Join(prompts, "a.md")
	if err := os.WriteFile(a, []byte("old a\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Names are renamed in sorted order: prompts/a.md first, then prompts/b.md.
	orig := renameFile
	defer func() { renameFile = orig }()
	calls := 0
	renameFile = func(oldpath, newpath string) error {
		calls++
		if calls == 2 {
			return errors.New("injected rename failure")
		}
		return orig(oldpath, newpath)
	}

	s := Store{Root: root, Prompts: map[string]string{"a": "new a\n", "b": "new b\n"}}
	err := s.Save(root, SaveOptions{Overwrite: true})
	if err == nil || !strings.Contains(err.Error(), "injected rename failure") {
		t.Fatalf("Save error = %v, want the injected failure", err)
	}
	if got, _ := os.ReadFile(a); string(got) != "old a\n" {
		t.Fatalf("a.md not rolled back: %q", got)
	}
	if _, statErr := os.Stat(filepath.Join(prompts, "b.md")); statErr == nil {
		t.Fatal("b.md exists after a failed Save")
	}
	entries, _ := os.ReadDir(prompts)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".bearcub-tmp-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

// A successful Save leaves no temp files and writes every file.
func TestSaveAsSetSucceeds(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bearcub")
	s := Store{Root: root, Prompts: map[string]string{"a": "one\n", "b": "two\n"}}
	if err := s.Save(root, SaveOptions{}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	for name, want := range map[string]string{"a": "one\n", "b": "two\n"} {
		got, err := os.ReadFile(filepath.Join(root, "prompts", name+".md"))
		if err != nil || string(got) != want {
			t.Fatalf("%s: got %q, %v", name, got, err)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(root, "prompts"))
	if len(entries) != 2 {
		t.Fatalf("unexpected entries: %v", entries)
	}
}
