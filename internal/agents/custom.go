package agents

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	tomledit "github.com/npikall/toml-edit"
	"github.com/npikall/toml-edit/eval"

	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/safefile"
)

// Limits for user-defined agents in config.toml [[agent]] tables.
const (
	// MaxCustom is how many [[agent]] tables are read. Later ones are skipped.
	MaxCustom = 16
	// maxCustomItems bounds args, resume_args and version_args.
	maxCustomItems = 32
	// maxCustomItemBytes bounds one entry of those lists.
	maxCustomItemBytes = 1024
	// maxProblems bounds how many validation problems the error text names.
	maxProblems = 20
)

// customNameRe is the rule for a [[agent]] name. It is the picker name and the
// name a [[resume.pattern]] or a preset refers to.
var customNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

// LoadCustomDefault reads the [[agent]] tables from the default config.toml.
// A missing file gives no entries and no error.
func LoadCustomDefault() ([]Spec, error) {
	path, err := resume.DefaultPath()
	if err != nil {
		return nil, nil
	}
	home, _ := os.UserHomeDir()
	return LoadCustom(path, home)
}

// LoadCustom reads the [[agent]] tables of the config file at path. home is
// what a leading "~/" in a binary path stands for. A missing file gives nil.
func LoadCustom(path, home string) ([]Spec, error) {
	data, err := presets.ReadCapped(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var refused *safefile.RefusedError
	if errors.As(err, &refused) {
		return nil, errors.New("config: " + refused.Error())
	}
	if err != nil {
		return nil, errors.New("config: cannot read config.toml")
	}
	return ParseCustom(string(data), home)
}

// ParseCustom decodes the [[agent]] tables of a config.toml document. Each
// valid table becomes a Spec. A table that is not valid is skipped. A table
// with an unknown field keeps loading without it. Every problem is returned in
// one error, joined by "; ", and never echoes a value from the file.
func ParseCustom(src, home string) ([]Spec, error) {
	doc, err := tomledit.Parse(src)
	if err != nil {
		return nil, errors.New("config: invalid TOML")
	}
	rootAny, _ := doc.Get()
	root, ok := rootAny.(*eval.Table)
	if !ok {
		return nil, nil
	}
	raw, ok := root.Get("agent")
	if !ok {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, errors.New("config: [[agent]] must be written as [[agent]] tables")
	}

	var out []Spec
	var problems []string
	seen := map[string]bool{}
	for i, item := range list {
		n := i + 1
		if i >= MaxCustom {
			problems = append(problems, fmt.Sprintf("[[agent]] #%d: at most %d entries are read; this one is skipped", n, MaxCustom))
			continue
		}
		tbl, ok := item.(*eval.Table)
		if !ok {
			problems = append(problems, fmt.Sprintf("[[agent]] #%d is not a table; skipped", n))
			continue
		}
		spec, notes, err := parseCustomTable(tbl, n, home)
		problems = append(problems, notes...)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		if seen[spec.Name] {
			problems = append(problems, fmt.Sprintf("[[agent]] #%d: name %q is already used by another [[agent]]; skipped", n, spec.Name))
			continue
		}
		if builtinName(spec.Name) {
			problems = append(problems, fmt.Sprintf("[[agent]] #%d: name %q is a built-in agent, so this entry is skipped; rename it (for example %q) to use it", n, spec.Name, spec.Name+"-custom"))
			continue
		}
		seen[spec.Name] = true
		out = append(out, spec)
	}
	if len(problems) == 0 {
		return out, nil
	}
	// A long list of problems is cut: the first maxProblems, then a count.
	if len(problems) > maxProblems {
		more := len(problems) - maxProblems
		problems = append(problems[:maxProblems:maxProblems], fmt.Sprintf("… and %d more", more))
	}
	return out, errors.New(strings.Join(problems, "; "))
}

// parseCustomTable reads one [[agent]] table. It returns the spec, notices for
// fields that were ignored (the spec still loads), and an error when the table
// must be skipped.
func parseCustomTable(tbl *eval.Table, n int, home string) (Spec, []string, error) {
	label := fmt.Sprintf("[[agent]] #%d", n)
	var notes []string
	for _, k := range tbl.Keys() {
		switch k {
		case "name", "binary", "args", "resume_args", "version_args", "family":
		case "env", "api_key", "apikey", "key", "key_env", "token", "secret", "password":
			// Keys and env vars belong in presets.toml, never here. The field
			// name is fixed text, so it may be named.
			notes = append(notes, fmt.Sprintf("%s: field %q is ignored; keys and env vars go in presets.toml", label, k))
		default:
			// Not echoed: an unknown key can be a pasted secret written as a bare key.
			notes = append(notes, fmt.Sprintf("%s: unknown field ignored", label))
		}
	}

	nameV, ok := tbl.Get("name")
	if !ok {
		return Spec{}, notes, fmt.Errorf("%s: name is required; skipped", label)
	}
	name, ok := nameV.(string)
	if !ok || !customNameRe.MatchString(name) {
		return Spec{}, notes, fmt.Errorf("%s: name must be 1 to 32 characters of a-z, 0-9, '.', '_' or '-', starting with a letter or digit; skipped", label)
	}
	// The name is not echoed when it is secret-shaped: the entry is skipped
	// under its position only.
	if presets.NameLooksSecret(name) {
		return Spec{}, notes, fmt.Errorf("%s: name looks like a secret; secrets do not go in config.toml, use key_env in presets.toml; skipped", label)
	}
	label = fmt.Sprintf("[[agent]] %q", name)

	binV, ok := tbl.Get("binary")
	if !ok {
		return Spec{}, notes, fmt.Errorf("%s: binary is required; skipped", label)
	}
	bin, ok := binV.(string)
	if !ok || bin == "" || strings.ContainsAny(bin, "\x00\r\n") {
		return Spec{}, notes, fmt.Errorf("%s: binary must be a name on PATH or an absolute path; skipped", label)
	}
	bin, err := expandLeadingHome(bin, home)
	if err != nil {
		return Spec{}, notes, fmt.Errorf("%s: %v; skipped", label, err)
	}
	if strings.Contains(bin, "/") && !filepath.IsAbs(bin) {
		return Spec{}, notes, fmt.Errorf("%s: binary must be a name on PATH or an absolute path; skipped", label)
	}

	args, err := stringList(tbl, "args", label)
	if err != nil {
		return Spec{}, notes, err
	}
	resumeArgs, err := stringList(tbl, "resume_args", label)
	if err != nil {
		return Spec{}, notes, err
	}
	versionArgs, err := stringList(tbl, "version_args", label)
	if err != nil {
		return Spec{}, notes, err
	}
	for _, list := range []struct {
		key  string
		args []string
	}{{"args", args}, {"resume_args", resumeArgs}, {"version_args", versionArgs}} {
		if err := checkCredentialArgs(label, list.key, list.args); err != nil {
			return Spec{}, notes, err
		}
	}
	family, err := familyField(tbl, label)
	if err != nil {
		return Spec{}, notes, err
	}
	return Spec{Name: name, Binary: bin, Args: args, ResumeArgs: resumeArgs, VersionArgs: versionArgs, Family: family, Custom: true}, notes, nil
}

// checkCredentialArgs refuses a credential flag or a secret-shaped value in an
// argument list. The same rule as presets args applies. The value is not
// echoed, and the message points to presets.toml, where the key belongs.
func checkCredentialArgs(label, key string, args []string) error {
	for i, a := range args {
		if presets.ArgLooksSecret(a) {
			return fmt.Errorf("%s: item %d of %s looks like a credential; keys go in presets.toml (key_env), never in args; skipped", label, i+1, key)
		}
	}
	return nil
}

// familyField reads the optional family = "..." of a [[agent]] table: the name of
// the built-in agent whose limit rules this agent is read by. Anything else is an
// error that names the allowed values (the value itself is not echoed).
func familyField(tbl *eval.Table, label string) (string, error) {
	v, ok := tbl.Get("family")
	if !ok {
		return "", nil
	}
	s, ok := v.(string)
	if !ok || !builtinName(s) {
		return "", fmt.Errorf("%s: family must be the name of a built-in agent: %s; skipped", label, strings.Join(BuiltinNames(), ", "))
	}
	return s, nil
}

// stringList reads an optional array of strings. An absent key gives nil; a
// present key gives a non-nil slice, so version_args = [] still means "probe".
func stringList(tbl *eval.Table, key, label string) ([]string, error) {
	v, ok := tbl.Get(key)
	if !ok {
		return nil, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s: %s must be an array of strings; skipped", label, key)
	}
	if len(arr) > maxCustomItems {
		return nil, fmt.Errorf("%s: %s has more than %d items; skipped", label, key, maxCustomItems)
	}
	out := make([]string, 0, len(arr))
	for i, a := range arr {
		s, ok := a.(string)
		if !ok {
			return nil, fmt.Errorf("%s: %s must be an array of strings; skipped", label, key)
		}
		if len(s) > maxCustomItemBytes {
			return nil, fmt.Errorf("%s: item %d of %s is longer than %d bytes; skipped", label, i+1, key, maxCustomItemBytes)
		}
		if strings.ContainsRune(s, 0) {
			return nil, fmt.Errorf("%s: item %d of %s contains a NUL byte; skipped", label, i+1, key)
		}
		out = append(out, s)
	}
	return out, nil
}

// expandLeadingHome turns a leading "~/" into home. No other "~" form is
// expanded, and nothing else in the path is interpreted.
func expandLeadingHome(p, home string) (string, error) {
	rest, ok := strings.CutPrefix(p, "~/")
	if !ok {
		return p, nil
	}
	if !filepath.IsAbs(home) {
		return "", errors.New("cannot expand ~/: no home directory")
	}
	return filepath.Join(home, rest), nil
}

// builtinName reports whether name is the name of a Registry agent.
func builtinName(name string) bool {
	for _, s := range Registry {
		if s.Name == name {
			return true
		}
	}
	return false
}

// IsBuiltin reports whether name is the name of a built-in agent (a Registry entry).
func IsBuiltin(name string) bool { return builtinName(name) }

// BuiltinNames lists the built-in agent names in registry order: the values a
// custom agent's family may take.
func BuiltinNames() []string {
	names := make([]string, 0, len(Registry))
	for _, s := range Registry {
		names = append(names, s.Name)
	}
	return names
}
