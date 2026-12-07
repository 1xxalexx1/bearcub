package canon

import (
	"fmt"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// OriginUnknown is how a server with no recorded source and unknown scope is
// described: it was read from a store written before format 2 (see
// config-import.md), so nothing says where it came from.
const OriginUnknown = "origin unknown (pre-format-2 store)"

// previewMax caps one path or command in the preview. The text comes from the
// imported files, so it is shown cut and with control characters removed.
const previewMax = 200

// ImportPreview lists what an import would save, for the confirmation step:
// the files it read, then every MCP server with its source, and a warning
// line for each server that is project-scoped, runs a shell or has a relative
// command. Nothing here is a secret: env values were never read.
func ImportPreview(s Store, agents []string) []string {
	var out []string
	out = append(out, "Files read:")
	if len(s.Sources) == 0 {
		out = append(out, "  (none)")
	}
	for _, src := range s.Sources {
		out = append(out, "  "+sanitize.Short(src, previewMax))
	}
	out = append(out, "", "MCP servers:")
	names := sortedKeys(s.MCP)
	if len(names) == 0 {
		out = append(out, "  (none)")
	}
	for _, n := range names {
		m := s.MCP[n]
		scope := ""
		if m.IsProject() {
			scope = " (project)"
		}
		origin := "from " + sanitize.Short(m.Source, previewMax)
		switch {
		case m.Source == "" && m.IsUnknown():
			origin = OriginUnknown
		case m.Source == "":
			origin = "from by hand"
		}
		out = append(out, fmt.Sprintf("  %-24s %s, %s%s", sanitize.Short(n, 64), m.Transport, origin, scope))
		if m.IsProject() {
			out = append(out, "      warning: project-scoped: never written to a global config unless allow_global is set")
		}
		if m.ShellCommand() {
			out = append(out, fmt.Sprintf("      warning: command %s runs a shell", sanitize.Short(m.Command, previewMax)))
		}
		if m.RelativeCommand() {
			out = append(out, fmt.Sprintf("      warning: command %s is a relative path; refused for global targets", sanitize.Short(m.Command, previewMax)))
		}
		if contains(s.Kept, n) {
			out = append(out, keptLine(n, m, s.KeptDiffers[n]))
		}
	}
	out = append(out, "", "Profiles: "+profileSummary(s, agents))
	return out
}

// keptLine says why an untrusted entry was kept in place of a fresh copy. A
// project server cannot be trusted by bearcub config trust, so its line names
// the allow_global switch instead. When the dropped fresh copy had a different
// definition, origin is "home" or "project" and the line says it was not
// imported.
func keptLine(name string, m MCPServer, origin string) string {
	short := sanitize.Short(name, 64)
	line := fmt.Sprintf("  %s: kept as unknown (an existing untrusted entry; run bearcub config trust %s)", short, short)
	if m.IsProject() {
		line = fmt.Sprintf("  %s: kept as project (from %s; a project server is never written to a global config unless allow_global = true is set on it in mcp.toml)",
			short, sanitize.Short(m.Source, previewMax))
	}
	if origin != "" {
		line += fmt.Sprintf(" (your %s copy differs and was not imported)", origin)
	}
	return line
}

// profileSummary names the agents with a profile in this import and those left
// empty on purpose.
func profileSummary(s Store, agents []string) string {
	var empty []string
	for _, a := range KnownAgents {
		if !contains(agents, a) {
			empty = append(empty, a)
		}
	}
	if len(empty) == 0 {
		return "all agents imported"
	}
	return "imported " + strings.Join(agents, ", ") + "; " + strings.Join(empty, ", ") + " get an empty profile"
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
