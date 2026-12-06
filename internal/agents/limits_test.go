package agents

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A config.toml over 1 MiB is refused with a clear error and no entries.
func TestLoadCustomRefusesHugeFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(strings.Repeat("#", 1<<20+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	specs, err := LoadCustom(path, "/home/x")
	if err == nil || !strings.Contains(err.Error(), "1 MiB") || specs != nil {
		t.Fatalf("LoadCustom = %v, %v; want a 1 MiB refusal and no specs", specs, err)
	}
}

// A file of exactly 1 MiB is still read.
func TestLoadCustomReadsFileAtLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(strings.Repeat("#", 1<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCustom(path, "/home/x"); err != nil {
		t.Fatalf("LoadCustom at the limit: %v", err)
	}
}

// Validation problems are capped at 20 entries, then "… and N more".
func TestParseCustomCapsProblemText(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 40; i++ {
		b.WriteString("[[agent]]\nbinary = \"x\"\n") // no name: one problem each
	}
	_, err := ParseCustom(b.String(), "/home/x")
	if err == nil {
		t.Fatal("no error for 40 invalid entries")
	}
	msg := err.Error()
	if n := strings.Count(msg, "[[agent]] #"); n != 20 {
		t.Fatalf("problems named = %d, want 20:\n%s", n, msg)
	}
	if !strings.HasSuffix(msg, "; … and 20 more") {
		t.Fatalf("no summary at the end: %q", msg[len(msg)-40:])
	}
	if strings.Contains(err.Error(), "binary") {
		t.Fatal("error text echoes config")
	}
}
