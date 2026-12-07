package canon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A review repro: a CLAUDE.md with a real-shaped key line. The import must not
// store the key, and must not write it to the canonical root.
const reviewKey = "sk-proj-FAKEFAKEFAKEFAKEFAKE1234"

func TestImportNeverStoresSecretInstruction(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "bearcub")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "Be terse.\nUse " + reviewKey + " for the API.\n"
	if err := os.WriteFile(filepath.Join(home, ".claude", "CLAUDE.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := Import(context.Background(), home, "", []string{"claude"}, root, false)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	for name, p := range store.Prompts {
		if strings.Contains(p, reviewKey) {
			t.Fatalf("prompt %s holds the key", name)
		}
	}
	var warned bool
	for _, w := range store.Warnings {
		if strings.Contains(w.Message, reviewKey) || strings.Contains(w.Subject, reviewKey) {
			t.Fatalf("warning repeats the key: %q", w.Message)
		}
		if strings.Contains(w.Message, "CLAUDE.md") && strings.Contains(w.Message, "line 2") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("no warning naming CLAUDE.md and line 2: %+v", store.Warnings)
	}
	err = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		if data, _ := os.ReadFile(p); strings.Contains(string(data), reviewKey) {
			t.Errorf("key written to %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Save refuses a NEW store file with a secret, before any write. Previously
// only files that already existed were checked.
func TestSaveRefusesNewSecretFile(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bearcub")
	s := Store{Root: root, Prompts: map[string]string{"notes": "Use " + reviewKey + " here.\n"}}
	err := s.Save(root, SaveOptions{})
	if err == nil {
		t.Fatal("Save wrote a new file holding a secret")
	}
	if strings.Contains(err.Error(), reviewKey) {
		t.Fatalf("error repeats the secret: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "prompts", "notes.md")); statErr == nil {
		t.Fatal("secret file exists after refused Save")
	}
}
