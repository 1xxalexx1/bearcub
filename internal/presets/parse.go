package presets

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	tomledit "github.com/npikall/toml-edit"
	"github.com/npikall/toml-edit/eval"
)

// Parse decodes and validates presets.toml content. Unknown fields are
// rejected. Secret-looking fields are rejected with a message that does not
// echo any value from the file.
func Parse(src string) ([]Preset, error) {
	doc, err := tomledit.Parse(src)
	if err != nil {
		return nil, fmt.Errorf("presets: invalid TOML: %s", parseErrorText(err))
	}
	rootAny, ok := doc.Get()
	if !ok {
		return nil, errors.New("presets: empty document")
	}
	root, ok := rootAny.(*eval.Table)
	if !ok {
		return nil, errors.New("presets: document root is not a table")
	}
	for _, k := range root.Keys() {
		if err := rejectSecretField(k); err != nil {
			return nil, err
		}
		if k != "preset" {
			// The key is not echoed: a pasted secret can be a bare key.
			return nil, errors.New("presets: unknown top-level field (only [[preset]] tables are allowed)")
		}
	}
	rawList, ok := root.Get("preset")
	if !ok {
		return []Preset{}, nil
	}
	list, ok := rawList.([]any)
	if !ok {
		return nil, errors.New("presets: preset must be written as [[preset]] tables")
	}

	out := make([]Preset, 0, len(list))
	seen := map[string]bool{}
	for i, item := range list {
		label := fmt.Sprintf("preset #%d", i+1)
		tbl, ok := item.(*eval.Table)
		if !ok {
			return nil, fmt.Errorf("presets: %s: not a table", label)
		}
		p, err := decodePreset(tbl, label, i+1, src)
		if err != nil {
			return nil, err
		}
		// Only a valid name goes into messages. An invalid one might be a
		// pasted key, so the position label is used instead.
		if err := p.Validate(); err != nil {
			return nil, fmt.Errorf("presets: %s: %w", label, err)
		}
		label = fmt.Sprintf("preset %q", p.Name)
		if seen[p.Name] {
			return nil, fmt.Errorf("presets: %s: duplicate name", label)
		}
		seen[p.Name] = true
		out = append(out, p)
	}
	return out, nil
}

// decodePreset reads the known fields of one [[preset]] table. n is the
// table's position (1-based) and src the document, used only for line numbers.
func decodePreset(tbl *eval.Table, label string, n int, src string) (Preset, error) {
	var p Preset
	for _, k := range tbl.Keys() {
		if err := rejectSecretField(k); err != nil {
			return Preset{}, fmt.Errorf("presets: %s: %w", label, err)
		}
	}
	strField := func(name string, dst *string) error {
		v, ok := tbl.Get(name)
		if !ok {
			return nil
		}
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("presets: %s: %s must be a string", label, name)
		}
		*dst = s
		return nil
	}
	for _, f := range []struct {
		name string
		dst  *string
	}{
		{"name", &p.Name}, {"agent", &p.Agent}, {"model", &p.Model},
		{"key_env", &p.KeyEnv}, {"key", &p.Key},
	} {
		if err := strField(f.name, f.dst); err != nil {
			return Preset{}, err
		}
	}
	if v, ok := tbl.Get("custom"); ok {
		b, ok := v.(bool)
		if !ok {
			return Preset{}, fmt.Errorf("presets: %s: custom must be true or false", label)
		}
		p.Custom = b
	}
	if v, ok := tbl.Get("args"); ok {
		arr, ok := v.([]any)
		if !ok {
			return Preset{}, fmt.Errorf("presets: %s: args must be an array of strings", label)
		}
		p.Args = make([]string, 0, len(arr))
		for _, a := range arr {
			s, ok := a.(string)
			if !ok {
				return Preset{}, fmt.Errorf("presets: %s: args must be an array of strings", label)
			}
			p.Args = append(p.Args, s)
		}
	}
	if v, ok := tbl.Get("env"); ok {
		et, ok := v.(*eval.Table)
		if !ok {
			return Preset{}, fmt.Errorf("presets: %s: env must be a table of NAME = \"value\" pairs", label)
		}
		for _, k := range et.Keys() {
			ev, _ := et.Get(k)
			s, ok := ev.(string)
			if !ok {
				// Never echo k: it can be a pasted secret written as a bare key.
				return Preset{}, fmt.Errorf("presets: %s: env values must be strings", label)
			}
			if p.Env == nil {
				p.Env = map[string]string{}
			}
			p.Env[k] = s
		}
	}
	for _, k := range tbl.Keys() {
		switch k {
		case "name", "agent", "custom", "model", "key_env", "key", "args", "env":
		default:
			// Never echo k: a pasted secret can be written as a bare key.
			// The line is found from the source, so the text stays out of the message.
			if line := presetKeyLine(src, n, k); line > 0 {
				return Preset{}, fmt.Errorf("presets: unknown field at preset #%d (line %d)", n, line)
			}
			return Preset{}, fmt.Errorf("presets: unknown field at preset #%d", n)
		}
	}
	return p, nil
}

// presetKeyLine returns the 1-based source line of key inside the n-th
// [[preset]] table, or 0 when it is not found. key is compared, never printed.
func presetKeyLine(src string, n int, key string) int {
	count := 0
	inTable := false
	for i, raw := range strings.Split(src, "\n") {
		t := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(t, "["):
			inTable = false
			if strings.ReplaceAll(t, " ", "") == "[[preset]]" {
				count++
				inTable = count == n
			}
		case inTable && strings.Contains(t, "="):
			k, _, _ := strings.Cut(t, "=")
			if strings.Trim(strings.TrimSpace(k), `"'`) == key {
				return i + 1
			}
		}
	}
	return 0
}

// rejectSecretField returns ErrSecretInFile-based guidance for secret-looking keys.
func rejectSecretField(k string) error {
	if secretFieldNames[strings.ToLower(k)] {
		return fmt.Errorf("field %q is not allowed: %w; use key = \"keyring\" (bearcub stores it) or key = \"env:VARNAME\"", k, ErrSecretInFile)
	}
	return nil
}

// parseErrorRe pulls the line:column out of a toml-edit error such as
// "parse: 1:5: expected a value, found invalid \"...\"". The rest of that
// message quotes the offending source token, which may be a key, so it is dropped.
var parseErrorRe = regexp.MustCompile(`(\d+):(\d+):`)

// parseErrorText returns the position of a TOML syntax error without the
// quoted source text.
func parseErrorText(err error) string {
	if m := parseErrorRe.FindStringSubmatch(err.Error()); m != nil {
		return fmt.Sprintf("syntax error at line %s, column %s", m[1], m[2])
	}
	return "syntax error"
}
