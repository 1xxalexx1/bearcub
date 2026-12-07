package canon

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/agentconfig"
	"github.com/1xxalexx1/bearcub/internal/safefile"
	tomledit "github.com/npikall/toml-edit"
	"github.com/npikall/toml-edit/eval"
)

// Load reads the canonical store from root. A missing root or missing
// subdirectories are not errors: they give an empty store. Malformed
// mcp.toml or profile files are errors, because the user wrote them and
// guessing would change what agents get.
func Load(root string) (Store, error) {
	if root == "" {
		return Store{}, errors.New("canon: empty root")
	}
	s := newStore(root)

	if err := s.loadPrompts(); err != nil {
		return Store{}, err
	}
	if err := s.loadSkills(); err != nil {
		return Store{}, err
	}
	if err := s.loadMCP(); err != nil {
		return Store{}, err
	}
	if err := s.loadProfiles(); err != nil {
		return Store{}, err
	}
	if err := s.Validate(); err != nil {
		return Store{}, err
	}
	return s, nil
}

func newStore(root string) Store {
	return Store{
		Root:     root,
		Prompts:  map[string]string{},
		Skills:   map[string]Skill{},
		MCP:      map[string]MCPServer{},
		Profiles: map[string]Profile{},
	}
}

func (s *Store) loadPrompts() error {
	dir := filepath.Join(s.Root, DirPrompts)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("canon: prompts: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasSuffix(name, ".md") {
			continue
		}
		data, err := readCapped(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		s.Prompts[strings.TrimSuffix(name, ".md")] = string(data)
	}
	return nil
}

func (s *Store) loadSkills() error {
	dir := filepath.Join(s.Root, DirSkills)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("canon: skills: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if !ValidName(name) {
			s.Warnings = append(s.Warnings, agentconfig.Warning{Kind: agentconfig.WarnInvalid, Subject: name, Message: fmt.Sprintf("skill dir %q skipped: invalid name", name)})
			continue
		}
		files, err := readSkillFiles(filepath.Join(dir, name), &s.Warnings)
		if err != nil {
			return fmt.Errorf("canon: skill %q: %w", name, err)
		}
		if _, ok := files[FileSkill]; !ok {
			s.Warnings = append(s.Warnings, agentconfig.Warning{Kind: agentconfig.WarnInvalid, Subject: name, Message: fmt.Sprintf("skill dir %q skipped: no %s", name, FileSkill)})
			continue
		}
		s.Skills[name] = Skill{Name: name, Files: files}
	}
	return nil
}

// readSkillFiles walks one skill directory. Symlinks are skipped with a
// warning, so a skill cannot pull in files from elsewhere.
func readSkillFiles(dir string, warnings *[]agentconfig.Warning) (map[string][]byte, error) {
	files := map[string][]byte{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			*warnings = append(*warnings, agentconfig.Warning{Kind: agentconfig.WarnSymlink, Subject: filepath.Base(dir) + "/" + rel, Message: fmt.Sprintf("skill file %s skipped: symlink", rel)})
		case d.IsDir():
		case d.Type().IsRegular():
			data, err := readCapped(p)
			if err != nil {
				return err
			}
			files[rel] = data
		}
		return nil
	})
	return files, err
}

func (s *Store) loadMCP() error {
	data, err := readOptional(filepath.Join(s.Root, FileMCP))
	if err != nil || data == nil {
		return err
	}
	doc, err := tomledit.Parse(string(data))
	if err != nil {
		return fmt.Errorf("canon: %s: malformed TOML", FileMCP)
	}
	// A store without the format key was written before scopes were recorded
	// (format 1). Its servers have no scope, so their origin is unknown.
	format := 1
	if v, ok := doc.Get("format"); ok {
		n, isInt := tomlIntValue(v)
		if !isInt || n < 1 {
			return fmt.Errorf("canon: %s: format must be a positive integer", FileMCP)
		}
		if n > FormatVersion {
			return fmt.Errorf("canon: %s: format %d is newer than this bearcub reads (%d); upgrade bearcub", FileMCP, n, FormatVersion)
		}
		format = int(n)
	}
	raw, ok := doc.Get("servers")
	if !ok {
		return nil
	}
	tbl, ok := raw.(*eval.Table)
	if !ok {
		return fmt.Errorf("canon: %s: servers must be a table", FileMCP)
	}
	for _, name := range tbl.Keys() {
		v, _ := tbl.Get(name)
		t, ok := v.(*eval.Table)
		if !ok {
			return fmt.Errorf("canon: %s: servers.%s must be a table", FileMCP, name)
		}
		m := MCPServer{Name: name}
		if m.Transport, err = tomlStr(t, "transport"); err != nil {
			return err
		}
		if m.Transport == "" {
			m.Transport = "stdio"
		}
		if m.Command, err = tomlStr(t, "command"); err != nil {
			return err
		}
		if m.URL, err = tomlStr(t, "url"); err != nil {
			return err
		}
		if m.Args, err = tomlStrArr(t, "args"); err != nil {
			return err
		}
		if m.EnvKeys, err = tomlStrArr(t, "env_keys"); err != nil {
			return err
		}
		if m.Source, err = tomlStr(t, "source"); err != nil {
			return err
		}
		if m.Scope, err = tomlStr(t, "scope"); err != nil {
			return err
		}
		if m.Scope == "" {
			m.Scope = ScopeUser
			if format < 2 {
				m.Scope = ScopeUnknown
			}
		}
		if m.Scope != ScopeUser && m.Scope != ScopeProject && m.Scope != ScopeUnknown {
			return fmt.Errorf("canon: %s: servers.%s.scope must be %q, %q or %q", FileMCP, name, ScopeUser, ScopeProject, ScopeUnknown)
		}
		if m.AllowGlobal, err = tomlBool(t, "allow_global"); err != nil {
			return fmt.Errorf("canon: %s: servers.%s.allow_global must be a boolean", FileMCP, name)
		}
		if m.Redacted, err = tomlBool(t, "redacted"); err != nil {
			return fmt.Errorf("canon: %s: servers.%s.redacted must be a boolean", FileMCP, name)
		}
		s.MCP[name] = m
	}
	return nil
}

func (s *Store) loadProfiles() error {
	dir := filepath.Join(s.Root, DirProfiles)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("canon: profiles: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasSuffix(name, ".toml") {
			continue
		}
		data, err := readCapped(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		p, err := parseProfile(strings.TrimSuffix(name, ".toml"), data)
		if err != nil {
			return err
		}
		s.Profiles[strings.TrimSuffix(name, ".toml")] = p
	}
	return nil
}

func parseProfile(agent string, data []byte) (Profile, error) {
	doc, err := tomledit.Parse(string(data))
	if err != nil {
		return Profile{}, fmt.Errorf("canon: profile %s: malformed TOML", agent)
	}
	var p Profile
	if p.Prompts, err = docStrArr(doc, "prompts"); err != nil {
		return Profile{}, fmt.Errorf("canon: profile %s: %w", agent, err)
	}
	if p.Skills, err = docStrArr(doc, "skills"); err != nil {
		return Profile{}, fmt.Errorf("canon: profile %s: %w", agent, err)
	}
	if p.MCP, err = docStrArr(doc, "mcp"); err != nil {
		return Profile{}, fmt.Errorf("canon: profile %s: %w", agent, err)
	}
	return p, nil
}

// docStrArr returns the key as a string slice. A missing key gives nil, which
// means nothing of that kind (see Store.Resolve); an empty array gives an
// empty non-nil slice.
func docStrArr(doc *tomledit.Document, key string) ([]string, error) {
	v, ok := doc.Get(key)
	if !ok {
		return nil, nil
	}
	return toStrings(key, v)
}

// tomlIntValue returns the integer a TOML value holds.
func tomlIntValue(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	}
	return 0, false
}

// tomlBool reads an optional boolean key; absent is false.
func tomlBool(t *eval.Table, key string) (bool, error) {
	v, ok := t.Get(key)
	if !ok {
		return false, nil
	}
	b, isBool := v.(bool)
	if !isBool {
		return false, fmt.Errorf("%s: not a boolean", key)
	}
	return b, nil
}

func tomlStr(t *eval.Table, key string) (string, error) {
	v, ok := t.Get(key)
	if !ok {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("canon: %s must be a string", key)
	}
	return s, nil
}

func tomlStrArr(t *eval.Table, key string) ([]string, error) {
	v, ok := t.Get(key)
	if !ok {
		return nil, nil
	}
	return toStrings(key, v)
}

func toStrings(key string, v any) ([]string, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an array of strings", key)
	}
	out := make([]string, 0, len(arr))
	for _, e := range arr {
		s, ok := e.(string)
		if !ok {
			return nil, fmt.Errorf("%s must be an array of strings", key)
		}
		out = append(out, s)
	}
	return out, nil
}

// readOptional returns nil, nil when the file does not exist.
func readOptional(p string) ([]byte, error) {
	data, err := readCapped(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// readCapped reads one canonical file through safefile.ReadFile. A symlink is
// followed; the target is refused if it is not a regular file or is over
// safefile.MaxSize (1 MiB).
func readCapped(p string) ([]byte, error) {
	return safefile.ReadFile(p)
}
