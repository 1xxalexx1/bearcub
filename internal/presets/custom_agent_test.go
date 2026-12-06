package presets

import "testing"

// A preset may name a user-defined [[agent]]: presets do not check that the
// agent exists, only that the name is a plausible agent id.
func TestPresetAcceptsCustomAgentName(t *testing.T) {
	src := `
[[preset]]
name = "aider-or"
agent = "aider"
key_env = "OPENROUTER_API_KEY"
key = "keyring"
`
	list, err := Parse(src)
	if err != nil {
		t.Fatalf("preset naming a custom agent must parse: %v", err)
	}
	if len(list) != 1 || list[0].Agent != "aider" {
		t.Fatalf("got %+v", list)
	}
}

// custom = true marks the preset's agent as a custom [[agent]]; the flag is
// read as a bool and defaults to false.
func TestPresetCustomFlagParses(t *testing.T) {
	src := `
[[preset]]
name = "aider-or"
agent = "aider"
custom = true
key_env = "OPENROUTER_API_KEY"
key = "keyring"

[[preset]]
name = "plain"
agent = "opencode"
key_env = "OPENROUTER_API_KEY"
key = "keyring"
`
	list, err := Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(list) != 2 || !list[0].Custom || list[1].Custom {
		t.Fatalf("Custom flags = %+v", list)
	}
}

func TestPresetCustomFlagMustBeBool(t *testing.T) {
	src := `
[[preset]]
name = "aider-or"
agent = "aider"
custom = "yes"
key_env = "OPENROUTER_API_KEY"
key = "keyring"
`
	if _, err := Parse(src); err == nil {
		t.Fatal("custom = \"yes\" must be refused")
	}
}
