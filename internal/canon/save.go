package canon

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	tomledit "github.com/npikall/toml-edit"

	"github.com/1xxalexx1/bearcub/internal/agentconfig"
)

// SaveOptions controls Save.
type SaveOptions struct {
	// Overwrite lets Save replace files that already exist under the root.
	// Without it, any existing target makes Save fail before writing anything.
	Overwrite bool
}

// Save writes the store under root. Every file is checked first: an existing
// file is refused unless opts.Overwrite is set, and symlinks are always
// refused. Only then are files written. Files under root that the store does
// not mention are left alone.
func (s Store) Save(root string, opts SaveOptions) error {
	_, _, err := s.save(root, opts)
	return err
}

// SaveWithBackups is Save, and it also returns the directory that holds copies
// of the files an overwrite replaced ("" when none) and their paths under root.
func (s Store) SaveWithBackups(root string, opts SaveOptions) (backupDir string, backed []string, err error) {
	return s.save(root, opts)
}

// Directories and files that Save creates are private: the canonical store
// holds the user's prompts and skills, and no other user should read them.
const (
	dirPerm  fs.FileMode = 0o700
	filePerm fs.FileMode = 0o600
)

// save is Save, and it also reports what an overwrite replaced. backupDir is
// the directory holding copies of the files that were overwritten ("" when
// none were), and backed lists those files by their path under root.
//
// With Overwrite, each existing file that would change is copied to
// <root>/backups/import-<timestamp>/<path> before anything is written. A file
// that holds secret-shaped text is refused before any write, and nothing is
// copied or overwritten: a backup of a secret would keep it on disk.
func (s Store) save(root string, opts SaveOptions) (backupDir string, backed []string, err error) {
	if root == "" {
		return "", nil, errors.New("canon: empty root")
	}
	if err := s.Validate(); err != nil {
		return "", nil, err
	}
	files, err := s.encode()
	if err != nil {
		return "", nil, err
	}

	paths := sortedKeys(files)
	// Every file is checked, new or old, before anything is written: a new
	// store file that holds a secret is refused just as an old one is.
	for _, rel := range paths {
		if line, secret := agentconfig.SecretLine(rel, files[rel]); secret {
			return "", nil, fmt.Errorf("canon: %s holds secret-shaped text (%s): not written; remove the secret from the store", rel, secretWhere(line))
		}
	}
	var replaced []string
	for _, rel := range paths {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := CheckNoSymlinkBelow(root, p); err != nil {
			return "", nil, fmt.Errorf("canon: %s: %w", rel, err)
		}
		info, err := os.Lstat(p)
		switch {
		case err == nil:
			if info.Mode()&fs.ModeSymlink != 0 {
				return "", nil, fmt.Errorf("canon: refusing to write through symlink %s", rel)
			}
			if !opts.Overwrite {
				return "", nil, fmt.Errorf("canon: refusing to overwrite %s (set Overwrite to replace)", rel)
			}
			replaced = append(replaced, rel)
		case errors.Is(err, fs.ErrNotExist):
		default:
			return "", nil, fmt.Errorf("canon: stat %s: %w", rel, err)
		}
	}

	// Check every file that is about to be replaced before writing anything.
	// priors keeps each one's bytes and mode, so a failed set can be undone.
	olds := map[string][]byte{}
	priors := map[string]prior{}
	for _, rel := range replaced {
		p := filepath.Join(root, filepath.FromSlash(rel))
		old, err := os.ReadFile(p)
		if err != nil {
			return "", nil, fmt.Errorf("canon: read %s: %w", rel, err)
		}
		info, err := os.Stat(p)
		if err != nil {
			return "", nil, fmt.Errorf("canon: stat %s: %w", rel, err)
		}
		priors[rel] = prior{data: old, mode: info.Mode().Perm()}
		if line, secret := agentconfig.SecretLine(rel, old); secret {
			return "", nil, fmt.Errorf("canon: %s holds secret-shaped text (%s): not backed up or overwritten; remove the secret from the file, then run import again", rel, secretWhere(line))
		}
		if !bytes.Equal(old, files[rel]) {
			olds[rel] = old
		}
	}

	if len(olds) > 0 {
		backupDir = filepath.Join(root, DirBackups, "import-"+time.Now().Format("20060102-150405.000000000"))
		if err := CheckNoSymlinkBelow(root, backupDir); err != nil {
			return "", nil, fmt.Errorf("canon: backups: %w", err)
		}
		if err := os.MkdirAll(filepath.Join(root, DirBackups), dirPerm); err != nil {
			return "", nil, fmt.Errorf("canon: backups: %w", err)
		}
		if err := os.Mkdir(backupDir, dirPerm); err != nil {
			return "", nil, fmt.Errorf("canon: backups: %w", err)
		}
		for _, rel := range sortedKeys(olds) {
			dst := filepath.Join(backupDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(dst), dirPerm); err != nil {
				return "", nil, fmt.Errorf("canon: backup %s: %w", rel, err)
			}
			if err := WriteFileAtomic(dst, olds[rel], filePerm); err != nil {
				return "", nil, fmt.Errorf("canon: backup %s: %w", rel, err)
			}
			backed = append(backed, rel)
		}
	}

	if err := commitSet(root, paths, files, priors); err != nil {
		return backupDir, backed, err
	}
	return backupDir, backed, nil
}

// renameFile is the rename commitSet uses. It is a variable so a test can make
// a rename fail part-way through a set.
var renameFile = os.Rename

// commitSet writes the store's files as one set. Phase one writes every file to
// a temp file beside its target. Phase two renames them into place in sorted
// order. If any step fails, the temp files that were not renamed are removed,
// and every target already renamed is put back: an existing file gets its
// in-memory bytes from priors (with its mode), and a new file is removed. So a
// failed Save leaves the store as it was, apart from the import backup, which
// is kept.
func commitSet(root string, paths []string, files map[string][]byte, priors map[string]prior) error {
	temps := map[string]string{} // rel -> temp path, until it is renamed
	fail := func(err error) error {
		for _, tmp := range temps {
			_ = os.Remove(tmp)
		}
		return err
	}
	for _, rel := range paths {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), dirPerm); err != nil {
			return fail(fmt.Errorf("canon: mkdir for %s: %w", rel, err))
		}
		tmp, err := stageFile(p, files[rel], filePerm)
		if err != nil {
			return fail(fmt.Errorf("canon: write %s: %w", rel, err))
		}
		temps[rel] = tmp
	}

	var renamed []string
	for _, rel := range paths {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := renameFile(temps[rel], p); err != nil {
			// The temp of the failed rename is still in temps, so fail removes it.
			err = fmt.Errorf("canon: write %s: %w", rel, err)
			if rbErr := rollbackSet(root, renamed, priors); rbErr != nil {
				err = errors.Join(err, rbErr)
			}
			return fail(err)
		}
		delete(temps, rel)
		renamed = append(renamed, rel)
	}
	return nil
}

// prior is a file's state before Save: its bytes and mode, for a rollback.
type prior struct {
	data []byte
	mode fs.FileMode
}

// rollbackSet undoes the renames in reverse order. An existing file gets its
// prior bytes and mode back; a file that did not exist is removed.
func rollbackSet(root string, renamed []string, priors map[string]prior) error {
	var errs []error
	for i := len(renamed) - 1; i >= 0; i-- {
		rel := renamed[i]
		p := filepath.Join(root, filepath.FromSlash(rel))
		pr, existed := priors[rel]
		if !existed {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, fmt.Errorf("canon: rollback %s: %w", rel, err))
			}
			continue
		}
		if err := WriteFileAtomic(p, pr.data, pr.mode); err != nil {
			errs = append(errs, fmt.Errorf("canon: rollback %s: %w", rel, err))
		}
	}
	return errors.Join(errs...)
}

// stageFile writes data to a new temp file beside path, with perm, and returns
// its name. The temp is not renamed here; commitSet does that as part of the set.
func stageFile(path string, data []byte, perm fs.FileMode) (string, error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".bearcub-tmp-*")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	fail := func(err error) (string, error) {
		_ = tmp.Close()
		_ = os.Remove(name)
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(perm); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// secretWhere says where a secret is, without the text: a line, or binary content.
func secretWhere(line int) string {
	if line == 0 {
		return "binary content"
	}
	return fmt.Sprintf("line %d", line)
}

// CheckNoSymlinkBelow refuses p when any directory between root and p, or p
// itself, is a symlink. root itself is not checked: it is the directory the
// caller already chose, and it may legitimately be a symlink (a dotfiles
// directory). Missing components are fine, since nothing can be behind them.
// p must lie inside root.
func CheckNoSymlinkBelow(root, p string) error {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path is outside its root")
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	cur := root
	for _, part := range parts {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("refusing to write through symlink %s", filepath.ToSlash(strings.TrimPrefix(cur, root)))
		}
	}
	return nil
}

// encode renders every file of the store, keyed by its slash path under the
// root.
func (s Store) encode() (map[string][]byte, error) {
	out := map[string][]byte{}
	for name, body := range s.Prompts {
		out[DirPrompts+"/"+name+".md"] = []byte(body)
	}
	for name, sk := range s.Skills {
		for rel, data := range sk.Files {
			out[DirSkills+"/"+name+"/"+rel] = data
		}
	}
	// mcp.toml is always written, even with no servers: its format key tells
	// a later load that the servers' scopes are recorded.
	data, err := encodeMCP(s.MCP)
	if err != nil {
		return nil, err
	}
	out[FileMCP] = data
	for agent, p := range s.Profiles {
		data, err := encodeProfile(p)
		if err != nil {
			return nil, fmt.Errorf("canon: profile %s: %w", agent, err)
		}
		out[DirProfiles+"/"+agent+".toml"] = data
	}
	return out, nil
}

func encodeMCP(servers map[string]MCPServer) ([]byte, error) {
	doc, err := tomledit.Parse("")
	if err != nil {
		return nil, err
	}
	if err := doc.Insert([]string{"format"}, FormatVersion); err != nil {
		return nil, err
	}
	for _, name := range sortedKeys(servers) {
		m := servers[name]
		at := func(key string) []string { return []string{"servers", name, key} }
		if m.Transport != "" {
			if err := doc.Insert(at("transport"), m.Transport); err != nil {
				return nil, err
			}
		}
		if m.Command != "" {
			if err := doc.Insert(at("command"), m.Command); err != nil {
				return nil, err
			}
		}
		if len(m.Args) > 0 {
			if err := doc.Insert(at("args"), anyStrings(m.Args)); err != nil {
				return nil, err
			}
		}
		if m.URL != "" {
			if err := doc.Insert(at("url"), m.URL); err != nil {
				return nil, err
			}
		}
		if len(m.EnvKeys) > 0 {
			if err := doc.Insert(at("env_keys"), anyStrings(m.EnvKeys)); err != nil {
				return nil, err
			}
		}
		if m.Source != "" {
			if err := doc.Insert(at("source"), m.Source); err != nil {
				return nil, err
			}
		}
		// The user scope is the default in a format-2 store, so only the
		// other two scopes are written.
		if m.IsProject() || m.IsUnknown() {
			if err := doc.Insert(at("scope"), m.Scope); err != nil {
				return nil, err
			}
		}
		if m.AllowGlobal {
			if err := doc.Insert(at("allow_global"), true); err != nil {
				return nil, err
			}
		}
		if m.Redacted {
			if err := doc.Insert(at("redacted"), true); err != nil {
				return nil, err
			}
		}
	}
	return []byte(doc.String()), nil
}

func encodeProfile(p Profile) ([]byte, error) {
	doc, err := tomledit.Parse("")
	if err != nil {
		return nil, err
	}
	// Every key is written, so a nil list is written as an empty one: an
	// absent key means nothing (see Store.Resolve), and the file says so.
	for key, list := range map[string][]string{"prompts": p.Prompts, "skills": p.Skills, "mcp": p.MCP} {
		if err := doc.Insert([]string{key}, anyStrings(list)); err != nil {
			return nil, err
		}
	}
	return []byte(doc.String()), nil
}

func anyStrings(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

// WriteFileAtomic writes data to a temp file in the same directory, sets perm,
// and renames it over path. A failed write leaves path as it was.
func WriteFileAtomic(path string, data []byte, perm fs.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".bearcub-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(perm); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
