package notify

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestDefaults(t *testing.T) {
	c := Defaults()
	if !c.Bell || c.Desktop || c.PTYIdleDone {
		t.Fatalf("defaults: bell=%v desktop=%v pty_idle_done=%v", c.Bell, c.Desktop, c.PTYIdleDone)
	}
	if c.Quiet != 10*time.Second {
		t.Fatalf("quiet = %v, want 10s", c.Quiet)
	}
	for _, e := range AllEvents {
		if !c.Enabled(e) {
			t.Fatalf("%s not enabled by default", e)
		}
	}
}

func TestParseMissingSectionGivesDefaults(t *testing.T) {
	c, err := Parse("theme = \"light\"\n[resume]\nenabled = true\n")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c, Defaults()) {
		t.Fatalf("got %+v, want defaults", c)
	}
}

func TestParseFullSection(t *testing.T) {
	src := `
[notify]
bell = false
desktop = true
on = ["waiting", "error"]
pty_idle_done = true
quiet_seconds = 0
`
	c, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if c.Bell || !c.Desktop || !c.PTYIdleDone || c.Quiet != 0 {
		t.Fatalf("got %+v", c)
	}
	if !c.Enabled(Waiting) || !c.Enabled(Error) || c.Enabled(Done) || c.Enabled(Limit) {
		t.Fatalf("on subset not applied: %v", c.On)
	}
}

func TestParseEmptyOnListDisablesAll(t *testing.T) {
	c, err := Parse("[notify]\non = []\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range AllEvents {
		if c.Enabled(e) {
			t.Fatalf("%s enabled with on = []", e)
		}
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]string{
		"unknown key":       "[notify]\nbel = true\n",
		"bell not bool":     "[notify]\nbell = \"yes\"\n",
		"desktop not bool":  "[notify]\ndesktop = 1\n",
		"on not list":       "[notify]\non = \"done\"\n",
		"on unknown event":  "[notify]\non = [\"chat\"]\n",
		"on not strings":    "[notify]\non = [1]\n",
		"quiet negative":    "[notify]\nquiet_seconds = -1\n",
		"quiet too big":     "[notify]\nquiet_seconds = 999999\n",
		"quiet not int":     "[notify]\nquiet_seconds = \"10\"\n",
		"section not table": "notify = 3\n",
		"focus not bool":    "[notify]\nfocus_tracking = \"yes\"\n",
		"invalid toml":      "[notify\n",
	}
	for name, src := range cases {
		if _, err := Parse(src); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestParseErrorDoesNotEchoFile(t *testing.T) {
	_, err := Parse("[notify]\nsecret_token = \"abc123\"\n")
	if err == nil || strings.Contains(err.Error(), "abc123") {
		t.Fatalf("error %v must name the key at most, never the value", err)
	}
}

func TestLimiterRateLimitsPerPane(t *testing.T) {
	l := NewLimiter(10 * time.Second)
	t0 := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	if !l.Allow(1, Done, t0) {
		t.Fatal("first notification refused")
	}
	if l.Allow(1, Done, t0.Add(9*time.Second)) {
		t.Fatal("pane 1 allowed inside the quiet period")
	}
	if !l.Allow(2, Done, t0.Add(time.Second)) {
		t.Fatal("pane 2 limited by pane 1")
	}
	if !l.Allow(1, Done, t0.Add(10*time.Second)) {
		t.Fatal("pane 1 refused at the end of the quiet period")
	}
}

// The quiet period is per pane and per event kind: a resumed does not hold
// back a waiting of the same pane, and only a second waiting inside the
// window is dropped.
func TestLimiterQuietIsPerKind(t *testing.T) {
	l := NewLimiter(10 * time.Second)
	t0 := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	if !l.Allow(1, Resumed, t0) {
		t.Fatal("resumed refused")
	}
	if !l.Allow(1, Waiting, t0.Add(3*time.Second)) {
		t.Fatal("a waiting 3s after a resumed of the same pane was dropped")
	}
	// Three more kinds fit the burst limit (five in the window, with the two above).
	for _, e := range []Event{Done, Error, Limit} {
		if !l.Allow(1, e, t0.Add(4*time.Second)) {
			t.Fatalf("%s held back by another kind's window", e)
		}
	}
	if l.Allow(1, Waiting, t0.Add(6*time.Second)) {
		t.Fatal("second waiting 3s after the first was not dropped")
	}
}

func TestLimiterRefusedDoesNotExtendWindow(t *testing.T) {
	l := NewLimiter(10 * time.Second)
	t0 := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	l.Allow(1, Done, t0)
	l.Allow(1, Done, t0.Add(5*time.Second)) // refused
	if !l.Allow(1, Done, t0.Add(10*time.Second)) {
		t.Fatal("a refused notification moved the window")
	}
}

func TestZeroQuietAllowsAll(t *testing.T) {
	l := NewLimiter(0)
	t0 := time.Now()
	if !l.Allow(1, Done, t0) || !l.Allow(1, Done, t0) {
		t.Fatal("quiet 0 must allow every notification")
	}
}

func TestArgsAreTitleAndBodyOnly(t *testing.T) {
	title, body := Message("claude", "review", Waiting)
	got := Args(title, body)
	want := []string{"-a", "bearcub", "bearcub: waiting", "claude in review"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestMessageStripsControlsAndCaps(t *testing.T) {
	_, body := Message("cl\x1b[31maude\n", strings.Repeat("x", 100), Done)
	if strings.ContainsAny(body, "\x1b\n") {
		t.Fatalf("control characters survived: %q", body)
	}
	if !strings.HasPrefix(body, "claude in ") {
		t.Fatalf("body = %q", body)
	}
	if n := len([]rune(body)); n > 40+4+40 {
		t.Fatalf("body too long: %d runes", n)
	}
}

func TestFocusTrackingDefaultsOnAndParses(t *testing.T) {
	if !Defaults().FocusTracking {
		t.Fatal("focus_tracking must default to on")
	}
	c, err := Parse("[notify]\nfocus_tracking = false\n")
	if err != nil {
		t.Fatal(err)
	}
	if c.FocusTracking {
		t.Fatal("focus_tracking = false was not applied")
	}
}

// The two auto-resume events are config names, on by default.
func TestAutoResumeEventsAreConfigNamesOnByDefault(t *testing.T) {
	d := Defaults()
	if !d.Enabled(Resumed) || !d.Enabled(GaveUp) {
		t.Fatalf("defaults %v lack resumed or gave_up", d.On)
	}
	if string(Resumed) != "resumed" || string(GaveUp) != "gave_up" {
		t.Fatalf("names %q %q", Resumed, GaveUp)
	}
	cfg, err := Parse("[notify]\non = [\"resumed\", \"gave_up\"]\n")
	if err != nil || len(cfg.On) != 2 || !cfg.Enabled(GaveUp) || cfg.Enabled(Done) {
		t.Fatalf("on = resumed, gave_up: cfg %+v err %v", cfg, err)
	}
	if _, err := Parse("[notify]\non = [\"gave up\"]\n"); err == nil {
		t.Fatal("the spaced name \"gave up\" must be refused")
	}
}

// The body is "agent in tab: detail"; the detail is sanitized and capped.
func TestMessageDetailBody(t *testing.T) {
	title, body := MessageDetail("claude", "work", GaveUp, GaveUpDetail(3))
	if title != "bearcub: gave_up" || body != "claude in work: auto-resume gave up after 3 attempts" {
		t.Fatalf("got %q / %q", title, body)
	}
	_, body = MessageDetail("claude", "work", Resumed, SentDetail("go\x1b[31m on"))
	if body != `claude in work: sent "go on"` {
		t.Fatalf("escape not removed: %q", body)
	}
	_, plain := Message("claude", "work", Done)
	if plain != "claude in work" {
		t.Fatalf("Message body changed: %q", plain)
	}
}

// A sent message is capped at 40 runes, ending in an ellipsis.
func TestSentDetailCapsMessageAt40Runes(t *testing.T) {
	long := strings.Repeat("é", 60)
	got := SentDetail(long)
	inner := strings.TrimSuffix(strings.TrimPrefix(got, `sent "`), `"`)
	if utf8.RuneCountInString(inner) > 40 || !strings.HasSuffix(inner, "…") {
		t.Fatalf("inner = %q (%d runes)", inner, utf8.RuneCountInString(inner))
	}
}

func TestLimiterForgetDropsEveryKindOfOnePane(t *testing.T) {
	l := NewLimiter(10 * time.Second)
	t0 := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	// One kind per burst window, so the burst limit does not refuse any of them.
	for i, e := range AllEvents {
		l.Allow(1, e, t0.Add(time.Duration(i)*BurstWindow))
	}
	t1 := t0.Add(time.Duration(len(AllEvents)) * BurstWindow)
	l.Allow(2, Done, t1)
	l.Forget(1)
	if len(l.last) != 1 {
		t.Fatalf("after Forget(1) %d windows left, want 1 (pane 2)", len(l.last))
	}
	if !l.Allow(1, Done, t1.Add(time.Second)) {
		t.Fatal("forgotten pane 1 still held back inside its old window")
	}
	if l.Allow(2, Done, t1.Add(time.Second)) {
		t.Fatal("Forget(1) dropped pane 2's window")
	}
}

func TestLimiterForgetNilSafe(t *testing.T) {
	var l *Limiter
	l.Forget(1)
}

// Token shapes in the agent name, the tab name, the sent message or the detail
// never reach a notification body.
func TestNotifyBodiesMaskTokenShapes(t *testing.T) {
	const tok = "sk-ant-api03-FAKEFAKEFAKEFAKEFAKE1234"
	const hex = "9f8e7d6c5b4a39281706f5e4d3c2b1a0"
	sent := SentDetail("retry with " + tok + " now")
	if strings.Contains(sent, "FAKEFAKE") {
		t.Fatalf("SentDetail leaks the token: %q", sent)
	}
	_, body := MessageDetail("agent "+tok, "tab "+hex, Resumed, sent)
	if strings.Contains(body, "FAKEFAKE") || strings.Contains(body, hex) {
		t.Fatalf("notify body leaks a token: %q", body)
	}
	if !strings.Contains(body, "••••") {
		t.Fatalf("notify body has no mask: %q", body)
	}
}

// notify-send reads the body as markup (a subset of HTML), so a tab or agent
// name, or a sent message, that holds & < > must reach it escaped.
func TestNotifySendBodyIsEscaped(t *testing.T) {
	title, body := Message("claude", `<a href="x">y</a>&`, Done)
	got := Args(title, body)
	want := []string{"-a", "bearcub", "bearcub: done", `claude in &lt;a href="x"&gt;y&lt;/a&gt;&amp;`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Args = %q, want %q", got, want)
	}
	_, body = MessageDetail("claude", "work", Resumed, SentDetail("a<b>&c"))
	if got := Args("t", body)[3]; got != `claude in work: sent "a&lt;b&gt;&amp;c"` {
		t.Fatalf("detail body = %q", got)
	}
}

// The escaping is for notify-send only: osascript shows its text as it is.
func TestOSAScriptBodyNotEscaped(t *testing.T) {
	_, body := Message("claude", `<a>&`, Done)
	p := Program{Path: OSAScriptPath, Backend: BackendOSAScript}
	if got := p.Args("t", body)[3]; got != "claude in <a>&" {
		t.Fatalf("osascript body = %q", got)
	}
}

// Across all panes, at most BurstMax notifications go out in BurstWindow, even
// with no per-pane quiet period. The rest are refused and counted.
func TestLimiterBurstCapAcrossPanes(t *testing.T) {
	l := NewLimiter(0)
	t0 := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	for pane := 1; pane <= BurstMax; pane++ {
		if !l.Allow(pane, Done, t0) {
			t.Fatalf("pane %d refused inside the burst", pane)
		}
	}
	if l.Allow(BurstMax+1, Done, t0) || l.Allow(BurstMax+2, Waiting, t0.Add(time.Second)) {
		t.Fatal("a notification past the burst was allowed")
	}
	if n := l.TakeSuppressed(); n != 2 {
		t.Fatalf("suppressed = %d, want 2", n)
	}
	if n := l.TakeSuppressed(); n != 0 {
		t.Fatalf("suppressed after take = %d, want 0", n)
	}
}

// The burst window slides: a notification goes out again once the oldest one
// is BurstWindow old. A refused one does not count as sent.
func TestLimiterBurstWindowSlides(t *testing.T) {
	l := NewLimiter(0)
	t0 := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	for pane := 1; pane <= BurstMax; pane++ {
		l.Allow(pane, Done, t0)
	}
	if l.Allow(10, Done, t0.Add(BurstWindow-time.Millisecond)) {
		t.Fatal("allowed inside the burst window")
	}
	if !l.Allow(10, Done, t0.Add(BurstWindow)) {
		t.Fatal("refused once the oldest notification left the window")
	}
}

// The count is carried by the next notification: a short phrase added to the
// detail, or the phrase alone when there is no detail.
func TestWithSuppressed(t *testing.T) {
	cases := []struct {
		detail string
		n      int
		want   string
	}{
		{"", 0, ""},
		{"", 3, "3 more held back"},
		{`sent "go"`, 1, `sent "go"; 1 more held back`},
	}
	for _, c := range cases {
		if got := WithSuppressed(c.detail, c.n); got != c.want {
			t.Fatalf("WithSuppressed(%q, %d) = %q, want %q", c.detail, c.n, got, c.want)
		}
	}
}

// A gave_up notice goes out even when the burst cap is full: it is rare and it
// matters. It does not take a burst slot, and its per-pane quiet still holds.
func TestLimiterGaveUpExemptFromBurst(t *testing.T) {
	l := NewLimiter(time.Second)
	t0 := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	for pane := 1; pane <= BurstMax; pane++ {
		if !l.Allow(pane, Done, t0) {
			t.Fatalf("pane %d refused inside the burst", pane)
		}
	}
	if l.Allow(10, Limit, t0) {
		t.Fatal("a limit notice went out past the burst cap")
	}
	if !l.Allow(10, GaveUp, t0) {
		t.Fatal("gave_up refused by the burst cap")
	}
	if l.Allow(10, GaveUp, t0.Add(time.Millisecond)) {
		t.Fatal("gave_up ignored its per-pane quiet period")
	}
	if !l.Allow(11, GaveUp, t0.Add(2*time.Second)) {
		t.Fatal("gave_up refused after the quiet period")
	}
	if n := l.TakeSuppressed(); n != 1 {
		t.Fatalf("suppressed = %d, want 1 (the limit notice only)", n)
	}
}
