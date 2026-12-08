package conductor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/safefile"
)

// exampleTOML is the spec's example configuration, with concrete model values.
const exampleTOML = `
specs_dir = "specs"
max_parallel = 0

[roles.primary]
entries = [
  { harness = "claude", model = "opus", thinking = "high" },
  { harness = "codex",  model = "gpt-5", thinking = "medium" },
]

[roles.reviewer]
entries = [ { harness = "claude", model = "opus", thinking = "high" } ]
panel   = [ { harness = "codex", model = "gpt-5" }, { harness = "vibe", model = "mistral-large" } ]

[roles.subagent]
entries = [ { harness = "vibe", model = "mistral-large" } ]
`

func TestParseExample(t *testing.T) {
	cfg, err := Parse(exampleTOML)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SpecsDir != "specs" || !cfg.specsDirSet {
		t.Errorf("SpecsDir = %q set=%v, want specs true", cfg.SpecsDir, cfg.specsDirSet)
	}
	if cfg.MaxParallel != 0 || !cfg.maxParallelSet {
		t.Errorf("MaxParallel = %d set=%v, want 0 true", cfg.MaxParallel, cfg.maxParallelSet)
	}
	primary := cfg.Roles[RolePrimary]
	if len(primary.Entries) != 2 {
		t.Fatalf("primary entries = %d, want 2", len(primary.Entries))
	}
	want := Entry{Harness: "claude", Model: "opus", Thinking: "high"}
	if primary.Entries[0] != want {
		t.Errorf("primary[0] = %+v, want %+v", primary.Entries[0], want)
	}
	reviewer := cfg.Roles[RoleReviewer]
	if len(reviewer.Panel) != 2 || reviewer.Panel[1].Harness != "vibe" {
		t.Errorf("reviewer panel = %+v, want 2 entries ending with vibe", reviewer.Panel)
	}
	if !cfg.Role(RoleSubagent).Enabled() {
		t.Error("subagent should be enabled")
	}
	if cfg.Role(RolePrimary).Panel != nil {
		t.Error("primary panel should be absent")
	}
}

func TestParseDefaults(t *testing.T) {
	cfg, err := Parse("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.specsDirSet || cfg.maxParallelSet {
		t.Error("empty file should set nothing")
	}
	e := cfg.Effective()
	if e.SpecsDir != DefaultSpecsDir {
		t.Errorf("Effective SpecsDir = %q, want %q", e.SpecsDir, DefaultSpecsDir)
	}
	if e.Role(RolePrimary).Enabled() {
		t.Error("no role should be enabled")
	}
}

func TestParseErrors(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"unknown top key", `unknown = 1`, `unknown key "unknown"`},
		{"unknown role", "[roles.tester]\nentries = []", `unknown role "tester"`},
		{"unknown role key", "[roles.primary]\nunknown = 1", `unknown key "unknown" in [roles.primary]`},
		{"unknown entry key", "[roles.primary]\nentries = [{ harness = \"claude\", turbo = true }]", `unknown key "turbo"`},
		{"missing harness", "[roles.primary]\nentries = [{ model = \"opus\" }]", "harness is required"},
		{"bad harness", "[roles.primary]\nentries = [{ harness = \"not a name\" }]", "harness must be an agent name"},
		{"absolute specs_dir", "specs_dir = \"/etc\"", "relative to the project root"},
		{"dotdot specs_dir", "specs_dir = \"../specs\"", "must not contain .."},
		{"bad max_parallel", "max_parallel = -1", "max_parallel must be a whole number"},
		{"string max_parallel", "max_parallel = \"2\"", "max_parallel must be a whole number"},
		{"secret model", "[roles.primary]\nentries = [{ harness = \"claude\", model = \"sk-ant-1234567890abcdef\" }]", "looks like a credential"},
		{"control model", "[roles.primary]\nentries = [{ harness = \"claude\", model = \"a\\u001bb\" }]", "one line of plain text"},
		{"secret harness", "[roles.primary]\nentries = [{ harness = \"ghp_1234567890abcdef1234\" }]", "looks like a secret"},
		{"entries not array", "[roles.primary]\nentries = \"no\"", "must be an array of inline tables"},
		{"too many entries", "[roles.primary]\nentries = [" + strings.Repeat(`{ harness = "claude" },`, MaxEntries+1) + "]", "more than"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse(c.src)
			if err == nil {
				t.Fatalf("Parse(%q) = no error, want one mentioning %q", c.src, c.want)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("Parse error = %q, want it to mention %q", err, c.want)
			}
		})
	}
}

func TestParseAdaptersOverride(t *testing.T) {
	src := `
[adapters.mycustom]
model_args = ["--m", "{model}"]
oneshot_args = ["run", "{prompt}"]
env = ["MYCUST_MODEL={model}"]
note = "custom harness"
`
	cfg, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	a := cfg.Adapters["mycustom"]
	if len(a.ModelArgs) != 2 || a.ModelArgs[1] != "{model}" {
		t.Errorf("model_args = %v", a.ModelArgs)
	}
	if len(a.OneShotArgs) != 2 || a.OneShotArgs[0] != "run" {
		t.Errorf("oneshot_args = %v", a.OneShotArgs)
	}
	if len(a.Env) != 1 || a.Env[0] != "MYCUST_MODEL={model}" {
		t.Errorf("env = %v", a.Env)
	}
	if a.Note != "custom harness" {
		t.Errorf("note = %q", a.Note)
	}
}

func TestParseAdaptersErrors(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"unknown key", "[adapters.x]\nbad = 1", `unknown key "bad" in [adapters.x]`},
		{"no placeholder", "[adapters.x]\nmodel_args = [\"--m\"]", "must contain {model}"},
		{"unknown placeholder", "[adapters.x]\noneshot_args = [\"--p\", \"{ask}\"]", "unknown placeholder {ask}"},
		{"bad env", "[adapters.x]\nenv = [\"NOVALUE\"]\noneshot_args = [\"{prompt}\"]", "must be NAME=value"},
		{"bad env name", "[adapters.x]\nenv = [\"9BAD=1\"]", "must be NAME=value"},
		{"secret arg", "[adapters.x]\noneshot_args = [\"sk-ant-1234567890abcdef\", \"{prompt}\"]", "credential"},
		{"bad name", "[adapters.\"not a name\"]\noneshot_args = [\"{prompt}\"]", "not a valid adapter name"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse(c.src)
			if err == nil {
				t.Fatalf("Parse = no error, want one mentioning %q", c.want)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("Parse error = %q, want mention of %q", err, c.want)
			}
		})
	}
}

func TestMerge(t *testing.T) {
	user := `
specs_dir = "specs"
max_parallel = 2

[roles.primary]
entries = [ { harness = "claude", model = "opus" } ]

[roles.reviewer]
entries = [ { harness = "claude", model = "opus" } ]
panel = [ { harness = "vibe", model = "mistral-large" } ]

[adapters.mycustom]
note = "user note"
model_args = ["--m", "{model}"]
`
	project := `
max_parallel = 0

[roles.primary]
entries = [ { harness = "vibe", model = "mistral-large" } ]

[adapters.mycustom]
oneshot_args = ["run", "{prompt}"]
`
	u, err := Parse(user)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Parse(project)
	if err != nil {
		t.Fatal(err)
	}
	m := Merge(u, p)
	if m.MaxParallel != 0 {
		t.Errorf("MaxParallel = %d, want 0 (project wins)", m.MaxParallel)
	}
	if m.SpecsDir != "specs" || !m.specsDirSet {
		t.Errorf("SpecsDir = %q, want specs (user value kept)", m.SpecsDir)
	}
	primary := m.Roles[RolePrimary]
	if len(primary.Entries) != 1 || primary.Entries[0].Harness != "vibe" {
		t.Errorf("primary entries = %+v, want project's vibe entry", primary.Entries)
	}
	reviewer := m.Roles[RoleReviewer]
	if len(reviewer.Entries) != 1 || reviewer.Panel[0].Harness != "vibe" {
		t.Errorf("reviewer = %+v, want the user's entries and panel kept", reviewer)
	}
	a := m.Adapters["mycustom"]
	if a.Note != "user note" || len(a.ModelArgs) != 2 {
		t.Errorf("adapter = %+v, want the user's note and model_args kept", a)
	}
	if len(a.OneShotArgs) != 2 {
		t.Errorf("adapter oneshot_args = %v, want the project's run/{prompt}", a.OneShotArgs)
	}
}

func TestMergeEmptyProject(t *testing.T) {
	u, err := Parse("[roles.primary]\nentries = [{ harness = \"claude\" }]")
	if err != nil {
		t.Fatal(err)
	}
	m := Merge(u, Config{})
	if !m.Role(RolePrimary).Enabled() {
		t.Error("empty project config should change nothing")
	}
	if m.Adapters != nil && len(m.Adapters) != 0 {
		// mergeRoles/mergeAdapters may return nil or an empty map; entries must survive either way.
		t.Errorf("Adapters = %v, want empty", m.Adapters)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	userPath := filepath.Join(dir, "user.toml")
	projectPath := filepath.Join(dir, "project.toml")
	if err := os.WriteFile(userPath, []byte("max_parallel = 3\n\n[roles.primary]\nentries = [{ harness = \"claude\" }]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projectPath, []byte("[roles.reviewer]\nentries = [{ harness = \"vibe\" }]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(userPath, projectPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxParallel != 3 {
		t.Errorf("MaxParallel = %d, want 3", cfg.MaxParallel)
	}
	if !cfg.Role(RolePrimary).Enabled() || !cfg.Role(RoleReviewer).Enabled() {
		t.Error("both roles should be enabled")
	}

	// A missing file contributes nothing.
	cfg, err = Load(filepath.Join(dir, "missing.toml"), filepath.Join(dir, "missing2.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxParallel != 0 || cfg.specsDirSet || len(cfg.Roles) != 0 {
		t.Errorf("missing files should give defaults, got %+v", cfg)
	}

	// A broken file is an error naming the side.
	if err := os.WriteFile(projectPath, []byte("max_parallel = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Load(userPath, projectPath)
	if err == nil || !strings.Contains(err.Error(), "project config") {
		t.Errorf("Load error = %v, want a project config error", err)
	}
}

func TestValidate(t *testing.T) {
	known := map[string]bool{"claude": true, "vibe": true, "mycustom": true}
	cfg, err := Parse(exampleTOML)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(known); err == nil {
		t.Error("example names codex, which is not in known: want an error")
	}
	known["codex"] = true
	if err := cfg.Validate(known); err != nil {
		t.Errorf("Validate = %v, want nil", err)
	}
	// An empty config validates.
	if err := (Config{}).Validate(known); err != nil {
		t.Errorf("empty config Validate = %v, want nil", err)
	}
}

func TestLoadRefusedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "conductor.toml")
	if err := os.WriteFile(path, make([]byte, safefile.MaxSize+2), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path, "")
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("Load error = %v, want a safefile refusal", err)
	}
}
