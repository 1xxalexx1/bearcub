package presets

import (
	"strings"
	"testing"
)

// Fake values only. The 32-hex value is Mistral-shaped.
const fakeHex32 = "9f8e7d6c5b4a39281706f5e4d3c2b1a0"

// TestValidateRejectsSecretShapedNameAndKeyEnv: a preset name that is all
// digits (16 or more) or holds a 32-hex run is refused, and so is a key_env
// that is a valid env name but looks like a secret. No error echoes the value.
func TestValidateRejectsSecretShapedNameAndKeyEnv(t *testing.T) {
	bad := []Preset{
		{Name: "1234567890123456", Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: KeyKeyring},
		{Name: fakeHex32, Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: KeyKeyring},
		{Name: "pre-" + fakeHex32, Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: KeyKeyring},
		{Name: "abcdefabcdefabcdefabcdefabcdefab", Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: KeyKeyring},
		{Name: "ok", Agent: "opencode", KeyEnv: "OPENAI_ABCdef0123456789ABCdef0123456789", Key: KeyKeyring},
	}
	for _, p := range bad {
		err := p.Validate()
		if err == nil {
			t.Errorf("Validate(%+v) = nil, want an error", p)
			continue
		}
		for _, v := range []string{fakeHex32, "1234567890123456", "OPENAI_ABCdef", "abcdefabcdefabcdefabcdefabcdefab"} {
			if strings.Contains(err.Error(), v) {
				t.Errorf("error echoes the value %q: %v", v, err)
			}
		}
	}
}

// TestValidateAcceptsOrdinaryNameAndKeyEnv: short digit names and ordinary
// env names still pass.
func TestValidateAcceptsOrdinaryNameAndKeyEnv(t *testing.T) {
	good := []Preset{
		{Name: "123456789012345", Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: KeyKeyring},
		{Name: "openrouter", Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: KeyKeyring},
	}
	for _, p := range good {
		if err := p.Validate(); err != nil {
			t.Errorf("Validate(%+v) = %v, want nil", p, err)
		}
	}
}
