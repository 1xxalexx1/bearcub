// Package layouts keeps named layouts: templates of tabs, splits and agents
// that can be opened later in any directory. A layout is stored under
// $XDG_CONFIG_HOME/bearcub/layouts/<name>.toml in the workspace file schema, but
// without a path or an active tab. Tab directories are stored relative to the
// directory the layout was saved from, only when they are inside it, and are
// resolved against the directory the layout is opened in. Presets are saved by
// name only, as in workspace files; no key or environment value is written.
package layouts

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/canon"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// ErrNotFound means no layout has the name asked for.
var ErrNotFound = errors.New("layouts: no saved layout with that name")

// ErrName means a name is not usable as a layout name.
var ErrName = errors.New("layouts: invalid layout name")

// ErrExists means Save was asked not to overwrite and a layout of that name
// exists by the time the file is created.
var ErrExists = errors.New("layouts: a layout with that name exists")

// Session limits: the most tabs and panes one session may hold. Opening a
// layout that would go past them is refused (see SessionFits).
const (
	MaxSessionTabs  = 32
	MaxSessionPanes = 64
)

// SessionFits reports whether a session with tabs tabs and panes panes is within the limits.
func SessionFits(tabs, panes int) bool {
	return tabs <= MaxSessionTabs && panes <= MaxSessionPanes
}

// foldCase is true where names are compared without case: the default volumes
// on macOS. Linux file systems are case-sensitive.
var foldCase = runtime.GOOS == "darwin"

// nameRe is the rule for layout names: 1 to 64 of letters, digits, '.', '_'
// and '-', never starting with '.'.
var nameRe = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,63}$`)

const ext = ".toml"

// ValidName reports whether name may be used for a layout. The error wraps ErrName.
func ValidName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("%w: %q (use 1 to 64 letters, digits, '.', '_' or '-', not starting with '.')", ErrName, sanitize.Chrome(name))
	}
	return nil
}

// Dir is the directory layouts are stored in.
func Dir() (string, error) {
	base, err := workspace.ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "layouts"), nil
}

// Path is the file of the layout called name.
func Path(name string) (string, error) {
	if err := ValidName(name); err != nil {
		return "", err
	}
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name+ext), nil
}

// Exists reports whether a layout called name is saved.
func Exists(name string) (bool, error) {
	_, ok, err := Existing(name)
	return ok, err
}

// Existing returns the name the saved layout called name has on disk, and
// whether one exists. On a case-insensitive volume the name on disk can differ
// in case from name: it is the one to show the user.
func Existing(name string) (string, bool, error) {
	if err := ValidName(name); err != nil {
		return "", false, err
	}
	dir, err := Dir()
	if err != nil {
		return "", false, err
	}
	return findName(dir, name, foldCase)
}

// findName looks for a layout file called name in dir. With fold set, the
// match ignores case. It returns the name on disk.
func findName(dir, name string, fold bool) (string, bool, error) {
	if !fold {
		_, err := os.Stat(filepath.Join(dir, name+ext))
		switch {
		case err == nil:
			return name, true, nil
		case errors.Is(err, fs.ErrNotExist):
			return "", false, nil
		}
		return "", false, err
	}
	names, err := listNames(dir, true)
	if err != nil {
		return "", false, err
	}
	for _, n := range names {
		if strings.EqualFold(n, name) {
			return n, true, nil
		}
	}
	return "", false, nil
}

// Save writes tabs as the layout called name. With overwrite set, a layout of
// that name is replaced. Without it, the file is created only if no file of
// that name exists at the moment of creation, and ErrExists is returned when
// one does, so a layout made after a check is never replaced unasked. The
// directory is created 0700 and the file is written 0600, atomically.
func Save(name string, tabs []workspace.Tab, overwrite bool) error {
	p, err := Path(name)
	if err != nil {
		return err
	}
	data, err := workspace.EncodeLayout(tabs)
	if err != nil {
		return err
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if overwrite {
		// Write over the file that is there, under the name it has on disk.
		if real, ok, err := findName(dir, name, foldCase); err != nil {
			return err
		} else if ok {
			p = filepath.Join(dir, real+ext)
		}
		return canon.WriteFileAtomic(p, data, 0o600)
	}
	return createNew(p, data)
}

// createNew writes data to a new file p and fails with ErrExists when p
// exists. The data is first written to a temp file in the same directory, then
// hard-linked to p: the link fails if p exists, and the content is complete
// when p appears.
func createNew(p string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".bearcub-tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), p); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ErrExists
		}
		return err
	}
	return nil
}

// Load reads the layout called name. Tab directories are still relative: see Resolve.
// A file over workspace.MaxFileSize is an error.
func Load(name string) ([]workspace.Tab, error) {
	p, err := Path(name)
	if err != nil {
		return nil, err
	}
	data, err := workspace.ReadLimited(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return workspace.DecodeLayout(data)
}

// Delete removes the layout called name.
func Delete(name string) error {
	p, err := Path(name)
	if err != nil {
		return err
	}
	err = os.Remove(p)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNotFound
	}
	return err
}

// List returns the names of the saved layouts, sorted. A missing directory is
// no layouts. Files whose names are not valid layout names are skipped.
func List() ([]string, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	return listNames(dir, foldCase)
}

// listNames returns the valid layout names in dir, sorted. With fold set, two
// names that differ only in case are one layout (the first in sort order).
func listNames(dir string, fold bool) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	seen := map[string]bool{}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ext) {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ext)
		if ValidName(name) != nil {
			continue
		}
		k := name
		if fold {
			k = strings.ToLower(name)
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// FromTabs converts the tabs of a workspace saved in directory cwd into layout
// form. A tab directory inside cwd becomes relative to it; any other directory
// is dropped (the tab opens in the directory the layout is opened in). dropped
// counts the tabs whose directory was dropped. The input is not changed.
func FromTabs(tabs []workspace.Tab, cwd string) (out []workspace.Tab, dropped int) {
	for _, t := range tabs {
		nt := t
		if t.Dir != "" {
			nt.Dir = ""
			if rel, err := filepath.Rel(cwd, t.Dir); err == nil && filepath.IsLocal(rel) {
				nt.Dir = rel
			} else {
				dropped++
			}
		}
		out = append(out, nt)
	}
	return out, dropped
}

// Resolve returns tabs with their relative directories made absolute against
// base. A tab with no directory keeps "" (base itself). The input is not changed.
func Resolve(tabs []workspace.Tab, base string) []workspace.Tab {
	out := make([]workspace.Tab, len(tabs))
	for i, t := range tabs {
		out[i] = t
		if t.Dir != "" {
			out[i].Dir = filepath.Join(base, t.Dir)
		}
	}
	return out
}

// Describe is the tree of a layout for `bearcub layout show`: each tab, its
// directory, its splits and its panes, one line each.
func Describe(name string, tabs []workspace.Tab) string {
	var b strings.Builder
	fmt.Fprintf(&b, "layout %s: %d %s\n", sanitize.Chrome(name), len(tabs), plural(len(tabs), "tab", "tabs"))
	for i, t := range tabs {
		title := fmt.Sprintf("tab %d", i+1)
		if t.Name != "" {
			title += " " + sanitize.Chrome(t.Name)
		}
		if t.Dir != "" {
			title += " (dir " + sanitize.Chrome(t.Dir) + ")"
		}
		fmt.Fprintln(&b, title)
		describeNode(&b, t.Root, 1)
	}
	return b.String()
}

// describeNode writes n indented by depth levels.
func describeNode(b *strings.Builder, n *workspace.Node, depth int) {
	pad := strings.Repeat("  ", depth)
	if !n.IsLeaf() {
		fmt.Fprintf(b, "%ssplit %s %d%%\n", pad, n.Split, int(n.Ratio*100+0.5))
		describeNode(b, n.First, depth+1)
		describeNode(b, n.Second, depth+1)
		return
	}
	switch n.Kind {
	case workspace.KindPTY:
		fmt.Fprintf(b, "%sagent %s", pad, sanitize.Chrome(n.Agent))
	case workspace.KindChat:
		fmt.Fprintf(b, "%schat %s", pad, sanitize.Chrome(n.Agent))
	default:
		fmt.Fprintf(b, "%spicker", pad)
		b.WriteString("\n")
		return
	}
	if n.Custom {
		b.WriteString(" (custom)")
	}
	if n.Transport == workspace.TransportStream {
		b.WriteString(" (stream-json)")
	}
	if n.Preset != "" {
		fmt.Fprintf(b, " (preset %s)", sanitize.Chrome(n.Preset))
	}
	if n.AutoResume {
		b.WriteString(" (auto-resume)")
	}
	b.WriteString("\n")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
