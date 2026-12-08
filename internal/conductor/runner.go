//go:build unix

// The runner: one spec run from worktree to summary. The conductor chooses
// which installed CLI runs with which flags; it never talks to a model
// provider, never pushes, never merges, and never touches remotes.

package conductor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Run states and phases of the state file.
const (
	StateRunning = "running"
	StateDone    = "done"
	StateFailed  = "failed"
)

// limitTailBytes is how much of a child's log the limit detector reads after
// a failure: limit copy is the end of an agent's output.
const limitTailBytes = 8 << 10

// Starter starts one child process and waits for it. The real one spawns the
// configured CLI; tests fake it.
type Starter interface {
	Run(ctx context.Context, bin string, args, extraEnv []string, dir string, log io.Writer) (exit int, startErr error)
}

// ExecStarter is the real child starter: the unmodified vendor CLI, one-shot,
// combined output to the log, killed when the context is cancelled.
type ExecStarter struct{}

// Run implements Starter.
func (ExecStarter) Run(ctx context.Context, bin string, args, extraEnv []string, dir string, log io.Writer) (int, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	cmd.Stdout = log
	cmd.Stderr = log
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	return -1, err
}

// stepResult is one step's outcome in the state file.
type stepResult struct {
	Harness    string `json:"harness"`
	Entry      int    `json:"entry"`
	Exit       int    `json:"exit"`
	StartError string `json:"start_error,omitempty"`
	Limit      string `json:"limit,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	Log        string `json:"log"`
	Out        string `json:"out,omitempty"`
	Wrote      *bool  `json:"wrote,omitempty"`
	// Fallback records why the entries before this one were skipped, when a
	// later entry ran.
	Fallback string `json:"fallback,omitempty"`
}

// runState is the state.json of one run directory, written as the run
// progresses and read by `bearcub conductor status`.
type runState struct {
	Spec         string       `json:"spec"`
	SpecPath     string       `json:"spec_path"`
	State        string       `json:"state"`
	Phase        string       `json:"phase"`
	Branch       string       `json:"branch"`
	Worktree     string       `json:"worktree"`
	Base         string       `json:"base"`
	StartedAt    time.Time    `json:"started_at"`
	EndedAt      *time.Time   `json:"ended_at,omitempty"`
	Primary      *stepResult  `json:"primary,omitempty"`
	Reviewer     *stepResult  `json:"reviewer,omitempty"`
	Panel        []stepResult `json:"panel,omitempty"`
	FailedRole   string       `json:"failed_role,omitempty"`
	FailedReason string       `json:"failed_reason,omitempty"`
}

// Runner drives one spec run. Every dependency is injected; the real wiring
// is in cli.go.
type Runner struct {
	Git   Git
	Start Starter
	// DetectLimit reads a usage or rate limit from a child's output tail
	// (internal/resume rules, wired by the CLI with the harness's family).
	DetectLimit func(harness, text string, now time.Time) (phrase string, hit bool)
	Now         func() time.Time
	// Out receives progress lines; nil discards them.
	Out io.Writer
}

// Run performs one spec run end to end: refuse a dirty or missing repo,
// create the worktree and branch, run the primary with fallbacks, then the
// reviewer and its panel, and write summary.md and the state file. On failure
// the state says which role failed and why; the run directory and the
// worktree are left for inspection.
func (r Runner) Run(ctx context.Context, cfg Config, root string, spec Spec, specContent string, h Harnesses) error {
	now := r.now()
	// Repo checks: a run needs a clean repository to cut the worktree from.
	if _, err := r.Git.Root(root); err != nil {
		return fmt.Errorf("conductor: %s is not a git repository; a run needs one (plan works without)", root)
	}
	clean, err := r.Git.Clean(root)
	if err != nil {
		return fmt.Errorf("conductor: cannot check the repository: %w", fmtGitErr(err))
	}
	if !clean {
		return errors.New("conductor: the repository is dirty: commit or stash your changes first (the run branch is cut from HEAD)")
	}
	branch := BranchName(spec.Name)
	if exists, err := r.Git.BranchExists(root, branch); err == nil && exists {
		return fmt.Errorf("conductor: branch %s already exists; delete it (git branch -D %s) or rename the spec", branch, branch)
	}
	worktree := WorktreeDir(root, spec.Name)
	if _, err := os.Stat(worktree); err == nil {
		return fmt.Errorf("conductor: worktree %s already exists; remove it (git worktree remove --force %s) or rename the spec", worktree, worktree)
	}
	if cfg.MaxParallel > 0 {
		if err := r.checkParallel(root, cfg.MaxParallel, now); err != nil {
			return err
		}
	}
	base, err := r.Git.HeadSHA(root)
	if err != nil {
		return fmt.Errorf("conductor: cannot read HEAD: %w", fmtGitErr(err))
	}
	runDir := RunDir(root, spec.Name, now)
	if _, err := os.Stat(runDir); err == nil {
		return fmt.Errorf("conductor: run directory %s already exists", runDir)
	}
	if err := os.MkdirAll(filepath.Join(runDir, "opinions"), 0o755); err != nil {
		return err
	}
	prompts := BuildPrompts(cfg, spec, branch, worktree, runDir, base, specContent)
	plan, err := NewPlan(cfg, root, spec, prompts, h)
	if err != nil {
		_ = os.RemoveAll(runDir)
		return err
	}
	st := runState{
		Spec: spec.Name, SpecPath: spec.Path, State: StateRunning, Phase: RolePrimary,
		Branch: branch, Worktree: worktree, Base: base, StartedAt: now,
	}
	defer func() { _ = r.writeState(filepath.Join(runDir, "state.json"), st) }()

	r.progress("run %s: branch %s, worktree %s, base %s", spec.Name, branch, worktree, base)
	if err := r.Git.WorktreeAdd(root, worktree, branch); err != nil {
		st.State, st.FailedRole, st.FailedReason = StateFailed, RolePrimary, "cannot create the worktree: "+fmtGitErr(err).Error()
		return r.finish(root, runDir, plan, &st)
	}

	// Primary, with fallbacks.
	res, reason, err := r.runChain(ctx, runDir, worktree, plan.stepsOf(RolePrimary, StepEntry), h, now)
	st.Primary = res
	if err != nil {
		st.State, st.FailedRole, st.FailedReason = StateFailed, RolePrimary, reason
		return r.finish(root, runDir, plan, &st)
	}
	st.Phase = RoleReviewer

	// Reviewer chain, then the panel.
	reviewSteps := plan.stepsOf(RoleReviewer, StepEntry)
	if len(reviewSteps) > 0 {
		var res2 *stepResult
		res2, reason, err = r.runChain(ctx, runDir, worktree, reviewSteps, h, now)
		st.Reviewer = res2
		if err != nil {
			st.State, st.FailedRole, st.FailedReason = StateFailed, RoleReviewer, reason
			return r.finish(root, runDir, plan, &st)
		}
	}
	st.Phase = "panel"
	panelSteps := plan.stepsOf(RoleReviewer, StepPanel)
	for i, s := range panelSteps {
		if err := ctx.Err(); err != nil {
			st.State, st.FailedRole, st.FailedReason = StateFailed, "panel", "interrupted"
			return r.finish(root, runDir, plan, &st)
		}
		res3, reason := r.runPanelStep(ctx, root, runDir, spec.Name, branch, i+1, s, h, now)
		st.Panel = append(st.Panel, res3)
		if reason != "" {
			// A panel entry that fails is recorded, not fatal: the other
			// opinions are still collected.
			r.progress("panel %d (%s) failed: %s", i+1, s.Entry.Harness, reason)
		}
	}
	st.State = StateDone
	return r.finish(root, runDir, plan, &st)
}

// runChain runs one role's fallback chain and returns the last attempt's
// result (the successful one when a step exits zero). A non-nil error means
// every entry failed; reason says how the last one failed. An earlier
// attempt's log is kept as <role log>-<n>-<harness>.log and the current
// attempt always writes the plain log name.
func (r Runner) runChain(ctx context.Context, runDir, worktree string, steps []Step, h Harnesses, now time.Time) (*stepResult, string, error) {
	if len(steps) == 0 {
		return nil, "", nil
	}
	var last *stepResult
	var skipped []string
	for i, s := range steps {
		if err := ctx.Err(); err != nil {
			return last, "interrupted", err
		}
		if i > 0 {
			r.progress("%s: falling back to entry %d (%s)", s.Role, s.Index, s.Entry.Harness)
		}
		res, reason := r.runStep(ctx, s, runDir, worktree, now)
		last = &res
		if res.Exit == 0 && res.StartError == "" {
			if s.Out != "" {
				res.Wrote = wrotePtr(filepath.Join(runDir, s.Out))
			}
			if len(skipped) > 0 {
				res.Fallback = strings.Join(skipped, "; ")
			}
			return last, "", nil
		}
		if reason == "" {
			if res.StartError != "" {
				reason = fmt.Sprintf("%s (entry %d, %s) could not start: %s", s.Role, s.Index, s.Entry.Harness, res.StartError)
			} else {
				reason = fmt.Sprintf("%s (entry %d, %s) exited %d", s.Role, s.Index, s.Entry.Harness, res.Exit)
			}
		}
		skipped = append(skipped, fmt.Sprintf("entry %d (%s) failed: %s", s.Index, s.Entry.Harness, reason))
		r.progress("%s: entry %d (%s) failed: %s", s.Role, s.Index, s.Entry.Harness, reason)
		if i < len(steps)-1 {
			// Keep the failed attempt beside the next one's log.
			failed := fmt.Sprintf("%s-%d-%s.log", strings.TrimSuffix(s.Log, ".log"), s.Index, s.Entry.Harness)
			if err := os.Rename(filepath.Join(runDir, s.Log), filepath.Join(runDir, failed)); err == nil {
				res.Log = failed
				last = &res
			}
		}
	}
	return last, fmt.Sprintf("every %s entry failed (last: %s, %s)", steps[len(steps)-1].Role, steps[len(steps)-1].Entry.Harness, reasonText(last)), errors.New("all entries failed")
}

// reasonText is the failure text of a result, for chain summaries.
func reasonText(res *stepResult) string {
	if res == nil {
		return "nothing ran"
	}
	if res.StartError != "" {
		return "could not start"
	}
	if res.Limit != "" {
		return "limit hit"
	}
	return fmt.Sprintf("exit %d", res.Exit)
}

// runPanelStep runs one panel entry in its own throwaway worktree off the
// run branch, then removes the worktree. A failure is reported, not fatal.
func (r Runner) runPanelStep(ctx context.Context, root, runDir, specName, branch string, n int, s Step, h Harnesses, now time.Time) (stepResult, string) {
	wt := WorktreeDir(root, fmt.Sprintf("%s-panel-%d", specName, n))
	res := stepResult{Harness: s.Entry.Harness, Entry: s.Index, Log: s.Log, Out: s.Out}
	if err := r.Git.WorktreeDetached(root, wt, branch); err != nil {
		res.StartError = "cannot create the panel worktree: " + fmtGitErr(err).Error()
		return res, res.StartError
	}
	defer func() {
		if err := r.Git.WorktreeRemove(root, wt); err != nil {
			r.progress("panel %d: worktree %s could not be removed: %v", n, wt, fmtGitErr(err))
		}
	}()
	out, reason := r.runStep(ctx, s, runDir, wt, now)
	out.Harness, out.Entry, out.Log, out.Out = s.Entry.Harness, s.Index, s.Log, s.Out
	out.Wrote = wrotePtr(filepath.Join(runDir, s.Out))
	return out, reason
}

// runStep runs one step's child, logs its output and reads a limit from the
// log tail on failure. It never returns an error: the exit code, a start
// error or a limit phrase are the outcome.
func (r Runner) runStep(ctx context.Context, s Step, runDir, worktree string, now time.Time) (stepResult, string) {
	start := r.now()
	logPath := filepath.Join(runDir, s.Log)
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return stepResult{Harness: s.Entry.Harness, Entry: s.Index, StartError: "cannot open the log: " + err.Error()}, "cannot open the log"
	}
	defer logf.Close()
	res := stepResult{Harness: s.Entry.Harness, Entry: s.Index, Log: s.Log, Out: s.Out}
	r.progress("%s: %s (entry %d) starting in %s", s.Role, s.Entry.Harness, s.Index, worktree)
	exit, startErr := r.Start.Run(ctx, s.Argv[0], s.Argv[1:], s.Env, worktree, logf)
	res.DurationMs = r.now().Sub(start).Milliseconds()
	res.Exit = exit
	if startErr != nil {
		res.StartError = startErr.Error()
		return res, fmt.Sprintf("cannot start (%s)", startErr)
	}
	if exit != 0 {
		if phrase, hit := r.limit(s.Entry.Harness, logPath, now); hit {
			res.Limit = phrase
			return res, fmt.Sprintf("limit hit (%s)", phrase)
		}
		return res, ""
	}
	return res, ""
}

// limit reads the child's log tail for a usage or rate limit with the
// injected detector (the CLI wires internal/resume with the harness's family).
func (r Runner) limit(harness, logPath string, now time.Time) (string, bool) {
	if r.DetectLimit == nil {
		return "", false
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		return "", false
	}
	tail := data
	if len(tail) > limitTailBytes {
		tail = tail[len(tail)-limitTailBytes:]
	}
	return r.DetectLimit(harness, string(tail), now)
}

// finish writes the summary and the final state, and returns the run error
// (nil on success).
func (r Runner) finish(root, runDir string, plan Plan, st *runState) error {
	end := r.now()
	st.EndedAt = &end
	if err := r.writeSummary(filepath.Join(runDir, "summary.md"), plan, st); err != nil {
		return err
	}
	if err := r.writeState(filepath.Join(runDir, "state.json"), *st); err != nil {
		return err
	}
	switch st.State {
	case StateDone:
		r.progress("run %s done: %s (review and panel in %s)", st.Spec, st.Branch, runDir)
		return nil
	default:
		r.progress("run %s failed: %s: %s (details in %s)", st.Spec, st.FailedRole, st.FailedReason, runDir)
		return fmt.Errorf("conductor: run %s failed: %s: %s", st.Spec, st.FailedRole, st.FailedReason)
	}
}

// writeSummary writes summary.md: who ran, which fallback, exit codes,
// durations, branch, paths.
func (r Runner) writeSummary(path string, plan Plan, st *runState) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# Conductor run: %s\n\n", st.Spec)
	fmt.Fprintf(&b, "- state: %s\n", st.State)
	if st.FailedReason != "" {
		fmt.Fprintf(&b, "- failure: %s: %s\n", st.FailedRole, st.FailedReason)
	}
	fmt.Fprintf(&b, "- branch: %s (worktree %s, base %s)\n", st.Branch, st.Worktree, st.Base)
	fmt.Fprintf(&b, "- spec: %s\n", st.SpecPath)
	fmt.Fprintf(&b, "- run dir: %s\n", filepath.Dir(path))
	fmt.Fprintf(&b, "- started: %s, ended: %s\n", st.StartedAt.Format(time.RFC3339), st.EndedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "\n## Primary\n\n")
	if st.Primary != nil {
		writeStepSummary(&b, st.Primary, plan, RolePrimary)
	} else {
		b.WriteString("- not run\n")
	}
	fmt.Fprintf(&b, "\n## Reviewer\n\n")
	if st.Reviewer != nil {
		writeStepSummary(&b, st.Reviewer, plan, RoleReviewer)
	} else if len(plan.stepsOf(RoleReviewer, StepEntry)) == 0 {
		b.WriteString("- no reviewer configured\n")
	} else {
		b.WriteString("- not run\n")
	}
	fmt.Fprintf(&b, "\n## Panel\n\n")
	if len(st.Panel) == 0 {
		b.WriteString("- no panel configured\n")
	} else {
		for i, p := range st.Panel {
			fmt.Fprintf(&b, "%d. ", i+1)
			writeStepResult(&b, p)
		}
	}
	fmt.Fprintf(&b, "\n## Subagent\n\n")
	if len(plan.Subagent) == 0 {
		b.WriteString("- none configured\n")
	} else {
		for _, e := range plan.Subagent {
			fmt.Fprintf(&b, "- configured: %s (not launched; recorded for the primary and the user)\n", entryText(e))
		}
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

// writeStepSummary writes one role's result with its config context.
func writeStepSummary(b *strings.Builder, res *stepResult, plan Plan, role string) {
	fmt.Fprintf(b, "- harness: %s (entry %d of the fallback chain)\n", res.Harness, res.Entry)
	fmt.Fprintf(b, "- exit: %d, duration: %s\n", res.Exit, time.Duration(res.DurationMs)*time.Millisecond)
	if res.StartError != "" {
		fmt.Fprintf(b, "- could not start: %s\n", res.StartError)
	}
	if res.Limit != "" {
		fmt.Fprintf(b, "- limit: %s\n", res.Limit)
	}
	if res.Fallback != "" {
		fmt.Fprintf(b, "- fallback: %s\n", res.Fallback)
	}
	fmt.Fprintf(b, "- log: %s\n", res.Log)
	if res.Out != "" {
		if res.Wrote != nil && *res.Wrote {
			fmt.Fprintf(b, "- findings: %s (written)\n", res.Out)
		} else {
			fmt.Fprintf(b, "- findings: %s (not written)\n", res.Out)
		}
	}
}

// writeStepResult writes one compact panel result line.
func writeStepResult(b *strings.Builder, p stepResult) {
	fmt.Fprintf(b, "%s: exit %d", p.Harness, p.Exit)
	if p.StartError != "" {
		fmt.Fprintf(b, ", could not start (%s)", p.StartError)
	}
	if p.Limit != "" {
		fmt.Fprintf(b, ", limit: %s", p.Limit)
	}
	if p.Out != "" {
		if p.Wrote != nil && *p.Wrote {
			fmt.Fprintf(b, ", opinion %s written", p.Out)
		} else {
			fmt.Fprintf(b, ", opinion %s missing", p.Out)
		}
	}
	fmt.Fprintf(b, " (log %s)\n", p.Log)
}

// writeState writes state.json atomically.
func (r Runner) writeState(path string, st runState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeConfigFile(path, "", append(data, '\n'))
}

// checkParallel refuses a run that would exceed the concurrency cap. The
// count is read from the run directories' state files; two runs started in
// the same instant can both pass, so the cap is best effort.
func (r Runner) checkParallel(root string, cap int, now time.Time) error {
	runs, _ := ListRuns(RunsDir(root))
	running := 0
	for _, run := range runs {
		if run.State == StateRunning {
			running++
		}
	}
	if running >= cap {
		return fmt.Errorf("conductor: max_parallel = %d reached (%d run(s) in progress); start this run later or raise max_parallel", cap, running)
	}
	return nil
}

// progress prints one progress line to the runner's output.
func (r Runner) progress(format string, args ...any) {
	if r.Out == nil {
		return
	}
	fmt.Fprintf(r.Out, "conductor: "+format+"\n", args...)
}

// now returns the runner's clock.
func (r Runner) now() time.Time {
	if r.Now == nil {
		return time.Now()
	}
	return r.Now()
}

// RunSummary is one run directory as `status` lists it.
type RunSummary struct {
	Name    string // the run directory's name
	State   string
	Spec    string
	Branch  string
	Start   time.Time
	End     *time.Time
	Primary string // the used primary harness, "" when it never succeeded
	Error   string
}

// ListRuns reads every run directory under dir (newest first). A run without
// a readable state file is skipped.
func ListRuns(dir string) ([]RunSummary, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var runs []RunSummary
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name(), "state.json"))
		if err != nil {
			continue
		}
		var st runState
		if err := json.Unmarshal(data, &st); err != nil {
			continue
		}
		rs := RunSummary{
			Name:   e.Name(),
			State:  st.State,
			Spec:   st.Spec,
			Branch: st.Branch,
			Start:  st.StartedAt,
			End:    st.EndedAt,
			Error:  st.FailedReason,
		}
		if st.Primary != nil {
			rs.Primary = st.Primary.Harness
		}
		runs = append(runs, rs)
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].Start.After(runs[j].Start) })
	return runs, nil
}

// RenderRuns prints the run list for `status`.
func RenderRuns(runs []RunSummary) string {
	if len(runs) == 0 {
		return "no conductor runs yet\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%-34s %-8s %-18s %s\n", "run", "state", "primary", "branch")
	for _, r := range runs {
		primary := r.Primary
		if primary == "" {
			primary = "-"
		}
		fmt.Fprintf(&b, "%-34s %-8s %-18s %s\n", r.Name, r.State, primary, r.Branch)
		if r.Error != "" {
			fmt.Fprintf(&b, "    %s\n", r.Error)
		}
	}
	return b.String()
}

// wrotePtr reports whether a findings file exists.
func wrotePtr(path string) *bool {
	_, err := os.Stat(path)
	w := err == nil
	return &w
}
