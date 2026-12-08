package conductor

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	tomledit "github.com/npikall/toml-edit/eval"

	"github.com/1xxalexx1/bearcub/internal/presets"
)

// Placeholders an adapter template may contain.
const (
	PlaceholderModel    = "{model}"
	PlaceholderThinking = "{thinking}"
	PlaceholderPrompt   = "{prompt}"
)

// Adapter is how one harness expresses a model, a thinking level and a
// one-shot prompt: argument templates (and optional env templates) that are
// filled per entry. The model and thinking templates apply to the harness's
// one-shot mode and its interactive mode alike: for the shipped harnesses the
// same flags do both (verified against each installed CLI's --help).
type Adapter struct {
	// ModelArgs holds the arguments that set the model, with {model} where the
	// entry's model goes. Empty means no model flag is known.
	ModelArgs []string
	// ThinkingArgs holds the arguments that set the thinking level, with
	// {thinking} where the entry's level goes. Empty means no thinking flag is
	// known: the entry's thinking is ignored with a note, never invented.
	ThinkingArgs []string
	// OneShotArgs is the harness's non-interactive form, with {prompt} where
	// the prompt goes. Empty means no one-shot mode is known.
	OneShotArgs []string
	// Env holds KEY=value templates (with the same placeholders), added to the
	// child's environment.
	Env []string
	// Note is a fixed caveat shown in plan output (for example an UNVERIFIED
	// marker, or how thinking maps to the harness's own flag).
	Note string

	// Set markers for the keys the user wrote, so Resolve can merge an override
	// with the default per key.
	modelSet, thinkingSet, oneshotSet, envSet, noteSet bool
}

// adapterKeyRe is the shape of an [adapters.<key>] harness name.
var adapterKeyRe = harnessRe

// envNameRe is the shape of an env name in an env template.
var envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// braceRe finds every braced placeholder in an adapter template.
var braceRe = regexp.MustCompile(`\{[^{}]*\}`)

// defaultAdapters are the shipped per-harness defaults.
//
// Verified against the real CLI's --help on this machine where the CLI is
// installed (2026-11-30): claude (--model, --effort with levels low, medium,
// high, xhigh, max; -p for non-interactive), vibe (--model, --thinking with
// levels off, low, medium, high, xhigh, max; -p for headless), hermes
// (-m/--model, --reasoning with levels none, minimal, low, medium, high,
// xhigh, max, ultra; -z/--oneshot). codex and opencode are NOT installed here:
// their entries come from each CLI's documented interface and are UNVERIFIED
// on this machine (see specs/conductor/RESULT.md).
var defaultAdapters = map[string]Adapter{
	"claude": {
		ModelArgs:    []string{"--model", PlaceholderModel},
		ThinkingArgs: []string{"--effort", PlaceholderThinking},
		OneShotArgs:  []string{"-p", PlaceholderPrompt},
		Note:         "thinking is passed as --effort (claude --help)",
	},
	"vibe": {
		ModelArgs:    []string{"--model", PlaceholderModel},
		ThinkingArgs: []string{"--thinking", PlaceholderThinking},
		OneShotArgs:  []string{"-p", PlaceholderPrompt},
	},
	"hermes": {
		ModelArgs:    []string{"-m", PlaceholderModel},
		ThinkingArgs: []string{"--reasoning", PlaceholderThinking},
		OneShotArgs:  []string{"-z", PlaceholderPrompt},
	},
	"codex": {
		ModelArgs:    []string{"--model", PlaceholderModel},
		ThinkingArgs: []string{"-c", "model_reasoning_effort=" + PlaceholderThinking},
		OneShotArgs:  []string{"exec", PlaceholderPrompt},
		Note:         "UNVERIFIED: codex is not installed here; flags taken from the codex CLI's documented interface",
	},
	"opencode": {
		ModelArgs:   []string{"--model", PlaceholderModel},
		OneShotArgs: []string{"run", PlaceholderPrompt},
		Note:        "UNVERIFIED: opencode is not installed here; no thinking flag is known, so thinking is ignored",
	},
}

// KnownAdapters lists the harnesses with a shipped default adapter.
func KnownAdapters() []string { return []string{"claude", "codex", "vibe", "hermes", "opencode"} }

// Resolve returns the adapter for one harness: the shipped default with the
// user's override applied per key. A key the override sets (a parsed file sets
// its marker, so an empty list can also clear a default; a value built in code
// sets its field) wins; the others keep the default. A harness with neither is
// the zero Adapter (no model, no thinking, no one-shot form).
func Resolve(overrides map[string]Adapter, harness string) Adapter {
	a := defaultAdapters[harness]
	o, ok := overrides[harness]
	if !ok {
		return a
	}
	if o.modelSet || len(o.ModelArgs) > 0 {
		a.ModelArgs = o.ModelArgs
	}
	if o.thinkingSet || len(o.ThinkingArgs) > 0 {
		a.ThinkingArgs = o.ThinkingArgs
	}
	if o.oneshotSet || len(o.OneShotArgs) > 0 {
		a.OneShotArgs = o.OneShotArgs
	}
	if o.envSet || len(o.Env) > 0 {
		a.Env = o.Env
	}
	if o.noteSet || o.Note != "" {
		a.Note = o.Note
	}
	return a
}

// HasOneShot reports whether the harness has a known one-shot form: without
// one the conductor cannot run it non-interactively.
func HasOneShot(overrides map[string]Adapter, harness string) bool {
	return len(Resolve(overrides, harness).OneShotArgs) > 0
}

// HasModelFlag reports whether the harness has a known way to be told a
// model, as a flag or through an env template.
func HasModelFlag(overrides map[string]Adapter, harness string) bool {
	a := Resolve(overrides, harness)
	if len(a.ModelArgs) > 0 {
		return true
	}
	for _, kv := range a.Env {
		if strings.Contains(kv, PlaceholderModel) {
			return true
		}
	}
	return false
}

// Launch is the command one entry runs: the filled argument vector, the extra
// env entries, and the notes to show (never an invented flag).
type Launch struct {
	Argv  []string
	Env   []string
	Notes []string
}

// Build fills the adapter for one entry and prompt. An empty OneShotArgs is an
// error: without a one-shot form the conductor cannot run the harness
// non-interactively. Model and thinking values with no matching template are
// notes, not errors: a run still starts on the harness's own defaults.
func Build(overrides map[string]Adapter, harness string, e Entry, prompt string) (Launch, error) {
	a := Resolve(overrides, harness)
	if len(a.OneShotArgs) == 0 {
		return Launch{}, fmt.Errorf("conductor: no one-shot mode known for harness %q: set [adapters.%s] oneshot_args in conductor.toml", harness, harness)
	}
	if !contains(a.OneShotArgs, PlaceholderPrompt) {
		return Launch{}, fmt.Errorf("conductor: [adapters.%s] oneshot_args has no %s placeholder, so the prompt would never reach %s", harness, PlaceholderPrompt, harness)
	}
	var notes []string
	if a.Note != "" {
		notes = append(notes, a.Note)
	}
	fill := func(args []string, value, placeholder, what string) []string {
		if len(args) == 0 {
			if value != "" {
				notes = append(notes, fmt.Sprintf("%s %q ignored: no %s flag known for %s; set [adapters.%s] %s_args to pass it", what, value, what, harness, harness, what))
			}
			return nil
		}
		if value == "" && hasPlaceholder(args, placeholder) {
			// The entry sets no value, so the harness's own default applies:
			// a template that cannot be filled is dropped whole, and no half
			// flag is passed.
			return nil
		}
		return expand(args, map[string]string{placeholder: value})
	}
	argv := fill(a.ModelArgs, e.Model, PlaceholderModel, "model")
	argv = append(argv, fill(a.ThinkingArgs, e.Thinking, PlaceholderThinking, "thinking")...)
	argv = append(argv, expand(a.OneShotArgs, map[string]string{PlaceholderPrompt: prompt})...)
	var env []string
	for _, kv := range a.Env {
		env = append(env, expandOne(kv, map[string]string{
			PlaceholderModel:    e.Model,
			PlaceholderThinking: e.Thinking,
		}))
	}
	return Launch{Argv: argv, Env: env, Notes: notes}, nil
}

// Caveats lists the adapter notes for an entry without building a launch: the
// fixed note (UNVERIFIED markers and flag mappings) plus what would be ignored.
// A value the env templates pass counts as passed, not ignored.
func Caveats(overrides map[string]Adapter, harness string, e Entry) []string {
	a := Resolve(overrides, harness)
	envCarries := func(placeholder string) bool {
		for _, kv := range a.Env {
			if strings.Contains(kv, placeholder) {
				return true
			}
		}
		return false
	}
	var notes []string
	if a.Note != "" {
		notes = append(notes, a.Note)
	}
	if e.Model != "" && len(a.ModelArgs) == 0 && !envCarries(PlaceholderModel) {
		notes = append(notes, fmt.Sprintf("model %q ignored: no model flag known for %s; set [adapters.%s] model_args", e.Model, harness, harness))
	}
	if e.Thinking != "" && len(a.ThinkingArgs) == 0 && !envCarries(PlaceholderThinking) {
		notes = append(notes, fmt.Sprintf("thinking %q ignored: no thinking flag known for %s; set [adapters.%s] thinking_args", e.Thinking, harness, harness))
	}
	return notes
}

// expand fills every placeholder in every argument. A placeholder with an
// empty value is an error here: callers skip the whole list instead (Build).
func expand(args []string, vals map[string]string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = expandOne(a, vals)
	}
	return out
}

// expandOne fills the placeholders of one template.
func expandOne(s string, vals map[string]string) string {
	return braceRe.ReplaceAllStringFunc(s, func(m string) string {
		if v, ok := vals[m]; ok {
			return v
		}
		return m
	})
}

// contains reports whether s is one of the list's elements.
func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// hasPlaceholder reports whether any template in the list carries the
// placeholder anywhere inside it (claude's "{thinking}" stands alone; codex's
// "model_reasoning_effort={thinking}" embeds it).
func hasPlaceholder(list []string, placeholder string) bool {
	for _, v := range list {
		if strings.Contains(v, placeholder) {
			return true
		}
	}
	return false
}

// parseAdapters reads the [adapters.<harness>] tables of a document.
func parseAdapters(tbl *tomledit.Table) (map[string]Adapter, error) {
	out := make(map[string]Adapter, len(tbl.Keys()))
	for _, name := range tbl.Keys() {
		if !adapterKeyRe.MatchString(name) {
			return nil, fmt.Errorf("conductor: %q is not a valid adapter name", name)
		}
		v, _ := tbl.Get(name)
		one, ok := v.(*tomledit.Table)
		if !ok {
			return nil, fmt.Errorf("conductor: [adapters.%s] must be a table", name)
		}
		label := "[adapters." + name + "]"
		var a Adapter
		for _, k := range one.Keys() {
			switch k {
			case "model_args", "thinking_args", "oneshot_args", "env", "note":
			default:
				return nil, fmt.Errorf("conductor: unknown key %q in %s", k, label)
			}
		}
		var err error
		if a.ModelArgs, err = argList(one, "model_args", label, PlaceholderModel); err != nil {
			return nil, err
		}
		a.modelSet = a.ModelArgs != nil
		if a.ThinkingArgs, err = argList(one, "thinking_args", label, PlaceholderThinking); err != nil {
			return nil, err
		}
		a.thinkingSet = a.ThinkingArgs != nil
		if a.OneShotArgs, err = argList(one, "oneshot_args", label, PlaceholderPrompt); err != nil {
			return nil, err
		}
		a.oneshotSet = a.OneShotArgs != nil
		if a.Env, err = envList(one, label); err != nil {
			return nil, err
		}
		a.envSet = a.Env != nil
		if v, ok := one.Get("note"); ok {
			s, ok := v.(string)
			if !ok || strings.ContainsAny(s, "\x00\r\n\x1b") {
				return nil, fmt.Errorf("conductor: %s.note must be one line of text", label)
			}
			a.Note, a.noteSet = s, true
		}
		out[name] = a
	}
	return out, nil
}

// argList reads one adapter argument list. want is the placeholder the list
// must contain (model_args carries {model} and so on): a template that cannot
// pass its value, or would pass the placeholder literally to the child, is a
// config error, not a silent no-op.
func argList(tbl *tomledit.Table, key, label, want string) ([]string, error) {
	v, ok := tbl.Get(key)
	if !ok {
		return nil, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("conductor: %s.%s must be an array of strings", label, key)
	}
	if len(arr) > MaxAdapterArgs {
		return nil, fmt.Errorf("conductor: %s.%s has more than %d items", label, key, MaxAdapterArgs)
	}
	out := make([]string, 0, len(arr))
	hasWant := false
	for i, item := range arr {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("conductor: %s.%s must be an array of strings", label, key)
		}
		if err := checkTemplate(s); err != nil {
			return nil, fmt.Errorf("conductor: %s.%s #%d: %w", label, key, i+1, err)
		}
		if strings.Contains(s, want) {
			hasWant = true
		}
		out = append(out, s)
	}
	if !hasWant {
		return nil, fmt.Errorf("conductor: %s.%s must contain %s (the value it passes)", label, key, want)
	}
	return out, nil
}

// envList reads the env template list: KEY=value strings.
func envList(tbl *tomledit.Table, label string) ([]string, error) {
	v, ok := tbl.Get("env")
	if !ok {
		return nil, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("conductor: %s.env must be an array of KEY=value strings", label)
	}
	if len(arr) > MaxAdapterArgs {
		return nil, fmt.Errorf("conductor: %s.env has more than %d items", label, MaxAdapterArgs)
	}
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("conductor: %s.env must be an array of KEY=value strings", label)
		}
		name, _, found := strings.Cut(s, "=")
		if !found || !envNameRe.MatchString(name) {
			return nil, fmt.Errorf("conductor: %s.env #%d must be NAME=value", label, i+1)
		}
		if err := checkTemplate(s); err != nil {
			return nil, fmt.Errorf("conductor: %s.env #%d: %w", label, i+1, err)
		}
		out = append(out, s)
	}
	return out, nil
}

// checkTemplate validates one adapter template: plain text, known placeholders
// only, and nothing secret-shaped (no credentials in this file).
func checkTemplate(s string) error {
	if s == "" {
		return errors.New("must not be empty")
	}
	if strings.ContainsAny(s, "\x00\r\n\x1b") || strings.IndexFunc(s, isControl) >= 0 {
		return errors.New("must be plain text")
	}
	for _, m := range braceRe.FindAllString(s, -1) {
		switch m {
		case PlaceholderModel, PlaceholderThinking, PlaceholderPrompt:
		default:
			return fmt.Errorf("unknown placeholder %s (known: %s, %s, %s)", m, PlaceholderModel, PlaceholderThinking, PlaceholderPrompt)
		}
	}
	if presets.ArgLooksSecret(s) {
		return errors.New("looks like a credential; keys never go in conductor.toml")
	}
	return nil
}

// mergeAdapters merges user and project adapter overrides per harness and per
// key.
func mergeAdapters(user, project map[string]Adapter) map[string]Adapter {
	if len(user) == 0 && len(project) == 0 {
		return nil
	}
	names := make(map[string]bool, len(user)+len(project))
	for name := range user {
		names[name] = true
	}
	for name := range project {
		names[name] = true
	}
	out := make(map[string]Adapter, len(names))
	for name := range names {
		a := user[name]
		p := project[name]
		if p.modelSet {
			a.ModelArgs, a.modelSet = p.ModelArgs, true
		}
		if p.thinkingSet {
			a.ThinkingArgs, a.thinkingSet = p.ThinkingArgs, true
		}
		if p.oneshotSet {
			a.OneShotArgs, a.oneshotSet = p.OneShotArgs, true
		}
		if p.envSet {
			a.Env, a.envSet = p.Env, true
		}
		if p.noteSet {
			a.Note, a.noteSet = p.Note, true
		}
		out[name] = a
	}
	return out
}
