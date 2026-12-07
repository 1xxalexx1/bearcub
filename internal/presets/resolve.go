package presets

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/1xxalexx1/bearcub/internal/secrets"
)

// ErrKeyNotSet means the preset's key is not available: nothing is stored in
// the keyring, or the env var it names is unset or empty. Callers test it
// with errors.Is and show how to set the key.
var ErrKeyNotSet = errors.New("key not set")

// ErrKeyStore means the keyring could not be read at all, for example when no
// Secret Service is running. The key is not known to be missing.
var ErrKeyStore = errors.New("keyring unavailable")

// Resolve returns the child-process environment for p. The order is: environ,
// then the preset's env extras, then KEY_ENV=secret last. An entry in environ
// with the same name as an extra or as KEY_ENV is replaced, so each name
// appears once. For key = "keyring" the secret comes from store; for
// key = "env:VAR" it comes from VAR in environ (never os.Getenv), and an unset
// or empty VAR is an error.
//
// Errors never contain the secret value.
func Resolve(p Preset, store secrets.Store, environ []string) ([]string, error) {
	if !ValidEnvName(p.KeyEnv) {
		return nil, fmt.Errorf("presets: %s: key_env is not a valid environment variable name", presetLabel(p))
	}
	if err := checkLoaderName("key_env", p.KeyEnv); err != nil {
		return nil, fmt.Errorf("presets: %s: %w", presetLabel(p), err)
	}
	if err := validateEnv(p.KeyEnv, p.Env); err != nil {
		return nil, fmt.Errorf("presets: %s: %w", presetLabel(p), err)
	}
	secret, err := readSecret(p, store, environ)
	if err != nil {
		return nil, err
	}
	replaced := map[string]bool{p.KeyEnv: true}
	for name := range p.Env {
		replaced[name] = true
	}
	out := make([]string, 0, len(environ)+len(p.Env)+1)
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if replaced[name] {
			continue
		}
		out = append(out, kv)
	}
	for _, name := range EnvNames(p) {
		out = append(out, name+"="+p.Env[name])
	}
	return append(out, p.KeyEnv+"="+secret), nil
}

// readSecret fetches the key for p from its configured source.
func readSecret(p Preset, store secrets.Store, environ []string) (string, error) {
	if name, ok := strings.CutPrefix(p.Key, envKeyPrefix); ok {
		if !ValidEnvName(name) {
			return "", fmt.Errorf("presets: %s: key refers to an invalid environment variable name", presetLabel(p))
		}
		v, found := lookupEnv(environ, name)
		if !found || v == "" {
			return "", fmt.Errorf("presets: %s: environment variable %s is not set: %w", presetLabel(p), name, ErrKeyNotSet)
		}
		return v, nil
	}
	if p.Key != KeyKeyring {
		return "", fmt.Errorf("presets: %s: key must be \"keyring\" or \"env:VARNAME\"", presetLabel(p))
	}
	if store == nil {
		return "", fmt.Errorf("presets: %s: no secret store configured", presetLabel(p))
	}
	v, err := store.Get(p.Name)
	if errors.Is(err, secrets.ErrNotFound) {
		return "", fmt.Errorf("presets: %s: no key stored in the keyring yet: %w", presetLabel(p), ErrKeyNotSet)
	}
	if err != nil {
		return "", fmt.Errorf("presets: %s: reading the key from the keyring failed: %w", presetLabel(p), ErrKeyStore)
	}
	if v == "" {
		return "", fmt.Errorf("presets: %s: stored key is empty: %w", presetLabel(p), ErrKeyNotSet)
	}
	return v, nil
}

// lookupEnv returns the value of name in environ. When name is repeated the
// last entry wins, matching how os/exec resolves duplicates.
func lookupEnv(environ []string, name string) (string, bool) {
	prefix := name + "="
	val, found := "", false
	for _, kv := range environ {
		if strings.HasPrefix(kv, prefix) {
			val, found = kv[len(prefix):], true
		}
	}
	return val, found
}

// KeySource describes where p's key is read from, for messages that tell the
// user what to set. It never includes a value.
func KeySource(p Preset) string {
	if name, ok := strings.CutPrefix(p.Key, envKeyPrefix); ok {
		return "export " + name
	}
	return "run `bearcub key set " + p.Name + "`"
}

// LaunchArgs returns the extra CLI arguments for p. For agent "claude" and
// "opencode" a model is passed as ["--model", model]. The opencode flag name is
// UNVERIFIED because opencode is not installed on the dev machine; see
// docs/agents/opencode.md. The claude flag is listed in `claude --help`. The
// preset's own args follow.
func LaunchArgs(p Preset) []string {
	var args []string
	if (p.Agent == "claude" || p.Agent == "opencode") && p.Model != "" {
		args = append(args, "--model", p.Model)
	}
	return append(args, p.Args...)
}

// Mask shows a key without revealing it. Keys under 16 characters are fully
// hidden. Keys of 16 to 31 characters show the first 3 and last 4, for example
// "sk-…a1b2". Keys of 32 or more show the first 6 and last 4, for example
// "sk-or-…a1b2". The revealed part stays near a third of the key or less from
// 32 characters up.
func Mask(secret string) string {
	r := []rune(secret)
	n := len(r)
	switch {
	case n < 16:
		return "••••"
	case n < 32:
		return string(r[:3]) + "…" + string(r[n-4:])
	default:
		return string(r[:6]) + "…" + string(r[n-4:])
	}
}

// presetLabel returns the quoted name for messages, or a generic label when
// the name is not a valid preset name (it might then be a pasted key).
func presetLabel(p Preset) string {
	if presetNameRe.MatchString(p.Name) {
		return fmt.Sprintf("preset %q", p.Name)
	}
	return "preset"
}

// CheckKey reports whether p's key can be read, without returning it. nil
// means it is set. Otherwise the error wraps ErrKeyNotSet (nothing stored, or
// the env var unset or empty) or ErrKeyStore (the keyring could not be read).
// The secret is read and dropped here, so a caller that only shows a status
// never holds it.
func CheckKey(p Preset, store secrets.Store, environ []string) error {
	_, err := readSecret(p, store, environ)
	return err
}

// KeyLength resolves the child environment for p exactly as a launch does and
// returns the length, in characters, of the key it would receive. Only the
// length leaves this function; the key is dropped with the environment.
func KeyLength(p Preset, store secrets.Store, environ []string) (int, error) {
	env, err := Resolve(p, store, environ)
	if err != nil {
		return 0, err
	}
	v, _ := lookupEnv(env, p.KeyEnv)
	return utf8.RuneCountInString(v), nil
}
