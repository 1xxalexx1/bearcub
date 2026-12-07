package presets

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/secrets"
)

// canary is a fake key. Tests assert it never appears in any output.
const canary = "sk-or-v1-CANARY-0123456789abcdef"

const validFile = `# my presets
[[preset]]
name = "openrouter"
agent = "opencode"
model = "openrouter/anthropic/claude-sonnet-5.5"
key_env = "OPENROUTER_API_KEY"
key = "keyring"

[[preset]]
name = "zen-env"
agent = "opencode"
key_env = "OPENCODE_API_KEY"
key = "env:MY_ZEN_KEY"
args = ["--print-logs", "--log-level", "DEBUG"]
`

func TestParseValid(t *testing.T) {
	got, err := Parse(validFile)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := []Preset{
		{Name: "openrouter", Agent: "opencode", Model: "openrouter/anthropic/claude-sonnet-5.5",
			KeyEnv: "OPENROUTER_API_KEY", Key: "keyring"},
		{Name: "zen-env", Agent: "opencode", KeyEnv: "OPENCODE_API_KEY", Key: "env:MY_ZEN_KEY",
			Args: []string{"--print-logs", "--log-level", "DEBUG"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func TestParseEmptyFileHasNoPresets(t *testing.T) {
	got, err := Parse("# nothing here\n")
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want no presets and no error", got, err)
	}
}

func TestLoadMissingFileUsesDefaults(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "absent.toml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	names := []string{}
	for _, p := range got {
		names = append(names, p.Name)
		if p.Key != "keyring" || p.Model != "" || p.Agent != "opencode" {
			t.Errorf("default %q: unexpected fields %+v", p.Name, p)
		}
		if err := p.Validate(); err != nil {
			t.Errorf("default %q invalid: %v", p.Name, err)
		}
	}
	if want := []string{"opencode-zen", "opencode-go", "openrouter"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("names %v, want %v", names, want)
	}
	envs := map[string]string{}
	for _, p := range got {
		envs[p.Name] = p.KeyEnv
	}
	if envs["opencode-zen"] != "OPENCODE_API_KEY" || envs["opencode-go"] != "OPENCODE_API_KEY" ||
		envs["openrouter"] != "OPENROUTER_API_KEY" {
		t.Fatalf("default key_env values wrong: %v", envs)
	}
}

func TestLoadExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "presets.toml")
	if err := os.WriteFile(path, []byte(validFile), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || len(got) != 2 {
		t.Fatalf("Load: %v (%d presets)", err, len(got))
	}
}

func TestDefaultPathRespectsXDG(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	got, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(xdg, "bearcub", "presets.toml"); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestDefaultPathFallsBackToHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, xdg := range []string{"", "relative/dir"} {
		t.Setenv("XDG_CONFIG_HOME", xdg)
		got, err := DefaultPath()
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(home, ".config", "bearcub", "presets.toml"); got != want {
			t.Fatalf("XDG=%q: got %s, want %s", xdg, got, want)
		}
	}
}

func TestValidationErrors(t *testing.T) {
	const head = "[[preset]]\n"
	cases := map[string]struct {
		src  string
		want string
	}{
		"missing name": {
			head + `agent = "opencode"` + "\nkey_env = \"A_KEY\"\nkey = \"keyring\"\n",
			"preset name must start",
		},
		"bad name chars": {
			head + `name = "bad name"` + "\nagent = \"opencode\"\nkey_env = \"A_KEY\"\nkey = \"keyring\"\n",
			"preset name must start",
		},
		"duplicate names": {
			head + `name = "x"` + "\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"keyring\"\n" +
				head + `name = "x"` + "\nagent = \"opencode\"\nkey_env = \"B\"\nkey = \"keyring\"\n",
			"duplicate name",
		},
		"empty agent": {
			head + `name = "x"` + "\nagent = \"\"\nkey_env = \"A\"\nkey = \"keyring\"\n",
			"agent must not be empty",
		},
		"name looks like a key": {
			head + `name = "sk-abcdefghijklmnopqrstuvwx"` + "\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"keyring\"\n",
			"name looks like a secret",
		},
		"agent looks like a key": {
			head + `name = "x"` + "\nagent = \"ghp_0123456789abcdefghijKL\"\nkey_env = \"A\"\nkey = \"keyring\"\n",
			"agent looks like a secret",
		},
		"missing key_env": {
			head + `name = "x"` + "\nagent = \"opencode\"\nkey = \"keyring\"\n",
			"key_env must be an environment variable name",
		},
		"key_env not an env name": {
			head + `name = "x"` + "\nagent = \"opencode\"\nkey_env = \"1BAD-NAME\"\nkey = \"keyring\"\n",
			"key_env must be an environment variable name",
		},
		"key form invalid": {
			head + `name = "x"` + "\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"file:/tmp/k\"\n",
			`key must be "keyring" or "env:VARNAME"`,
		},
		"env: with invalid var": {
			head + `name = "x"` + "\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"env:not valid\"\n",
			`key must be "keyring" or "env:VARNAME"`,
		},
		"args not strings": {
			head + `name = "x"` + "\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"keyring\"\nargs = [1, 2]\n",
			"args must be an array of strings",
		},
		"args not array": {
			head + `name = "x"` + "\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"keyring\"\nargs = \"-x\"\n",
			"args must be an array of strings",
		},
		"model not string": {
			head + `name = "x"` + "\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"keyring\"\nmodel = 3\n",
			"model must be a string",
		},
		"unknown preset field": {
			head + `name = "x"` + "\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"keyring\"\ncolour = \"red\"\n",
			`unknown field at preset #1 (line 6)`,
		},
		"unknown top-level field": {
			`version = 1` + "\n" + head + `name = "x"` + "\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"keyring\"\n",
			`unknown top-level field (only [[preset]] tables are allowed)`,
		},
		"single table not allowed": {
			"[preset]\nname = \"x\"\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"keyring\"\n",
			"must be written as [[preset]] tables",
		},
		"invalid TOML": {
			"[[preset\n",
			"invalid TOML: syntax error at line 1",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(c.src)
			if err == nil {
				t.Fatalf("want error containing %q, got none", c.want)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q does not contain %q", err, c.want)
			}
		})
	}
}

// Inline secrets are rejected whether they sit under a secret-looking field
// name or in the key value. The error must not echo the value.
func TestInlineSecretRejected(t *testing.T) {
	const base = "[[preset]]\nname = \"x\"\nagent = \"opencode\"\nkey_env = \"OPENROUTER_API_KEY\"\n"
	cases := map[string]string{
		"api_key field":   base + `key = "keyring"` + "\napi_key = \"" + canary + "\"\n",
		"secret field":    base + `key = "keyring"` + "\nsecret = \"" + canary + "\"\n",
		"token field":     base + `key = "keyring"` + "\ntoken = \"" + canary + "\"\n",
		"API_KEY upper":   base + `key = "keyring"` + "\nAPI_KEY = \"" + canary + "\"\n",
		"key holds key":   base + `key = "` + canary + "\"\n",
		"key unquoted":    base + "key = " + canary + "\n",
		"top-level token": `token = "` + canary + "\"\n" + base + `key = "keyring"` + "\n",
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(src)
			if err == nil {
				t.Fatal("want error, got none")
			}
			if strings.Contains(err.Error(), canary) {
				t.Fatalf("error echoes the secret: %v", err)
			}
			if !strings.Contains(err.Error(), "secrets do not go in presets.toml") &&
				!strings.Contains(err.Error(), "invalid TOML") {
				t.Fatalf("error does not explain the rule: %v", err)
			}
		})
	}
}

func TestNoSecretInFieldErrorFromKnownField(t *testing.T) {
	// A secret used as a preset name fails the name check; the error must not
	// echo it either.
	src := "[[preset]]\nname = \"" + canary + " spaces\"\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"keyring\"\n"
	_, err := Parse(src)
	if err == nil || strings.Contains(err.Error(), canary) {
		t.Fatalf("error: %v", err)
	}
}

func TestResolveKeyring(t *testing.T) {
	store := secrets.NewMemory()
	if err := store.Set("openrouter", canary); err != nil {
		t.Fatal(err)
	}
	p := Preset{Name: "openrouter", Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: "keyring"}
	env, err := Resolve(p, store, []string{"PATH=/usr/bin", "HOME=/home/x"})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	want := []string{"PATH=/usr/bin", "HOME=/home/x", "OPENROUTER_API_KEY=" + canary}
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("env %v, want %v", env, want)
	}
}

func TestResolveEnvReferenceUsesInjectedEnviron(t *testing.T) {
	// The value must come from the environ argument. Even if the process has
	// a different value for the same name, the injected one wins.
	t.Setenv("MY_ZEN_KEY", "from-process-env")
	p := Preset{Name: "zen", Agent: "opencode", KeyEnv: "OPENCODE_API_KEY", Key: "env:MY_ZEN_KEY"}
	env, err := Resolve(p, nil, []string{"MY_ZEN_KEY=" + canary})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if want := []string{"MY_ZEN_KEY=" + canary, "OPENCODE_API_KEY=" + canary}; !reflect.DeepEqual(env, want) {
		t.Fatalf("env %v, want %v", env, want)
	}
}

func TestResolveOverwritesExistingKeyEnv(t *testing.T) {
	store := secrets.NewMemory()
	_ = store.Set("openrouter", canary)
	p := Preset{Name: "openrouter", Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: "keyring"}
	env, err := Resolve(p, store, []string{
		"OPENROUTER_API_KEY=old-value",
		"PATH=/bin",
		"OPENROUTER_API_KEY_EXTRA=keep-me",
	})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, kv := range env {
		if strings.HasPrefix(kv, "OPENROUTER_API_KEY=") {
			count++
			if kv != "OPENROUTER_API_KEY="+canary {
				t.Fatalf("wrong value: %q", kv)
			}
		}
	}
	if count != 1 {
		t.Fatalf("found %d OPENROUTER_API_KEY entries, want 1", count)
	}
	if !contains(env, "OPENROUTER_API_KEY_EXTRA=keep-me") || !contains(env, "PATH=/bin") {
		t.Fatalf("unrelated entries lost: %v", env)
	}
}

func TestResolveEnvReferenceMissingOrEmpty(t *testing.T) {
	p := Preset{Name: "zen", Agent: "opencode", KeyEnv: "OPENCODE_API_KEY", Key: "env:MY_ZEN_KEY"}
	if _, err := Resolve(p, nil, []string{"PATH=/bin"}); err == nil ||
		!strings.Contains(err.Error(), "MY_ZEN_KEY is not set") {
		t.Fatalf("unset var: %v", err)
	}
	if _, err := Resolve(p, nil, []string{"MY_ZEN_KEY="}); err == nil {
		t.Fatal("empty var: want error")
	}
}

func TestResolveMissingKeyringSecret(t *testing.T) {
	p := Preset{Name: "openrouter", Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: "keyring"}
	_, err := Resolve(p, secrets.NewMemory(), []string{"PATH=/bin"})
	if err == nil || !strings.Contains(err.Error(), "no key stored") {
		t.Fatalf("missing secret: %v", err)
	}
}

func TestResolveRejectsBadPresetFields(t *testing.T) {
	store := secrets.NewMemory()
	_ = store.Set("p", canary)
	bad := []Preset{
		{Name: "p", KeyEnv: "bad-name", Key: "keyring"},
		{Name: "p", KeyEnv: "OK", Key: "raw-" + canary},
		{Name: "p", KeyEnv: "OK", Key: "env:not valid"},
		{Name: "p", KeyEnv: "OK", Key: "env:"},
	}
	for _, p := range bad {
		if _, err := Resolve(p, store, nil); err == nil {
			t.Errorf("Resolve(%+v): want error", p)
		}
	}
	if _, err := Resolve(Preset{Name: "p", KeyEnv: "OK", Key: "keyring"}, nil, nil); err == nil {
		t.Error("nil store with keyring: want error")
	}
}

func TestLaunchArgs(t *testing.T) {
	cases := []struct {
		name string
		p    Preset
		want []string
	}{
		{"opencode with model", Preset{Agent: "opencode", Model: "openrouter/a/b"},
			[]string{"--model", "openrouter/a/b"}},
		{"opencode model and args", Preset{Agent: "opencode", Model: "m", Args: []string{"--x"}},
			[]string{"--model", "m", "--x"}},
		{"opencode no model", Preset{Agent: "opencode"}, nil},
		{"other agent ignores model", Preset{Agent: "vibe", Model: "m", Args: []string{"-y"}},
			[]string{"-y"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := LaunchArgs(c.p); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestMask(t *testing.T) {
	cases := map[string]string{
		"":                      "••••",
		"short":                 "••••",
		"fifteen-chars..":       "••••",     // 15 runes: below 16
		"sixteen-chars!!!":      "six…s!!!", // 16 runes: first 3, last 4
		"sk-or-v1-abcdefghijk":  "sk-…hijk", // 20 runes: first 3, last 4
		strings.Repeat("é", 17): "ééé…éééé", // runes, not bytes
		"sk-or-v1-abcdefghijklmnopqrstuvwxyz012345": "sk-or-…2345", // 41 runes: first 6, last 4
	}
	for in, want := range cases {
		if got := Mask(in); got != want {
			t.Errorf("Mask(%q) = %q, want %q", in, got, want)
		}
	}
	// canary is 32 runes: first 6, last 4.
	if got := Mask(canary); strings.Contains(got, canary) || got != "sk-or-…cdef" {
		t.Fatalf("Mask(canary) = %q", got)
	}
}

// Secrets must not show up when presets, errors or parse failures are
// formatted. The only place the secret is allowed is the env slice that
// Resolve returns, which is what gets passed to the child process.
func TestNoSecretLeak(t *testing.T) {
	store := secrets.NewMemory()
	_ = store.Set("openrouter", canary)
	p := Preset{Name: "openrouter", Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: "keyring"}

	if _, err := Resolve(p, store, []string{"PATH=/bin"}); err != nil {
		t.Fatal(err)
	}

	failures := []error{
		func() error {
			_, e := Resolve(Preset{Name: "openrouter", KeyEnv: "OPENROUTER_API_KEY", Key: "env:MISSING_VAR"}, store, []string{"OPENROUTER_API_KEY=" + canary})
			return e
		}(),
		func() error {
			_, e := Resolve(Preset{Name: "openrouter", KeyEnv: "OPENROUTER_API_KEY", Key: "env:OK_VAR"}, store, []string{"OK_VAR="})
			return e
		}(),
		func() error { _, e := Resolve(p, secrets.NewMemory(), nil); return e }(),
		func() error {
			_, e := Resolve(Preset{Name: "openrouter", KeyEnv: "OPENROUTER_API_KEY", Key: "raw-" + canary}, store, nil)
			return e
		}(),
		func() error { _, e := Resolve(p, nil, nil); return e }(),
		func() error {
			_, e := Parse("[[preset]]\nname = \"x\"\nagent = \"opencode\"\nkey_env = \"A\"\nkey = " + canary + "\n")
			return e
		}(),
		func() error {
			_, e := Parse("[[preset]]\nname = \"x\"\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"keyring\"\napi_key = \"" + canary + "\"\n")
			return e
		}(),
		func() error {
			_, e := Parse("[[preset]]\nname = \"x\"\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"keyring\"\nargs = [\"" + canary + "\", 1]\n")
			return e
		}(),
	}

	outputs := []string{fmt.Sprintf("%v %+v %#v", p, p, p)}
	for i, e := range failures {
		if e == nil {
			t.Fatalf("failure case %d did not fail", i)
		}
		outputs = append(outputs, fmt.Sprintf("%v|%+v|%#v|%s", e, e, e, e))
	}
	for _, out := range outputs {
		if strings.Contains(out, canary) {
			t.Fatalf("secret leaked in formatted output: %q", out)
		}
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// A pasted secret can be written as a bare TOML key. The error must give the
// position of the bad field, never its text.
func TestUnknownFieldDoesNotEchoKey(t *testing.T) {
	const secret = "sk-proj-0123456789abcdefSECRET"
	src := "[[preset]]\nname = \"x\"\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"keyring\"\n" +
		"[[preset]]\nname = \"y\"\nagent = \"opencode\"\nkey_env = \"B\"\nkey = \"keyring\"\n" +
		secret + " = \"x\"\n"
	_, err := Parse(src)
	if err == nil {
		t.Fatal("unknown bare key must be rejected")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "sk-proj") {
		t.Fatalf("error echoes the key: %v", err)
	}
	if want := "unknown field at preset #2 (line 11)"; err.Error() != "presets: "+want {
		t.Fatalf("error = %q, want %q", err, "presets: "+want)
	}

	top := secret + " = 1\n[[preset]]\nname = \"x\"\nagent = \"opencode\"\nkey_env = \"A\"\nkey = \"keyring\"\n"
	if _, err := Parse(top); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("top-level bare key: err = %v", err)
	}
}

const envPresetFile = `[[preset]]
name = "claude-openrouter"
agent = "claude"
model = "anthropic/claude-sonnet-5.5"
key_env = "ANTHROPIC_AUTH_TOKEN"
key = "keyring"
env = { ANTHROPIC_BASE_URL = "https://openrouter.ai/api", API_TIMEOUT_MS = "600000" }
`

func TestParseEnvExtras(t *testing.T) {
	got, err := Parse(envPresetFile)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := map[string]string{
		"ANTHROPIC_BASE_URL": "https://openrouter.ai/api",
		"API_TIMEOUT_MS":     "600000",
	}
	if len(got) != 1 || !reflect.DeepEqual(got[0].Env, want) {
		t.Fatalf("env = %#v, want %#v", got, want)
	}
	if names := EnvNames(got[0]); !reflect.DeepEqual(names, []string{"ANTHROPIC_BASE_URL", "API_TIMEOUT_MS"}) {
		t.Fatalf("EnvNames = %v", names)
	}
}

func TestParseWithoutEnvHasNilMap(t *testing.T) {
	got, err := Parse(validFile)
	if err != nil || got[0].Env != nil {
		t.Fatalf("Env = %#v, err %v; want nil map", got[0].Env, err)
	}
}

// Each rejected env table must fail with the expected text and never echo
// the value or the key it was given.
func TestParseEnvRejects(t *testing.T) {
	head := "[[preset]]\nname = \"x\"\nagent = \"claude\"\nkey_env = \"ANTHROPIC_AUTH_TOKEN\"\nkey = \"keyring\"\n"
	cases := map[string]struct {
		env  string
		want string
	}{
		"bad name with dash":     {`env = { "BAD-NAME" = "v" }`, "name is not a valid environment variable name"},
		"bad name leading digit": {`env = { "1BAD" = "v" }`, "name is not a valid environment variable name"},
		"key_env in env":         {`env = { ANTHROPIC_AUTH_TOKEN = "https://openrouter.ai/api" }`, "key_env name must not appear in env"},
		"key_env in env, case":   {`env = { anthropic_auth_token = "https://openrouter.ai/api" }`, "key_env name must not appear in env"},
		"secret-ish name KEY":    {`env = { OPENAI_API_KEY = "https://openrouter.ai/api" }`, "name looks like a secret"},
		"secret-ish name TOKEN":  {`env = { MY_TOKEN_URL = "https://openrouter.ai/api" }`, "name looks like a secret"},
		"secret-ish name AUTH":   {`env = { X_AUTH = "https://openrouter.ai/api" }`, "name looks like a secret"},
		"secret value sk-":       {`env = { ANTHROPIC_BASE_URL = "` + canary + `" }`, "value looks like a secret"},
		"secret value high-ent":  {`env = { ANTHROPIC_BASE_URL = "aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3" }`, "value looks like a secret"},
		"empty value":            {`env = { ANTHROPIC_BASE_URL = "" }`, "value must not be empty"},
		"non-string value":       {`env = { ANTHROPIC_BASE_URL = 3 }`, "env values must be strings"},
		"env not a table":        {`env = "https://openrouter.ai/api"`, "env must be a table"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(head + c.env + "\n")
			if err == nil {
				t.Fatalf("want error containing %q, got none", c.want)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q does not contain %q", err, c.want)
			}
			for _, leak := range []string{canary, "aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY"} {
				if strings.Contains(err.Error(), leak) {
					t.Fatalf("error echoes %q: %v", leak, err)
				}
			}
		})
	}
}

// Long runs of one character class are plain text (a slug, not a key).
func TestLooksSecretValue(t *testing.T) {
	ok := []string{
		"https://openrouter.ai/api",
		"abcdefghijklmnopqrstuvwxyzabcdefghijklmnop", // 40 lowercase only
		"600000",
		"ABCDEFGHIJKLMNOPQRSTUVWXYZABCDEFGHIJKLMNOP", // 40 uppercase only
	}
	bad := []string{
		canary,
		"aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3", // 33 mixed
		"prefix-aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3", // mixed run inside text
		"Bearer abc.def",
	}
	for _, v := range ok {
		if looksSecretValue(v) {
			t.Errorf("%q flagged as secret", v)
		}
	}
	for _, v := range bad {
		if !looksSecretValue(v) {
			t.Errorf("%q not flagged", v)
		}
	}
}

// Merge order: environ, then the preset's env extras, then KEY_ENV=secret
// last. A name present in environ or extras appears once, with the new value.
func TestResolveEnvMergeOrder(t *testing.T) {
	store := secrets.NewMemory()
	_ = store.Set("claude-openrouter", canary)
	p := Preset{
		Name: "claude-openrouter", Agent: "claude", KeyEnv: "ANTHROPIC_AUTH_TOKEN", Key: "keyring",
		Env: map[string]string{"ANTHROPIC_BASE_URL": "https://openrouter.ai/api", "API_TIMEOUT_MS": "600000"},
	}
	environ := []string{
		"ANTHROPIC_BASE_URL=https://stale.example",
		"PATH=/bin",
		"ANTHROPIC_AUTH_TOKEN=stale-token",
	}
	got, err := Resolve(p, store, environ)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	want := []string{
		"PATH=/bin",
		"ANTHROPIC_BASE_URL=https://openrouter.ai/api",
		"API_TIMEOUT_MS=600000",
		"ANTHROPIC_AUTH_TOKEN=" + canary,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("env %v\nwant %v", got, want)
	}
}

func TestResolveRejectsBadEnvExtras(t *testing.T) {
	store := secrets.NewMemory()
	_ = store.Set("p", canary)
	p := Preset{Name: "p", Agent: "claude", KeyEnv: "ANTHROPIC_AUTH_TOKEN", Key: "keyring",
		Env: map[string]string{"ANTHROPIC_BASE_URL": canary}}
	_, err := Resolve(p, store, nil)
	if err == nil || !strings.Contains(err.Error(), "value looks like a secret") {
		t.Fatalf("Resolve with secret-looking extra: %v", err)
	}
	if strings.Contains(err.Error(), canary) {
		t.Fatalf("error echoes the value: %v", err)
	}
}

func TestLaunchArgsClaudeModel(t *testing.T) {
	cases := []struct {
		name string
		p    Preset
		want []string
	}{
		{"claude with model", Preset{Agent: "claude", Model: "anthropic/claude-sonnet-5.5"},
			[]string{"--model", "anthropic/claude-sonnet-5.5"}},
		{"claude model and args", Preset{Agent: "claude", Model: "m", Args: []string{"--verbose"}},
			[]string{"--model", "m", "--verbose"}},
		{"claude no model", Preset{Agent: "claude"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := LaunchArgs(c.p); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

// Model and args are checked like env values, and credential flags are refused.
// Errors give the position only, never the text.
func TestParseModelAndArgsRejectSecrets(t *testing.T) {
	head := "[[preset]]\nname = \"x\"\nagent = \"claude\"\nkey_env = \"ANTHROPIC_AUTH_TOKEN\"\nkey = \"keyring\"\n"
	const high = "aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3"
	cases := map[string]struct {
		extra string
		want  string
	}{
		"model is a token":      {`model = "` + canary + `"`, "model looks like a secret"},
		"arg is a token":        {`args = ["--flag", "` + canary + `"]`, "value looks like a secret"},
		"arg high-entropy run":  {`args = ["` + high + `"]`, "value looks like a secret"},
		"api-key flag":          {`args = ["--api-key", "abc"]`, "credential flags do not go in args"},
		"api-key flag with =":   {`args = ["--api-key=abc"]`, "credential flags do not go in args"},
		"token flag":            {`args = ["--token", "abc"]`, "credential flags do not go in args"},
		"key flag, single dash": {`args = ["-key", "abc"]`, "credential flags do not go in args"},
		"secret flag, upper":    {`args = ["--SECRET=abc"]`, "credential flags do not go in args"},
		"password flag":         {`args = ["--password", "abc"]`, "credential flags do not go in args"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(head + c.extra + "\n")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %v, want %q", err, c.want)
			}
			for _, leak := range []string{canary, high, "sk-or", "--api-key", "--token", "--password", "--SECRET"} {
				if strings.Contains(err.Error(), leak) {
					t.Fatalf("error echoes %q: %v", leak, err)
				}
			}
		})
	}
	// Ordinary flags and a model id still pass.
	ok := head + `model = "openrouter/vendor/model"` + "\n" + `args = ["--model", "openrouter/vendor/model", "--print"]` + "\n"
	if _, err := Parse(ok); err != nil {
		t.Fatalf("ordinary model and args refused: %v", err)
	}
}

// URL userinfo with a password is refused in any env value, and so is a key
// split across several env values.
func TestParseEnvRejectsUserinfoAndSplitSecret(t *testing.T) {
	head := "[[preset]]\nname = \"x\"\nagent = \"claude\"\nkey_env = \"ANTHROPIC_AUTH_TOKEN\"\nkey = \"keyring\"\n"
	const pass = "hunter2hunter2"
	cases := map[string]struct {
		env  string
		want string
	}{
		"userinfo in base url": {`env = { ANTHROPIC_BASE_URL = "https://alice:` + pass + `@proxy.example/api" }`, "password in a URL"},
		"userinfo, other name": {`env = { OTHER_URL = "http://u:p@host.example" }`, "password in a URL"},
		"split secret":         {`env = { A_NOTE = "aB3dE5fG7hJ9kL1mN3", B_NOTE = "pQ5rS7tU9vW1xY3zz" }`, "together look like a secret"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(head + c.env + "\n")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %v, want %q", err, c.want)
			}
			for _, leak := range []string{pass, "alice", "aB3dE5fG7hJ9kL1mN3", "pQ5rS7tU9vW1xY3"} {
				if strings.Contains(err.Error(), leak) {
					t.Fatalf("error echoes %q: %v", leak, err)
				}
			}
		})
	}
	// A plain base URL with no password still passes.
	if _, err := Parse(head + `env = { ANTHROPIC_BASE_URL = "https://openrouter.ai/api" }` + "\n"); err != nil {
		t.Fatalf("plain URL refused: %v", err)
	}
}

func TestCheckKeyAndKeyLengthNeverReturnTheKey(t *testing.T) {
	store := secrets.NewMemory()
	if err := store.Set("openrouter", canary); err != nil {
		t.Fatal(err)
	}
	kr := Preset{Name: "openrouter", Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: "keyring"}
	if err := CheckKey(kr, store, nil); err != nil {
		t.Fatalf("CheckKey with a stored key: %v", err)
	}
	if n, err := KeyLength(kr, store, []string{"PATH=/usr/bin"}); err != nil || n != len(canary) {
		t.Fatalf("KeyLength = %d, %v; want %d", n, err, len(canary))
	}

	missing := Preset{Name: "vibe", Agent: "vibe", KeyEnv: "VIBE_KEY", Key: "keyring"}
	if err := CheckKey(missing, store, nil); !errors.Is(err, ErrKeyNotSet) {
		t.Fatalf("CheckKey with nothing stored: %v", err)
	}
	down := Preset{Name: "down", Agent: "vibe", KeyEnv: "VIBE_KEY", Key: "keyring"}
	if err := CheckKey(down, failingStore{}, nil); !errors.Is(err, ErrKeyStore) {
		t.Fatalf("CheckKey with a failing keyring: %v", err)
	}

	env := Preset{Name: "zen", Agent: "opencode", KeyEnv: "OPENCODE_API_KEY", Key: "env:MY_ZEN_KEY"}
	if err := CheckKey(env, nil, []string{"MY_ZEN_KEY=" + canary}); err != nil {
		t.Fatalf("CheckKey with the env var set: %v", err)
	}
	err := CheckKey(env, nil, []string{"PATH=/usr/bin"})
	if !errors.Is(err, ErrKeyNotSet) || strings.Contains(err.Error(), canary) {
		t.Fatalf("CheckKey with the env var unset: %v", err)
	}
	if _, err := KeyLength(missing, store, nil); !errors.Is(err, ErrKeyNotSet) {
		t.Fatalf("KeyLength with nothing stored: %v", err)
	}
}

// failingStore fails every read, as a keyring with no Secret Service does.
type failingStore struct{}

func (failingStore) Get(string) (string, error) { return "", errors.New("no secret service") }
func (failingStore) Set(string, string) error   { return errors.New("no secret service") }
func (failingStore) Delete(string) error        { return errors.New("no secret service") }
