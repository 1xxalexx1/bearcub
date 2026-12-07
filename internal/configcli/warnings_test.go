package configcli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// danglingHermes builds a Hermes skills folder with n symlinks whose targets
// are missing (the links from another machine), and a config.yaml that does
// not parse.
func danglingHermes(t *testing.T, n int) *harness {
	t.Helper()
	h := newHarness(t)
	skills := h.abs("home/.hermes/skills")
	if err := os.MkdirAll(skills, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("dangling-%02d", i)
		if err := os.Symlink("/Users/elsewhere/.hermes/skills/"+name, filepath.Join(skills, name)); err != nil {
			t.Fatal(err)
		}
	}
	h.put("home/.hermes/config.yaml", "mcp_servers: [unclosed\n")
	return h
}

// normalize replaces the per-test temp dirs, so output can be compared.
func (h *harness) normalize(out string) string {
	return strings.ReplaceAll(out, filepath.Dir(h.home), "<base>")
}

// TestImportGroupsDanglingLinksAndKeepsParseError is the CLI golden: ten
// dangling links and one parse error. The parse error sorts first (errors
// before notes); the links fold into one line that names three of them.
func TestImportGroupsDanglingLinksAndKeepsParseError(t *testing.T) {
	h := danglingHermes(t, 10)
	code, out := h.run("", false, "import", "--yes", "--agents", "hermes")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	// The warnings block is shown before the save; compare that block.
	got := h.normalize(out)
	start, end := strings.Index(got, "Warnings:\n"), strings.Index(got, "Saving (--yes).")
	if start < 0 || end < start {
		t.Fatalf("no warnings block before the save:\n%s", got)
	}
	block := got[start:end]
	want := `Warnings:
  - hermes: <base>/home/.hermes/config.yaml: malformed YAML, MCP servers not imported
  - hermes: 10 symlinks skipped (dangling: 10) — e.g. dangling-00, dangling-01, dangling-02; run with --verbose to list all
`
	if block != want {
		t.Fatalf("golden mismatch\n--- got ---\n%s\n--- want ---\n%s", block, want)
	}
	if !strings.Contains(got, "Imported into <base>/bearcub\n  hermes  0 instruction(s)") {
		t.Fatalf("no import report after the save:\n%s", got)
	}
}

func TestImportVerboseListsEveryLink(t *testing.T) {
	h := danglingHermes(t, 10)
	code, out := h.run("", false, "import", "--yes", "--agents", "hermes", "--verbose")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if n := strings.Count(out, "dangling symlink (target missing), skipped"); n != 10 {
		t.Fatalf("verbose listed %d dangling links, want 10:\n%s", n, out)
	}
	if strings.Contains(out, "e.g.") {
		t.Fatalf("verbose still grouped:\n%s", out)
	}
	if !strings.Contains(out, "malformed YAML") {
		t.Fatalf("parse error missing:\n%s", out)
	}
}

// Import-time warnings are not saved in the store, so show cannot list them.
// Only warnings found while loading the store are shown.
func TestShowDoesNotRepeatImportWarnings(t *testing.T) {
	h := danglingHermes(t, 10)
	h.mustRun("", false, "import", "--yes", "--agents", "hermes")
	out := h.mustRun("", false, "show")
	if strings.Contains(out, "Warnings:") {
		t.Fatalf("show printed import-time warnings it cannot have:\n%s", out)
	}
	if code, out := h.run("", false, "show", "--verbose"); code != 0 {
		t.Fatalf("show --verbose exit %d:\n%s", code, out)
	}
}
