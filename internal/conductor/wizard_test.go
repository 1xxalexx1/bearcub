package conductor

import (
	"bufio"
	"bytes"
	"reflect"
	"strings"
	"testing"
)

// wizardEnv builds a Wizard over scripted input and captured output.
func wizardEnv(script string) (Wizard, *bytes.Buffer, *[]byte) {
	var out bytes.Buffer
	var written []byte
	w := Wizard{
		In:       bufio.NewReader(strings.NewReader(script)),
		Out:      &out,
		Detected: []string{"claude", "hermes", "vibe"},
		Existing: Defaults(),
	}
	return w, &out, &written
}

// fullScript fills primary (claude with a vibe fallback), reviewer (hermes
// with a claude panel entry), skips subagent, and sets max_parallel to 2.
const fullScript = "1\n" + // primary harness: claude
	"opus\n" + // model
	"high\n" + // thinking
	"y\n" + // add fallback
	"vibe\n" + // fallback harness
	"\n" + // model: default
	"low\n" + // thinking
	"n\n" + // no more fallbacks
	"hermes\n" + // reviewer harness
	"claude-sonnet\n" + // model
	"\n" + // thinking: none
	"n\n" + // no fallbacks
	"y\n" + // add panel entry
	"claude\n" + // panel harness
	"\n" + // model
	"\n" + // thinking
	"n\n" + // no more panel entries
	"\n" + // subagent: skip
	"2\n" + // max_parallel
	"\n" + // specs_dir: keep
	"y\n" // write

func TestWizardFullRun(t *testing.T) {
	w, out, written := wizardEnv(fullScript)
	target := "/home/u/.config/bearcub/conductor.toml"
	err := w.Run(target, "", func(content []byte) error {
		*written = content
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(*written) == 0 {
		t.Fatal("the wizard should have written")
	}
	cfg, err := Parse(string(*written))
	if err != nil {
		t.Fatalf("written config does not parse: %v\n%s", err, *written)
	}
	primary := cfg.Roles[RolePrimary]
	if len(primary.Entries) != 2 {
		t.Fatalf("primary entries = %d, want 2: %+v", len(primary.Entries), primary.Entries)
	}
	wantFirst := Entry{Harness: "claude", Model: "opus", Thinking: "high"}
	if primary.Entries[0] != wantFirst {
		t.Errorf("primary[0] = %+v, want %+v", primary.Entries[0], wantFirst)
	}
	wantSecond := Entry{Harness: "vibe", Thinking: "low"}
	if primary.Entries[1] != wantSecond {
		t.Errorf("primary[1] = %+v, want %+v", primary.Entries[1], wantSecond)
	}
	reviewer := cfg.Roles[RoleReviewer]
	if len(reviewer.Entries) != 1 || reviewer.Entries[0].Harness != "hermes" || reviewer.Entries[0].Model != "claude-sonnet" {
		t.Errorf("reviewer = %+v", reviewer.Entries)
	}
	if len(reviewer.Panel) != 1 || reviewer.Panel[0].Harness != "claude" {
		t.Errorf("reviewer panel = %+v", reviewer.Panel)
	}
	if cfg.Roles[RoleSubagent].Enabled() {
		t.Error("subagent should be disabled")
	}
	if cfg.MaxParallel != 2 {
		t.Errorf("max_parallel = %d, want 2", cfg.MaxParallel)
	}
	if cfg.SpecsDir != "specs" {
		t.Errorf("specs_dir = %q, want the kept default", cfg.SpecsDir)
	}
	text := out.String()
	for _, want := range []string{
		"Detected agents: claude, hermes, vibe",
		"The new configuration:",
		"Write to " + target,
		"Written to " + target,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("wizard output missing %q:\n%s", want, text)
		}
	}
}

func TestWizardNoWrite(t *testing.T) {
	w, _, written := wizardEnv(fullScript)
	err := w.Run("/target", "", func(content []byte) error {
		*written = content
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The script answers y at the end; replace the last y with n.
	w2, out2, written2 := wizardEnv(strings.TrimSuffix(fullScript, "y\n") + "n\n")
	if err := w2.Run("/target", "", func(content []byte) error {
		*written2 = content
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(*written2) != 0 {
		t.Error("a no answer must not write")
	}
	if !strings.Contains(out2.String(), "Not written.") {
		t.Errorf("output should say not written:\n%s", out2.String())
	}
}

func TestWizardSkipEverything(t *testing.T) {
	// Every role skipped, every value kept: the wizard still offers to
	// write the (near-empty) config.
	script := strings.Repeat("\n", 5) + "\n" + "\n" + "y\n"
	w, out, written := wizardEnv(script)
	w.Existing = Defaults()
	if err := w.Run("/target", "", func(content []byte) error {
		*written = content
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse(string(*written))
	if err != nil {
		t.Fatalf("written config does not parse: %v", err)
	}
	for _, role := range Roles {
		if cfg.Roles[role].Enabled() {
			t.Errorf("%s should be disabled", role)
		}
	}
	if !strings.Contains(out.String(), "primary is disabled") {
		t.Errorf("output should say the role is disabled:\n%s", out.String())
	}
}

func TestWizardNoDetectedAgents(t *testing.T) {
	// With nothing detected the role questions are not asked at all, so the
	// script only answers max_parallel, specs_dir and the write question.
	w, out, written := wizardEnv("\n" + "\n" + "y\n")
	w.Detected = nil
	w.Existing, _ = Parse("max_parallel = 3")
	if err := w.Run("/target", "", func(content []byte) error {
		*written = content
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "No agent is detected on PATH") {
		t.Errorf("output should say nothing is detected:\n%s", out.String())
	}
	// max_parallel keeps its existing value on a blank answer.
	cfg, err := Parse(string(*written))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxParallel != 3 {
		t.Errorf("max_parallel = %d, want the kept 3", cfg.MaxParallel)
	}
}

func TestWizardBadAnswersRetried(t *testing.T) {
	// A bad harness and a bad max_parallel are re-asked, then accepted.
	script := "nope\n9\nclaude\n" + // harness: bad name, bad number, good
		"\n\nn\n" + // model, thinking, no fallbacks
		"\n\n" + // reviewer: skip; subagent: skip
		"-1\n" + // bad max_parallel
		"4\n" + // good
		"\n" + // specs_dir: keep
		"y\n"
	w, out, written := wizardEnv(script)
	if err := w.Run("/target", "", func(content []byte) error {
		*written = content
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "is not one of the detected agents") {
		t.Errorf("output should reject the bad harness:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "max_parallel must be a whole number") {
		t.Errorf("output should reject the bad max_parallel:\n%s", out.String())
	}
	cfg, err := Parse(string(*written))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxParallel != 4 || cfg.Roles[RolePrimary].Entries[0].Harness != "claude" {
		t.Errorf("config = %+v", cfg)
	}
}

func TestWizardGivesUpAfterBadAnswers(t *testing.T) {
	// Three bad harness answers in a row stop the wizard with nothing written.
	script := "nope\nnope\nnope\n"
	w, _, written := wizardEnv(script)
	err := w.Run("/target", "", func(content []byte) error {
		*written = content
		t.Error("write must not be called")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "no usable harness answer") {
		t.Errorf("Run error = %v, want a give-up error", err)
	}
}

func TestWizardInterrupted(t *testing.T) {
	// An EOF mid-question is an interrupted setup: an error, nothing written.
	w, _, written := wizardEnv("claude\n")
	err := w.Run("/target", "", func(content []byte) error {
		*written = content
		t.Error("write must not be called")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "nothing written") {
		t.Errorf("Run error = %v, want an interrupted error", err)
	}
}

func TestWizardDiffAndUnchanged(t *testing.T) {
	// An unchanged config is reported as such, without asking to write.
	existing := Defaults().TOML()
	w, out, written := wizardEnv("\n\n\n\n\n\n\n" + "\n" + "\n")
	if err := w.Run("/target", existing, func(content []byte) error {
		*written = content
		t.Error("write must not be called for an unchanged config")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "already exactly this") {
		t.Errorf("output should say nothing changed:\n%s", out.String())
	}

	// A changed config shows a unified diff before the question.
	w2, out2, written2 := wizardEnv("claude\n\n\nn\n\n\n\n\n\n\n" + "\n" + "\n" + "n\n")
	if err := w2.Run("/target", existing, func(content []byte) error {
		*written2 = content
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	text := out2.String()
	if !strings.Contains(text, "Changes to /target") || !strings.Contains(text, "@@") {
		t.Errorf("output should show a diff:\n%s", text)
	}
	if strings.Contains(text, "+specs_dir") {
		t.Errorf("an unchanged line should not appear as added:\n%s", text)
	}
}

func TestWizardRejectsSecretModel(t *testing.T) {
	// A key-shaped model is refused and re-asked.
	script := "claude\nsk-ant-1234567890abcdef\nopus\n\nn\n" + "\n\n\n\n" + "y\n"
	w, out, written := wizardEnv(script)
	if err := w.Run("/target", "", func(content []byte) error {
		*written = content
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "looks like a credential") {
		t.Errorf("output should refuse the key-shaped model:\n%s", out.String())
	}
	cfg, err := Parse(string(*written))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Roles[RolePrimary].Entries[0].Model != "opus" {
		t.Errorf("model = %q, want the retried opus", cfg.Roles[RolePrimary].Entries[0].Model)
	}
}

func TestWizardDetectedFilter(t *testing.T) {
	known := map[string]bool{"claude": true, "codex": true, "vibe": true, "ghp_1234567890abcdef1234": true}
	missing := map[string]bool{"codex": true}
	got := wizardDetected(known, missing)
	want := []string{"claude", "vibe"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("wizardDetected = %q, want %q", got, want)
	}
}

func TestWizardProjectFileWrite(t *testing.T) {
	// The write callback receives exactly the TOML the summary showed.
	w, out, written := wizardEnv(fullScript)
	err := w.Run("/p/.bearcub/conductor.toml", "", func(content []byte) error {
		*written = content
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), string(*written)[:40]) {
		t.Error("the summary should show what is written")
	}
	// The round trip through Parse is the real guarantee.
	if _, err := Parse(string(*written)); err != nil {
		t.Fatal(err)
	}
}
