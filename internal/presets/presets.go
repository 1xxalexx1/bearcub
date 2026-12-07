// Package presets loads API-key provider presets (SPEC.md §4.4) from
// ~/.config/bearcub/presets.toml and builds the child-process environment for
// them. It never calls a model API, and presets never carry a secret value:
// a key is either in the OS keyring (key = "keyring") or in an env var the
// user already exports (key = "env:VARNAME").
package presets

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/safefile"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// KeyKeyring is the Key value for a secret stored in the OS keyring.
const KeyKeyring = "keyring"

// envKeyPrefix introduces a Key value that names an env var to read.
const envKeyPrefix = "env:"

// Preset is a named recipe for launching an agent CLI with an API key.
// It holds no secret: the secret is resolved at launch time via Resolve.
type Preset struct {
	Name  string // unique; also the keyring user name
	Agent string // agent id, for example "opencode"
	// Custom means Agent names a custom [[agent]] only. Without it the built-in
	// agent of that name is used first, and a custom one only if there is none.
	Custom bool
	Model  string   // optional provider/model id, for example "openrouter/vendor/model"
	KeyEnv string   // env var the agent CLI reads the key from, for example OPENROUTER_API_KEY
	Key    string   // "keyring" or "env:VARNAME"
	Args   []string // optional extra CLI args for the agent
	// Env holds optional non-secret env vars for the child, for example a
	// provider base URL. Values must not look like secrets; see validateEnv.
	Env map[string]string
}

var (
	envNameRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	presetNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	// allDigitsLong is a name that is only digits, 16 or more: a card-like
	// number or a key with no letters.
	allDigitsLong = regexp.MustCompile(`^[0-9]{16,}$`)
	// hex32Run is any run of 32 hex digits in a name (a token or a digest).
	hex32Run = regexp.MustCompile(`[0-9A-Fa-f]{32}`)
)

// maxKeyEnvLen caps key_env. Real variable names are far shorter.
const maxKeyEnvLen = 64

// secretFieldNames are keys that must never appear in presets.toml.
var secretFieldNames = map[string]bool{
	"api_key":  true,
	"apikey":   true,
	"secret":   true,
	"token":    true,
	"password": true,
}

// ErrSecretInFile is returned when presets.toml contains a secret-looking field
// or a key value that is not "keyring" or "env:VARNAME".
var ErrSecretInFile = errors.New("secrets do not go in presets.toml")

// Defaults returns the built-in presets used when presets.toml does not exist.
// Model is empty, so the agent CLI's own default model is used.
func Defaults() []Preset {
	return []Preset{
		{Name: "opencode-zen", Agent: "opencode", KeyEnv: "OPENCODE_API_KEY", Key: KeyKeyring},
		{Name: "opencode-go", Agent: "opencode", KeyEnv: "OPENCODE_API_KEY", Key: KeyKeyring},
		{Name: "openrouter", Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: KeyKeyring},
	}
}

// DefaultPath returns $XDG_CONFIG_HOME/bearcub/presets.toml, or
// ~/.config/bearcub/presets.toml when XDG_CONFIG_HOME is unset or not absolute.
func DefaultPath() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.New("presets: cannot find home directory")
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "bearcub", "presets.toml"), nil
}

// Refusals from safefile.ReadFile, kept under their old names for callers.
var (
	ErrNotRegular = safefile.ErrNotRegular
	ErrTooLarge   = safefile.ErrTooLarge
)

// ReadCapped reads the file at path through safefile.ReadFile. A symlink is
// followed; the target is refused if it is not a regular file or is over the
// cap (1 MiB). A missing file gives an
// error for which errors.Is(err, fs.ErrNotExist) holds.
func ReadCapped(path string) ([]byte, error) {
	return safefile.ReadFile(path)
}

// Load reads and validates the presets file at path. A missing file yields
// Defaults(). An existing file yields exactly the presets it declares, which
// may be none. A file over safefile.MaxSize is refused.
func Load(path string) ([]Preset, error) {
	data, err := ReadCapped(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Defaults(), nil
	}
	var refused *safefile.RefusedError
	if errors.As(err, &refused) {
		return nil, errors.New("presets: " + refused.Error())
	}
	if err != nil {
		return nil, errors.New("presets: cannot read " + path)
	}
	return Parse(string(data))
}

// keyFormOK reports whether v is a permitted Key value.
func keyFormOK(v string) bool {
	if v == KeyKeyring {
		return true
	}
	name, ok := strings.CutPrefix(v, envKeyPrefix)
	return ok && envNameRe.MatchString(name)
}

// checkKeyName applies the key_env rules to the name in key = "env:NAME": the
// name rules, the loader denylist and the secret-value check. The name is
// never echoed when it looks like a secret.
func checkKeyName(name string) error {
	if !ValidEnvName(name) || len(name) > maxKeyEnvLen {
		return errors.New(`key must be "keyring" or "env:VARNAME"; secrets do not go in presets.toml`)
	}
	if err := checkLoaderName("key", name); err != nil {
		return err
	}
	if looksSecretValue(name) {
		return errors.New("key names a secret; secrets do not go in presets.toml, use key = \"env:VARNAME\" with the variable name only")
	}
	return nil
}

// ValidEnvName reports whether s is a plausible environment variable name.
func ValidEnvName(s string) bool { return envNameRe.MatchString(s) }

// Validate checks one preset's fields. It does not check uniqueness.
func (p Preset) Validate() error {
	if !presetNameRe.MatchString(p.Name) {
		return errors.New("preset name must start with a letter or digit and use only letters, digits, '.', '_' or '-'")
	}
	// A long run of digits or a 32-hex run is a key or an id, never a name.
	if allDigitsLong.MatchString(p.Name) || hex32Run.MatchString(p.Name) {
		return errors.New("name looks like a secret; secrets do not go in presets.toml")
	}
	// Name and agent are shown in the picker and written to presets.toml, so
	// they get the secret check too. Errors give no text.
	if looksSecretValue(p.Name) {
		return errors.New("name looks like a secret; secrets do not go in presets.toml")
	}
	if p.Agent == "" {
		return errors.New("agent must not be empty")
	}
	if looksSecretValue(p.Agent) {
		return errors.New("agent looks like a secret; secrets do not go in presets.toml")
	}
	if !ValidEnvName(p.KeyEnv) || len(p.KeyEnv) > maxKeyEnvLen {
		return errors.New("key_env must be an environment variable name such as OPENROUTER_API_KEY")
	}
	if err := checkLoaderName("key_env", p.KeyEnv); err != nil {
		return err
	}
	if looksSecretValue(p.KeyEnv) {
		return errors.New("key_env looks like a secret; secrets do not go in presets.toml")
	}
	if !keyFormOK(p.Key) {
		return errors.New(`key must be "keyring" or "env:VARNAME"; secrets do not go in presets.toml`)
	}
	if name, ok := strings.CutPrefix(p.Key, envKeyPrefix); ok {
		if err := checkKeyName(name); err != nil {
			return err
		}
	}
	// Model and args are free text, so they get the same secret checks as the
	// env values. Errors give the position only, never the text.
	if p.Model != "" && looksSecretValue(p.Model) {
		return errors.New("model looks like a secret; secrets do not go in presets.toml")
	}
	for i, a := range p.Args {
		switch {
		case secretFlagRe.MatchString(a):
			return fmt.Errorf("args entry %d: credential flags do not go in args; the key is passed only through key_env", i+1)
		case looksSecretValue(a):
			return fmt.Errorf("args entry %d: value looks like a secret; secrets do not go in presets.toml", i+1)
		}
	}
	return validateEnv(p.KeyEnv, p.Env)
}

// ArgLooksSecret reports whether a [[agent]] argument (args, resume_args or
// version_args in config.toml) carries a credential: a credential flag
// (--api-key=..., --token) or a value of a secret shape. The one exemption is a
// canonical UUID, bare or as the value of a flag (--session-id=<uuid>). Presets
// do not get that exemption: a preset argument uses looksSecretValue directly.
func ArgLooksSecret(a string) bool {
	if secretFlagRe.MatchString(a) {
		return true
	}
	v := a
	if strings.HasPrefix(a, "-") {
		if _, after, ok := strings.Cut(a, "="); ok {
			v = after
		}
	}
	if canonicalUUIDRe.MatchString(v) {
		return false
	}
	return looksSecretValue(a)
}

// NameLooksSecret reports whether a name is shaped like a secret: only digits
// (16 or more), a 32-hex run, or a token shape. A [[agent]] name uses the same
// rule as a preset name.
func NameLooksSecret(s string) bool {
	return allDigitsLong.MatchString(s) || hex32Run.MatchString(s) || looksSecretValue(s)
}

// secretFlagRe matches a CLI flag that carries a credential, such as --api-key,
// --token or --key, with or without "=value" after it.
var secretFlagRe = regexp.MustCompile(`(?i)^--?(api[-_]?key|apikey|token|key|secret|password|passwd|auth[-_]?token|access[-_]?token)(=|$)`)

// userinfoRe matches URL userinfo that carries a password: scheme://user:pass@.
var userinfoRe = regexp.MustCompile(`://[^/\s@]*:[^/\s@]+@`)

// secretNameParts mark an env name as one that may carry a credential.
var secretNameParts = []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "AUTH", "CREDENTIAL"}

// bearerValueRe flags any "Bearer <value>" in a preset value. Redact only
// masks Bearer values that look like tokens, but a preset value is config that
// bearcub writes, so any Bearer credential is refused here.
var bearerValueRe = regexp.MustCompile(`Bearer\s+\S+`)

// keyLikeRunRe matches a run of 32 or more key characters: letters, digits, '_',
// '-' and the base64 marks '+', '/' and '='. Hyphens do not end a run: a key
// written in hyphen-separated segments is still a key. The one exemption, a
// canonical UUID as a [[agent]] argument, is in ArgLooksSecret, not here.
var keyLikeRunRe = regexp.MustCompile(`[A-Za-z0-9_+/=-]{32,}`)

// canonicalUUIDRe is the 8-4-4-4-12 hex form of a UUID.
var canonicalUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// loaderEnvNames are variables that change how a child process loads code,
// finds its modules or runs its shell. A preset may neither set them in env
// nor name one as key_env: the agent would start with them.
var loaderEnvNames = map[string]bool{
	"PATH": true, "ENV": true, "BASH_ENV": true, "SHELLOPTS": true, "BASHOPTS": true,
	"IFS": true, "CDPATH": true, "PROMPT_COMMAND": true, "GCONV_PATH": true,
	"LOCPATH": true, "GLIBC_TUNABLES": true,
	"NODE_OPTIONS": true, "NODE_PATH": true,
	"PYTHONPATH": true, "PYTHONSTARTUP": true, "PYTHONHOME": true, "PYTHONUSERBASE": true,
	"PYTHONSAFEPATH": true, "PYTHONINSPECT": true, "PYTHONEXECUTABLE": true,
	"PERL5OPT": true, "PERL5LIB": true, "PERLLIB": true,
	"RUBYOPT": true, "RUBYLIB": true,
	"JAVA_TOOL_OPTIONS": true, "_JAVA_OPTIONS": true, "JDK_JAVA_OPTIONS": true, "CLASSPATH": true,
	// Helper programs and config overrides: a git or ssh child runs what these
	// name, a tool opens an editor or browser, and a shell reads its startup
	// from ZDOTDIR or PS4.
	"GIT_SSH_COMMAND": true, "GIT_SSH": true, "GIT_CONFIG_COUNT": true,
	"GIT_CONFIG_PARAMETERS": true, "GIT_CONFIG_GLOBAL": true, "GIT_CONFIG_SYSTEM": true,
	"GIT_EXEC_PATH": true, "GIT_ASKPASS": true, "SSH_ASKPASS": true,
	"BROWSER": true, "EDITOR": true, "VISUAL": true, "SHELL": true,
	"PS4": true, "ZDOTDIR": true,
	// Pagers and editors run as the child's helper: a pager or git's editor runs
	// the program it names, and the lesspipe pair runs a command per file.
	"PAGER": true, "GIT_PAGER": true, "GIT_EDITOR": true,
	"LESSOPEN": true, "LESSCLOSE": true,
	"GIT_PROXY_COMMAND": true, "GIT_EXTERNAL_DIFF": true,
	// More pagers and the git sequence editor, which runs as a helper program.
	"MANPAGER": true, "SYSTEMD_PAGER": true, "GIT_SEQUENCE_EDITOR": true,
	// Home and config roots: the agent would read its startup files and
	// config from another place, and git would read a repository or config
	// that the user did not pick.
	"HOME": true, "XDG_CONFIG_HOME": true, "XDG_DATA_HOME": true,
	"GIT_DIR": true, "GIT_WORK_TREE": true, "GIT_TEMPLATE_DIR": true,
	"GIT_CONFIG_NOSYSTEM": true,
}

// loaderEnvPrefixes are families of loader variables: LD_PRELOAD and friends,
// the macOS DYLD_ ones, and the malloc tuning ones.
var loaderEnvPrefixes = []string{
	"LD_", "DYLD_", "MALLOC_",
	"GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_", // git's inline config pairs
	"BASH_FUNC_", // exported shell functions
}

// loaderEnv reports whether name is a loader or interpreter variable. The
// comparison ignores case, so a lower-case spelling is refused too.
func loaderEnv(name string) bool {
	u := strings.ToUpper(name)
	if loaderEnvNames[u] {
		return true
	}
	// npm runs lifecycle scripts through the script-shell setting, which can
	// also be written as an npm_config_ variable.
	if strings.HasPrefix(u, "NPM_CONFIG_") && strings.Contains(u, "SHELL") {
		return true
	}
	for _, p := range loaderEnvPrefixes {
		if strings.HasPrefix(u, p) {
			return true
		}
	}
	return false
}

// checkLoaderName refuses a loader variable as key_env or env name. The name
// is shown when it is a listed one or does not look like a secret; otherwise
// only its family prefix is shown, so a pasted secret written as a name is
// never echoed.
func checkLoaderName(field, name string) error {
	if !loaderEnv(name) {
		return nil
	}
	u := strings.ToUpper(name)
	if loaderEnvNames[u] || (len(name) <= maxKeyEnvLen && !looksSecretValue(name)) {
		return fmt.Errorf("%s %s is not allowed: it changes how the agent process loads code or starts its shell", field, u)
	}
	return fmt.Errorf("%s is not allowed: %s* variables change how the agent process loads code", field, loaderPrefixOf(name))
}

// loaderPrefixOf returns the family prefix name starts with (upper case).
func loaderPrefixOf(name string) string {
	u := strings.ToUpper(name)
	for _, p := range loaderEnvPrefixes {
		if strings.HasPrefix(u, p) {
			return p
		}
	}
	return ""
}

// validateEnv checks the non-secret env extras of a preset. Errors name an
// entry by its position in name order, never by its text or value, because a
// pasted secret can be written as a name or a value.
func validateEnv(keyEnv string, env map[string]string) error {
	var joined strings.Builder
	for i, name := range slices.Sorted(maps.Keys(env)) {
		n := i + 1
		v := env[name]
		joined.WriteString(v)
		switch {
		case !ValidEnvName(name):
			return fmt.Errorf("env entry %d: name is not a valid environment variable name", n)
		case loaderEnv(name):
			return checkLoaderName("env", name)
		case strings.EqualFold(name, keyEnv):
			return fmt.Errorf("env entry %d: the key_env name must not appear in env; the key is passed only through key_env", n)
		case looksSecretName(name):
			return fmt.Errorf("env entry %d: name looks like a secret; keys go in key = \"keyring\" or key = \"env:VARNAME\"", n)
		case v == "":
			return fmt.Errorf("env entry %d: value must not be empty", n)
		case looksSecretValue(v):
			return fmt.Errorf("env entry %d: value looks like a secret; env holds only non-secret settings", n)
		case userinfoRe.MatchString(v):
			return fmt.Errorf("env entry %d: value has a password in a URL; env holds only non-secret settings", n)
		}
	}
	// The values are checked again as one string, so a key split across
	// several entries is still seen.
	if looksSecretValue(joined.String()) {
		return errors.New("env values together look like a secret; env holds only non-secret settings")
	}
	return nil
}

// looksSecretName reports whether an env name contains a credential word.
func looksSecretName(name string) bool {
	upper := strings.ToUpper(name)
	for _, part := range secretNameParts {
		if strings.Contains(upper, part) {
			return true
		}
	}
	return false
}

// looksSecretValue reports whether v contains a known token shape (the
// sanitize.Redact rules, a 32-hex mixed run, a Bearer value) or a key-like run
// (keyRunLooksSecret). Lower-case text and short runs pass.
func looksSecretValue(v string) bool {
	if sanitize.Redact(v) != v || bearerValueRe.MatchString(v) {
		return true
	}
	for _, run := range keyLikeRunRe.FindAllString(v, -1) {
		if keyRunLooksSecret(run) {
			return true
		}
	}
	return false
}

// keyRunLooksSecret reports whether a run of 32 or more key characters is a
// key. A run with '+' or '=' (base64) needs two of lower case, upper case and
// digits. A run with '/' needs upper case as well, so a lower-case model id or
// path such as anthropic/claude-sonnet-4-5-20250929 is not a key, while
// wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY is. A run without a base64 mark needs
// two classes, as before.
func keyRunLooksSecret(run string) bool {
	classes := 0
	for _, check := range []func(rune) bool{isLowerASCII, isUpperASCII, isDigitASCII} {
		if strings.ContainsFunc(run, check) {
			classes++
		}
	}
	if strings.ContainsAny(run, "+=") {
		return classes >= 2
	}
	if strings.Contains(run, "/") {
		return classes >= 2 && strings.ContainsFunc(run, isUpperASCII)
	}
	return classes >= 2
}

func isLowerASCII(r rune) bool { return r >= 'a' && r <= 'z' }
func isUpperASCII(r rune) bool { return r >= 'A' && r <= 'Z' }
func isDigitASCII(r rune) bool { return r >= '0' && r <= '9' }

// EnvNames returns the names of p's env extras in sorted order. Only names
// are shown anywhere; values are never printed.
func EnvNames(p Preset) []string {
	return slices.Sorted(maps.Keys(p.Env))
}
