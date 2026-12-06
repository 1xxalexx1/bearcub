// Package agentconfig reads, without writing anything, the instructions,
// skills and MCP server definitions of locally installed coding agents.
//
// Everything goes through the Importer's injectable filesystem functions so
// the package can be tested against fixtures. Secrets are never recorded:
// MCP env and header VALUES are dropped (env NAMES are kept), URL userinfo and
// query strings are stripped, and secret-looking CLI args are redacted. Files
// whose names look like credentials are refused before they are read.
package agentconfig

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// maxFileBytes caps every file the importer reads: instruction files, MCP
// config files and each SKILL.md. A larger file is refused, not truncated.
const maxFileBytes = 1 << 20

// ErrTooLarge is returned for a file over maxFileBytes. The file is never
// read past the cap.
var ErrTooLarge = errors.New("too large (over 1 MiB)")

// errNotRegular is returned for a path that is neither a regular file nor a
// symlink to one (FIFOs, devices, sockets, directories).
var errNotRegular = errors.New("not a regular file")

// errProjectSymlink is returned for a symlink inside the project directory. A
// cloned repository can point such a link at a file of the user's.
var errProjectSymlink = errors.New("symlink in the project directory")

// ReadFileBounded is the production ReadFile. It reads at most maxFileBytes
// and returns ErrTooLarge for anything larger, so a huge file never reaches
// memory.
func ReadFileBounded(name string) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

// Instruction scopes.
const (
	ScopeUser    = "user"
	ScopeProject = "project"
)

// Snapshot is everything imported from one agent.
type Snapshot struct {
	Agent        string
	Instructions []Instruction
	Skills       []Skill
	MCP          []MCPServer
	Warnings     []Warning
	// Sources lists every file the import of this agent read, in read order.
	Sources []string
}

// Instruction is one instruction file (CLAUDE.md, AGENTS.md, SOUL.md, ...).
// Bytes is the on-disk size; Content is cut to maxFileBytes when larger.
type Instruction struct {
	Path    string
	Scope   string
	Bytes   int
	Content string
}

// Skill is one skill directory. Description comes from its YAML frontmatter.
// Content is the SKILL.md text. Files holds every regular file of the
// directory (SKILL.md included), keyed by slash path relative to it, with
// bytes exact. A skill over the size caps is not imported at all.
type Skill struct {
	Name        string
	Path        string
	Description string
	Content     string
	Files       map[string][]byte
}

// MCPServer is one MCP server definition. EnvKeys holds env variable names
// only; values are never read into memory.
type MCPServer struct {
	Name      string
	Transport string // "stdio", "http" or "sse"
	Command   string
	Args      []string
	URL       string
	EnvKeys   []string
	// Source is the file the definition was read from.
	Source string
	// Scope is ScopeUser for home files and ScopeProject for files in the
	// project directory (a cloned repository, so untrusted).
	Scope string
	// Redacted is set when secret-looking values were removed from Args. The
	// server is then not safe to write back: its args hold "<redacted>".
	Redacted bool
}

// Importer locates and reads agent config. Use New for the real machine, or
// fill the fields by hand in tests.
//
// ProjectDir is empty for a home-only import, which is the default. Set it
// only on an explicit project opt-in: the files under it come from a cloned
// repository and are untrusted.
type Importer struct {
	Home       string
	ProjectDir string

	// ReadFile and ReadDir are the only filesystem access. Names refused by the
	// denylist (or the skill-tree tiers) never reach ReadFile.
	ReadFile func(name string) ([]byte, error)
	ReadDir  func(name string) ([]fs.DirEntry, error)

	// Stat follows symlinks. It tells a dangling symlink (target missing) from
	// a live one, and it checks the target of a home symlink. nil means
	// unknown, and symlink warnings then carry no variant.
	Stat func(name string) (fs.FileInfo, error)

	// Lstat does not follow symlinks. It decides, before ReadFile is called,
	// whether a path is a regular file: a FIFO or device would block the read
	// for ever. nil skips the type and size checks (tests with fake files).
	Lstat func(name string) (fs.FileInfo, error)

	// ReadSafe, when set, replaces the Lstat-then-ReadFile pair for every
	// file read: it checks the type of the open file, not of the name, so
	// nothing can be swapped in between (see ReadFileSafe). Production sets
	// it. nil keeps the name-based path, which tests with fake files use.
	ReadSafe func(name string, project bool) ([]byte, error)

	// read collects the files read so far; importOne cuts it per agent.
	read []string

	// Run is reserved for CLI-based probes. The importer does not shell out.
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// New returns a home-only Importer for the current user. Set ProjectDir to
// import a project's files too.
func New() (*Importer, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("agentconfig: home dir: %w", err)
	}
	return &Importer{
		Home:     home,
		ReadFile: ReadFileBounded,
		ReadSafe: ReadFileSafe,
		ReadDir:  os.ReadDir,
		Stat:     os.Stat,
		Lstat:    os.Lstat,
	}, nil
}

// ImportAll imports each named agent in order. Unknown names get a warning
// snapshot. Cancelling ctx stops later agents and marks them as cancelled.
func (i *Importer) ImportAll(ctx context.Context, agents []string) []Snapshot {
	out := make([]Snapshot, 0, len(agents))
	for _, a := range agents {
		if err := ctx.Err(); err != nil {
			out = append(out, Snapshot{Agent: a, Warnings: []Warning{{Agent: a, Kind: WarnCancelled, Message: "import cancelled: " + err.Error()}}})
			continue
		}
		out = append(out, i.importOne(a))
	}
	return out
}

func (i *Importer) importOne(agent string) (s Snapshot) {
	s = Snapshot{Agent: agent}
	from := len(i.read)
	defer func() {
		s.Sources = append([]string(nil), i.read[from:]...)
		if r := recover(); r != nil {
			// Keep the rest of the import alive. The panic value is not
			// recorded, since it could echo file content.
			s.warnf(WarnInternal, "", "internal error while importing; partial result")
		}
	}()
	switch agent {
	case "claude":
		i.importClaude(&s)
	case "codex":
		i.importCodex(&s)
	case "vibe":
		i.importVibe(&s)
	case "hermes":
		i.importHermes(&s)
	default:
		s.warnf(WarnUnknownAgent, agent, "unknown agent %q", agent)
	}
	return s
}

func (i *Importer) importClaude(s *Snapshot) {
	i.addInstruction(s, filepath.Join(i.Home, ".claude", "CLAUDE.md"), ScopeUser)
	if i.ProjectDir != "" {
		i.addInstruction(s, filepath.Join(i.ProjectDir, "CLAUDE.md"), ScopeProject)
	}
	i.scanSkills(s, filepath.Join(i.Home, ".claude", "skills"), 1)
	if i.ProjectDir != "" {
		i.importJSONMCP(s, filepath.Join(i.ProjectDir, ".mcp.json"), ScopeProject)
	}
	// User-scope servers live in ~/.claude.json next to account data. That
	// file is off limits, so the user scope is always reported as skipped.
	s.warnf(WarnNotImported, "user-scope", "user-scope Claude MCP servers not imported (stored alongside account data in ~/.claude.json)")
}

func (i *Importer) importCodex(s *Snapshot) {
	// ~/.codex/auth.json is never referenced by this package.
	i.addInstruction(s, filepath.Join(i.Home, ".codex", "AGENTS.md"), ScopeUser)
	i.scanSkills(s, filepath.Join(i.Home, ".codex", "skills"), 1)
	i.importTOMLMCP(s, filepath.Join(i.Home, ".codex", "config.toml"))
}

func (i *Importer) importVibe(s *Snapshot) {
	i.addInstruction(s, filepath.Join(i.Home, ".vibe", "AGENTS.md"), ScopeUser)
	// No skills directory was found under ~/.vibe, so none is scanned.
	i.importTOMLMCP(s, filepath.Join(i.Home, ".vibe", "config.toml"))
}

func (i *Importer) importHermes(s *Snapshot) {
	i.addInstruction(s, filepath.Join(i.Home, ".hermes", "SOUL.md"), ScopeUser)
	i.scanSkills(s, filepath.Join(i.Home, ".hermes", "skills"), 5)
	i.importHermesMCP(s, filepath.Join(i.Home, ".hermes", "config.yaml"))
}

// SecretWarning is the warning text for a file that holds a secret (see
// SecretLine). It names the file and the line, never the text.
func SecretWarning(name string, line int) string {
	if line == 0 {
		return name + ": not imported: holds secret-shaped binary content"
	}
	return fmt.Sprintf("%s: not imported: line %d holds secret-shaped text (the text is not shown)", name, line)
}

// addInstruction reads one instruction file. A missing file is not a warning.
func (i *Importer) addInstruction(s *Snapshot, name, scope string) {
	data, ok := i.loadFile(s, name, scope == ScopeProject)
	if !ok {
		return
	}
	// An instruction file is text that goes into every session, so a secret in
	// it is never imported. The warning names the file and line, not the text.
	if line, found := SecretLine(name, data); found {
		s.warnf(WarnDenylisted, filepath.Base(name), "%s", SecretWarning(name, line))
		return
	}
	s.Instructions = append(s.Instructions, Instruction{
		Path:    name,
		Scope:   scope,
		Bytes:   len(data),
		Content: string(data),
	})
}

// readFile is the path to file contents for instructions, MCP and SKILL.md. It
// refuses denylisted names before calling the injected ReadFile, and anything
// checkPath refuses. Other skill files go through readSkillTree, which applies
// the two-tier skill rules (skillNameTier) before calling ReadFile.
func (i *Importer) readFile(name string) ([]byte, error) {
	return i.readChecked(name, false, true)
}

// readChecked is the one read every import goes through. deny applies the
// credential denylist (the skill tree does its own tiering and passes false).
// project marks a file in the project directory, which is refused when it is
// a symlink. Every read is bounded by maxFileBytes.
func (i *Importer) readChecked(name string, project, deny bool) ([]byte, error) {
	if deny && denied(name) {
		return nil, ErrDenied
	}
	var data []byte
	var err error
	if i.ReadSafe != nil {
		data, err = i.ReadSafe(name, project)
	} else {
		if err := i.checkPath(name, project); err != nil {
			return nil, err
		}
		data, err = i.ReadFile(name)
	}
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileBytes {
		return nil, ErrTooLarge
	}
	i.read = append(i.read, name)
	return data, nil
}

// checkPath refuses anything that is not a regular file before it is opened.
// Home symlinks are followed to their target, which must be a regular file
// (the dotfiles case). Project symlinks are refused outright. Lstat and Stat
// are checked here, so a FIFO is never opened. A file over the cap is refused
// by size here too, so it is not read at all when the size is known.
func (i *Importer) checkPath(name string, project bool) error {
	if i.Lstat == nil {
		return nil
	}
	fi, err := i.Lstat(name)
	if err != nil {
		return err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		if project {
			return errProjectSymlink
		}
		if i.Stat == nil {
			return errNotRegular
		}
		if fi, err = i.Stat(name); err != nil {
			return err
		}
	}
	if !fi.Mode().IsRegular() {
		return errNotRegular
	}
	if fi.Size() > maxFileBytes {
		return ErrTooLarge
	}
	return nil
}

// loadFile reads a file and adds a warning for any error other than absence.
// project marks a file in the project directory.
func (i *Importer) loadFile(s *Snapshot, name string, project bool) ([]byte, bool) {
	data, err := i.readChecked(name, project, true)
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case errors.Is(err, ErrDenied):
			s.warnf(WarnDenylisted, filepath.Base(name), "%s: not read: %v", name, err)
		case errors.Is(err, ErrTooLarge):
			s.warnf(WarnTooLarge, filepath.Base(name), "%s: not imported: %v", name, err)
		case errors.Is(err, errNotRegular), errors.Is(err, errProjectSymlink):
			s.warnf(WarnNotRegular, filepath.Base(name), "%s: not imported: %v", name, err)
		default:
			s.warnf(WarnRead, filepath.Base(name), "%s: not read: %v", name, err)
		}
		return nil, false
	}
	return data, true
}

// loadText is loadFile for a home file.
func (i *Importer) loadText(s *Snapshot, name string) ([]byte, bool) {
	return i.loadFile(s, name, false)
}

// add appends w, attributed to this snapshot's agent.
func (s *Snapshot) add(w Warning) {
	w.Agent = s.Agent
	s.Warnings = append(s.Warnings, w)
}

// warnf adds a warning about this snapshot's agent. subject names the entry
// for summaries; it may be empty.
func (s *Snapshot) warnf(kind, subject, format string, args ...any) {
	s.Warnings = append(s.Warnings, Warning{Agent: s.Agent, Kind: kind, Subject: subject, Message: fmt.Sprintf(format, args...)})
}
