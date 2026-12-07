// Package canon is the canonical bearcub config store under
// $XDG_CONFIG_HOME/bearcub (default ~/.config/bearcub): shared prompts, skills,
// the MCP server list, and per-agent profiles that pick from them.
//
// The store holds no secrets. MCP servers record env variable NAMES only.
// Writing to agent config files is internal/configwrite's job, not this
// package's.
package canon

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/agentconfig"
)

// Canonical file and directory names.
const (
	DirPrompts  = "prompts"
	DirSkills   = "skills"
	DirProfiles = "profiles"
	DirState    = "state"
	DirBackups  = "backups"
	FileMCP     = "mcp.toml"
	FileSkill   = "SKILL.md"
)

// Store is an in-memory canonical config. Root is the directory it was loaded
// from or will be saved to; it is empty for a store built by FromSnapshots.
type Store struct {
	Root     string
	Prompts  map[string]string
	Skills   map[string]Skill
	MCP      map[string]MCPServer
	Profiles map[string]Profile
	// Warnings collects non-fatal problems found while loading or importing.
	Warnings []agentconfig.Warning
	// Sources lists the files an import read. It is not saved.
	Sources []string
	// Kept lists the names of untrusted MCP servers (unknown or project scope)
	// that a forced import kept as they were on disk, in place of a fresh copy
	// of the same name or definition. The preview names them. It is not saved.
	Kept []string
	// KeptDiffers maps a name in Kept to where the fresh copy that was dropped
	// came from ("home" or "project"), only when that fresh definition differs
	// from the kept entry. The preview says the copy was not imported. It is
	// not saved.
	KeptDiffers map[string]string
}

// Skill is one canonical skill: every file of its directory, keyed by the
// slash-separated path relative to the skill directory. Files[FileSkill] is
// required.
type Skill struct {
	Name  string
	Files map[string][]byte
}

// MCPServer is one canonical MCP server definition. EnvKeys holds variable
// names only.
type MCPServer struct {
	Name      string
	Transport string // "stdio", "http" or "sse"
	Command   string
	Args      []string
	URL       string
	EnvKeys   []string
	// Source is the file the definition was imported from ("" for a server
	// written by hand).
	Source string
	// Scope is ScopeUser, ScopeProject, or ScopeUnknown. In a format-2 store a
	// missing scope means ScopeUser (hand-written means trusted). In an older
	// store a missing scope means ScopeUnknown: it was written before scopes
	// existed, so nothing says where it came from. An unknown server is never
	// written to a global target until `bearcub config trust` makes it user.
	Scope string
	// AllowGlobal is the explicit opt-in that lets a project-scoped server
	// reach global targets (~/.codex, ~/.vibe). Only mcp.toml sets it.
	AllowGlobal bool
	// Redacted means secret-looking values were removed from Args when the
	// server was imported, so Args holds "<redacted>" in places. configwrite
	// never writes such a server back; the agent's own config owns it.
	Redacted bool
}

// Server scopes. See MCPServer.Scope for when each one is the default.
const (
	ScopeUser    = agentconfig.ScopeUser
	ScopeProject = agentconfig.ScopeProject
	ScopeUnknown = "unknown"
)

// FormatVersion is the mcp.toml format this package writes. Version 2 added
// scopes and the format key itself: a store without the key is version 1.
const FormatVersion = 2

// IsProject reports whether the server came from a project directory, which
// is a cloned repository and so not trusted with a user's global config.
func (m MCPServer) IsProject() bool { return m.Scope == ScopeProject }

// IsUnknown reports whether the server's origin was not recorded (a store
// written before scopes existed) and the user has not trusted it yet.
func (m MCPServer) IsUnknown() bool { return m.Scope == ScopeUnknown }

// Untrusted reports whether the server may not reach a global config as it
// is: a project server, or one of unknown origin.
func (m MCPServer) Untrusted() bool { return m.IsProject() || m.IsUnknown() }

// UnknownScopes lists the names of the servers whose scope is unknown, sorted.
func (s Store) UnknownScopes() []string {
	var out []string
	for _, n := range sortedKeys(s.MCP) {
		if s.MCP[n].IsUnknown() {
			out = append(out, n)
		}
	}
	return out
}

// RelativeCommand reports whether the command is a path relative to the
// working directory (./run.sh, ../bin/x). Such a command runs whatever the
// repository put there, from wherever the agent is started.
func (m MCPServer) RelativeCommand() bool {
	c := m.Command
	if c == "" || filepath.IsAbs(c) {
		return false
	}
	return strings.HasPrefix(c, ".") || strings.ContainsAny(c, `/\`)
}

// ShellCommand reports whether the command is a shell or runs one with -c.
func (m MCPServer) ShellCommand() bool {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(m.Command, `\`, "/")))
	switch base {
	case "sh", "bash", "zsh", "dash", "ksh", "fish", "csh", "tcsh", "cmd", "cmd.exe", "powershell", "powershell.exe", "pwsh", "pwsh.exe":
		return true
	}
	for _, a := range m.Args {
		if a == "-c" {
			return true
		}
	}
	return false
}

// Notes lists what a person should read before a server from an untrusted
// source is applied. It is empty for user-scope servers that run no shell.
func (m MCPServer) Notes() []string {
	var out []string
	if m.IsProject() {
		out = append(out, fmt.Sprintf("from %s (project)", m.Source))
	}
	if m.IsUnknown() {
		out = append(out, "scope unknown (not trusted)")
	}
	if m.RelativeCommand() {
		out = append(out, fmt.Sprintf("command %q is a relative path", m.Command))
	}
	if m.ShellCommand() {
		out = append(out, fmt.Sprintf("command %q runs a shell", m.Command))
	}
	return out
}

// Profile picks what one agent gets. A nil slice (the key is absent) and an
// empty slice both mean nothing of that kind. A missing profile file means
// nothing too, and Plan writes nothing for that agent.
type Profile struct {
	Prompts []string
	Skills  []string
	MCP     []string
}

// Resolved is what one agent should receive from the store.
type Resolved struct {
	Agent string
	// PromptNames lists the prompts in the order they were concatenated.
	PromptNames []string
	// Instructions is the prompt bodies joined by a blank line, ending in a
	// single newline. Empty when there are no prompts.
	Instructions string
	Skills       []Skill
	MCP          []MCPServer
}

var (
	nameRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	mcpNameRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
	envNameRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	validTrans = map[string]bool{"stdio": true, "http": true, "sse": true}
)

// ValidName reports whether name is usable as a prompt, skill or profile name:
// a plain file or directory name with no separators and no leading dot.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// ValidMCPName reports whether name is a bare TOML key, so it can be written
// as a table header without quoting.
func ValidMCPName(name string) bool { return mcpNameRe.MatchString(name) }

// ValidTransport reports whether t is a transport the store knows.
func ValidTransport(t string) bool { return validTrans[t] }

// Validate checks names, transports and env variable names of the whole
// store. Load and Save both call it.
func (s Store) Validate() error {
	for n, sk := range s.Skills {
		if !ValidName(n) {
			return fmt.Errorf("canon: invalid skill name %q", n)
		}
		if _, ok := sk.Files[FileSkill]; !ok {
			return fmt.Errorf("canon: skill %q has no %s", n, FileSkill)
		}
		for rel := range sk.Files {
			if err := checkRelPath(rel); err != nil {
				return fmt.Errorf("canon: skill %q: %w", n, err)
			}
		}
	}
	for n := range s.Prompts {
		if !ValidName(n) {
			return fmt.Errorf("canon: invalid prompt name %q", n)
		}
	}
	for n, m := range s.MCP {
		if !ValidMCPName(n) {
			return fmt.Errorf("canon: invalid MCP server name %q", n)
		}
		if !validTrans[m.Transport] {
			return fmt.Errorf("canon: MCP server %q: unknown transport %q", n, m.Transport)
		}
		if m.Scope != "" && m.Scope != ScopeUser && m.Scope != ScopeProject && m.Scope != ScopeUnknown {
			return fmt.Errorf("canon: MCP server %q: unknown scope %q", n, m.Scope)
		}
		for _, e := range m.EnvKeys {
			if !envNameRe.MatchString(e) {
				return fmt.Errorf("canon: MCP server %q: invalid env name %q", n, e)
			}
		}
	}
	for a := range s.Profiles {
		if !ValidName(a) {
			return fmt.Errorf("canon: invalid profile name %q", a)
		}
	}
	return nil
}

// checkRelPath rejects anything that is not a clean relative path inside a
// skill directory.
func checkRelPath(rel string) error {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.ContainsAny(rel, "\\\x00") {
		return fmt.Errorf("bad file path %q", rel)
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("bad file path %q", rel)
		}
	}
	return nil
}

// CheckRelPath is the exported form of checkRelPath for other packages.
func CheckRelPath(rel string) error { return checkRelPath(rel) }

// Resolve works out what agent gets from its profile. A missing profile, or a
// missing key in one, means nothing of that kind: there is no widening to
// "everything". Every name a key lists must exist in the store.
func (s Store) Resolve(agent string) (Resolved, error) {
	p := s.Profiles[agent]
	r := Resolved{Agent: agent}

	promptNames := p.Prompts
	var bodies []string
	for _, n := range promptNames {
		body, ok := s.Prompts[n]
		if !ok {
			return Resolved{}, fmt.Errorf("canon: profile %s: unknown prompt %q", agent, n)
		}
		r.PromptNames = append(r.PromptNames, n)
		if t := strings.TrimRight(body, " \t\r\n"); t != "" {
			bodies = append(bodies, t)
		}
	}
	if len(bodies) > 0 {
		r.Instructions = strings.Join(bodies, "\n\n") + "\n"
	}

	for _, n := range p.Skills {
		sk, ok := s.Skills[n]
		if !ok {
			return Resolved{}, fmt.Errorf("canon: profile %s: unknown skill %q", agent, n)
		}
		r.Skills = append(r.Skills, sk)
	}

	for _, n := range p.MCP {
		m, ok := s.MCP[n]
		if !ok {
			return Resolved{}, fmt.Errorf("canon: profile %s: unknown MCP server %q", agent, n)
		}
		r.MCP = append(r.MCP, m)
	}
	return r, nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Empty reports whether the store holds nothing at all: no prompts, skills,
// MCP servers or profiles. Callers treat an empty store as "not imported yet".
func (s Store) Empty() bool {
	return len(s.Prompts) == 0 && len(s.Skills) == 0 && len(s.MCP) == 0 && len(s.Profiles) == 0
}

// DefaultRoot is the canonical store for home: $XDG_CONFIG_HOME/bearcub when
// XDG_CONFIG_HOME is absolute, else ~/.config/bearcub. An empty home gives "".
func DefaultRoot(home string) string {
	if base := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(base) {
		return filepath.Join(base, "bearcub")
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "bearcub")
}
