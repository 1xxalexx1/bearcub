package keycli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/1xxalexx1/bearcub/internal/secrets"
)

// canary is a fake key. No output of any command may contain it.
const canary = "sk-or-v1-CANARY-0123456789abcdef"

const maskedCanary = "sk-or-…cdef"

type fixture struct {
	env    Env
	stdout *bytes.Buffer
	stderr *bytes.Buffer
	store  *secrets.Memory
}

// newFixture builds an Env with an in-memory store and a presets file at
// path (missing when presetsTOML is empty, which means the defaults).
func newFixture(t *testing.T, presetsTOML string, stdin string) *fixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "presets.toml")
	if presetsTOML != "" {
		if err := os.WriteFile(path, []byte(presetsTOML), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := &fixture{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}, store: secrets.NewMemory()}
	f.env = Env{
		Stdin:       strings.NewReader(stdin),
		Stdout:      f.stdout,
		Stderr:      f.stderr,
		PresetsPath: path,
		Store:       f.store,
		Environ:     []string{"PATH=" + t.TempDir()},
		Timeout:     2 * time.Second,
	}
	return f
}

func (f *fixture) run(args ...string) int {
	return Run(context.Background(), args, f.env)
}

func (f *fixture) output() string { return f.stdout.String() + f.stderr.String() }

const envPresetTOML = `[[preset]]
name = "zen-env"
agent = "opencode"
key_env = "OPENCODE_API_KEY"
key = "env:MY_ZEN_KEY"

[[preset]]
name = "openrouter"
agent = "opencode"
key_env = "OPENROUTER_API_KEY"
key = "keyring"
`

func TestListNoneSet(t *testing.T) {
	f := newFixture(t, "", "")
	if code := f.run("list"); code != exitOK {
		t.Fatalf("list = %d: %s", code, f.output())
	}
	out := f.stdout.String()
	for _, want := range []string{"opencode-zen", "opencode-go", "openrouter", "keyring", "not set"} {
		if !strings.Contains(out, want) {
			t.Fatalf("list lacks %q:\n%s", want, out)
		}
	}
}

func TestSetFromPipeThenListMasked(t *testing.T) {
	f := newFixture(t, "", "  "+canary+"  \nignored second line\n")
	if code := f.run("set", "openrouter"); code != exitOK {
		t.Fatalf("set = %d: %s", code, f.output())
	}
	if want := "stored (" + maskedCanary + ")\n"; f.stdout.String() != want {
		t.Fatalf("set printed %q, want %q", f.stdout.String(), want)
	}
	if got, err := f.store.Get("openrouter"); err != nil || got != canary {
		t.Fatalf("store holds %q, %v; want the trimmed key", got, err)
	}

	f.stdout.Reset()
	if code := f.run("list"); code != exitOK {
		t.Fatalf("list = %d", code)
	}
	if !strings.Contains(f.stdout.String(), maskedCanary) {
		t.Fatalf("list does not show the masked key:\n%s", f.stdout.String())
	}
	if strings.Contains(f.output(), canary) {
		t.Fatal("list printed the full key")
	}
}

func TestSetRefusesEnvPreset(t *testing.T) {
	f := newFixture(t, envPresetTOML, canary+"\n")
	if code := f.run("set", "zen-env"); code != exitError {
		t.Fatalf("set env preset = %d, want %d", code, exitError)
	}
	if !strings.Contains(f.stderr.String(), "Export MY_ZEN_KEY") {
		t.Fatalf("refusal does not tell the user to export the variable:\n%s", f.stderr.String())
	}
	if _, err := f.store.Get("zen-env"); err == nil {
		t.Fatal("a key was stored for an env: preset")
	}
}

func TestSetAtTerminalWithoutReaderRefuses(t *testing.T) {
	f := newFixture(t, "", canary+"\n")
	f.env.IsTTY = true
	if code := f.run("set", "openrouter"); code != exitError {
		t.Fatalf("set at a TTY without a hidden reader = %d, want %d", code, exitError)
	}
	if !strings.Contains(f.stderr.String(), "pipe or redirect") {
		t.Fatalf("no clear refusal:\n%s", f.stderr.String())
	}
	if _, err := f.store.Get("openrouter"); err == nil {
		t.Fatal("a key was stored without a hidden reader")
	}
}

// fakeHidden returns a ReadHidden that yields input once and records calls.
func fakeHidden(input string, calls *int) func() ([]byte, error) {
	return func() ([]byte, error) {
		*calls++
		return []byte(input), nil
	}
}

func TestSetAtTerminalStoresKeyWithoutEcho(t *testing.T) {
	f := newFixture(t, "", "")
	f.env.IsTTY = true
	calls := 0
	f.env.ReadHidden = fakeHidden("  "+canary+"  ", &calls)
	if code := f.run("set", "openrouter"); code != exitOK {
		t.Fatalf("interactive set = %d: %s", code, f.output())
	}
	if calls != 1 {
		t.Fatalf("hidden reader called %d times, want 1", calls)
	}
	if got, err := f.store.Get("openrouter"); err != nil || got != canary {
		t.Fatalf("store holds %q, %v; want the trimmed key", got, err)
	}
	if want := "Key for openrouter: \n"; f.stderr.String() != want {
		t.Fatalf("stderr = %q, want the prompt and a newline", f.stderr.String())
	}
	if want := "stored (" + maskedCanary + ")\n"; f.stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", f.stdout.String(), want)
	}
	if strings.Contains(f.output(), canary) {
		t.Fatalf("the typed key was echoed:\n%s", f.output())
	}
}

func TestSetAtTerminalRefusesEmptyInput(t *testing.T) {
	for _, in := range []string{"", "   ", "sk-a b"} {
		f := newFixture(t, "", "")
		f.env.IsTTY = true
		calls := 0
		f.env.ReadHidden = fakeHidden(in, &calls)
		if code := f.run("set", "openrouter"); code != exitError {
			t.Fatalf("interactive input %q = %d, want refusal", in, code)
		}
		if _, err := f.store.Get("openrouter"); err == nil {
			t.Fatalf("interactive input %q stored a key", in)
		}
		if strings.Contains(f.output(), in) && strings.TrimSpace(in) != "" {
			t.Fatalf("refusal echoed the input %q:\n%s", in, f.output())
		}
	}
}

func TestSetAtTerminalReadErrorStoresNothing(t *testing.T) {
	f := newFixture(t, "", "")
	f.env.IsTTY = true
	f.env.ReadHidden = func() ([]byte, error) { return nil, os.ErrClosed }
	if code := f.run("set", "openrouter"); code != exitError {
		t.Fatalf("read error = %d, want %d", code, exitError)
	}
	if _, err := f.store.Get("openrouter"); err == nil {
		t.Fatal("a key was stored after a read error")
	}
}

func TestSetRefusesEmptyAndSpacedInput(t *testing.T) {
	for _, in := range []string{"", "   \n", "\n", "sk-a b\n"} {
		f := newFixture(t, "", in)
		if code := f.run("set", "openrouter"); code != exitError {
			t.Fatalf("set with input %q = %d, want refusal", in, code)
		}
		if _, err := f.store.Get("openrouter"); err == nil {
			t.Fatalf("input %q stored a key", in)
		}
	}
}

// Control and format characters hidden in a key are refused, and the error
// does not echo the key.
func TestSetRefusesControlAndFormatCharacters(t *testing.T) {
	for _, in := range []string{
		"sk-abc\x1b]52;c;QUJD\x07def\n",
		"sk-abc\u202edef\n",
		"sk-abc\u200bdef\n",
		"sk-abc\u009bdef\n",
		"sk-abc\x9bdef\n",
		"sk-abc\x7fdef\n",
	} {
		f := newFixture(t, "", in)
		if code := f.run("set", "openrouter"); code != exitError {
			t.Fatalf("set with input %q = %d, want refusal", in, code)
		}
		if _, err := f.store.Get("openrouter"); err == nil {
			t.Fatalf("input %q stored a key", in)
		}
		if strings.Contains(f.output(), "abc") {
			t.Fatalf("refusal echoed the key:\n%s", f.output())
		}
	}
}

func TestSetUnknownPresetDoesNotEchoArgument(t *testing.T) {
	f := newFixture(t, "", canary+"\n")
	if code := f.run("set", canary); code != exitError {
		t.Fatalf("set with a key as the name = %d, want refusal", code)
	}
	if strings.Contains(f.output(), canary) {
		t.Fatalf("the pasted key was echoed:\n%s", f.output())
	}
}

func TestDeleteWithYes(t *testing.T) {
	f := newFixture(t, "", canary+"\n")
	if code := f.run("set", "openrouter"); code != exitOK {
		t.Fatalf("set = %d", code)
	}
	f.stdout.Reset()
	if code := f.run("delete", "openrouter", "--yes"); code != exitOK {
		t.Fatalf("delete = %d: %s", code, f.output())
	}
	if _, err := f.store.Get("openrouter"); err == nil {
		t.Fatal("key still stored after delete")
	}
	if !strings.Contains(f.stdout.String(), "deleted") {
		t.Fatalf("delete output: %q", f.stdout.String())
	}
	f.stdout.Reset()
	if code := f.run("delete", "openrouter", "--yes"); code != exitOK || !strings.Contains(f.stdout.String(), "nothing to delete") {
		t.Fatalf("second delete = %d: %q", code, f.stdout.String())
	}
}

func TestDeleteNeedsConfirmation(t *testing.T) {
	f := newFixture(t, "", canary+"\n")
	f.run("set", "openrouter")
	if code := f.run("delete", "openrouter"); code != exitError {
		t.Fatalf("delete without --yes = %d, want refusal", code)
	}
	if _, err := f.store.Get("openrouter"); err != nil {
		t.Fatal("key deleted without confirmation")
	}
}

func TestDeleteAtTerminalPromptAnswers(t *testing.T) {
	f := newFixture(t, "", canary+"\n")
	f.run("set", "openrouter")
	f.env.IsTTY = true
	f.env.Stdin = strings.NewReader("n\n")
	if code := f.run("delete", "openrouter"); code != exitOK {
		t.Fatalf("declined delete = %d", code)
	}
	if _, err := f.store.Get("openrouter"); err != nil {
		t.Fatal("key deleted after answering no")
	}
	f.env.Stdin = strings.NewReader("yes\n")
	if code := f.run("delete", "openrouter"); code != exitOK {
		t.Fatalf("confirmed delete = %d", code)
	}
	if _, err := f.store.Get("openrouter"); err == nil {
		t.Fatal("key kept after answering yes")
	}
}

func TestDeleteRefusesEnvPreset(t *testing.T) {
	f := newFixture(t, envPresetTOML, "")
	if code := f.run("delete", "zen-env", "--yes"); code != exitError {
		t.Fatalf("delete env preset = %d, want refusal", code)
	}
}

func TestListEnvSourceStatus(t *testing.T) {
	f := newFixture(t, envPresetTOML, "")
	f.env.Environ = append(f.env.Environ, "MY_ZEN_KEY="+canary)
	f.run("list")
	out := f.stdout.String()
	if !strings.Contains(out, "env:MY_ZEN_KEY") || !strings.Contains(out, "set ("+maskedCanary+")") {
		t.Fatalf("env source not shown as set:\n%s", out)
	}
	if strings.Contains(out, canary) {
		t.Fatal("list printed the env var value")
	}

	f.stdout.Reset()
	f.env.Environ = []string{"PATH=" + t.TempDir()}
	f.run("list")
	if !strings.Contains(f.stdout.String(), "env var missing") {
		t.Fatalf("missing env var not reported:\n%s", f.stdout.String())
	}
}

func TestTestMissingBinaryWithEmptyPath(t *testing.T) {
	f := newFixture(t, "", canary+"\n")
	f.run("set", "openrouter")
	f.env.Environ = []string{"PATH="}
	if code := f.run("test", "openrouter"); code != exitError {
		t.Fatalf("test with no agent on PATH = %d, want %d", code, exitError)
	}
	if !strings.Contains(f.stderr.String(), "not on PATH") {
		t.Fatalf("missing binary not reported:\n%s", f.stderr.String())
	}
}

func TestTestMissingKeyIsReported(t *testing.T) {
	f := newFixture(t, "", "")
	if code := f.run("test", "openrouter"); code != exitError {
		t.Fatalf("test with no key = %d, want %d", code, exitError)
	}
	if !strings.Contains(f.stderr.String(), "no key stored") {
		t.Fatalf("missing key not reported:\n%s", f.stderr.String())
	}
}

// writeFakeAgent puts an "opencode" shell script in dir. It exits 0 only when
// OPENROUTER_API_KEY is non-empty, and prints extra, which lets a test show
// that the agent's output is not passed on.
func writeFakeAgent(t *testing.T, dir, extra string) {
	t.Helper()
	script := "#!/bin/sh\n" +
		"[ -n \"$OPENROUTER_API_KEY\" ] || exit 3\n" +
		extra + "\n" +
		"echo ok\n"
	if err := os.WriteFile(filepath.Join(dir, "opencode"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestTestWithFakeAgentOnPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake agent is a shell script")
	}
	dir := t.TempDir()
	writeFakeAgent(t, dir, "")
	f := newFixture(t, "", canary+"\n")
	f.run("set", "openrouter")
	f.env.Environ = []string{"PATH=" + dir}
	if code := f.run("test", "openrouter"); code != exitOK {
		t.Fatalf("test = %d: stdout %q stderr %q", code, f.stdout.String(), f.stderr.String())
	}
	if !strings.Contains(f.stdout.String(), "exited 0") {
		t.Fatalf("test output: %q", f.stdout.String())
	}
	if strings.Contains(f.output(), canary) {
		t.Fatal("test printed the key")
	}
}

func TestTestFailsWhenKeyNotInAgentEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake agent is a shell script")
	}
	dir := t.TempDir()
	writeFakeAgent(t, dir, "")
	f := newFixture(t, "", "")
	// No key is stored and no env var is set, so `test` fails before running.
	f.env.Environ = []string{"PATH=" + dir}
	if code := f.run("test", "openrouter"); code != exitError {
		t.Fatalf("test without key = %d", code)
	}
}

func TestTestTimesOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake agent is a shell script")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nwhile :; do :; done\n"
	if err := os.WriteFile(filepath.Join(dir, "opencode"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, "", canary+"\n")
	f.run("set", "openrouter")
	f.env.Environ = []string{"PATH=" + dir}
	f.env.Timeout = 200 * time.Millisecond
	if code := f.run("test", "openrouter"); code != exitError {
		t.Fatalf("hung agent = %d, want %d", code, exitError)
	}
	if !strings.Contains(f.stderr.String(), "did not exit") {
		t.Fatalf("timeout not reported:\n%s", f.stderr.String())
	}
}

// TestNoCommandLeaksTheKey runs every command with the key in the store and
// in an env var, and with an agent that prints its own environment. The key
// must not appear in stdout or stderr.
func TestNoCommandLeaksTheKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake agent is a shell script")
	}
	dir := t.TempDir()
	writeFakeAgent(t, dir, "echo \"$OPENROUTER_API_KEY\"; env")
	f := newFixture(t, envPresetTOML, canary+"\n")
	f.env.Environ = []string{"PATH=" + dir, "MY_ZEN_KEY=" + canary, "OPENROUTER_API_KEY=" + canary}

	cmds := [][]string{
		{"list"},
		{"set", "openrouter"},
		{"list"},
		{"test", "openrouter"},
		{"test", "zen-env"},
		{"set", "zen-env"},
		{"delete", "openrouter", "--yes"},
		{"delete", "zen-env", "--yes"},
		{"help"},
	}
	for _, args := range cmds {
		f.stdout.Reset()
		f.stderr.Reset()
		f.env.Stdin = strings.NewReader(canary + "\n")
		f.run(args...)
		if strings.Contains(f.output(), canary) {
			t.Fatalf("%v leaked the key:\n%s", args, f.output())
		}
	}

	// The same commands at a terminal, with the key typed through the hidden reader.
	f.env.IsTTY = true
	f.env.ReadHidden = func() ([]byte, error) { return []byte(canary), nil }
	for _, args := range cmds {
		f.stdout.Reset()
		f.stderr.Reset()
		f.run(args...)
		if strings.Contains(f.output(), canary) {
			t.Fatalf("%v at a terminal leaked the key:\n%s", args, f.output())
		}
	}
}

func TestUsageAndUnknownCommands(t *testing.T) {
	f := newFixture(t, "", "")
	if code := f.run("help"); code != exitOK || !strings.Contains(f.stdout.String(), "bearcub key set") {
		t.Fatalf("help = %d: %q", code, f.stdout.String())
	}
	if code := f.run(); code != exitError {
		t.Fatalf("no args = %d, want usage error", code)
	}
	f.stderr.Reset()
	if code := f.run(canary); code != exitError || strings.Contains(f.stderr.String(), canary) {
		t.Fatalf("unknown command = %d, stderr %q: must fail without echoing", code, f.stderr.String())
	}
	if code := f.run("list", "extra"); code != exitError {
		t.Fatalf("list with extra arg = %d", code)
	}
}

// Env extras show their names in list, never their values.
func TestListShowsEnvNamesOnly(t *testing.T) {
	const extraValue = "https://openrouter.ai/api"
	f := newFixture(t, `[[preset]]
name = "claude-openrouter"
agent = "claude"
key_env = "ANTHROPIC_AUTH_TOKEN"
key = "keyring"
env = { ANTHROPIC_BASE_URL = "`+extraValue+`" }
`, "")
	if code := f.run("list"); code != exitOK {
		t.Fatalf("list exit %d: %s", code, f.output())
	}
	out := f.stdout.String()
	if !strings.Contains(out, "env for claude-openrouter: ANTHROPIC_BASE_URL") {
		t.Fatalf("env names not listed:\n%s", out)
	}
	if strings.Contains(out, extraValue) {
		t.Fatalf("list printed an env value:\n%s", out)
	}
}
