//go:build unix

package ui

// The prefix key: top-level `prefix` in config.toml, ctrl-a by default. The
// prefix arms a command (the next key is a pane or tab command), and pressed
// twice it sends its control byte to the focused agent. UI text is written
// with the {prefix} tag and expanded with the configured name (expandPrefix),
// so no other UI file names the key.

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/safefile"
)

// defaultPrefixName is the prefix when config.toml does not set one.
const defaultPrefixName = "ctrl-a"

// prefixTag stands for the prefix name in UI text and tables.
const prefixTag = "{prefix}"

// prefixSpec is the prefix key: the name as shown ("ctrl-b"), the key as
// tea.KeyMsg.String reports it ("ctrl+b"), and the control byte a literal
// prefix sends to the agent.
type prefixSpec struct {
	name string
	key  string
	b    byte
}

// defaultPrefix is ctrl-a. It is what a zero Model (tests build some) uses.
var defaultPrefix = mustParsePrefix(defaultPrefixName)

// prefixCfg is the prefix in use.
func (m Model) prefixCfg() prefixSpec {
	if m.pfx.key == "" {
		return defaultPrefix
	}
	return m.pfx
}

// prefixName is the configured prefix as shown in the UI, e.g. "ctrl-a".
func (m Model) prefixName() string {
	return m.prefixCfg().name
}

// prefixTakes reports whether the configured prefix is the key named key, as
// the UI shows it ("ctrl-o"). The prefix is read before pane, chat and copy keys,
// so that shortcut does nothing while it is the prefix.
func (m Model) prefixTakes(key string) bool {
	return m.prefixName() == key
}

// dropShadowed returns rows without those whose key is the configured prefix.
func (m Model) dropShadowed(rows []keyBinding) []keyBinding {
	out := rows[:0:0]
	for _, r := range rows {
		if !m.prefixTakes(r.keys) {
			out = append(out, r)
		}
	}
	return out
}

// expandPrefix replaces every {prefix} tag in s with the prefix name.
func expandPrefix(s, name string) string {
	return strings.ReplaceAll(s, prefixTag, name)
}

// expandBindings returns rows with the prefix tag replaced in both columns.
func expandBindings(rows []keyBinding, name string) []keyBinding {
	out := make([]keyBinding, len(rows))
	for i, b := range rows {
		out[i] = keyBinding{expandPrefix(b.keys, name), expandPrefix(b.desc, name)}
	}
	return out
}

// prefixReserved says why a letter cannot be the prefix: it is a key the app
// or the terminal needs. ctrl-[ is not a letter and is handled in parsePrefix.
var prefixReserved = map[byte]string{
	'c': "interrupt",
	'h': "backspace",
	'i': "tab",
	'j': "newline",
	'm': "enter",
}

// parsePrefix reads a prefix name: ctrl-a to ctrl-z (except the reserved
// letters), ctrl-] or ctrl-\. Case and surrounding spaces do not matter.
// ctrl-space is refused: a terminal sends NUL for it, which is the byte of
// ctrl-@, and Bubble Tea v1 reports both as ctrl+@.
func parsePrefix(s string) (prefixSpec, error) {
	name := strings.ToLower(strings.TrimSpace(s))
	rest, ok := strings.CutPrefix(name, "ctrl-")
	if !ok || rest == "" {
		return prefixSpec{}, fmt.Errorf("prefix %q is not a control key; use ctrl-a to ctrl-z, ctrl-] or ctrl-\\", s)
	}
	switch {
	case len(rest) == 1 && rest[0] >= 'a' && rest[0] <= 'z':
		c := rest[0]
		if why, bad := prefixReserved[c]; bad {
			return prefixSpec{}, fmt.Errorf("prefix %q collides with %s (ctrl-%c); use another key", s, why, c)
		}
		return prefixSpec{name: "ctrl-" + rest, key: "ctrl+" + rest, b: c - 'a' + 1}, nil
	case rest == "[":
		return prefixSpec{}, fmt.Errorf("prefix %q collides with escape; use another key", s)
	case rest == "]":
		return prefixSpec{name: "ctrl-]", key: "ctrl+]", b: 0x1d}, nil
	case rest == `\`:
		return prefixSpec{name: `ctrl-\`, key: `ctrl+\`, b: 0x1c}, nil
	case rest == "space":
		return prefixSpec{}, errors.New(`prefix "ctrl-space" is the same byte as ctrl-@ in a terminal, which Bubble Tea v1 cannot tell apart; use another key`)
	}
	return prefixSpec{}, fmt.Errorf("prefix %q is not allowed; use ctrl-a to ctrl-z except ctrl-c, ctrl-h, ctrl-i, ctrl-j, ctrl-m, ctrl-] or ctrl-\\", s)
}

// mustParsePrefix parses a name the code knows is valid.
func mustParsePrefix(s string) prefixSpec {
	p, err := parsePrefix(s)
	if err != nil {
		panic(err)
	}
	return p
}

// loadPrefixSetting reads the prefix key. Tests replace it so they never read
// the real file.
var loadPrefixSetting = readPrefixSetting

// readPrefixSetting returns the prefix from config.toml: ctrl-a when unset or
// when the file is missing. An invalid value comes back with the default and
// an error that names the value.
func readPrefixSetting() (prefixSpec, error) {
	path, err := resume.DefaultPath()
	if err != nil {
		return defaultPrefix, err
	}
	data, err := safefile.ReadFile(path)
	if os.IsNotExist(err) {
		return defaultPrefix, nil
	}
	if err != nil {
		return defaultPrefix, err
	}
	return PrefixFromTOML(string(data))
}

// PrefixFromTOML reads the top-level `prefix` key. Absent means ctrl-a. An
// invalid value gives ctrl-a and an error saying what is not allowed; the
// error does not echo the file.
func PrefixFromTOML(src string) (prefixSpec, error) {
	v, ok, err := topLevel(src, "prefix")
	if err != nil {
		return defaultPrefix, err
	}
	if !ok {
		return defaultPrefix, nil
	}
	s, isStr := v.(string)
	if !isStr {
		return defaultPrefix, errors.New(`prefix must be a string such as "ctrl-a"; using ctrl-a`)
	}
	p, err := parsePrefix(s)
	if err != nil {
		return defaultPrefix, fmt.Errorf("%w; using ctrl-a", err)
	}
	return p, nil
}
