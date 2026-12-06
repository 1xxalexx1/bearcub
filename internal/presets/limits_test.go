package presets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// presets.toml over 1 MiB is refused with a clear error, not parsed.
func TestLoadRefusesHugePresetsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "presets.toml")
	if err := os.WriteFile(path, []byte(strings.Repeat("#", 1<<20+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "1 MiB") || list != nil {
		t.Fatalf("Load = %v, %v; want a 1 MiB refusal", list, err)
	}
}

// A file of exactly 1 MiB is still read.
func TestLoadReadsPresetsFileAtLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "presets.toml")
	if err := os.WriteFile(path, []byte(strings.Repeat("#", 1<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("Load at the limit: %v", err)
	}
}
