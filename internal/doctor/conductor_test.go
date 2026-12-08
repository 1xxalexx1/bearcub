//go:build unix

package doctor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/1xxalexx1/bearcub/internal/agents"
)

// conductorEnv is an Env with only what the conductor checks read: the two
// config files on disk, a detector whose specs are found per the found map.
func conductorEnv(t *testing.T, userTOML, projectTOML string, found map[string]bool) Env {
	t.Helper()
	dir := t.TempDir()
	userPath := filepath.Join(dir, "conductor.toml")
	projectPath := filepath.Join(dir, "project", "conductor.toml")
	if userTOML != "" {
		if err := os.WriteFile(userPath, []byte(userTOML), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if projectTOML != "" {
		if err := os.MkdirAll(filepath.Dir(projectPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(projectPath, []byte(projectTOML), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := Env{
		Detector: agents.Detector{
			Specs: []agents.Spec{
				{Name: "claude", Binary: "claude", VersionArgs: []string{"--version"}},
				{Name: "codex", Binary: "codex", VersionArgs: []string{"--version"}},
				{Name: "vibe", Binary: "vibe", VersionArgs: []string{"--version"}},
				{Name: "ghost", Binary: "ghost", VersionArgs: []string{"--version"}},
				{Name: "mycustom", Binary: "mycustom", VersionArgs: []string{"--version"}},
			},
			Timeout: time.Second,
		},
		Paths: Paths{
			ConductorUser:    userPath,
			ConductorProject: projectPath,
		},
	}
	env.LookPath = func(file string) (string, error) {
		if found[file] {
			return "/usr/bin/" + file, nil
		}
		return "", os.ErrNotExist
	}
	env.Detector.LookPath = env.LookPath
	env.Detector.Run = func(context.Context, string, ...string) ([]byte, error) {
		return []byte("1.0\n"), nil
	}
	env.Stat = os.Stat
	env.ReadFile = func(name string) ([]byte, error) { return os.ReadFile(name) }
	return env
}

// findCheck returns the check with that name, or nil.
func findCheck(checks []Check, name string) *Check {
	for i := range checks {
		if checks[i].Name == name {
			return &checks[i]
		}
	}
	return nil
}

func TestConductorChecksNotConfigured(t *testing.T) {
	env := conductorEnv(t, "", "", map[string]bool{"claude": true})
	checks := conductorChecks(context.Background(), env)
	if len(checks) != 1 || checks[0].Status != Info {
		t.Fatalf("checks = %+v, want one info row", checks)
	}
	if !strings.Contains(checks[0].Detail, "no roles configured") {
		t.Errorf("detail = %q", checks[0].Detail)
	}
}

func TestConductorChecksHealthy(t *testing.T) {
	env := conductorEnv(t, `
[roles.primary]
entries = [ { harness = "claude", model = "opus" } ]
`, "", map[string]bool{"claude": true, "codex": true, "vibe": true, "ghost": false})
	checks := conductorChecks(context.Background(), env)
	if c := findCheck(checks, "config"); c == nil || c.Status != OK {
		t.Fatalf("config check = %+v", findCheck(checks, "config"))
	}
	if c := findCheck(checks, "harnesses"); c == nil || c.Status != OK || c.Detail != "1 distinct harnesses, all installed" {
		t.Errorf("harnesses check = %+v", findCheck(checks, "harnesses"))
	}
	if bad := findCheck(checks, "harness claude"); bad != nil {
		t.Errorf("an installed harness should have no problem row: %+v", bad)
	}
}

func TestConductorChecksUnknownHarness(t *testing.T) {
	// "ghost" is a detector spec, so it is known; "mystery" is neither.
	env := conductorEnv(t, `
[roles.primary]
entries = [ { harness = "mystery" } ]
`, "", map[string]bool{"claude": true})
	checks := conductorChecks(context.Background(), env)
	c := findCheck(checks, "harness mystery")
	if c == nil || c.Status != Fail {
		t.Fatalf("unknown harness check = %+v", c)
	}
	if c.Hint == "" {
		t.Error("the check should carry a fix hint")
	}
	// No OK harnesses row when a harness is unknown.
	if ok := findCheck(checks, "harnesses"); ok != nil {
		t.Errorf("no all-installed row should appear: %+v", ok)
	}
}

func TestConductorChecksMissingBinary(t *testing.T) {
	// "ghost" is a known name (a detector spec) whose binary is missing.
	env := conductorEnv(t, `
[roles.primary]
entries = [ { harness = "ghost" } ]
`, "", map[string]bool{"ghost": false})
	checks := conductorChecks(context.Background(), env)
	c := findCheck(checks, "harness ghost")
	if c == nil || c.Status != Warn {
		t.Fatalf("missing binary check = %+v", c)
	}
	if !strings.Contains(c.Detail, "not installed") {
		t.Errorf("detail = %q", c.Detail)
	}
}

func TestConductorChecksNoModelFlag(t *testing.T) {
	// A harness with a one-shot adapter but no model flag, used with a model.
	env := conductorEnv(t, `
[roles.primary]
entries = [ { harness = "mycustom", model = "big" } ]

[adapters.mycustom]
oneshot_args = ["run", "{prompt}"]
`, "", map[string]bool{"claude": true, "mycustom": true})
	checks := conductorChecks(context.Background(), env)
	c := findCheck(checks, "harness mycustom")
	if c == nil || c.Status != Warn {
		t.Fatalf("no-model check = %+v", c)
	}
	if !strings.Contains(c.Detail, `model "big" is ignored`) {
		t.Errorf("detail = %q", c.Detail)
	}
}

func TestConductorChecksNoOneShot(t *testing.T) {
	// A harness with no adapter at all: the run refuses it, so a warning.
	env := conductorEnv(t, `
[roles.primary]
entries = [ { harness = "mycustom" } ]
`, "", map[string]bool{"claude": true, "mycustom": true})
	checks := conductorChecks(context.Background(), env)
	c := findCheck(checks, "harness mycustom")
	if c == nil || c.Status != Warn || !strings.Contains(c.Detail, "no one-shot mode known") {
		t.Fatalf("no-oneshot check = %+v", c)
	}
}

func TestConductorChecksParseError(t *testing.T) {
	env := conductorEnv(t, "bogus = 1\n", "", map[string]bool{"claude": true})
	checks := conductorChecks(context.Background(), env)
	if len(checks) != 1 || checks[0].Status != Fail {
		t.Fatalf("checks = %+v, want one fail row", checks)
	}
	if !strings.Contains(checks[0].Detail, `unknown key "bogus"`) {
		t.Errorf("detail = %q", checks[0].Detail)
	}
}

func TestConductorChecksProjectMerge(t *testing.T) {
	// The project file replaces the primary entries; the merged result is
	// what the checks read.
	env := conductorEnv(t, `
[roles.primary]
entries = [ { harness = "claude" } ]
`, `
[roles.primary]
entries = [ { harness = "codex" } ]
`, map[string]bool{"claude": true, "codex": false})
	checks := conductorChecks(context.Background(), env)
	if c := findCheck(checks, "harness codex"); c == nil {
		t.Fatalf("the project entry should be checked: %+v", checks)
	}
	if c := findCheck(checks, "harness claude"); c != nil {
		t.Errorf("the replaced user entry should not be checked: %+v", c)
	}
}

func TestConductorChecksRunIncludesGroup(t *testing.T) {
	// Run wires the checks in, with the conductor group after config.
	env := conductorEnv(t, `
[roles.primary]
entries = [ { harness = "claude", model = "opus" } ]
`, "", map[string]bool{"claude": true})
	env.Getenv = func(string) string { return "" }
	env.KeyringGet = func(string, string) (string, error) { return "", keyring.ErrNotFound }
	rep := Run(context.Background(), env)
	var groups []string
	for _, c := range rep.Checks {
		if len(groups) == 0 || groups[len(groups)-1] != c.Group {
			groups = append(groups, c.Group)
		}
	}
	found := false
	for _, g := range groups {
		if g == "conductor" {
			found = true
		}
	}
	if !found {
		t.Errorf("Run groups = %q", groups)
	}
	// A healthy conductor config contributes no failing row of its own.
	for _, c := range rep.Checks {
		if c.Group == "conductor" && c.Status == Fail {
			t.Errorf("conductor check failed: %+v", c)
		}
	}
}
