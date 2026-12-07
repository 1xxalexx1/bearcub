package configcli

import (
	"fmt"
	"io"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/canon"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// cmdTrust makes MCP servers of unknown origin user-scoped. Every name is
// validated before anything is shown or written: an unknown name fails the
// command and lists all the unknown names. Each named server is then shown
// (command, args, URL, env names), and one question asks for all of them; --yes
// trusts without asking. --all names every server of unknown origin. A project
// server cannot be trusted here: its allow_global switch in mcp.toml is the
// opt-in.
func cmdTrust(args []string, env Env) int {
	fs := newFlagSet("trust", env)
	yes := fs.Bool("yes", false, "trust without asking")
	all := fs.Bool("all", false, "trust every server of unknown origin")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return exitError
	}
	if len(pos) == 0 && !*all {
		return fail(env, "trust takes one or more MCP server names, or --all (see bearcub config show)")
	}
	store, err := requireStore(env)
	if err != nil {
		return fail(env, "%v", err)
	}

	names := pos
	if *all {
		names = append(append([]string(nil), pos...), store.UnknownScopes()...)
	}
	// Validate every name before anything is shown or written.
	var missing, project []string
	seen := map[string]bool{}
	var uniq []string
	for _, n := range names {
		if seen[n] {
			continue
		}
		seen[n] = true
		uniq = append(uniq, n)
		m, ok := store.MCP[n]
		switch {
		case !ok:
			missing = append(missing, n)
		case m.IsProject():
			project = append(project, n)
		}
	}
	if len(missing) > 0 {
		return fail(env, "no MCP server named %s (see bearcub config show)", canon.QuoteList(sanitizeNames(missing)))
	}
	if len(project) > 0 {
		return fail(env, "MCP server %s is project-scoped; trust does not apply to it (allow_global in mcp.toml is the opt-in)", canon.QuoteList(sanitizeNames(project)))
	}

	var pending []string
	w := env.Stdout
	for _, n := range uniq {
		m := store.MCP[n]
		if !m.IsUnknown() {
			fmt.Fprintf(w, "%s: already user-scoped; nothing to trust\n", sanitize.Short(n, 64))
			continue
		}
		pending = append(pending, n)
	}
	if len(pending) == 0 {
		fmt.Fprintln(w, "Nothing to trust.")
		return exitOK
	}
	for _, n := range pending {
		printServer(w, store.MCP[n], trustReceivers(store, n))
	}

	if !*yes && !env.IsTTY {
		return fail(env, "refusing to trust: not a terminal; pass --yes to trust without a prompt")
	}
	question := fmt.Sprintf("Trust %s? They become user-scoped and are written to the global configs their profiles list.", strings.Join(pending, ", "))
	if !*yes && !confirm(env, question) {
		fmt.Fprintln(w, "Aborted. Nothing written.")
		return exitError
	}
	if *yes {
		fmt.Fprintln(w, question+" (--yes)")
	}

	trusted, err := canon.TrustMCP(env.CanonRoot, pending, env.Now())
	if err != nil {
		return fail(env, "%v", err)
	}
	for _, m := range trusted {
		fmt.Fprintf(w, "trusted %s (source: %s)\n", m.Name, sanitize.Short(m.Source, 80))
	}
	fmt.Fprintln(w, "Run bearcub config plan to see where it would be written.")
	return exitOK
}

// sanitizeNames shortens names for an error message.
func sanitizeNames(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = sanitize.Short(n, 64)
	}
	return out
}

// trustReceivers names the agent profiles that would receive the server once
// it is trusted. Only the global targets take user-scope MCP servers (Claude
// keeps its user-scope servers in ~/.claude.json, which bearcub does not write,
// and Hermes writes none), so only codex and vibe are checked.
func trustReceivers(s canon.Store, name string) []string {
	var out []string
	for _, agent := range []string{"codex", "vibe"} {
		if _, ok := s.Profiles[agent]; !ok {
			continue
		}
		res, err := s.Resolve(agent)
		if err != nil {
			continue
		}
		for _, m := range res.MCP {
			if m.Name == name {
				out = append(out, agent)
				break
			}
		}
	}
	return out
}

// printServer shows what trusting a server means: the command and its
// arguments, the URL, the env variable names (never their values), and the
// agent profiles that would receive it after trusting.
func printServer(w io.Writer, m canon.MCPServer, receivers []string) {
	fmt.Fprintf(w, "\n%s (%s, from %s)\n", sanitize.Short(m.Name, 64), m.Transport, sanitize.Short(sourceOrHand(m), 120))
	if m.Command != "" {
		fmt.Fprintf(w, "  command: %s\n", sanitize.Short(m.Command, 200))
	}
	for _, a := range m.Args {
		fmt.Fprintf(w, "  arg:     %s\n", sanitize.Short(a, 200))
	}
	if m.URL != "" {
		fmt.Fprintf(w, "  url:     %s\n", sanitize.Short(m.URL, 200))
	}
	fmt.Fprintf(w, "  env names: %s\n", joinOrNone(m.EnvKeys))
	if len(receivers) > 0 {
		fmt.Fprintf(w, "  profiles that would receive it: %s\n", strings.Join(receivers, ", "))
	} else {
		fmt.Fprintln(w, "  profiles that would receive it: none (no codex or vibe profile lists it; nothing would be written)")
	}
	for _, note := range m.Notes() {
		if strings.HasPrefix(note, "scope unknown") {
			continue
		}
		fmt.Fprintf(w, "  warning: %s\n", sanitize.Short(note, 200))
	}
	if m.Redacted {
		fmt.Fprintln(w, "  note: secret-looking args were redacted at import; the server is not written back")
	}
}

// sourceOrHand names where a server came from. A server of unknown scope with
// no recorded source comes from a store written before format 2, so its origin
// is said to be unknown, not "by hand".
func sourceOrHand(m canon.MCPServer) string {
	switch {
	case m.Source != "":
		return m.Source
	case m.IsUnknown():
		return canon.OriginUnknown
	}
	return "by hand"
}
