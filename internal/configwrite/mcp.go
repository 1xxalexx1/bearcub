package configwrite

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	tomledit "github.com/npikall/toml-edit"
	"github.com/npikall/toml-edit/eval"

	"github.com/1xxalexx1/bearcub/internal/agentconfig"
	"github.com/1xxalexx1/bearcub/internal/canon"
)

// ownedFile is the ownership record for one agent, under the canonical
// root's state directory.
func ownedFile(canonRoot, agent string) string {
	return filepath.Join(canonRoot, canon.DirState, agent+".owned.toml")
}

// planMCP plans MCP server entries. Codex (TOML), Vibe (TOML, text region, see
// vibe_mcp.go) and Claude (project .mcp.json) are written. Hermes is reported
// as unsupported, and so is Claude's user scope.
//
// Project-scoped servers (from a cloned repository's files) never reach a
// global target: see globalMCP. For Claude's project .mcp.json, only the
// servers imported from that same project are written.
func planMCP(agent string, res canon.Resolved, store canon.Store, home, project string) ([]Change, error) {
	// An empty desired list still runs for codex and claude: servers bearcub
	// owns and that were dropped from the profile must be removed.
	switch agent {
	case "codex":
		res, notes := globalMCP(agent, res, filepath.Join(home, ".codex", "config.toml"))
		cs, err := planCodexMCP(res, store, home)
		return append(notes, cs...), err
	case "claude":
		var out []Change
		if len(res.MCP) > 0 {
			out = append(out, unsupported(agent, "user-scope MCP is not written: Claude keeps it in ~/.claude.json next to account data (AGENTS.md rule 2)"))
		}
		if project == "" {
			out = append(out, unsupported(agent, "project-scope .mcp.json needs a project directory"))
			return out, nil
		}
		res, notes := ownProjectMCP(res, project)
		cs, err := planClaudeMCP(res, store, project)
		if err != nil {
			return nil, err
		}
		out = append(out, notes...)
		return append(out, cs...), nil
	case "vibe":
		res, notes := globalMCP(agent, res, filepath.Join(home, ".vibe", "config.toml"))
		cs, err := planVibeMCP(res, store, home)
		return append(notes, cs...), err
	default: // hermes
		if len(res.MCP) == 0 {
			return nil, nil
		}
		return []Change{unsupported(agent, "MCP is not written for hermes: its servers live in config.yaml and YAML is not supported")}, nil
	}
}

// globalMCP keeps the servers that may reach a global target (~/.codex,
// ~/.vibe). A project-scoped server is left out unless it sets allow_global in
// mcp.toml. A relative command is a conflict, which apply refuses, whatever
// the scope: it would run a file from wherever the agent starts. Servers that
// are kept but carry a note (project source, shell) get an unsupported note,
// so the plan shows them.
func globalMCP(agent string, res canon.Resolved, target string) (canon.Resolved, []Change) {
	var keep []canon.MCPServer
	var out []Change
	for _, m := range res.MCP {
		switch {
		case m.RelativeCommand():
			out = append(out, conflict(agent, target, fmt.Sprintf("MCP server %s: relative command %q refused for a global target", m.Name, m.Command)))
			continue
		case m.IsUnknown():
			out = append(out, unsupported(agent, fmt.Sprintf("MCP server %s: scope unknown (not trusted): not written to a global config; run bearcub config trust %s to review and trust it", m.Name, m.Name)))
			continue
		case m.IsProject() && !m.AllowGlobal:
			out = append(out, unsupported(agent, fmt.Sprintf("MCP server %s from %s (project) not written: project-scope servers never go to a global config (set allow_global = true in mcp.toml to opt in)", m.Name, m.Source)))
			continue
		}
		if m.IsProject() || m.ShellCommand() {
			out = append(out, unsupported(agent, fmt.Sprintf("MCP server %s: %s", m.Name, strings.Join(m.Notes(), "; "))))
		}
		keep = append(keep, m)
	}
	res.MCP = keep
	return res, out
}

// ownProjectMCP keeps, for Claude's project .mcp.json, the project-scoped
// servers that came from that project's own file. A server imported from
// another project's .mcp.json is not written into this one.
func ownProjectMCP(res canon.Resolved, project string) (canon.Resolved, []Change) {
	var keep []canon.MCPServer
	var out []Change
	for _, m := range res.MCP {
		if m.IsUnknown() {
			out = append(out, unsupported("claude", fmt.Sprintf("MCP server %s: scope unknown (not trusted): not written to a project file; run bearcub config trust %s to review and trust it", m.Name, m.Name)))
			continue
		}
		if m.IsProject() {
			if _, ok := under(project, m.Source); !ok {
				out = append(out, unsupported("claude", fmt.Sprintf("MCP server %s from %s (project) not written: it came from another project", m.Name, m.Source)))
				continue
			}
		}
		keep = append(keep, m)
	}
	res.MCP = keep
	return res, out
}

// mcpClass is the result of sorting desired servers into write, skip and
// conflict groups.
type mcpClass struct {
	write       []canon.MCPServer
	adopt       map[string]bool // exists, not owned, identical: ownership only
	remove      []string
	conflicts   []string
	unsupported []string
	owned       []string
	// kept are owned entries left exactly as they are: their server is not
	// trusted yet, or the profile has no mcp key (see keepFunc).
	kept []string
}

// adoptOwned is the Owned text of the ownership record when it adopts entries.
const adoptOwned = "adopt existing identical MCP server"

// classify decides what to do for each desired server. An existing entry with
// the same name is a conflict unless bearcub recorded it, or it is identical to
// the canonical server (same shape, env by names), in which case it is adopted:
// recorded as owned, never edited. Owned servers that are no longer desired
// are removed, unless keep says they stay in place: then they are neither
// edited nor removed, and stay recorded as owned.
func classify(desired []canon.MCPServer, owned map[string]bool, exists func(string) bool, identical func(canon.MCPServer) bool, support func(canon.MCPServer) string, keep func(string) bool) mcpClass {
	sorted := append([]canon.MCPServer(nil), desired...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })

	c := mcpClass{adopt: map[string]bool{}}
	want := map[string]bool{}
	for _, s := range sorted {
		if s.Redacted {
			// Writing it back would put "<redacted>" into the agent's config.
			// An entry bearcub already wrote is kept as it is, never removed.
			c.unsupported = append(c.unsupported, s.Name+": server has redacted secrets in args; manage it in the agent's own config")
			if owned[s.Name] {
				want[s.Name] = true
				c.owned = append(c.owned, s.Name)
			}
			continue
		}
		if reason := support(s); reason != "" {
			c.unsupported = append(c.unsupported, s.Name+": "+reason)
			continue
		}
		if exists(s.Name) && !owned[s.Name] {
			if !identical(s) {
				c.conflicts = append(c.conflicts, s.Name)
				continue
			}
			c.adopt[s.Name] = true
		}
		want[s.Name] = true
		c.write = append(c.write, s)
		c.owned = append(c.owned, s.Name)
	}
	for _, n := range sortedMapKeysBool(owned) {
		if want[n] {
			continue
		}
		if keep != nil && keep(n) {
			c.kept = append(c.kept, n)
			c.owned = append(c.owned, n)
			continue
		}
		c.remove = append(c.remove, n)
	}
	return c
}

// keepFunc says which owned entries stay in place for one agent's target. Two
// cases keep them, and neither removes anything bearcub wrote:
//   - the profile has no mcp key: bearcub manages no MCP for the agent now, but
//     the user has not said to remove its entries (mcp = [] does that);
//   - the server is not trusted: its scope is unknown, or (global targets only)
//     it is project-scoped without allow_global.
func keepFunc(store canon.Store, agent string, global bool) func(string) bool {
	p, ok := store.Profiles[agent]
	noKey := ok && p.MCP == nil
	return func(n string) bool {
		if noKey {
			return true
		}
		m, ok := store.MCP[n]
		if !ok {
			return false
		}
		if m.IsUnknown() {
			return true
		}
		return global && m.IsProject() && !m.AllowGlobal
	}
}

// keptNotes says, for an agent's target, which owned entries were kept as they
// are and why. Nothing here is drift.
func keptNotes(agent string, c mcpClass, store canon.Store) []Change {
	if len(c.kept) == 0 {
		return nil
	}
	if p, ok := store.Profiles[agent]; ok && p.MCP == nil {
		return []Change{unsupported(agent, fmt.Sprintf("profiles/%s.toml has no mcp key: bearcub's entries are kept; set mcp = [] to remove them", agent))}
	}
	var unk, pj []string
	for _, n := range c.kept {
		if store.MCP[n].IsUnknown() {
			unk = append(unk, n)
		} else {
			pj = append(pj, n)
		}
	}
	var out []Change
	if len(unk) > 0 {
		out = append(out, unsupported(agent, fmt.Sprintf("mcp %d server(s) kept as-is until trusted: %s", len(unk), strings.Join(unk, ", "))))
	}
	if len(pj) > 0 {
		out = append(out, unsupported(agent, fmt.Sprintf("mcp %d server(s) kept as-is (project scope, not written to a global config): %s", len(pj), strings.Join(pj, ", "))))
	}
	return out
}

// writtenNames lists the servers whose entries Plan edits (not adopted or kept
// ones).
func (c mcpClass) writtenNames() []string {
	var out []string
	for _, n := range c.owned {
		if !c.adopt[n] && !c.isKept(n) {
			out = append(out, n)
		}
	}
	return out
}

func (c mcpClass) isKept(name string) bool {
	for _, k := range c.kept {
		if k == name {
			return true
		}
	}
	return false
}

// ownedText describes the ownership record in the plan output.
func (c mcpClass) ownedText(agent string) string {
	if len(c.adopt) > 0 {
		return adoptOwned
	}
	return "ownership record for " + agent + " MCP entries (bearcub state)"
}

func sortedMapKeysBool(m map[string]bool) []string { return sortedMapKeys(m) }

// readOwned returns the server names bearcub recorded for target. A record
// written for a different target (another project) counts as empty.
func readOwned(canonRoot, agent, target string) (map[string]bool, error) {
	out := map[string]bool{}
	if canonRoot == "" {
		return out, nil
	}
	data, _, err := readTarget(ownedFile(canonRoot, agent))
	if err != nil || data == nil {
		return out, err
	}
	doc, err := tomledit.Parse(string(data))
	if err != nil {
		return nil, fmt.Errorf("configwrite: ownership record for %s is malformed", agent)
	}
	got, ok := doc.Get("target")
	if !ok || got != target {
		return out, nil
	}
	names, _ := doc.Get("names")
	arr, _ := names.([]any)
	for _, n := range arr {
		if s, ok := n.(string); ok {
			out[s] = true
		}
	}
	return out, nil
}

// ownedChange plans the ownership record for agent. The record is written only
// when it changes, and never created empty.
func ownedChange(canonRoot, agent, target string, names []string, text string) (*Change, error) {
	if canonRoot == "" {
		return nil, nil
	}
	p := ownedFile(canonRoot, agent)
	old, exists, err := readTarget(p)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 && !exists {
		return nil, nil
	}
	data, err := encodeOwned(target, names)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(old, data) {
		return nil, nil
	}
	kind := KindUpdate
	if !exists {
		kind = KindCreate
		old = nil
	}
	return &Change{Agent: agent, Path: p, Kind: kind, Old: old, New: data, Owned: text}, nil
}

func encodeOwned(target string, names []string) ([]byte, error) {
	doc, err := tomledit.Parse("")
	if err != nil {
		return nil, err
	}
	if err := doc.Insert([]string{"target"}, target); err != nil {
		return nil, err
	}
	if err := doc.Insert([]string{"names"}, anyStrings(names)); err != nil {
		return nil, err
	}
	return []byte(doc.String()), nil
}

func anyStrings(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

// ---- Codex: [mcp_servers.<name>] in ~/.codex/config.toml ----

func planCodexMCP(res canon.Resolved, store canon.Store, home string) ([]Change, error) {
	const agent = "codex"
	path := filepath.Join(home, ".codex", "config.toml")
	old, exists, err := readTarget(path)
	if err != nil {
		return nil, err
	}
	doc, err := tomledit.Parse(string(old))
	if err != nil {
		return nil, fmt.Errorf("configwrite: %s: malformed TOML; not touched", path)
	}
	owned, err := readOwned(store.Root, agent, path)
	if err != nil {
		return nil, err
	}
	present := func(name string) bool {
		_, ok := doc.Get("mcp_servers", name)
		return ok
	}
	identical := func(s canon.MCPServer) bool { return codexIdentical(doc, s) }
	c := classify(res.MCP, owned, present, identical, codexSupport, keepFunc(store, agent, true))

	for _, n := range c.remove {
		if present(n) {
			if err := doc.Delete("mcp_servers", n); err != nil {
				return nil, err
			}
		}
	}
	for _, s := range c.write {
		if present(s.Name) {
			// An identical entry is left as it is: adopted, or already ours.
			if identical(s) {
				continue
			}
			if err := mergeCodex(doc, s); err != nil {
				return nil, err
			}
			continue
		}
		if err := insertCodex(doc, s); err != nil {
			return nil, err
		}
	}

	var out []Change
	next := []byte(doc.String())
	if !bytes.Equal(old, next) && !(len(next) == 0 && !exists) {
		kind := KindUpdate
		if !exists {
			kind = KindCreate
			old = nil
		}
		out = append(out, Change{Agent: agent, Path: path, Kind: kind, Old: old, New: next,
			Owned: "mcp servers: " + strings.Join(c.writtenNames(), ", ")})
	}
	if len(c.write) > 0 || len(c.remove) > 0 {
		if store.Root == "" {
			return nil, errors.New("configwrite: MCP ownership needs a canonical root; Save the store first")
		}
	}
	oc, err := ownedChange(store.Root, agent, path, c.owned, c.ownedText(agent))
	if err != nil {
		return nil, err
	}
	if oc != nil {
		out = append(out, *oc)
	}
	for _, n := range c.conflicts {
		out = append(out, conflict(agent, path, "mcp server "+n+" exists and is not managed by bearcub"))
	}
	for _, u := range c.unsupported {
		out = append(out, unsupported(agent, "mcp "+u))
	}
	out = append(out, keptNotes(agent, c, store)...)
	return out, nil
}

func codexSupport(s canon.MCPServer) string {
	switch s.Transport {
	case "stdio":
		if s.Command == "" {
			return "stdio server has no command"
		}
	case "http":
		if s.URL == "" {
			return "http server has no url"
		}
	default:
		return "codex does not support transport " + s.Transport
	}
	return ""
}

func codexDesired(s canon.MCPServer) map[string]any {
	m := map[string]any{}
	if s.Transport == "stdio" {
		m["command"] = s.Command
		if len(s.Args) > 0 {
			m["args"] = anyStrings(s.Args)
		}
		if len(s.EnvKeys) > 0 {
			m["env_vars"] = anyStrings(s.EnvKeys)
		}
	} else {
		m["url"] = s.URL
	}
	return m
}

// codexManagedKeys are the keys of a Codex server table that bearcub sets. Any
// other key in the table (http_headers, bearer_token_env_var, enabled, env,
// ...) was added by the user and is kept by mergeCodex.
var codexManagedKeys = []string{"command", "args", "url", "env_vars"}

// mergeCodex updates an existing [mcp_servers.<name>] table that bearcub owns.
// Managed keys are set to the canonical values, or removed when the canonical
// server does not have them (a stdio server that became http loses command,
// args and env_vars). Every other key is left as the user wrote it.
func mergeCodex(doc *tomledit.Document, s canon.MCPServer) error {
	desired := codexDesired(s)
	for _, k := range codexManagedKeys {
		path := []string{"mcp_servers", s.Name, k}
		v, want := desired[k]
		_, have := doc.Get(path...)
		switch {
		case want && have:
			if err := doc.Set(path, v); err != nil {
				return err
			}
		case want:
			if err := doc.Insert(path, v); err != nil {
				return err
			}
		case have:
			if err := doc.Delete(path...); err != nil {
				return err
			}
		}
	}
	return nil
}

func insertCodex(doc *tomledit.Document, s canon.MCPServer) error {
	base := []string{"mcp_servers", s.Name}
	for _, k := range sortedMapKeys(codexDesired(s)) {
		if err := doc.Insert(append(append([]string(nil), base...), k), codexDesired(s)[k]); err != nil {
			return err
		}
	}
	return nil
}

// codexIdentical reports whether the existing [mcp_servers.<name>] table has
// the same shape as the canonical server. See entryShape.
func codexIdentical(doc *tomledit.Document, s canon.MCPServer) bool {
	v, ok := doc.Get("mcp_servers", s.Name)
	if !ok {
		return false
	}
	t, ok := v.(*eval.Table)
	if !ok {
		return false
	}
	sh, ok := entryShape(tableToMap(t), "env_vars")
	return ok && reflect.DeepEqual(sh, canonShape(s))
}

// mcpShape is what identity compares: transport, command, url, args, and env
// by variable name. Key order, formatting and env values do not count.
type mcpShape struct {
	transport string
	command   string
	url       string
	args      []string
	env       []string
}

func canonShape(s canon.MCPServer) mcpShape {
	return mcpShape{transport: s.Transport, command: s.Command, url: s.URL,
		args: nonEmpty(s.Args), env: sortedUnique(s.EnvKeys)}
}

// entryShape reads one existing server (a Codex table or a Claude object).
// Keys bearcub does not model make the entry not identical, so a server with
// extra settings (enabled, cwd, headers, ...) is never adopted. extra lists the
// format's own keys beyond command, args, url and env.
func entryShape(m map[string]any, extra ...string) (mcpShape, bool) {
	allowed := map[string]bool{"command": true, "args": true, "url": true, "env": true}
	for _, k := range extra {
		allowed[k] = true
	}
	for k := range m {
		if !allowed[k] {
			return mcpShape{}, false
		}
	}
	var sh mcpShape
	cmd, hasCmd := m["command"]
	u, hasURL := m["url"]
	if hasCmd == hasURL { // exactly one of command or url
		return mcpShape{}, false
	}
	if hasCmd {
		c, ok := cmd.(string)
		if !ok {
			return mcpShape{}, false
		}
		sh.command, sh.transport = c, "stdio"
	} else {
		s, ok := u.(string)
		if !ok {
			return mcpShape{}, false
		}
		sh.url, sh.transport = s, "http"
	}
	if t, ok := m["type"]; ok {
		s, ok := t.(string)
		if !ok {
			return mcpShape{}, false
		}
		sh.transport = s
	}
	if v, ok := m["args"]; ok {
		a, err := strList(v)
		if err != nil {
			return mcpShape{}, false
		}
		sh.args = nonEmpty(a)
	}
	var names []string
	if v, ok := m["env_vars"]; ok {
		a, err := strList(v)
		if err != nil {
			return mcpShape{}, false
		}
		names = append(names, a...)
	}
	if v, ok := m["env"]; ok {
		t, ok := v.(map[string]any)
		if !ok {
			return mcpShape{}, false
		}
		for k := range t {
			names = append(names, k)
		}
	}
	sh.env = sortedUnique(names)
	return sh, true
}

func nonEmpty[T any](in []T) []T {
	if len(in) == 0 {
		return nil
	}
	return in
}

// sortedUnique returns the distinct names in sorted order, nil when there are none.
func sortedUnique(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return nonEmpty(out)
}

func tableToMap(t *eval.Table) map[string]any {
	out := map[string]any{}
	for _, k := range t.Keys() {
		v, _ := t.Get(k)
		if sub, ok := v.(*eval.Table); ok {
			out[k] = tableToMap(sub)
			continue
		}
		out[k] = v
	}
	return out
}

// ---- Claude: mcpServers in <project>/.mcp.json ----

func planClaudeMCP(res canon.Resolved, store canon.Store, project string) ([]Change, error) {
	const agent = "claude"
	path := filepath.Join(project, ".mcp.json")
	old, exists, err := readTarget(path)
	if err != nil {
		return nil, err
	}
	var root map[string]json.RawMessage
	if len(bytes.TrimSpace(old)) > 0 {
		if err := json.Unmarshal(old, &root); err != nil {
			return nil, fmt.Errorf("configwrite: %s: malformed JSON; not touched", path)
		}
		// encoding/json keeps the last of two equal keys and drops the other.
		if key, _ := agentconfig.JSONDuplicateKey(old); key != "" {
			return nil, fmt.Errorf("configwrite: %s: duplicate key %q; not touched", path, key)
		}
	}
	if root == nil {
		root = map[string]json.RawMessage{}
	}
	servers := map[string]json.RawMessage{}
	// "mcpServers": null is an empty map, not an error. Without this guard
	// the map stays nil and the first write into it panics.
	if raw, ok := root["mcpServers"]; ok && !isJSONNull(raw) {
		if err := json.Unmarshal(raw, &servers); err != nil {
			return nil, fmt.Errorf("configwrite: %s: mcpServers is not an object; not touched", path)
		}
	}
	if servers == nil {
		servers = map[string]json.RawMessage{}
	}
	owned, err := readOwned(store.Root, agent, path)
	if err != nil {
		return nil, err
	}
	present := func(name string) bool { _, ok := servers[name]; return ok }
	identical := func(s canon.MCPServer) bool { return claudeIdentical(servers, s) }
	c := classify(res.MCP, owned, present, identical, claudeSupport, keepFunc(store, "claude", false))

	touched := false
	for _, n := range c.remove {
		if present(n) {
			delete(servers, n)
			touched = true
		}
	}
	for _, s := range c.write {
		if identical(s) {
			continue
		}
		b, err := mergeClaudeEntry(servers[s.Name], s)
		if err != nil {
			return nil, err
		}
		servers[s.Name] = b
		touched = true
	}

	var out []Change
	if touched {
		if len(servers) > 0 || root["mcpServers"] != nil {
			b, err := json.Marshal(servers)
			if err != nil {
				return nil, err
			}
			root["mcpServers"] = b
		}
		var next []byte
		if len(root) > 0 {
			next, err = json.MarshalIndent(root, "", "  ")
			if err != nil {
				return nil, err
			}
			next = append(next, '\n')
		}
		if !bytes.Equal(old, next) && !(len(next) == 0 && !exists) {
			kind := KindUpdate
			if !exists {
				kind = KindCreate
				old = nil
			}
			out = append(out, Change{Agent: agent, Path: path, Kind: kind, Old: old, New: next,
				Owned: "mcp servers: " + strings.Join(c.writtenNames(), ", ")})
		}
	}
	if len(c.write) > 0 || len(c.remove) > 0 {
		if store.Root == "" {
			return nil, errors.New("configwrite: MCP ownership needs a canonical root; Save the store first")
		}
	}
	oc, err := ownedChange(store.Root, agent, path, c.owned, c.ownedText(agent))
	if err != nil {
		return nil, err
	}
	if oc != nil {
		out = append(out, *oc)
	}
	for _, n := range c.conflicts {
		out = append(out, conflict(agent, path, "mcp server "+n+" exists and is not managed by bearcub"))
	}
	for _, u := range c.unsupported {
		out = append(out, unsupported(agent, "mcp "+u))
	}
	out = append(out, keptNotes(agent, c, store)...)
	return out, nil
}

// claudeManagedKeys are the keys of a .mcp.json server that bearcub sets. Other
// keys (headers, oauth, ...) were added by the user and are kept.
var claudeManagedKeys = []string{"type", "command", "args", "url"}

// mergeClaudeEntry returns the .mcp.json entry for s. An existing entry (raw,
// nil when absent) keeps every key bearcub does not manage. Managed keys are set
// to the canonical values or removed. In env, bearcub manages only two kinds of
// entry: one whose value is exactly its own "${NAME}" reference (the form
// claudeDesired writes), which is dropped when the canonical server no longer
// asks for it, and one that is absent, which is written. Any other value under
// a wanted name is the user's literal and is kept, so an args change never
// overwrites it. Other env entries stay too.
func mergeClaudeEntry(raw json.RawMessage, s canon.MCPServer) (json.RawMessage, error) {
	entry := map[string]json.RawMessage{}
	if len(raw) > 0 && !isJSONNull(raw) {
		if err := json.Unmarshal(raw, &entry); err != nil {
			return nil, fmt.Errorf("configwrite: mcp server %s is not an object; not touched", s.Name)
		}
		if entry == nil {
			entry = map[string]json.RawMessage{}
		}
	}
	desired := claudeDesired(s)
	for _, k := range claudeManagedKeys {
		v, want := desired[k]
		if !want {
			delete(entry, k)
			continue
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		entry[k] = b
	}

	wantEnv, _ := desired["env"].(map[string]any)
	env := map[string]json.RawMessage{}
	if cur, ok := entry["env"]; ok && !isJSONNull(cur) {
		if err := json.Unmarshal(cur, &env); err != nil {
			return nil, fmt.Errorf("configwrite: mcp server %s: env is not an object; not touched", s.Name)
		}
	}
	for k, v := range env {
		if _, keep := wantEnv[k]; !keep && string(v) == `"${`+k+`}"` {
			delete(env, k)
		}
	}
	for k, v := range wantEnv {
		// A value that is not bearcub's own "${NAME}" reference is the user's
		// literal, even under a name bearcub wants. It is kept as it is.
		if cur, ok := env[k]; ok && string(cur) != `"${`+k+`}"` {
			continue
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		env[k] = b
	}
	if len(env) > 0 {
		b, err := json.Marshal(env)
		if err != nil {
			return nil, err
		}
		entry["env"] = b
	} else {
		delete(entry, "env")
	}
	return json.Marshal(entry)
}

// isJSONNull reports whether raw is the JSON literal null.
func isJSONNull(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}

// claudeIdentical reports whether servers[s.Name] has the same shape as the
// canonical server. A url entry must say its type, since Claude reads a
// type-less entry as stdio.
func claudeIdentical(servers map[string]json.RawMessage, s canon.MCPServer) bool {
	raw, ok := servers[s.Name]
	if !ok {
		return false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return false
	}
	_, hasType := m["type"]
	_, hasURL := m["url"]
	if hasURL && !hasType {
		return false
	}
	sh, ok := entryShape(m, "type")
	return ok && reflect.DeepEqual(sh, canonShape(s))
}

func claudeSupport(s canon.MCPServer) string {
	switch s.Transport {
	case "stdio":
		if s.Command == "" {
			return "stdio server has no command"
		}
	case "http", "sse":
		if s.URL == "" {
			return s.Transport + " server has no url"
		}
	default:
		return "unknown transport " + s.Transport
	}
	return ""
}

// claudeDesired is the .mcp.json entry. Env values are ${NAME} references that
// Claude expands at launch, so no secret is written.
func claudeDesired(s canon.MCPServer) map[string]any {
	m := map[string]any{"type": s.Transport}
	if s.Transport == "stdio" {
		m["command"] = s.Command
		if len(s.Args) > 0 {
			m["args"] = anyStrings(s.Args)
		}
		if len(s.EnvKeys) > 0 {
			env := map[string]any{}
			for _, k := range s.EnvKeys {
				env[k] = "${" + k + "}"
			}
			m["env"] = env
		}
	} else {
		m["url"] = s.URL
	}
	return m
}
