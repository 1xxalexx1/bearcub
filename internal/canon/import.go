package canon

import (
	"context"
	"os"
	"path/filepath"
	"sort"

	"github.com/1xxalexx1/bearcub/internal/agentconfig"
)

// KnownAgents are the agents a store can hold a profile for. Keep it in step
// with configwrite.Agents (configwrite's tests check that it is).
var KnownAgents = []string{"claude", "codex", "vibe", "hermes"}

// Build reads the named agents' config and returns the store it would save.
// It writes nothing. The import is home-only: project is "" by default, and
// is set only on an explicit project opt-in (project files come from a cloned
// repository). Sources in the result lists every file that was read.
//
// Every known agent that was not imported gets an explicit empty profile.
// Without one, a missing profile would mean "everything of that kind", and a
// later apply for that agent would pick up servers imported for another one.
func Build(ctx context.Context, home, project string, agents []string) (Store, error) {
	imp := &agentconfig.Importer{
		Home:       home,
		ProjectDir: project,
		ReadFile:   agentconfig.ReadFileBounded,
		ReadSafe:   agentconfig.ReadFileSafe,
		ReadDir:    os.ReadDir,
		Stat:       os.Stat,
		Lstat:      os.Lstat,
	}
	snaps := imp.ImportAll(ctx, agents)
	store := FromSnapshots(snaps)
	seen := map[string]bool{}
	for _, sn := range snaps {
		for _, src := range sn.Sources {
			// A skill's SKILL.md can be read twice in one import; list it once.
			if !seen[src] {
				seen[src] = true
				store.Sources = append(store.Sources, src)
			}
		}
	}
	for _, a := range KnownAgents {
		if _, ok := store.Profiles[a]; !ok {
			store.Profiles[a] = Profile{Prompts: []string{}, Skills: []string{}, MCP: []string{}}
		}
	}
	return store, nil
}

// Import is Build followed by Save under root. overwrite is passed to Save:
// without it, an existing file under root makes the import fail before
// anything is written. With overwrite, each store file that changes is first
// copied to <root>/backups/import-<timestamp>/, and a notice in the returned
// store's Warnings names each copy. A store file with secret-shaped text stops
// the import before anything is written. The returned store is the one that
// was built, even when saving failed.
func Import(ctx context.Context, home, project string, agents []string, root string, overwrite bool) (Store, error) {
	store, err := Build(ctx, home, project, agents)
	if err != nil {
		return store, err
	}
	store.Root = root
	backupDir, backed, err := store.save(root, SaveOptions{Overwrite: overwrite})
	for _, rel := range backed {
		store.Warnings = append(store.Warnings, agentconfig.Warning{Kind: agentconfig.WarnNotice, Subject: rel,
			Message: "backed up " + rel + " to " + filepath.Join(backupDir, filepath.FromSlash(rel))})
	}
	return store, err
}

// MergeForced is the store a forced import saves. existing is the store on
// disk and fresh the one Build made from agents.
//
// A forced import for every known agent replaces the store: the result is
// fresh, and removed lists the user-scoped servers that existed and are gone
// (the caller shows them before the save). A forced import for some agents
// only re-imports those agents. Every existing server, prompt and skill is
// kept, and the profiles of agents not imported are kept; the re-imported
// agents get their fresh profiles and servers. A re-imported server whose name
// is taken by a different definition is saved as "<agent>-<name>", with a
// warning, so no existing server is overwritten. Nothing is removed in this
// case.
//
// Untrusted entries on disk (unknown or project scope) are never upgraded. A
// fresh server whose name or definition matches one of them is dropped, and
// the existing entry keeps its scope and source; the profiles point at it.
// The full import carries every untrusted entry over unchanged. Each kept
// entry is listed in merged.Kept for the preview. Only `bearcub config trust`
// makes such a server user-scoped.
func MergeForced(existing, fresh Store, agents []string) (merged Store, removed []string) {
	full := IsFullImport(agents)
	out := newStore(existing.Root)
	if full {
		out.Root = fresh.Root
		for n, v := range fresh.Prompts {
			out.Prompts[n] = v
		}
		for n, v := range fresh.Skills {
			out.Skills[n] = v
		}
		for a, p := range fresh.Profiles {
			out.Profiles[a] = p
		}
	} else {
		for n, v := range existing.Prompts {
			out.Prompts[n] = v
		}
		for n, v := range existing.Skills {
			out.Skills[n] = v
		}
		for a, p := range existing.Profiles {
			out.Profiles[a] = p
		}
		for n, v := range fresh.Prompts {
			out.Prompts[n] = v
		}
		for n, v := range fresh.Skills {
			out.Skills[n] = v
		}
	}
	out.Warnings = append(out.Warnings, fresh.Warnings...)
	out.Sources = append(out.Sources, fresh.Sources...)

	// keptFor maps a fresh server name to the untrusted entry that is kept
	// in its place, when the name or the definition matches one.
	keptFor := map[string]string{}
	differs := map[string]string{}
	for _, n := range sortedKeys(fresh.MCP) {
		if kept, ok := matchUntrusted(existing, n, fresh.MCP[n]); ok {
			keptFor[n] = kept
			if _, seen := differs[kept]; !seen && !sameDefinition(existing.MCP[kept], fresh.MCP[n]) {
				origin := "home"
				if fresh.MCP[n].IsProject() {
					origin = "project"
				}
				differs[kept] = origin
			}
		}
	}
	out.KeptDiffers = differs
	keep := func(name string) {
		if !contains(out.Kept, name) {
			out.Kept = append(out.Kept, name)
		}
	}
	refer := func(name string) string {
		if kept, ok := keptFor[name]; ok {
			keep(kept)
			return kept
		}
		return name
	}

	if full {
		for _, n := range sortedKeys(fresh.MCP) {
			if _, ok := keptFor[n]; ok {
				continue
			}
			out.MCP[n] = fresh.MCP[n]
		}
		for a, p := range out.Profiles {
			out.Profiles[a] = mapProfileMCP(p, refer)
		}
		// Every untrusted entry on disk is carried over, whether or not a
		// fresh profile names it. A user-scoped one the import does not
		// find any more is removed.
		for _, n := range sortedKeys(existing.MCP) {
			e := existing.MCP[n]
			if e.Untrusted() {
				if _, ok := out.MCP[n]; !ok {
					out.MCP[n] = e
				}
				keep(n)
				continue
			}
			if _, ok := fresh.MCP[n]; !ok {
				removed = append(removed, n)
			}
		}
		for _, a := range KnownAgents {
			if _, ok := out.Profiles[a]; !ok {
				out.Profiles[a] = Profile{Prompts: []string{}, Skills: []string{}, MCP: []string{}}
			}
		}
		out.Kept = sortedStrings(out.Kept)
		return out, removed
	}

	for n, v := range existing.MCP {
		out.MCP[n] = v
	}
	for _, a := range agents {
		fp, ok := fresh.Profiles[a]
		if !ok {
			continue
		}
		prof := Profile{Prompts: fp.Prompts, Skills: fp.Skills, MCP: []string{}}
		for _, n := range fp.MCP {
			if kept, ok := keptFor[n]; ok {
				keep(kept)
				prof.MCP = appendOnce(prof.MCP, kept)
				continue
			}
			srv := fresh.MCP[n]
			target := n
			if prev, taken := existing.MCP[n]; taken && !sameDefinition(prev, srv) {
				target = a + "-" + n
				if _, taken := existing.MCP[target]; taken {
					out.warnf(a, agentconfig.WarnConflict, n, "MCP server %q not imported: its name is taken by a server that is kept", n)
					continue
				}
				out.warnf(a, agentconfig.WarnConflict, n, "MCP server %q kept as it was; the import saved its server as %q", n, target)
			}
			srv.Name = target
			out.MCP[target] = srv
			prof.MCP = append(prof.MCP, target)
		}
		out.Profiles[a] = prof
	}
	for _, a := range KnownAgents {
		if _, ok := out.Profiles[a]; !ok {
			out.Profiles[a] = fresh.Profiles[a]
		}
	}
	out.Kept = sortedStrings(out.Kept)
	return out, nil
}

// matchUntrusted reports which untrusted entry of existing a fresh server
// must not replace: the one with the same name, or else one with the same
// definition under another name. Entries are checked in name order.
func matchUntrusted(existing Store, name string, fresh MCPServer) (string, bool) {
	if e, ok := existing.MCP[name]; ok && e.Untrusted() {
		return name, true
	}
	for _, n := range sortedKeys(existing.MCP) {
		e := existing.MCP[n]
		if e.Untrusted() && sameDefinition(e, fresh) {
			return n, true
		}
	}
	return "", false
}

// mapProfileMCP returns p with each MCP reference passed through f.
func mapProfileMCP(p Profile, f func(string) string) Profile {
	mcp := make([]string, 0, len(p.MCP))
	for _, n := range p.MCP {
		mcp = appendOnce(mcp, f(n))
	}
	p.MCP = mcp
	return p
}

func appendOnce(list []string, s string) []string {
	if contains(list, s) {
		return list
	}
	return append(list, s)
}

func sortedStrings(list []string) []string {
	sort.Strings(list)
	return list
}

// IsFullImport reports whether agents names every known agent.
func IsFullImport(agents []string) bool {
	for _, a := range KnownAgents {
		if !contains(agents, a) {
			return false
		}
	}
	return true
}
