//go:build unix

package conductor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/1xxalexx1/bearcub/internal/resume"
)

// fakeStep scripts one child: what it prints, how it exits, or that it could
// not start at all.
type fakeStep struct {
	out      string
	exit     int
	startErr error
}

// fakeCall is one recorded child start.
type fakeCall struct {
	Bin  string
	Args []string
	Dir  string
}

// fakeStarter is the injected process starter: it never runs a real CLI.
type fakeStarter struct {
	steps []fakeStep
	calls []fakeCall
}

// markerFindings is what both review prompts say before the findings path.
const markerFindings = "Markdown to:\n\n  "

// Run implements Starter. A scripted child that is asked to write findings
// writes them like an agent would: to the path its prompt names.
func (f *fakeStarter) Run(ctx context.Context, bin string, args, extraEnv []string, dir string, log io.Writer) (int, error) {
	i := len(f.calls)
	step := fakeStep{}
	if i < len(f.steps) {
		step = f.steps[i]
	}
	f.calls = append(f.calls, fakeCall{Bin: bin, Args: args, Dir: dir})
	fmt.Fprint(log, step.out)
	if step.startErr != nil {
		return -1, step.startErr
	}
	if step.exit == 0 {
		// A child that succeeds delivers its findings.
		for _, a := range args {
			writePromptedFile(a, dir)
		}
	}
	return step.exit, nil
}

// writePromptedFile writes the findings file an agent prompt names, so the
// runner's collection has something to collect.
func writePromptedFile(arg, dir string) {
	i := strings.Index(arg, markerFindings)
	if i < 0 {
		return
	}
	rest := arg[i+len(markerFindings):]
	if j := strings.IndexByte(rest, '\n'); j > 0 {
		path := rest[:j]
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		_ = os.WriteFile(path, []byte("findings\n"), 0o600)
	}
}

// runnerFixture is a repo with a spec and a runner wired to fakes.
type runnerFixture struct {
	repo   string
	spec   Spec
	start  *fakeStarter
	runner Runner
	cfg    Config
	h      Harnesses
}

// conductorCfg is a full configuration: claude primary with a vibe fallback,
// claude reviewer, panel of codex and vibe.
const conductorCfgTOML = `
[roles.primary]
entries = [ { harness = "claude", model = "opus", thinking = "high" }, { harness = "vibe", model = "mistral-large" } ]

[roles.reviewer]
entries = [ { harness = "claude", model = "opus" } ]
panel   = [ { harness = "codex", model = "gpt-5" }, { harness = "vibe", model = "mistral-large" } ]

[roles.subagent]
entries = [ { harness = "vibe", model = "mistral-large" } ]
`

func newFixture(t *testing.T, cfgTOML string) *runnerFixture {
	t.Helper()
	repo := newRepo(t)
	if err := os.MkdirAll(filepath.Join(repo, "specs", "widget"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "specs", "widget", "spec.md"), []byte("# Widget\n\nBuild it.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The spec is committed: a run refuses a dirty repo.
	if out, err := runGit(repo, "add", "."); err != nil {
		t.Fatalf("git add: %v %s", err, out)
	}
	if out, err := runGit(repo, "commit", "-q", "-m", "spec"); err != nil {
		t.Fatalf("git commit: %v %s", err, out)
	}
	cfg, err := Parse(cfgTOML)
	if err != nil {
		t.Fatal(err)
	}
	f := &runnerFixture{
		repo: repo,
		spec: Spec{Name: "widget", Path: filepath.Join(repo, "specs", "widget", "spec.md")},
		cfg:  cfg,
		h:    testHarnesses(map[string]bool{"claude": true, "codex": true, "vibe": true, "hermes": true}, nil),
	}
	f.start = &fakeStarter{}
	f.runner = Runner{
		Git:   RealGit{},
		Start: f.start,
		Now:   func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC) },
	}
	return f
}

// run starts the fixture's run and returns the error.
func (f *runnerFixture) run(ctx context.Context, t *testing.T) error {
	t.Helper()
	return f.runner.Run(ctx, f.cfg, f.repo, f.spec, "# Widget\n\nBuild it.\n", f.h)
}

// runDir is the fixture's run directory (the runner's fixed clock makes it
// stable).
func (f *runnerFixture) runDir() string {
	return RunDir(f.repo, "widget", time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
}

func (f *runnerFixture) state(t *testing.T) runState {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.runDir(), "state.json"))
	if err != nil {
		t.Fatalf("state.json: %v", err)
	}
	var st runState
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestRunHappyPath(t *testing.T) {
	f := newFixture(t, conductorCfgTOML)
	if err := f.run(context.Background(), t); err != nil {
		t.Fatal(err)
	}
	if len(f.start.calls) != 4 { // primary + reviewer + 2 panel
		t.Fatalf("children = %d, want 4: %+v", len(f.start.calls), f.start.calls)
	}
	// The worktree and branch exist.
	if _, err := os.Stat(WorktreeDir(f.repo, "widget")); err != nil {
		t.Errorf("run worktree missing: %v", err)
	}
	if out, err := runGit(f.repo, "rev-parse", "--verify", "refs/heads/conductor/widget"); err != nil {
		t.Errorf("branch missing: %v %s", err, out)
	}
	// The primary ran in the worktree with the spec text in its prompt.
	c0 := f.start.calls[0]
	if c0.Bin != "claude" || c0.Dir != WorktreeDir(f.repo, "widget") {
		t.Errorf("primary call = %+v", c0)
	}
	if !strings.Contains(strings.Join(c0.Args, " "), "Build it.") {
		t.Errorf("primary prompt should inline the spec: %q", c0.Args)
	}
	if !containsStr(c0.Args, "--model") || !containsStr(c0.Args, "opus") {
		t.Errorf("primary argv should set the model: %q", c0.Args)
	}
	// The reviewer was asked to review the diff and wrote review.md.
	c1 := f.start.calls[1]
	if !strings.Contains(strings.Join(c1.Args, " "), "git diff ") {
		t.Errorf("reviewer prompt should name the diff: %q", c1.Args)
	}
	if _, err := os.Stat(filepath.Join(f.runDir(), "review.md")); err != nil {
		t.Errorf("review.md missing: %v", err)
	}
	// The panel entries ran in throwaway worktrees off the run branch, wrote
	// their opinions, and the worktrees are gone.
	panelDirs := []string{
		WorktreeDir(f.repo, "widget-panel-1"),
		WorktreeDir(f.repo, "widget-panel-2"),
	}
	for i, want := range panelDirs {
		call := f.start.calls[2+i]
		if call.Dir != want {
			t.Errorf("panel %d dir = %q, want %q", i+1, call.Dir, want)
		}
		if _, err := os.Stat(want); !os.IsNotExist(err) {
			t.Errorf("panel worktree %s should be removed", want)
		}
	}
	for _, out := range []string{"opinions/1-codex.md", "opinions/2-vibe.md"} {
		if _, err := os.Stat(filepath.Join(f.runDir(), filepath.FromSlash(out))); err != nil {
			t.Errorf("%s missing: %v", out, err)
		}
	}
	// State and summary.
	st := f.state(t)
	if st.State != StateDone || st.Branch != "conductor/widget" || st.Primary == nil || st.Primary.Harness != "claude" {
		t.Errorf("state = %+v", st)
	}
	if st.Reviewer == nil || st.Reviewer.Wrote == nil || !*st.Reviewer.Wrote {
		t.Errorf("reviewer state = %+v", st.Reviewer)
	}
	if len(st.Panel) != 2 {
		t.Fatalf("panel state = %+v", st.Panel)
	}
	summary, err := os.ReadFile(filepath.Join(f.runDir(), "summary.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"- state: done",
		"- branch: conductor/widget",
		"## Primary",
		"- harness: claude (entry 1 of the fallback chain)",
		"- findings: review.md (written)",
		"- configured: vibe, model mistral-large (not launched",
	} {
		if !strings.Contains(string(summary), want) {
			t.Errorf("summary missing %q:\n%s", want, summary)
		}
	}
}

func TestRunFallbackOnNonZeroExit(t *testing.T) {
	f := newFixture(t, conductorCfgTOML)
	f.start.steps = []fakeStep{
		{exit: 1, out: "claude failed hard"},
		{exit: 0},
		{exit: 0}, // reviewer
		{exit: 0}, // panel
		{exit: 0}, // panel
	}
	if err := f.run(context.Background(), t); err != nil {
		t.Fatal(err)
	}
	st := f.state(t)
	if st.Primary == nil || st.Primary.Harness != "vibe" || st.Primary.Entry != 2 {
		t.Errorf("primary state = %+v, want the vibe fallback", st.Primary)
	}
	if !strings.Contains(st.Primary.Fallback, "entry 1 (claude) failed: primary (entry 1, claude) exited 1") {
		t.Errorf("fallback reason = %q, want the exit code named", st.Primary.Fallback)
	}
	// The failed attempt's log is kept.
	if _, err := os.Stat(filepath.Join(f.runDir(), "primary-1-claude.log")); err != nil {
		t.Errorf("failed attempt log missing: %v", err)
	}
	primaryLog, err := os.ReadFile(filepath.Join(f.runDir(), "primary.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(primaryLog), "claude failed hard") {
		t.Error("the fallback's log should not hold the failed attempt")
	}
	if !strings.Contains(string(primaryLog), "") {
		// the fallback printed nothing; the log exists and is empty
		_ = primaryLog
	}
}

func TestRunFallbackOnLimit(t *testing.T) {
	f := newFixture(t, conductorCfgTOML)
	f.start.steps = []fakeStep{
		{exit: 1, out: "API Error: 429\n"},
		{exit: 0},
		{exit: 0},
		{exit: 0},
		{exit: 0},
	}
	// The real resume detectors, wired the way the CLI wires them.
	f.runner.DetectLimit = detectLimitFunc(f.h, resume.Defaults())
	if err := f.run(context.Background(), t); err != nil {
		t.Fatal(err)
	}
	st := f.state(t)
	if st.Primary == nil || st.Primary.Harness != "vibe" {
		t.Fatalf("primary = %+v, want the fallback", st.Primary)
	}
	if !strings.Contains(st.Primary.Fallback, "limit hit") || !strings.Contains(st.Primary.Fallback, "API Error: 429") {
		t.Errorf("fallback reason = %q, want the limit phrase", st.Primary.Fallback)
	}
	summary, _ := os.ReadFile(filepath.Join(f.runDir(), "summary.md"))
	if !strings.Contains(string(summary), "- fallback: entry 1 (claude) failed: limit hit") {
		t.Errorf("summary should record the fallback:\n%s", summary)
	}
}

func TestRunFallbackOnStartError(t *testing.T) {
	f := newFixture(t, conductorCfgTOML)
	f.start.steps = []fakeStep{
		{startErr: errors.New("binary not found")},
		{exit: 0},
		{exit: 0},
		{exit: 0},
		{exit: 0},
	}
	if err := f.run(context.Background(), t); err != nil {
		t.Fatal(err)
	}
	st := f.state(t)
	if st.Primary == nil || st.Primary.Harness != "vibe" {
		t.Errorf("primary = %+v, want the fallback after a start failure", st.Primary)
	}
}

func TestRunAllEntriesFail(t *testing.T) {
	f := newFixture(t, conductorCfgTOML)
	f.start.steps = []fakeStep{
		{exit: 1, out: "nope"},
		{exit: 2, out: "also nope"},
	}
	err := f.run(context.Background(), t)
	if err == nil || !strings.Contains(err.Error(), "failed") {
		t.Fatalf("Run error = %v, want a failed run", err)
	}
	st := f.state(t)
	if st.State != StateFailed || st.FailedRole != RolePrimary {
		t.Errorf("state = %+v", st)
	}
	if st.Primary == nil || st.Primary.Harness != "vibe" || st.Primary.Exit != 2 {
		t.Errorf("primary = %+v, want the last failed attempt", st.Primary)
	}
	summary, _ := os.ReadFile(filepath.Join(f.runDir(), "summary.md"))
	if !strings.Contains(string(summary), "every primary entry failed") {
		t.Errorf("summary should name the failure:\n%s", summary)
	}
	// The reviewer never ran.
	if len(f.start.calls) != 2 {
		t.Errorf("children = %d, want 2 (no reviewer after a failed primary)", len(f.start.calls))
	}
}

func TestRunNoReviewer(t *testing.T) {
	f := newFixture(t, "[roles.primary]\nentries = [{ harness = \"claude\" }]")
	f.start.steps = []fakeStep{{exit: 0}}
	if err := f.run(context.Background(), t); err != nil {
		t.Fatal(err)
	}
	st := f.state(t)
	if st.Reviewer != nil {
		t.Errorf("reviewer = %+v, want nil", st.Reviewer)
	}
	summary, _ := os.ReadFile(filepath.Join(f.runDir(), "summary.md"))
	if !strings.Contains(string(summary), "no reviewer configured") {
		t.Errorf("summary should say no reviewer:\n%s", summary)
	}
}

func TestRunPanelFailureIsRecordedNotFatal(t *testing.T) {
	f := newFixture(t, conductorCfgTOML)
	f.start.steps = []fakeStep{
		{exit: 0},                       // primary
		{exit: 0},                       // reviewer
		{exit: 1, out: "codex gave up"}, // panel 1 fails
		{exit: 0},                       // panel 2 succeeds
	}
	if err := f.run(context.Background(), t); err != nil {
		t.Fatalf("a failed panel entry should not fail the run: %v", err)
	}
	st := f.state(t)
	if st.State != StateDone {
		t.Errorf("state = %s, want done", st.State)
	}
	if len(st.Panel) != 2 || st.Panel[0].Exit != 1 || st.Panel[1].Exit != 0 {
		t.Errorf("panel = %+v", st.Panel)
	}
	if _, err := os.Stat(filepath.Join(f.runDir(), "opinions", "1-codex.md")); !os.IsNotExist(err) {
		t.Error("a failed panel entry writes no opinion")
	}
}

func TestRunRefusesDirtyRepo(t *testing.T) {
	f := newFixture(t, conductorCfgTOML)
	if err := os.WriteFile(filepath.Join(f.repo, "README.md"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := f.run(context.Background(), t)
	if err == nil || !strings.Contains(err.Error(), "dirty") {
		t.Fatalf("Run error = %v, want a dirty refusal", err)
	}
	if len(f.start.calls) != 0 {
		t.Error("a dirty repo must start no child")
	}
	if _, err := os.Stat(filepath.Join(f.repo, ".bearcub")); !os.IsNotExist(err) {
		t.Error("a refused run must create nothing")
	}
}

func TestRunRefusesMissingRepo(t *testing.T) {
	dir := t.TempDir()
	f := newFixture(t, conductorCfgTOML)
	f.repo = dir
	err := f.runner.Run(context.Background(), f.cfg, dir, Spec{Name: "x", Path: filepath.Join(dir, "x.md")}, "x", f.h)
	if err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("Run error = %v, want a missing-repo refusal", err)
	}
}

func TestRunRefusesExistingBranch(t *testing.T) {
	f := newFixture(t, conductorCfgTOML)
	if out, err := runGit(f.repo, "branch", "conductor/widget"); err != nil {
		t.Fatalf("git branch: %v %s", err, out)
	}
	err := f.run(context.Background(), t)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("Run error = %v, want an existing-branch refusal", err)
	}
}

func TestRunMaxParallelRefuses(t *testing.T) {
	f := newFixture(t, "max_parallel = 1\n"+conductorCfgTOML)
	// A run in progress from an earlier start.
	if err := writeRunningState(f.repo); err != nil {
		t.Fatal(err)
	}
	err := f.run(context.Background(), t)
	if err == nil || !strings.Contains(err.Error(), "max_parallel") {
		t.Fatalf("Run error = %v, want a max_parallel refusal", err)
	}
	// Unlimited (max_parallel = 0) runs are not refused.
	f2 := newFixture(t, conductorCfgTOML)
	if err := writeRunningState(f2.repo); err != nil {
		t.Fatal(err)
	}
	if err := f2.run(context.Background(), t); err != nil {
		t.Fatalf("unlimited run refused: %v", err)
	}
}

// writeRunningState fakes one in-progress run of another spec.
func writeRunningState(repo string) error {
	dir := RunDir(repo, "other", time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	st := runState{Spec: "other", State: StateRunning, StartedAt: time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC)}
	data, _ := json.Marshal(st)
	return os.WriteFile(filepath.Join(dir, "state.json"), data, 0o600)
}

func TestRunInterrupted(t *testing.T) {
	f := newFixture(t, conductorCfgTOML)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := f.run(ctx, t)
	if err == nil {
		t.Fatal("a cancelled context should fail the run")
	}
	st := f.state(t)
	if st.State != StateFailed || st.FailedReason != "interrupted" {
		t.Errorf("state = %+v", st)
	}
	if len(f.start.calls) != 0 {
		t.Errorf("children = %d, want none", len(f.start.calls))
	}
}

func TestListRunsAndRender(t *testing.T) {
	dir := t.TempDir()
	if got := RenderRuns(nil); !strings.Contains(got, "no conductor runs yet") {
		t.Errorf("RenderRuns(nil) = %q", got)
	}
	makeRun := func(name, state, spec string, start time.Time, primary string) {
		t.Helper()
		d := filepath.Join(dir, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		st := runState{Spec: spec, State: state, StartedAt: start, Branch: "conductor/" + spec}
		if primary != "" {
			st.Primary = &stepResult{Harness: primary}
		}
		data, _ := json.Marshal(st)
		if err := os.WriteFile(filepath.Join(d, "state.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	makeRun("b-second", StateDone, "beta", time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), "claude")
	makeRun("a-first", StateRunning, "alpha", time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC), "")
	// A directory whose state file is not JSON is skipped.
	if err := os.MkdirAll(filepath.Join(dir, "c-junk"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "c-junk", "state.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "notadir"), []byte("x"), 0o600)
	runs, err := ListRuns(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs = %d, want 2: %+v", len(runs), runs)
	}
	if runs[0].Name != "b-second" || runs[1].Name != "a-first" {
		t.Errorf("runs should be newest first: %+v", runs)
	}
	text := RenderRuns(runs)
	for _, want := range []string{"b-second", "done", "claude", "conductor/beta", "a-first", "running"} {
		if !strings.Contains(text, want) {
			t.Errorf("render missing %q:\n%s", want, text)
		}
	}
}

// containsStr reports list membership.
func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
