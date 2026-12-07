//go:build unix

package ui

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/notify"
	"github.com/1xxalexx1/bearcub/internal/resume"
)

// runCall is one notify-send run the test recorded.
type runCall struct {
	path string
	args []string
}

// rig is a model with fake clock, a BEL buffer and a recorded notify-send.
type rig struct {
	m     Model
	now   *time.Time
	bell  *bytes.Buffer
	calls *[]runCall
}

func newRig(t *testing.T, cfg notify.Config) rig {
	t.Helper()
	now := t0
	m := withClock(detectModel(catAgents), &now)
	var buf bytes.Buffer
	var calls []runCall
	m.notifyCfg = cfg
	m.notifyLimit = notify.NewLimiter(cfg.Quiet)
	m.bellOut = &buf
	m.runNotify = func(path string, args ...string) error {
		calls = append(calls, runCall{path, args})
		return nil
	}
	m.lookPath = func(string) (string, error) { return "/fake/bin/notify-send", nil }
	return rig{m: m, now: &now, bell: &buf, calls: &calls}
}

// bells runs cmd and counts the BEL bytes that run wrote.
func (r rig) bells(cmd tea.Cmd) int {
	r.bell.Reset()
	collect(cmd)
	return bytes.Count(r.bell.Bytes(), []byte{'\a'})
}

// underlined reports whether an SGR sequence in s turns underline on.
var underlineSGR = regexp.MustCompile(`\x1b\[([0-9;]*;)?4(;[0-9;]*)?m`)

func underlined(s string) bool { return underlineSGR.MatchString(s) }

// exitPane sends the exit of pane id's current launch with code.
func exitPane(t *testing.T, m Model, id, code int) (Model, tea.Cmd) {
	t.Helper()
	tb, i := m.locate(id)
	if tb == nil {
		t.Fatalf("pane %d not found", id)
	}
	return update(t, m, exitMsg{pane: id, sess: tb.panes[i].sess, code: code})
}

// noop is a message that changes nothing but still runs the attention pass.
var noop = tea.WindowSizeMsg{Width: 80, Height: 24}

// twoTabsWithCat launches cat in tab 1 (pane 1) and opens tab 2 (pane 2), which is active.
func twoTabsWithCat(t *testing.T, cfg notify.Config) rig {
	t.Helper()
	r := newRig(t, cfg)
	r.m = launch(t, r.m)
	r.m = prefixed(t, r.m, 'c')
	return r
}

func TestDoneOfBackgroundPaneBellsAndFlagsTab(t *testing.T) {
	r := twoTabsWithCat(t, notify.Defaults())
	m, cmd := exitPane(t, r.m, 1, 0)
	if n := r.bells(cmd); n != 1 {
		t.Fatalf("bells = %d, want 1", n)
	}
	if !m.tabs[0].panes[0].unseen || !tabUnseen(m.tabs[0]) {
		t.Fatal("background done pane not flagged unseen")
	}
	if tabUnseen(m.tabs[1]) {
		t.Fatal("the active tab must not be flagged")
	}
}

func TestVisibleFocusedPaneDoesNotNotify(t *testing.T) {
	r := newRig(t, notify.Defaults())
	r.m = launch(t, r.m) // pane 1 is focused in the active tab
	m, cmd := exitPane(t, r.m, 1, 0)
	if cmd != nil && r.bells(cmd) != 0 {
		t.Fatal("a visible, focused pane rang the bell")
	}
	if m.tabs[0].panes[0].unseen {
		t.Fatal("a visible, focused pane must not be flagged")
	}
	if len(*r.calls) != 0 {
		t.Fatal("notify-send ran for a visible pane")
	}
}

func TestUnfocusedPaneInSameTabNotifies(t *testing.T) {
	r := newRig(t, notify.Defaults())
	r.m = launch(t, r.m)
	r.m = prefixed(t, r.m, '|') // new picker pane takes focus; pane 1 is visible but unfocused
	m, cmd := exitPane(t, r.m, 1, 3)
	if n := r.bells(cmd); n != 1 {
		t.Fatalf("bells = %d, want 1", n)
	}
	if !m.tabs[0].panes[0].unseen {
		t.Fatal("unfocused error not flagged")
	}
	if m.tabs[0].panes[0].attn != attnError {
		t.Fatalf("attn = %v, want error", m.tabs[0].panes[0].attn)
	}
}

func TestBellOffAndNoChannelsMakeNoSound(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Bell = false
	r := twoTabsWithCat(t, cfg)
	m, cmd := exitPane(t, r.m, 1, 0)
	if cmd != nil && r.bells(cmd) != 0 {
		t.Fatal("bell = false still rang")
	}
	if !m.tabs[0].panes[0].unseen {
		t.Fatal("the in-app flag must not depend on the channels")
	}
}

func TestOnListFiltersEventKinds(t *testing.T) {
	cfg := notify.Defaults()
	cfg.On = []notify.Event{notify.Waiting}
	r := twoTabsWithCat(t, cfg)
	m, cmd := exitPane(t, r.m, 1, 0) // done is not in on
	if cmd != nil && r.bells(cmd) != 0 {
		t.Fatal("an event kind not in `on` notified")
	}
	if !m.tabs[0].panes[0].unseen {
		t.Fatal("the flag still applies when the kind is not notified")
	}
}

func TestQuietSecondsRateLimitsPerPane(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Quiet = 10 * time.Second
	r := twoTabsWithCat(t, cfg)
	r.m = prefixed(t, r.m, 'c') // tab 3 is active; tabs 1 and 2 are background
	m := r.m
	// Two explicit events on pane 1 five seconds apart: only the first rings.
	p := func() *pane { return &m.tabs[0].panes[0] }
	p().note = attnDone
	m, cmd := update(t, m, noop)
	if n := r.bells(cmd); n != 1 {
		t.Fatalf("first event bells = %d, want 1", n)
	}
	*r.now = r.now.Add(5 * time.Second)
	p().note = attnDone
	m, cmd = update(t, m, noop)
	if cmd != nil && r.bells(cmd) != 0 {
		t.Fatal("event inside the quiet period rang again")
	}
	// Another pane (pane 2, in a background tab) is not held back by pane 1.
	m.tabs[1].panes[0].note = attnError
	m, cmd = update(t, m, noop)
	if n := r.bells(cmd); n != 1 {
		t.Fatalf("other pane bells = %d, want 1", n)
	}
	// The window is measured from the last delivered notification (t0), not the refused one.
	*r.now = r.now.Add(5 * time.Second) // now t0+10s
	p().note = attnDone
	_, cmd = update(t, m, noop)
	if n := r.bells(cmd); n != 1 {
		t.Fatalf("event at the end of the quiet period bells = %d, want 1", n)
	}
}

func TestDesktopRunsNotifySendWithoutTranscript(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Bell = false
	cfg.Desktop = true
	r := twoTabsWithCat(t, cfg)
	const secret = "SECRET-PROMPT-xyzzy"
	m, _ := update(t, r.m, outputMsg{pane: 1, sess: r.m.tabs[0].panes[0].sess, data: []byte(secret + "\r\n")})
	_, cmd := exitPane(t, m, 1, 0)
	collect(cmd)
	if len(*r.calls) != 1 {
		t.Fatalf("notify-send runs = %d, want 1", len(*r.calls))
	}
	c := (*r.calls)[0]
	want := []string{"-a", "bearcub", "bearcub: done", "cat in cat"} // the tab takes its first agent's name
	if c.path != "/fake/bin/notify-send" || !reflect.DeepEqual(c.args, want) {
		t.Fatalf("run = %q %q, want %q", c.path, c.args, want)
	}
	if strings.Contains(strings.Join(c.args, " "), secret) {
		t.Fatal("transcript text reached notify-send")
	}
}

func TestDesktopOffNeverRunsNotifySend(t *testing.T) {
	r := twoTabsWithCat(t, notify.Defaults())
	_, cmd := exitPane(t, r.m, 1, 0)
	collect(cmd)
	if len(*r.calls) != 0 {
		t.Fatal("desktop = false ran notify-send")
	}
}

func TestDesktopWithoutNotifySendOnPathSaysSo(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Desktop = true
	r := twoTabsWithCat(t, cfg)
	r.m.lookPath = func(string) (string, error) { return "", os.ErrNotExist }
	m, cmd := exitPane(t, r.m, 1, 0)
	collect(cmd)
	if len(*r.calls) != 0 {
		t.Fatal("notify-send ran without being on PATH")
	}
	if !strings.Contains(m.notice, "notify-send") {
		t.Fatalf("notice = %q", m.notice)
	}
}

func TestPTYIdleDoneAfterTwentySecondsOfWork(t *testing.T) {
	cfg := notify.Defaults()
	cfg.PTYIdleDone = true
	r := twoTabsWithCat(t, cfg)
	sess := r.m.tabs[0].panes[0].sess
	m, _ := update(t, r.m, outputMsg{pane: 1, sess: sess, data: []byte("working\r\n")})
	// Output keeps coming for 25 seconds, then stops.
	for range 25 {
		*r.now = r.now.Add(time.Second)
		m, _ = update(t, m, outputMsg{pane: 1, sess: sess, data: []byte("x")})
	}
	*r.now = r.now.Add(2 * time.Second) // quiet for more than ptyWorkingFor
	m, cmd := update(t, m, ptyTickMsg{})
	if n := r.bells(cmd); n != 1 {
		t.Fatalf("idle after 27s of work bells = %d, want 1", n)
	}
	if !m.tabs[0].panes[0].unseen || m.tabs[0].panes[0].state != badgeIdle {
		t.Fatal("idle-done must flag the pane and leave the badge idle")
	}
}

func TestPTYIdleDoneOffAndShortWorkDoNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		on   bool
		work time.Duration
	}{{"off", false, 30 * time.Second}, {"short", true, 5 * time.Second}} {
		cfg := notify.Defaults()
		cfg.PTYIdleDone = tc.on
		r := twoTabsWithCat(t, cfg)
		sess := r.m.tabs[0].panes[0].sess
		m, _ := update(t, r.m, outputMsg{pane: 1, sess: sess, data: []byte("x")})
		*r.now = r.now.Add(tc.work)
		m, cmd := update(t, m, ptyTickMsg{})
		if cmd != nil && r.bells(cmd) != 0 {
			t.Fatalf("%s: idle rang", tc.name)
		}
		if m.tabs[0].panes[0].unseen {
			t.Fatalf("%s: idle flagged the pane", tc.name)
		}
	}
}

func TestLimitIsAttentionAndJumpable(t *testing.T) {
	r := twoTabsWithCat(t, notify.Defaults())
	m := r.m
	(&m).noteLimit(&m.tabs[0].panes[0], resume.Hit{})
	m, cmd := update(t, m, noop)
	if n := r.bells(cmd); n != 1 {
		t.Fatalf("limit bells = %d, want 1", n)
	}
	m = prefixed(t, m, 'a')
	if m.active != 0 || m.cur().focus != 1 {
		t.Fatalf("jump went to tab %d pane %d, want tab 0 pane 1", m.active, m.cur().focus)
	}
}

func TestJumpAttentionOldestFirstSkipsVisibleAndClearsOnVisit(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Bell = false
	r := newRig(t, cfg)
	r.m = launch(t, r.m) // tab 1, pane 1
	r.m = prefixed(t, r.m, 'c')
	r.m = launch(t, r.m) // tab 2, pane 2
	r.m = prefixed(t, r.m, 'c')
	m := r.m // tab 3 is active and visible

	*r.now = r.now.Add(time.Second)
	m, _ = exitPane(t, m, 2, 0) // tab 2 finishes first
	*r.now = r.now.Add(time.Second)
	m, _ = exitPane(t, m, 1, 1) // then tab 1 errors

	m = prefixed(t, m, 'a')
	if m.active != 1 {
		t.Fatalf("first jump went to tab %d, want tab 2 (oldest)", m.active+1)
	}
	m = prefixed(t, m, 'a')
	if m.active != 0 {
		t.Fatalf("second jump went to tab %d, want tab 1", m.active+1)
	}
	if tabUnseen(m.tabs[0]) || tabUnseen(m.tabs[1]) {
		t.Fatal("visited panes still flagged")
	}
	m = prefixed(t, m, 'a')
	if m.notice != "nothing needs attention" || m.active != 0 {
		t.Fatalf("with nothing left: notice %q, active %d", m.notice, m.active)
	}
}

func TestUnseenFlagClearsWhenTabIsVisited(t *testing.T) {
	r := twoTabsWithCat(t, notify.Defaults())
	m, _ := exitPane(t, r.m, 1, 0)
	if !tabUnseen(m.tabs[0]) {
		t.Fatal("precondition: tab 1 should be flagged")
	}
	m = prefixed(t, m, '1')
	if tabUnseen(m.tabs[0]) || m.tabs[0].panes[0].unseen {
		t.Fatal("visiting the tab did not clear the flag")
	}
}

func TestTabLabelUnderlinedOnlyWhileUnseen(t *testing.T) {
	withTrueColor(t)
	r := twoTabsWithCat(t, notify.Defaults())
	m, _ := exitPane(t, r.m, 1, 0)
	entries := tabEntries(m)
	if !underlined(entries[0]) {
		t.Fatalf("flagged tab label is not underlined: %q", entries[0])
	}
	if underlined(entries[1]) {
		t.Fatal("the active tab must not be underlined")
	}
	m = prefixed(t, m, '1')
	if underlined(tabEntries(m)[0]) {
		t.Fatal("label still underlined after the visit")
	}
}

func TestTabBarFrameIsExact(t *testing.T) {
	r := twoTabsWithCat(t, notify.Defaults())
	m, _ := exitPane(t, r.m, 1, 0)
	got := ansi.Strip(tabBar(m, 40))
	// Tab 1 is "cat" and done; the active tab 2 is unnamed, so it is "tab 2".
	want := " 1:cat ● " + " 2:tab 2 ● " + strings.Repeat(" ", 20)
	if got != want {
		t.Fatalf("tab bar = %q, want %q", got, want)
	}
}

func TestJumpAttentionIsInPalette(t *testing.T) {
	m := newRig(t, notify.Defaults()).m
	if !hasItem(m, "jump to next attention") {
		t.Fatal("palette does not list jump to next attention")
	}
}

func TestReadNotifyConfigFromFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "bearcub"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "[notify]\ndesktop = true\nquiet_seconds = 3\non = [\"done\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "bearcub", "config.toml"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := readNotifyConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Desktop || cfg.Quiet != 3*time.Second || !cfg.Enabled(notify.Done) || cfg.Enabled(notify.Waiting) {
		t.Fatalf("config = %+v", cfg)
	}
}

func TestReadNotifyConfigMissingFileGivesDefaults(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfg, err := readNotifyConfig()
	if err != nil || !reflect.DeepEqual(cfg, notify.Defaults()) {
		t.Fatalf("cfg %+v err %v", cfg, err)
	}
}

func TestDesktopOnDarwinUsesOSAScript(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Desktop = true
	r := twoTabsWithCat(t, cfg)
	r.m.goos = "darwin"
	r.m.lookPath = func(file string) (string, error) {
		if file == notify.OSAScriptPath {
			return file, nil
		}
		return "", os.ErrNotExist
	}
	_, cmd := exitPane(t, r.m, 1, 0)
	collect(cmd)
	if len(*r.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(*r.calls))
	}
	c := (*r.calls)[0]
	if c.path != notify.OSAScriptPath || len(c.args) != 4 || c.args[0] != "-e" {
		t.Fatalf("call = %+v", c)
	}
}

// With no desktop program on PATH the notice names the one expected on this OS.
func TestNoDesktopNotifierNoticeNamesBackend(t *testing.T) {
	for goos, want := range map[string]string{"darwin": "osascript", "linux": "notify-send"} {
		cfg := notify.Defaults()
		cfg.Desktop = true
		r := twoTabsWithCat(t, cfg)
		r.m.goos = goos
		r.m.lookPath = func(string) (string, error) { return "", os.ErrNotExist }
		m, cmd := exitPane(t, r.m, 1, 0)
		collect(cmd)
		if want := "notify: no desktop notifier on PATH (" + want + ")"; m.notice != want {
			t.Fatalf("%s: notice = %q, want %q", goos, m.notice, want)
		}
		if len(*r.calls) != 0 {
			t.Fatalf("%s: a notifier ran with none on PATH", goos)
		}
	}
}

// A queued explicit event (notifyPane) is raised like a badge change: the body
// carries its detail, and a background pane notifies.
func TestQueuedEventNotifiesWithDetail(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Desktop = true
	r := twoTabsWithCat(t, cfg)
	notifyPane(&r.m.tabs[0].panes[0], attnResumed, notify.SentDetail("go on"))
	m, cmd := update(t, r.m, noop)
	collect(cmd)
	if len(*r.calls) != 1 {
		t.Fatalf("notifications = %d, want 1", len(*r.calls))
	}
	c := (*r.calls)[0]
	if c.args[2] != "bearcub: resumed" || !strings.HasSuffix(c.args[3], `: sent "go on"`) {
		t.Fatalf("notification = %q / %q", c.args[2], c.args[3])
	}
	if m.tabs[0].panes[0].note != attnNone || m.tabs[0].panes[0].noteBody != "" {
		t.Fatal("queued event was not consumed")
	}
}

// A queued event for a pane the user is looking at is not notified.
func TestQueuedEventForFocusedPaneIsSilent(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Desktop = true
	r := newRig(t, cfg)
	r.m = launch(t, r.m) // pane 1 is focused in the active tab, window focused
	notifyPane(&r.m.tabs[0].panes[0], attnGaveUp, notify.SpendDetail)
	_, cmd := update(t, r.m, noop)
	collect(cmd)
	if len(*r.calls) != 0 {
		t.Fatalf("a focused pane notified: %v", *r.calls)
	}
}

// A queued note and the badge change of the same pass are both announced, the
// note first. The badge change (error) sets the unseen flag as it would alone.
func TestNoteAndBadgeChangeInSamePassBothAnnounced(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Bell = false
	cfg.Desktop = true
	r := twoTabsWithCat(t, cfg)
	notifyPane(&r.m.tabs[0].panes[0], attnResumed, notify.SentDetail("go on"))
	m, cmd := exitPane(t, r.m, 1, 3) // the note and the error badge in one pass
	collect(cmd)
	if len(*r.calls) != 2 {
		t.Fatalf("notifications = %d, want 2 (note, then badge change): %v", len(*r.calls), *r.calls)
	}
	if got := (*r.calls)[0].args[2]; got != "bearcub: resumed" {
		t.Fatalf("first notification = %q, want the note", got)
	}
	if got := (*r.calls)[1].args[2]; got != "bearcub: error" {
		t.Fatalf("second notification = %q, want the badge change", got)
	}
	if !m.tabs[0].panes[0].unseen {
		t.Fatal("badge change in the same pass as a note did not set unseen")
	}
}

// A queued gave_up subsumes the same-pass change to limited: one notice,
// gave_up, while the pane is still marked limited.
func TestGiveUpSubsumesSameBadgeLimit(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Desktop = true
	cfg.Bell = false
	r := twoTabsWithCat(t, cfg)
	p := &r.m.tabs[0].panes[0]
	notifyPane(p, attnGaveUp, notify.SpendDetail)
	p.limit = &limitState{id: 1, gaveUp: true, spend: true}
	m, cmd := update(t, r.m, noop)
	collect(cmd)
	if len(*r.calls) != 1 || (*r.calls)[0].args[2] != "bearcub: gave_up" {
		t.Fatalf("notifications = %v, want one gave_up", *r.calls)
	}
	if m.tabs[0].panes[0].attn != attnLimited {
		t.Fatalf("attn = %v, want limited (the badge change still happened)", m.tabs[0].panes[0].attn)
	}
}

// The quiet period is per pane and kind: a waiting 3s after a resumed of the
// same pane (quiet_seconds = 10) is notified too.
func TestWaitingAfterResumedWithinQuietBothNotified(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Quiet = 10 * time.Second
	r := twoTabsWithCat(t, cfg)
	m := r.m
	notifyPane(&m.tabs[0].panes[0], attnResumed, notify.SentDetail("continue"))
	m, cmd := update(t, m, noop)
	if n := r.bells(cmd); n != 1 {
		t.Fatalf("resumed bells = %d, want 1", n)
	}
	*r.now = r.now.Add(3 * time.Second)
	notifyPane(&m.tabs[0].panes[0], attnWaiting, "")
	_, cmd = update(t, m, noop)
	if n := r.bells(cmd); n != 1 {
		t.Fatalf("waiting 3s after resumed bells = %d, want 1", n)
	}
}

// Two waitings of one pane 3s apart: the second is dropped (unchanged).
func TestSecondWaitingWithinQuietDropped(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Quiet = 10 * time.Second
	r := twoTabsWithCat(t, cfg)
	m := r.m
	notifyPane(&m.tabs[0].panes[0], attnWaiting, "")
	m, cmd := update(t, m, noop)
	if n := r.bells(cmd); n != 1 {
		t.Fatalf("first waiting bells = %d, want 1", n)
	}
	*r.now = r.now.Add(3 * time.Second)
	notifyPane(&m.tabs[0].panes[0], attnWaiting, "")
	_, cmd = update(t, m, noop)
	if cmd != nil && r.bells(cmd) != 0 {
		t.Fatal("second waiting inside the quiet period rang")
	}
}

// A gave_up the user is not told about (not in `on`) does not subsume the limit
// of the same pass: the limit is announced as it would be alone.
func TestGiveUpNotInOnLetsLimitAnnounce(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Desktop = true
	cfg.Bell = false
	cfg.On = []notify.Event{notify.Limit}
	r := twoTabsWithCat(t, cfg)
	p := &r.m.tabs[0].panes[0]
	notifyPane(p, attnGaveUp, notify.SpendDetail)
	p.limit = &limitState{id: 1, gaveUp: true, spend: true}
	m, cmd := update(t, r.m, noop)
	collect(cmd)
	if len(*r.calls) != 1 || (*r.calls)[0].args[2] != "bearcub: limit" {
		t.Fatalf("notifications = %v, want one limit (gave_up is off)", *r.calls)
	}
	if m.tabs[0].panes[0].attn != attnLimited {
		t.Fatalf("attn = %v, want limited", m.tabs[0].panes[0].attn)
	}
}

// A gave_up held back by the pane's quiet period does not subsume the limit
// either: nothing about the give-up reached the user, so the limit is announced.
func TestGiveUpQuietLimitedLetsLimitAnnounce(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Desktop = true
	cfg.Bell = false
	r := twoTabsWithCat(t, cfg)
	p := &r.m.tabs[0].panes[0]
	if !r.m.notifyLimit.Allow(p.id, notify.GaveUp, *r.now) {
		t.Fatal("setup: first gave_up not allowed")
	}
	notifyPane(p, attnGaveUp, notify.SpendDetail)
	p.limit = &limitState{id: 1, gaveUp: true, spend: true}
	_, cmd := update(t, r.m, noop)
	collect(cmd)
	if len(*r.calls) != 1 || (*r.calls)[0].args[2] != "bearcub: limit" {
		t.Fatalf("notifications = %v, want one limit (gave_up is quiet-limited)", *r.calls)
	}
}

// A tab name with markup reaches notify-send escaped, so the body cannot carry
// a link or a tag. A directory name cannot hold "/" (so not "</a>"), and
// filepath.Base is what names a tab from its directory, so that case uses a
// slash-free name.
func TestDesktopEscapesMarkupInTabName(t *testing.T) {
	cases := []struct {
		name, dir, want string
	}{
		{name: `<a href="x">y</a>&`, want: `cat in &lt;a href="x"&gt;y&lt;/a&gt;&amp;`},
		{dir: filepath.Join(t.TempDir(), `<a href="x">y<b>&`), want: `cat in &lt;a href="x"&gt;y&lt;b&gt;&amp;`},
	}
	for _, c := range cases {
		cfg := notify.Defaults()
		cfg.Bell = false
		cfg.Desktop = true
		r := twoTabsWithCat(t, cfg)
		r.m.tabs[0].name = c.name
		r.m.tabs[0].dir = c.dir
		m, _ := update(t, r.m, outputMsg{pane: 1, sess: r.m.tabs[0].panes[0].sess, data: []byte("x\r\n")})
		_, cmd := exitPane(t, m, 1, 0)
		collect(cmd)
		if len(*r.calls) != 1 {
			t.Fatalf("%q: notify-send runs = %d, want 1", c.want, len(*r.calls))
		}
		if got := (*r.calls)[0].args[3]; got != c.want {
			t.Fatalf("body = %q, want %q", got, c.want)
		}
	}
}

// Once the burst across panes is used up, the next notification carries how
// many were held back, and the count is then cleared.
func TestDesktopBurstCountRidesOnNextNotice(t *testing.T) {
	cfg := notify.Defaults()
	cfg.Bell = false
	cfg.Desktop = true
	cfg.Quiet = 0
	r := twoTabsWithCat(t, cfg)
	for i := 0; i < notify.BurstMax; i++ {
		r.m.notifyLimit.Allow(100+i, notify.Done, *r.now)
	}
	m, _ := update(t, r.m, outputMsg{pane: 1, sess: r.m.tabs[0].panes[0].sess, data: []byte("x\r\n")})
	_, cmd := exitPane(t, m, 1, 0)
	collect(cmd)
	if len(*r.calls) != 0 {
		t.Fatalf("notice inside a used-up burst went out: %q", (*r.calls)[0].args)
	}
	*r.now = r.now.Add(notify.BurstWindow)
	_, cmd = exitPane(t, m, 1, 1) // done became error: a new notice for the same pane
	collect(cmd)
	if len(*r.calls) != 1 {
		t.Fatalf("notice after the window = %d runs, want 1", len(*r.calls))
	}
	if got := (*r.calls)[0].args[3]; got != "cat in cat: 1 more held back" {
		t.Fatalf("body = %q", got)
	}
}
