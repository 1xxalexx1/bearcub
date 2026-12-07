package presets

import (
	"strings"
	"testing"
)

// Fake values only. The key name in key = "env:NAME" gets the same name rules,
// loader denylist and secret-value check as key_env.
func TestKeyEnvNameIsChecked(t *testing.T) {
	base := Preset{Name: "openrouter", Agent: "claude", KeyEnv: "OPENROUTER_API_KEY"}
	cases := []struct {
		name string
		key  string
		ok   bool
	}{
		{"variable name", "env:OPENROUTER_API_KEY", true},
		{"fake github token as name", "env:ghp_FAKE0123456789ABCDEFGHIJKLMNOPQRSTUV", false},
		{"fake aws key as name", "env:AKIAFAKE0123456789AB", false},
		{"fake mixed run as name", "env:aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3", false},
		{"loader name", "env:PATH", false},
		{"home name", "env:HOME", false},
		{"name starts with digit", "env:1ABC", false},
		{"name too long", "env:" + strings.Repeat("A", maxKeyEnvLen+1), false},
		{"keyring", "keyring", true},
		{"empty name", "env:", false},
	}
	for _, c := range cases {
		p := base
		p.Key = c.key
		err := p.Validate()
		if (err == nil) != c.ok {
			t.Errorf("%s: Validate with key %q: err = %v, want ok=%t", c.name, c.key, err, c.ok)
		}
		if err != nil && strings.Contains(err.Error(), "FAKE") {
			t.Errorf("%s: the error echoes the secret: %v", c.name, err)
		}
	}
}

// The base64 marks join runs, so a base64 secret is one run. The ordinary
// values next to it (URLs, paths, model ids) still pass.
func TestLooksSecretValueBase64AndOrdinaryValues(t *testing.T) {
	cases := []struct {
		name string
		v    string
		want bool
	}{
		{"base64 with plus", "aB3dE5fG7hJ9kL1mN3pQ5r+S7tU9vW1xY3", true},
		{"aws secret access key shape", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", true},
		{"base64 with equals", "aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3=", true},
		{"https url", "https://api.example.com/v1/path", false},
		{"usr local bin", "/usr/local/bin", false},
		{"model id", "anthropic/claude-sonnet-4-5", false},
		{"long lower-case model id", "anthropic/claude-sonnet-4-5-20250929", false},
		{"long lower-case path", "/home/alex/coding/bearcub/internal/presets/testdata/x", false},
		{"lower-case url with query", "https://example.com/api/v2/models/list?format=json", false},
	}
	for _, c := range cases {
		if got := looksSecretValue(c.v); got != c.want {
			t.Errorf("%s: looksSecretValue(%q) = %v, want %v", c.name, c.v, got, c.want)
		}
	}
}

// A model id or a path in args and model is not a secret; the base64 forms are.
func TestModelAndArgsBase64Rule(t *testing.T) {
	p := Preset{Name: "openrouter", Agent: "claude", KeyEnv: "OPENROUTER_API_KEY", Key: "keyring",
		Model: "anthropic/claude-sonnet-4-5-20250929"}
	if err := p.Validate(); err != nil {
		t.Errorf("model id refused: %v", err)
	}
	p.Model = ""
	p.Args = []string{"--add-dir", "/usr/local/bin"}
	if err := p.Validate(); err != nil {
		t.Errorf("path arg refused: %v", err)
	}
	p.Args = []string{"aB3dE5fG7hJ9kL1mN3pQ5r+S7tU9vW1xY3"}
	if err := p.Validate(); err == nil {
		t.Error("base64 arg accepted")
	}
	p.Args = nil
	p.Env = map[string]string{"PROVIDER_ID": "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}
	if err := p.Validate(); err == nil {
		t.Error("base64 env value accepted")
	}
	p.Env = map[string]string{"BASE_URL": "https://api.example.com/v1/path"}
	if err := p.Validate(); err != nil {
		t.Errorf("url env value refused: %v", err)
	}
}

// The added denylist names are refused as env names and as key names.
func TestAddedLoaderNamesAreDenied(t *testing.T) {
	names := []string{"MANPAGER", "SYSTEMD_PAGER", "GIT_SEQUENCE_EDITOR", "HOME",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "GIT_DIR", "GIT_WORK_TREE",
		"GIT_TEMPLATE_DIR", "GIT_CONFIG_NOSYSTEM"}
	for _, n := range names {
		if !loaderEnv(n) || !loaderEnv(strings.ToLower(n)) {
			t.Errorf("%s: loaderEnv = false", n)
		}
		p := Preset{Name: "openrouter", Agent: "claude", KeyEnv: "OPENROUTER_API_KEY", Key: "keyring",
			Env: map[string]string{n: "x"}}
		if err := p.Validate(); err == nil {
			t.Errorf("env %s accepted", n)
		}
		p.Env = nil
		p.Key = "env:" + n
		if err := p.Validate(); err == nil {
			t.Errorf("key env:%s accepted", n)
		}
	}
}
