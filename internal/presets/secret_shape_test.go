package presets

import (
	"strings"
	"testing"
)

// Secret shape rule: an unbroken-or-hyphenated run of 32 or more letters,
// digits, '_' and '-' with at least two of lower case, upper case and digits is
// a key. Lower-case text and short runs are not. The UUID and the 32-character
// slug below are refused here; a [[agent]] argument is the one exemption, and
// it is tested with ArgLooksSecret. All values are fake; long ones are built
// from repeated patterns.

const fakeUUID = "3f2a9c1e-7b4d-4e8a-9f0a-1c2d3e4f5a6b"

// fakeSeg is 22 characters of mixed case and digits (a hyphen-segmented key part).
const fakeSeg = "aB3dE5fG7hJ9kL1mN3pQ5r"

func TestLooksSecretValueTable(t *testing.T) {
	cases := []struct {
		name string
		v    string
		want bool
	}{
		{"fake anthropic key", "sk-ant-api03-FAKEFAKEFAKEFAKEFAKE1234", true},
		{"fake openai project key", "sk-proj-FAKEFAKEFAKEFAKEFAKE1234", true},
		{"fake 32-hex mixed key", "9f8e7d6c5b4a39281706f5e4d3c2b1a0", true},
		{"unbroken mixed run", "aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3", true},
		{"mixed run after hyphen", "prefix-aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3", true},
		{"mixed run with underscore", "x_aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3", true},
		// The five peer cases of the d791fa6 regression.
		{"peer: 40-hex token, lower and upper", strings.Repeat("aB1f", 10), true},
		{"peer: 64-hex lowercase", strings.Repeat("a1b2", 16), true},
		{"peer: 40 lowercase+digit", strings.Repeat("a1b2c3d4e5", 4), true},
		{"peer: 4x22 hyphen-segmented key", fakeSeg + "-" + fakeSeg + "-" + fakeSeg + "-" + fakeSeg, true},
		{"peer: uuid-shaped value", fakeUUID, true},
		// Names: 32 lower+digit is refused (keep names under 32 characters).
		{"32 lowercase+digit name", "abcdefghijklmnopqrstuvwxyz012345", true},
		{"32 lowercase+digit with hyphen", "abcdefghijklmnopqrstuvwxyz-012345", true},
		// Accepted: short, lower-only, upper-only, or hyphenated lower-only.
		{"31 lowercase+digit name", "abcdefghijklmnopqrstuvwxyz01234", false},
		{"lowercase hyphen slug", "claude-code-agent-with-a-very-long-name", false},
		{"40 lowercase only", strings.Repeat("abcdefghij", 4), false},
		{"40 uppercase only", strings.Repeat("ABCDEFGHIJ", 4), false},
		{"hyphen hex groups, lowercase only", "aaaaaaaa-bbbbbbbb-cccccccc-dddddddd-eeeeeeeeeeeeeeeeeeeeeeee", false},
		{"short mixed run", "aB3dE5", false},
	}
	for _, c := range cases {
		if got := looksSecretValue(c.v); got != c.want {
			t.Errorf("%s: looksSecretValue(%q) = %v, want %v", c.name, c.v, got, c.want)
		}
	}
}

// A [[agent]] argument: a canonical UUID is allowed, bare or as a flag value.
// A credential flag or a key shape is still refused.
func TestArgLooksSecretUUIDExemption(t *testing.T) {
	cases := []struct {
		arg  string
		want bool
	}{
		{fakeUUID, false},
		{"--session-id=" + fakeUUID, false},
		{"--token=" + fakeUUID, true}, // a credential flag is never exempt
		{"--api-key=sk-ant-api03-FAKEFAKEFAKEFAKEFAKE1234", true},
		{"--session-id=sk-ant-api03-FAKEFAKEFAKEFAKEFAKE1234", true},
		{"--session-id=" + strings.Repeat("aB1f", 10), true},
		{"--resume=3f2a9c1e", false},
	}
	for _, c := range cases {
		if got := ArgLooksSecret(c.arg); got != c.want {
			t.Errorf("ArgLooksSecret(%q) = %v, want %v", c.arg, got, c.want)
		}
	}
}

// A preset gets no UUID exemption: a UUID as an arg or as an env value is
// refused, and a 32-character lower+digit name is refused. A 31-character one
// is accepted.
func TestPresetRefusesUUIDAndLongSlugName(t *testing.T) {
	base := func() Preset {
		return Preset{Name: "abcdefghijklmnopqrstuvwxyz01234", Agent: "claude", KeyEnv: "OPENROUTER_API_KEY", Key: KeyKeyring}
	}
	if err := base().Validate(); err != nil {
		t.Fatalf("31-character slug name: Validate = %v, want nil", err)
	}
	p := base()
	p.Name = "abcdefghijklmnopqrstuvwxyz012345"
	if err := p.Validate(); err == nil {
		t.Error("32-character slug name: Validate = nil, want refusal")
	}
	p = base()
	p.Args = []string{fakeUUID}
	if err := p.Validate(); err == nil {
		t.Error("UUID preset arg: Validate = nil, want refusal")
	}
	p = base()
	p.Env = map[string]string{"NOTES": fakeUUID}
	if err := p.Validate(); err == nil {
		t.Error("UUID-shaped env value under an innocuous name: Validate = nil, want refusal")
	}
}
