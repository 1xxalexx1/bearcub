// Package notify decides which attention events reach the user outside the
// app: the [notify] section of config.toml, a per-pane rate limit, and the
// notify-send argument list. It is pure: no I/O, and the caller passes "now".
//
// Messages carry only the agent name, the tab name, the event kind and, for
// auto-resume events, a short detail (the message sent, capped). Never
// transcript text, prompts, environment or secrets.
package notify

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tomledit "github.com/npikall/toml-edit"
	"github.com/npikall/toml-edit/eval"

	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// Event is an attention event kind. The names are the ones config.toml uses.
type Event string

const (
	Waiting Event = "waiting" // a permission prompt is open
	Done    Event = "done"    // a chat turn ended, a PTY child exited 0, or a PTY agent went idle after work
	Error   Event = "error"   // a chat turn or start failed, a PTY child exited non-zero
	Limit   Event = "limit"   // a usage limit was hit
	Resumed Event = "resumed" // auto-resume sent its message, or relaunched the agent
	GaveUp  Event = "gave_up" // auto-resume stopped: max_attempts reached, or a spend cap
)

// AllEvents lists every event kind in config order.
var AllEvents = []Event{Waiting, Done, Error, Limit, Resumed, GaveUp}

// maxSentRunes caps the auto-resume message shown in a notification.
const maxSentRunes = 40

// Defaults for the [notify] section.
const (
	DefaultQuiet = 10 * time.Second
	maxQuietSecs = 3600
)

// Config is the [notify] section.
type Config struct {
	Bell        bool          // write BEL to the terminal
	Desktop     bool          // run notify-send when it is on PATH
	On          []Event       // which events notify at all
	PTYIdleDone bool          // a PTY agent that went idle after work counts as done (heuristic)
	Quiet       time.Duration // at least this long between two notifications for one pane
	// FocusTracking asks the terminal for focus reports (DECSET 1004), so a
	// visible pane counts as background while the terminal window is blurred.
	FocusTracking bool
}

// Defaults returns the built-in configuration: bell on, desktop off, every
// event, PTY idle heuristic off, ten seconds between notifications per pane,
// focus tracking on.
func Defaults() Config {
	return Config{
		Bell:          true,
		On:            append([]Event(nil), AllEvents...),
		Quiet:         DefaultQuiet,
		FocusTracking: true,
	}
}

// Enabled reports whether events of kind e are notified.
func (c Config) Enabled(e Event) bool {
	for _, x := range c.On {
		if x == e {
			return true
		}
	}
	return false
}

// Parse decodes the [notify] section of a config.toml document. Other sections
// are not read. Unknown keys are errors, so a typo is reported instead of
// ignored. Error text does not echo the file.
func Parse(src string) (Config, error) {
	cfg := Defaults()
	doc, err := tomledit.Parse(src)
	if err != nil {
		return Defaults(), errors.New("notify: invalid TOML")
	}
	rootAny, _ := doc.Get()
	root, ok := rootAny.(*eval.Table)
	if !ok {
		return Defaults(), errors.New("notify: document root is not a table")
	}
	sec, ok := root.Get("notify")
	if !ok {
		return cfg, nil
	}
	tbl, ok := sec.(*eval.Table)
	if !ok {
		return Defaults(), errors.New("notify: [notify] must be a table")
	}
	for _, k := range tbl.Keys() {
		switch k {
		case "bell", "desktop", "on", "pty_idle_done", "quiet_seconds", "focus_tracking":
		default:
			return Defaults(), fmt.Errorf("notify: unknown key %q in [notify]", k)
		}
	}
	if b, ok, err := boolField(tbl, "bell"); err != nil {
		return Defaults(), err
	} else if ok {
		cfg.Bell = b
	}
	if b, ok, err := boolField(tbl, "desktop"); err != nil {
		return Defaults(), err
	} else if ok {
		cfg.Desktop = b
	}
	if b, ok, err := boolField(tbl, "pty_idle_done"); err != nil {
		return Defaults(), err
	} else if ok {
		cfg.PTYIdleDone = b
	}
	if b, ok, err := boolField(tbl, "focus_tracking"); err != nil {
		return Defaults(), err
	} else if ok {
		cfg.FocusTracking = b
	}
	if v, ok := tbl.Get("quiet_seconds"); ok {
		n, ok := v.(int64)
		if !ok || n < 0 || n > maxQuietSecs {
			return Defaults(), fmt.Errorf("notify: quiet_seconds must be a whole number from 0 to %d", maxQuietSecs)
		}
		cfg.Quiet = time.Duration(n) * time.Second
	}
	if v, ok := tbl.Get("on"); ok {
		list, ok := v.([]any)
		if !ok {
			return Defaults(), errors.New(`notify: on must be a list, e.g. on = ["waiting", "done"]`)
		}
		cfg.On = nil
		for _, item := range list {
			s, ok := item.(string)
			if !ok || !knownEvent(Event(s)) {
				return Defaults(), errors.New(`notify: on lists only "waiting", "done", "error", "limit", "resumed" and "gave_up"`)
			}
			cfg.On = append(cfg.On, Event(s))
		}
	}
	return cfg, nil
}

func boolField(tbl *eval.Table, key string) (bool, bool, error) {
	v, ok := tbl.Get(key)
	if !ok {
		return false, false, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, false, fmt.Errorf("notify: %s must be true or false", key)
	}
	return b, true, nil
}

func knownEvent(e Event) bool {
	for _, x := range AllEvents {
		if x == e {
			return true
		}
	}
	return false
}

// limitKey is the rate-limit slot: one pane and one event kind.
type limitKey struct {
	pane int
	kind Event
}

// Burst limit across all panes: at most BurstMax notifications in any
// BurstWindow, whatever quiet_seconds says. A runaway agent in many panes
// cannot flood the desktop this way.
const (
	BurstMax    = 5
	BurstWindow = 10 * time.Second
)

// Limiter allows at most one notification per pane and event kind in each
// quiet period, and at most BurstMax notifications across all panes in each
// BurstWindow. A kind never waits for another kind's window: a waiting is
// held back only by an earlier waiting of the same pane. GaveUp (auto-resume
// stopped, including a spend cap) is exempt from the burst cap: it is rare and
// it matters, and it does not use up burst slots. Its per-pane quiet period
// still applies. It takes the time from its caller. Notifications that are
// refused are dropped, not queued; the burst refusals are counted, and
// TakeSuppressed hands the count over.
type Limiter struct {
	quiet      time.Duration
	last       map[limitKey]time.Time
	sent       []time.Time // when each notification in the burst window went out
	suppressed int         // refused by the burst limit since the last TakeSuppressed
}

// NewLimiter returns a limiter with the given quiet period (0 allows all, up
// to the burst limit).
func NewLimiter(quiet time.Duration) *Limiter {
	return &Limiter{quiet: quiet, last: map[limitKey]time.Time{}}
}

// Allow reports whether a notification of kind e for pane may go out at now,
// and records it when it may. A notification refused by the pane's quiet
// period is not counted as a burst refusal.
func (l *Limiter) Allow(pane int, e Event, now time.Time) bool {
	k := limitKey{pane, e}
	if prev, ok := l.last[k]; ok && now.Sub(prev) < l.quiet {
		return false
	}
	if e == GaveUp {
		l.last[k] = now
		return true
	}
	for len(l.sent) > 0 && now.Sub(l.sent[0]) >= BurstWindow {
		l.sent = l.sent[1:]
	}
	if len(l.sent) >= BurstMax {
		l.suppressed++
		return false
	}
	l.last[k] = now
	l.sent = append(l.sent, now)
	return true
}

// TakeSuppressed returns how many notifications the burst limit refused since
// the last call, and starts the count again. The caller adds it to the next
// notification it sends (WithSuppressed).
func (l *Limiter) TakeSuppressed() int {
	n := l.suppressed
	l.suppressed = 0
	return n
}

// WithSuppressed adds the count of burst-refused notifications to a detail:
// "3 more held back" alone, or after the detail with a semicolon. A zero count
// leaves detail as it is.
func WithSuppressed(detail string, n int) string {
	if n <= 0 {
		return detail
	}
	note := fmt.Sprintf("%d more held back", n)
	if detail == "" {
		return note
	}
	return detail + "; " + note
}

// Forget drops the rate-limit windows of pane, every event kind. Call it when
// the pane's session is removed, so its entries do not stay in the map. A
// pane that only moves between tabs keeps its windows.
func (l *Limiter) Forget(pane int) {
	if l == nil {
		return
	}
	for k := range l.last {
		if k.pane == pane {
			delete(l.last, k)
		}
	}
}

// maxDetailRunes caps the detail text of a notification body.
const maxDetailRunes = 120

// Message returns the notify-send title and body for an event. The body names
// the agent and the tab only; control characters are removed and each part is
// shortened, so nothing from the transcript can reach it.
func Message(agent, tab string, e Event) (title, body string) {
	return MessageDetail(agent, tab, e, "")
}

// MessageDetail is Message with a detail after the agent and the tab, such as
// the auto-resume message sent (SentDetail). The agent, the tab and the detail
// are token-masked, sanitized and capped here as well, so a caller cannot pass
// raw text through.
func MessageDetail(agent, tab string, e Event, detail string) (title, body string) {
	title = "bearcub: " + string(e)
	body = clean(agent, 40) + " in " + clean(tab, 40)
	if d := clean(detail, maxDetailRunes); d != "" {
		body += ": " + d
	}
	return title, body
}

// SentDetail is the detail of a resumed event for a message that was sent. The
// message is sanitized and capped at 40 runes.
func SentDetail(message string) string {
	return `sent "` + clean(message, maxSentRunes) + `"`
}

// clean masks token shapes in s and cuts it to n runes as one line. Redact runs
// first: a token cut by the cap would no longer match, and a half of it would
// be shown.
func clean(s string, n int) string {
	return sanitize.Short(sanitize.Redact(s), n)
}

// GaveUpDetail is the detail of a gave_up event after attempts tries.
func GaveUpDetail(attempts int) string {
	return fmt.Sprintf("auto-resume gave up after %d attempts", attempts)
}

// SpendDetail is the detail of a gave_up event for a spend or credit cap.
const SpendDetail = "spend cap, not resumed"

// Args is the notify-send argument list for a title and body. The title starts
// with "bearcub" and the body with the agent name, so neither can begin with a
// dash that notify-send would read as an option.
//
// The body is markup for notify-send (the freedesktop spec allows a subset of
// HTML there), so & < > in it are escaped. The title is fixed event text and
// is passed as it is: the summary is plain. The escaping lives here and not in
// MessageDetail, because osascript shows its text as it is.
func Args(title, body string) []string {
	return []string{"-a", "bearcub", title, markupEscaper.Replace(body)}
}

// markupEscaper escapes the three characters notify-send reads as markup.
var markupEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
