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
		Harnesses: func(context.Context) Harnesses {
			return testHarnesses(known, missing)
		},
		Now: nil,
	}
	return env, &out, &errb
}

// allKnown lists every built-in name as known.
func allKnown() map[string]bool {
	known := map[string]bool{}
	for _, s := range agents.Registry {
		known[s.Name] = true
	}
	return known
}

// testHarnesses builds a Harnesses whose commands are the plain agent names.
func testHarnesses(known, missing map[string]bool) Harnesses {
	h := Harnesses{Known: known, Missing: missing, Command: map[string]Command{}, Family: map[string]string{}}
	for name := range known {
		h.Command[name] = Command{Binary: name}
		h.Family[name] = name
	}
	return h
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
	h := DetectHarnesses(context.Background())
	for _, s := range agents.Registry {
		if !h.Known[s.Name] {
			t.Errorf("known lacks registry name %q", s.Name)
		}
		if _, ok := h.Command[s.Name]; !ok {
			t.Errorf("command lacks registry name %q", s.Name)
		}
		if h.Family[s.Name] != s.Name {
			t.Errorf("family of %q = %q", s.Name, h.Family[s.Name])
		}
	}
}

// fakeAgentScript is a fake coding-agent CLI: it logs the call, writes the
// findings file its prompt names, and exits with FAKE_EXIT (default 0).
const fakeAgentScript = `#!/bin/bash
# One line per call: the agent name and every flag argument (the prompt, the
# last argument, is left out so the log stays one line).
echo "$(basename "$0") ${*:1:$(($#-1))}" >> "$FAKE_LOG"
prompt="${!#}"
out=$(printf '%s' "$prompt" | sed -n '/Markdown to:/,+2p' | sed -n 's/^  //p' | head -1)
if [ -n "$out" ]; then printf 'findings\n' > "$out"; fi
exit ${FAKE_EXIT:-0}
`

// fakeAgents writes one fake agent script per name into dir and returns dir.
func fakeAgents(t *testing.T, dir string, names ...string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(fakeAgentScript), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// pathEnv is an Env whose harnesses are the fake agents on PATH.
func pathEnv(t *testing.T, repo, binDir string, names ...string) (Env, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	known := map[string]bool{}
	command := map[string]Command{}
	family := map[string]string{}
	for _, n := range names {
		known[n] = true
		command[n] = Command{Binary: n}
		family[n] = n
	}
	// A harness that resolves outside binDir would run a real CLI: refuse
	// that before anything starts.
	for _, n := range names {
		p, err := exec.LookPath(n)
		if err != nil || !strings.HasPrefix(p, binDir) {
			t.Fatalf("harness %q resolves to %q, not the fake bin dir %s", n, p, binDir)
		}
	}
	var out, errb bytes.Buffer
	home := t.TempDir()
	return Env{
		Stdout:   &out,
		Stderr:   &errb,
		Cwd:      repo,
		UserPath: filepath.Join(home, "conductor.toml"),
		Git:      RealGit{},
		Harnesses: func(context.Context) Harnesses {
			return Harnesses{Known: known, Command: command, Family: family}
		},
	}, &out, &errb
}

func TestRunCommandWithFakeAgentsOnPath(t *testing.T) {
	repo := newRepo(t)
	specDir := filepath.Join(repo, "specs", "widget")
	if err := os.MkdirAll(specDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(specDir, "spec.md"), []byte("# Widget\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runGit(repo, "add", "."); err != nil {
		t.Fatalf("git add: %v %s", err, out)
	}
	if out, err := runGit(repo, "commit", "-q", "-m", "spec"); err != nil {
		t.Fatalf("git commit: %v %s", err, out)
	}
	binDir := filepath.Join(t.TempDir(), "bin")
	fakeAgents(t, binDir, "claude", "vibe", "codex")
	env, out, errb := pathEnv(t, repo, binDir, "claude", "vibe", "codex")
	if err := os.WriteFile(env.UserPath, []byte(conductorCfgTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(t.TempDir(), "calls.log")
	t.Setenv("FAKE_LOG", logFile)

	code := Run(context.Background(), []string{"run", "widget"}, env)
	if code != 0 {
		t.Fatalf("run exit = %d, stderr: %s", code, errb.String())
	}
	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("no fake agent ran: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 4 { // primary, reviewer, 2 panel
		t.Fatalf("fake agents called %d times, want 4:\n%s", len(lines), data)
	}
	// The primary ran as claude with the model flag.
	if !strings.HasPrefix(lines[0], "claude --model opus") {
		t.Errorf("primary call = %q", lines[0])
	}
	// Findings and opinions were written by the fakes.
	runs, err := ListRuns(RunsDir(repo))
	if err != nil || len(runs) != 1 {
		t.Fatalf("ListRuns = %+v, %v", runs, err)
	}
	runDir := filepath.Join(RunsDir(repo), runs[0].Name)
	for _, want := range []string{"review.md", "opinions/1-codex.md", "opinions/2-vibe.md", "summary.md", "state.json", "primary.log"} {
		if _, err := os.Stat(filepath.Join(runDir, filepath.FromSlash(want))); err != nil {
			t.Errorf("%s missing: %v", want, err)
		}
	}
	// The run worktree and branch exist.
	if _, err := os.Stat(WorktreeDir(repo, "widget")); err != nil {
		t.Errorf("worktree missing: %v", err)
	}
	if o, err := runGit(repo, "rev-parse", "--verify", "refs/heads/conductor/widget"); err != nil {
		t.Errorf("branch missing: %v %s", err, o)
	}
	// status lists it.
	out.Reset()
	code = Run(context.Background(), []string{"status"}, env)
	if code != 0 {
		t.Fatalf("status exit = %d", code)
	}
	if !strings.Contains(out.String(), "done") || !strings.Contains(out.String(), "conductor/widget") {
		t.Errorf("status output = %q", out.String())
	}
}

func TestRunCommandFallbackWithFakeAgentsOnPath(t *testing.T) {
	repo := newRepo(t)
	specDir := filepath.Join(repo, "specs", "widget")
	if err := os.MkdirAll(specDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(specDir, "spec.md"), []byte("# Widget\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if o, err := runGit(repo, "add", "."); err != nil {
		t.Fatalf("git add: %v %s", err, o)
	}
	if o, err := runGit(repo, "commit", "-q", "-m", "spec"); err != nil {
		t.Fatalf("git commit: %v %s", err, o)
	}
	// claude always fails, vibe succeeds: the primary must fall back.
	binDir := filepath.Join(t.TempDir(), "bin")
	fakeAgents(t, binDir, "vibe")
	if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env, _, errb := pathEnv(t, repo, binDir, "claude", "vibe")
	cfgTOML := `
[roles.primary]
entries = [ { harness = "claude" }, { harness = "vibe" } ]

[roles.reviewer]
entries = [ { harness = "vibe" } ]
`
	if err := os.WriteFile(env.UserPath, []byte(cfgTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	code := Run(context.Background(), []string{"run", "widget"}, env)
	if code != 0 {
		t.Fatalf("run exit = %d, stderr: %s", code, errb.String())
	}
	runs, _ := ListRuns(RunsDir(repo))
	if len(runs) != 1 {
		t.Fatalf("runs = %+v", runs)
	}
	if runs[0].Primary != "vibe" {
		t.Errorf("primary harness = %q, want the vibe fallback", runs[0].Primary)
	}
	runDir := filepath.Join(RunsDir(repo), runs[0].Name)
	if _, err := os.Stat(filepath.Join(runDir, "primary-1-claude.log")); err != nil {
		t.Errorf("failed attempt log missing: %v", err)
	}
}

func TestRunCommandDryRun(t *testing.T) {
	repo := newRepo(t)
	binDir := filepath.Join(t.TempDir(), "bin")
	fakeAgents(t, binDir, "claude")
	env, out, errb := pathEnv(t, repo, binDir, "claude")
	if err := os.MkdirAll(filepath.Join(repo, "specs", "widget"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "specs", "widget", "spec.md"), []byte("# Widget\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.UserPath, []byte("[roles.primary]\nentries = [{ harness = \"claude\" }]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code := Run(context.Background(), []string{"run", "widget", "--dry-run"}, env)
	if code != 0 {
		t.Fatalf("run --dry-run exit = %d, stderr: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "conductor plan: widget") {
		t.Errorf("dry-run output = %q", out.String())
	}
	if _, err := os.Stat(filepath.Join(repo, ".bearcub")); !os.IsNotExist(err) {
		t.Error("run --dry-run must create nothing")
	}
}

func TestRunCommandDirtyRepoRefused(t *testing.T) {
	repo := newRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(t.TempDir(), "bin")
	fakeAgents(t, binDir, "claude")
	env, _, errb := pathEnv(t, repo, binDir, "claude")
	if err := os.MkdirAll(filepath.Join(repo, "specs", "widget"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "specs", "widget", "spec.md"), []byte("# Widget\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.UserPath, []byte("[roles.primary]\nentries = [{ harness = \"claude\" }]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code := Run(context.Background(), []string{"run", "widget"}, env)
	if code != exitError {
		t.Errorf("run exit = %d, want 1", code)
	}
	if !strings.Contains(errb.String(), "dirty") {
		t.Errorf("stderr = %q", errb.String())
	}
}
