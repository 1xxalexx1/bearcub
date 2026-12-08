package conductor

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveSpec(t *testing.T) {
	cfg := Defaults()
	root := "/p"
	cases := []struct {
		name string
		arg  string
		want Spec
	}{
		{"name", "foo", Spec{Name: "foo", Path: "/p/specs/foo/spec.md"}},
		{"path to spec.md", "/x/y/foo/spec.md", Spec{Name: "foo", Path: "/x/y/foo/spec.md"}},
		{"path to a file", "/x/anything/spec-v2.md", Spec{Name: "spec-v2", Path: "/x/anything/spec-v2.md"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ResolveSpec(cfg, root, c.arg)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("ResolveSpec(%q) = %+v, want %+v", c.arg, got, c.want)
			}
		})
	}
	if _, err := ResolveSpec(cfg, root, ""); err == nil {
		t.Error("empty argument should be an error")
	}
	if _, err := ResolveSpec(cfg, root, "Not A Name"); err == nil {
		t.Error("an invalid name should be an error")
	}
	if _, err := ResolveSpec(cfg, root, "/x/UPPER/spec.md"); err == nil {
		t.Error("a derived name that is not a valid branch suffix should be an error")
	}
	// specs_dir changes where a name resolves.
	cfg2, err := Parse("specs_dir = \"plans\"\n")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ResolveSpec(cfg2, root, "foo")
	if err != nil {
		t.Fatal(err)
	}
	if want := "/p/plans/foo/spec.md"; got.Path != want {
		t.Errorf("Path = %q, want %q", got.Path, want)
	}
}

// planHarnesses is the example configuration's world: every harness known,
// each started by its plain name.
// testHarnesses builds a Harnesses whose commands are the plain agent names.
func testHarnesses(known, missing map[string]bool) Harnesses {
	h := Harnesses{Known: known, Missing: missing, Command: map[string]Command{}, Family: map[string]string{}}
	for name := range known {
		h.Command[name] = Command{Binary: name}
		h.Family[name] = name
	}
	return h
}

var planHarnesses = Harnesses{
	Known: map[string]bool{"claude": true, "codex": true, "vibe": true, "hermes": true},
	Command: map[string]Command{
		"claude": {Binary: "claude"},
		"codex":  {Binary: "codex"},
		"vibe":   {Binary: "vibe"},
		"hermes": {Binary: "hermes"},
	},
	Family: map[string]string{"claude": "claude", "codex": "codex", "vibe": "vibe", "hermes": "hermes"},
}

func testPlan(t *testing.T) Plan {
	t.Helper()
	cfg, err := Parse(exampleTOML)
	if err != nil {
		t.Fatal(err)
	}
	root := "/p"
	spec := Spec{Name: "widget", Path: "/p/specs/widget/spec.md"}
	prompts := BuildPrompts(cfg, spec, BranchName(spec.Name), WorktreeDir(root, spec.Name),
		filepath.Join(RunsDir(root), spec.Name+"-<timestamp>"), "main", "Build a widget.")
	p, err := NewPlan(cfg, root, spec, prompts, planHarnesses)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNewPlanShape(t *testing.T) {
	p := testPlan(t)
	if p.Branch != "conductor/widget" {
		t.Errorf("Branch = %q", p.Branch)
	}
	if p.Worktree != "/p/.bearcub/worktrees/widget" {
		t.Errorf("Worktree = %q", p.Worktree)
	}
	if !strings.HasSuffix(p.RunDirPattern, "runs/widget-<timestamp>") {
		t.Errorf("RunDirPattern = %q", p.RunDirPattern)
	}
	if len(p.Steps) != 5 { // 2 primary + 1 reviewer + 2 panel
		t.Fatalf("Steps = %d, want 5: %+v", len(p.Steps), p.Steps)
	}
	primary := p.Steps[0]
	if primary.Role != RolePrimary || primary.Index != 1 || primary.Entry.Harness != "claude" {
		t.Errorf("first step = %+v", primary)
	}
	wantArgv := []string{"claude", "--model", "opus", "--effort", "high", "-p", promptsMatch(t, p, 0)}
	if !equalStrings(primary.Argv, wantArgv) {
		t.Errorf("primary argv = %q", primary.Argv)
	}
	if primary.Log != "primary.log" {
		t.Errorf("primary log = %q", primary.Log)
	}
	fallback := p.Steps[1]
	if fallback.Entry.Harness != "codex" || fallback.Index != 2 {
		t.Errorf("second step = %+v", fallback)
	}
	if fallback.Argv[0] != "codex" || fallback.Argv[1] != "--model" || fallback.Argv[3] != "-c" {
		t.Errorf("codex argv = %q", fallback.Argv)
	}
	reviewer := p.Steps[2]
	if reviewer.Role != RoleReviewer || reviewer.Out != "review.md" || reviewer.Log != "review.log" {
		t.Errorf("reviewer step = %+v", reviewer)
	}
	panel1 := p.Steps[3]
	if panel1.Kind != StepPanel || panel1.Out != "opinions/1-codex.md" || panel1.Log != "opinions/1-codex.log" {
		t.Errorf("panel step = %+v", panel1)
	}
	panel2 := p.Steps[4]
	if panel2.Out != "opinions/2-vibe.md" {
		t.Errorf("panel step 2 = %+v", panel2)
	}
	if len(p.Subagent) != 1 || p.Subagent[0].Harness != "vibe" {
		t.Errorf("Subagent = %+v", p.Subagent)
	}
}

// promptsMatch returns the prompt text of step i (the argv entry that equals
// the prompt), so tests do not hard-code prompt text.
func promptsMatch(t *testing.T, p Plan, i int) string {
	t.Helper()
	s := p.Steps[i]
	if s.PromptArg < 0 || s.PromptArg >= len(s.Argv) {
		t.Fatalf("step %d has no prompt argument", i)
	}
	return s.Argv[s.PromptArg]
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestNewPlanUnknownHarness(t *testing.T) {
	cfg, err := Parse("[roles.primary]\nentries = [{ harness = \"ghost\" }]")
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewPlan(cfg, "/p", Spec{Name: "x", Path: "/p/specs/x/spec.md"}, Prompts{}, testHarnesses(map[string]bool{"claude": true}, nil))
	if err == nil || !strings.Contains(err.Error(), "unknown harness") {
		t.Errorf("NewPlan error = %v, want unknown harness", err)
	}
}

func TestNewPlanNoPrimary(t *testing.T) {
	cfg, err := Parse("[roles.reviewer]\nentries = [{ harness = \"claude\" }]")
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewPlan(cfg, "/p", Spec{Name: "x", Path: "/p/specs/x/spec.md"}, Prompts{}, testHarnesses(map[string]bool{"claude": true}, nil))
	if err == nil || !strings.Contains(err.Error(), "primary role has no entries") {
		t.Errorf("NewPlan error = %v, want a missing-primary error", err)
	}
}

func TestNewPlanNoOneShotAdapter(t *testing.T) {
	cfg, err := Parse("[roles.primary]\nentries = [{ harness = \"mycustom\" }]")
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewPlan(cfg, "/p", Spec{Name: "x", Path: "/p/specs/x/spec.md"}, Prompts{}, testHarnesses(map[string]bool{"mycustom": true}, nil))
	if err == nil || !strings.Contains(err.Error(), "no one-shot mode known") {
		t.Errorf("NewPlan error = %v, want no one-shot mode known", err)
	}
}

func TestPlanRenderGolden(t *testing.T) {
	p := testPlan(t)
	p.addHarnessWarnings(map[string]bool{"codex": true})
	got := p.Render()
	want := `conductor plan: widget

spec:      /p/specs/widget/spec.md
branch:    conductor/widget
worktree:  /p/.bearcub/worktrees/widget
run dir:   /p/.bearcub/runs/widget-<timestamp>/
review diff: git diff <base>..HEAD (recorded when the run starts)

primary:
  1. "claude" "--model" "opus" "--effort" "high" "-p" "<prompt: ` + itoa(len(promptsMatch(t, p, 0))) + ` bytes, starts "You are the primary agent of a bearcub conductor run.">"
     log:    primary.log
     note:   thinking is passed as --effort (claude --help)
  2. "codex" "--model" "gpt-5" "-c" "model_reasoning_effort=medium" "exec" "<prompt: ` + itoa(len(promptsMatch(t, p, 1))) + ` bytes, starts "You are the primary agent of a bearcub conductor run.">"
     log:    primary.log
     (fallback: used when entry 1 fails, cannot start or hits a limit)
     note:   UNVERIFIED: codex is not installed here; flags taken from the codex CLI's documented interface

reviewer:
  1. "claude" "--model" "opus" "--effort" "high" "-p" "<prompt: ` + itoa(len(promptsMatch(t, p, 2))) + ` bytes, starts "You are the reviewer of a bearcub conductor run.">"
     writes: review.md
     log:    review.log
     note:   thinking is passed as --effort (claude --help)
  panel:
    1. "codex" "--model" "gpt-5" "exec" "<prompt: ` + itoa(len(promptsMatch(t, p, 3))) + ` bytes, starts "You are reviewer 1 of 2 in a bearcub panel: several agent...">"
       writes: opinions/1-codex.md
       log:    opinions/1-codex.log
       note:   UNVERIFIED: codex is not installed here; flags taken from the codex CLI's documented interface
    2. "vibe" "--model" "mistral-large" "-p" "<prompt: ` + itoa(len(promptsMatch(t, p, 4))) + ` bytes, starts "You are reviewer 2 of 2 in a bearcub panel: several agent...">"
       writes: opinions/2-vibe.md
       log:    opinions/2-vibe.log

subagent (configured; the runner does not launch it):
  1. vibe, model mistral-large

warnings:
  - harness "codex" is not installed; a step using it cannot start and falls through to the next entry
`
	if got != want {
		// A byte-exact diff for the first mismatch.
		for i := 0; i < len(got) && i < len(want); i++ {
			if got[i] != want[i] {
				t.Fatalf("Render mismatch at byte %d:\n got: %q\nwant: %q", i, got[max(0, i-40):i+40], want[max(0, i-40):i+40])
			}
		}
		t.Fatalf("Render lengths differ: got %d want %d\n--- got ---\n%s\n--- want ---\n%s", len(got), len(want), got, want)
	}
}

// itoa is fmt.Sprint for an int, without importing fmt into the golden string
// helpers twice.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestBuildPrompts(t *testing.T) {
	cfg, err := Parse(exampleTOML)
	if err != nil {
		t.Fatal(err)
	}
	spec := Spec{Name: "widget", Path: "/p/specs/widget/spec.md"}
	prompts := BuildPrompts(cfg, spec, "conductor/widget", "/wt", "/run", "main", "SPEC BODY")
	if !strings.Contains(prompts.Primary, "SPEC BODY") {
		t.Error("primary prompt should inline the spec")
	}
	if !strings.Contains(prompts.Primary, "/p/specs/widget/spec.md") {
		t.Error("primary prompt should name the spec path")
	}
	if !strings.Contains(prompts.Review, "git diff main..HEAD") {
		t.Error("review prompt should name the diff base")
	}
	if !strings.Contains(prompts.Review, "/run/review.md") {
		t.Error("review prompt should name review.md")
	}
	panel := prompts.Panel(2, "vibe", "opinions/2-vibe.md")
	if !strings.Contains(panel, "reviewer 2 of 2") {
		t.Error("panel prompt should number the reviewer")
	}
	if !strings.Contains(panel, "/run/opinions/2-vibe.md") {
		t.Error("panel prompt should name its output file")
	}

	// A huge spec is referenced by path only.
	big := strings.Repeat("x", MaxInlineSpec+1)
	prompts = BuildPrompts(cfg, spec, "conductor/widget", "/wt", "/run", "main", big)
	if strings.Contains(prompts.Primary, strings.Repeat("x", 100)) {
		t.Error("an over-size spec should not be inlined")
	}
	if !strings.Contains(prompts.Primary, "read all of it from") {
		t.Error("an over-size spec should tell the agent to read the file")
	}
}
