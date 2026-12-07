package configwrite

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/agentconfig"
	"github.com/1xxalexx1/bearcub/internal/canon"
)

var errSymlinkInTree = errors.New("symlink inside managed tree")

// planSkills plans the skill directories for agent. A skill directory bearcub
// owns has a MarkerName file. A same-named directory without the marker is a
// conflict, and it is never modified or removed. Managed directories that are
// no longer in the profile are removed, except for files bearcub did not write:
// those are reported as kept and stay where they are.
func planSkills(agent string, res canon.Resolved, home string) ([]Change, error) {
	root, ok := skillsDir(agent, home)
	if !ok {
		if len(res.Skills) > 0 {
			return []Change{unsupported(agent, "skills: writing skills is not supported for "+agent+" yet")}, nil
		}
		return nil, nil
	}

	var out []Change
	desired := map[string]bool{}
	for _, sk := range res.Skills {
		desired[sk.Name] = true
	}
	for _, sk := range res.Skills {
		cs, err := planSkill(agent, root, sk)
		if err != nil {
			return nil, err
		}
		out = append(out, cs...)
	}

	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("configwrite: skills dir: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || desired[name] {
			continue
		}
		dir := filepath.Join(root, name)
		if !managedDir(dir) {
			continue
		}
		files, dirs, err := walkTree(dir)
		if err != nil {
			out = append(out, conflict(agent, dir, "managed skill "+name+" contains a symlink; not removed"))
			continue
		}
		if junk := junkFiles(files); len(junk) > 0 {
			out = append(out, conflict(agent, dir, "managed skill "+name+" holds files bearcub does not own (e.g. "+junk[0]+"); not removed"))
			continue
		}
		recorded, err := recordedFiles(files)
		if err != nil {
			return nil, err
		}
		owned := "skill " + name + " (no longer in profile)"
		kept := false
		for _, rel := range sortedMapKeys(files) {
			// The marker is bearcub's by definition; every other file needs the record.
			if rel != MarkerName && !recorded[rel] {
				kept = true
				out = append(out, keptFile(agent, files[rel]))
				continue
			}
			old, _, err := readTarget(files[rel])
			if err != nil {
				return nil, err
			}
			out = append(out, Change{Agent: agent, Path: files[rel], Kind: KindDelete, Old: old, Owned: owned})
		}
		if kept {
			// A directory with a file bearcub did not write stays, with its
			// files: removing it would leave the user's file alone anyway.
			continue
		}
		for _, d := range dirs { // deepest first
			out = append(out, Change{Agent: agent, Path: d, Kind: KindDelete, Dir: true, Owned: owned})
		}
		out = append(out, Change{Agent: agent, Path: dir, Kind: KindDelete, Dir: true, Owned: owned})
	}
	return out, nil
}

// keptFile reports a file in a managed skill directory that bearcub did not write.
func keptFile(agent, p string) Change {
	return Change{Agent: agent, Path: p, Kind: KindUnsupported,
		Reason: "kept: " + filepath.Base(p) + " (not from the store)"}
}

// The marker lists the skill files bearcub wrote into its directory: one line
// per file, "file " followed by the path as a Go-quoted string, so a name with
// odd characters stays on one line. Plan rewrites it whenever the skill's
// files change, and it goes with the directory. A marker in the older layout
// (no file lines) records nothing, so the files it covers are kept.
const markerFilePrefix = "file "

// markerText is the marker content for skill name holding the files rels.
func markerText(name string, rels []string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "managed by bearcub: skill %s\n", name)
	for _, rel := range rels {
		fmt.Fprintf(&b, "%s%s\n", markerFilePrefix, strconv.Quote(rel))
	}
	return []byte(b.String())
}

// markerRecord returns the file paths a marker's content lists.
func markerRecord(data []byte) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		rest, ok := strings.CutPrefix(line, markerFilePrefix)
		if !ok {
			continue
		}
		if rel, err := strconv.Unquote(rest); err == nil {
			out[rel] = true
		}
	}
	return out
}

// recordedFiles reads the marker of a walked managed directory and returns the
// files it records. The marker is always present for a managed directory.
func recordedFiles(files map[string]string) (map[string]bool, error) {
	p, ok := files[MarkerName]
	if !ok {
		return map[string]bool{}, nil
	}
	data, _, err := readTarget(p)
	if err != nil {
		return nil, err
	}
	return markerRecord(data), nil
}

// planSkill plans one canonical skill. Its marker is set to list every file
// the skill will hold, so the next plan knows which of them bearcub wrote.
func planSkill(agent, root string, sk canon.Skill) ([]Change, error) {
	dir := filepath.Join(root, sk.Name)
	want := map[string][]byte{}
	var rels []string
	for rel, data := range sk.Files {
		if rel == MarkerName {
			return nil, fmt.Errorf("configwrite: skill %q uses the reserved file name %s", sk.Name, MarkerName)
		}
		want[rel] = data
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	want[MarkerName] = markerText(sk.Name, rels)
	owned := "skill " + sk.Name

	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		var out []Change
		for _, rel := range sortedBytesKeys(want) {
			out = append(out, Change{Agent: agent, Path: filepath.Join(dir, filepath.FromSlash(rel)),
				Kind: KindCreate, New: want[rel], Owned: owned})
		}
		return out, nil
	case err != nil:
		return nil, err
	case !info.IsDir() || info.Mode()&fs.ModeSymlink != 0:
		return []Change{conflict(agent, dir, "path exists and is not a plain directory")}, nil
	}
	if !managedDir(dir) {
		return adoptOrConflict(agent, dir, want, owned)
	}
	files, _, err := walkTree(dir)
	if err != nil {
		return []Change{conflict(agent, dir, "managed skill contains a symlink; not modified")}, nil
	}
	recorded, err := recordedFiles(files)
	if err != nil {
		return nil, err
	}

	// A file that the store wants, but that the marker does not record, was
	// not written by bearcub. It is never overwritten: it is a conflict, and the
	// rest of the skill is planned as usual. The marker then lists only the
	// files bearcub keeps, so the skipped file stays unrecorded until the user
	// removes it.
	var out []Change
	skipped := map[string]bool{}
	for _, rel := range sortedBytesKeys(want) {
		if rel == MarkerName {
			continue
		}
		if _, ok := files[rel]; ok && !recorded[rel] {
			skipped[rel] = true
			out = append(out, conflict(agent, filepath.Join(dir, filepath.FromSlash(rel)),
				rel+" exists and was not written by bearcub; rename or remove it, or delete it to let bearcub write the store version"))
			delete(want, rel)
		}
	}
	if len(skipped) > 0 {
		var kept []string
		for rel := range want {
			if rel != MarkerName {
				kept = append(kept, rel)
			}
		}
		sort.Strings(kept)
		want[MarkerName] = markerText(sk.Name, kept)
	}

	for _, rel := range sortedBytesKeys(want) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		have, ok := files[rel]
		if !ok {
			out = append(out, Change{Agent: agent, Path: p, Kind: KindCreate, New: want[rel], Owned: owned})
			continue
		}
		old, _, err := readTarget(have)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(old, want[rel]) {
			out = append(out, Change{Agent: agent, Path: p, Kind: KindUpdate, Old: old, New: want[rel], Owned: owned})
		}
	}
	for _, rel := range sortedMapKeys(files) {
		if _, keep := want[rel]; keep || skipped[rel] || junkPath(rel) {
			continue
		}
		if !recorded[rel] {
			out = append(out, keptFile(agent, files[rel]))
			continue
		}
		old, _, err := readTarget(files[rel])
		if err != nil {
			return nil, err
		}
		out = append(out, Change{Agent: agent, Path: files[rel], Kind: KindDelete, Old: old, Owned: owned})
	}
	return out, nil
}

// managedDir reports whether dir carries bearcub's marker file.
func managedDir(dir string) bool {
	info, err := os.Lstat(filepath.Join(dir, MarkerName))
	return err == nil && info.Mode().IsRegular()
}

// walkTree lists the regular files under dir, keyed by slash path relative to
// dir, plus the subdirectories (deepest first). A symlink anywhere in the
// tree is an error.
func walkTree(dir string) (files map[string]string, dirs []string, err error) {
	files = map[string]string{}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			return errSymlinkInTree
		case d.IsDir():
			dirs = append(dirs, p)
		case d.Type().IsRegular():
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			files[filepath.ToSlash(rel)] = p
		}
		return nil
	})
	sort.SliceStable(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	return files, dirs, err
}

func sortedMapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedBytesKeys(m map[string][]byte) []string { return sortedMapKeys(m) }

// adoptOrConflict handles a same-named directory that bearcub did not create.
// When its file tree is byte-identical to the canonical skill, bearcub adopts it
// by writing only the marker: the content is already what bearcub would write.
// Any other content stays a conflict and is never touched.
func adoptOrConflict(agent, dir string, want map[string][]byte, owned string) ([]Change, error) {
	reason := "skill directory exists and is not managed by bearcub (no " + MarkerName + ")"
	files, _, err := walkTree(dir)
	if err != nil {
		return []Change{conflict(agent, dir, reason)}, nil
	}
	// Junk the importer never copies (hidden dirs, __pycache__, node_modules)
	// does not count towards identity; it stays where it is.
	for rel := range files {
		if junkPath(rel) {
			delete(files, rel)
		}
	}
	if len(files) != len(want)-1 { // want includes the marker; the dir must not have it
		return []Change{conflict(agent, dir, reason)}, nil
	}
	for rel, data := range want {
		if rel == MarkerName {
			continue
		}
		p, ok := files[rel]
		if !ok {
			return []Change{conflict(agent, dir, reason)}, nil
		}
		have, _, err := readTarget(p)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(have, data) {
			return []Change{conflict(agent, dir, reason)}, nil
		}
	}
	return []Change{{Agent: agent, Path: filepath.Join(dir, MarkerName), Kind: KindCreate,
		New: want[MarkerName], Owned: "adopt existing identical skill"}}, nil
}

// junkPath reports whether a slash path lies inside a directory the importer
// never copies. See agentconfig.SkipSkillPath.
func junkPath(rel string) bool { return agentconfig.SkipSkillPath(rel) }

// junkFiles returns the junk paths in a walked tree, sorted.
func junkFiles(files map[string]string) []string {
	var out []string
	for rel := range files {
		if junkPath(rel) {
			out = append(out, rel)
		}
	}
	sort.Strings(out)
	return out
}
