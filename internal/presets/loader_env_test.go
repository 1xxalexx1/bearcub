package presets

import (
	"strings"
	"testing"
)

// A preset env or key_env that names a loader or interpreter variable would
// change how the agent process starts, so it is refused with the name.
func TestLoaderEnvDenied(t *testing.T) {
	names := []string{
		"LD_PRELOAD", "LD_LIBRARY_PATH", "LD_AUDIT", "DYLD_INSERT_LIBRARIES",
		"DYLD_LIBRARY_PATH", "MALLOC_CONF", "GLIBC_TUNABLES", "GCONV_PATH",
		"PATH", "NODE_OPTIONS", "NODE_PATH", "PYTHONPATH", "PYTHONSTARTUP",
		"PERL5OPT", "RUBYOPT", "BASH_ENV", "ENV", "SHELLOPTS", "BASHOPTS",
		"IFS", "PROMPT_COMMAND", "JAVA_TOOL_OPTIONS",
	}
	for _, n := range names {
		// As env entry.
		src := "[[preset]]\nname = \"p\"\nagent = \"opencode\"\nkey_env = \"OPENROUTER_API_KEY\"\nkey = \"keyring\"\n[preset.env]\n" + n + " = \"/tmp/x\"\n"
		_, err := Parse(src)
		if err == nil || !strings.Contains(err.Error(), n) {
			t.Fatalf("env %s: err = %v, want refusal naming it", n, err)
		}
		// As key_env.
		src = "[[preset]]\nname = \"p\"\nagent = \"opencode\"\nkey_env = \"" + n + "\"\nkey = \"keyring\"\n"
		_, err = Parse(src)
		if err == nil || !strings.Contains(err.Error(), n) {
			t.Fatalf("key_env %s: err = %v, want refusal naming it", n, err)
		}
	}
}

// The check is case-sensitive on the name as the child would see it: a
// lowercase path variable is not the loader one, but the upper-case list is
// matched without regard to how the file spells it.
func TestLoaderEnvPrefixesDenied(t *testing.T) {
	for _, n := range []string{"LD_FOO", "DYLD_FOO", "MALLOC_ARENA_MAX"} {
		p := Preset{Name: "p", Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: KeyKeyring, Env: map[string]string{n: "1"}}
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), n) {
			t.Fatalf("env %s: Validate = %v, want refusal naming it", n, err)
		}
	}
}

// Resolve refuses the same names, so a preset built in code cannot skip Parse.
func TestResolveRefusesLoaderEnv(t *testing.T) {
	p := Preset{Name: "p", Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: "env:MY_KEY", Env: map[string]string{"LD_PRELOAD": "/tmp/x.so"}}
	_, err := Resolve(p, nil, []string{"MY_KEY=" + canary})
	if err == nil || !strings.Contains(err.Error(), "LD_PRELOAD") || strings.Contains(err.Error(), canary) {
		t.Fatalf("Resolve err = %v", err)
	}
	p = Preset{Name: "p", Agent: "opencode", KeyEnv: "PATH", Key: "env:MY_KEY"}
	if _, err := Resolve(p, nil, []string{"MY_KEY=" + canary}); err == nil || !strings.Contains(err.Error(), "PATH") {
		t.Fatalf("Resolve key_env PATH err = %v", err)
	}
}

// Ordinary settings still pass.
func TestOrdinaryEnvStillAllowed(t *testing.T) {
	src := "[[preset]]\nname = \"p\"\nagent = \"opencode\"\nkey_env = \"OPENROUTER_API_KEY\"\nkey = \"keyring\"\n[preset.env]\nOPENAI_BASE_URL = \"https://example.invalid/v1\"\n"
	if _, err := Parse(src); err != nil {
		t.Fatalf("ordinary env refused: %v", err)
	}
}
