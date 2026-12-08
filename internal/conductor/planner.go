package conductor

import (
	"fmt"
	"path/filepath"
	"strings"
)

// StepKind is what a plan step is: one entry of a role's fallback chain, or
// one reviewer panel opinion.
type StepKind string

const (
	StepEntry StepKind = "entry"
	StepPanel StepKind = "panel"
)

// Command is how one harness starts: its binary and the fixed arguments that
// come before the adapter's flags (a custom [[agent]] may have args).
type Command struct {
	Binary string
	Args   []string
}

// Harnesses is what the planner and runner need to know about every harness:
// the names that exist (detected built-ins and [[agent]] custom names), the
// ones whose binary is not installed, how each starts, and which built-in's
// limit rules read it (the resume family).
type Harnesses struct {
	Known   map[string]bool
	Missing map[string]bool
	Command map[string]Command
	Family  map[string]string
}

// Cmd returns the start command of one harness.
func (h Harnesses) Cmd(name string) (Command, bool) {
	c, ok := h.Command[name]
	if !ok {
		return Command{Binary: name}, h.Known[name]
	}
	return c, true
}

// Step is one agent invocation a run would make.
type Step struct {
	Role  string // primary, reviewer, subagent
	Kind  StepKind
	Index int // 1-based within the role's entries or panel
	Entry Entry
	Argv  []string
	Env   []string
	Notes []string
	// PromptArg is the index in Argv that holds the prompt (for display).
	PromptArg int
	// Log is where the child's output goes, relative to the run dir.
	Log string
	// Out is the file the child is told to write its answer to, relative to
	// the run dir ("" for the primary, which works in the worktree).
	Out string
}

// Spec is a resolved spec document: its name (the branch suffix) and path.
type Spec struct {
	Name string
	Path string
}

// Plan is the full shape of one run, without starting anything: the worktree
// and branch, the role chains with fallbacks and panel, and the exact argv of
// every step.
type Plan struct {
	Spec        Spec
	ProjectRoot string
	Branch      string
	Worktree    string
	// RunDirPattern is the run directory with <timestamp> in place of the
	// start time, which only the runner fills in.
	RunDirPattern string
	// Base is the diff base the reviewer reads (git diff <base>..HEAD): the
	// commit the run branch starts from, resolved when the run starts.
	Base  string
	Steps []Step
	// Subagent lists the configured subagent entries. The runner does not
	// launch them (the spec defines no subagent step); they are recorded so
	// the primary and the user can see the choice.
	Subagent  []Entry
	Subagents []string // adapter notes for the subagent entries
	Warnings  []string
}

// ResolveSpec maps a command-line argument to a spec: a name is looked up
// under specs_dir (relative to the project root), and anything that looks
// like a path is taken as the spec file itself (the caller resolves a
// relative path against the working directory).
func ResolveSpec(cfg Config, projectRoot, arg string) (Spec, error) {
	cfg = cfg.Effective()
	if arg == "" {
		return Spec{}, fmt.Errorf("conductor: a spec name or path is required (specs live in %s under the project root)", cfg.SpecsDir)
	}
	looksLikePath := strings.ContainsRune(arg, '/') || strings.ContainsRune(arg, filepath.Separator) || strings.HasSuffix(arg, ".md")
	if !looksLikePath {
		if !specNameRe.MatchString(arg) {
			return Spec{}, fmt.Errorf("conductor: %q is not a spec name (lowercase letters, digits, '.', '_' or '-'), and not a path", arg)
		}
		return Spec{Name: arg, Path: filepath.Join(projectRoot, cfg.SpecsDir, arg, "spec.md")}, nil
	}
	// Path mode: the base of a spec.md directory is the spec name, else the
	// file's own stem.
	base := filepath.Base(strings.TrimRight(arg, string(filepath.Separator)))
	if strings.EqualFold(base, "spec.md") {
		base = filepath.Base(filepath.Dir(strings.TrimRight(arg, string(filepath.Separator))))
	} else {
		base = strings.TrimSuffix(base, ".md")
	}
	if !specNameRe.MatchString(base) {
		return Spec{}, fmt.Errorf("conductor: the spec name derived from %q is %q, which is not usable as a branch suffix (lowercase letters, digits, '.', '_' or '-')", arg, base)
	}
	return Spec{Name: base, Path: arg}, nil
}

// NewPlan builds the plan for one spec from a validated, effective config.
// Known is the set of harness names that may run (detected and custom agent
// names); an entry naming anything else is an error, because the run would
// have nothing to start. The prompts are the ones a run would send.
func NewPlan(cfg Config, projectRoot string, spec Spec, prompts Prompts, h Harnesses) (Plan, error) {
	cfg = cfg.Effective()
	if err := cfg.Validate(h.Known); err != nil {
		return Plan{}, err
	}
	if len(cfg.Roles[RolePrimary].Entries) == 0 {
		return Plan{}, fmt.Errorf("conductor: the primary role has no entries; run `bearcub conductor setup`")
	}
	build := func(role string, kind StepKind, i int, e Entry, prompt, log, out string) (Step, error) {
		l, err := Build(cfg.Adapters, e.Harness, e, prompt)
		if err != nil {
			return Step{}, err
		}
		cmd, _ := h.Cmd(e.Harness)
		argv := append([]string{cmd.Binary}, cmd.Args...)
		argv = append(argv, l.Argv...)
		return Step{
			Role: role, Kind: kind, Index: i, Entry: e,
			Argv: argv, Env: l.Env, Notes: l.Notes, PromptArg: promptIndex(argv, prompt),
			Log: log, Out: out,
		}, nil
	}
	p := Plan{
		Spec:          spec,
		ProjectRoot:   projectRoot,
		Branch:        BranchName(spec.Name),
		Worktree:      WorktreeDir(projectRoot, spec.Name),
		RunDirPattern: filepath.Join(RunsDir(projectRoot), spec.Name+"-<timestamp>"),
	}
	primary := cfg.Roles[RolePrimary]
	for i, e := range primary.Entries {
		s, err := build(RolePrimary, StepEntry, i+1, e, prompts.Primary, "primary.log", "")
		if err != nil {
			return Plan{}, err
		}
		p.Steps = append(p.Steps, s)
	}
	reviewer := cfg.Roles[RoleReviewer]
	for i, e := range reviewer.Entries {
		s, err := build(RoleReviewer, StepEntry, i+1, e, prompts.Review, "review.log", "review.md")
		if err != nil {
			return Plan{}, err
		}
		p.Steps = append(p.Steps, s)
	}
	for i, e := range reviewer.Panel {
		out := fmt.Sprintf("opinions/%d-%s.md", i+1, e.Harness)
		prompt := prompts.Panel(i+1, e.Harness, out)
		s, err := build(RoleReviewer, StepPanel, i+1, e, prompt, fmt.Sprintf("opinions/%d-%s.log", i+1, e.Harness), out)
		if err != nil {
			return Plan{}, err
		}
		p.Steps = append(p.Steps, s)
	}
	p.Subagent = cfg.Roles[RoleSubagent].Entries
	for _, e := range p.Subagent {
		p.Subagents = append(p.Subagents, Caveats(cfg.Adapters, e.Harness, e)...)
	}
	return p, nil
}

// promptIndex returns the index in argv that holds exactly the prompt, or -1.
func promptIndex(argv []string, prompt string) int {
	for i, a := range argv {
		if a == prompt && prompt != "" {
			return i
		}
	}
	return -1
}

// Prompts is the three prompt texts a run sends. It is a struct so the
// planner stays pure while the runner reads the spec file to fill it.
type Prompts struct {
	Primary string
	Review  string
	// Panel is the prompt for panel entry n (1-based) of harness writing to
	// out (a path relative to the run dir).
	Panel func(n int, harness, out string) string
}

// MaxInlineSpec is how much of the spec text is inlined into the primary
// prompt. A larger spec is referenced by path only, so a prompt never grows
// past what an argv can carry.
const MaxInlineSpec = 64 << 10

// BuildPrompts returns the prompts for one run. specContent may be empty when
// the spec should be referenced by path only; over MaxInlineSpec it is dropped
// for the same reason. The panel count comes from the reviewer role.
func BuildPrompts(cfg Config, spec Spec, branch, worktree, runDir, base, specContent string) Prompts {
	cfg = cfg.Effective()
	specNote := fmt.Sprintf("The full spec is at:\n\n  %s\n", spec.Path)
	if len(specContent) > MaxInlineSpec {
		specContent = ""
		specNote = fmt.Sprintf("The spec file is larger than %d bytes; read all of it from:\n\n  %s\n", MaxInlineSpec, spec.Path)
	}
	var primary strings.Builder
	primary.WriteString("You are the primary agent of a bearcub conductor run.\n\n")
	fmt.Fprintf(&primary, "Work in this git worktree: %s (branch %s). Do your work there.\n\n", worktree, branch)
	fmt.Fprintf(&primary, "%s\n", specNote)
	primary.WriteString("Implement the spec completely in this worktree. Follow the project's\n" +
		"AGENTS.md rules if it has any. Commit your work in small commits on this\n" +
		"branch. Never push, never touch remotes, never merge: the user merges\n" +
		"the branch.\n")
	if specContent != "" {
		fmt.Fprintf(&primary, "\n---\n\n%s\n", strings.TrimRight(specContent, "\n"))
	}
	review := fmt.Sprintf(`You are the reviewer of a bearcub conductor run.

The primary agent worked on branch %s in worktree %s. Read the changes with:

  git diff %s..HEAD

and read the spec at:

  %s

Review the changes against the spec. Write your findings as Markdown to:

  %s

Cover what the spec asked for, what is missing, what is wrong, and what is
risky; cite file paths and be concrete. Do not change code and do not commit:
review only.
`, branch, worktree, base, spec.Path, filepath.Join(runDir, "review.md"))
	panelCount := len(cfg.Roles[RoleReviewer].Panel)
	panelFor := func(n int, harness, out string) string {
		return fmt.Sprintf(`You are reviewer %d of %d in a bearcub panel: several agents review
the same work independently, and their opinions are read side by side. You
are running as %s.

The primary agent worked on branch %s in worktree %s. Read the changes with:

  git diff %s..HEAD

and read the spec at:

  %s

Write your own findings as Markdown to:

  %s

Do not read any other reviewer's opinion first: yours must be independent.
Cover what the spec asked for, what is missing, what is wrong, and what is
risky; cite file paths and be concrete. Do not change code and do not commit:
review only.
`, n, panelCount, harness, branch, worktree, base, spec.Path, filepath.Join(runDir, out))
	}
	return Prompts{Primary: primary.String(), Review: review, Panel: panelFor}
}

// Render prints the plan: the run directory, branch and worktree, the role
// chain with fallbacks and panel, the exact argv of every step (the prompt
// shown by size, never printed in full), and every caveat.
func (p Plan) Render() string {
	var b strings.Builder
	fmt.Fprintf(&b, "conductor plan: %s\n\n", p.Spec.Name)
	fmt.Fprintf(&b, "spec:      %s\n", p.Spec.Path)
	fmt.Fprintf(&b, "branch:    %s\n", p.Branch)
	fmt.Fprintf(&b, "worktree:  %s\n", p.Worktree)
	fmt.Fprintf(&b, "run dir:   %s/\n", p.RunDirPattern)
	fmt.Fprintf(&b, "review diff: git diff %s..HEAD (recorded when the run starts)\n", diffBase(p.Base))
	for _, role := range []string{RolePrimary, RoleReviewer} {
		steps := p.stepsOf(role, StepEntry)
		if len(steps) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n%s:\n", role)
		for _, s := range steps {
			p.renderStep(&b, s)
		}
		panel := p.stepsOf(RoleReviewer, StepPanel)
		if role == RoleReviewer && len(panel) > 0 {
			fmt.Fprintf(&b, "  panel:\n")
			for _, s := range panel {
				p.renderStep(&b, s)
			}
		}
	}
	if len(p.Subagent) > 0 {
		fmt.Fprintf(&b, "\nsubagent (configured; the runner does not launch it):\n")
		for i, e := range p.Subagent {
			fmt.Fprintf(&b, "  %d. %s\n", i+1, entryText(e))
		}
		for _, n := range p.Subagents {
			fmt.Fprintf(&b, "     note: %s\n", n)
		}
	}
	if len(p.Warnings) > 0 {
		fmt.Fprintf(&b, "\nwarnings:\n")
		for _, w := range p.Warnings {
			fmt.Fprintf(&b, "  - %s\n", w)
		}
	}
	return b.String()
}

// addHarnessWarnings notes every step whose harness binary is not installed
// (still valid as a fallback target: the run moves on to the next entry).
func (p *Plan) addHarnessWarnings(missing map[string]bool) {
	seen := map[string]bool{}
	for _, s := range p.Steps {
		if missing[s.Entry.Harness] && !seen[s.Entry.Harness] {
			seen[s.Entry.Harness] = true
			p.Warnings = append(p.Warnings, fmt.Sprintf("harness %q is not installed; a step using it cannot start and falls through to the next entry", s.Entry.Harness))
		}
	}
	for _, e := range p.Subagent {
		if missing[e.Harness] && !seen[e.Harness] {
			seen[e.Harness] = true
			p.Warnings = append(p.Warnings, fmt.Sprintf("harness %q is not installed", e.Harness))
		}
	}
}

// diffBase renders the base of the review diff: the recorded base, or the
// placeholder before the run starts.
func diffBase(base string) string {
	if base == "" {
		return "<base>"
	}
	return base
}

// renderStep prints one step with its argv, prompt size, output file and
// notes. Panel steps are indented one level deeper than role entries, and a
// fallback note only marks a role's later entries (panel entries are peers,
// not fallbacks).
func (p Plan) renderStep(b *strings.Builder, s Step) {
	indent := "  "
	if s.Kind == StepPanel {
		indent = "    "
	}
	fmt.Fprintf(b, "%s%d. %s\n", indent, s.Index, argvText(s.Argv, s.PromptArg))
	if s.Out != "" {
		fmt.Fprintf(b, "%s   writes: %s\n", indent, s.Out)
	}
	fmt.Fprintf(b, "%s   log:    %s\n", indent, s.Log)
	if s.Kind == StepEntry && s.Index > 1 {
		fmt.Fprintf(b, "%s   (fallback: used when entry %d fails, cannot start or hits a limit)\n", indent, s.Index-1)
	}
	for _, n := range s.Notes {
		fmt.Fprintf(b, "%s   note:   %s\n", indent, n)
	}
}
func (p Plan) stepsOf(role string, kind StepKind) []Step {
	var out []Step
	for _, s := range p.Steps {
		if s.Role == role && s.Kind == kind {
			out = append(out, s)
		}
	}
	return out
}

// argvText renders an argument vector one-per-line style: every argument
// quoted, with the prompt argument shown by size (a plan prints the exact
// argv; the prompt text itself is the spec, which the run passes in full).
func argvText(argv []string, promptArg int) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if i == promptArg {
			first := strings.TrimSpace(strings.SplitN(a, "\n", 2)[0])
			if len(first) > 60 {
				first = first[:57] + "..."
			}
			parts[i] = fmt.Sprintf("\"<prompt: %d bytes, starts %q>\"", len(a), first)
			continue
		}
		parts[i] = fmt.Sprintf("%q", a)
	}
	return strings.Join(parts, " ")
}

// entryText is one entry as a line of config-like text.
func entryText(e Entry) string {
	parts := []string{e.Harness}
	if e.Model != "" {
		parts = append(parts, "model "+e.Model)
	}
	if e.Thinking != "" {
		parts = append(parts, "thinking "+e.Thinking)
	}
	return strings.Join(parts, ", ")
}
