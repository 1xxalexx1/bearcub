package canon

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// TrustMCP makes the named MCP servers user-scoped. Only a server of unknown
// scope can be trusted: a project server stays project-scoped (its own
// allow_global switch is the way to let it reach a global config), and a
// server already at user scope is reported back unchanged.
//
// Every name is checked before anything changes: an unknown name makes the
// call fail and lists all the unknown names, and nothing is written.
//
// The change is written to mcp.toml alone, through the same save path as an
// import: the old file is copied under backups/import-<timestamp>/ first. The
// original source is kept, and the trust note is appended after it:
// "<source>; trusted by user <date>" (just "trusted by user <date>" when no
// source was recorded). Nothing else in the store is touched.
func TrustMCP(root string, names []string, now time.Time) ([]MCPServer, error) {
	if root == "" {
		return nil, errors.New("canon: empty root")
	}
	s, err := Load(root)
	if err != nil {
		return nil, err
	}
	var missing []string
	seen := map[string]bool{}
	var uniq []string
	for _, n := range names {
		if seen[n] {
			continue
		}
		seen[n] = true
		uniq = append(uniq, n)
		if _, ok := s.MCP[n]; !ok {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("canon: no MCP server named %s", quoteList(missing))
	}
	for _, n := range uniq {
		if s.MCP[n].IsProject() {
			return nil, fmt.Errorf("canon: MCP server %q is project-scoped; it is not trusted by this command (allow_global in mcp.toml is the opt-in)", n)
		}
	}

	var out []MCPServer
	changed := false
	for _, n := range uniq {
		m := s.MCP[n]
		if m.IsUnknown() {
			m.Scope = ScopeUser
			m.Source = appendNote(m.Source, "trusted by user "+now.Format("2006-01-02"))
			s.MCP[n] = m
			changed = true
		}
		out = append(out, s.MCP[n])
	}
	if !changed {
		return out, nil
	}
	// Only mcp.toml is written: the store holds nothing else here.
	part := Store{Root: root, MCP: s.MCP}
	if _, _, err := part.save(root, SaveOptions{Overwrite: true}); err != nil {
		return nil, err
	}
	return out, nil
}

// appendNote adds one note after an existing source, or stands alone when the
// source is empty.
func appendNote(source, note string) string {
	if source == "" {
		return note
	}
	return source + "; " + note
}

// quoteList quotes names for a message, joined with commas.
func quoteList(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = fmt.Sprintf("%q", n)
	}
	return strings.Join(q, ", ")
}

// QuoteList is quoteList for other packages.
func QuoteList(names []string) string { return quoteList(names) }
