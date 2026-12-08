// Package conductor runs a spec through the user's chosen agent harnesses:
// one primary that implements it, a reviewer (with an optional multi-opinion
// panel) that reads the diff, and a subagent entry the user configures for the
// primary to use. Roles have ordered fallbacks.
//
// The conductor only decides WHICH installed CLI runs with WHICH flags; it
// never talks to a model provider itself (AGENTS.md hard rules).
//
// This file (and adapters.go, planner.go, wizard.go) is pure config handling:
// types, parse, validation and merge. The process and git side (runner.go,
// cli.go) is unix-only.
package conductor

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	tomledit "github.com/npikall/toml-edit"
	"github.com/npikall/toml-edit/eval"

	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/safefile"
)

// Role names, in the order the wizard asks about them.
const (
	RolePrimary  = "primary"
	RoleReviewer = "reviewer"
	RoleSubagent = "subagent"
)

// Roles lists the role names in wizard order.
var Roles = []string{RolePrimary, RoleReviewer, RoleSubagent}

// DefaultSpecsDir is where specs live when specs_dir is not set.
const DefaultSpecsDir = "specs"

// Limits for the config file.
const (
	// MaxEntries bounds one entries or panel list, so a runaway file cannot
	// make a run start hundreds of agents.
	MaxEntries = 16
	// MaxAdapterArgs bounds one adapter arg list.
	MaxAdapterArgs = 32
)

// Entry is one harness/model/thinking triple: one step a role may run.
type Entry struct {
	Harness  string
	Model    string
	Thinking string
}

// Role is one configured role: its ordered fallback chain and, for the
// reviewer, the panel of extra opinions.
type Role struct {
	Entries []Entry
	Panel   []Entry
}

// Config is one conductor.toml file (user or project).
type Config struct {
	// SpecsDir is where specs live, relative to the project root. Empty means
	// DefaultSpecsDir.
	SpecsDir string
	// MaxParallel caps concurrently running spec runs; 0 means unlimited.
	MaxParallel int
	// Roles holds the configured roles, keyed by role name. A role missing
	// from the map is disabled.
	Roles map[string]Role
	// Adapters holds the user's per-harness adapter overrides.
	Adapters map[string]Adapter

	// specsDirSet and maxParallelSet record whether the keys were written in
	// this file, so Merge can tell "0" from absent.
	specsDirSet    bool
	maxParallelSet bool
}

// harnessRe is the shape of a harness name: an agent name (built-in or a
// [[agent]] entry). Custom agent names are lowercase; built-ins are too, but
// the rule is kept permissive so an uppercase PATH name still reads.
var harnessRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// specNameRe is the shape of a spec name (a directory under specs_dir, and the
// branch suffix conductor/<name>).
var specNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Defaults returns the configuration when no file exists.
func Defaults() Config {
	return Config{SpecsDir: DefaultSpecsDir, Roles: map[string]Role{}}
}

// Effective returns cfg with its defaults filled in: SpecsDir default and an
// empty roles map.
func (c Config) Effective() Config {
	if c.SpecsDir == "" {
		c.SpecsDir = DefaultSpecsDir
	}
	if c.Roles == nil {
		c.Roles = map[string]Role{}
	}
	return c
}

// Role returns one role (zero value when it is not configured).
func (c Config) Role(name string) Role {
	return c.Effective().Roles[name]
}

// Enabled reports whether a role has at least one entry.
func (r Role) Enabled() bool { return len(r.Entries) > 0 }

// DefaultUserPath is $XDG_CONFIG_HOME/bearcub/conductor.toml, or under
// ~/.config when XDG_CONFIG_HOME is unset or relative.
func DefaultUserPath() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.New("conductor: cannot find home directory")
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "bearcub", "conductor.toml"), nil
}

// ProjectDir is the project's .bearcub directory (configs and runs).
func ProjectDir(projectRoot string) string {
	return filepath.Join(projectRoot, ".bearcub")
}

// ProjectPath is the project config file <projectRoot>/.bearcub/conductor.toml.
func ProjectPath(projectRoot string) string {
	return filepath.Join(ProjectDir(projectRoot), "conductor.toml")
}

// RunsDir is <projectRoot>/.bearcub/runs.
func RunsDir(projectRoot string) string {
	return filepath.Join(ProjectDir(projectRoot), "runs")
}

// RunDir is <projectRoot>/.bearcub/runs/<spec>-<timestamp>.
func RunDir(projectRoot, specName string, now time.Time) string {
	return filepath.Join(RunsDir(projectRoot), specName+"-"+now.UTC().Format("20060102-150405"))
}

// WorktreeDir is the run worktree for a spec:
// <projectRoot>/.bearcub/worktrees/<spec-name>.
func WorktreeDir(projectRoot, specName string) string {
	return filepath.Join(ProjectDir(projectRoot), "worktrees", specName)
}

// BranchName is the branch a run works on: conductor/<spec-name>.
func BranchName(specName string) string { return "conductor/" + specName }

// Load reads the user file and the project file and returns the merged
// configuration. A missing file contributes nothing; a file that cannot be
// read or parsed is an error naming the side (user or project) and the reason.
func Load(userPath, projectPath string) (Config, error) {
	user, err := loadOne(userPath)
	if err != nil {
		return Defaults(), fmt.Errorf("conductor: user config: %w", err)
	}
	project, err := loadOne(projectPath)
	if err != nil {
		return Defaults(), fmt.Errorf("conductor: project config: %w", err)
	}
	return Merge(user, project).Effective(), nil
}

// loadOne parses one file. A missing file gives the zero Config (no defaults;
// Merge and Effective apply them).
func loadOne(path string) (Config, error) {
	if path == "" {
		return Config{}, nil
	}
	data, err := safefile.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, err
	}
	return Parse(string(data))
}

// Parse decodes one conductor.toml document. Unknown keys are errors, so a
// typo is reported instead of ignored. Values that look like secrets are
// refused: this file holds no credentials (AGENTS.md hard rule 2).
func Parse(src string) (Config, error) {
	cfg := Config{Roles: map[string]Role{}}
	doc, err := tomledit.Parse(src)
	if err != nil {
		return cfg, errors.New("conductor: invalid TOML: syntax error")
	}
	rootAny, _ := doc.Get()
	root, ok := rootAny.(*eval.Table)
	if !ok {
		return cfg, errors.New("conductor: document root is not a table")
	}
	for _, k := range root.Keys() {
		switch k {
		case "specs_dir", "max_parallel", "roles", "adapters":
		default:
			return cfg, fmt.Errorf("conductor: unknown key %q", k)
		}
	}
	if v, ok := root.Get("specs_dir"); ok {
		s, ok := v.(string)
		if !ok {
			return cfg, errors.New("conductor: specs_dir must be a relative directory name")
		}
		if err := checkDirName(s); err != nil {
			return cfg, fmt.Errorf("conductor: specs_dir: %w", err)
		}
		cfg.SpecsDir, cfg.specsDirSet = s, true
	}
	if v, ok := root.Get("max_parallel"); ok {
		n, ok := v.(int64)
		if !ok || n < 0 || n > 1000 {
			return cfg, errors.New("conductor: max_parallel must be a whole number from 0 (unlimited) to 1000")
		}
		cfg.MaxParallel, cfg.maxParallelSet = int(n), true
	}
	if v, ok := root.Get("roles"); ok {
		tbl, ok := v.(*eval.Table)
		if !ok {
			return cfg, errors.New("conductor: [roles] must be a table")
		}
		for _, name := range tbl.Keys() {
			if !isRole(name) {
				return cfg, fmt.Errorf("conductor: unknown role %q (roles are %s)", name, strings.Join(Roles, ", "))
			}
			role, err := parseRole(tbl, name)
			if err != nil {
				return cfg, err
			}
			cfg.Roles[name] = role
		}
	}
	if v, ok := root.Get("adapters"); ok {
		tbl, ok := v.(*eval.Table)
		if !ok {
			return cfg, errors.New("conductor: [adapters] must be a table")
		}
		overrides, err := parseAdapters(tbl)
		if err != nil {
			return cfg, err
		}
		cfg.Adapters = overrides
	}
	return cfg, nil
}

// parseRole reads one [roles.<name>] table.
func parseRole(roles *eval.Table, name string) (Role, error) {
	label := "[roles." + name + "]"
	anyRole, _ := roles.Get(name)
	tbl, ok := anyRole.(*eval.Table)
	if !ok {
		return Role{}, fmt.Errorf("conductor: %s must be a table", label)
	}
	for _, k := range tbl.Keys() {
		switch k {
		case "entries", "panel":
		default:
			return Role{}, fmt.Errorf("conductor: unknown key %q in %s", k, label)
		}
	}
	var role Role
	var err error
	if role.Entries, err = entryList(tbl, "entries", label); err != nil {
		return Role{}, err
	}
	if role.Panel, err = entryList(tbl, "panel", label); err != nil {
		return Role{}, err
	}
	return role, nil
}

// entryList reads one entries or panel array of inline tables.
func entryList(tbl *eval.Table, key, label string) ([]Entry, error) {
	v, ok := tbl.Get(key)
	if !ok {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("conductor: %s.%s must be an array of inline tables", label, key)
	}
	if len(list) > MaxEntries {
		return nil, fmt.Errorf("conductor: %s.%s has more than %d entries", label, key, MaxEntries)
	}
	out := make([]Entry, 0, len(list))
	for i, item := range list {
		one := fmt.Sprintf("%s.%s #%d", label, key, i+1)
		t, ok := item.(*eval.Table)
		if !ok {
			return nil, fmt.Errorf("conductor: %s is not an inline table", one)
		}
		e, err := parseEntry(t, one)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

// parseEntry reads one { harness, model, thinking } inline table.
func parseEntry(t *eval.Table, label string) (Entry, error) {
	for _, k := range t.Keys() {
		switch k {
		case "harness", "model", "thinking":
		default:
			return Entry{}, fmt.Errorf("conductor: %s: unknown key %q", label, k)
		}
	}
	var e Entry
	v, ok := t.Get("harness")
	if !ok {
		return Entry{}, fmt.Errorf("conductor: %s: harness is required", label)
	}
	if e.Harness, ok = v.(string); !ok || !harnessRe.MatchString(e.Harness) {
		return Entry{}, fmt.Errorf("conductor: %s: harness must be an agent name (letters, digits, '.', '_' or '-')", label)
	}
	if presets.NameLooksSecret(e.Harness) {
		return Entry{}, fmt.Errorf("conductor: %s: harness looks like a secret; secrets do not go in conductor.toml", label)
	}
	if v, ok := t.Get("model"); ok {
		if e.Model, ok = v.(string); !ok {
			return Entry{}, fmt.Errorf("conductor: %s: model must be a string", label)
		}
		if err := checkFreeText(e.Model, "model"); err != nil {
			return Entry{}, fmt.Errorf("conductor: %s: %w", label, err)
		}
	}
	if v, ok := t.Get("thinking"); ok {
		if e.Thinking, ok = v.(string); !ok {
			return Entry{}, fmt.Errorf("conductor: %s: thinking must be a string", label)
		}
		if err := checkFreeText(e.Thinking, "thinking"); err != nil {
			return Entry{}, fmt.Errorf("conductor: %s: %w", label, err)
		}
	}
	return e, nil
}

// checkFreeText validates a model or thinking value: no control characters and
// nothing secret-shaped (there are no credentials in this file).
func checkFreeText(s, what string) error {
	if strings.ContainsAny(s, "\x00\r\n\x1b") || strings.IndexFunc(s, isControl) >= 0 {
		return fmt.Errorf("%s must be one line of plain text", what)
	}
	if presets.ArgLooksSecret(s) {
		return fmt.Errorf("%s looks like a credential; keys never go in conductor.toml", what)
	}
	return nil
}

// isControl reports whether r is a C0 or C1 control character.
func isControl(r rune) bool { return r < 0x20 || (r >= 0x7f && r < 0xa0) }

// checkDirName validates specs_dir: a relative path that stays under the
// project root, with no control characters.
func checkDirName(s string) error {
	if s == "" {
		return errors.New("must not be empty")
	}
	if filepath.IsAbs(s) {
		return errors.New("must be relative to the project root")
	}
	if strings.ContainsAny(s, "\x00\r\n\x1b") || strings.IndexFunc(s, isControl) >= 0 {
		return errors.New("must be a plain directory name")
	}
	for _, part := range strings.Split(filepath.ToSlash(s), "/") {
		if part == ".." {
			return errors.New("must not contain ..")
		}
	}
	return nil
}

// isRole reports whether name is a role.
func isRole(name string) bool {
	for _, r := range Roles {
		if r == name {
			return true
		}
	}
	return false
}

// Merge overlays the project config on the user config: scalar keys the project
// sets win, and tables merge per key (a role the project configures merges with
// the user's role; an entries or panel list the project sets replaces the
// user's list for that key, because order and fallbacks are one decision).
func Merge(user, project Config) Config {
	out := user
	if project.specsDirSet {
		out.SpecsDir, out.specsDirSet = project.SpecsDir, true
	}
	if project.maxParallelSet {
		out.MaxParallel, out.maxParallelSet = project.MaxParallel, true
	}
	out.Roles = mergeRoles(user.Roles, project.Roles)
	out.Adapters = mergeAdapters(user.Adapters, project.Adapters)
	return out
}

// mergeRoles merges the role tables per role and per key.
func mergeRoles(user, project map[string]Role) map[string]Role {
	if len(user) == 0 && len(project) == 0 {
		return nil
	}
	names := make(map[string]bool, len(user)+len(project))
	for name := range user {
		names[name] = true
	}
	for name := range project {
		names[name] = true
	}
	out := make(map[string]Role, len(names))
	for name := range names {
		u, p := user[name], project[name]
		role := u
		if p.Entries != nil {
			role.Entries = p.Entries
		}
		if p.Panel != nil {
			role.Panel = p.Panel
		}
		out[name] = role
	}
	return out
}

// Validate checks a merged configuration against the harnesses that exist
// (detected built-ins and [[agent]] custom names). It returns the problems it
// found, joined; nil means the configuration is usable.
func (c Config) Validate(known map[string]bool) error {
	cfg := c.Effective()
	if err := checkDirName(cfg.SpecsDir); err != nil {
		return fmt.Errorf("conductor: specs_dir: %w", err)
	}
	var problems []string
	for _, name := range Roles {
		role := cfg.Roles[name]
		for _, list := range []struct {
			key  string
			vals []Entry
		}{{"entries", role.Entries}, {"panel", role.Panel}} {
			for i, e := range list.vals {
				label := fmt.Sprintf("conductor: [roles.%s] %s #%d", name, list.key, i+1)
				if !known[e.Harness] {
					problems = append(problems, fmt.Sprintf("%s: unknown harness %q (not an installed or configured agent)", label, e.Harness))
				}
			}
		}
	}
	if len(problems) == 0 {
		return nil
	}
	if len(problems) > 10 {
		problems = append(problems[:10:10], "… and more")
	}
	return errors.New(strings.Join(problems, "; "))
}

// AllEntries lists every entry a configuration names (roles first, panel
// after), for harness checks.
func (c Config) AllEntries() []Entry {
	var out []Entry
	for _, name := range Roles {
		role := c.Roles[name]
		out = append(out, role.Entries...)
		out = append(out, role.Panel...)
	}
	return out
}
