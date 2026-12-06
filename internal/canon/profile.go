package canon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	tomledit "github.com/npikall/toml-edit"
)

// Profile keys that SetInProfile edits.
const (
	KindPrompts = "prompts"
	KindSkills  = "skills"
	KindMCP     = "mcp"
)

// SetInProfile includes or excludes one prompt, skill or MCP server (name,
// of kind KindPrompts, KindSkills or KindMCP) for agent, by rewriting that
// key in profiles/<agent>.toml. Only that key changes: the rest of the file
// keeps its bytes (toml-edit), and the file is replaced atomically.
//
// An absent key means nothing of that kind, so the first edit of such a key
// writes a list with just the name (when included). The store is read first,
// so an unknown name is an error and nothing is written.
func SetInProfile(root, agent, kind, name string, include bool) error {
	if root == "" {
		return errors.New("canon: empty root")
	}
	if !ValidName(agent) {
		return fmt.Errorf("canon: invalid agent %q", agent)
	}
	s, err := Load(root)
	if err != nil {
		return err
	}
	var all []string
	switch kind {
	case KindPrompts:
		all = sortedKeys(s.Prompts)
	case KindSkills:
		all = sortedKeys(s.Skills)
	case KindMCP:
		all = sortedKeys(s.MCP)
	default:
		return fmt.Errorf("canon: unknown profile kind %q", kind)
	}
	known := false
	for _, n := range all {
		known = known || n == name
	}
	if !known {
		return fmt.Errorf("canon: no %s named %q", kind, name)
	}

	path := filepath.Join(root, DirProfiles, agent+".toml")
	data, err := readOptional(path)
	if err != nil {
		return err
	}
	doc, err := tomledit.Parse(string(data))
	if err != nil {
		return fmt.Errorf("canon: profile %s: malformed TOML", agent)
	}
	var cur []string
	exists := false
	if v, ok := doc.Get(kind); ok {
		exists = true
		if cur, err = toStrings(kind, v); err != nil {
			return fmt.Errorf("canon: profile %s: %w", agent, err)
		}
	}
	next := make([]string, 0, len(cur)+1)
	present := false
	for _, n := range cur {
		if n == name {
			present = true
			if !include {
				continue
			}
		}
		next = append(next, n)
	}
	if include && !present {
		next = append(next, name)
	}
	sort.Strings(next)
	if exists {
		err = doc.Set([]string{kind}, anyStrings(next))
	} else {
		err = doc.Insert([]string{kind}, anyStrings(next))
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return err
	}
	return WriteFileAtomic(path, []byte(doc.String()), filePerm)
}
