package configwrite

// Helpers shared by the `bearcub config` command line and the config manager
// pane. They do no I/O except ListBackups, which reads the backup directory.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// KnownAgent reports whether agent is one this package writes.
func KnownAgent(agent string) bool { return knownAgent(agent) }

// ParseAgents validates agent names. An empty list means all agents, in
// Agents order. Duplicates are dropped, keeping the first spelling.
func ParseAgents(names []string) ([]string, error) {
	if len(names) == 0 {
		return append([]string(nil), Agents...), nil
	}
	seen := map[string]bool{}
	var out []string
	for _, n := range names {
		if !knownAgent(n) {
			return nil, fmt.Errorf("unknown agent %q (want one of %s)", n, strings.Join(Agents, ", "))
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out, nil
}

// PlanAgents runs Plan for each agent and returns all changes in agent order.
func PlanAgents(store canon.Store, agents []string, home, project string) ([]Change, error) {
	var all []Change
	for _, a := range agents {
		cs, err := Plan(a, store, home, project)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", a, err)
		}
		all = append(all, cs...)
	}
	return all, nil
}

// SplitChanges separates changes by what they do: act holds creates, updates
// and deletes; conflicts and notes hold the entries Apply will not write.
func SplitChanges(cs []Change) (act, conflicts, notes []Change) {
	for _, c := range cs {
		switch c.Kind {
		case KindCreate, KindUpdate, KindDelete:
			act = append(act, c)
		case KindConflict:
			conflicts = append(conflicts, c)
		case KindUnsupported:
			notes = append(notes, c)
		}
	}
	return act, conflicts, notes
}

// CountFiles returns the number of distinct files (not directories) touched.
func CountFiles(cs []Change) int {
	seen := map[string]bool{}
	for _, c := range cs {
		if !c.Dir {
			seen[c.Path] = true
		}
	}
	return len(seen)
}

// Fingerprint identifies a set of changes by what Apply would write: paths,
// kinds and new bytes. The pane compares it between "ask" and "apply" so a
// plan that changed in between is not applied silently.
func Fingerprint(cs []Change) string {
	h := sha256.New()
	for _, c := range cs {
		fmt.Fprintf(h, "%s\x00%s\x00%t\x00%d\x00", c.Path, c.Kind, c.Dir, len(c.New))
		h.Write(c.New)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ListBackups returns the apply backup timestamps under backupRoot, oldest
// first. Only directories named like an apply timestamp are listed, so these
// are the only ones Restore accepts. A missing directory is an empty list.
// Import backups (import-<timestamp>, files only) are listed by
// ListImportBackups instead.
func ListBackups(backupRoot string) ([]string, error) {
	names, err := listDirs(backupRoot)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range names {
		if tsPattern.MatchString(n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// ListImportBackups returns the import backup directories (import-<timestamp>)
// under backupRoot, oldest first. They hold files only, with no manifest, so
// Restore cannot use them; the caller should say "restore by hand".
func ListImportBackups(backupRoot string) ([]string, error) {
	names, err := listDirs(backupRoot)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range names {
		if strings.HasPrefix(n, "import-") {
			out = append(out, n)
		}
	}
	return out, nil
}

// listDirs returns the sorted names of the directories directly under dir.
func listDirs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

// BackupAgents lists the agent subdirectories of one backup directory, which
// show what the backup covers. "(none)" when there are none.
func BackupAgents(dir string) []string {
	var out []string
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if e.IsDir() && knownAgent(e.Name()) {
			out = append(out, e.Name())
		}
	}
	if len(out) == 0 {
		return []string{"(none)"}
	}
	return out
}

// BackupRoot is where Apply keeps backups for a canonical store root.
func BackupRoot(canonRoot string) string {
	return filepath.Join(canonRoot, canon.DirBackups)
}
