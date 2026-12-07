package configcli

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const secretEnvValue = "SUPERSECRET-VALUE-123"

// harness owns one fake HOME, project and canonical root, all under
// t.TempDir(), and runs commands against them.
type harness struct {
	t       *testing.T
	home    string
	project string
	canon   string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	base := t.TempDir()
	h := &harness{
		t:       t,
		home:    filepath.Join(base, "home"),
		project: filepath.Join(base, "project"),
		canon:   filepath.Join(base, "bearcub"),
	}
	for _, d := range []string{h.home, h.project} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h.put("home/.claude/CLAUDE.md", "# My rules\nBe terse.\n")
	h.put("home/.claude/skills/review/SKILL.md", "---\nname: review\ndescription: Review code\n---\nReview carefully.\n")
	h.put("home/.codex/AGENTS.md", "Codex rules.\n")
	h.put("home/.codex/config.toml", "model = \"gpt-x\"\n\n[mcp_servers.files]\ncommand = \"npx\"\nargs = [\"-y\", \"fs-server\"]\nenv = { FS_ROOT = \""+secretEnvValue+"\" }\n")
	h.put("home/.vibe/AGENTS.md", "Vibe rules.\n")
	return h
}

// put writes a file relative to the fixture's base (the parent of home, project
// and canon). The first path element is "home", "project" or "bearcub".
func (h *harness) put(rel, content string) {
	h.t.Helper()
	p := h.abs(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) abs(rel string) string {
	parts := strings.SplitN(rel, "/", 2)
	switch parts[0] {
	case "home":
		return filepath.Join(h.home, parts[1])
	case "project":
		return filepath.Join(h.project, parts[1])
	case "bearcub":
		return filepath.Join(h.canon, parts[1])
	}
	h.t.Fatalf("bad fixture path %q", rel)
	return ""
}

func (h *harness) env(stdin string, tty bool) (Env, *bytes.Buffer, *bytes.Buffer) {
	var out, errb bytes.Buffer
	return Env{
		Stdin:      strings.NewReader(stdin),
		Stdout:     &out,
		Stderr:     &errb,
		Home:       h.home,
		ProjectDir: h.project,
		CanonRoot:  h.canon,
		Now:        time.Now,
		IsTTY:      tty,
	}, &out, &errb
}

// run executes a command and returns its exit code and combined output.
func (h *harness) run(stdin string, tty bool, args ...string) (int, string) {
	h.t.Helper()
	env, out, errb := h.env(stdin, tty)
	code := Run(context.Background(), args, env)
	return code, out.String() + errb.String()
}

func (h *harness) mustRun(stdin string, tty bool, args ...string) string {
	h.t.Helper()
	code, out := h.run(stdin, tty, args...)
	if code != 0 {
		h.t.Fatalf("bearcub config %s: exit %d\n%s", strings.Join(args, " "), code, out)
	}
	return out
}

// tree maps every file under home to its bytes, so a test can prove that
// nothing changed (or that everything came back).
func (h *harness) tree(root string) map[string]string {
	h.t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		out[rel] = string(b)
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		h.t.Fatal(err)
	}
	return out
}

func (h *harness) backupsDir() string { return filepath.Join(h.canon, "backups") }

func assertSameTree(t *testing.T, want, got map[string]string) {
	t.Helper()
	for k, v := range want {
		g, ok := got[k]
		if !ok {
			t.Errorf("file %s is missing", k)
			continue
		}
		if g != v {
			t.Errorf("file %s differs from the original", k)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("file %s was created and not removed", k)
		}
	}
}

func TestUnknownCommandAndHelp(t *testing.T) {
	h := newHarness(t)
	if code, out := h.run("", false, "help"); code != 0 || !strings.Contains(out, "usage: bearcub config") {
		t.Fatalf("help: exit %d\n%s", code, out)
	}
	if code, _ := h.run("", false, "frobnicate"); code != 1 {
		t.Fatalf("unknown command: want exit 1, got %d", code)
	}
	if code, _ := h.run("", false, "plan", "emacs"); code != 1 {
		t.Fatalf("unknown agent: want exit 1, got %d", code)
	}
}

func TestImportWritesOnlyCanonAndWarnsOnce(t *testing.T) {
	h := newHarness(t)
	before := h.tree(h.home)
	out := h.mustRun("", false, "import", "--yes")
	assertSameTree(t, before, h.tree(h.home))
	if !strings.Contains(out, "claude") || !strings.Contains(out, "codex") {
		t.Fatalf("summary missing agents:\n%s", out)
	}
	if !strings.Contains(out, "user-scope Claude MCP") {
		t.Fatalf("expected the always-on Claude MCP warning:\n%s", out)
	}
	if strings.Contains(out, secretEnvValue) {
		t.Fatal("import output contains an env value")
	}
	if _, err := os.Stat(filepath.Join(h.canon, "profiles", "codex.toml")); err != nil {
		t.Fatalf("profile not written: %v", err)
	}
}

func TestImportRefusesOverwriteUnlessForced(t *testing.T) {
	h := newHarness(t)
	h.mustRun("", false, "import", "--yes", "--agents", "claude")
	code, out := h.run("", false, "import", "--yes", "--agents", "claude")
	if code != 1 || !strings.Contains(out, "--force") {
		t.Fatalf("second import: want exit 1 with --force hint, got %d\n%s", code, out)
	}
	h.mustRun("", false, "import", "--yes", "--agents", "claude", "--force")
}

func TestShowNeverPrintsSecretsOrFileNames(t *testing.T) {
	h := newHarness(t)
	h.mustRun("", false, "import", "--yes")
	h.put("bearcub/skills/review/token-notes.txt", "private")
	// The skill file above is not in SKILL.md terms, so it must not be listed by name.
	for _, args := range [][]string{{"show"}, {"show", "codex"}, {"show", "claude"}} {
		out := h.mustRun("", false, args...)
		if strings.Contains(out, secretEnvValue) {
			t.Fatalf("%v printed an env value", args)
		}
		if strings.Contains(out, "token-notes") {
			t.Fatalf("%v listed a skill file name", args)
		}
	}
	out := h.mustRun("", false, "show", "codex")
	if !strings.Contains(out, "FS_ROOT") {
		t.Fatalf("show codex should list env names:\n%s", out)
	}
}

func TestPlanWithoutStoreFails(t *testing.T) {
	h := newHarness(t)
	if code, out := h.run("", false, "plan"); code != 1 || !strings.Contains(out, "import") {
		t.Fatalf("plan with no store: want exit 1 with hint, got %d\n%s", code, out)
	}
}

// TestFullCycle is the end-to-end check: import, edit the canon, plan, apply,
// plan again, drift, hand-edit the target, drift again, restore.
func TestFullCycle(t *testing.T) {
	h := newHarness(t)
	h.mustRun("", false, "import", "--yes", "--agents", "claude,codex,vibe")

	// Edit the canonical store: change the Claude instructions and replace the
	// MCP list with one new server, so codex gets a server bearcub owns.
	h.put("bearcub/prompts/claude-instructions.md", "# My rules\nBe terse.\nAlways write tests.\n")
	h.put("bearcub/mcp.toml", "[servers.notes]\ncommand = \"notes-server\"\nargs = [\"--stdio\"]\nenv_keys = [\"NOTES_HOME\"]\n")
	h.put("bearcub/profiles/codex.toml", "prompts = [\"codex-instructions\"]\nskills = []\nmcp = [\"notes\"]\n")

	beforeApply := h.tree(h.home)

	code, out := h.run("", false, "plan", "claude", "codex", "vibe")
	if code != 2 {
		t.Fatalf("plan with changes: want exit 2, got %d\n%s", code, out)
	}
	if !strings.Contains(out, "+Always write tests.") {
		t.Fatalf("plan diff does not show the edited instruction:\n%s", out)
	}
	if strings.Contains(out, secretEnvValue) {
		t.Fatal("plan output contains an env value")
	}

	// Plan writes nothing.
	assertSameTree(t, beforeApply, h.tree(h.home))

	applyOut := h.mustRun("", false, "apply", "claude", "codex", "vibe", "--yes")
	ts := backupTimestamp(t, applyOut)
	if _, err := os.Stat(filepath.Join(h.backupsDir(), ts)); err != nil {
		t.Fatalf("backup dir for %s missing: %v", ts, err)
	}
	if !strings.Contains(applyOut, "bearcub config restore "+ts) {
		t.Fatalf("apply output lacks the restore hint:\n%s", applyOut)
	}

	h.mustRun("", false, "plan", "claude", "codex", "vibe")
	if code, out := h.run("", false, "plan", "claude", "codex", "vibe"); code != 0 || !strings.Contains(out, "No changes") {
		t.Fatalf("second plan: want exit 0, got %d\n%s", code, out)
	}
	if out := h.mustRun("", false, "drift", "claude", "codex", "vibe"); strings.Contains(out, "drift:") {
		t.Fatalf("drift after apply:\n%s", out)
	}

	// Hand-edit the managed block in Claude's CLAUDE.md, then drift must show.
	claudeMD := filepath.Join(h.home, ".claude", "CLAUDE.md")
	b, err := os.ReadFile(claudeMD)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(b), "Always write tests.", "Hand edit.", 1)
	if edited == string(b) {
		t.Fatalf("managed block text not found in CLAUDE.md:\n%s", b)
	}
	if err := os.WriteFile(claudeMD, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out = h.run("", false, "drift", "claude")
	if code != 2 || !strings.Contains(out, "claude") || !strings.Contains(out, "drift") {
		t.Fatalf("drift after hand edit: want exit 2, got %d\n%s", code, out)
	}

	// Restore refuses a file changed since the apply, and says how to force it.
	if code, out := h.run("", true, "restore", ts, "--yes"); code == 0 || !strings.Contains(out, "--force") {
		t.Fatalf("restore after a hand edit: want refusal naming --force, got %d\n%s", code, out)
	}
	if got, err := os.ReadFile(claudeMD); err != nil || string(got) != edited {
		t.Fatal("refused restore changed the hand-edited file")
	}

	// Once the hand edit is gone, restore brings back the pre-apply bytes.
	if err := os.WriteFile(claudeMD, b, 0o644); err != nil {
		t.Fatal(err)
	}
	h.mustRun("", false, "restore", ts, "--yes")
	assertSameTree(t, beforeApply, h.tree(h.home))
}

func backupTimestamp(t *testing.T, out string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if ts, ok := strings.CutPrefix(line, "Backup timestamp: "); ok {
			return strings.TrimSpace(ts)
		}
	}
	t.Fatalf("no backup timestamp in apply output:\n%s", out)
	return ""
}

func TestApplyConfirmationDeclined(t *testing.T) {
	h := newHarness(t)
	h.mustRun("", false, "import", "--yes", "--agents", "claude")
	h.put("bearcub/prompts/claude-instructions.md", "Changed.\n")
	before := h.tree(h.home)
	code, out := h.run("n\n", true, "apply", "claude")
	if code == 0 {
		t.Fatalf("declined apply exited 0:\n%s", out)
	}
	if !strings.Contains(out, "Apply 2 changes to 2 files?") {
		t.Fatalf("confirmation prompt missing:\n%s", out)
	}
	assertSameTree(t, before, h.tree(h.home))
	if _, err := os.Stat(h.backupsDir()); !os.IsNotExist(err) {
		t.Fatalf("declined apply created backups: %v", err)
	}
}

func TestApplyConfirmedWithYes(t *testing.T) {
	h := newHarness(t)
	h.mustRun("", false, "import", "--yes", "--agents", "claude")
	h.put("bearcub/prompts/claude-instructions.md", "Changed.\n")
	h.mustRun("y\n", true, "apply", "claude")
	b, _ := os.ReadFile(filepath.Join(h.home, ".claude", "CLAUDE.md"))
	if !strings.Contains(string(b), "Changed.") {
		t.Fatalf("confirmed apply did not write:\n%s", b)
	}
}

func TestApplyNonTTYWithoutYesRefuses(t *testing.T) {
	h := newHarness(t)
	h.mustRun("", false, "import", "--yes", "--agents", "claude")
	h.put("bearcub/prompts/claude-instructions.md", "Changed.\n")
	before := h.tree(h.home)
	// Even a piped "y" must not count without a terminal and without --yes.
	code, out := h.run("y\n", false, "apply", "claude")
	if code == 0 || !strings.Contains(out, "--yes") {
		t.Fatalf("non-TTY apply: want refusal, got %d\n%s", code, out)
	}
	assertSameTree(t, before, h.tree(h.home))
	if _, err := os.Stat(h.backupsDir()); !os.IsNotExist(err) {
		t.Fatalf("refused apply created backups")
	}
}

func TestRestoreNonTTYWithoutYesRefuses(t *testing.T) {
	h := newHarness(t)
	h.mustRun("", false, "import", "--yes", "--agents", "claude")
	h.put("bearcub/prompts/claude-instructions.md", "Changed.\n")
	h.mustRun("", false, "apply", "claude", "--yes")
	ts := listedTimestamp(t, h.mustRun("", false, "restore", "--list"))
	code, out := h.run("", false, "restore", ts)
	if code == 0 || !strings.Contains(out, "--yes") {
		t.Fatalf("non-TTY restore: want refusal, got %d\n%s", code, out)
	}
}

func listedTimestamp(t *testing.T, out string) string {
	t.Helper()
	fields := strings.Fields(strings.TrimSpace(out))
	if len(fields) == 0 {
		t.Fatalf("no backups listed:\n%s", out)
	}
	return fields[0]
}

func TestRestoreListAndUnknownTimestamp(t *testing.T) {
	h := newHarness(t)
	if out := h.mustRun("", false, "restore", "--list"); !strings.Contains(out, "No backups") {
		t.Fatalf("empty list:\n%s", out)
	}
	h.mustRun("", false, "import", "--yes", "--agents", "claude")
	h.put("bearcub/prompts/claude-instructions.md", "Changed.\n")
	h.mustRun("", false, "apply", "claude", "--yes")
	list := h.mustRun("", false, "restore", "--list")
	if !strings.Contains(list, "claude") {
		t.Fatalf("list does not show the agent:\n%s", list)
	}
	if code, _ := h.run("", true, "restore", "19990101T000000.000000000Z", "--yes"); code != 1 {
		t.Fatalf("unknown timestamp: want exit 1, got %d", code)
	}
	if code, _ := h.run("", true, "restore", "../x", "--yes"); code != 1 {
		t.Fatalf("path-like timestamp: want exit 1, got %d", code)
	}
}

func TestRestoreConfirmationDeclined(t *testing.T) {
	h := newHarness(t)
	h.mustRun("", false, "import", "--yes", "--agents", "claude")
	h.put("bearcub/prompts/claude-instructions.md", "Changed.\n")
	h.mustRun("", false, "apply", "claude", "--yes")
	ts := listedTimestamp(t, h.mustRun("", false, "restore", "--list"))
	applied := h.tree(h.home)
	if code, _ := h.run("n\n", true, "restore", ts); code == 0 {
		t.Fatal("declined restore exited 0")
	}
	assertSameTree(t, applied, h.tree(h.home))
}

func TestFlagsAfterPositionals(t *testing.T) {
	h := newHarness(t)
	h.mustRun("", false, "import", "--yes", "--agents", "claude")
	h.put("bearcub/prompts/claude-instructions.md", "Changed.\n")
	h.mustRun("", false, "apply", "claude", "--yes")
	if code, _ := h.run("", false, "plan", "claude", "--bogus"); code != 1 {
		t.Fatalf("bogus flag: want exit 1, got %d", code)
	}
}

// TestFirstApplyMovesImportedText checks that importing and applying without
// editing the canonical prompt moves the text into the managed block instead of
// writing it twice. The import warning must say so.
func TestFirstApplyMovesImportedText(t *testing.T) {
	h := newHarness(t)
	out := h.mustRun("", false, "import", "--yes", "--agents", "claude")
	if !strings.Contains(out, "moves this text into the block") {
		t.Fatalf("import did not warn about the first apply:\n%s", out)
	}
	h.mustRun("", false, "apply", "claude", "--yes")
	b, err := os.ReadFile(filepath.Join(h.home, ".claude", "CLAUDE.md"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "Be terse."); n != 1 {
		t.Fatalf("imported text appears %d times, want 1:\n%s", n, b)
	}
	if !strings.Contains(string(b), "<!-- bearcub:begin -->") {
		t.Fatalf("block not written:\n%s", b)
	}
}

// TestImportedIdenticalSkillIsAdopted checks that the skill the import read from
// ~/.claude/skills is adopted (marker only) rather than conflicting, and that
// restore removes the marker again.
func TestImportedIdenticalSkillIsAdopted(t *testing.T) {
	h := newHarness(t)
	h.mustRun("", false, "import", "--yes", "--agents", "claude")
	before := h.tree(h.home)
	code, out := h.run("", false, "plan", "claude")
	if code != 2 || strings.Contains(out, "conflict") {
		t.Fatalf("plan: want exit 2 without conflicts, got %d\n%s", code, out)
	}
	if !strings.Contains(out, "adopt existing identical skill") {
		t.Fatalf("plan does not adopt the identical skill:\n%s", out)
	}
	ts := backupTimestamp(t, h.mustRun("", false, "apply", "claude", "--yes"))
	if _, err := os.Stat(filepath.Join(h.home, ".claude", "skills", "review", ".bearcub-managed")); err != nil {
		t.Fatalf("marker not written: %v", err)
	}
	h.mustRun("", false, "restore", ts, "--yes")
	assertSameTree(t, before, h.tree(h.home))
}
