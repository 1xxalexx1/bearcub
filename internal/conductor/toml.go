package conductor

import (
	"fmt"
	"strings"
)

// TOML renders a configuration as a fresh conductor.toml. It is what `show`
// prints and what the wizard writes: the effective values, roles in Roles
// order, and adapter overrides. Only non-empty fields are written, so a
// re-parsed rendering loses an explicit "cleared to empty" marker (a value a
// user cleared simply goes back to the shipped default).
func (c Config) TOML() string {
	cfg := c.Effective()
	var b strings.Builder
	b.WriteString("# bearcub conductor: which agent harness fills each role.\n")
	b.WriteString("# Edited by hand or by `bearcub conductor setup`. No secrets here.\n\n")
	fmt.Fprintf(&b, "specs_dir = %q\n", cfg.SpecsDir)
	fmt.Fprintf(&b, "max_parallel = %d\n\n", cfg.MaxParallel)
	for _, name := range Roles {
		role := cfg.Roles[name]
		if len(role.Entries) == 0 && len(role.Panel) == 0 {
			continue
		}
		fmt.Fprintf(&b, "[roles.%s]\n", name)
		writeEntries(&b, "entries", role.Entries)
		writeEntries(&b, "panel", role.Panel)
		b.WriteString("\n")
	}
	for _, harness := range sortedAdapterNames(cfg.Adapters) {
		a := cfg.Adapters[harness]
		if len(a.ModelArgs) == 0 && len(a.ThinkingArgs) == 0 && len(a.OneShotArgs) == 0 && len(a.Env) == 0 && a.Note == "" {
			continue
		}
		fmt.Fprintf(&b, "[adapters.%s]\n", harness)
		writeArgs(&b, "model_args", a.ModelArgs)
		writeArgs(&b, "thinking_args", a.ThinkingArgs)
		writeArgs(&b, "oneshot_args", a.OneShotArgs)
		writeArgs(&b, "env", a.Env)
		if a.Note != "" {
			fmt.Fprintf(&b, "note = %q\n", a.Note)
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// writeEntries writes one entries or panel array.
func writeEntries(b *strings.Builder, key string, entries []Entry) {
	if len(entries) == 0 {
		return
	}
	fmt.Fprintf(b, "%s = [\n", key)
	for _, e := range entries {
		parts := []string{fmt.Sprintf("harness = %q", e.Harness)}
		if e.Model != "" {
			parts = append(parts, fmt.Sprintf("model = %q", e.Model))
		}
		if e.Thinking != "" {
			parts = append(parts, fmt.Sprintf("thinking = %q", e.Thinking))
		}
		fmt.Fprintf(b, "  { %s },\n", strings.Join(parts, ", "))
	}
	b.WriteString("]\n")
}

// writeArgs writes one adapter argument list.
func writeArgs(b *strings.Builder, key string, args []string) {
	if len(args) == 0 {
		return
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = fmt.Sprintf("%q", a)
	}
	fmt.Fprintf(b, "%s = [%s]\n", key, strings.Join(quoted, ", "))
}

// sortedAdapterNames lists the configured adapter names in a stable order.
func sortedAdapterNames(m map[string]Adapter) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	// A short insertion sort: the list is tiny and this stays dependency-free.
	for i := 1; i < len(names); i++ {
		for j := i; j > 0 && names[j] < names[j-1]; j-- {
			names[j], names[j-1] = names[j-1], names[j]
		}
	}
	return names
}
