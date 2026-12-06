package agentconfig

import (
	"io/fs"
	"os"
	"path/filepath"
)

// Candidate is one path an import would look at, as it is on disk now. It is
// listed by Lstat alone: nothing is opened or read.
type Candidate struct {
	Agent string
	Scope string // ScopeUser, or ScopeProject for a file in the project directory
	Path  string
	Kind  string // "file", "dir", "symlink" or "other" (FIFO, device, socket)
	Size  int64  // bytes, for a file; 0 otherwise
}

// Candidates lists the paths that ImportAll reads for agents and that exist,
// with their type and size. Project paths are listed only when claude is one
// of the agents, since only the claude import reads the project directory.
// The list is the one the CLI shows before anything is read. A test checks it
// against the paths the importer actually opens.
func Candidates(home, project string, agents []string) []Candidate {
	var out []Candidate
	for _, a := range agents {
		for _, p := range candidatePaths(home, project, a) {
			if c, ok := lstatCandidate(a, p); ok {
				out = append(out, c)
			}
		}
	}
	return out
}

// candidatePath is one path of an agent's import with its scope.
type candidatePath struct {
	path, scope string
}

// candidatePaths is the table of paths each agent's import reads. It mirrors
// importClaude, importCodex, importVibe and importHermes. Skill directories are
// listed as one entry each.
func candidatePaths(home, project, agent string) []candidatePath {
	h := func(parts ...string) string { return filepath.Join(append([]string{home}, parts...)...) }
	switch agent {
	case "claude":
		out := []candidatePath{
			{h(".claude", "CLAUDE.md"), ScopeUser},
			{h(".claude", "skills"), ScopeUser},
		}
		if project != "" {
			out = append(out,
				candidatePath{filepath.Join(project, "CLAUDE.md"), ScopeProject},
				candidatePath{filepath.Join(project, ".mcp.json"), ScopeProject})
		}
		return out
	case "codex":
		return []candidatePath{
			{h(".codex", "AGENTS.md"), ScopeUser},
			{h(".codex", "skills"), ScopeUser},
			{h(".codex", "config.toml"), ScopeUser},
		}
	case "vibe":
		return []candidatePath{
			{h(".vibe", "AGENTS.md"), ScopeUser},
			{h(".vibe", "config.toml"), ScopeUser},
		}
	case "hermes":
		return []candidatePath{
			{h(".hermes", "SOUL.md"), ScopeUser},
			{h(".hermes", "skills"), ScopeUser},
			{h(".hermes", "config.yaml"), ScopeUser},
		}
	}
	return nil
}

// lstatCandidate describes one path. A missing path is not a candidate, and
// any other Lstat error leaves it out too: the import reports those itself.
func lstatCandidate(agent string, cp candidatePath) (Candidate, bool) {
	if cp.path == "" {
		return Candidate{}, false
	}
	fi, err := os.Lstat(cp.path)
	if err != nil {
		return Candidate{}, false
	}
	c := Candidate{Agent: agent, Scope: cp.scope, Path: cp.path}
	switch mode := fi.Mode(); {
	case mode&fs.ModeSymlink != 0:
		c.Kind = "symlink"
	case mode.IsDir():
		c.Kind = "dir"
	case mode.IsRegular():
		c.Kind = "file"
		c.Size = fi.Size()
	default:
		c.Kind = "other"
	}
	return c, true
}
