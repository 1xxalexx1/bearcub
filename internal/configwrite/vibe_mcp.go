package configwrite

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	tomledit "github.com/npikall/toml-edit"
	"github.com/npikall/toml-edit/eval"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// Vibe keeps MCP servers in ~/.vibe/config.toml as an array of tables
// ([[mcp_servers]]). toml-edit v0.1.0 cannot address or edit one element of
// that array (see planMCP), so this writer does not use the TOML library for
// the write. Instead:
//
//   - bearcub owns one text region, between the vibeBegin and vibeEnd comment
//     lines. A missing region is appended at the end of the file. Its body
//     holds one [[mcp_servers]] block per owned server, written by bearcub.
//   - Everything outside the region is kept byte for byte.
//   - Every new file is parsed, and the entries outside the region must be
//     the same as before (compared as parsed values, not text). If they are
//     not, nothing is written.
//
// Unowned entries that are identical to the canonical server are adopted:
// they stay where they are, and only the ownership record changes. Adopted
// entries are never edited, and when one leaves the profile its record is
// dropped but its text stays in the file.
const (
	vibeMCPHeader = "[[mcp_servers]]"
	vibeBegin     = "# bearcub:begin mcp"
	vibeEnd       = "# bearcub:end mcp"
)

// vibeRegion holds the byte offsets of bearcub's region in a config file:
// [start, bodyStart) is the begin line, [bodyStart, bodyEnd) the body and
// [bodyEnd, end) the end line.
type vibeRegion struct {
	start, bodyStart, bodyEnd, end int
}

// vibeEntry is one parsed [[mcp_servers]] element.
type vibeEntry struct {
	name  string
	table map[string]any
}

// findVibeRegion locates bearcub's region. It returns found false when the file
// has no markers. Unpaired or repeated markers are an error.
func findVibeRegion(src string) (vibeRegion, bool, error) {
	var r vibeRegion
	begins, ends := 0, 0
	pos := 0
	for pos < len(src) {
		lineEnd, next := len(src), len(src)
		if nl := strings.IndexByte(src[pos:], '\n'); nl >= 0 {
			lineEnd = pos + nl
			next = lineEnd + 1
		}
		switch strings.TrimSpace(src[pos:lineEnd]) {
		case vibeBegin:
			begins++
			r.start, r.bodyStart = pos, next
		case vibeEnd:
			ends++
			r.bodyEnd, r.end = pos, next
		}
		pos = next
	}
	if begins == 0 && ends == 0 {
		return vibeRegion{}, false, nil
	}
	if begins != 1 || ends != 1 || r.start >= r.end || r.bodyStart > r.bodyEnd {
		return vibeRegion{}, false, errors.New("bearcub MCP markers are unpaired or repeated; not touched")
	}
	return r, true, nil
}

// vibeEntries parses src and returns its [[mcp_servers]] elements. An
// mcp_servers key of any other shape is an error, so the writer never edits a
// file it does not understand.
func vibeEntries(src string) ([]vibeEntry, error) {
	doc, err := tomledit.Parse(src)
	if err != nil {
		return nil, errors.New("malformed TOML")
	}
	raw, ok := doc.Get("mcp_servers")
	if !ok {
		return nil, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, errors.New("mcp_servers is not an array of tables")
	}
	out := make([]vibeEntry, 0, len(arr))
	for _, item := range arr {
		t, ok := item.(*eval.Table)
		if !ok {
			return nil, errors.New("mcp_servers has an entry that is not a table")
		}
		m := plainTable(t)
		name, _ := m["name"].(string)
		out = append(out, vibeEntry{name: name, table: m})
	}
	return out, nil
}

// plainTable converts a parsed table to plain maps and slices. Unlike
// tableToMap it also converts tables inside arrays. Parsed tables carry source
// positions, so comparing them directly would fail after any edit that moves text.
func plainTable(t *eval.Table) map[string]any {
	out := map[string]any{}
	for _, k := range t.Keys() {
		v, _ := t.Get(k)
		out[k] = plainValue(v)
	}
	return out
}

func plainValue(v any) any {
	switch x := v.(type) {
	case *eval.Table:
		return plainTable(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = plainValue(e)
		}
		return out
	}
	return v
}

// vibeParts parses src whole and returns every top-level key except
// mcp_servers, and every mcp_servers entry. Nothing is removed first.
func vibeParts(src string) (map[string]any, []vibeEntry, error) {
	doc, err := tomledit.Parse(src)
	if err != nil {
		return nil, nil, errors.New("malformed TOML")
	}
	root, _ := doc.Get()
	t, ok := root.(*eval.Table)
	if !ok {
		return nil, nil, errors.New("malformed TOML")
	}
	rest := map[string]any{}
	for _, k := range t.Keys() {
		if k == "mcp_servers" {
			continue
		}
		v, _ := t.Get(k)
		rest[k] = plainValue(v)
	}
	ents, err := vibeEntries(src)
	if err != nil {
		return nil, nil, err
	}
	return rest, ents, nil
}

// vibeUnowned is vibeParts minus the entries that sit in bearcub's region: the
// region body's parsed entries are taken out of the whole-file entries, one
// match each. The region's own text is not removed from the file.
func vibeUnowned(src string) (map[string]any, []vibeEntry, error) {
	rest, all, err := vibeParts(src)
	if err != nil {
		return nil, nil, err
	}
	reg, hasRegion, err := findVibeRegion(src)
	if err != nil {
		return nil, nil, err
	}
	var inRegion []vibeEntry
	if hasRegion {
		if inRegion, err = vibeEntries(src[reg.bodyStart:reg.bodyEnd]); err != nil {
			return nil, nil, err
		}
	}
	used := make([]bool, len(inRegion))
	var kept []vibeEntry
	for _, e := range all {
		matched := false
		for j, r := range inRegion {
			if !used[j] && reflect.DeepEqual(e.table, r.table) {
				used[j], matched = true, true
				break
			}
		}
		if !matched {
			kept = append(kept, e)
		}
	}
	return rest, kept, nil
}

// checkVibeRegion refuses a marker pair that sits inside a TOML value, such as
// a multiline string. The region must hold only comments and [[mcp_servers]]
// blocks: its body parses with no other keys, and removing it from the file
// leaves every other key and every other entry unchanged.
func checkVibeRegion(src string, reg vibeRegion) error {
	errInside := errors.New("bearcub markers found inside a value; edit config.toml by hand")
	body := src[reg.bodyStart:reg.bodyEnd]
	outside := src[:reg.start] + src[reg.end:]
	bodyRest, bodyEnts, err := vibeParts(body)
	if err != nil || len(bodyRest) != 0 {
		return errInside
	}
	rest, ents, err := vibeParts(src)
	if err != nil {
		return errInside
	}
	outRest, outEnts, err := vibeParts(outside)
	if err != nil {
		return errInside
	}
	if !reflect.DeepEqual(rest, outRest) {
		return errInside
	}
	if !sameVibeEntries(ents, append(outEnts, bodyEnts...)) {
		return errInside
	}
	return nil
}

// sameVibeEntries reports whether a and b hold the same entries, in any order.
func sameVibeEntries(a, b []vibeEntry) bool {
	if len(a) != len(b) {
		return false
	}
	used := make([]bool, len(b))
	for _, x := range a {
		found := false
		for j, y := range b {
			if !used[j] && reflect.DeepEqual(x.table, y.table) {
				used[j] = true
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// splitVibeBlocks cuts the region body into one chunk per [[mcp_servers]]
// header. Text before the first header must be blank.
func splitVibeBlocks(body string) ([]string, error) {
	var blocks []string
	var cur strings.Builder
	started := false
	for _, line := range strings.SplitAfter(body, "\n") {
		if line == "" {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == vibeMCPHeader {
			if started {
				blocks = append(blocks, cur.String())
				cur.Reset()
			}
			started = true
		} else if !started && trimmed != "" {
			return nil, errors.New("unexpected text inside bearcub's MCP region; not touched")
		}
		cur.WriteString(line)
	}
	if started {
		blocks = append(blocks, cur.String())
	}
	return blocks, nil
}

// vibeTransport maps a canonical transport to Vibe's spelling.
func vibeTransport(s canon.MCPServer) string {
	if s.Transport == "http" {
		return "streamable-http"
	}
	return s.Transport
}

// vibeSupport reports why a server cannot be written, or "" when it can.
// Vibe passes an entry's env table to the MCP SDK unchanged and does not expand
// ${NAME} references (vibe 3.1.3, vibe/core/config/models.py MCPStdio and
// vibe/core/tools/mcp/tools.py build_stdio_params; no expandvars or "${" in
// vibe/core). So a server with env names is not written: the user must add
// its env by hand.
func vibeSupport(s canon.MCPServer) string {
	switch s.Transport {
	case "stdio":
		if s.Command == "" {
			return "stdio server has no command"
		}
		if len(s.EnvKeys) > 0 {
			return "vibe does not expand ${NAME}; add env to this server yourself"
		}
	case "http":
		if s.URL == "" {
			return "http server has no url"
		}
	default:
		return "vibe does not support transport " + s.Transport
	}
	return ""
}

// vibeDesired returns the keys of one [[mcp_servers]] block. Servers with env
// names are never written (see vibeSupport), so no env key is produced.
func vibeDesired(s canon.MCPServer) map[string]any {
	m := map[string]any{"name": s.Name, "transport": vibeTransport(s)}
	if s.Transport == "stdio" {
		m["command"] = s.Command
		if len(s.Args) > 0 {
			m["args"] = anyStrings(s.Args)
		}
	} else {
		m["url"] = s.URL
	}
	return m
}

// vibeBlock renders one owned server as a [[mcp_servers]] block. The values
// are encoded by toml-edit; only the header line is written here.
func vibeBlock(s canon.MCPServer) (string, error) {
	doc, err := tomledit.Parse("")
	if err != nil {
		return "", err
	}
	d := vibeDesired(s)
	keys := sortedMapKeys(d)
	// name and transport first, the rest in key order.
	sort.SliceStable(keys, func(i, j int) bool {
		return vibeKeyRank(keys[i]) < vibeKeyRank(keys[j])
	})
	for _, k := range keys {
		if err := doc.Insert([]string{k}, d[k]); err != nil {
			return "", err
		}
	}
	return vibeMCPHeader + "\n" + doc.String(), nil
}

func vibeKeyRank(k string) int {
	switch k {
	case "name":
		return 0
	case "transport":
		return 1
	}
	return 2
}

// vibeIdentical reports whether an existing entry has the same shape as the
// canonical server. The same rules as the other writers apply (see entryShape):
// any extra key makes the entry different. Both "http" and "streamable-http"
// are read as http, since vibe's models.py accepts both.

func vibeIdentical(entry map[string]any, s canon.MCPServer) bool {
	m := make(map[string]any, len(entry))
	for k, v := range entry {
		if k != "name" {
			m[k] = v
		}
	}
	if t, ok := m["transport"]; ok {
		ts, ok := t.(string)
		if !ok {
			return false
		}
		if ts == "streamable-http" {
			ts = "http"
		}
		delete(m, "transport")
		m["type"] = ts
	}
	sh, ok := entryShape(m, "type")
	return ok && reflect.DeepEqual(sh, canonShape(s))
}

// planVibeMCP plans the MCP entries in ~/.vibe/config.toml. See the comment at
// the top of this file for the rules.
func planVibeMCP(res canon.Resolved, store canon.Store, home string) ([]Change, error) {
	const agent = "vibe"
	path := filepath.Join(home, ".vibe", "config.toml")
	old, exists, err := readTarget(path)
	if err != nil {
		return nil, err
	}
	src := string(old)
	if _, err := tomledit.Parse(src); err != nil {
		return nil, fmt.Errorf("configwrite: %s: malformed TOML; not touched", path)
	}
	reg, hasRegion, err := findVibeRegion(src)
	if err != nil {
		return nil, fmt.Errorf("configwrite: %s: %w", path, err)
	}
	if hasRegion {
		if err := checkVibeRegion(src, reg); err != nil {
			return nil, fmt.Errorf("configwrite: %s: %w; not touched", path, err)
		}
	}
	outside, body := src, ""
	if hasRegion {
		outside = src[:reg.start] + src[reg.end:]
		body = src[reg.bodyStart:reg.bodyEnd]
	}
	outEntries, err := vibeEntries(outside)
	if err != nil {
		return nil, fmt.Errorf("configwrite: %s: %w; not touched", path, err)
	}
	unowned := map[string]map[string]any{}
	for _, e := range outEntries {
		if _, dup := unowned[e.name]; !dup {
			unowned[e.name] = e.table
		}
	}

	// Region blocks, keyed by server name. Each block must hold one entry.
	regionText := map[string]string{}
	if hasRegion {
		chunks, err := splitVibeBlocks(body)
		if err != nil {
			return nil, fmt.Errorf("configwrite: %s: %w", path, err)
		}
		for _, ch := range chunks {
			ents, err := vibeEntries(ch)
			if err != nil || len(ents) != 1 || ents[0].name == "" {
				return nil, fmt.Errorf("configwrite: %s: bearcub's MCP region is damaged; not touched", path)
			}
			if _, dup := regionText[ents[0].name]; dup {
				return nil, fmt.Errorf("configwrite: %s: bearcub's MCP region repeats %q; not touched", path, ents[0].name)
			}
			regionText[ents[0].name] = ch
		}
	}

	owned, err := readOwned(store.Root, agent, path)
	if err != nil {
		return nil, err
	}
	present := func(name string) bool {
		_, u := unowned[name]
		_, r := regionText[name]
		return u || r
	}
	identical := func(s canon.MCPServer) bool {
		t, ok := unowned[s.Name]
		return ok && vibeIdentical(t, s)
	}
	c := classify(res.MCP, owned, present, identical, vibeSupport, keepFunc(store, agent, true))

	// A server already adopted (outside the region) is not written again. If
	// it no longer matches the canonical server, that is a conflict: bearcub
	// will not edit text it does not own.
	var toWrite []canon.MCPServer
	var changedAdopted []string
	for _, s := range c.write {
		if t, ok := unowned[s.Name]; ok {
			if !vibeIdentical(t, s) {
				changedAdopted = append(changedAdopted, s.Name)
			}
			continue
		}
		toWrite = append(toWrite, s)
	}

	// Final region content: new blocks, kept blocks (owned, not removed), and
	// nothing else. A region block that bearcub does not own is a conflict.
	final := map[string]string{}
	for _, s := range toWrite {
		b, err := vibeBlock(s)
		if err != nil {
			return nil, err
		}
		final[s.Name] = b
	}
	ownedSet := map[string]bool{}
	for _, n := range c.owned {
		ownedSet[n] = true
	}
	var stray []string
	for name, text := range regionText {
		if _, done := final[name]; done {
			continue
		}
		if _, adopted := unowned[name]; adopted {
			continue
		}
		switch {
		case ownedSet[name]:
			final[name] = text // redacted or otherwise kept: unchanged
		case owned[name]:
			// Owned but no longer wanted: dropped with the region body.
		default:
			// Not recorded as owned: a conflict. Its text is kept, so the
			// plan does not silently remove what bearcub does not know about.
			stray = append(stray, name)
			final[name] = text
		}
	}
	names := sortedMapKeys(final)
	var newBody strings.Builder
	for _, n := range names {
		newBody.WriteString(final[n])
	}
	if newBody.Len() > 0 && !strings.HasSuffix(newBody.String(), "\n") {
		newBody.WriteString("\n")
	}

	var out []Change
	for _, n := range stray {
		out = append(out, conflict(agent, path, "mcp server "+n+" is inside bearcub's MCP region but not recorded as owned"))
	}
	for _, n := range changedAdopted {
		out = append(out, conflict(agent, path, "mcp server "+n+" was adopted but has changed since; bearcub does not edit it"))
	}
	for _, n := range c.conflicts {
		out = append(out, conflict(agent, path, "mcp server "+n+" exists and is not managed by bearcub"))
	}

	next, err := vibeNext(src, reg, hasRegion, newBody.String(), len(names) > 0)
	if err != nil {
		return nil, err
	}
	if err := verifyVibe(src, next, names); err != nil {
		return nil, fmt.Errorf("configwrite: %s: %w; not written", path, err)
	}
	if next != src && !(next == "" && !exists) {
		kind := KindUpdate
		oldBytes := old
		if !exists {
			kind = KindCreate
			oldBytes = nil
		}
		text := "mcp servers: " + strings.Join(names, ", ")
		if len(names) == 0 {
			text = "mcp servers: none"
		}
		out = append(out, Change{Agent: agent, Path: path, Kind: kind, Old: oldBytes, New: []byte(next), Owned: text})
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
	for _, u := range c.unsupported {
		out = append(out, unsupported(agent, "mcp "+u))
	}
	out = append(out, keptNotes(agent, c, store)...)
	return out, nil
}

// vibeNext returns the file text with bearcub's region set to body. An empty
// body removes the region. A new region is appended after one newline.
func vibeNext(src string, reg vibeRegion, hasRegion bool, body string, keep bool) (string, error) {
	switch {
	case !keep && !hasRegion:
		return src, nil
	case !keep:
		prefix, suffix := src[:reg.start], src[reg.end:]
		// A region appended by bearcub sits at the end of the file, after the
		// one newline that vibeNext added before it. Take that newline back.
		if suffix == "" && strings.HasSuffix(prefix, "\n") {
			prefix = prefix[:len(prefix)-1]
		}
		return prefix + suffix, nil
	case !hasRegion:
		sep := ""
		if src != "" {
			sep = "\n"
		}
		return src + sep + vibeBegin + "\n" + body + vibeEnd + "\n", nil
	default:
		return src[:reg.bodyStart] + body + src[reg.bodyEnd:], nil
	}
}

// verifyVibe checks next against orig. What bearcub does not own must match:
// every top-level key except mcp_servers, and every mcp_servers entry outside
// bearcub's region, compared as parsed values. The region of next must hold
// exactly the planned names. Only the region's entries are set aside, and they
// are taken from the parse, so text edits anywhere else are caught.
func verifyVibe(orig, next string, names []string) error {
	if _, err := tomledit.Parse(next); err != nil {
		return errors.New("the new file does not parse")
	}
	restBefore, entsBefore, err := vibeUnowned(orig)
	if err != nil {
		return err
	}
	restAfter, entsAfter, err := vibeUnowned(next)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(restBefore, restAfter) || !sameVibeEntries(entsBefore, entsAfter) {
		return errors.New("the change would alter an entry outside bearcub's region")
	}
	reg, hasRegion, err := findVibeRegion(next)
	if err != nil {
		return err
	}
	body := ""
	if hasRegion {
		body = next[reg.bodyStart:reg.bodyEnd]
	}
	regEntries, err := vibeEntries(body)
	if err != nil {
		return err
	}
	if len(regEntries) != len(names) {
		return errors.New("the region does not hold the planned servers")
	}
	got := map[string]bool{}
	for _, e := range regEntries {
		got[e.name] = true
	}
	for _, n := range names {
		if !got[n] {
			return errors.New("the region does not hold the planned servers")
		}
	}
	return nil
}
