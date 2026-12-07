// Package configwrite turns the canonical store (internal/canon) into each
// agent's native config: the managed instruction block, skill directories and
// MCP server entries. It has two halves:
//
//   - Plan computes Changes without touching the disk. Each Change carries the
//     old and new bytes of one file, so it can be diffed and shown first.
//   - Apply backs up every file it is about to touch, writes atomically, and
//     records a manifest. Restore puts the originals back.
//
// bearcub owns only what it marks: the block between canon.BlockBegin and
// canon.BlockEnd, skill directories with a MarkerName file, and MCP server
// entries it recorded in its ownership file. Everything else in an agent's
// config is preserved byte for byte, except where noted in the feature doc.
// Credential files are refused by the agentconfig denylist.
package configwrite

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/agentconfig"
	"github.com/1xxalexx1/bearcub/internal/canon"
)

// Change kinds. Conflict and unsupported entries are informational: Plan
// reports them so the caller can show them, and Apply refuses a batch that
// contains a conflict.
const (
	KindCreate      = "create"
	KindUpdate      = "update"
	KindDelete      = "delete"
	KindConflict    = "conflict"
	KindUnsupported = "unsupported"
)

// MarkerName is the file bearcub writes into every skill directory it manages.
const MarkerName = ".bearcub-managed"

// Agents lists the agents this package knows how to write.
var Agents = []string{"claude", "codex", "vibe", "hermes"}

// Change is one planned operation on one file (or, with Dir set, one empty
// directory to remove). Owned describes the managed section it belongs to;
// the prefixes "instructions", "mcp" and "skill" are used for that.
type Change struct {
	Agent string
	Path  string
	Kind  string
	Old   []byte
	New   []byte
	Owned string
	// Reason explains a conflict or unsupported entry.
	Reason string
	// Dir marks a directory removal (only if it is empty).
	Dir bool
	// BackupRel is the path of the backup relative to <backup>/<timestamp>/<agent>/.
	BackupRel string
	// Root is the directory Path must stay inside. Plan sets it for every
	// write. Apply refuses a write when a directory between Root and Path
	// (or Path itself) is a symlink. Root itself may be a symlink.
	Root string
}

// writes reports whether a change would modify the disk.
func writes(c Change) bool {
	switch c.Kind {
	case KindCreate, KindUpdate, KindDelete:
		return true
	}
	return false
}

func knownAgent(agent string) bool {
	for _, a := range Agents {
		if a == agent {
			return true
		}
	}
	return false
}

// Plan computes the changes that would bring agent's native config in line
// with store. home is the user's home directory; project is the project root
// for project-scope files (Claude's .mcp.json). Nothing is written.
func Plan(agent string, store canon.Store, home, project string) ([]Change, error) {
	if !knownAgent(agent) {
		return nil, fmt.Errorf("configwrite: unknown agent %q", agent)
	}
	if home == "" || !filepath.IsAbs(home) {
		return nil, errors.New("configwrite: home must be an absolute path")
	}
	if project != "" && !filepath.IsAbs(project) {
		return nil, errors.New("configwrite: project must be an absolute path")
	}
	// A missing profile means nothing for this agent, so nothing is planned for
	// it: not even removals of what bearcub wrote before. The note says how to
	// fix it.
	if _, ok := store.Profiles[agent]; !ok {
		return []Change{unsupported(agent, fmt.Sprintf("profile for %s is missing: nothing is written; add profiles/%s.toml", agent, agent))}, nil
	}
	// Only the store's own trust decides what is written. A home agent config
	// (~/.codex, ~/.vibe) is never a trust anchor: it is where the old leak
	// wrote, so a server matching it proves nothing.
	res, err := store.Resolve(agent)
	if err != nil {
		return nil, err
	}
	if err := checkPlanNames(res); err != nil {
		return nil, err
	}
	if err := checkStoreSecrets(store, res); err != nil {
		return nil, err
	}

	var out []Change
	cs, err := planInstructions(agent, res.Instructions, home)
	if err != nil {
		return nil, err
	}
	out = append(out, cs...)

	cs, err = planSkills(agent, res, home)
	if err != nil {
		return nil, err
	}
	out = append(out, cs...)

	cs, err = planMCP(agent, res, store, home, project)
	if err != nil {
		return nil, err
	}
	out = append(out, cs...)

	for i := range out {
		c := &out[i]
		if c.Path == "" {
			continue
		}
		// Only files that would be written are checked by name, as the
		// importer does. Directory names and conflict entries (which are never
		// written) are not: a skill named after a denylisted word such as
		// "agent-session-monitoring" must not stop the whole plan.
		if writes(*c) && !c.Dir && agentconfig.Denied(c.Path) {
			return nil, fmt.Errorf("configwrite: refusing denylisted path %s", filepath.Base(c.Path))
		}
		if writes(*c) && !c.Dir {
			// The same check Apply makes, on the same bytes: whatever Plan
			// accepts, Apply accepts. The store checks above name the file
			// and line; this one catches anything they did not see.
			hs, err := changeHunks(*c)
			if err != nil {
				return nil, fmt.Errorf("configwrite: %s: %w", filepath.Base(c.Path), err)
			}
			if patchHoldsSecret(hs) {
				return nil, fmt.Errorf("configwrite: %s: would write or replace a line that holds secret-shaped text; bearcub does not write secrets into its own sections (the text is not shown)", filepath.Base(c.Path))
			}
		}
		if writes(*c) {
			if err := checkWritable(*c); err != nil {
				return nil, err
			}
			c.Root = writeRoot(c.Path, home, project, store.Root)
			if c.Root == "" {
				return nil, fmt.Errorf("configwrite: %s: no directory to check writes against", c.Agent)
			}
			if err := canon.CheckNoSymlinkBelow(c.Root, c.Path); err != nil {
				return nil, fmt.Errorf("configwrite: %s: %w", c.Agent, err)
			}
		}
		c.BackupRel = backupRel(home, store.Root, c.Path)
	}
	return out, nil
}

// checkPlanNames validates the names and paths that end up in file paths or
// config keys. The store is normally validated on load, but Plan does not
// trust its input: a hand-built store must not reach the disk with "../" in it.
func checkPlanNames(res canon.Resolved) error {
	for _, sk := range res.Skills {
		if !canon.ValidName(sk.Name) {
			return fmt.Errorf("configwrite: invalid skill name %q", sk.Name)
		}
		for rel := range sk.Files {
			if err := canon.CheckRelPath(rel); err != nil {
				return fmt.Errorf("configwrite: skill %q: %w", sk.Name, err)
			}
		}
	}
	for _, m := range res.MCP {
		if !canon.ValidMCPName(m.Name) {
			return fmt.Errorf("configwrite: invalid MCP server name %q", m.Name)
		}
	}
	return nil
}

// checkStoreSecrets refuses a store whose prompts or skill files hold text
// that looks like a secret. The importer never stores such text, so it was
// written by hand, and it would reach an agent's config. The error names the
// file and line, never the text.
func checkStoreSecrets(store canon.Store, res canon.Resolved) error {
	for _, name := range res.PromptNames {
		rel := canon.DirPrompts + "/" + name + ".md"
		if line, found := agentconfig.SecretLine(name+".md", []byte(store.Prompts[name])); found {
			return secretError(rel, line)
		}
	}
	for _, sk := range res.Skills {
		for _, rel := range sortedMapKeys(sk.Files) {
			if line, found := agentconfig.SecretLine(rel, sk.Files[rel]); found {
				return secretError(canon.DirSkills+"/"+sk.Name+"/"+rel, line)
			}
		}
	}
	return nil
}

func secretError(rel string, line int) error {
	if line == 0 {
		return fmt.Errorf("configwrite: %s holds secret-shaped binary content; remove it from the store before planning", rel)
	}
	return fmt.Errorf("configwrite: %s line %d holds secret-shaped text; remove it from the store before planning (the text is not shown)", rel, line)
}

// writeRoot returns the directory that a write to p must stay inside: the
// canonical root for bearcub's own state, the project for .mcp.json, or the
// agent's top-level directory under home (for example ~/.claude). Those roots
// may be symlinks, as dotfile setups often make them; nothing below them may be.
func writeRoot(p, home, project, canonRoot string) string {
	if canonRoot != "" {
		if _, ok := under(canonRoot, p); ok {
			return canonRoot
		}
	}
	if project != "" {
		if _, ok := under(project, p); ok {
			return project
		}
	}
	if rel, ok := under(home, p); ok {
		first, _, _ := strings.Cut(rel, "/")
		return filepath.Join(home, first)
	}
	return ""
}

// Drift reports whether bearcub's managed parts of agent's config (the
// instruction block or its MCP entries) differ from what store would write.
// It compares against the store, not against the last apply, so before the
// first apply it is true whenever the store has something to write.
func Drift(agent string, store canon.Store, home, project string) (bool, error) {
	changes, err := Plan(agent, store, home, project)
	if err != nil {
		return false, err
	}
	for _, c := range changes {
		switch c.Kind {
		case KindCreate, KindUpdate, KindDelete:
		default:
			continue
		}
		if strings.HasPrefix(c.Owned, "instructions") || strings.HasPrefix(c.Owned, "mcp") {
			return true, nil
		}
	}
	return false, nil
}

// instructionPath is the agent's user-scope instruction file.
func instructionPath(agent, home string) string {
	switch agent {
	case "claude":
		return filepath.Join(home, ".claude", "CLAUDE.md")
	case "codex":
		return filepath.Join(home, ".codex", "AGENTS.md")
	case "vibe":
		return filepath.Join(home, ".vibe", "AGENTS.md")
	default: // hermes
		return filepath.Join(home, ".hermes", "SOUL.md")
	}
}

// skillsDir is where skills are written, if bearcub supports writing them for
// this agent.
func skillsDir(agent, home string) (string, bool) {
	switch agent {
	case "claude":
		return filepath.Join(home, ".claude", "skills"), true
	case "codex":
		return filepath.Join(home, ".codex", "skills"), true
	}
	return "", false
}

// readTarget reads a file for planning or backup. A missing file is not an
// error. A symlink or non-regular file is, because writing through it could
// touch something bearcub does not own.
func readTarget(p string) (data []byte, exists bool, err error) {
	info, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, true, fmt.Errorf("configwrite: %s is not a regular file", filepath.Base(p))
	}
	data, err = os.ReadFile(p)
	if err != nil {
		return nil, true, err
	}
	return data, true, nil
}

func conflict(agent, path, reason string) Change {
	return Change{Agent: agent, Path: path, Kind: KindConflict, Reason: reason}
}

func unsupported(agent, reason string) Change {
	return Change{Agent: agent, Kind: KindUnsupported, Reason: reason}
}

// backupRel gives the backup layout for one target: paths under the canonical
// root go to _canon, paths under home keep their home-relative path, and
// anything else goes to _external.
func backupRel(home, canonRoot, p string) string {
	if canonRoot != "" {
		if rel, ok := under(canonRoot, p); ok {
			return "_canon/" + rel
		}
	}
	if rel, ok := under(home, p); ok {
		return rel
	}
	return "_external/" + strings.TrimPrefix(filepath.ToSlash(p), "/")
}

// under returns p relative to base, when p is inside base.
func under(base, p string) (string, bool) {
	rel, err := filepath.Rel(base, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}
