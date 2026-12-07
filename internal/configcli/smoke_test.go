package configcli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSmokeRealHome runs import, plan and drift against the real home, with
// the canonical store in a temp dir. It never runs apply or restore, and the
// plan path writes nothing. Only summary lines are logged: counts, change
// kinds and file paths, never diff contents.
//
//	BEARCUB_CLI_SMOKE=1 go test -count=1 -run TestSmokeRealHome -v ./internal/configcli/
func TestSmokeRealHome(t *testing.T) {
	if os.Getenv("BEARCUB_CLI_SMOKE") != "1" {
		t.Skip("set BEARCUB_CLI_SMOKE=1 to run against the real home")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repo, err := filepath.Abs(filepath.Join(cwd, "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	canonRoot := filepath.Join(t.TempDir(), "bearcub")

	run := func(args ...string) (int, string) {
		var out, errb bytes.Buffer
		env := Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb,
			Home: home, ProjectDir: repo, CanonRoot: canonRoot}
		code := Run(context.Background(), args, env)
		return code, out.String() + errb.String()
	}

	before := realFingerprint(t, home)
	code, out := run("import", "--yes")
	t.Logf("import: exit %d", code)
	for _, l := range strings.Split(out, "\n") {
		t.Log(l)
	}
	if code != 0 {
		t.Fatalf("import failed")
	}

	code, out = run("plan")
	t.Logf("plan: exit %d (0 no changes, 2 changes pending, 1 error)", code)
	counts := map[string]int{}
	for _, l := range strings.Split(out, "\n") {
		// Change headers and notes only. Diff bodies are dropped, and
		// conflicts are counted rather than listed (there can be hundreds).
		switch {
		case strings.Contains(l, "# conflict:"):
			counts["conflict"]++
			t.Log(l)
		case strings.HasPrefix(l, "[") && (strings.Contains(l, "] create:") || strings.Contains(l, "] update:") || strings.Contains(l, "] delete:")):
			counts[strings.Fields(strings.SplitN(l, "] ", 2)[1])[0][:len("create")]]++
			t.Log(l)
		case strings.HasPrefix(l, "[") && strings.Contains(l, "note:"):
			counts["note"]++
			t.Log(l)
		case strings.HasPrefix(l, "No changes") || strings.Contains(l, " change(s)") || strings.Contains(l, "conflict(s)") || strings.HasPrefix(l, "bearcub config:"):
			t.Log(l)
		}
	}
	t.Logf("plan counts: create=%d update=%d delete=%d conflict=%d note=%d",
		counts["create"], counts["update"], counts["delete"], counts["conflict"], counts["note"])

	code, out = run("drift")
	t.Logf("drift: exit %d", code)
	for _, l := range strings.Split(out, "\n") {
		if l != "" {
			t.Log(l)
		}
	}
	if after := realFingerprint(t, home); after != before {
		t.Fatalf("real home changed during smoke run")
	}
}

// realFingerprint hashes the instruction files and counts skill entries, so the
// smoke run can show that it changed nothing on the real home.
func realFingerprint(t *testing.T, home string) string {
	t.Helper()
	var b strings.Builder
	for _, rel := range []string{".claude/CLAUDE.md", ".codex/AGENTS.md", ".vibe/AGENTS.md", ".hermes/SOUL.md", ".codex/config.toml"} {
		data, err := os.ReadFile(filepath.Join(home, rel))
		if err != nil {
			fmt.Fprintf(&b, "%s:absent;", rel)
			continue
		}
		fmt.Fprintf(&b, "%s:%x;", rel, sha256.Sum256(data))
	}
	entries, _ := os.ReadDir(filepath.Join(home, ".claude", "skills"))
	fmt.Fprintf(&b, "claude-skills:%d;", len(entries))
	return b.String()
}
