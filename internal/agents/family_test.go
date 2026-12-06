package agents

import (
	"strings"
	"testing"
)

// Item 5: [[agent]] family = "..." names the built-in agent whose limit rules the
// custom agent is read by. An unknown value skips the entry with an error that
// names the allowed values.

func TestCustomFamilyIsCarried(t *testing.T) {
	specs, err := ParseCustom(`
[[agent]]
name = "claude-wrap"
binary = "/opt/x/claude-wrap.sh"
family = "claude"
`, "/home/u")
	if err != nil {
		t.Fatalf("ParseCustom: %v", err)
	}
	if len(specs) != 1 || specs[0].Family != "claude" {
		t.Fatalf("specs = %+v, want one with family claude", specs)
	}
}

func TestCustomWithoutFamilyHasNone(t *testing.T) {
	specs, err := ParseCustom("[[agent]]\nname = \"aider\"\nbinary = \"aider\"\n", "/home/u")
	if err != nil || len(specs) != 1 || specs[0].Family != "" {
		t.Fatalf("specs = %+v, err = %v", specs, err)
	}
}

func TestCustomFamilyMustBeABuiltinName(t *testing.T) {
	specs, err := ParseCustom("[[agent]]\nname = \"wrap\"\nbinary = \"/opt/x/w\"\nfamily = \"claud\"\n", "/home/u")
	if err == nil {
		t.Fatal("an unknown family was accepted")
	}
	if len(specs) != 0 {
		t.Fatalf("the entry with an unknown family was loaded: %+v", specs)
	}
	for _, want := range []string{"claude", "codex", "vibe", "vibe-acp", "opencode", "hermes", "agy", "gemini"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error does not name %q: %v", want, err)
		}
	}
}

func TestCustomFamilyMustBeAString(t *testing.T) {
	_, err := ParseCustom("[[agent]]\nname = \"wrap\"\nbinary = \"/opt/x/w\"\nfamily = 3\n", "/home/u")
	if err == nil || !strings.Contains(err.Error(), "family") {
		t.Fatalf("a non-string family: err = %v", err)
	}
}
