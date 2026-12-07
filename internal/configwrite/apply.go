package configwrite

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	tomledit "github.com/npikall/toml-edit"
	"github.com/npikall/toml-edit/eval"

	"github.com/1xxalexx1/bearcub/internal/agentconfig"
	"github.com/1xxalexx1/bearcub/internal/canon"
	"github.com/1xxalexx1/bearcub/internal/textdiff"
)

const manifestName = "manifest.toml"

// keepBackupSets is how many backup sets are kept. After a successful apply,
// older sets are removed. The set just made is never removed.
const keepBackupSets = 20

// applyLockName is the lock file, kept in the canonical root (the parent of
// the backup directory). Apply and Restore hold it while they work.
const applyLockName = ".apply.lock"

// lockWait is how long an apply waits for the lock before it gives up. It is a
// variable so tests can shorten it.
var lockWait = 5 * time.Second

// tsPattern matches the backup directory names Apply makes.
var tsPattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}\.[0-9]{9}Z$`)

// Manifest entry kinds.
const (
	entryFile = "file"
	entryDir  = "dir"
)

// manifest records one apply: what it touched, and what Restore needs to undo
// it. It is written before any target changes, so Restore still works if the
// process dies midway.
//
// Format 2 (current) stores reverse patches and digests, never file copies.
// Format 0 (no format key) is the older whole-file copy; Restore still reads it.
type manifest struct {
	Format      int
	Timestamp   string
	CreatedDirs []string
	Files       []manifestEntry
}

type manifestEntry struct {
	Path    string
	Agent   string
	Kind    string
	Existed bool
	Mode    int64
	// Root is the directory the path had to stay inside when it was written.
	// Restore checks it again. Empty in manifests written before this check.
	Root string
	// Pre and Post are SHA-256 hex digests of the whole file before and after
	// the apply. Post is "" when the file is absent afterwards (a delete).
	Pre  string
	Post string
	// Patch is the reverse patch's path, relative to the backup directory
	// (format 2, for files that existed before the apply).
	Patch string
	// Backup is the whole-file copy's path (format 0 only).
	Backup string
}

// digest returns the SHA-256 hex of data.
func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// stateOf is the digest of a file as it is now, or "" when it is absent.
func stateOf(data []byte, exists bool) string {
	if !exists {
		return ""
	}
	return digest(data)
}

// Apply writes changes and returns the timestamp of its backup directory ("" when
// nothing was written). Before any file is touched, a reverse patch of each
// update is stored under backupRoot/<timestamp>/<agent>/, with the digests
// Restore checks. No copy of the whole file is kept, so credentials outside
// bearcub's regions never reach a backup. Each file is replaced atomically and
// keeps its mode. A failure part-way rolls back exactly what was written.
//
// Apply holds <parent of backupRoot>/.apply.lock while it checks the plan,
// backs up and writes. A second apply waits up to lockWait, then fails. After
// a successful apply, backup sets beyond keepBackupSets are removed.
//
// Apply refuses the whole batch if any change is a conflict, a file is
// read-only, or a line it would write holds secret-shaped text. Unsupported
// entries are skipped. Denylisted and symlinked targets are refused.
func Apply(changes []Change, backupRoot string) (string, error) {
	var work []Change
	for _, c := range changes {
		switch c.Kind {
		case KindConflict:
			return "", fmt.Errorf("configwrite: refusing to apply: conflict at %s: %s", label(c), c.Reason)
		case KindUnsupported:
			continue
		case KindCreate, KindUpdate, KindDelete:
		default:
			return "", fmt.Errorf("configwrite: unknown change kind %q", c.Kind)
		}
		if c.Path == "" || !filepath.IsAbs(c.Path) {
			return "", fmt.Errorf("configwrite: change has no absolute path (%s)", c.Agent)
		}
		if !c.Dir && agentconfig.Denied(c.Path) {
			return "", fmt.Errorf("configwrite: refusing denylisted path %s", filepath.Base(c.Path))
		}
		if c.Kind != KindDelete && c.BackupRel == "" {
			return "", fmt.Errorf("configwrite: change for %s has no backup location; re-run Plan", label(c))
		}
		if info, err := os.Lstat(c.Path); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			return "", fmt.Errorf("configwrite: refusing to write through symlink %s", label(c))
		}
		if c.Root == "" {
			return "", fmt.Errorf("configwrite: change for %s has no write root; re-run Plan", label(c))
		}
		if err := canon.CheckNoSymlinkBelow(c.Root, c.Path); err != nil {
			return "", fmt.Errorf("configwrite: %s: %w", label(c), err)
		}
		if err := checkWritable(c); err != nil {
			return "", err
		}
		work = append(work, c)
	}
	if len(work) == 0 {
		return "", nil
	}
	if backupRoot == "" {
		return "", errors.New("configwrite: empty backup root")
	}
	// Backups are created with MkdirAll, which follows symlinks. The backup
	// root is bearcub's own directory, so it must not be one.
	if err := checkBackupRoot(backupRoot); err != nil {
		return "", err
	}

	unlock, err := acquireApplyLock(backupRoot)
	if err != nil {
		return "", err
	}
	defer unlock()

	// Every file must still match the plan. One stale file aborts the batch.
	// This runs under the lock, so no other apply can change a file between
	// this check and the write.
	for _, c := range work {
		if c.Dir {
			continue
		}
		if err := checkPlanned(c); err != nil {
			return "", err
		}
	}

	ts := time.Now().UTC().Format("20060102T150405.000000000Z")
	m, patches, err := buildManifest(work, ts)
	if err != nil {
		return "", err
	}

	dir := filepath.Join(backupRoot, ts)
	if err := os.MkdirAll(backupRoot, 0o700); err != nil {
		return "", err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", fmt.Errorf("configwrite: backup dir: %w", err)
	}
	for rel, data := range patches {
		p, err := backupPath(dir, rel)
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			return "", err
		}
	}
	if err := writeManifest(filepath.Join(dir, manifestName), m); err != nil {
		return "", err
	}

	undo, err := applyWork(work)
	if err != nil {
		return "", rollback(dir, m, undo, err)
	}
	pruneBackups(backupRoot, ts)
	return ts, nil
}

// checkBackupRoot refuses a backup root that is a symlink.
func checkBackupRoot(backupRoot string) error {
	if info, err := os.Lstat(backupRoot); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return errors.New("configwrite: refusing to keep backups in a symlink")
	}
	return nil
}

// checkWritable refuses to replace or remove a file the owner cannot write.
// The check is also made in Plan, so the user sees it before anything else.
func checkWritable(c Change) error {
	if c.Dir || c.Kind == KindCreate {
		return nil
	}
	info, err := os.Lstat(c.Path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	if info.Mode().Perm()&0o200 == 0 {
		return fmt.Errorf("%s is read-only; make it writable or remove it from the profile", c.Path)
	}
	return nil
}

// buildManifest works out every entry and reverse patch for the batch. It
// refuses a batch that would write secret-shaped text, before any backup is
// made. The returned patches are keyed by their path in the backup directory.
func buildManifest(work []Change, ts string) (manifest, map[string][]byte, error) {
	m := manifest{Format: patchFormatV2, Timestamp: ts}
	patches := map[string][]byte{}
	seenDir := map[string]bool{}
	for _, c := range work {
		info, err := os.Lstat(c.Path)
		existed := err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return manifest{}, nil, err
		}
		if c.Dir {
			if existed {
				m.Files = append(m.Files, manifestEntry{Path: c.Path, Agent: c.Agent, Kind: entryDir, Existed: true,
					Mode: int64(info.Mode().Perm()), Root: c.Root})
			}
			continue
		}
		if c.Kind == KindDelete && !existed {
			continue
		}
		e := manifestEntry{Path: c.Path, Agent: c.Agent, Kind: entryFile, Existed: existed, Root: c.Root}
		if existed {
			if !info.Mode().IsRegular() {
				return manifest{}, nil, fmt.Errorf("configwrite: %s is not a regular file", label(c))
			}
			e.Mode = int64(info.Mode().Perm())
			e.Pre = digest(c.Old)
		} else {
			e.Mode = 0o644
			for d := filepath.Dir(c.Path); ; d = filepath.Dir(d) {
				if _, err := os.Lstat(d); err == nil || d == filepath.Dir(d) {
					break
				}
				if !seenDir[d] {
					seenDir[d] = true
					m.CreatedDirs = append(m.CreatedDirs, d)
				}
			}
		}
		if c.Kind != KindDelete {
			e.Post = digest(c.New)
		}
		hs, err := changeHunks(c)
		if err != nil {
			return manifest{}, nil, fmt.Errorf("%s: %w", label(c), err)
		}
		if patchHoldsSecret(hs) {
			return manifest{}, nil, fmt.Errorf("configwrite: refusing to apply: %s would write or replace a line that holds secret-shaped text; bearcub does not write secrets into its own sections (the text is not shown)", label(c))
		}
		if existed {
			rel := filepath.ToSlash(filepath.Join(c.Agent, c.BackupRel)) + patchSuffix
			e.Patch = rel
			patches[rel] = encodePatch(hs)
		}
		m.Files = append(m.Files, e)
	}
	return m, patches, nil
}

// acquireApplyLock takes an exclusive lock on <parent of backupRoot>/.apply.lock,
// waiting up to lockWait. The returned func releases it.
func acquireApplyLock(backupRoot string) (func(), error) {
	dir := filepath.Dir(backupRoot)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	fh, err := openLockFile(filepath.Join(dir, applyLockName))
	if err != nil {
		return nil, fmt.Errorf("configwrite: apply lock: %w", err)
	}
	deadline := time.Now().Add(lockWait)
	for {
		err := tryLock(fh)
		if err == nil {
			return func() {
				unlockFile(fh)
				_ = fh.Close()
			}, nil
		}
		if !errors.Is(err, errLockBusy) {
			_ = fh.Close()
			return nil, fmt.Errorf("configwrite: apply lock: %w", err)
		}
		if time.Now().After(deadline) {
			_ = fh.Close()
			return nil, fmt.Errorf("configwrite: another bearcub apply is running; gave up after %s", lockWait)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// checkPlanned refuses a change whose file no longer holds what the plan saw.
// A file the plan saw as absent (Old nil, or a create) must still be absent;
// any other file must still hold exactly Change.Old. Plan and the user's
// prompt are separate steps, so edits made in between must not be overwritten.
func checkPlanned(c Change) error {
	cur, exists, err := readTarget(c.Path)
	if err != nil {
		return fmt.Errorf("configwrite: %s: %w", label(c), err)
	}
	wantExists := c.Kind != KindCreate && c.Old != nil
	if exists != wantExists || (exists && !bytesEqual(cur, c.Old)) {
		return fmt.Errorf("configwrite: %s changed since the plan; run plan again", label(c))
	}
	return nil
}

func bytesEqual(a, b []byte) bool { return string(a) == string(b) }

// applyWork performs the batch in order. It returns one undo step per change
// that was actually made, so a failure rolls back exactly those.
func applyWork(work []Change) ([]func() error, error) {
	var undo []func() error
	for _, c := range work {
		p := c.Path
		switch {
		case c.Dir:
			info, err := os.Lstat(p)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return undo, err
			}
			if err := os.Remove(p); err != nil {
				return undo, fmt.Errorf("remove dir %s: %w", label(c), err)
			}
			mode := info.Mode().Perm()
			undo = append(undo, func() error { return os.Mkdir(p, mode) })
		case c.Kind == KindDelete:
			info, err := os.Lstat(p)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return undo, err
			}
			old, mode := c.Old, info.Mode().Perm()
			if err := os.Remove(p); err != nil {
				return undo, fmt.Errorf("remove %s: %w", label(c), err)
			}
			undo = append(undo, func() error { return canon.WriteFileAtomic(p, old, mode) })
		default:
			mode := fs.FileMode(0o644)
			if info, err := os.Lstat(p); err == nil {
				mode = info.Mode().Perm()
			}
			old := c.Old
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return undo, err
			}
			if err := canon.WriteFileAtomic(p, c.New, mode); err != nil {
				return undo, fmt.Errorf("write %s: %w", label(c), err)
			}
			undo = append(undo, func() error {
				if old == nil {
					if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
						return err
					}
					return nil
				}
				return canon.WriteFileAtomic(p, old, mode)
			})
		}
	}
	return undo, nil
}

// rollback undoes the changes listed in undo, newest first, then removes the
// directories this apply created and the backup set (nothing changed, so it is
// not kept). If an undo step fails, the backup set stays so the originals can
// be found.
func rollback(dir string, m manifest, undo []func() error, cause error) error {
	var errs []error
	for i := len(undo) - 1; i >= 0; i-- {
		if err := undo[i](); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("configwrite: apply failed (%v) and rolling back the %d change(s) written before it also failed (%v); originals are in %s",
			cause, len(undo), errors.Join(errs...), dir)
	}
	for _, d := range sortedDeepestFirst(m.CreatedDirs) {
		_ = os.Remove(d)
	}
	_ = os.RemoveAll(dir)
	if len(undo) == 0 {
		return fmt.Errorf("configwrite: apply failed before anything was written: %w", cause)
	}
	return fmt.Errorf("configwrite: apply failed (%w); the %d change(s) written before it were rolled back", cause, len(undo))
}

// pruneBackups removes the oldest backup sets beyond keepBackupSets. keep is
// never removed. Directories whose names are not backup timestamps are left
// alone.
func pruneBackups(backupRoot, keep string) {
	names, err := ListBackups(backupRoot)
	if err != nil {
		return
	}
	var sets []string
	for _, n := range names {
		if tsPattern.MatchString(n) {
			sets = append(sets, n)
		}
	}
	for i := 0; i < len(sets)-keepBackupSets; i++ {
		if sets[i] == keep {
			continue
		}
		_ = os.RemoveAll(filepath.Join(backupRoot, sets[i]))
	}
}

// Restore puts back the originals saved by the apply with the given
// timestamp, and removes files and directories that apply created. It refuses
// a file the user has changed since the apply. See RestoreForce.
func Restore(backupRoot, timestamp string) error {
	return RestoreForce(backupRoot, timestamp, false)
}

// RestoreForce is Restore. Without force, a file is restored only if it still
// holds exactly what the apply wrote. With force, a file is restored by
// reversing bearcub's lines alone, and only if each of them still sits at the
// offset it had. Files the apply created are removed only while they hold
// what bearcub wrote, with or without force.
//
// Every file is checked before anything is written. If any check fails,
// nothing is restored and the error names each file that refused.
func RestoreForce(backupRoot, timestamp string, force bool) error {
	if !tsPattern.MatchString(timestamp) {
		// Import backups (import-<ts>) have no manifest and must be restored by hand.
		return errors.New("configwrite: bad backup timestamp (only apply backups can be restored)")
	}
	if backupRoot == "" {
		return errors.New("configwrite: empty backup root")
	}
	if err := checkBackupRoot(backupRoot); err != nil {
		return err
	}
	unlock, err := acquireApplyLock(backupRoot)
	if err != nil {
		return err
	}
	defer unlock()

	dir := filepath.Join(backupRoot, timestamp)
	m, err := readManifest(filepath.Join(dir, manifestName))
	if err != nil {
		return err
	}
	steps, err := planRestore(dir, m, timestamp, force)
	if err != nil {
		return err
	}
	return runRestore(m, steps)
}

type stepKind int

const (
	stepWrite stepKind = iota
	stepRemove
	stepMkdir
)

// restoreStep is one change a restore will make, decided before any write.
type restoreStep struct {
	kind stepKind
	path string
	data []byte
	mode fs.FileMode
}

// planRestore checks every manifest entry and returns the steps to take. It
// writes nothing. Errors for all entries are joined, so a refusal names each
// file that refused.
func planRestore(dir string, m manifest, ts string, force bool) ([]restoreStep, error) {
	var steps []restoreStep
	var errs []error
	for _, e := range m.Files {
		st, ok, err := restoreStepFor(dir, m.Format, e, ts, force)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if ok {
			steps = append(steps, st)
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return steps, nil
}

// restoreStepFor decides what restoring one entry takes. The second result is
// false when there is nothing to do.
func restoreStepFor(dir string, format int, e manifestEntry, ts string, force bool) (restoreStep, bool, error) {
	if err := checkTarget(e.Path, e.Kind == entryDir); err != nil {
		return restoreStep{}, false, fmt.Errorf("restore %s: %w", e.Path, err)
	}
	if e.Root != "" {
		if err := canon.CheckNoSymlinkBelow(e.Root, e.Path); err != nil {
			return restoreStep{}, false, fmt.Errorf("restore %s: %w", e.Path, err)
		}
	}
	if e.Kind == entryDir {
		if !e.Existed {
			return restoreStep{}, false, nil
		}
		return restoreStep{kind: stepMkdir, path: e.Path}, true, nil
	}
	cur, exists, err := readTarget(e.Path)
	if err != nil {
		return restoreStep{}, false, fmt.Errorf("restore %s: %w", e.Path, err)
	}
	if format < patchFormatV2 {
		return legacyStep(dir, e, cur, exists)
	}

	if !e.Existed {
		// The apply created this file. It goes only while it still holds
		// exactly what bearcub wrote.
		if !exists {
			return restoreStep{}, false, nil
		}
		if stateOf(cur, true) != e.Post {
			return restoreStep{}, false, fmt.Errorf("%s was created by bearcub and has changed since; it is left in place", e.Path)
		}
		return restoreStep{kind: stepRemove, path: e.Path}, true, nil
	}

	if !force && stateOf(cur, exists) != e.Post {
		return restoreStep{}, false, fmt.Errorf("%s changed since backup %s was made, so nothing was restored; to put back only bearcub's lines, run restore with --force", e.Path, ts)
	}
	if force && e.Post == "" && exists {
		return restoreStep{}, false, fmt.Errorf("%s was removed by bearcub and has been created again; it is left in place", e.Path)
	}
	hs, err := readBackupPatch(dir, e.Patch)
	if err != nil {
		return restoreStep{}, false, fmt.Errorf("restore %s: %w", e.Path, err)
	}
	lines := []string{}
	if exists {
		lines = textdiff.Split(string(cur))
	}
	res, err := applyReverse(lines, hs)
	if err != nil {
		return restoreStep{}, false, fmt.Errorf("%s: %v; its bearcub lines have moved, so restore it by hand", e.Path, err)
	}
	out := []byte(strings.Join(res, ""))
	if !force && digest(out) != e.Pre {
		return restoreStep{}, false, fmt.Errorf("restore %s: the reverse patch does not reproduce the original; nothing was written", e.Path)
	}
	return restoreStep{kind: stepWrite, path: e.Path, data: out, mode: fs.FileMode(e.Mode)}, true, nil
}

// legacyStep restores a whole-file backup from before format 2.
func legacyStep(dir string, e manifestEntry, cur []byte, exists bool) (restoreStep, bool, error) {
	if !e.Existed {
		if !exists {
			return restoreStep{}, false, nil
		}
		return restoreStep{kind: stepRemove, path: e.Path}, true, nil
	}
	bp, err := backupPath(dir, e.Backup)
	if err != nil {
		return restoreStep{}, false, fmt.Errorf("restore %s: %w", e.Path, err)
	}
	data, err := os.ReadFile(bp)
	if err != nil {
		return restoreStep{}, false, fmt.Errorf("restore %s: backup missing or unreadable: %w", e.Path, err)
	}
	return restoreStep{kind: stepWrite, path: e.Path, data: data, mode: fs.FileMode(e.Mode)}, true, nil
}

func readBackupPatch(dir, rel string) ([]patchHunk, error) {
	if rel == "" {
		return nil, errors.New("patch missing from manifest")
	}
	p, err := backupPath(dir, rel)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("patch missing or unreadable: %w", err)
	}
	return decodePatch(string(data))
}

// runRestore makes the planned changes. Each step is attempted even when an
// earlier one fails, and the errors are joined. Created directories are then
// removed, deepest first, when they are empty.
func runRestore(m manifest, steps []restoreStep) error {
	var errs []error
	for _, s := range steps {
		var err error
		switch s.kind {
		case stepMkdir:
			err = os.MkdirAll(s.path, 0o755)
		case stepRemove:
			if err = os.Remove(s.path); errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
		default:
			if err = os.MkdirAll(filepath.Dir(s.path), 0o755); err == nil {
				err = canon.WriteFileAtomic(s.path, s.data, s.mode)
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("restore %s: %w", s.path, err))
		}
	}
	for _, d := range sortedDeepestFirst(m.CreatedDirs) {
		if err := checkTarget(d, true); err != nil {
			errs = append(errs, fmt.Errorf("remove dir %s: %w", d, err))
			continue
		}
		// Only an empty directory is removed. Anything the user put there
		// since the apply is kept.
		_ = os.Remove(d)
	}
	return errors.Join(errs...)
}

// sortedDeepestFirst returns a copy of dirs, longest path first.
func sortedDeepestFirst(dirs []string) []string {
	out := append([]string(nil), dirs...)
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// checkTarget refuses manifest paths that are not absolute or whose file name
// is denylisted. Directory names are not checked for the denylist (see Plan).
func checkTarget(p string, dir bool) error {
	if !filepath.IsAbs(p) || (!dir && agentconfig.Denied(p)) {
		return fmt.Errorf("configwrite: manifest path refused")
	}
	return nil
}

// backupPath joins rel onto dir and refuses anything that leaves it.
func backupPath(dir, rel string) (string, error) {
	if rel == "" || filepath.IsAbs(rel) {
		return "", errors.New("configwrite: manifest backup path refused")
	}
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if !strings.HasPrefix(p, dir+string(filepath.Separator)) {
		return "", errors.New("configwrite: manifest backup path escapes backup dir")
	}
	return p, nil
}

func writeManifest(path string, m manifest) error {
	doc, err := tomledit.Parse("")
	if err != nil {
		return err
	}
	if err := doc.Insert([]string{"format"}, int64(m.Format)); err != nil {
		return err
	}
	if err := doc.Insert([]string{"timestamp"}, m.Timestamp); err != nil {
		return err
	}
	if err := doc.Insert([]string{"created_dirs"}, anyStrings(m.CreatedDirs)); err != nil {
		return err
	}
	files := make([]any, 0, len(m.Files))
	for _, e := range m.Files {
		files = append(files, map[string]any{
			"path":        e.Path,
			"agent":       e.Agent,
			"kind":        e.Kind,
			"existed":     e.Existed,
			"mode":        e.Mode,
			"root":        e.Root,
			"pre_sha256":  e.Pre,
			"post_sha256": e.Post,
			"patch":       e.Patch,
			"backup":      e.Backup,
		})
	}
	if err := doc.Insert([]string{"files"}, files); err != nil {
		return err
	}
	return canon.WriteFileAtomic(path, []byte(doc.String()), 0o600)
}

func readManifest(path string) (manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return manifest{}, fmt.Errorf("configwrite: read manifest: %w", err)
	}
	doc, err := tomledit.Parse(string(data))
	if err != nil {
		return manifest{}, errors.New("configwrite: manifest is malformed")
	}
	var m manifest
	if v, ok := doc.Get("format"); ok {
		n, _ := v.(int64)
		m.Format = int(n)
	}
	if v, ok := doc.Get("timestamp"); ok {
		m.Timestamp, _ = v.(string)
	}
	if v, ok := doc.Get("created_dirs"); ok {
		if m.CreatedDirs, err = strList(v); err != nil {
			return manifest{}, err
		}
	}
	v, _ := doc.Get("files")
	arr, _ := v.([]any)
	for _, item := range arr {
		t, ok := item.(*eval.Table)
		if !ok {
			return manifest{}, errors.New("configwrite: manifest entry is malformed")
		}
		var e manifestEntry
		e.Path = tblString(t, "path")
		e.Agent = tblString(t, "agent")
		e.Kind = tblString(t, "kind")
		e.Backup = tblString(t, "backup")
		e.Root = tblString(t, "root")
		e.Pre = tblString(t, "pre_sha256")
		e.Post = tblString(t, "post_sha256")
		e.Patch = tblString(t, "patch")
		if x, ok := t.Get("existed"); ok {
			e.Existed, _ = x.(bool)
		}
		if x, ok := t.Get("mode"); ok {
			e.Mode, _ = x.(int64)
		}
		m.Files = append(m.Files, e)
	}
	return m, nil
}

func tblString(t *eval.Table, key string) string {
	v, _ := t.Get(key)
	s, _ := v.(string)
	return s
}

func strList(v any) ([]string, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, errors.New("configwrite: manifest list is malformed")
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		s, ok := x.(string)
		if !ok {
			return nil, errors.New("configwrite: manifest list is malformed")
		}
		out = append(out, s)
	}
	return out, nil
}

// label names a change for error messages without echoing file content.
func label(c Change) string {
	if c.Path == "" {
		return c.Agent
	}
	return c.Path
}
