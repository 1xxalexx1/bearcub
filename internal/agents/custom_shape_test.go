package agents

import (
	"strings"
	"testing"
)

// A [[agent]] with a canonical UUID as a bare arg, as a --session-id= value,
// and in resume_args and version_args loads: the UUID is the one exemption.
func TestCustomAgentUUIDArgsLoad(t *testing.T) {
	const uuid = "3f2a9c1e-7b4d-4e8a-9f0a-1c2d3e4f5a6b"
	src := "[[agent]]\nname = \"mybot\"\nbinary = \"mybot\"\n" +
		"args = [\"--session-id=" + uuid + "\", \"" + uuid + "\"]\n" +
		"resume_args = [\"" + uuid + "\"]\n" +
		"version_args = [\"--session-id=" + uuid + "\"]\n"
	specs, err := ParseCustom(src, "/home/x")
	if err != nil || len(specs) != 1 {
		t.Fatalf("specs=%d err=%v, want the entry loaded", len(specs), err)
	}
}

// A 32-character lower+digit name is refused again (customNameRe allows 32, the
// secret rule for a name refuses it). A 31-character one loads. A key-shaped
// arg still skips the entry.
func TestCustomAgentNameLengthAndKeyArgs(t *testing.T) {
	entry := func(name, arg string) string {
		return "[[agent]]\nname = \"" + name + "\"\nbinary = \"mybot\"\nargs = [\"" + arg + "\"]\n"
	}
	if specs, _ := ParseCustom(entry("abcdefghijklmnopqrstuvwxyz01234", "-v"), "/home/x"); len(specs) != 1 {
		t.Errorf("31-character name: %d specs, want 1", len(specs))
	}
	if specs, _ := ParseCustom(entry("abcdefghijklmnopqrstuvwxyz012345", "-v"), "/home/x"); len(specs) != 0 {
		t.Errorf("32-character lower+digit name: %d specs, want the entry skipped", len(specs))
	}
	key := "sk-ant-api03-FAKEFAKEFAKEFAKEFAKE1234"
	if specs, _ := ParseCustom(entry("mybot", key), "/home/x"); len(specs) != 0 {
		t.Errorf("key-shaped arg: %d specs, want the entry skipped", len(specs))
	}
	if specs, _ := ParseCustom(entry("mybot", strings.Repeat("aB1f", 10)), "/home/x"); len(specs) != 0 {
		t.Errorf("40-char mixed arg: %d specs, want the entry skipped", len(specs))
	}
}
