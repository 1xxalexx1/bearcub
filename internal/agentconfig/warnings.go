package agentconfig

import (
	"fmt"
	"sort"
	"strings"
)

// Warning kinds. The codes are stable: summaries group by them and tests
// match them. A message stays human text and may change; a Kind does not.
const (
	WarnSymlink      = "symlink-skipped" // Variant is "dangling" or "live"
	WarnDenylisted   = "denylisted"      // a file name refused by the credential denylist
	WarnReserved     = "reserved-name"   // the bearcub marker inside a skill
	WarnTooLarge     = "too-large"       // a file, skill or instruction over a size cap
	WarnParse        = "parse-error"     // a config file that could not be parsed or has an unexpected shape
	WarnRead         = "read-error"      // a file or directory that could not be read
	WarnNotRegular   = "not-regular"     // a skill entry that is neither a file nor a directory
	WarnInvalid      = "invalid-entry"   // a name or entry that cannot be used
	WarnNotImported  = "not-imported"    // a scope or file that is deliberately not imported
	WarnConflict     = "name-conflict"   // a name taken by a different definition
	WarnNotice       = "notice"          // information the user should act on
	WarnUnknownAgent = "unknown-agent"   // an agent name bearcub does not know
	WarnCancelled    = "cancelled"       // the import was cancelled
	WarnInternal     = "internal"        // a recovered panic in an importer
)

// alwaysListed kinds are never folded into a summary: a parse error or a
// denylist refusal matters on its own.
var alwaysListed = map[string]bool{
	WarnParse:      true,
	WarnDenylisted: true,
}

// Warning is one non-fatal problem found while importing or loading config.
// Agent is the agent it concerns, "" for the store itself. Subject names the
// entry (a skill, a file, a server) for summaries. Message is the full text
// without the agent prefix; Line adds it back.
type Warning struct {
	Agent   string
	Kind    string
	Variant string
	Subject string
	Message string
}

// Line is the warning as one line of text: "agent: message", or the message
// alone when no agent is set.
func (w Warning) Line() string {
	if w.Agent == "" {
		return w.Message
	}
	return w.Agent + ": " + w.Message
}

// Summary is one row of a warnings list: a single warning, or a group of
// more than three of the same agent and kind.
type Summary struct {
	Text  string
	Items []Warning
}

// SummaryOptions controls Summarize. Hint is the sentence that tells the user
// how to list everything, for example "run with --verbose to list all".
type SummaryOptions struct {
	Verbose bool
	Hint    string
}

// groupThreshold is the largest count still listed one warning per line.
const groupThreshold = 3

// examplesShown is how many subjects a group line names.
const examplesShown = 3

// Summarize orders ws by agent, then severity, then kind, then subject and
// message, so the result does not depend on the order of ws. It folds runs of
// more than three warnings of one agent and kind into one line. Verbose, or a
// kind that is always listed, gives one line per warning.
func Summarize(ws []Warning, opt SummaryOptions) []Summary {
	sorted := append([]Warning(nil), ws...)
	sort.SliceStable(sorted, func(a, b int) bool {
		x, y := sorted[a], sorted[b]
		if x.Agent != y.Agent {
			return agentRank(x.Agent) < agentRank(y.Agent)
		}
		if sx, sy := severity(x.Kind), severity(y.Kind); sx != sy {
			return sx < sy
		}
		if x.Kind != y.Kind {
			return x.Kind < y.Kind
		}
		// Inside a kind the order comes from the entries, not the input.
		if x.Subject != y.Subject {
			return x.Subject < y.Subject
		}
		return x.Message < y.Message
	})
	var out []Summary
	for i := 0; i < len(sorted); {
		j := i + 1
		for j < len(sorted) && sorted[j].Agent == sorted[i].Agent && sorted[j].Kind == sorted[i].Kind {
			j++
		}
		run := sorted[i:j]
		i = j
		if opt.Verbose || alwaysListed[run[0].Kind] || len(run) <= groupThreshold {
			for _, w := range run {
				out = append(out, Summary{Text: w.Line(), Items: []Warning{w}})
			}
			continue
		}
		out = append(out, Summary{Text: groupLine(run, opt.Hint), Items: append([]Warning(nil), run...)})
	}
	return out
}

// groupLine is "hermes: 107 symlinks skipped (dangling: 107) — e.g. a, b, c;
// run with --verbose to list all".
func groupLine(run []Warning, hint string) string {
	counts := map[string]int{}
	for _, w := range run {
		counts[w.Variant]++
	}
	var variants []string
	for v := range counts {
		if v != "" {
			variants = append(variants, v)
		}
	}
	sort.Strings(variants)
	var parts []string
	for _, v := range variants {
		parts = append(parts, fmt.Sprintf("%s: %d", v, counts[v]))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %d %s", run[0].Agent, len(run), kindNoun(run[0].Kind))
	if len(parts) > 0 {
		fmt.Fprintf(&b, " (%s)", strings.Join(parts, ", "))
	}
	var names []string
	for _, w := range run {
		if len(names) == examplesShown {
			break
		}
		names = append(names, w.Subject)
	}
	fmt.Fprintf(&b, " — e.g. %s", strings.Join(names, ", "))
	if hint != "" {
		b.WriteString("; " + hint)
	}
	return b.String()
}

// kindNoun is the plural phrase a group line uses for a kind.
func kindNoun(kind string) string {
	switch kind {
	case WarnSymlink:
		return "symlinks skipped"
	case WarnTooLarge:
		return "entries too large"
	case WarnNotRegular:
		return "entries not regular files"
	case WarnInvalid:
		return "invalid entries skipped"
	case WarnRead:
		return "files not read"
	case WarnNotImported:
		return "entries not imported"
	case WarnConflict:
		return "name conflicts"
	case WarnNotice:
		return "notices"
	case WarnReserved:
		return "reserved names skipped"
	}
	return "warnings (" + kind + ")"
}

// severity ranks kinds for ordering: errors first, then warnings, then notes.
func severity(kind string) int {
	switch kind {
	case WarnParse, WarnRead, WarnInternal, WarnUnknownAgent, WarnCancelled:
		return 0
	case WarnDenylisted, WarnTooLarge, WarnReserved, WarnConflict, WarnInvalid:
		return 1
	}
	return 2
}

// agentRank sorts agents by name, with the store-level warnings (no agent)
// last.
func agentRank(agent string) string {
	if agent == "" {
		return "￿"
	}
	return agent
}
