package agents

import (
	"strings"
	"testing"
)

const fakeKey = "sk-ant-api03-FAKEFAKEFAKEFAKEFAKE1234"

// Args and names of a [[agent]] get the same secret checks as presets: a
// credential flag or a secret-shaped value is refused, with a message that
// points to presets.toml and never echoes the value.
func TestCustomAgentRefusesSecretArgs(t *testing.T) {
	cases := map[string]string{
		"flag with value": `args = ["--api-key=` + fakeKey + `"]`,
		"flag then value": `args = ["--token", "` + fakeKey + `"]`,
		"bare value":      `args = ["` + fakeKey + `"]`,
		"resume_args":     `resume_args = ["--resume", "` + fakeKey + `"]`,
		"version_args":    `version_args = ["--key=` + fakeKey + `"]`,
	}
	for what, line := range cases {
		src := "[[agent]]\nname = \"mybot\"\nbinary = \"mybot\"\n" + line + "\n"
		specs, err := ParseCustom(src, "/home/x")
		if err == nil || len(specs) != 0 {
			t.Fatalf("%s: specs=%d err=%v, want the entry skipped", what, len(specs), err)
		}
		if !strings.Contains(err.Error(), "key_env") || !strings.Contains(err.Error(), "presets.toml") {
			t.Fatalf("%s: message does not point to presets: %v", what, err)
		}
		if strings.Contains(err.Error(), "FAKE") || strings.Contains(err.Error(), "sk-ant") {
			t.Fatalf("%s: message echoes the value: %v", what, err)
		}
	}
}

func TestCustomAgentRefusesSecretName(t *testing.T) {
	const name = "sk-ant-api03-fake1234"
	src := "[[agent]]\nname = \"" + name + "\"\nbinary = \"mybot\"\n"
	specs, err := ParseCustom(src, "/home/x")
	if err == nil || len(specs) != 0 {
		t.Fatalf("secret-shaped name: specs=%d err=%v, want skipped", len(specs), err)
	}
	if !strings.Contains(err.Error(), "presets.toml") || strings.Contains(err.Error(), name) {
		t.Fatalf("message = %v", err)
	}
}

// Ordinary args and names still load.
func TestCustomAgentOrdinaryArgsStillLoad(t *testing.T) {
	src := "[[agent]]\nname = \"mybot\"\nbinary = \"mybot\"\nargs = [\"--model=fast-1\", \"--dangerously-skip-permissions\", \"--keyboard=us\"]\nresume_args = [\"--resume\"]\nversion_args = [\"--version\"]\n"
	specs, err := ParseCustom(src, "/home/x")
	if err != nil || len(specs) != 1 {
		t.Fatalf("ordinary entry: specs=%d err=%v", len(specs), err)
	}
}
