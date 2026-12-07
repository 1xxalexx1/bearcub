package configwrite

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// bkToken is a fake token shape. It must never reach a backup directory.
const bkToken = "sk-proj-FAKEFAKEFAKEFAKEFAKE1234"

// bkFindBytes returns the first file under dir whose bytes contain needle,
// or "" when none does. It is the grep the backup guarantee is checked with.
func bkFindBytes(t *testing.T, dir, needle string) string {
	t.Helper()
	var hit string
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), needle) {
			hit = p
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hit
}

func bkApply(t *testing.T, cs []Change, backup string) string {
	t.Helper()
	ts, err := Apply(cs, backup)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return ts
}

// A codex config with a bearer token outside bearcub's regions: the backup must
// hold none of its bytes, and restore must still return the exact original.
func TestBackupHoldsNoCredentialBytes(t *testing.T) {
	if sanitize.Redact(bkToken) == bkToken {
		t.Fatal("test premise: the fake token must be a secret shape for sanitize")
	}
	f := newFixture(t)
	orig := "model = \"o3\"\nexperimental_bearer_token = \"" + bkToken + "\"\n\n[profiles.fast]\nmodel = \"small\"\n"
	p := f.put(".codex/config.toml", orig)
	ts := bkApply(t, mustPlan(t, "codex", f.store(), f), f.backup)
	if f.read(p) == orig {
		t.Fatal("apply changed nothing; the check would prove nothing")
	}
	if hit := bkFindBytes(t, f.backup, "sk-proj"); hit != "" {
		t.Fatalf("backup holds credential bytes: %s", hit)
	}
	if err := Restore(f.backup, ts); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := f.read(p); got != orig {
		t.Fatalf("restore is not byte-exact:\n%q\nwant\n%q", got, orig)
	}
}

// After a user edit the restore is refused, and the edit survives.
func TestRestoreRefusesAfterUserEdit(t *testing.T) {
	f := newFixture(t)
	p := f.put(".claude/CLAUDE.md", "claude original\n")
	ts := bkApply(t, mustPlan(t, "claude", f.store(), f), f.backup)
	edited := f.read(p) + "my own note\n"
	if err := os.WriteFile(p, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Restore(f.backup, ts)
	if err == nil {
		t.Fatal("restore after a user edit must be refused")
	}
	if !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("refusal must name the file and offer --force: %v", err)
	}
	if got := f.read(p); got != edited {
		t.Fatalf("refused restore changed the file: %q", got)
	}
}

// --force puts back only bearcub's lines when they are still where bearcub put
// them. The user's edit to a line outside them is kept.
func TestRestoreForceReversesOnlyBeartLines(t *testing.T) {
	f := newFixture(t)
	p := f.put(".claude/CLAUDE.md", "claude original\n")
	ts := bkApply(t, mustPlan(t, "claude", f.store(), f), f.backup)
	// Same number of lines, so bearcub's block is still at its offsets.
	text := strings.Replace(f.read(p), "claude original", "claude edited", 1)
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RestoreForce(f.backup, ts, true); err != nil {
		t.Fatalf("RestoreForce: %v", err)
	}
	if got := f.read(p); got != "claude edited\n" {
		t.Fatalf("force restore: got %q, want only the user's edit left", got)
	}
}

// --force refuses when the lines bearcub wrote have moved.
func TestRestoreForceRefusesWhenBeartLinesMoved(t *testing.T) {
	f := newFixture(t)
	p := f.put(".claude/CLAUDE.md", "claude original\n")
	ts := bkApply(t, mustPlan(t, "claude", f.store(), f), f.backup)
	moved := "a line above\n" + f.read(p)
	if err := os.WriteFile(p, []byte(moved), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RestoreForce(f.backup, ts, true); err == nil {
		t.Fatal("force must refuse when bearcub's lines are no longer at their offsets")
	}
	if got := f.read(p); got != moved {
		t.Fatalf("refused force restore changed the file: %q", got)
	}
}

// Secret-shaped text in a line bearcub would write is refused before anything
// is backed up or written. The error does not repeat the text.
func TestApplyRefusesSecretInOwnedLines(t *testing.T) {
	f := newFixture(t)
	p := filepath.Join(f.home, ".claude", "CLAUDE.md")
	cs := []Change{{
		Agent: "claude", Path: p, Kind: KindCreate, Owned: "instructions",
		New:       []byte("Use " + bkToken + " for the API.\n"),
		BackupRel: "_canon/x", Root: filepath.Join(f.home, ".claude"),
	}}
	_, err := Apply(cs, f.backup)
	if err == nil {
		t.Fatal("apply must refuse secret-shaped owned text")
	}
	if strings.Contains(err.Error(), bkToken) {
		t.Fatalf("error repeats the secret: %v", err)
	}
	if f.exists(p) {
		t.Fatal("refused apply wrote the file")
	}
	if left, _ := ListBackups(f.backup); len(left) != 0 {
		t.Fatalf("refused apply left a backup: %v", left)
	}
}

// A file bearcub creates is recorded as created. Restore removes it only while
// it still holds what bearcub wrote.
func TestCreatedFileRemovedOnlyIfUnchanged(t *testing.T) {
	f := newFixture(t)
	p := filepath.Join(f.home, ".claude", "CLAUDE.md")
	ts := bkApply(t, mustPlan(t, "claude", f.store(), f), f.backup)
	if err := os.WriteFile(p, []byte("mine now\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Restore(f.backup, ts); err == nil {
		t.Fatal("restore must not delete a created file the user changed")
	}
	if got := f.read(p); got != "mine now\n" {
		t.Fatalf("created file changed by refused restore: %q", got)
	}

	// A fresh round on a removed file: bearcub creates it again and nothing
	// changes it, so the restore removes it.
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	ts = bkApply(t, mustPlan(t, "claude", f.store(), f), f.backup+"2")
	if err := Restore(f.backup+"2", ts); err != nil {
		t.Fatalf("Restore of unchanged created file: %v", err)
	}
	if f.exists(p) {
		t.Fatal("restore left the created file behind")
	}
}

// Backups written before the reverse-patch format are whole-file copies. They
// must still restore byte for byte.
func TestLegacyWholeFileBackupStillRestores(t *testing.T) {
	f := newFixture(t)
	p := f.put(".claude/CLAUDE.md", "new text\n")
	ts := "20000101T000000.000000000Z"
	dir := filepath.Join(f.backup, ts)
	if err := os.MkdirAll(filepath.Join(dir, "claude", ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "claude", ".claude", "CLAUDE.md"), []byte("old text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := "timestamp = \"" + ts + "\"\ncreated_dirs = []\nfiles = [{ path = \"" + p +
		"\", agent = \"claude\", kind = \"file\", existed = true, mode = 420, backup = \"claude/.claude/CLAUDE.md\", root = \"" +
		filepath.Join(f.home, ".claude") + "\" }]\n"
	if err := os.WriteFile(filepath.Join(dir, manifestName), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Restore(f.backup, ts); err != nil {
		t.Fatalf("legacy Restore: %v", err)
	}
	if got := f.read(p); got != "old text\n" {
		t.Fatalf("legacy restore: got %q", got)
	}
}

// Only the newest keepBackupSets backup sets survive an apply; the set just
// made is always one of them.
func TestRetentionKeepsNewestSets(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < keepBackupSets+10; i++ {
		d := filepath.Join(f.backup, "20000101T000000."+padNanos(i)+"Z")
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.put(".claude/CLAUDE.md", "claude original\n")
	ts := bkApply(t, mustPlan(t, "claude", f.store(), f), f.backup)
	left, err := ListBackups(f.backup)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != keepBackupSets {
		t.Fatalf("kept %d backup sets, want %d", len(left), keepBackupSets)
	}
	if left[len(left)-1] != ts {
		t.Fatalf("the set just made (%s) is not the newest kept: %v", ts, left)
	}
	if f.exists(filepath.Join(f.backup, "20000101T000000."+padNanos(0)+"Z")) {
		t.Fatal("the oldest set was not pruned")
	}
}

func padNanos(i int) string { return fmt.Sprintf("%09d", i) }

// Eight applies planned against the same state: one wins, the rest are
// refused as stale, and the one backup restores the original.
func TestConcurrentAppliesOneWins(t *testing.T) {
	f := newFixture(t)
	p := f.put(".claude/CLAUDE.md", "claude original\n")
	s := f.store()
	const n = 8
	plans := make([][]Change, n)
	for i := range plans {
		plans[i] = mustPlan(t, "claude", s, f)
	}
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range plans {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = Apply(plans[i], f.backup)
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !strings.Contains(err.Error(), "changed since the plan"):
			t.Fatalf("a loser was not refused as stale: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d applies succeeded, want exactly 1", ok)
	}
	sets, _ := ListBackups(f.backup)
	if len(sets) != 1 {
		t.Fatalf("backup sets = %v, want one", sets)
	}
	if err := Restore(f.backup, sets[0]); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := f.read(p); got != "claude original\n" {
		t.Fatalf("restored %q", got)
	}
}

// A failure on a later target rolls back only the entries this apply wrote.
// The error says so, and nothing is reported as a failed rollback.
func TestRollbackTouchesOnlyWrittenEntries(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	f := newFixture(t)
	cp := f.put(".claude/CLAUDE.md", "claude original\n")
	f.put(".codex/AGENTS.md", "codex original\n")
	cs := append(mustPlan(t, "claude", f.store(), f), mustPlan(t, "codex", f.store(), f)...)
	codexDir := filepath.Join(f.home, ".codex")
	if err := os.Chmod(codexDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(codexDir, 0o755) })

	_, err := Apply(cs, f.backup)
	if err == nil {
		t.Fatal("apply into a read-only directory must fail")
	}
	if strings.Contains(err.Error(), "rollback also failed") {
		t.Fatalf("rollback touched entries it never wrote: %v", err)
	}
	if !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("error does not say what was rolled back: %v", err)
	}
	if got := f.read(cp); got != "claude original\n" {
		t.Fatalf("written entry not rolled back: %q", got)
	}
	if sets, _ := ListBackups(f.backup); len(sets) != 0 {
		t.Fatalf("a rolled-back apply left backup sets: %v", sets)
	}
}

// A read-only file is refused at Plan, with the message the user needs.
func TestReadOnlyTargetRefusedAtPlan(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	f := newFixture(t)
	p := f.put(".claude/CLAUDE.md", "claude original\n")
	if err := os.Chmod(p, 0o444); err != nil {
		t.Fatal(err)
	}
	_, err := Plan("claude", f.store(), f.home, f.project)
	want := p + " is read-only; make it writable or remove it from the profile"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Plan error = %v, want it to contain %q", err, want)
	}
}

// Diff is capped at maxDiffLines; DiffFull shows every line of the same
// change.
func TestDiffFullShowsEveryLine(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	var b strings.Builder
	for i := 0; i < 500; i++ {
		b.WriteString("prompt line " + itoa(i) + "\n")
	}
	s.Prompts["base"] = b.String()
	var c Change
	for _, x := range mustPlan(t, "claude", s, f) {
		if strings.HasSuffix(x.Path, "CLAUDE.md") {
			c = x
		}
	}
	capped := Diff(c)
	if strings.Contains(capped, "prompt line 499") || !strings.Contains(capped, "more diff lines not shown") {
		t.Fatal("Diff should cap the output and say how much was cut")
	}
	full := DiffFull(c)
	if !strings.Contains(full, "prompt line 499") || strings.Contains(full, "more diff lines not shown") {
		t.Fatal("DiffFull must show every line")
	}
}

// DiffView counts the lines it masked, so the plan footer can be exact.
func TestDiffViewCountsMaskedLines(t *testing.T) {
	f := newFixture(t)
	s := f.store()
	s.Prompts["base"] = "api_key = \"not-a-real-key\"\n"
	var c Change
	for _, x := range mustPlan(t, "claude", s, f) {
		if strings.HasSuffix(x.Path, "CLAUDE.md") {
			c = x
		}
	}
	text, n := DiffView(c, false)
	if n == 0 || !strings.Contains(text, "<redacted>") {
		t.Fatalf("masked lines = %d, text:\n%s", n, text)
	}
}

func itoa(i int) string { return strconv.Itoa(i) }

// Import backups (import-<ts>, files only, no manifest) are not apply backups:
// ListBackups never offers them, ListImportBackups lists them, and Restore
// refuses them.
func TestImportBackupsNeverOfferedToRestore(t *testing.T) {
	f := newFixture(t)
	imp := "import-20260101T000000Z"
	if err := os.MkdirAll(filepath.Join(f.backup, imp, "claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.put(".claude/CLAUDE.md", "claude original\n")
	ts := bkApply(t, mustPlan(t, "claude", f.store(), f), f.backup)

	sets, err := ListBackups(f.backup)
	if err != nil {
		t.Fatal(err)
	}
	if len(sets) != 1 || sets[0] != ts {
		t.Fatalf("ListBackups = %v, want only %s", sets, ts)
	}
	imports, err := ListImportBackups(f.backup)
	if err != nil || len(imports) != 1 || imports[0] != imp {
		t.Fatalf("ListImportBackups = %v (%v), want %s", imports, err, imp)
	}
	if err := Restore(f.backup, imp); err == nil {
		t.Fatal("Restore must refuse an import backup")
	}
}
