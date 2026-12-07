package configcli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/agentconfig"
	"github.com/1xxalexx1/bearcub/internal/canon"
	"github.com/1xxalexx1/bearcub/internal/configwrite"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// cmdImport is the staged import: read, show what would be saved, then save on
// confirmation. It reads the home directory only, unless --project is given,
// which also reads the project's files (a cloned repository, so untrusted).
func cmdImport(ctx context.Context, args []string, env Env) int {
	fs := newFlagSet("import", env)
	agentsFlag := fs.String("agents", "", "comma-separated agents to import (default: all)")
	force := fs.Bool("force", false, "overwrite store files that already exist")
	project := fs.Bool("project", false, "also read the project directory's files (.mcp.json, CLAUDE.md); their servers stay project-scoped")
	yes := fs.Bool("yes", false, "save without asking")
	verbose := fs.Bool("verbose", false, "list every warning instead of grouping them")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return exitError
	}
	if len(pos) > 0 {
		return fail(env, "import takes no positional arguments")
	}
	var names []string
	if *agentsFlag != "" {
		names = strings.Split(*agentsFlag, ",")
	}
	agents, err := resolveAgents(names)
	if err != nil {
		return fail(env, "%v", err)
	}
	if err := checkPaths(env, true); err != nil {
		return fail(env, "%v", err)
	}
	if !*yes && !env.IsTTY {
		return fail(env, "refusing to import: not a terminal; pass --yes to import without a prompt")
	}
	if !*force {
		_, empty, err := loadStore(env)
		if err != nil {
			return fail(env, "%v", err)
		}
		if !empty {
			return fail(env, "a canonical store already exists in %s (use --force to overwrite; files the store does not mention are left alone)", env.CanonRoot)
		}
	}
	projectDir := ""
	if *project {
		if env.ProjectDir == "" {
			return fail(env, "--project needs a project directory")
		}
		projectDir = env.ProjectDir
	}
	if err := ctx.Err(); err != nil {
		return fail(env, "import cancelled: %v", err)
	}

	// Stage zero: list what would be read, by type and size, without opening
	// anything. Project files come from a cloned repository, so with --project
	// they are listed and then asked about before any of them is read.
	cands := agentconfig.Candidates(env.Home, projectDir, agents)
	w := env.Stdout
	fmt.Fprintln(w, "Files the import would read (listed by type and size; nothing is read yet):")
	printCandidates(w, cands)
	if projectDir != "" && hasProjectCandidate(cands) {
		if *yes {
			fmt.Fprintln(w, "Reading the project files above (--yes).")
		} else if !confirm(env, "Read the project files listed above for this import?") {
			fmt.Fprintln(w, "Aborted. Nothing read or written.")
			return exitError
		}
	}
	if err := ctx.Err(); err != nil {
		return fail(env, "import cancelled: %v", err)
	}

	// Stage one: read and build. Nothing is written yet.
	store, err := canon.Build(ctx, env.Home, projectDir, agents)
	if err != nil {
		return fail(env, "%v", err)
	}
	if err := ctx.Err(); err != nil {
		return fail(env, "import cancelled: %v", err)
	}
	// A forced import for some agents keeps the rest of the store. The full
	// import replaces it, and lists what that removes.
	var removed []string
	if *force && !canon.IsFullImport(agents) {
		existing, empty, err := loadStore(env)
		if err != nil {
			return fail(env, "the existing store cannot be read, so a partial forced import cannot keep it: %v", err)
		}
		if !empty {
			store, _ = canon.MergeForced(existing, store, agents)
		}
	} else if *force {
		existing, empty, err := loadStore(env)
		if err == nil && !empty {
			store, removed = canon.MergeForced(existing, store, agents)
		}
	}
	fmt.Fprintf(w, "Import to %s (nothing is written yet):\n", env.CanonRoot)
	if projectDir != "" {
		fmt.Fprintf(w, "  project files included: %s\n", projectDir)
	} else {
		fmt.Fprintln(w, "  home files only (pass --project to read the project directory too)")
	}
	for _, line := range canon.ImportPreview(store, agents) {
		fmt.Fprintln(w, line)
	}
	if len(removed) > 0 {
		fmt.Fprintf(w, "MCP servers will be removed: %s (the current mcp.toml is backed up first)\n", strings.Join(removed, ", "))
	}
	fmt.Fprintln(w)
	printWarnings(w, store.Warnings, *verbose)

	// Stage two: save only on confirmation.
	if !*yes && !confirm(env, fmt.Sprintf("Save this import to %s?", env.CanonRoot)) {
		fmt.Fprintln(w, "Aborted. Nothing written.")
		return exitError
	}
	if *yes {
		fmt.Fprintln(w, "Saving (--yes).")
	}
	store.Root = env.CanonRoot
	backupDir, backed, err := store.SaveWithBackups(env.CanonRoot, canon.SaveOptions{Overwrite: *force})
	if err != nil {
		return fail(env, "%v", err)
	}
	for _, rel := range backed {
		fmt.Fprintf(w, "backed up %s to %s\n", rel, filepath.Join(backupDir, filepath.FromSlash(rel)))
	}

	fmt.Fprintf(w, "Imported into %s\n", env.CanonRoot)
	for _, a := range agents {
		p := store.Profiles[a]
		fmt.Fprintf(w, "  %-7s %d instruction(s), %d skill(s), %d MCP server(s)\n",
			a, len(p.Prompts), len(p.Skills), len(p.MCP))
	}
	fmt.Fprintf(w, "Sources (%d):\n", len(store.Sources))
	for _, src := range store.Sources {
		fmt.Fprintf(w, "  %s\n", sanitize.Short(src, 200))
	}
	return exitOK
}

// printCandidates lists the candidate paths with their scope, type and size.
func printCandidates(w io.Writer, cs []agentconfig.Candidate) {
	if len(cs) == 0 {
		fmt.Fprintln(w, "  (none found)")
		return
	}
	for _, c := range cs {
		size := ""
		if c.Kind == "file" {
			size = fmt.Sprintf("%d B", c.Size)
		}
		fmt.Fprintf(w, "  %-7s %-8s %-8s %8s  %s\n", c.Agent, c.Scope, c.Kind, size, sanitize.ShortPath(c.Path, 200))
	}
}

func hasProjectCandidate(cs []agentconfig.Candidate) bool {
	for _, c := range cs {
		if c.Scope == agentconfig.ScopeProject {
			return true
		}
	}
	return false
}

// printUnknownNotice says which MCP servers are of unknown origin and so are
// not written to any global config until the user trusts them. It prints
// nothing when there are none.
func printUnknownNotice(w io.Writer, s canon.Store) {
	names := s.UnknownScopes()
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(w, "Not trusted yet: %d MCP server(s) of unknown origin (the store was written before scopes were recorded): %s\n",
		len(names), strings.Join(names, ", "))
	fmt.Fprintf(w, "They are not written to any global config. Review and trust each with: bearcub config trust <name>\n\n")
}

func cmdShow(args []string, env Env) int {
	fs := newFlagSet("show", env)
	verbose := fs.Bool("verbose", false, "list every warning instead of grouping them")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return exitError
	}
	if len(pos) > 1 {
		return fail(env, "show takes at most one agent")
	}
	if len(pos) == 1 {
		agents, err := resolveAgents(pos)
		if err != nil {
			return fail(env, "%v", err)
		}
		return showAgent(env, agents[0])
	}
	return showStore(env, *verbose)
}

// printWarnings lists warnings the way import and show print them. Runs of
// more than three of one kind are grouped unless verbose is set.
func printWarnings(w io.Writer, ws []agentconfig.Warning, verbose bool) {
	if len(ws) == 0 {
		fmt.Fprintln(w, "No warnings.")
		return
	}
	fmt.Fprintln(w, "Warnings:")
	for _, s := range agentconfig.Summarize(ws, agentconfig.SummaryOptions{Verbose: verbose, Hint: "run with --verbose to list all"}) {
		fmt.Fprintf(w, "  - %s\n", s.Text)
	}
}

func showStore(env Env, verbose bool) int {
	s, empty, err := loadStore(env)
	if err != nil {
		return fail(env, "%v", err)
	}
	w := env.Stdout
	fmt.Fprintf(w, "Canonical store: %s\n", env.CanonRoot)
	if empty {
		fmt.Fprintln(w, "  (empty: run `bearcub config import` first)")
		return exitOK
	}
	fmt.Fprintf(w, "\nPrompts (%d):\n", len(s.Prompts))
	for _, n := range sortedKeys(s.Prompts) {
		fmt.Fprintf(w, "  %-24s %d bytes\n", n, len(s.Prompts[n]))
	}
	fmt.Fprintf(w, "\nSkills (%d):\n", len(s.Skills))
	for _, n := range sortedKeys(s.Skills) {
		sk := s.Skills[n]
		size := 0
		for _, d := range sk.Files {
			size += len(d)
		}
		// File names inside a skill are not listed: they could name
		// something on the denylist. Counts and sizes only.
		fmt.Fprintf(w, "  %-24s %d file(s), %d bytes\n", n, len(sk.Files), size)
	}
	fmt.Fprintf(w, "\nMCP servers (%d):\n", len(s.MCP))
	for _, n := range sortedKeys(s.MCP) {
		m := s.MCP[n]
		fmt.Fprintf(w, "  %-24s %s, env names: %s, scope: %s\n", n, m.Transport, joinOrNone(m.EnvKeys), scopeLabel(m))
	}
	fmt.Fprintf(w, "\nProfiles (%d):\n", len(s.Profiles))
	for _, n := range sortedKeys(s.Profiles) {
		p := s.Profiles[n]
		fmt.Fprintf(w, "  %-8s prompts=%d skills=%d mcp=%d\n", n, len(p.Prompts), len(p.Skills), len(p.MCP))
	}
	// Only warnings found while loading the store are here. Import-time
	// warnings are not saved, so `show` cannot list them.
	if len(s.Warnings) > 0 {
		fmt.Fprintln(w)
		printWarnings(w, s.Warnings, verbose)
	}
	return exitOK
}

func showAgent(env Env, agent string) int {
	s, empty, err := loadStore(env)
	if err != nil {
		return fail(env, "%v", err)
	}
	if empty {
		return fail(env, "no canonical store in %s; run `bearcub config import` first", env.CanonRoot)
	}
	r, err := s.Resolve(agent)
	if err != nil {
		return fail(env, "%v", err)
	}
	w := env.Stdout
	fmt.Fprintf(w, "Resolved profile for %s\n", agent)
	fmt.Fprintf(w, "\nInstructions: %d prompt(s), %d bytes\n", len(r.PromptNames), len(r.Instructions))
	for _, n := range r.PromptNames {
		fmt.Fprintf(w, "  %s\n", n)
	}
	fmt.Fprintf(w, "\nSkills: %d\n", len(r.Skills))
	for _, sk := range r.Skills {
		fmt.Fprintf(w, "  %-24s %d file(s)\n", sk.Name, len(sk.Files))
	}
	fmt.Fprintf(w, "\nMCP servers: %d\n", len(r.MCP))
	for _, m := range r.MCP {
		fmt.Fprintf(w, "  %-24s %s, env names: %s\n", m.Name, m.Transport, joinOrNone(m.EnvKeys))
	}
	return exitOK
}

func cmdPlan(args []string, env Env) int {
	fs := newFlagSet("plan", env)
	full := fs.Bool("full", false, "show every diff line (lifts the 400-line cap per change)")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return exitError
	}
	agents, err := resolveAgents(pos)
	if err != nil {
		return fail(env, "%v", err)
	}
	store, err := requireStore(env)
	if err != nil {
		return fail(env, "%v", err)
	}
	printUnknownNotice(env.Stdout, store)
	cs, err := buildPlan(env, store, agents)
	if err != nil {
		return fail(env, "%v", err)
	}
	act, conflicts, notes := splitChanges(cs)
	masked := printChanges(env.Stdout, cs, *full)
	printMaskedNote(env.Stdout, masked)
	switch {
	case len(conflicts) > 0:
		fmt.Fprintf(env.Stdout, "\n%d conflict(s): apply would refuse these until they are resolved.\n", len(conflicts))
		return exitError
	case len(act) == 0:
		fmt.Fprintln(env.Stdout, "No changes.")
		return exitOK
	default:
		fmt.Fprintf(env.Stdout, "\n%d change(s) to %d file(s), %d note(s).\n", len(act), countFiles(act), len(notes))
		return exitPending
	}
}

func cmdApply(args []string, env Env) int {
	fs := newFlagSet("apply", env)
	yes := fs.Bool("yes", false, "apply without asking")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return exitError
	}
	agents, err := resolveAgents(pos)
	if err != nil {
		return fail(env, "%v", err)
	}
	if !*yes && !env.IsTTY {
		return fail(env, "refusing to apply: not a terminal; pass --yes to apply without a prompt")
	}
	store, err := requireStore(env)
	if err != nil {
		return fail(env, "%v", err)
	}
	printUnknownNotice(env.Stdout, store)
	cs, err := buildPlan(env, store, agents)
	if err != nil {
		return fail(env, "%v", err)
	}
	act, conflicts, notes := splitChanges(cs)
	if len(conflicts) > 0 {
		printChanges(env.Stdout, cs, false)
		return fail(env, "apply refused: %d conflict(s); resolve them first", len(conflicts))
	}
	if len(act) == 0 {
		// The notes still say why something was left out (a missing profile,
		// an untrusted server).
		printChanges(env.Stdout, notes, false)
		fmt.Fprintln(env.Stdout, "No changes. Nothing written.")
		return exitOK
	}
	printMaskedNote(env.Stdout, printChanges(env.Stdout, cs, false))
	question := fmt.Sprintf("Apply %d changes to %d files?", len(act), countFiles(act))
	if !*yes && !confirm(env, question) {
		fmt.Fprintln(env.Stdout, "Aborted. Nothing written.")
		return exitError
	}
	if *yes {
		fmt.Fprintln(env.Stdout, question+" (--yes)")
	}

	ts, err := configwrite.Apply(cs, backupRoot(env))
	if err != nil {
		return fail(env, "apply failed: %v", err)
	}
	fmt.Fprintf(env.Stdout, "Applied %d changes.\n", len(act))
	if ts != "" {
		fmt.Fprintf(env.Stdout, "Backup timestamp: %s\n", ts)
		fmt.Fprintf(env.Stdout, "Restore with: bearcub config restore %s\n", ts)
	}
	return exitOK
}

func cmdRestore(args []string, env Env) int {
	fs := newFlagSet("restore", env)
	list := fs.Bool("list", false, "list backups")
	yes := fs.Bool("yes", false, "restore without asking")
	force := fs.Bool("force", false, "restore only bearcub's lines in files changed since the apply, if they are still where bearcub put them")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return exitError
	}
	if err := checkPaths(env, true); err != nil {
		return fail(env, "%v", err)
	}
	if *list {
		if len(pos) > 0 {
			return fail(env, "restore --list takes no timestamp")
		}
		return listBackupsCmd(env)
	}
	if len(pos) != 1 {
		return fail(env, "restore takes one backup timestamp (see restore --list)")
	}
	ts := pos[0]
	dir := filepath.Join(backupRoot(env), ts)
	if strings.ContainsAny(ts, `/\`) || ts == "." || ts == ".." {
		return fail(env, "bad backup timestamp")
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return fail(env, "no backup %s (see restore --list)", ts)
	}
	if !*yes && !env.IsTTY {
		return fail(env, "refusing to restore: not a terminal; pass --yes to restore without a prompt")
	}
	fmt.Fprintf(env.Stdout, "Backup %s covers: %s\n", ts, strings.Join(configwrite.BackupAgents(dir), ", "))
	question := "Restore this backup? Files it saved are overwritten with their original bytes."
	if *force {
		question = "Restore this backup with --force? Only the lines bearcub wrote are reversed; your other edits are kept."
	}
	if !*yes && !confirm(env, question) {
		fmt.Fprintln(env.Stdout, "Aborted. Nothing written.")
		return exitError
	}
	if err := configwrite.RestoreForce(backupRoot(env), ts, *force); err != nil {
		return fail(env, "restore failed: %v", err)
	}
	fmt.Fprintf(env.Stdout, "Restored backup %s.\n", ts)
	return exitOK
}

func listBackupsCmd(env Env) int {
	list, err := listBackups(env)
	if err != nil {
		return fail(env, "backups: %v", err)
	}
	imports, err := configwrite.ListImportBackups(backupRoot(env))
	if err != nil {
		return fail(env, "backups: %v", err)
	}
	if len(list) == 0 && len(imports) == 0 {
		fmt.Fprintf(env.Stdout, "No backups in %s\n", backupRoot(env))
		return exitOK
	}
	for _, ts := range list {
		fmt.Fprintf(env.Stdout, "%s  %s\n", ts, strings.Join(configwrite.BackupAgents(filepath.Join(backupRoot(env), ts)), ", "))
	}
	for _, name := range imports {
		fmt.Fprintf(env.Stdout, "%s  import backup (files only, restore by hand)\n", name)
	}
	return exitOK
}

func cmdDrift(args []string, env Env) int {
	fs := newFlagSet("drift", env)
	pos, err := parseArgs(fs, args)
	if err != nil {
		return exitError
	}
	agents, err := resolveAgents(pos)
	if err != nil {
		return fail(env, "%v", err)
	}
	store, err := requireStore(env)
	if err != nil {
		return fail(env, "%v", err)
	}
	if err := checkPaths(env, false); err != nil {
		return fail(env, "%v", err)
	}
	drifted := false
	for _, a := range agents {
		d, err := configwrite.Drift(a, store, env.Home, env.ProjectDir)
		if err != nil {
			return fail(env, "%s: %v", a, err)
		}
		if d {
			drifted = true
			fmt.Fprintf(env.Stdout, "%-7s drift: native config differs from the store\n", a)
		} else {
			fmt.Fprintf(env.Stdout, "%-7s in sync\n", a)
		}
	}
	if drifted {
		return exitPending
	}
	return exitOK
}

// scopeLabel is the scope as the listings show it.
func scopeLabel(m canon.MCPServer) string {
	switch {
	case m.IsUnknown():
		return "unknown (not trusted)"
	case m.IsProject():
		return "project"
	}
	return "user"
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func joinOrNone(xs []string) string {
	if len(xs) == 0 {
		return "none"
	}
	return strings.Join(xs, ",")
}
