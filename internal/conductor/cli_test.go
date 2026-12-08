//go:build unix

package conductor

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/agents"
)

// newRepo creates a git repository with one commit and a clean tree.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-q", "-m", "init")
	return dir
}

// cliEnv is an Env wired to a real repo on disk, with fake harness detection.
func cliEnv(t *testing.T, repo string, known, missing map[string]bool) (Env, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	home := t.TempDir()
	var out, errb bytes.Buffer
	env := Env{
		Stdout:   &out,
		Stderr:   &errb,
		Cwd:      repo,
		UserPath: filepath.Join(home, "conductor.toml"),
		Git:      RealGit{},
		Harnesses: func(context.Context) (map[string]bool, map[string]bool) {
			return known, missing
		},
		Now: nil,
	}
	return env, &out, &errb
}

func allKnown() map[string]bool {
	known := map[string]bool{}
	for _, s := range agents.Registry {
		known[s.Name] = true
	}
	return known
}

func TestRunShowMerged(t *testing.T) {
	repo := newRepo(t)
	env, out, errb := cliEnv(t, repo, allKnown(), nil)
	if err := os.MkdirAll(filepath.Join(repo, ".bearcub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.UserPath, []byte("max_parallel = 2\n\n[roles.primary]\nentries = [{ harness = \"claude\" }]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".bearcub", "conductor.toml"), []byte("max_parallel = 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code := Run(context.Background(), []string{"show"}, env)
	if code != 0 {
		t.Fatalf("show exit = %d, stderr: %s", code, errb.String())
	}
	got := out.String()
	if !strings.Contains(got, "max_parallel = 0") {
		t.Errorf("show should print the merged max_parallel:\n%s", got)
	}
	if !strings.Contains(got, "[roles.primary]") {
		t.Errorf("show should print the user's role:\n%s", got)
	}
}

func TestRunShowInvalidConfig(t *testing.T) {
	repo := newRepo(t)
	env, out, errb := cliEnv(t, repo, map[string]bool{"claude": true}, nil)
	if err := os.WriteFile(env.UserPath, []byte("[roles.primary]\nentries = [{ harness = \"ghost\" }]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code := Run(context.Background(), []string{"show"}, env)
	if code != exitError {
		t.Errorf("show exit = %d, want 1", code)
	}
	if !strings.Contains(errb.String(), "unknown harness") {
		t.Errorf("stderr should name the problem: %s", errb.String())
	}
	if !strings.Contains(out.String(), "[roles.primary]") {
		t.Error("show should still print the config")
	}
}

func TestRunPlan(t *testing.T) {
	repo := newRepo(t)
	env, out, errb := cliEnv(t, repo, allKnown(), map[string]bool{"codex": true})
	if err := os.MkdirAll(filepath.Join(repo, "specs", "widget"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "specs", "widget", "spec.md"), []byte("# Widget\n\nBuild it.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.UserPath, []byte(exampleTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	code := Run(context.Background(), []string{"plan", "widget"}, env)
	if code != 0 {
		t.Fatalf("plan exit = %d, stderr: %s", code, errb.String())
	}
	got := out.String()
	for _, want := range []string{
		"conductor plan: widget",
		"branch:    conductor/widget",
		"worktree:  " + filepath.Join(repo, ".bearcub", "worktrees", "widget"),
		"run dir:   " + filepath.Join(repo, ".bearcub", "runs", "widget-<timestamp>") + "/",
		"\"--model\" \"opus\"",
		"(fallback:",
		"panel:",
		"opinions/1-codex.md",
		"note:   thinking is passed as --effort (claude --help)",
		"harness \"codex\" is not installed",
		"subagent (configured; the runner does not launch it)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("plan output missing %q:\n%s", want, got)
		}
	}
	// A plan creates nothing.
	if _, err := os.Stat(filepath.Join(repo, ".bearcub")); !os.IsNotExist(err) {
		t.Error("plan must not create .bearcub")
	}
}

func TestRunPlanMissingSpec(t *testing.T) {
	repo := newRepo(t)
	env, _, errb := cliEnv(t, repo, allKnown(), nil)
	code := Run(context.Background(), []string{"plan", "ghost"}, env)
	if code != exitError {
		t.Errorf("plan exit = %d, want 1", code)
	}
	if !strings.Contains(errb.String(), "no spec at") {
		t.Errorf("stderr = %q", errb.String())
	}
}

func TestRunPlanSpecPath(t *testing.T) {
	repo := newRepo(t)
	env, out, errb := cliEnv(t, repo, allKnown(), nil)
	if err := os.WriteFile(env.UserPath, []byte("[roles.primary]\nentries = [{ harness = \"claude\" }]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(repo, "oneoff.md")
	if err := os.WriteFile(specPath, []byte("# One off\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code := Run(context.Background(), []string{"plan", specPath}, env)
	if code != 0 {
		t.Fatalf("plan exit = %d, stderr: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "conductor plan: oneoff") {
		t.Errorf("plan output should use the file stem:\n%s", out.String())
	}
}

func TestRunUsage(t *testing.T) {
	repo := newRepo(t)
	env, out, _ := cliEnv(t, repo, allKnown(), nil)
	if code := Run(context.Background(), []string{"help"}, env); code != 0 {
		t.Errorf("help exit = %d", code)
	}
	if !strings.Contains(out.String(), "usage: bearcub conductor") {
		t.Errorf("help output = %q", out.String())
	}
	out.Reset()
	if code := Run(context.Background(), nil, env); code != exitUsage {
		t.Errorf("no args exit = %d, want 2", code)
	}
	if code := Run(context.Background(), []string{"bogus"}, env); code != exitUsage {
		t.Errorf("bogus exit = %d, want 2", code)
	}
}

func TestRunPlanNotARepo(t *testing.T) {
	// Outside a repository the project root falls back to the working
	// directory, so a plan still resolves specs under it.
	dir := t.TempDir()
	env, out, errb := cliEnv(t, dir, allKnown(), nil)
	env.Cwd = dir
	if err := os.MkdirAll(filepath.Join(dir, "specs", "solo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "specs", "solo", "spec.md"), []byte("# Solo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.UserPath, []byte("[roles.primary]\nentries = [{ harness = \"claude\" }]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code := Run(context.Background(), []string{"plan", "solo"}, env)
	if code != 0 {
		t.Fatalf("plan exit = %d, stderr: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), filepath.Join(dir, "specs", "solo", "spec.md")) {
		t.Errorf("plan should resolve the spec under the cwd:\n%s", out.String())
	}
}

func TestRunSetupWritesAndBacksUp(t *testing.T) {
	repo := newRepo(t)
	env, out, errb := cliEnv(t, repo, map[string]bool{"claude": true, "vibe": true}, map[string]bool{"vibe": true})
	env.Stdin = strings.NewReader("claude\nopus\nhigh\nn\n\n\n\n\ny\n")
	code := Run(context.Background(), []string{"setup"}, env)
	if code != 0 {
		t.Fatalf("setup exit = %d, stderr: %s", code, errb.String())
	}
	data, err := os.ReadFile(env.UserPath)
	if err != nil {
		t.Fatalf("setup did not write the user config: %v", err)
	}
	cfg, err := Parse(string(data))
	if err != nil {
		t.Fatalf("written config does not parse: %v\n%s", err, data)
	}
	if cfg.Roles[RolePrimary].Entries[0].Harness != "claude" {
		t.Errorf("primary = %+v", cfg.Roles[RolePrimary].Entries)
	}
	// Only the installed harness was offered.
	if !strings.Contains(out.String(), "Detected agents: claude") {
		t.Errorf("output should list only the installed agent:\n%s", out.String())
	}
	if fi, err := os.Stat(env.UserPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("config file mode = %v, want 0600", fi.Mode())
	}

	// A second, changing run shows a diff, asks, and backs the old file up.
	env.Stdin = strings.NewReader("claude\nsonnet\nhigh\nn\n\n\n\n\ny\n")
	var errb2 bytes.Buffer
	env.Stderr = &errb2
	code = Run(context.Background(), []string{"setup"}, env)
	if code != 0 {
		t.Fatalf("second setup exit = %d, stderr: %s", code, errb2.String())
	}
	bak, err := os.ReadFile(env.UserPath + ".bak")
	if err != nil {
		t.Fatalf("the changing write did not back up: %v", err)
	}
	if !strings.Contains(string(bak), `model = "opus"`) {
		t.Errorf("backup should hold the previous config:\n%s", bak)
	}
	data, _ = os.ReadFile(env.UserPath)
	if !strings.Contains(string(data), `model = "sonnet"`) {
		t.Errorf("new config should hold the new model:\n%s", data)
	}

	// A refused write leaves the file alone.
	env.Stdin = strings.NewReader("claude\nopus\nhigh\nn\n\n\n\n\nn\n")
	code = Run(context.Background(), []string{"setup"}, env)
	if code != 0 {
		t.Fatalf("refused setup exit = %d", code)
	}
	data, _ = os.ReadFile(env.UserPath)
	if !strings.Contains(string(data), `model = "sonnet"`) {
		t.Error("a refused write must not change the file")
	}
}

func TestRunSetupProjectFlag(t *testing.T) {
	repo := newRepo(t)
	env, _, errb := cliEnv(t, repo, map[string]bool{"claude": true}, nil)
	env.Stdin = strings.NewReader("claude\n\n\nn\n\n\n\n\ny\n")
	code := Run(context.Background(), []string{"setup", "--project"}, env)
	if code != 0 {
		t.Fatalf("setup --project exit = %d, stderr: %s", code, errb.String())
	}
	data, err := os.ReadFile(filepath.Join(repo, ".bearcub", "conductor.toml"))
	if err != nil {
		t.Fatalf("setup --project did not write: %v", err)
	}
	if !strings.Contains(string(data), "[roles.primary]") {
		t.Errorf("project config = %s", data)
	}
}

func TestDetectHarnesses(t *testing.T) {
	known, _ := DetectHarnesses(context.Background())
	for _, s := range agents.Registry {
		if !known[s.Name] {
			t.Errorf("known lacks registry name %q", s.Name)
		}
	}
}
