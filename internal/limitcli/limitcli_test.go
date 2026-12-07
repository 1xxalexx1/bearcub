package limitcli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/resume"
)

// now is the reference time of every test (passed as --now).
const nowFlag = "2026-11-30T14:00:00Z"

// run executes limit-check with args and stdin, and returns the exit code and
// the two output streams. env is the default Env with the given config and agents.
func run(t *testing.T, args []string, stdin string, cfg resume.Config, custom []agents.Spec) (int, string, string) {
	t.Helper()
	// Clock-only resets are read in local time, so the expectations below
	// hold on any machine only when the local zone is UTC.
	prev := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = prev })
	var out, errw bytes.Buffer
	code := Run(args, Env{
		Stdin:  strings.NewReader(stdin),
		Stdout: &out,
		Stderr: &errw,
		Config: cfg,
		Custom: custom,
		Now:    func() time.Time { return time.Date(2026, 11, 30, 14, 0, 0, 0, time.UTC) },
	})
	return code, out.String(), errw.String()
}

// verdictOf runs the command with the shared default config and returns the first output line.
func verdictOf(t *testing.T, args []string, stdin string) string {
	t.Helper()
	code, out, errw := run(t, args, stdin, resume.Defaults(), nil)
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errw)
	}
	first, _, _ := strings.Cut(out, "\n")
	return first
}

// claudeScreen is a claude screen with the limit line above its input box.
func claudeScreen(limit string) string {
	return "⏺ Reading the config file now.\n\n" + limit + "\n" +
		"╭────────────────────────────────────────────╮\n" +
		"│ > Try \"fix the failing build\"              │\n" +
		"╰────────────────────────────────────────────╯\n" +
		"  ? for shortcuts\n"
}

// pad is n output lines, which push a line above the status area.
func pad(n int) string { return strings.Repeat("output line\n", n) }

func TestPTYVerdicts(t *testing.T) {
	cases := []struct {
		name   string
		agent  []string
		screen string
		want   string
		code   int
	}{
		{"claude reset in status area", []string{"--agent", "claude"},
			claudeScreen("  ⎿  You've hit your limit · resets 3pm"),
			"limit: would resume at 2026-11-30T15:01:00Z (reset time from the text, plus 1m jitter)", exitLimit},
		{"claude no reset time", []string{"--agent", "claude"},
			claudeScreen("  ⎿  You've hit your limit"),
			"limit: would resume after fallback wait 30m", exitLimit},
		{"claude monthly spend wall", []string{"--agent", "claude"},
			claudeScreen("  ⎿  You've hit your monthly spend limit"),
			"spend cap: would not resume", exitSpend},
		{"spend wall above the status area still wins", []string{"--agent", "claude"},
			"Your organization is out of usage credits.\n" + pad(9) + claudeScreen("  ⎿  You've hit your limit · resets 3pm"),
			"spend cap: would not resume", exitSpend},
		{"choice prompt under the limit", []string{"--agent", "claude"},
			claudeScreen("  ⎿  You've hit your limit · resets 3pm") + "❯ 1. Yes\n  2. No\n",
			"limit, but a choice prompt is showing: would not resume yet", exitLimit},
		{"limit above the status area is not read", []string{"--agent", "claude"},
			"  ⎿  You've hit your limit · resets 3pm\n" + pad(9) + "  ? for shortcuts\n",
			"no limit detected", exitOK},
		{"codex error cell", []string{"--agent", "codex"},
			"• Running go test ./...\n■ rate limit reached, in 1h 30m\n",
			"limit: would resume at 2026-11-30T15:31:00Z (reset time from the text, plus 1m jitter)", exitLimit},
		{"plain screen", []string{"--agent", "claude"},
			"hello\nworld\n", "no limit detected", exitOK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			args := append(append([]string{}, c.agent...), "--now", nowFlag, "--exit-code")
			code, out, errw := run(t, args, c.screen, resume.Defaults(), nil)
			if code != c.code {
				t.Fatalf("exit %d, want %d (stderr %q)", code, c.code, errw)
			}
			first, _, _ := strings.Cut(out, "\n")
			if first != c.want {
				t.Fatalf("verdict %q, want %q\nfull output:\n%s", first, c.want, out)
			}
		})
	}
}

func TestPTYDetailLines(t *testing.T) {
	code, out, _ := run(t, []string{"--agent", "claude", "--now", nowFlag}, claudeScreen("  ⎿  You've hit your limit · resets 3pm"), resume.Defaults(), nil)
	if code != exitOK {
		t.Fatalf("exit %d without --exit-code", code)
	}
	for _, want := range []string{
		"rule: ", "(builtin)", `matched: "You've hit your limit"`,
		"line: 3", "status area: lines 1-7",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestMessageAndErrorModes(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		input string
		want  string
	}{
		{"hermes lead and clock", []string{"--agent", "hermes", "--mode", "message"},
			"Gemini is rate-limiting requests right now\nLimit resets at 15:42 (in 2h 05m).",
			"limit: would resume at 2026-11-30T15:43:00Z (reset time from the text, plus 1m jitter)"},
		{"hermes billing message", []string{"--agent", "hermes", "--mode", "message"},
			"Billing or credits exhausted: the account is out of credit.",
			"spend cap: would not resume"},
		{"hermes fenced code is not read", []string{"--agent", "hermes", "--mode", "message"},
			"```\nGemini is rate-limiting requests right now\n```",
			"no limit detected"},
		{"claude has no message rule", []string{"--agent", "claude", "--mode", "message"},
			"You've hit your limit · resets 3pm",
			"no limit detected"},
		{"vibe error budget", []string{"--agent", "vibe", "--mode", "error"},
			"acp: rpc error -32603: Vibe budget exhausted.",
			"spend cap: would not resume"},
		{"vibe error 429 gave up", []string{"--agent", "vibe", "--mode", "error"},
			"acp: rpc error -31001: Rate limit exceeded for mistral (model: example-model).",
			"limit: would resume after fallback wait 30m"},
		{"vibe prose about the limit is not an event", []string{"--agent", "vibe", "--mode", "error"},
			"I renamed Rate limit exceeded for mistral (model: example-model) in exceptions.py",
			"no limit detected"},
		{"claude error with reset", []string{"--agent", "claude", "--mode", "error"},
			"You've hit your limit · resets 3pm",
			"limit: would resume at 2026-11-30T15:01:00Z (reset time from the text, plus 1m jitter)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := verdictOf(t, append(c.args, "--now", nowFlag), c.input)
			if got != c.want {
				t.Fatalf("verdict %q, want %q", got, c.want)
			}
		})
	}
}

func TestMessageModeNoteForOtherAgents(t *testing.T) {
	_, out, _ := run(t, []string{"--agent", "claude", "--mode", "message", "--now", nowFlag}, "You've hit your limit", resume.Defaults(), nil)
	if !strings.Contains(out, "note: message mode reads hermes's final message only") {
		t.Fatalf("no note for claude in message mode:\n%s", out)
	}
}

func TestVerboseReasons(t *testing.T) {
	screen := "  I said usage limit reached in prose\n" +
		"| usage limit reached | 2 |\n" +
		"⎿  You've hit your fast limit · resets 3pm\n" +
		"⎿  API Error: 429 retrying in 5s\n" +
		"⎿  usage limit reached 80%\n" +
		"  ⎿  You've hit your limit · resets 3pm\n" +
		"  ? for shortcuts\n"
	code, out, _ := run(t, []string{"--agent", "claude", "--verbose", "--now", nowFlag}, screen, resume.Defaults(), nil)
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"prefix rule", "table", "fast", "retry", "informational", "considered:"} {
		if !strings.Contains(out, want) {
			t.Errorf("verbose output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "line 6") || !strings.Contains(out, "accepted") {
		t.Errorf("accepted line not listed:\n%s", out)
	}
}

func TestVerboseOutsideStatusArea(t *testing.T) {
	screen := "  ⎿  You've hit your limit · resets 3pm\n" + pad(9) + "  ? for shortcuts\n"
	_, out, _ := run(t, []string{"--agent", "claude", "--verbose", "--now", nowFlag}, screen, resume.Defaults(), nil)
	if !strings.Contains(out, "rejected: outside status area") {
		t.Fatalf("line above the status area not reported:\n%s", out)
	}
}

func TestVerboseRedactsSecrets(t *testing.T) {
	const token = "sk-ant-api03-Zq8LmN2pRs5TuVw7XyBc4DfGh1JkLm9Np"
	screen := claudeScreen("  ⎿  You've hit your limit · resets 3pm key " + token)
	_, out, _ := run(t, []string{"--agent", "claude", "--verbose", "--now", nowFlag}, screen, resume.Defaults(), nil)
	if strings.Contains(out, token) {
		t.Fatalf("token echoed in verbose output:\n%s", out)
	}
}

func TestEscapesAreStripped(t *testing.T) {
	screen := claudeScreen("\x1b[31m  ⎿  You've hit your limit · resets 3pm\x1b[0m")
	got := verdictOf(t, []string{"--agent", "claude", "--now", nowFlag}, screen)
	if !strings.HasPrefix(got, "limit: would resume at 2026-11-30T15:01:00Z") {
		t.Fatalf("escape-wrapped limit not read: %q", got)
	}
}

func TestConfigPatternAndFamily(t *testing.T) {
	cfg, err := resume.Parse("[resume]\nenabled = true\n[[resume.pattern]]\nagent = \"*\"\nregex = \"team quota reached\"\n")
	if err != nil {
		t.Fatal(err)
	}
	code, out, _ := run(t, []string{"--agent", "claude", "--now", nowFlag, "--exit-code"}, "team quota reached for March\n", cfg, nil)
	if code != exitLimit {
		t.Fatalf("config pattern: exit %d, output %s", code, out)
	}
	if !strings.Contains(out, "rule: ") || !strings.Contains(out, "(config)") {
		t.Fatalf("config pattern not named as config:\n%s", out)
	}

	// A custom agent with family = "claude" is read by the claude rules: a bare
	// "Error: 429" line is not a claude limit.
	const bare429 = "⎿  Error: 429 Too Many Requests\n"
	withFamily := []agents.Spec{{Name: "claude-work", Binary: "/opt/work/wrap", Family: "claude", Custom: true}}
	code, out, _ = run(t, []string{"--agent", "claude-work", "--now", nowFlag, "--exit-code"}, bare429, resume.Defaults(), withFamily)
	if code != exitOK || !strings.HasPrefix(out, "no limit detected") {
		t.Fatalf("family claude: exit %d, output %q", code, out)
	}
	// Without a family, the wrapper gets the generic rules, which include that line.
	noFamily := []agents.Spec{{Name: "mywrap", Binary: "/usr/local/bin/mywrap", Custom: true}}
	code, out, _ = run(t, []string{"--agent", "mywrap", "--now", nowFlag, "--exit-code"}, bare429, resume.Defaults(), noFamily)
	if code != exitLimit || !strings.HasPrefix(out, "limit: would resume after fallback wait 30m") {
		t.Fatalf("no family: exit %d, output %q", code, out)
	}
	// A binary named like a built-in is read by that family.
	byBase := []agents.Spec{{Name: "claude-alt", Binary: "/home/me/bin/claude", Custom: true}}
	code, _, _ = run(t, []string{"--agent", "claude-alt", "--now", nowFlag, "--exit-code"}, bare429, resume.Defaults(), byBase)
	if code != exitOK {
		t.Fatalf("binary basename claude: exit %d, want the claude rules", code)
	}
}

func TestUsageErrors(t *testing.T) {
	cases := map[string][]string{
		"no agent":         {"--now", nowFlag},
		"unknown agent":    {"--agent", "nosuch", "--now", nowFlag},
		"bad mode":         {"--agent", "claude", "--mode", "json"},
		"bad now":          {"--agent", "claude", "--now", "tomorrow"},
		"two files":        {"--agent", "claude", "a.txt", "b.txt"},
		"unknown flag":     {"--agent", "claude", "--nope"},
		"missing flag arg": {"--agent"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			code, out, errw := run(t, args, "", resume.Defaults(), nil)
			if code != exitUsage {
				t.Fatalf("exit %d, want 2 (stdout %q, stderr %q)", code, out, errw)
			}
			if errw == "" {
				t.Fatal("no message on stderr")
			}
		})
	}
}

func TestHelpExitsZero(t *testing.T) {
	code, out, _ := run(t, []string{"--help"}, "", resume.Defaults(), nil)
	if code != exitOK || !strings.Contains(out, "usage: bearcub limit-check") {
		t.Fatalf("help: exit %d, %q", code, out)
	}
}

func TestReadErrors(t *testing.T) {
	code, _, errw := run(t, []string{"--agent", "claude", "testdata/no-such-file.txt"}, "", resume.Defaults(), nil)
	if code != exitRead || errw == "" {
		t.Fatalf("missing file: exit %d, stderr %q", code, errw)
	}
}

func TestInputFileAndStdinDash(t *testing.T) {
	code, out, _ := run(t, []string{"--agent", "claude", "--now", nowFlag, "testdata/claude_boxed_resume.txt"}, "", resume.Defaults(), nil)
	if code != exitOK || !strings.HasPrefix(out, "limit: would resume at 2026-11-30T15:01:00Z") {
		t.Fatalf("file input: exit %d, %q", code, out)
	}
	code, out, _ = run(t, []string{"--agent", "codex", "--now", nowFlag, "testdata/codex_cell.txt"}, "", resume.Defaults(), nil)
	if code != exitOK || !strings.HasPrefix(out, "limit: would resume at 2026-11-30T15:31:00Z") {
		t.Fatalf("codex fixture: exit %d, %q", code, out)
	}
	first := verdictOf(t, []string{"--agent", "claude", "--now", nowFlag, "-"}, claudeScreen("  ⎿  You've hit your limit"))
	if first != "limit: would resume after fallback wait 30m" {
		t.Fatalf("stdin dash: %q", first)
	}
	// Flags may follow FILE.
	code, out, _ = run(t, []string{"testdata/claude_boxed_resume.txt", "--agent", "claude", "--now", nowFlag, "--exit-code"}, "", resume.Defaults(), nil)
	if code != exitLimit || !strings.Contains(out, "line: 3") {
		t.Fatalf("flags after FILE: exit %d, %q", code, out)
	}
}

func TestInputCap(t *testing.T) {
	over := strings.Repeat("a", MaxInput+1)
	code, out, errw := run(t, []string{"--agent", "claude"}, over, resume.Defaults(), nil)
	if code != exitRead || out != "" || !strings.Contains(errw, "larger than") {
		t.Fatalf("over cap: exit %d, stdout %q, stderr %q", code, out, errw)
	}
	exact := strings.Repeat("a", MaxInput)
	code, out, _ = run(t, []string{"--agent", "claude"}, exact, resume.Defaults(), nil)
	if code != exitOK || !strings.HasPrefix(out, "no limit detected") {
		t.Fatalf("at cap: exit %d, %q", code, out)
	}
}

func TestExitCodeOffByDefault(t *testing.T) {
	code, _, _ := run(t, []string{"--agent", "claude", "--now", nowFlag}, claudeScreen("  ⎿  You've hit your monthly spend limit"), resume.Defaults(), nil)
	if code != exitOK {
		t.Fatalf("spend without --exit-code: exit %d, want 0", code)
	}
}

// TestNowIsReadInLocalTime: a clock-only reset is read in local time, the zone
// the UI reads it in. --now is converted to it, and --tz names another zone.
// 13:00Z is 14:00 in Bratislava, so "resets 3pm" is 15:00 there.
func TestNowIsReadInLocalTime(t *testing.T) {
	screen := claudeScreen("  ⎿  You've hit your limit · resets 3pm")
	const want = "limit: would resume at 2026-11-30T15:01:00+01:00 (reset time from the text, plus 1m jitter)"
	if got := verdictOf(t, []string{"--agent", "claude", "--now", "2026-11-30T13:00:00Z", "--tz", "Europe/Bratislava"}, screen); got != want {
		t.Fatalf("--tz: verdict %q, want %q", got, want)
	}
	if got := verdictOf(t, []string{"--agent", "claude", "--now", "2026-11-30T13:00:00Z", "--tz", "UTC"}, screen); got != "limit: would resume at 2026-11-30T15:01:00Z (reset time from the text, plus 1m jitter)" {
		t.Fatalf("--tz UTC: verdict %q", got)
	}
	code, _, errw := run(t, []string{"--agent", "claude", "--now", nowFlag, "--tz", "Mars/Olympus"}, screen, resume.Defaults(), nil)
	if code != exitUsage || !strings.Contains(errw, "--tz") {
		t.Fatalf("unknown zone: exit %d, stderr %q", code, errw)
	}
}

// TestClockUsesLocalZoneWithoutTZ: with no --tz, the clock is read in
// time.Local (the zone the UI uses).
func TestClockUsesLocalZoneWithoutTZ(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Bratislava")
	if err != nil {
		t.Fatal(err)
	}
	prev := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = prev })
	var out, errw bytes.Buffer
	code := Run([]string{"--agent", "claude", "--now", "2026-11-30T13:00:00Z"}, Env{
		Stdin:  strings.NewReader(claudeScreen("  ⎿  You've hit your limit · resets 3pm")),
		Stdout: &out, Stderr: &errw,
		Config: resume.Defaults(),
		Now:    time.Now,
	})
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errw.String())
	}
	if first, _, _ := strings.Cut(out.String(), "\n"); first != "limit: would resume at 2026-11-30T15:01:00+01:00 (reset time from the text, plus 1m jitter)" {
		t.Fatalf("verdict %q", first)
	}
}

// TestTurnFileMakesSpendRuleMatchTheUI: chatLimit reads the whole turn for a
// spend line. --turn gives that text; without it the note says the earlier
// turn is not checked.
func TestTurnFileMakesSpendRuleMatchTheUI(t *testing.T) {
	turn := filepath.Join(t.TempDir(), "turn.txt")
	if err := os.WriteFile(turn, []byte("Billing or credits exhausted: the account is out of credit.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const input = "OpenRouter rate-limited every one of 5 attempts — its usage limit resets in ~5h."
	args := []string{"--agent", "hermes", "--mode", "message", "--now", nowFlag}

	_, out, _ := run(t, append(append([]string{}, args...), "--turn", turn), input, resume.Defaults(), nil)
	if first, _, _ := strings.Cut(out, "\n"); first != verdictSpend {
		t.Fatalf("with --turn: verdict %q, want the spend cap\n%s", first, out)
	}

	_, out, _ = run(t, args, input, resume.Defaults(), nil)
	if first, _, _ := strings.Cut(out, "\n"); first == verdictSpend {
		t.Fatalf("without --turn: spend read from nowhere\n%s", out)
	}
	if !strings.Contains(out, "note: spend earlier in the turn is not checked (use --turn)") {
		t.Fatalf("no --turn note:\n%s", out)
	}

	errTurn := filepath.Join(t.TempDir(), "turn.txt")
	if err := os.WriteFile(errTurn, []byte("Vibe budget exhausted.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ := run(t, []string{"--agent", "vibe", "--mode", "error", "--turn", errTurn, "--exit-code", "--now", nowFlag},
		"acp: rpc error -31001: Rate limit exceeded for mistral (model: example-model).", resume.Defaults(), nil)
	if code != exitSpend {
		t.Fatalf("error mode with --turn: exit %d, want %d\n%s", code, exitSpend, out)
	}
}

// TestTurnFileErrors: --turn needs a file, not stdin.
func TestTurnFileErrors(t *testing.T) {
	code, _, errw := run(t, []string{"--agent", "hermes", "--mode", "message", "--turn", "-"}, "x", resume.Defaults(), nil)
	if code != exitUsage || !strings.Contains(errw, "--turn") {
		t.Fatalf("--turn -: exit %d, stderr %q", code, errw)
	}
}

// TestBareCRReturnsToLineStart: a spinner that redraws with a bare CR is one
// line, the text after the last CR. CRLF is still a line end.
func TestBareCRReturnsToLineStart(t *testing.T) {
	if got := overwriteCR("⠋ Thinking\r⠙ Thinking"); got != "⠙ Thinking" {
		t.Fatalf("overwriteCR = %q", got)
	}
	if got := overwriteCR("a\r\nb\r\n"); got != "a\nb\n" {
		t.Fatalf("CRLF: overwriteCR = %q", got)
	}
	screen := "⠋ Thinking\r⠙ Thinking\n" + claudeScreen("  ⎿  You've hit your limit · resets 3pm")
	code, out, _ := run(t, []string{"--agent", "claude", "--verbose", "--now", nowFlag}, screen, resume.Defaults(), nil)
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if n := strings.Count(out, "Thinking"); n != 1 {
		t.Fatalf("spinner redraw listed %d times, want 1:\n%s", n, out)
	}
	if !strings.Contains(out, `"⠙ Thinking"`) {
		t.Fatalf("last redraw not kept:\n%s", out)
	}
}

// TestVerboseNoLimitTextAboveStatusArea: a line above the status area that
// holds no limit text is not "rejected"; it has no limit text.
func TestVerboseNoLimitTextAboveStatusArea(t *testing.T) {
	screen := "  Thinking about the config\n" + pad(9) + "  ? for shortcuts\n"
	_, out, _ := run(t, []string{"--agent", "claude", "--verbose", "--now", nowFlag}, screen, resume.Defaults(), nil)
	if !strings.Contains(out, "no limit text (outside status area)") {
		t.Fatalf("plain line above the area not labelled:\n%s", out)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "Thinking about") && strings.Contains(l, "rejected") {
			t.Fatalf("plain line reported as rejected: %s", l)
		}
	}
}

// TestOverwriteCRIsATerminal: a bare CR returns to column 0 and the text after
// it overwrites in place; a CR before a line feed is just the line end.
func TestOverwriteCRIsATerminal(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Loooong\rshort", "shortng"},
		{"abc\rxy", "xyc"},
		{"abc\rxyz", "xyz"},
		{"\rab", "ab"},
		{"ab\r", "ab"},
		{"a\r\nb\r\n", "a\nb\n"},
		{"a\r\r\nb", "a\nb"},
		{"⠋ Thinking\r⠙ Thinking", "⠙ Thinking"},
		{"ж\rab", "ab"},
	}
	for _, c := range cases {
		if got := overwriteCR(c.in); got != c.want {
			t.Errorf("overwriteCR(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestCRLineEndKeepsLimit: a Codex error cell ending in "\r\r\n" (the review
// repro) is still a limit, and the line is not erased by its CRs.
func TestCRLineEndKeepsLimit(t *testing.T) {
	in := "■ usage limit reached, try again in 2h\r\r\n"
	if got := overwriteCR(in); got != "■ usage limit reached, try again in 2h\n" {
		t.Fatalf("overwriteCR = %q", got)
	}
	code, out, _ := run(t, []string{"--agent", "codex", "--exit-code", "--now", nowFlag}, in, resume.Defaults(), nil)
	if code != exitLimit {
		t.Fatalf("exit %d, want %d:\n%s", code, exitLimit, out)
	}
	if !strings.Contains(out, "limit:") {
		t.Fatalf("no limit verdict:\n%s", out)
	}
}

// TestResumeVerdictFlooredReset: a reset under MinResetWait away is scheduled
// at the minimum plus jitter, and the verdict says so; a reset further off
// names the reset time as before.
func TestResumeVerdictFlooredReset(t *testing.T) {
	cfg := resume.Defaults()
	now := time.Date(2026, 11, 30, 14, 0, 0, 0, time.UTC)
	floored := resume.Hit{ResetAt: now.Add(30 * time.Second)}
	want := "limit: would resume at " + now.Add(resume.MinResetWait+cfg.Jitter).Format(time.RFC3339) +
		" (reset time from the text was under a minute away: waiting the 1m minimum, plus jitter)"
	if got := resumeVerdict(floored, cfg, now); got != want {
		t.Fatalf("floored verdict:\n got %q\nwant %q", got, want)
	}
	far := resume.Hit{ResetAt: now.Add(2 * time.Hour)}
	want = "limit: would resume at " + now.Add(2*time.Hour+cfg.Jitter).Format(time.RFC3339) +
		" (reset time from the text, plus " + resume.HumanWait(cfg.Jitter) + " jitter)"
	if got := resumeVerdict(far, cfg, now); got != want {
		t.Fatalf("reset verdict:\n got %q\nwant %q", got, want)
	}
}

// A limit line that a pane of 28 columns cut in two reads its reset time from
// the joined line with --width 28. Without the width the reset is lost at the
// row break and the verdict is the fallback wait.
func TestPTYWrappedLimitReadsResetWithWidth(t *testing.T) {
	screen := claudeScreen("You've hit your limit · rese\nts 3pm")
	code, out, errw := run(t, []string{"--agent", "claude", "--now", nowFlag, "--width", "28"}, screen, resume.Defaults(), nil)
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errw)
	}
	if first, _, _ := strings.Cut(out, "\n"); !strings.Contains(first, "reset time from the text") {
		t.Fatalf("with --width 28 the verdict is %q, want the reset time from the text", first)
	}
	_, out, _ = run(t, []string{"--agent", "claude", "--now", nowFlag}, screen, resume.Defaults(), nil)
	if first, _, _ := strings.Cut(out, "\n"); strings.Contains(first, "reset time from the text") {
		t.Fatalf("without --width the wrapped reset was read: %q", first)
	}
}

// --width joins only the rows that are exactly that wide: a 28-column row is not
// joined at width 30.
func TestPTYWidthJoinsOnlyFullWidthRows(t *testing.T) {
	screen := claudeScreen("You've hit your limit · rese\nts 3pm")
	_, out, _ := run(t, []string{"--agent", "claude", "--now", nowFlag, "--width", "30"}, screen, resume.Defaults(), nil)
	if first, _, _ := strings.Cut(out, "\n"); strings.Contains(first, "reset time from the text") {
		t.Fatalf("a 28-column row was joined at --width 30: %q", first)
	}
}

func TestWidthUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"--agent", "claude", "--width", "-1"},
		{"--agent", "claude", "--mode", "message", "--width", "28"},
	} {
		if code, _, _ := run(t, args, "", resume.Defaults(), nil); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
}
