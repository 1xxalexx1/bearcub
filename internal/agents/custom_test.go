package agents

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseCustomValidEntry(t *testing.T) {
	src := `
[[agent]]
name = "aider"
binary = "aider"
args = ["--no-auto-commits"]
resume_args = ["--restore-chat-history"]
version_args = ["--version"]
`
	specs, err := ParseCustom(src, "/home/u")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []Spec{{
		Name: "aider", Binary: "aider", Custom: true,
		Args:        []string{"--no-auto-commits"},
		ResumeArgs:  []string{"--restore-chat-history"},
		VersionArgs: []string{"--version"},
	}}
	if !reflect.DeepEqual(specs, want) {
		t.Fatalf("got %+v, want %+v", specs, want)
	}
}

func TestParseCustomNoTablesIsEmpty(t *testing.T) {
	specs, err := ParseCustom("[prefix_unused]\nx = 1\n", "/home/u")
	if specs != nil || err != nil {
		t.Fatalf("got %v, %v; want nothing", specs, err)
	}
}

func TestParseCustomVersionArgsAbsentMeansNoProbe(t *testing.T) {
	specs, err := ParseCustom("[[agent]]\nname = \"a\"\nbinary = \"a\"\n", "/home/u")
	if err != nil || len(specs) != 1 {
		t.Fatalf("got %v, %v", specs, err)
	}
	if specs[0].VersionArgs != nil {
		t.Fatalf("absent version_args must stay nil (no probe), got %#v", specs[0].VersionArgs)
	}
	specs, err = ParseCustom("[[agent]]\nname = \"a\"\nbinary = \"a\"\nversion_args = []\n", "/home/u")
	if err != nil || len(specs) != 1 || specs[0].VersionArgs == nil {
		t.Fatalf("version_args = [] must probe with no args; got %+v, %v", specs, err)
	}
}

func TestParseCustomInvalidEntriesSkippedWithOneNotice(t *testing.T) {
	src := `
[[agent]]
name = "claude"
binary = "claude"

[[agent]]
name = "Bad"
binary = "x"

[[agent]]
name = "-lead"
binary = "x"

[[agent]]
name = "ok"
binary = "ok"

[[agent]]
name = "ok"
binary = "ok2"

[[agent]]
name = "nobin"

[[agent]]
name = "rel"
binary = "bin/rel"

[[agent]]
name = "badargs"
binary = "x"
args = [1]
`
	specs, err := ParseCustom(src, "/home/u")
	if len(specs) != 1 || specs[0].Name != "ok" || specs[0].Binary != "ok" {
		t.Fatalf("only the first valid entry should load, got %+v", specs)
	}
	if err == nil {
		t.Fatal("want one combined notice")
	}
	msg := err.Error()
	for _, want := range []string{
		`"claude" is a built-in agent`,
		`#2: name must be`,
		`#3: name must be`,
		`already used`,
		`binary is required`,
		`binary must be a name on PATH or an absolute path`,
		`args must be an array of strings`,
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("notice %q does not contain %q", msg, want)
		}
	}
	if strings.Count(msg, "; ") < 6 {
		t.Errorf("problems should be joined in one notice: %q", msg)
	}
}

func TestParseCustomLimitOnEntries(t *testing.T) {
	var b strings.Builder
	for i := 0; i < MaxCustom+1; i++ {
		b.WriteString("[[agent]]\n")
		b.WriteString("name = \"a" + string(rune('a'+i)) + "\"\n")
		b.WriteString("binary = \"x\"\n")
	}
	specs, err := ParseCustom(b.String(), "/home/u")
	if len(specs) != MaxCustom {
		t.Fatalf("loaded %d entries, want %d", len(specs), MaxCustom)
	}
	if err == nil || !strings.Contains(err.Error(), "at most 16 entries") {
		t.Fatalf("want a notice about the limit, got %v", err)
	}
}

func TestParseCustomArgLimits(t *testing.T) {
	many := strings.TrimSuffix(strings.Repeat(`"x",`, maxCustomItems+1), ",")
	long := strings.Repeat("y", maxCustomItemBytes+1)
	cases := map[string]string{
		"too many items": `args = [` + many + `]`,
		"too long item":  `args = ["` + long + `"]`,
		"NUL byte":       "args = [\"a\\u0000b\"]",
		"not an array":   `args = "--x"`,
		"not strings":    `args = ["a", true]`,
	}
	for name, line := range cases {
		t.Run(name, func(t *testing.T) {
			src := "[[agent]]\nname = \"a\"\nbinary = \"x\"\n" + line + "\n"
			specs, err := ParseCustom(src, "/home/u")
			if len(specs) != 0 {
				t.Fatalf("entry with %s must be skipped, got %+v", name, specs)
			}
			if err == nil || !strings.Contains(err.Error(), "skipped") {
				t.Fatalf("want a skip notice, got %v", err)
			}
			if strings.Contains(err.Error(), "yyyy") || strings.Contains(err.Error(), "xxxx") {
				t.Fatalf("notice echoes a value from the file: %v", err)
			}
		})
	}
	// Exactly at the limits is fine.
	atMax := strings.TrimSuffix(strings.Repeat(`"x",`, maxCustomItems), ",")
	specs, err := ParseCustom("[[agent]]\nname = \"a\"\nbinary = \"x\"\nargs = ["+atMax+"]\n", "/home/u")
	if err != nil || len(specs) != 1 || len(specs[0].Args) != maxCustomItems {
		t.Fatalf("32 items must load: %v, %v", specs, err)
	}
}

func TestParseCustomEnvFieldIgnoredWithNotice(t *testing.T) {
	src := `
[[agent]]
name = "aider"
binary = "aider"
env = { OPENAI_API_KEY = "sk-not-here" }
api_key = "sk-also-not-here"
`
	specs, err := ParseCustom(src, "/home/u")
	if len(specs) != 1 || specs[0].Name != "aider" {
		t.Fatalf("the entry must still load without the env field, got %+v", specs)
	}
	if err == nil {
		t.Fatal("want a notice about env")
	}
	msg := err.Error()
	if !strings.Contains(msg, "presets.toml") || !strings.Contains(msg, `"env"`) {
		t.Fatalf("notice should say keys belong in presets.toml: %q", msg)
	}
	if strings.Contains(msg, "sk-not-here") || strings.Contains(msg, "OPENAI_API_KEY") {
		t.Fatalf("notice echoes a value or key name from the file: %q", msg)
	}
}

func TestParseCustomUnknownFieldDoesNotEchoItsName(t *testing.T) {
	specs, err := ParseCustom("[[agent]]\nname = \"a\"\nbinary = \"x\"\nsk-pasted-secret = 1\n", "/home/u")
	if len(specs) != 1 {
		t.Fatalf("entry must load, got %v", specs)
	}
	if err == nil || strings.Contains(err.Error(), "sk-pasted-secret") {
		t.Fatalf("notice must not echo the unknown key: %v", err)
	}
}

func TestParseCustomHomeExpansion(t *testing.T) {
	src := "[[agent]]\nname = \"a\"\nbinary = \"~/bin/aider\"\n"
	specs, err := ParseCustom(src, "/home/u")
	if err != nil || len(specs) != 1 || specs[0].Binary != "/home/u/bin/aider" {
		t.Fatalf("~/ must expand to home: %+v, %v", specs, err)
	}
	// Only a leading "~/" is expanded: "~user/x" is not a name on PATH nor absolute.
	specs, err = ParseCustom("[[agent]]\nname = \"a\"\nbinary = \"~user/x\"\n", "/home/u")
	if len(specs) != 0 || err == nil {
		t.Fatalf("~user/x must be skipped: %+v, %v", specs, err)
	}
	// No expansion without a home directory.
	specs, err = ParseCustom(src, "")
	if len(specs) != 0 || err == nil {
		t.Fatalf("~/ without a home must be skipped: %+v, %v", specs, err)
	}
}

func TestParseCustomInvalidTOML(t *testing.T) {
	specs, err := ParseCustom("[[agent\nname = ", "/home/u")
	if specs != nil || err == nil {
		t.Fatalf("got %v, %v", specs, err)
	}
	if strings.Contains(err.Error(), "name") {
		t.Fatalf("syntax error must not echo the file: %v", err)
	}
}

func TestLoadCustomMissingFileIsNoEntries(t *testing.T) {
	specs, err := LoadCustom(filepath.Join(t.TempDir(), "config.toml"), "/home/u")
	if specs != nil || err != nil {
		t.Fatalf("got %v, %v", specs, err)
	}
}

func TestNewDetectorAddsCustomSpecsAfterRegistry(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "bearcub"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "[[agent]]\nname = \"aider\"\nbinary = \"/opt/aider\"\n[[agent]]\nname = \"claude\"\nbinary = \"x\"\n"
	if err := os.WriteFile(filepath.Join(dir, "bearcub", "config.toml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	d := NewDetector()
	if len(d.Specs) != len(Registry)+1 {
		t.Fatalf("specs = %d, want registry plus one custom", len(d.Specs))
	}
	last := d.Specs[len(d.Specs)-1]
	if last.Name != "aider" || !last.Custom || last.Binary != "/opt/aider" {
		t.Fatalf("custom spec = %+v", last)
	}
	if d.ConfigError() == nil || !strings.Contains(d.ConfigError().Error(), "built-in") {
		t.Fatalf("config error = %v, want the clash notice", d.ConfigError())
	}
	// The registry itself is not changed by adding entries.
	for _, s := range Registry {
		if s.Custom {
			t.Fatal("registry must not gain custom entries")
		}
	}
}

func TestCustomDetectionCarriesArgsAndSkipsProbeWhenAbsent(t *testing.T) {
	specs, err := ParseCustom(`
[[agent]]
name = "aider"
binary = "aider"
args = ["--no-auto-commits"]
resume_args = ["--restore-chat-history"]
`, "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	probed := false
	d := Detector{
		Specs:    specs,
		Timeout:  DefaultTimeout,
		LookPath: fakeLookPath(map[string]string{"aider": "/fake/bin/aider"}),
		Run: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			probed = true
			return nil, nil
		},
	}
	a := byName(t, d.Detect(context.Background()), "aider")
	if probed {
		t.Fatal("no version_args means no version call")
	}
	if !a.Found || a.Path != "/fake/bin/aider" || a.Version != "-" {
		t.Fatalf("detected %+v", a)
	}
	if !reflect.DeepEqual(a.Args, []string{"--no-auto-commits"}) || !reflect.DeepEqual(a.ResumeArgs, []string{"--restore-chat-history"}) {
		t.Fatalf("args not carried: %+v", a)
	}
}

// A [[agent]] named like a built-in is skipped, and the notice says to rename it.
func TestBuiltinClashNoticeSaysToRename(t *testing.T) {
	_, err := ParseCustom("[[agent]]\nname = \"claude\"\nbinary = \"claude\"\n", "/home/u")
	if err == nil || !strings.Contains(err.Error(), `"claude" is a built-in agent, so this entry is skipped; rename it`) {
		t.Fatalf("notice = %v, want the rename suggestion", err)
	}
}
