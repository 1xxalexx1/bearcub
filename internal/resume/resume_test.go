package resume

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// now is the injected clock: 12:00 UTC on a fixed day.
var now = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func TestDetectLimitPhrasesAndResetTimes(t *testing.T) {
	cases := []struct {
		name    string
		agent   string
		text    string
		hit     bool
		resetAt time.Time // zero when no reset time is expected
	}{
		{"claude reset clock", "claude", "Claude usage limit reached. Your limit will reset at 3pm", true, time.Date(2026, 11, 29, 15, 0, 0, 0, time.UTC)},
		{"clock already past means tomorrow", "claude", "usage limit reached, resets 9am", true, time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)},
		{"3:30pm with 24h form elsewhere", "claude", "rate limit hit, resets at 3:30pm", true, time.Date(2026, 11, 29, 15, 30, 0, 0, time.UTC)},
		{"24h clock", "claude", "5-hour limit reached. resets 15:00", true, time.Date(2026, 11, 29, 15, 0, 0, 0, time.UTC)},
		{"relative hours", "claude", "weekly limit reached, resets in 2h", true, now.Add(2 * time.Hour)},
		{"relative minutes", "claude", "usage limit reached, try again in 45 minutes", true, now.Add(45 * time.Minute)},
		{"relative combined", "codex", "■ rate limit reached, in 1h 30m", true, now.Add(90 * time.Minute)},
		{"iso timestamp", "claude", "usage limit reached (resets 2026-11-29T18:20:00Z)", true, time.Date(2026, 11, 29, 18, 20, 0, 0, time.UTC)},
		{"epoch seconds", "claude", "usage limit reached, reset 1796212800", true, time.Unix(1796212800, 0)},
		{"iana zone", "claude", "usage limit reached. Your limit will reset at 3pm (Europe/Bratislava)", true, time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)},
		{"vibe budget no time", "vibe", "acp: rpc error -32603: Vibe budget exhausted.", true, time.Time{}},
		{"vibe gave up on 429 (vibe/acp/exceptions.py:99)", "vibe", "acp: rpc error -31001: Rate limit exceeded for mistral (model: example-model).", true, time.Time{}},
		{"generic 429", "hermes", "HTTP 429 from provider", true, time.Time{}},
		{"quota with try again at", "hermes", "quota exceeded, try again at 4pm", true, time.Date(2026, 11, 29, 16, 0, 0, 0, time.UTC)},
		{"limit will reset, any agent", "vibe", "your limit will reset at 3pm", true, time.Date(2026, 11, 29, 15, 0, 0, 0, time.UTC)},
		{"plain text", "claude", "all good, nothing to see", false, time.Time{}},
		{"reset word alone is not a limit", "claude", "cache reset done", false, time.Time{}},
		{"line 429 is not a limit", "claude", "see file.go line 429", false, time.Time{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, ok := Detect(c.agent, c.text, now)
			if ok != c.hit {
				t.Fatalf("Detect(%q) = %v, want %v (hit %+v)", c.text, ok, c.hit, h)
			}
			if !ok {
				return
			}
			if !h.ResetAt.Equal(c.resetAt) {
				t.Fatalf("reset = %v, want %v", h.ResetAt, c.resetAt)
			}
		})
	}
}

// TestProseIsNotALimit: sentences that talk about limits, retries or reset
// times are not limit events.
func TestProseIsNotALimit(t *testing.T) {
	prose := []string{
		"I added a rate limit of 100 requests per minute",
		"the retry loop will try again in a moment",
		"The counter resets 12:00 every day",
		"Add a usage limit field to the config struct",
		"we set the session limit to 3 and reset it at 12:00",
		"the weekly limit constant is defined in limits.go",
		"Quota handling: the quota is checked before each call",
		"I will try again at 4pm when the build is green",
		"Let me explain how the rate limiter works: it resets 12:00 UTC daily",
		"Your limit of 100 requests is configured in config.toml",
	}
	for _, text := range prose {
		for _, agent := range []string{"claude", "vibe", "codex", "hermes"} {
			if h, ok := Detect(agent, text, now); ok {
				t.Errorf("%s: prose %q matched as limit (%+v)", agent, text, h)
			}
		}
	}
}

// TestRealLimitMessagesAreHits: limit messages in the shape the agents print.
func TestRealLimitMessagesAreHits(t *testing.T) {
	hits := []struct{ agent, text string }{
		{"claude", "Claude AI usage limit reached. Your limit will reset at 3pm (Europe/Bratislava)."},
		{"claude", "5-hour limit reached \u2219 resets 3pm"},
		{"claude", "You've reached your usage limit."},
		{"vibe", "acp: rpc error -32603: Vibe budget exhausted."},
		{"vibe", "acp: rpc error -31001: Rate limit exceeded for mistral (model: example-model)."},
		{"hermes", "HTTP 429 Too Many Requests from provider"},
		{"codex", "429 Too Many Requests"},
		{"codex", "Your quota exceeded for this billing period"},
		{"claude", "Session limit reached, your limit will reset in 2 hours"},
	}
	for _, c := range hits {
		if _, ok := Detect(c.agent, c.text, now); !ok {
			t.Errorf("%s: real limit message %q not detected", c.agent, c.text)
		}
	}
}

func TestDetectUsesNextLineForTime(t *testing.T) {
	h, ok := Detect("claude", "Usage limit reached\nYour limit will reset at 5pm", now)
	if !ok || !h.ResetAt.Equal(time.Date(2026, 11, 29, 17, 0, 0, 0, time.UTC)) {
		t.Fatalf("got %+v ok=%v", h, ok)
	}
}

func TestUserPatternExtendsBuiltins(t *testing.T) {
	cfg := Defaults()
	cfg.Patterns = []Pattern{{Agent: "*", Regex: `cap hit`, re: regexp.MustCompile(`(?i)cap hit`)}}
	if _, ok := cfg.Detect("claude", "CAP HIT, retry at 6pm", now); !ok {
		t.Fatal("user pattern not applied")
	}
	if _, ok := Detect("claude", "cap hit", now); ok {
		t.Fatal("user pattern leaked into the built-in detector")
	}
}

func TestScheduleKnownResetAddsJitter(t *testing.T) {
	cfg := Defaults()
	reset := time.Date(2026, 11, 29, 15, 0, 0, 0, time.UTC)
	got := Schedule(Hit{ResetAt: reset}, 1, now, cfg)
	if want := reset.Add(60 * time.Second); !got.Equal(want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestScheduleUnknownResetBacksOffAndCaps(t *testing.T) {
	cfg := Defaults() // 30m fallback
	cases := []struct {
		attempt int
		want    time.Duration
	}{
		{1, 30 * time.Minute},
		{2, time.Hour},
		{3, 2 * time.Hour},
		{4, 4 * time.Hour},
		{5, 6 * time.Hour}, // capped
		{9, 6 * time.Hour},
	}
	for _, c := range cases {
		if got := Schedule(Hit{}, c.attempt, now, cfg).Sub(now); got != c.want {
			t.Fatalf("attempt %d: wait %v want %v", c.attempt, got, c.want)
		}
	}
}

func TestSchedulePastResetFallsBackToBackoff(t *testing.T) {
	cfg := Defaults()
	past := now.Add(-time.Minute)
	if got := Schedule(Hit{ResetAt: past}, 1, now, cfg).Sub(now); got != 30*time.Minute {
		t.Fatalf("stale reset: wait %v want 30m", got)
	}
}

func TestParseConfigDefaultsWhenMissingSection(t *testing.T) {
	cfg, err := Parse("[other]\nx = 1\n")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Enabled || cfg.Message != "continue" || cfg.FallbackWait != 30*time.Minute || cfg.MaxAttempts != 5 || cfg.Jitter != 60*time.Second {
		t.Fatalf("defaults wrong: %+v", cfg)
	}
}

func TestParseConfigValues(t *testing.T) {
	src := `
[resume]
enabled = true
message = "keep going"
fallback_wait = "10m"
max_attempts = 3
jitter = "5s"

[[resume.pattern]]
agent = "claude"
regex = "cap reached"
`
	cfg, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Enabled || cfg.Message != "keep going" || cfg.FallbackWait != 10*time.Minute || cfg.MaxAttempts != 3 || cfg.Jitter != 5*time.Second {
		t.Fatalf("parsed wrong: %+v", cfg)
	}
	if len(cfg.Patterns) != 1 || cfg.Patterns[0].Agent != "claude" {
		t.Fatalf("patterns: %+v", cfg.Patterns)
	}
}

func TestParseConfigRejectsBadInput(t *testing.T) {
	bad := map[string]string{
		"unknown key":      "[resume]\nenable = true\n",
		"enabled not bool": "[resume]\nenabled = \"yes\"\n",
		"message newline":  "[resume]\nmessage = \"a\\nb\"\n",
		"empty message":    "[resume]\nmessage = \"  \"\n",
		"zero fallback":    "[resume]\nfallback_wait = \"0s\"\n",
		"bad duration":     "[resume]\njitter = \"soon\"\n",
		"attempts zero":    "[resume]\nmax_attempts = 0\n",
		"bad regex":        "[[resume.pattern]]\nagent = \"*\"\nregex = \"(\"\n",
		"bad agent":        "[[resume.pattern]]\nagent = \"a b\"\nregex = \"x\"\n",
		"pattern no regex": "[[resume.pattern]]\nagent = \"*\"\n",
		"syntax error":     "[resume\n",
	}
	for name, src := range bad {
		if _, err := Parse(src); err == nil {
			t.Errorf("%s: accepted %q", name, src)
		}
	}
}

func TestLoadMissingFileGivesDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil || cfg.Enabled || cfg.Message != "continue" {
		t.Fatalf("got %+v, %v", cfg, err)
	}
}

func TestLoadReadsFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte("[resume]\nenabled = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(p)
	if err != nil || !cfg.Enabled {
		t.Fatalf("got %+v, %v", cfg, err)
	}
}

func TestDefaultPathUsesXDG(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x/cfg")
	p, err := DefaultPath()
	if err != nil || p != "/x/cfg/bearcub/config.toml" {
		t.Fatalf("got %q, %v", p, err)
	}
}

func TestHumanWait(t *testing.T) {
	if got := HumanWait(30 * time.Minute); got != "30m" {
		t.Fatal(got)
	}
	if got := HumanWait(2*time.Hour + 5*time.Minute); got != "2h05m" {
		t.Fatal(got)
	}
	if !strings.HasSuffix(HumanWait(40*time.Second), "s") {
		t.Fatal("seconds form")
	}
}

// TestClaudeLimitCorpus: limit lines in the shape Claude Code 2.1.332 prints
// (from its binary strings; not captured from a live limit). Usage limits
// carry a reset clock on the same line after " · resets". Spend caps have
// Kind KindSpend and must not be scheduled by the UI.
func TestClaudeLimitCorpus(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		kind    string
		resetAt time.Time
	}{
		{"plain limit with reset", "You've hit your limit · resets 3pm", "", time.Date(2026, 11, 29, 15, 0, 0, 0, time.UTC)},
		{"curly apostrophe with session limit", "You’ve hit your session limit · resets 11:30pm", "", time.Date(2026, 11, 29, 23, 30, 0, 0, time.UTC)},
		{"monthly spend limit", "You've hit your monthly spend limit", KindSpend, time.Time{}},
		{"curly out of usage credits", "You’re out of usage credits", KindSpend, time.Time{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, ok := Detect("claude", c.text, now)
			if !ok {
				t.Fatalf("Detect(%q) = no hit", c.text)
			}
			if h.Kind != c.kind {
				t.Fatalf("kind = %q, want %q", h.Kind, c.kind)
			}
			if !h.ResetAt.Equal(c.resetAt) {
				t.Fatalf("reset = %v, want %v", h.ResetAt, c.resetAt)
			}
		})
	}
}

// TestClaudeProseStaysNonHit: Claude-style wording inside ordinary prose.
func TestClaudeProseStaysNonHit(t *testing.T) {
	prose := []string{
		"I will check whether the limit is hit when the cache resets at 12:00",
		"Add a spend limit field to the budget struct and reset it at 12:00",
		"We are out of usage credits in the test fixture file",
		"Automatic continue stopped after repeated usage limit hits",
	}
	for _, text := range prose {
		if h, ok := Detect("claude", text, now); ok {
			t.Errorf("prose %q matched (%+v)", text, h)
		}
	}
}

// TestHermesCorpus: lines from Hermes v0.23.5 source strings
// (agent/turn_failure_copy.py, agent/retry_utils.py; not captured from a live
// limit). now is 12:00 UTC.
func TestHermesCorpus(t *testing.T) {
	const final = "rate-limited every one of 5 attempts — its usage limit resets in %s. Send /retry after that, or switch models with /model. To avoid this in future, add a backup provider with `hermes fallback add`.\n\nProvider said: HTTP 429"
	cases := []struct {
		name    string
		text    string
		hit     bool
		resetAt time.Time // zero when the hit has no reset time
	}{
		// format_reset_window (agent/retry_utils.py:104-107) ceils to "~5h" or "~45 min".
		{"final line, ~5h (4h 05m, ceiled)", fmt.Sprintf(final, "~5h"), true, now.Add(5 * time.Hour)},
		{"final line, ~21h", fmt.Sprintf(final, "~21h"), true, now.Add(21 * time.Hour)},
		{"final line, ~30 min", fmt.Sprintf(final, "~30 min"), true, now.Add(30 * time.Minute)},
		{"final line, ~2h", fmt.Sprintf(final, "~2h"), true, now.Add(2 * time.Hour)},
		{"final line, ~45 min", fmt.Sprintf(final, "~45 min"), true, now.Add(45 * time.Minute)},
		{"first attempt, no reset", "Gemini is rate-limiting requests right now", true, time.Time{}},
		{"unknown reset, temporarily unavailable", "Gemini rate-limited every one of 5 attempts — it looks temporarily unavailable. Send /retry after that.", true, time.Time{}},
		{"clock line", "Limit resets at 15:42 (in 2h 05m).", true, time.Date(2026, 11, 29, 15, 42, 0, 0, time.UTC)},
		{"clock line without duration", "Limit resets at 15:42.", true, time.Date(2026, 11, 29, 15, 42, 0, 0, time.UTC)},
		{"clock already past means tomorrow", "Limit resets at 09:05 (in 1m).", true, time.Date(2026, 11, 30, 9, 5, 0, 0, time.UTC)},
		{"clock on the line after the lead", "Gemini is rate-limiting requests right now\nLimit resets at 15:42 (in 2h 05m).", true, time.Date(2026, 11, 29, 15, 42, 0, 0, time.UTC)},
		{"retrying line is not a hit", "⏳ Retrying in 4.2s (attempt 2/5)...", false, time.Time{}},
		{"retrying line after a lead is still the lead", "⏳ Retrying in 4.2s (attempt 2/5)...\nGemini is rate-limiting requests right now", true, time.Time{}},
		{"temporarily unavailable alone is not a hit", "it looks temporarily unavailable", false, time.Time{}},
		{"lowercase clock prose is not a hit", "I will check whether the limit resets at 15:42 in the test", false, time.Time{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, ok := Detect("hermes", c.text, now)
			if ok != c.hit {
				t.Fatalf("Detect(%q) = %v, want %v (hit %+v)", c.text, ok, c.hit, h)
			}
			if !ok {
				return
			}
			if !h.ResetAt.Equal(c.resetAt) {
				t.Fatalf("reset = %v, want %v", h.ResetAt, c.resetAt)
			}
		})
	}
}

// TestHermesLinesAreNotOtherAgentsLimits: the hermes-only detectors do not
// match for other agents.
func TestHermesLinesAreNotOtherAgentsLimits(t *testing.T) {
	for _, agent := range []string{"claude", "vibe", "codex"} {
		if h, ok := Detect(agent, "Limit resets at 15:42 (in 2h 05m).", now); ok {
			t.Errorf("%s matched a hermes line: %+v", agent, h)
		}
	}
}

func TestMessageFor(t *testing.T) {
	cfg := Defaults()
	if got := cfg.MessageFor("hermes"); got != "/retry" {
		t.Fatalf("hermes default = %q, want /retry", got)
	}
	for _, agent := range []string{"claude", "vibe", "codex"} {
		if got := cfg.MessageFor(agent); got != "continue" {
			t.Fatalf("%s default = %q, want continue", agent, got)
		}
	}

	explicit, err := Parse("[resume]\nmessage = \"keep going\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := explicit.MessageFor("hermes"); got != "keep going" {
		t.Fatalf("explicit hermes = %q, want keep going", got)
	}

	// Written out as the default value is still explicit, so hermes keeps it.
	same, err := Parse("[resume]\nmessage = \"continue\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := same.MessageFor("hermes"); got != "continue" {
		t.Fatalf("explicit continue on hermes = %q, want continue", got)
	}

	// Set in code to a non-default value counts as explicit.
	code := Defaults()
	code.Message = "go on"
	if got := code.MessageFor("hermes"); got != "go on" {
		t.Fatalf("code message on hermes = %q, want go on", got)
	}

	// No [resume] section at all is the default.
	none, err := Parse("[other]\nx = 1\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := none.MessageFor("hermes"); got != "/retry" {
		t.Fatalf("no section, hermes = %q, want /retry", got)
	}
}

func TestParseResetFormsForHermes(t *testing.T) {
	cases := map[string]time.Duration{
		"usage limit resets in 4h 05m": 4*time.Hour + 5*time.Minute,
		"usage limit resets in 21h":    21 * time.Hour,
		"usage limit resets in 30m":    30 * time.Minute,
	}
	for line, want := range cases {
		got, ok := ParseReset(line, now)
		if !ok || !got.Equal(now.Add(want)) {
			t.Errorf("ParseReset(%q) = %v, %v; want now+%v", line, got, ok, want)
		}
	}
}

// TestSpendLimitWordingVariants: spend caps with an organization or other word
// between "your" and "spend limit" are spend hits.
func TestSpendLimitWordingVariants(t *testing.T) {
	texts := []string{
		"You've hit your organization's monthly spend limit",
		"You’ve hit your organization’s monthly spend limit",
		"You’ve hit your monthly spend limit",
	}
	for _, text := range texts {
		h, ok := Detect("claude", text, now)
		if !ok || h.Kind != KindSpend {
			t.Errorf("%q: hit=%v kind=%q, want spend", text, ok, h.Kind)
		}
	}
}

// TestLimitPhrasesInProseAreNotHits: a limit phrase in the middle of a sentence,
// an advice line, a percentage readout or a picker label is not a limit event.
func TestLimitPhrasesInProseAreNotHits(t *testing.T) {
	texts := []string{
		"Tip: set a spend limit reached alert with /budget",
		"the usage limit reached 80%",
		"Sonnet 4.5 · Opus 4.1 (Limit resets at 15:42 (in 2h 05m))",
		"Usage: 5-hour limit reached 92% of plan",
		"Note: your session limit reached alert is off",
	}
	for _, text := range texts {
		for _, agent := range []string{"claude", "hermes", "vibe", "codex"} {
			if h, ok := Detect(agent, text, now); ok {
				t.Errorf("%s: %q matched as limit (%+v)", agent, text, h)
			}
		}
	}
}

// TestLimitEventsWithLabelsAreHits: the limit phrase still counts at the start
// of a line, after an agent or error label.
func TestLimitEventsWithLabelsAreHits(t *testing.T) {
	cases := []struct{ agent, text string }{
		{"claude", "Claude AI usage limit reached. Your limit will reset at 3pm"},
		{"claude", "⚠ You've hit your limit · resets 3pm"},
		{"claude", "Error: usage limit reached"},
		{"vibe", "acp: rpc error -32603: Vibe budget exhausted."},
		{"codex", "Your quota exceeded for this billing period"},
	}
	for _, c := range cases {
		if _, ok := Detect(c.agent, c.text, now); !ok {
			t.Errorf("%s: %q not detected", c.agent, c.text)
		}
	}
}

// TestVibeSourceStrings: the Vibe 3.1.3 texts that can reach bearcub, with their
// kind. The budget text is a 402 (spend: waiting does not refill it, so it is
// never resumed). The 429 text is a gave-up rate limit (resumed on the fallback
// wait, since Vibe prints no reset time).
func TestVibeSourceStrings(t *testing.T) {
	cases := []struct {
		name string
		text string
		kind string
	}{
		// vibe/acp/exceptions.py:99 via RateLimitError, sent as "acp: rpc error %d: %s" (internal/acp/conn.go:44).
		{"429 gave up, ACP", "acp: rpc error -31001: Rate limit exceeded for mistral (model: example-model).", ""},
		// Same message on a PTY screen, without the ACP prefix.
		{"429 gave up, bare", "Rate limit exceeded for mistral (model: example-model).", ""},
		// Generic status line of the SDK error that Vibe shows when it has no
		// specific mapping (mistralai/client/errors/sdkerror.py:14-36).
		{"429 status line", "API error occurred: Status 429. Body: {\"message\":\"slow down\"}", ""},
		// _completion.py:1001-1003 (model_billing_denied) with the 402 body text
		// (docs/agents/vibe.md, real ACP capture): a spend cap, never resumed.
		{"402 budget, ACP", "acp: rpc error -32603: Vibe budget exhausted.", KindSpend},
		{"402 budget, bare", "Vibe budget exhausted.", KindSpend},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, ok := Detect("vibe", c.text, now)
			if !ok {
				t.Fatalf("%q not detected", c.text)
			}
			if h.Kind != c.kind {
				t.Fatalf("kind = %q, want %q", h.Kind, c.kind)
			}
		})
	}
}

// TestVibeNearMissesAreNotLimits: Vibe's own prose, its retry notices and its
// plan messages. Retry notices are not resume triggers while Vibe retries.
// Plan messages are not limits that waiting clears.
func TestVibeNearMissesAreNotLimits(t *testing.T) {
	texts := []string{
		// vibe/adapters/_retry.py:139-144, the retry log line. Its own sentence,
		// without the error repr, which carries a status (logs are not scanned).
		"Retrying model completion (attempt 1, delay 2.51s)",
		// vibe/app_server/_unified_harness_backend_adapter.py:7052-7054 and 11249-11250.
		"The goal is waiting: Example requires a plan upgrade. Pick another model to continue.",
		"Example requires a plan upgrade",
		// vibe/acp/exceptions.py:41 comment and docstring (the code's own label).
		"-31001 Rate limited",
		// Prose about the code, not an event.
		"I renamed Rate limit exceeded for mistral (model: example-model) in exceptions.py",
		"The Vibe budget exhausted check lives in _completion.py",
		// A percentage or alert readout after the phrase is not an event.
		"Budget exhausted alert is off",
	}
	for _, text := range texts {
		if h, ok := Detect("vibe", text, now); ok {
			t.Errorf("vibe: %q matched as limit (%+v)", text, h)
		}
	}
}

// TestHermesClockNeedsItsOwnLine: "Limit resets at" is a hit on its own line,
// or right under a hermes limit lead; it is not a hit inside arbitrary text.
func TestHermesClockNeedsItsOwnLine(t *testing.T) {
	texts := []string{
		"Limit resets at 15:42 (in 2h 05m).",
		"Gemini is rate-limiting requests right now\nLimit resets at 15:42 (in 2h 05m).",
	}
	for _, text := range texts {
		if _, ok := Detect("hermes", text, now); !ok {
			t.Errorf("hermes: %q not detected", text)
		}
	}
	none := []string{
		"Config reloaded. Limit resets at 15:42 (in 2h 05m).",
		"Sonnet 4.5 (Limit resets at 15:42 (in 2h 05m))",
	}
	for _, text := range none {
		if h, ok := Detect("hermes", text, now); ok {
			t.Errorf("hermes: %q matched as limit (%+v)", text, h)
		}
	}
}

// A hit carries the line it was matched on, for the auto-resume history.
func TestHitCarriesMatchedLine(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	h, ok := Defaults().Detect("claude", "booting\nYou've hit your limit · resets 3pm\nmore output", now)
	if !ok {
		t.Fatal("no hit")
	}
	if want := "You've hit your limit · resets 3pm"; h.Line != want {
		t.Fatalf("Line = %q, want %q", h.Line, want)
	}
}

// TestPrintedTextIsNotAnEvent: a limit phrase that is printed as text (indented,
// a list item, a quote, a table cell, a diff line) is not a limit event. Each
// form is a PTY line the agent or a file printed, so a hit would type into a
// healthy agent or give up a spend cap.
func TestPrintedTextIsNotAnEvent(t *testing.T) {
	forms := []struct{ agent, text string }{
		{"vibe", "    budget exhausted"},
		{"vibe", "- budget exhausted"},
		{"vibe", "| budget exhausted | 402 |"},
		{"vibe", "> Rate limit exceeded for mistral (model: x)."},
		{"vibe", "  Rate limit exceeded for mistral (model: x)."},
		{"vibe", "1. Rate limit exceeded for mistral (model: x)."},
		{"claude", "    usage limit reached"},
		{"claude", "- usage limit reached, resets 3pm"},
		{"claude", "* usage limit reached"},
		{"claude", "+ usage limit reached"},
		{"claude", "- usage limit reached"},
		{"claude", "| usage limit reached | 429 |"},
		{"claude", "usage limit reached | see docs"},
		{"claude", "> You've hit your limit · resets 3pm"},
		{"claude", "  You've hit your limit · resets 3pm"},
		{"claude", "    You're out of usage credits"},
		{"hermes", "  Limit resets at 15:42 (in 2h 05m)."},
		{"codex", "    Your quota exceeded for this billing period"},
	}
	for _, f := range forms {
		if h, ok := Detect(f.agent, f.text, now); ok {
			t.Errorf("%s: printed text %q matched as a limit event (%+v)", f.agent, f.text, h)
		}
	}
}

// TestLimitEventsWithStatusGlyphsAreHits: the agents' own status glyphs and the
// error labels in front of a limit event still make it an event.
func TestLimitEventsWithStatusGlyphsAreHits(t *testing.T) {
	forms := []struct{ agent, text string }{
		{"claude", "  ⎿  Error: usage limit reached"},
		{"claude", "⎿ usage limit reached, resets 3pm"},
		{"claude", "✗ usage limit reached"},
		{"claude", "● You've hit your limit · resets 3pm"},
		{"claude", "⚠ You've hit your limit · resets 3pm"},
		{"claude", "Claude AI usage limit reached. Your limit will reset at 3pm"},
		{"vibe", "acp: rpc error -32603: Vibe budget exhausted."},
		{"vibe", "Error: Rate limit exceeded for mistral (model: x)."},
		{"codex", "Your quota exceeded for this billing period"},
	}
	for _, f := range forms {
		if _, ok := Detect(f.agent, f.text, now); !ok {
			t.Errorf("%s: event %q not detected", f.agent, f.text)
		}
	}
}

// TestClaude2132BinaryWording: filled Claude Code 2.1.332 limit wording, with the
// strings line each form comes from (strings -n 6 of the installed binary; not
// captured from a live limit). "·" is U+00B7. Reset clocks: "3pm" for the same
// day, "Dec 1, 3pm" for a date (JN in the binary, strings 719781), "(Zone)" when
// the binary adds the zone name. now is 2026-11-29 12:00 UTC.
func TestClaude2132BinaryWording(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		hit     bool
		kind    string
		resetAt time.Time
	}{
		// Usage limits with a reset clock: "You've hit your <label>" + " · resets <time>".
		// 655059 (session limit), 726205 (kge labels "5-hour limit", "weekly limit", "Opus limit"; q()), 746093.
		{"session limit, same-day clock", "You've hit your session limit · resets 3pm", true, "", time.Date(2026, 11, 29, 15, 0, 0, 0, time.UTC)},
		{"5-hour label, same-day clock", "You've hit your 5-hour limit · resets 3pm", true, "", time.Date(2026, 11, 29, 15, 0, 0, 0, time.UTC)},
		{"plain limit label (q fallback)", "You've hit your limit · resets 3pm", true, "", time.Date(2026, 11, 29, 15, 0, 0, 0, time.UTC)},
		{"curly apostrophe, weekly date+time", "You’ve hit your weekly limit · resets Dec 1, 3pm", true, "", time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)},
		{"Opus label, date with minutes and zone", "You've hit your Opus limit · resets Dec 1, 3:30pm (Europe/Bratislava)", true, "", time.Date(2026, 12, 1, 14, 30, 0, 0, time.UTC)},
		{"explicit year in date, more than 8 days ahead: fallback", "You've hit your Sonnet limit · resets Dec 1, 2027, 9am", true, "", time.Time{}},
		{"date without year, passed a day ago: reset passed", "You've hit your weekly limit · resets Nov 28, 3pm", true, "", now},
		// Spend and extra-usage exhaustion: never resumed (KindSpend).
		// 595595/595594 (monthly / channel spend), 746093 (spend with a limit reset), 467071 (extra usage),
		// 477827 (org out of credits), 595416 (credits ran out mid-response).
		{"monthly spend", "You've hit your monthly spend limit.", true, KindSpend, time.Time{}},
		{"channel spend", "You've hit your channel's monthly spend limit.", true, KindSpend, time.Time{}},
		{"monthly spend with a limit reset", "You've hit your monthly spend limit · your weekly limit resets Dec 1, 3pm", true, KindSpend, time.Time{}},
		{"out of extra usage", "You're out of extra usage", true, KindSpend, time.Time{}},
		{"org out of usage credits", "Your organization is out of usage credits.", true, KindSpend, time.Time{}},
		{"credits ran out mid-response", "Usage credits ran out before the response was finished.", true, KindSpend, time.Time{}},
		// Capacity or request rejection with no reset clock: fallback wait, not a reset.
		// 595428-595429 "Request rejected (429)", the classifier next to "^429\s+".
		{"request rejected 429", "API Error: Request rejected (429)", true, "", time.Time{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, ok := Detect("claude", c.text, now)
			if ok != c.hit {
				t.Fatalf("Detect(%q) hit = %v, want %v (hit %+v)", c.text, ok, c.hit, h)
			}
			if !ok {
				return
			}
			if h.Kind != c.kind {
				t.Fatalf("kind = %q, want %q", h.Kind, c.kind)
			}
			// A spend hit is never scheduled, so its reset time is not checked.
			if c.kind != KindSpend && !h.ResetAt.Equal(c.resetAt) {
				t.Fatalf("reset = %v, want %v", h.ResetAt, c.resetAt)
			}
		})
	}
}

// TestClaude2132InformationalAndRetryAreNotTriggers: wording that tells the user
// about usage, or that Claude retries by itself. None of it may schedule a resume.
func TestClaude2132InformationalAndRetryAreNotTriggers(t *testing.T) {
	texts := []string{
		// 726205 vt(): "You've used ${n}% of your ${o}" / "Over ${_}% of your ${o} used" /
		// "Approaching ${o}", each joined to "resets ${g}" with " · ".
		"You've used 90% of your weekly limit · resets Dec 1, 3pm",
		"Over 90% of your 5-hour limit used · resets 3pm",
		"Approaching weekly limit · resets Dec 1, 3pm",
		// 726205 "You're close to your ${d}" (allowed_warning).
		"You're close to your usage limit",
		// 532075 and 745973 "Your usage limit has reset" (status), 477304 model notice.
		"Your usage limit has reset",
		"Your claude.ai usage limit has reset. Continue the task you were working on when the limit was reached; do not repeat work that is already complete.",
		// 747237 Mvn "overloaded": capacity, not a limit.
		// 747065 refused: a cloud-side refusal with a retry wait, not a limit.
		"Fast mode paused: your cloud provider refused a fast request · trying again in 2m",
		// Fast mode is not a resume trigger: it falls back to normal speed and the
		// agent keeps working, so typing "continue" would start an unwanted turn.
		// 659810-659813 (fast mode is a high-speed mode with separate rate limits),
		// 747065 ("You've hit your fast limit" + " · resets in " / " · trying again in "),
		// 747237 (Mvn: "Fast limit reached, fast mode paused · resets in ", "Fast mode is busy right now · resets in ").
		// The "trying again in 30s" line is that shape with the fast label; the exact text is not in the dump.
		"You've hit your fast limit · resets in 2h",
		"You’ve hit your fast limit · resets in 2h 5m",
		"You've hit your fast limit · trying again in 30s",
		"Fast limit reached, fast mode paused · resets in 2h 5m",
		"Fast mode is busy right now · resets in 5m",
		// Retry lines (fragments at strings 490739, 591522, 608101: ", retrying in" after a
		// status). Shape only: the words before the clock are not recoverable from the fragments.
		"API Error (429), retrying in 5s",
	}
	for _, text := range texts {
		if h, ok := Detect("claude", text, now); ok {
			t.Errorf("claude: %q must not trigger (%+v)", text, h)
		}
	}
}

// TestHermesSourceStrings: each text is a line that Hermes v0.23.5 prints, with
// the source file:line in the comment (the source tree is ~/.hermes/hermes-agent,
// read only; these are not captured from a live limit). now is 2026-11-29 12:00
// UTC, a Sunday. Hits give the kind and the reset time; the misses are Hermes's
// own retries and informational lines, which must never trigger a resume.
func TestHermesSourceStrings(t *testing.T) {
	const exhausted = "%s rate-limited every one of 5 attempts — its usage limit resets in %s. Send /retry after that, or switch models with /model. To avoid this in future, add a backup provider with `hermes fallback add`.\n\nProvider said: HTTP 429: Rate limit exceeded"
	hits := []struct {
		name    string
		text    string
		kind    string
		resetAt time.Time // zero: no reset time
	}{
		// turn_failure_copy.py:214, :439 and :146-147, format_reset_window "~5h" / "~45 min".
		{"exhausted, ~5h", fmt.Sprintf(exhausted, "OpenRouter", "~5h"), "", now.Add(5 * time.Hour)},
		{"exhausted, ~45 min", fmt.Sprintf(exhausted, "OpenRouter", "~45 min"), "", now.Add(45 * time.Minute)},
		// turn_failure_copy.py:223 with :439 (the first-attempt lead names the reset).
		{"first attempt, ~2h", "Gemini is rate-limiting requests right now — its usage limit resets in ~2h. Send /retry after that, or switch models with /model.", "", now.Add(2 * time.Hour)},
		// turn_failure_copy.py:223 with the temporarily-unavailable tail: no reset.
		{"first attempt, no reset", "Gemini is rate-limiting requests right now — it looks temporarily unavailable. Send /retry after that, or switch models with /model.", "", time.Time{}},
		// turn_api_call.py:267 "it resets in {reset}", reset from format_remaining (2m 14s).
		{"Nous account, 2m 14s", "⏳ Your Nous account has hit its rate limit; it resets in 2m 14s.\n\nWait for the reset and send /retry, or switch models with /model. To avoid waits, add a backup provider with `hermes fallback add`.", "", now.Add(2*time.Minute + 14*time.Second)},
		// hermes_cli/anon_sign_in.py:38: the free tier's spoken wait, no parseable reset.
		{"free tier allowance, spoken wait", "You've used up the allowance for chatting without signing in. It refreshes in about 5 minutes. Sign in for a bigger allowance, it's free. To sign in: /login.", "", time.Time{}},
		// ui-tui/src/i18n/en/userMessages.ts:118 and :134: the TUI turn-error copy, "Wait a moment, then /retry."
		{"TUI rate limit copy", "The model provider is rate-limiting requests. Your message was not answered.\nWait a moment, then /retry.", "", time.Time{}},
		// agent/credits_tracker.py:287 (window hard stop), "%H:%M" within a day.
		{"window limit, clock", "✕ You've hit your daily limit · resets 15:56 · /topup to add credits", "", time.Date(2026, 11, 29, 15, 56, 0, 0, time.UTC)},
		// credits_tracker.py:219 and format_window_reset "%a %H:%M" within a week.
		{"window limit, weekday", "✕ You've hit your daily limit · resets Thu 09:00 · /topup to add credits", "", time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)},
		// plan_limits.py:307 chat_refusal_wording: the reset as a duration.
		{"window limit, chat wording", "✕ You've hit your daily limit · resets in 3h · add credits in the Portal", "", now.Add(3 * time.Hour)},
		// credits_tracker.py:189 and :287 with a date and no clock: no reset time.
		{"top-tier limit, date only", "✕ You've hit your monthly large-model limit · resets Dec 1 · /topup to add credits", "", time.Time{}},
		// conversation_loop.py:610 and :581 with turn_recovery.py _stamp_limit_reset: spend wins over the clock.
		{"spend line, then clock line", "Billing or credits exhausted: 402 Payment Required\n\nLimit resets at 15:42 (in 2h 05m).", KindSpend, time.Time{}},
		// conversation_loop.py:610 (final text, "Billing or credits exhausted: <summary>").
		{"billing final", "Billing or credits exhausted: 402 Payment Required: insufficient credits", KindSpend, time.Time{}},
		// conversation_loop.py:581 (verified billing, any provider with a billing URL).
		{"billing guidance", "OpenRouter reported that billing, credits, or account entitlement is exhausted for gpt-x.\nAdd credits or update billing with that provider, then retry.", KindSpend, time.Time{}},
		// conversation_loop.py:566 (Anthropic subscription, extra-usage exhausted).
		{"Anthropic extra usage", "Anthropic reported that your Claude subscription usage is exhausted for claude-x (included quota + extra-usage credits).", KindSpend, time.Time{}},
		// ui-tui/src/i18n/en/userMessages.ts:86 (TUI billing title).
		{"TUI billing copy", "The model provider reports no credit left. Your message was not answered.", KindSpend, time.Time{}},
		// agent/credits_tracker.py:186 and :187 (depleted, paused for payment).
		{"credit access paused", "✕ Credit access paused · run /topup to top up", KindSpend, time.Time{}},
		{"included usage paused", "✕ Included usage paused · your subscription payment failed · update your card, or add credits in /topup to keep going", KindSpend, time.Time{}},
		// ui-tui/src/i18n/en/libText.ts:69 (billing dialog detail).
		{"billing dialog detail", "OpenRouter reports your credits or billing are exhausted.", KindSpend, time.Time{}},
	}
	for _, c := range hits {
		t.Run(c.name, func(t *testing.T) {
			h, ok := Detect("hermes", c.text, now)
			if !ok {
				t.Fatalf("%q not detected", c.text)
			}
			if h.Kind != c.kind {
				t.Fatalf("kind = %q, want %q (hit %+v)", h.Kind, c.kind, h)
			}
			if !h.ResetAt.Equal(c.resetAt) {
				t.Fatalf("reset = %v, want %v", h.ResetAt, c.resetAt)
			}
		})
	}

	// Retries, the switch to a fallback, the unverified billing hedge, and
	// informational usage lines are not triggers for any agent.
	misses := []string{
		// turn_recovery.py:1529: Hermes retries by itself.
		"⏳ Retrying in 4.2s (attempt 2/5)...",
		// turn_recovery.py:1541 and :1545 (live wait line, reset shown, Hermes retries).
		"⏳ rate limited — resets in 2h 05m, retrying in 300s (attempt 2/5)",
		// turn_recovery.py:1525 (adaptive status, Hermes retries).
		"⏱️ Rate limited. Resets in 2h 05m. Waiting 30.0s (attempt 2/3)...",
		// turn_recovery.py:1235 and :1753: the billing line, but Hermes moves on to a fallback or prints the status.
		"❌ Billing or credits exhausted — 402 Payment Required",
		"⚠️ Billing or credits exhausted — switching to fallback provider...",
		// turn_recovery.py:1231 and :1749, conversation_loop.py:551 and :607: the unverified hedge.
		"❌ Provider reported usage/credit exhaustion (unverified — may be a content-filter rejection) — 400 Bad Request",
		"⚠️ Provider reported usage/credit exhaustion (unverified — may be a content-filter rejection) — switching to fallback provider...",
		"OpenRouter reported that your Claude subscription usage may be exhausted for claude-x (included quota + extra-usage credits) — but this specific error is not proof of a billing problem.",
		// credits_tracker.py:313: the one-shot "now using credits" notice; the turn keeps going.
		"• You've hit your daily limit · resets 15:56 · now using credits",
		// credits_tracker.py:241: informational approach warning.
		"⚠ 90% of your weekly limit used · resets Thu 09:00",
		// chat_completion_helpers.py:2021: Hermes's fallback switch (the turn goes on).
		"⚠️ Model fallback: gpt-5 via openrouter could not respond (rate limit: HTTP 429: Rate limit exceeded); using gpt-4.1 via openai.",
	}
	for _, text := range misses {
		if h, ok := Detect("hermes", text, now); ok {
			t.Errorf("hermes: %q must not trigger (%+v)", text, h)
		}
	}
}

// TestHermesResetFormsFromSource: the reset grammar Hermes prints (window
// resets with a weekday, and the "~" of format_reset_window).
func TestHermesResetFormsFromSource(t *testing.T) {
	cases := []struct {
		line string
		want time.Time
	}{
		{"its usage limit resets in ~5h.", now.Add(5 * time.Hour)},
		{"its usage limit resets in ~45 min.", now.Add(45 * time.Minute)},
		{"resets Thu 09:00", time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)},
		// Today is Sunday: 09:00 has passed, so the next Sunday.
		{"resets Sun 09:00", time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)},
		{"resets Sun 15:00", time.Date(2026, 11, 29, 15, 0, 0, 0, time.UTC)},
		{"resets Thu 9:00pm", time.Date(2026, 12, 3, 21, 0, 0, 0, time.UTC)},
	}
	for _, c := range cases {
		got, ok := ParseReset(c.line, now)
		if !ok || !got.Equal(c.want) {
			t.Errorf("ParseReset(%q) = %v, %v; want %v", c.line, got, ok, c.want)
		}
	}
}

// TestHermesMessageFailureCopy: the final agent message of a hermes turn. The
// copy is the turn's final_response (agent/turn_recovery.py:1303 exhausted,
// :1192 and :1342 for the appended clock), and over ACP it is agent_message_chunk
// text with stopReason end_turn (acp_adapter/server.py:1049-1050, :1076).
func TestHermesMessageFailureCopy(t *testing.T) {
	const exhausted = "OpenRouter rate-limited every one of 5 attempts — its usage limit resets in ~5h. Send /retry after that, or switch models with /model. To avoid this in future, add a backup provider with `hermes fallback add`.\n\nProvider said: HTTP 429: Rate limit exceeded"
	cases := []struct {
		name    string
		text    string
		kind    string
		hit     bool
		resetAt time.Time
	}{
		// turn_failure_copy.py:214 and :439, format_reset_window "~5h" (retry_utils.py:104).
		{"exhausted, ~5h", exhausted, "", true, now.Add(5 * time.Hour)},
		{"exhausted, ~45 min", strings.Replace(exhausted, "~5h", "~45 min", 1), "", true, now.Add(45 * time.Minute)},
		// turn_failure_copy.py:223 (first attempt) with :439 for the reset.
		{"first attempt, ~2h", "Gemini is rate-limiting requests right now — its usage limit resets in ~2h. Send /retry after that, or switch models with /model.", "", true, now.Add(2 * time.Hour)},
		// turn_failure_copy.py:223 with exhausted_copy's temporarily-unavailable tail: no reset.
		{"first attempt, no reset", "Gemini is rate-limiting requests right now — it looks temporarily unavailable. Send /retry after that, or switch models with /model.", "", true, time.Time{}},
		// turn_failure_copy.py:459 appended by turn_recovery.py:871: the clock is the reset.
		{"exhausted, then the clock line", exhausted + "\n\nLimit resets at 15:42 (in 2h 05m).", "", true, time.Date(2026, 11, 29, 15, 42, 0, 0, time.UTC)},
		{"lead without reset, then the clock line", "OpenRouter rate-limited every one of 5 attempts — it looks temporarily unavailable. Send /retry after that.\n\nLimit resets at 15:42 (in 2h 05m).", "", true, time.Date(2026, 11, 29, 15, 42, 0, 0, time.UTC)},
		// Billing and credit copy is spend: conversation_loop.py:581 and :566 (provider label), :610 (summary).
		{"billing, provider label", "Anthropic reported that billing, credits, or account entitlement is exhausted for claude-x.\nAdd credits or update billing with that provider, then retry.", KindSpend, true, time.Time{}},
		{"subscription extra usage", "Anthropic reported that your Claude subscription usage is exhausted for claude-x.", KindSpend, true, time.Time{}},
		{"billing summary", "Billing or credits exhausted: HTTP 402: insufficient credits", KindSpend, true, time.Time{}},

		// Negatives. Prose that discusses limits mid-text: the lead is not at the
		// start of a line after a label (eventPrefixRe, messageLabelRe).
		{"prose mid-text", "If a provider rate-limited every one of 5 attempts, Hermes prints its usage limit resets in ~5h. Send /retry after that.", "", false, time.Time{}},
		// The TUI's own turn-error copy (userMessages.ts:118) is not a final message.
		{"TUI turn-error copy", "The model provider is rate-limiting requests. Your message was not answered.\nWait a moment, then /retry.", "", false, time.Time{}},
		{"prose with a lowercase subject", "The model provider is rate-limiting requests right now — its usage limit resets in 2h.", "", false, time.Time{}},
		{"prose with a usage line and a percentage", "I checked the logs. The usage limit reached 80% on the dashboard, and the rate-limited every one of five retries was in the old log.", "", false, time.Time{}},
		// A fenced code block holding the copy (fences removed by stripFences).
		{"copy inside a code block", "Here is the copy:\n```\nOpenRouter rate-limited every one of 5 attempts — its usage limit resets in ~5h.\n```\nThat is all.", "", false, time.Time{}},
		{"billing inside a tilde block", "~~~\nBilling or credits exhausted: HTTP 402\n~~~", "", false, time.Time{}},
		// A quoted line ("> ") and an indented line are printed text.
		{"quoted line", "> OpenRouter rate-limited every one of 5 attempts — its usage limit resets in ~5h.", "", false, time.Time{}},
		{"indented line", "    OpenRouter rate-limited every one of 5 attempts — its usage limit resets in ~5h.", "", false, time.Time{}},
		{"table row", "| OpenRouter rate-limited every one of 5 attempts — its usage limit resets in ~5h. | x |", "", false, time.Time{}},
		// A clock with no lead in the message is not a limit.
		{"clock alone", "Limit resets at 15:42 (in 2h 05m).", "", false, time.Time{}},
		// Only the last messageWindow (12) lines are read: this copy is 15 lines up.
		{"copy older than the last 12 lines", exhausted + strings.Repeat("\nmore words", 12), "", false, time.Time{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, ok := Config{}.DetectMessage("hermes", c.text, now)
			if ok != c.hit {
				t.Fatalf("DetectMessage = %v, want %v (hit %+v)", ok, c.hit, h)
			}
			if !ok {
				return
			}
			if h.Kind != c.kind {
				t.Fatalf("kind = %q, want %q", h.Kind, c.kind)
			}
			if !h.ResetAt.Equal(c.resetAt) {
				t.Fatalf("reset = %v, want %v", h.ResetAt, c.resetAt)
			}
		})
	}
}

// TestMessageDetectionIsHermesOnly: only an agent flagged in agentTable reads its
// final message. The same copy from Vibe or Claude gives no hit, so their chat
// panes do not change.
func TestMessageDetectionIsHermesOnly(t *testing.T) {
	const copy = "OpenRouter rate-limited every one of 5 attempts — its usage limit resets in ~5h.\nBilling or credits exhausted: HTTP 402"
	for _, agent := range []string{"vibe", "claude", "codex", ""} {
		if h, ok := (Config{}).DetectMessage(agent, copy, now); ok {
			t.Fatalf("DetectMessage(%q) = %+v, want no hit", agent, h)
		}
	}
	if !LimitInMessage("hermes") || LimitInMessage("vibe") || LimitInMessage("claude") {
		t.Fatal("LimitInMessage: only hermes is flagged")
	}
}

// TestMessageDetectionIgnoresConfigPatterns: the user's [[resume.pattern]] entries
// are for error text; they never read a final message.
func TestMessageDetectionIgnoresConfigPatterns(t *testing.T) {
	cfg := Defaults()
	cfg.Enabled = true
	cfg.Patterns = []Pattern{{Agent: "hermes", Regex: "cap reached", re: regexp.MustCompile("(?i)cap reached")}}
	if h, ok := cfg.DetectMessage("hermes", "the cap reached on the plan", now); ok {
		t.Fatalf("config pattern read from a message: %+v", h)
	}
}

// TestHasSpend: the spend lines of any agent (or hermes, vibe) are found in
// whole text, and usage lines are not spend.
func TestHasSpend(t *testing.T) {
	cases := []struct {
		agent, text string
		want        bool
	}{
		{"claude", "You've hit your monthly spend limit", true},
		{"hermes", "Billing or credits exhausted: HTTP 402", true},
		{"hermes", "Credit access paused", true},
		{"vibe", "Vibe budget exhausted.", true},
		{"claude", "Billing or credits exhausted: HTTP 402", false}, // hermes-only line
		{"claude", "You've hit your limit · resets 3pm", false},
		{"hermes", "Limit resets at 15:42 (in 2h 05m).", false},
		{"hermes", "", false},
	}
	for _, c := range cases {
		if got := HasSpend(c.agent, c.text); got != c.want {
			t.Errorf("HasSpend(%q, %q) = %v, want %v", c.agent, c.text, got, c.want)
		}
	}
}

// TestTUIOnlyPatternsAreBuiltins: every tuiOnlyPatterns key is a hermes built-in
// marked tui, so the list cannot drift from the table.
func TestTUIOnlyPatternsAreBuiltins(t *testing.T) {
	marked := 0
	for _, b := range builtins {
		if b.tui {
			marked++
			if b.agent != "hermes" {
				t.Errorf("tui built-in for %q, want hermes", b.agent)
			}
		}
	}
	if marked != len(tuiOnlyPatterns) {
		t.Fatalf("%d built-ins marked tui, %d keys in tuiOnlyPatterns", marked, len(tuiOnlyPatterns))
	}
}

// Review 17 regressions. Each test names the rule it pins. They use only the
// package's public surface and stripFences, so they compile against the old
// detect.go, where they fail (checked by swapping in the HEAD detect.go).

// TestStatusCodeProseIsNotAnEvent: a status code in prose, a JSON field or a log
// line is printed text. Every status-code rule needs an event prefix.
func TestStatusCodeProseIsNotAnEvent(t *testing.T) {
	texts := []string{
		"I changed the client so it handles HTTP 429 responses",
		`  "code": 429,`,
		"status=429 backing off",
		"  429 too many requests returns backoff",
		"see the error: code 429 in the log",
		"the server answered HTTP 429 to every retry",
	}
	for _, agent := range []string{"claude", "codex", "hermes", "vibe"} {
		for _, text := range texts {
			if h, ok := Detect(agent, text, now); ok {
				t.Errorf("%s: prose %q matched as a limit (%+v)", agent, text, h)
			}
		}
	}
	if h, ok := Detect("hermes", "Model fallback: HTTP 429 from provider, switching", now); ok {
		t.Errorf("hermes fallback notice matched (%+v)", h)
	}
}

// TestStatusCodeEventsAreHits: the real status-code forms still hit, with their
// labels in front: API Error, Error:, Request rejected, Provider said:, and the
// bare "HTTP 429" or "429 Too Many Requests" lines.
func TestStatusCodeEventsAreHits(t *testing.T) {
	cases := []struct{ agent, text string }{
		{"claude", "API Error: 429 overloaded"},
		{"claude", "API Error: Request rejected (429)"},
		{"hermes", "Error: HTTP 429 from the API"},
		{"claude", "Request rejected (429)"},
		{"codex", "429 Too Many Requests"},
		{"hermes", "HTTP 429 from provider"},
		{"hermes", "Provider said: HTTP 429: Rate limit exceeded"},
		{"vibe", "API error occurred: Status 429. Body: {\"message\":\"slow down\"}"},
	}
	for _, c := range cases {
		if _, ok := Detect(c.agent, c.text, now); !ok {
			t.Errorf("%s: event %q not detected", c.agent, c.text)
		}
	}
}

// TestYearlessDateOnlyRollsWhenFarPast: a date with no year that passed less than
// a week ago is a reset that has just happened (now). Only a date further back
// than that is next year's, so "Mar 1" read on Nov 30 is March.
func TestYearlessDateOnlyRollsWhenFarPast(t *testing.T) {
	utc := time.UTC
	cases := []struct {
		name string
		text string
		now  time.Time
		want time.Time // zero: want the reset to be exactly now
	}{
		{"Dec 31 11pm read on Jan 1: passed a day ago", "usage limit reached · resets Dec 31, 11pm",
			time.Date(2027, 1, 1, 0, 30, 0, 0, utc), time.Time{}},
		{"Nov 30 9am read at 9:05: passed five minutes ago", "usage limit reached · resets Nov 30, 9am",
			time.Date(2026, 11, 30, 9, 5, 0, 0, utc), time.Time{}},
		{"Dec 31 11pm read on Jan 1 2027 is last year's, not this year's", "usage limit reached · resets Dec 31, 11pm",
			time.Date(2027, 1, 1, 0, 30, 0, 0, utc), time.Time{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, ok := Detect("claude", c.text, c.now)
			if !ok {
				t.Fatalf("%q not detected", c.text)
			}
			if c.want.IsZero() {
				// The reset has passed: the reset is now, and Schedule takes the fallback wait.
				if !h.ResetAt.Equal(c.now) {
					t.Fatalf("reset = %v, want now (%v)", h.ResetAt, c.now)
				}
				if got := Schedule(h, 1, c.now, Config{FallbackWait: time.Minute}); !got.Equal(c.now.Add(time.Minute)) {
					t.Fatalf("schedule = %v, want the fallback wait", got)
				}
				return
			}
			if !h.ResetAt.Equal(c.want) {
				t.Fatalf("reset = %v, want %v", h.ResetAt, c.want)
			}
		})
	}
}

// TestYearlessMarchIsNextYear: "Mar 1" read on Nov 30 is next March. That is
// months ahead, so the hit gives no reset time (TooFar, see TestFarResetIsIgnored).
func TestYearlessMarchIsNextYear(t *testing.T) {
	nov := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	if got, ok := ParseReset("resets Mar 1, 3pm", nov); !ok || !got.Equal(time.Date(2027, 3, 1, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("ParseReset(Mar 1) = %v ok=%v, want 2027-03-01 15:00", got, ok)
	}
	if h, ok := Detect("claude", "usage limit reached · resets Mar 1, 3pm", nov); !ok || !h.ResetAt.IsZero() {
		t.Errorf("Mar 1 reset kept as %v (ok=%v), want no reset", h.ResetAt, ok)
	}
}

// TestImpossibleDateGivesNoReset: "Feb 30" and "Feb 29" of a common year name no
// day, so the line has no reset time. It must not fall through to the bare clock.
func TestImpossibleDateGivesNoReset(t *testing.T) {
	now := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	for _, s := range []string{"resets Feb 30, 3pm", "resets Feb 29, 3pm", "resets Feb 29, 2027, 3pm"} {
		if got, ok := ParseReset(s, now); ok {
			t.Errorf("ParseReset(%q) = %v, want no reset", s, got)
		}
		h, ok := Detect("claude", "usage limit reached · "+s, now)
		if !ok {
			t.Fatalf("%q: limit not detected", s)
		}
		if !h.ResetAt.IsZero() {
			t.Errorf("%q: reset = %v, want the fallback wait (zero)", s, h.ResetAt)
		}
	}
	// A leap day in a leap year is a real date.
	leap := time.Date(2028, 1, 10, 12, 0, 0, 0, time.UTC)
	if got, ok := ParseReset("resets Feb 29, 3pm", leap); !ok || !got.Equal(time.Date(2028, 2, 29, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("Feb 29 2028 = %v ok=%v, want 2028-02-29 15:00", got, ok)
	}
}

// TestCompactRelativeForms: "1h30m", "2h5m" and "0m" are waits, with no space
// between the units.
func TestCompactRelativeForms(t *testing.T) {
	cases := []struct {
		text string
		want time.Time
	}{
		{"usage limit reached · resets in 1h30m", now.Add(90 * time.Minute)},
		{"usage limit reached · resets in 2h5m", now.Add(125 * time.Minute)},
		{"usage limit reached · resets in 1h 30m", now.Add(90 * time.Minute)},
	}
	for _, c := range cases {
		h, ok := Detect("claude", c.text, now)
		if !ok || !h.ResetAt.Equal(c.want) {
			t.Errorf("%q: reset = %v ok=%v, want %v", c.text, h.ResetAt, ok, c.want)
		}
	}
	// "0m" is due now: the reset is now (fallback wait applies).
	if got, ok := ParseReset("resets in 0m", now); !ok || !got.Equal(now) {
		t.Errorf("ParseReset(in 0m) = %v ok=%v, want now", got, ok)
	}
	// A letter after the unit is a word, not a unit: "3 Mondays" is not 3 minutes.
	if got, ok := ParseReset("resets in 3 Mondays", now); ok {
		t.Errorf("ParseReset(in 3 Mondays) = %v, want no reset", got)
	}
}

// TestSpendPhrasesNeedEventPrefix: hermes spend lines are read as events, not
// anywhere in prose or a quote. The user's own typed prompt echoed in a Claude
// input box is not a spend line either. An indented or boxed spend line is one
// (TestSpendLinesIgnoreIndentAndBoxEdges): HasSpend is a blocker.
func TestSpendPhrasesNeedEventPrefix(t *testing.T) {
	prose := []struct{ agent, text string }{
		{"hermes", "the docs say credit access paused happens when the card fails"},
		{"hermes", "> why is billing or credits exhausted: my card"},
		{"hermes", "see also: the model provider reports no credit left"},
		{"claude", "│ > why am I out of extra usage │"},
		{"claude", "> why am I out of extra usage"},
	}
	for _, c := range prose {
		if HasSpend(c.agent, c.text) {
			t.Errorf("HasSpend(%s, %q) = true, want false (printed text)", c.agent, c.text)
		}
		if h, ok := Detect(c.agent, c.text, now); ok && h.Kind == KindSpend {
			t.Errorf("Detect(%s, %q) spend hit (%+v), want none", c.agent, c.text, h)
		}
	}
	events := []struct{ agent, text string }{
		{"hermes", "Billing or credits exhausted: HTTP 402"},
		{"hermes", "✕ Credit access paused"},
		{"hermes", "Anthropic reported that billing, credits, or account entitlement is exhausted"},
		{"claude", "You're out of extra usage"},
	}
	for _, c := range events {
		if !HasSpend(c.agent, c.text) {
			t.Errorf("HasSpend(%s, %q) = false, want true", c.agent, c.text)
		}
	}
}

// TestSpendLinesIgnoreIndentAndBoxEdges: the billing wall is read over the whole
// screen, so a spend line that is indented, drawn in a box, or printed after a
// full-width blank row (joined to its line with no line break) still counts. A
// quoted line still does not.
func TestSpendLinesIgnoreIndentAndBoxEdges(t *testing.T) {
	spend := []struct{ agent, text string }{
		{"claude", strings.Repeat(" ", 80) + "Spend limit reached."},
		{"claude", "    Spend limit reached."},
		{"claude", "│ Spend limit reached. │"},
		{"claude", "║ Spend limit reached. ║"},
		{"claude", "┃ You're out of extra usage ┃"},
		{"claude", strings.Repeat("─", 80) + "Spend limit reached."},
		{"claude", "┌──────────┐\n│ Spend limit reached. │\n└──────────┘"},
		{"claude", "| Spend limit reached. |"},
		{"claude", "|  Your organization is out of usage credits.   |"},
		{"hermes", "|  Billing or credits exhausted: HTTP 402  |"},
		{"hermes", "  Billing or credits exhausted: HTTP 402"},
		{"claude", "  ⎿  Error: spend limit reached"},
		{"vibe", "    budget exhausted"},
	}
	for _, c := range spend {
		if !HasSpend(c.agent, c.text) {
			t.Errorf("HasSpend(%s, %q) = false, want true (a blocker reads indented and boxed lines)", c.agent, c.text)
		}
	}
	printed := []struct{ agent, text string }{
		{"claude", "│ > why am I out of extra usage │"},
		{"claude", "│ - spend limit reached │"},
		{"claude", "Tip: set a spend limit reached alert"},
		{"claude", "spend limit reached 80%"},
		{"claude", "| > why am I out of extra usage |"},
		{"vibe", "| budget exhausted | 402 |"},
		{"claude", "| spend limit reached | see docs |"},
	}
	for _, c := range printed {
		if HasSpend(c.agent, c.text) {
			t.Errorf("HasSpend(%s, %q) = true, want false (printed text)", c.agent, c.text)
		}
	}
}

// TestUnclosedFenceDoesNotHideText: a fence that is never closed is ignored, so
// the lines after it are read. Closed fences are still stripped.
func TestUnclosedFenceDoesNotHideText(t *testing.T) {
	got := stripFences([]string{"intro", "```", "code", "after"})
	if strings.Join(got, "|") != "intro|```|code|after" {
		t.Errorf("unclosed fence: got %q", got)
	}
	got = stripFences([]string{"a", "```", "x", "```", "b"})
	if strings.Join(got, "|") != "a|b" {
		t.Errorf("closed fence: got %q", got)
	}
	msg := "Here is the log:\n```\nsome code\nOpenRouter rate-limited every one of 5 attempts — its usage limit resets in ~5h. Send /retry after that."
	h, ok := Config{}.DetectMessage("hermes", msg, now)
	if !ok {
		t.Fatalf("unclosed fence hid the limit copy after it")
	}
	if want := now.Add(5 * time.Hour); !h.ResetAt.IsZero() && !h.ResetAt.Equal(want) {
		t.Errorf("reset = %v", h.ResetAt)
	}
}

// TestFastWordAnywhereOnLineIsNotAnEvent: a fast-mode limit is not a resume
// trigger, whichever part of the line names fast mode.
func TestFastWordAnywhereOnLineIsNotAnEvent(t *testing.T) {
	for _, text := range []string{
		"You've hit your limit for fast mode · resets 3pm",
		"You've hit your limit · fast mode resets 3pm",
		"You've hit your limit · resets 3pm (fast)",
	} {
		if h, ok := Detect("claude", text, now); ok {
			t.Errorf("%q matched as a limit (%+v)", text, h)
		}
	}
}

// TestNextLineResetMustBeResetText: a reset on the line below a limit is taken
// only when that line is reset text. A bare "Try again at 4pm" is one; a
// sentence with other words after the time is not.
func TestNextLineResetMustBeResetText(t *testing.T) {
	h, ok := Detect("claude", "usage limit reached\nTry again at 4pm for the tests", now)
	if !ok {
		t.Fatal("limit not detected")
	}
	if !h.ResetAt.IsZero() {
		t.Errorf("reset taken from prose line: %v, want the fallback wait", h.ResetAt)
	}
	h, ok = Detect("claude", "usage limit reached\nTry again at 4pm", now)
	if !ok || !h.ResetAt.Equal(time.Date(2026, 11, 29, 16, 0, 0, 0, time.UTC)) {
		t.Errorf("bare Try again at 4pm: reset = %v ok=%v, want 16:00", h.ResetAt, ok)
	}
}

// TestFarResetIsIgnored: a reset more than eight days ahead is not trusted. The
// hit carries TooFar, no ResetAt, and Schedule takes the fallback wait.
func TestFarResetIsIgnored(t *testing.T) {
	cfg := Config{FallbackWait: time.Minute}
	h, ok := Detect("claude", "usage limit reached · resets Dec 20, 3pm", now)
	if !ok {
		t.Fatal("limit not detected")
	}
	if !h.ResetAt.IsZero() {
		t.Errorf("far reset kept: %v", h.ResetAt)
	}
	if got := Schedule(h, 1, now, cfg); !got.Equal(now.Add(time.Minute)) {
		t.Errorf("schedule = %v, want fallback", got)
	}
	// Eight days ahead is still a reset.
	h, ok = Detect("claude", "usage limit reached · resets Dec 6, 12pm", now)
	if !ok || h.ResetAt.IsZero() {
		t.Errorf("reset 7 days ahead dropped: %+v", h)
	}
}

// TestUTCOnlyCountsAfterTheClock: "UTC" is the zone of the reset only when it
// directly follows the clock time. Elsewhere on the line it is not.
func TestUTCOnlyCountsAfterTheClock(t *testing.T) {
	cet := time.FixedZone("CET", 3600)
	local := time.Date(2026, 11, 29, 12, 0, 0, 0, cet) // 11:00 UTC
	h, ok := Detect("claude", "usage limit reached · resets 3pm · log at 12:00 UTC", local)
	if !ok || !h.ResetAt.Equal(time.Date(2026, 11, 29, 15, 0, 0, 0, cet)) {
		t.Errorf("UTC elsewhere on the line: reset = %v, want 15:00 CET", h.ResetAt)
	}
	h, ok = Detect("claude", "usage limit reached · resets 3pm UTC", local)
	if !ok || !h.ResetAt.Equal(time.Date(2026, 11, 29, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("UTC after the clock: reset = %v, want 15:00 UTC", h.ResetAt)
	}
}

// TestClaudeToolResultIsNotAnEvent: under the tool-result connector (⎿) and as
// bare lines, Claude's status-code rules take only Claude's own "API Error" forms.
// The lines below are tool output or prose that Claude prints for a tool, so
// they are not limits and must not type a resume into the agent.
func TestClaudeToolResultIsNotAnEvent(t *testing.T) {
	texts := []string{
		"  ⎿  Error: 429 while fetching issues",
		"  ⎿  HTTP 429: API rate limit exceeded",
		"  ⎿  Error: HTTP 429 from the API",
		"429 Too Many Requests",
		"HTTP 429: rate limit exceeded for user 42",
		"Error: 429 Too Many Requests from upstream",
	}
	for _, text := range texts {
		if h, ok := Detect("claude", text, now); ok {
			t.Errorf("claude: tool output %q matched as a limit (%+v)", text, h)
		}
	}
}

// TestClaudeAPIErrorIsAnEvent: Claude's own API error lines are events, with or
// without the connector, and so is its "Request rejected (429)" line.
func TestClaudeAPIErrorIsAnEvent(t *testing.T) {
	texts := []string{
		"API Error: 429 overloaded",
		"API Error (429)",
		"  ⎿  API Error: 429 overloaded",
		"  ⎿  API Error: Request rejected (429)",
		"Request rejected (429)",
	}
	for _, text := range texts {
		if _, ok := Detect("claude", text, now); !ok {
			t.Errorf("claude: API error %q not detected", text)
		}
	}
}

// TestVibeSDKStatusLineIsAnEvent: Vibe's SDK line has the api-error form, so it
// still hits now that the bare status rule is not kept for claude.
func TestVibeSDKStatusLineIsAnEvent(t *testing.T) {
	if _, ok := Detect("vibe", "API error occurred: Status 429. Body: {\"message\":\"slow down\"}", now); !ok {
		t.Error("vibe: SDK status line not detected")
	}
}

// TestHermesProviderIDLeadIsAHit: Hermes puts the provider label in front of its
// lead phrase, and the label is the provider id for providers without a display
// name (openrouter, z.ai, vLLM, nous). A lowercase or dotted single token before
// the exact phrase is that label. Prose in front of the phrase is not.
func TestHermesProviderIDLeadIsAHit(t *testing.T) {
	const exhausted = " rate-limited every one of 5 attempts — its usage limit resets in ~5h. Send /retry after that, or switch models with /model.\n\nProvider said: HTTP 429: Rate limit exceeded"
	hits := []string{
		"openrouter" + exhausted,
		"z.ai" + exhausted,
		"vLLM" + exhausted,
		"nous" + exhausted,
		"openrouter is rate-limiting requests right now",
		"z.ai is rate-limiting requests right now",
		"vLLM is rate-limiting requests right now",
	}
	for _, text := range hits {
		if _, ok := (Config{}).DetectMessage("hermes", text, now); !ok {
			t.Errorf("DetectMessage: provider lead %q not detected", text)
		}
		if _, ok := Detect("hermes", text, now); !ok {
			t.Errorf("Detect: provider lead %q not detected", text)
		}
	}
}

// TestHermesProviderIDLeadIsNotProse: a single word that is not a provider label,
// a pronoun or article in front of the phrase, or a label that is not followed
// by the phrase, is prose.
func TestHermesProviderIDLeadIsNotProse(t *testing.T) {
	texts := []string{
		"it rate-limited every one of 5 attempts",
		"it is rate-limiting requests right now",
		"they is rate-limiting requests right now",
		"Model fallback: gpt-5 is rate-limiting requests right now",
		"the openrouter quota was fine, but the model is rate-limiting requests right now, see docs",
		"see openrouter rate-limited every one of 5 attempts in the log",
	}
	for _, text := range texts {
		if h, ok := (Config{}).DetectMessage("hermes", text, now); ok {
			t.Errorf("DetectMessage: prose %q matched as a limit (%+v)", text, h)
		}
	}
}

// TestCodexSourceStrings: the user-visible limit, spend and retry copy of Codex,
// read from its source at rust-v0.172.0 (commit 3d86e43b075adeba2193ec5c22ac92f55afd82e6,
// github.com/openai/codex). Paths are under codex-rs/. The TUI error cell prints
// "■ {message}" (tui/src/history_cell/notices.rs:363-367), and exec prints
// "ERROR: {message}" (exec/src/event_processor_with_human_output.rs:264). The TUI
// layout is not verified on a real screen, so these are source strings only.
// A reset is printed as a clock ("Try again at 3:05 PM."), or as a date with a
// clock and an ordinal day ("Try again at Dec 1st, 2026 3:05 PM.") when it is not
// today (protocol/src/error.rs:1007-1030, clock_format.rs:27).
func TestCodexSourceStrings(t *testing.T) {
	today := func(h, m int) time.Time { return time.Date(2026, 11, 29, h, m, 0, 0, time.UTC) }
	cases := []struct {
		name string
		src  string // file:line at rust-v0.172.0
		text string
		hit  bool
		kind string
		at   time.Time // reset time; zero when the text gives none
	}{
		// (c) Spend, plan and credit copy: KindSpend, never resumed.
		{"quota, billing details", "protocol/src/error.rs:231", "■ Quota exceeded. Check your plan and billing details.", true, KindSpend, time.Time{}},
		{"API key spend limit", "protocol/src/error.rs:233", "■ Your API key has reached its spend limit.", true, KindSpend, time.Time{}},
		{"API project spend limit", "protocol/src/error.rs:233", "Your API project has reached its spend limit.", true, KindSpend, time.Time{}},
		{"API organization spend limit", "protocol/src/error.rs:233", "Your API organization has reached its spend limit.", true, KindSpend, time.Time{}},
		{"plan cannot use Codex", "protocol/src/error.rs:240", "■ To use Codex with your ChatGPT plan, upgrade to Plus: https://chatgpt.com/explore/plus.", true, KindSpend, time.Time{}},
		{"workspace out of credits, owner", "protocol/src/error.rs:905", "■ Your workspace is out of credits. Add credits to continue.", true, KindSpend, time.Time{}},
		{"workspace out of credits, member", "protocol/src/error.rs:911", "Your workspace is out of credits. Ask your workspace owner to refill in order to continue.", true, KindSpend, time.Time{}},
		{"owner credits, TUI copy", "tui/src/chatwidget/turn_runtime.rs:507", "■ You're out of credits. Your workspace is out of credits. Add credits to continue using Codex.", true, KindSpend, time.Time{}},
		{"workspace spend cap, owner", "protocol/src/error.rs:917", "■ You hit your spend cap set in your workspace. Increase your spend cap to continue.", true, KindSpend, time.Time{}},
		{"workspace spend cap, member", "protocol/src/error.rs:923", "■ You hit your spend cap set by the owner of your workspace. Ask an owner to increase your spend cap to continue.", true, KindSpend, time.Time{}},
		{"owner usage cap, TUI copy", "tui/src/chatwidget/turn_runtime.rs:512", "■ Usage limit reached. You've reached your usage limit. Increase your limits to continue using codex.", true, KindSpend, time.Time{}},
		{"workspace credit prompt title", "tui/src/chatwidget/rate_limits.rs:645", "You've reached your workspace credit limit", true, KindSpend, time.Time{}},

		// (b) Usage limit with a clock reset: kind "", the clock is the reset.
		{"usage limit, clock today", "protocol/src/error.rs:976", "■ You’ve hit your usage limit. Try again at 3:05 PM.", true, "", today(15, 5)},
		{"usage limit, no reset", "protocol/src/error.rs:994", "■ You’ve hit your usage limit. Try again later.", true, "", time.Time{}},
		{"usage limit for a model, or try again", "protocol/src/error.rs:895", "■ You’ve hit your usage limit for GPT-5.5. Switch to another model now, or try again at 3:05 PM.", true, "", today(15, 5)},
		{"usage limit with promo, pro copy", "protocol/src/error.rs:969", "■ You’ve hit your usage limit. Visit https://chatgpt.com/settings/usage to purchase more credits or try again at 3:05 PM.", true, "", today(15, 5)},
		{"usage limit, plus copy", "protocol/src/error.rs:942", "■ You’ve hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), visit https://chatgpt.com/settings/usage to purchase more credits or try again at 3:05 PM.", true, "", today(15, 5)},
		// Date form: format_retry_timestamp, "%b %-d{suffix}, %Y %-I:%M %p" (error.rs:1007-1030).
		{"usage limit, dated st", "protocol/src/error.rs:1007", "■ You’ve hit your usage limit. Try again at Dec 1st, 2026 3:05 PM.", true, "", time.Date(2026, 12, 1, 15, 5, 0, 0, time.UTC)},
		{"usage limit, dated nd", "protocol/src/error.rs:1007", "■ You’ve hit your usage limit. Try again at Dec 2nd, 2026 9:00 AM.", true, "", time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)},
		{"usage limit, dated th", "protocol/src/error.rs:1020", "■ You’ve hit your usage limit. Try again at Dec 4th, 2026 3:05 PM.", true, "", time.Date(2026, 12, 4, 15, 5, 0, 0, time.UTC)},
		// Dec 11th is 12 days out: past maxResetAhead (8 days), so no reset (fallback).
		{"usage limit, dated th 11, too far", "protocol/src/error.rs:1020", "■ You’ve hit your usage limit. Try again at Dec 11th, 2026 3:05 PM.", true, "", time.Time{}},
		{"usage limit, dated, or try again", "protocol/src/error.rs:1001", "■ You’ve hit your usage limit for GPT-5.5. Switch to another model now, or try again at Dec 1st, 2026 3:05 PM.", true, "", time.Date(2026, 12, 1, 15, 5, 0, 0, time.UTC)},

		// (b) Gave up on a 429 with no usage body: no reset time, the fallback wait applies.
		{"retry limit gave up, 429", "protocol/src/error.rs:859", "■ exceeded retry limit, last status: 429 Too Many Requests, request id: req_123", true, "", time.Time{}},
		{"retry limit gave up, error cell", "protocol/src/error.rs:859", "■ exceeded retry limit, last status: 429 Too Many Requests, request id: req_123", true, "", time.Time{}},
		{"retry limit gave up, exec", "exec/src/event_processor_with_human_output.rs:340", "ERROR: exceeded retry limit, last status: 429 Too Many Requests, request id: req_123", true, "", time.Time{}},

		// (b) Upstream rate limit that gave up, with the server's retry wait.
		{"upstream rate limit, decimal wait", "codex-api/src/sse/responses.rs:1120", "■ rate limit exceeded: Rate limit reached for gpt-5.1 in organization org-AAA on tokens per min (TPM): Limit 30000, Used 22999, Requested 12528. Please try again in 11.054s. Visit https://platform.openai.com/account/rate-limits to learn more.", true, "", now.Add(11054 * time.Millisecond)},
		{"upstream rate limit, whole seconds", "codex-api/src/sse/responses.rs:1138", "■ Rate limit reached. Please try again in 1s.", true, "", now.Add(time.Second)},
		{"upstream rate limit, milliseconds", "codex-api/src/sse/responses_error.rs:121", "■ Rate limit reached. Please try again in 250ms.", true, "", now.Add(250 * time.Millisecond)},

		// Bare or indented copy is not Codex's error cell: a retry-status detail line
		// is bare, so these must not arm (gateCodexCell, detect.go).
		{"bare upstream rate limit", "codex-api/src/sse/responses.rs:1120", "rate limit exceeded: Please try again in 11.054s.", false, "", time.Time{}},
		{"indented upstream rate limit", "codex-api/src/sse/responses.rs:1120", "    rate limit exceeded: Please try again in 11.054s.", false, "", time.Time{}},
		{"bare retry limit sentence", "protocol/src/error.rs:859", "exceeded retry limit, last status: 429 Too Many Requests, request id: req_9", false, "", time.Time{}},
		{"bare usage limit line", "protocol/src/error.rs:976", "You’ve hit your usage limit. Try again at 3:05 PM.", false, "", time.Time{}},
		{"under a reconnect line", "core/src/responses_retry.rs:174", "Reconnecting... 2/5\nrate limit exceeded: Please try again in 11.054s.", false, "", time.Time{}},
		{"same line as reconnect", "core/src/responses_retry.rs:174", "Reconnecting... 2/5 rate limit exceeded: Please try again in 11.054s.", false, "", time.Time{}},
		// Positive: exec's label, retry sentence.
		{"exec retry limit sentence", "exec/src/event_processor_with_human_output.rs:264", "ERROR: exceeded retry limit, last status: 429 Too Many Requests, request id: req_123", true, "", time.Time{}},

		// (a) and (d): never a trigger.
		{"stream retry counter", "core/src/responses_retry.rs:174", "Reconnecting... 2/5", false, "", time.Time{}},
		{"busy reconnect status", "tui/src/chatwidget/protocol.rs:249", "Server is busy, reconnecting 2/5", false, "", time.Time{}},
		{"retry detail under a status line", "tui/src/chatwidget/streaming.rs:526", "Server is busy, reconnecting 1/5 · exceeded retry limit, last status: 429 Too Many Requests, request id: req_1", false, "", time.Time{}},
		{"retry detail under a status line, upstream", "tui/src/chatwidget/streaming.rs:526", "Server is busy, reconnecting 1/5 · rate limit exceeded: Please try again in 11.054s.", false, "", time.Time{}},
		{"stream disconnected detail", "protocol/src/error.rs:130", "stream disconnected before completion: connection reset", false, "", time.Time{}},
		{"5xx retry limit is not a 429", "codex-api/src/api_bridge.rs:317", "exceeded retry limit, last status: 500 Internal Server Error, request id: req_2", false, "", time.Time{}},
		{"model at capacity", "protocol/src/error.rs:211", "■ Selected model is at capacity. Please try a different model.", false, "", time.Time{}},
		{"high demand", "protocol/src/error.rs:243", "■ We’re currently experiencing high demand, which may cause temporary errors.", false, "", time.Time{}},
		{"agent thread limit", "protocol/src/error.rs:152", "agent thread limit reached", false, "", time.Time{}},
		{"status limit row with reset", "tui/src/status/card.rs:548", "5h limit: 80% used (resets 3:05 PM)", false, "", time.Time{}},
		{"usage notice, percent left", "tui/src/chatwidget/usage_notice.rs:50", "⚠ 5h limit: only 4% left · resets at 3:05 PM · /status", false, "", time.Time{}},
		{"heads up, less than", "tui/src/chatwidget/rate_limits.rs:68", "Heads up, you have less than 5% of your 5h limit left. Run /status for a breakdown.", false, "", time.Time{}},
		{"no longer close", "tui/src/chatwidget/rate_limits.rs:536", "You’re no longer close to your usage limit.", false, "", time.Time{}},
		{"reset popup title", "tui/src/chatwidget/usage.rs:106", "Usage limit resets", false, "", time.Time{}},
		{"no resets available", "tui/src/chatwidget/usage.rs:142", "You don't have any usage limit resets available.", false, "", time.Time{}},
		{"approaching rate limits", "tui/src/chatwidget/rate_limits.rs:627", "Approaching rate limits", false, "", time.Time{}},
		{"credit row", "tui/src/status/rate_limits.rs:351", "Monthly credit limit: 3 of 10 credits used", false, "", time.Time{}},
		{"interrupted notice", "tui/src/history_cell/notices.rs:353", "■ Conversation interrupted - use /feedback if something went wrong", false, "", time.Time{}},
		{"glyph in prose", "(prose)", "the ■ marker shows when the usage limit reached 80% of plan", false, "", time.Time{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, ok := Detect("codex", c.text, now)
			if ok != c.hit {
				t.Fatalf("[%s] Detect(%q) = %v, want %v (%+v)", c.src, c.text, ok, c.hit, h)
			}
			if spend := HasSpend("codex", c.text); spend != (c.kind == KindSpend) {
				t.Fatalf("[%s] HasSpend = %v for %q, want %v", c.src, spend, c.text, c.kind == KindSpend)
			}
			if !c.hit {
				return
			}
			if h.Kind != c.kind {
				t.Fatalf("[%s] kind = %q, want %q", c.src, h.Kind, c.kind)
			}
			if !h.ResetAt.Equal(c.at) {
				t.Fatalf("[%s] reset = %v, want %v", c.src, h.ResetAt, c.at)
			}
		})
	}
}

// TestCodexCellGlyphIsCodexOnly: the ■ error cell is Codex's own. Other agents
// that print the same words after a ■ are not limit events.
func TestCodexCellGlyphIsCodexOnly(t *testing.T) {
	for _, agent := range []string{"claude", "vibe"} {
		for _, text := range []string{
			"■ You've hit your usage limit · resets in 2h",
			"■ Error: usage limit reached",
		} {
			if h, ok := Detect(agent, text, now); ok {
				t.Errorf("%s: Detect(%q) hit %+v, want none", agent, text, h)
			}
		}
	}
	const hermes = "■ rate-limited every one of 5 attempts — its usage limit resets in ~5h. Send /retry after that."
	if h, ok := (Config{}).DetectMessage("hermes", hermes, now); ok {
		t.Errorf("hermes DetectMessage(%q) hit %+v, want none", hermes, h)
	}
	if _, ok := Detect("codex", "■ You've hit your usage limit · resets in 2h", now); !ok {
		t.Error("codex: ■ You've hit your usage limit is no longer a hit")
	}
}

// TestSpendRulesGateByAgentCell: the spend rules are shared across agents, but
// each needs the agent's own event gate. The ■ cell reaches a spend rule for
// Codex only.
func TestSpendRulesGateByAgentCell(t *testing.T) {
	cases := []struct {
		agent, text string
		spend       bool
	}{
		{"claude", "■ Your workspace is out of credits.", false},
		{"hermes", "■ spend limit reached", false},
		{"vibe", "■ budget exhausted", false},
		{"codex", "■ Your workspace is out of credits.", true},
		{"codex", "ERROR: Your workspace is out of credits.", true},
		{"claude", "Error: spend limit reached", true},
		{"claude", "  ⎿  spend limit reached", true},
	}
	for _, c := range cases {
		if got := HasSpend(c.agent, c.text); got != c.spend {
			t.Errorf("HasSpend(%q, %q) = %v, want %v", c.agent, c.text, got, c.spend)
		}
	}
	// The generic quota line keeps its codex cell reading: Codex prints it in ■.
	if _, ok := Detect("codex", "■ quota exceeded", now); !ok {
		t.Error("codex: ■ quota exceeded is no longer a hit")
	}
	if _, ok := Detect("claude", "■ quota exceeded", now); ok {
		t.Error("claude: ■ quota exceeded is a hit")
	}
}

// TestRelativeDecimalAndMsWaitsAreCodexOnly: "ms" and decimal-second waits are
// Codex's retry text. Other agents do not read them, and no reset under a
// minute is scheduled sooner than one minute after detection.
func TestRelativeDecimalAndMsWaitsAreCodexOnly(t *testing.T) {
	cfg := Defaults()
	floor := now.Add(MinResetWait + cfg.Jitter)

	h, ok := Detect("claude", "You've hit your limit · resets in 250ms", now)
	if !ok {
		t.Fatal("claude: no hit for a limit with a 250ms reset")
	}
	if !h.ResetAt.IsZero() {
		t.Errorf("claude: ResetAt = %v, want none (ms is Codex text)", h.ResetAt)
	}
	if got := Schedule(h, 1, now, cfg); got.Before(floor) {
		t.Errorf("claude: scheduled %v, want no sooner than %v", got, floor)
	}

	h, ok = Detect("claude", "You've hit your limit · resets in 30s", now)
	if !ok {
		t.Fatal("claude: no hit for a limit with a 30s reset")
	}
	if got := Schedule(h, 1, now, cfg); !got.Equal(floor) {
		t.Errorf("claude 30s reset: scheduled %v, want %v (one minute floor, then jitter)", got, floor)
	}

	h, ok = Detect("codex", "■ Rate limit reached. Please try again in 11.054s.", now)
	if !ok {
		t.Fatal("codex: no hit for a decimal wait")
	}
	if want := now.Add(11054 * time.Millisecond); !h.ResetAt.Equal(want) {
		t.Errorf("codex: ResetAt = %v, want %v", h.ResetAt, want)
	}
	if got := Schedule(h, 1, now, cfg); !got.Equal(floor) {
		t.Errorf("codex 11.054s: scheduled %v, want %v", got, floor)
	}
}

// A Codex copy of a built-in is the original in every field but the gate and
// the agent (which must stay "codex"): a field added to builtin is carried over.
func TestWithCodexCellsCopiesEveryField(t *testing.T) {
	re := regexp.MustCompile(`x`)
	src := []builtin{
		{agent: "*", kind: KindSpend, gate: gateEvent, re: re, tui: true},
		{agent: "!claude", kind: KindSpend, gate: gateEventNotRetry, re: re, tui: false},
		{agent: "*", kind: KindSpend, gate: gateHermesClock, re: re, tui: true},
	}
	out := withCodexCells(src)
	if len(out) != 5 {
		t.Fatalf("got %d builtins, want 5 (3 originals + 2 codex copies)", len(out))
	}
	for i, orig := range src {
		if out[2*i] != orig {
			t.Errorf("original %d changed: %+v", i, out[2*i])
		}
	}
	wantGate := map[gate]gate{gateEvent: gateCodexCell, gateEventNotRetry: gateCodexCellNotRetry}
	ci := 0
	for _, b := range out {
		if b.agent != "codex" {
			continue
		}
		ci++
		orig := src[0]
		if b.gate == gateCodexCellNotRetry {
			orig = src[1]
		}
		if want := wantGate[orig.gate]; b.gate != want {
			t.Errorf("copy gate = %v, want %v", b.gate, want)
		}
		// Every field but the gate (and the agent, which stays "codex") is
		// the original's: a struct comparison covers fields added later.
		want := orig
		want.gate, want.agent = b.gate, "codex"
		if b != want {
			t.Errorf("copy = %+v, want the original with its gate changed: %+v", b, want)
		}
	}
	if ci != 2 {
		t.Fatalf("got %d codex copies, want 2", ci)
	}
}
