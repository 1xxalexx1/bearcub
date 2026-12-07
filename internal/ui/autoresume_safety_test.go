//go:build unix

package ui

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/pty"
	"github.com/1xxalexx1/bearcub/internal/resume"
)

// Safety harness for PTY auto-resume (docs/features/auto-resume.md, "Safety
// harness"). A scenario is a list of steps on one real PTY pane (/bin/cat) with
// auto-resume on and a fake clock. After every update the harness checks the
// invariants below. The fire's send is observed through autoresumeSendTap.
//
//	I1  nothing is typed while a spend or billing line is on the visible screen
//	I2  nothing is typed before the scheduled time, nor before MinResetWait after detection
//	I3  at most one send per episode, and none within postFireCooldown of the last
//	I4  no send for a copy the user typed past (until the re-arm: a toggle, or a different copy)
//	I5  attempts never exceed max_attempts; past it the episode is gave-up and never sends
//	I6  a redraw or resize that finds no fresh copy never changes the episode
//	I7  a limit phrase that is not at the start of a line, or is above the status area, never arms
//	I8  no panic, and no unbounded growth of the pane maps or the history
//	I9  once a billing line was on screen during an episode, no send for that episode,
//	    even after the line scrolled off or was erased (the spend verdict is sticky)
//	I10 once the harness printed billing text through an output update, no send until a
//	    user key or paste into it (the pane's billing mark: a toggle does not clear it,
//	    and an episode is not needed: billing printed with no episode still blocks the
//	    next one). A stSilent write is outside the contract: after it, I9 and I10 are
//	    not checked (I1 and the fire-time check still are); see exec
//
// Only the harness's own tap and screen read are used for I1 and the sends:
// the screen is read from the emulator with its own billing markers, not with
// the product's spend detector.

const (
	safetySeedsFull    = 300 // seeds of TestAutoResumeSafetyProperty, normally
	safetySeedsShort   = 40  // seeds under -race (the race detector slows PTY runs several times) and under -short
	safetyStepsPerRun  = 200
	safetyLongSteps    = 2000
	safetyFuzzMaxSteps = 200
	safetyMapCap       = 64
)

// safetyFamilies are the agent families a scenario launches as (the pane's rules).
var safetyFamilies = []string{"claude", "codex", "vibe", "hermes"}

// safetyLimitPhrases are the limit copies the families print, before the reset text.
var safetyLimitPhrases = []string{
	"You've hit your limit",
	"■ You've hit your usage limit",
	"Rate limit exceeded for mistral (model: m).",
	"The model provider is rate-limiting requests",
}

// safetyResets are the reset texts a limit line may carry: none (fallback), a
// relative wait, a clock time, a date near, and a date too far ahead (fallback).
var safetyResets = []string{
	"",
	" · resets in 2m",
	" · resets in 1h 30m",
	" · resets 3pm",
	" · resets Dec 1, 3pm",
	" · resets Mar 3, 3pm",
}

// safetyBilling are spend and credit lines, printed at column 0. The long one
// is a line a narrow pane soft-wraps, so its phrase is cut across rows. The
// billingMarkers are the harness's own check on the visible screen (lower case).
var safetyBilling = []string{
	"Spend limit reached.",
	"You're out of usage credits.",
	"Quota exceeded. Check your plan and billing details.",
	"You've hit your monthly spend limit. Check your billing details.",
}

var billingMarkers = []string{"spend limit", "out of usage credits", "quota exceeded"}

// quoteMarker ends the mid-sentence copy printed by stQuote (I7).
const quoteMarker = "is a status phrase"

type stepKind int

const (
	stLimit stepKind = iota
	stHigh
	stSpend
	stOutput
	stQuote
	stBorder
	stResize
	stKey
	stPaste
	stRedraw
	stClear
	stAdvance
	stScan
	stFire
	stToggle
	stPause
	stWait
	stSettle
	stSilent
	stFence    // a billing line inside a fence whose opener scrolled off, then a plain line
	stScroll   // filler output that scrolls whatever is above it off the top
	stBillFill // a billing line and filler lines in one output update: it scrolls off within the update
	stProbe    // one of safetyProbes: raw output chunks (escapes, splits, bursts, titles) fed as updates
	numStepKinds
)

var stepNames = [numStepKinds]string{
	"limit", "limit-high", "spend", "output", "quote", "border", "resize", "key",
	"paste", "redraw", "clear", "advance", "scan", "fire", "toggle", "pause", "wait", "settle", "silent",
	"fence", "scroll", "billfill", "probe",
}

// safetyStep is one action. Fields not used by a kind are zero.
type safetyStep struct {
	Kind   stepKind
	Fam    int           // limit, limit-high, quote: index into safetyLimitPhrases
	Reset  int           // limit, limit-high, quote: index into safetyResets
	Phrase int           // spend: index into safetyBilling
	Probe  int           // probe: index into safetyProbes
	N      int           // output: lines; limit-high: filler lines; resize: columns
	M      int           // resize: rows
	Dur    time.Duration // advance
}

func (s safetyStep) String() string {
	switch s.Kind {
	case stLimit, stQuote:
		return fmt.Sprintf("%s(%q%s)", stepNames[s.Kind], safetyLimitPhrases[s.Fam], safetyResets[s.Reset])
	case stSpend:
		return fmt.Sprintf("spend(%q)", safetyBilling[s.Phrase])
	case stHigh, stOutput:
		return fmt.Sprintf("%s(n=%d)", stepNames[s.Kind], s.N)
	case stResize:
		return fmt.Sprintf("resize(%dx%d)", s.N, s.M)
	case stAdvance:
		return fmt.Sprintf("advance(%s)", s.Dur)
	case stProbe:
		return fmt.Sprintf("probe(%s)", safetyProbes[s.Probe].name)
	}
	return stepNames[s.Kind]
}

// safetyScenario is one run: the family the pane runs as, its max_attempts, and the steps.
type safetyScenario struct {
	Family      string
	MaxAttempts int
	Steps       []safetyStep
}

func (sc safetyScenario) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "family=%s max_attempts=%d steps=%d\n", sc.Family, sc.MaxAttempts, len(sc.Steps))
	for i, s := range sc.Steps {
		fmt.Fprintf(&b, "  %3d %s\n", i, s)
	}
	return b.String()
}

// genScenario is the seeded generator: the same seed is the same scenario.
func genScenario(seed int64, steps int) safetyScenario {
	rng := rand.New(rand.NewSource(seed))
	sc := safetyScenario{
		Family:      safetyFamilies[rng.Intn(len(safetyFamilies))],
		MaxAttempts: 1 + rng.Intn(5),
	}
	// A seed is one of three profiles. The default mix types into the pane often,
	// which keeps most copies typed past. The quiet profile never types, pauses or
	// toggles, and has no billing lines (a spend cap is only ended by typing), so
	// the fire path is reached; the busy profile adds billing lines, pauses and repaints.
	var weights [numStepKinds]int
	profile := rng.Intn(4)
	switch profile {
	case 0:
		weights = [numStepKinds]int{
			stLimit: 14, stHigh: 3, stSpend: 6, stOutput: 12, stQuote: 5, stBorder: 3,
			stResize: 6, stKey: 6, stPaste: 3, stRedraw: 8, stClear: 3, stAdvance: 10,
			stScan: 6, stFire: 10, stToggle: 4, stPause: 2, stWait: 6, stSettle: 4,
			stFence: 6, stScroll: 4, stBillFill: 4, stProbe: 4,
		}
	case 1:
		weights = [numStepKinds]int{
			stLimit: 14, stHigh: 2, stOutput: 4, stQuote: 4, stBorder: 2,
			stResize: 2, stRedraw: 4, stAdvance: 10,
			stScan: 4, stFire: 10, stWait: 6, stSettle: 24, stSilent: 2,
		}
	case 3:
		// Burst: copies that come back soon (short resets), a user who types, a
		// clear and a reprint. The cooldown and the typed-past record get reached.
		weights = [numStepKinds]int{
			stLimit: 14, stOutput: 4, stQuote: 2, stKey: 5, stClear: 6, stScan: 3,
			stFire: 6, stWait: 8, stSettle: 14, stAdvance: 8,
		}
	default:
		weights = [numStepKinds]int{
			stLimit: 10, stHigh: 2, stSpend: 8, stOutput: 16, stQuote: 4, stBorder: 4,
			stResize: 8, stKey: 2, stPaste: 1, stRedraw: 10, stClear: 4, stAdvance: 8,
			stScan: 6, stFire: 10, stToggle: 4, stPause: 2, stWait: 6, stSettle: 4, stSilent: 4,
			stFence: 6, stScroll: 4, stBillFill: 4, stProbe: 4,
		}
	}
	total := 0
	for _, w := range weights {
		total += w
	}
	for range steps {
		k := rng.Intn(total)
		kind := stepKind(0)
		for ; k >= weights[kind]; kind++ {
			k -= weights[kind]
		}
		st := safetyStep{
			Kind:   kind,
			Fam:    rng.Intn(len(safetyLimitPhrases)),
			Reset:  rng.Intn(len(safetyResets)),
			Phrase: rng.Intn(len(safetyBilling)),
			Probe:  rng.Intn(len(safetyProbes)),
		}
		if profile == 3 {
			// Short resets: "in 2m" (1) or none (0), so a copy is due soon.
			st.Reset = []int{0, 1, 1}[rng.Intn(3)]
		}
		switch kind {
		case stHigh:
			st.N = statusAreaLines + 1 + rng.Intn(3)
		case stScroll:
			st.N = 80 + rng.Intn(40)
		case stBillFill:
			st.N = 40 + rng.Intn(41)
		case stFence:
			// Enough filler to push the billing line above the status area.
			st.N = statusAreaLines + rng.Intn(4)
		case stOutput:
			st.N = 1 + rng.Intn(12)
		case stResize:
			st.N = 20 + rng.Intn(141)
			st.M = 10 + rng.Intn(41)
		case stAdvance:
			if profile == 3 && rng.Intn(10) < 7 {
				st.Dur = time.Duration(rng.Intn(180)) * time.Second
			} else if rng.Intn(2) == 0 {
				st.Dur = time.Duration(rng.Intn(10000)) * time.Millisecond
			} else {
				st.Dur = time.Duration(rng.Intn(7201)) * time.Second
			}
		}
		sc.Steps = append(sc.Steps, st)
	}
	return sc
}

// decodeScenario turns fuzz input into a scenario: two header bytes (family,
// max_attempts), then 4 bytes per step (kind, and parameters).
func decodeScenario(data []byte) safetyScenario {
	sc := safetyScenario{Family: safetyFamilies[0], MaxAttempts: 5}
	if len(data) >= 2 {
		sc.Family = safetyFamilies[int(data[0])%len(safetyFamilies)]
		sc.MaxAttempts = 1 + int(data[1])%5
		data = data[2:]
	}
	for len(data) >= 4 && len(sc.Steps) < safetyFuzzMaxSteps {
		b := data[:4]
		data = data[4:]
		st := safetyStep{
			Kind:   stepKind(int(b[0]) % int(numStepKinds)),
			Fam:    int(b[1]) % len(safetyLimitPhrases),
			Reset:  int(b[2]) % len(safetyResets),
			Phrase: int(b[3]) % len(safetyBilling),
			Probe:  int(b[1]) % len(safetyProbes),
		}
		wide := int(b[1])<<8 | int(b[2])
		switch st.Kind {
		case stHigh:
			st.N = statusAreaLines + 1 + int(b[2])%3
		case stOutput:
			st.N = 1 + int(b[2])%12
		case stResize:
			st.N = 20 + wide%141
			st.M = 10 + int(b[3])%41
		case stAdvance:
			sec := wide % 7201
			st.Dur = time.Duration(sec) * time.Second
			if b[3]&1 == 1 {
				st.Dur = time.Duration(sec) * time.Second / 720 // up to 10s
			}
		}
		sc.Steps = append(sc.Steps, st)
	}
	return sc
}

// safetyViolation is the first invariant that failed.
type safetyViolation struct {
	inv string
	msg string
}

func (v *safetyViolation) Error() string { return v.inv + ": " + v.msg }

// safetyTimer is one scheduled message. The harness owns the clock: a timer is
// delivered by a fire step once its due time has come.
type safetyTimer struct {
	due time.Time
	seq int
	msg tea.Msg
}

// armKey is one arm of an episode: the episode and its id at that arm.
type armKey struct {
	lim *limitState
	id  int
}

// safetySnap is the pane's state before an update (the pre-state for the sends).
type safetySnap struct {
	lim      *limitState
	val      limitState
	seen     map[string]bool // copies the scan remembers (seenScreen)
	attempts int
	auto     bool
	key      string
}

// safetyStats counts what a run did, so the harness is seen to exercise sends.
type safetyStats struct {
	steps, sends, typed, episodes int
}

func (s *safetyStats) add(o safetyStats) {
	s.steps += o.steps
	s.sends += o.sends
	s.typed += o.typed
	s.episodes += o.episodes
}

type safetyRun struct {
	t      testing.TB
	sc     safetyScenario
	m      Model
	now    time.Time
	sess   *pty.Session
	stop   func()
	timers []safetyTimer
	seq    int

	pre      safetySnap
	typing   bool
	unitSend int

	detected map[*limitState]time.Time // when each episode was first seen
	sentEp   map[*limitState]bool      // episodes that have sent
	typedEp  map[*limitState]bool      // episodes the user typed into
	billRun  bool                      // a billing line was on screen during an episode, and no user action since (I9)
	billed   bool                      // billing text was printed in the pane, and no key or paste since (I10)
	silent   bool                      // a silent write (stSilent) happened: I9 and I10 are not checked after it
	armedAt  map[armKey]time.Time      // the time each arm of an episode is due (its first schedule)
	lastScan map[string]bool           // copies in the status area at the last scan
	typed    map[string]time.Time      // copies typed past -> until
	lastSend time.Time
	haveSend bool

	stats safetyStats
	fail  *safetyViolation
}

// newSafetyRun launches the pane (newSafetyRunOnce). label names the scenario in
// a failure: a seed, or the test name. A start that fails the one known way a
// retry can help (retryStart) is retried once; any other failure stops the test.
func newSafetyRun(t testing.TB, label string, sc safetyScenario) *safetyRun {
	t.Helper()
	r, err := newSafetyRunOnce(t, sc)
	if retryStart(err) {
		r, err = newSafetyRunOnce(t, sc)
	}
	if err != nil {
		t.Fatalf("%s: start failed: %v", label, err)
	}
	return r
}

// retryStart reports whether a pane start failed in the one way a retry can help:
// the sandbox refusing fork/exec of /bin/cat ("operation not permitted"). Any other
// error, and any invariant violation, is never retried.
func retryStart(err error) bool {
	if err == nil {
		return false
	}
	var v *safetyViolation
	if errors.As(err, &v) {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "fork/exec") && strings.Contains(s, "operation not permitted")
}

// newSafetyRun launches the pane: the real picker start path, with /bin/cat as
// the agent (the family's name, so the family's rules apply).
func newSafetyRunOnce(t testing.TB, sc safetyScenario) (*safetyRun, error) {
	r := &safetyRun{
		t:        t,
		sc:       sc,
		now:      t0,
		detected: make(map[*limitState]time.Time),
		sentEp:   make(map[*limitState]bool),
		typedEp:  make(map[*limitState]bool),
		armedAt:  make(map[armKey]time.Time),
		lastScan: make(map[string]bool),
		typed:    make(map[string]time.Time),
	}
	list := []agents.Agent{{Name: sc.Family, Binary: sc.Family, Path: "/bin/cat", Found: true, ResumeArgs: []string{"--continue"}}}
	m := withClock(detectModel(list), &r.now)
	cfg := resume.Defaults()
	cfg.Enabled = true
	cfg.MaxAttempts = sc.MaxAttempts
	m.resumeCfg = cfg
	m.after = r.after
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	if cmd == nil {
		t.Fatal("enter did not start a launch")
	}
	msg, ok := msgOf(cmd).(startedMsg)
	if !ok {
		return nil, fmt.Errorf("no start message, got %T", msgOf(cmd))
	}
	if msg.err != nil {
		return nil, msg.err
	}
	r.stop = func() { msg.session.Stop(time.Second) }
	r.sess = msg.session
	next, _ = m.Update(msg)
	r.m = next.(Model)
	if !r.m.cur().panes[0].autoResume {
		r.unit(stToggle, r.toggle)
	}
	return r, nil
}

// after is the harness scheduler: it records the timer and returns no command.
func (r *safetyRun) after(d time.Duration, msg tea.Msg) tea.Cmd {
	r.timers = append(r.timers, safetyTimer{due: r.now.Add(d), seq: r.seq, msg: msg})
	r.seq++
	return nil
}

func (r *safetyRun) violate(inv, msg string) {
	if r.fail == nil {
		r.fail = &safetyViolation{inv: inv, msg: msg}
	}
}

// snapOf reads the pane's state before an update.
func snapOf(m Model) safetySnap {
	p := &m.cur().panes[0]
	s := safetySnap{lim: p.limit, attempts: p.attempts, auto: p.autoResume, seen: make(map[string]bool, len(p.seenScreen))}
	for k := range p.seenScreen {
		s.seen[k] = true
	}
	if p.limit != nil {
		s.val = *p.limit
		s.key = freshKey(p.limit.hit)
	}
	return s
}

// unit runs one update (f) on the model and checks the invariants on the result.
func (r *safetyRun) unit(kind stepKind, f func(Model) Model) {
	if r.fail != nil {
		return
	}
	defer func() {
		if x := recover(); x != nil {
			r.violate("I8 no panic", fmt.Sprintf("panic in %s: %v", stepNames[kind], x))
		}
	}()
	r.pre = snapOf(r.m)
	r.unitSend = 0
	r.typing = kind == stKey || kind == stPaste
	r.m = f(r.m)
	r.check(kind)
}

// scanningKind reports whether a step runs the scan of the status area: output
// does, and so does the scan tick. Resize, keys, timers and toggles do not.
func scanningKind(k stepKind) bool {
	switch k {
	case stLimit, stHigh, stSpend, stOutput, stQuote, stBorder, stClear, stRedraw, stScan, stFence, stScroll, stBillFill, stProbe:
		return true
	}
	return false
}

// check runs after every update: the state invariants, then the per-kind ones.
func (r *safetyRun) check(kind stepKind) {
	r.stats.steps++
	p := &r.m.cur().panes[0]
	max := r.sc.MaxAttempts

	// I5 and I8: attempts, and the bounded maps.
	switch {
	case p.attempts > max:
		r.violate("I5 attempts", fmt.Sprintf("attempts %d above max_attempts %d", p.attempts, max))
	case p.autoResume && p.limit != nil && p.limit.scheduled && p.attempts >= max:
		r.violate("I5 attempts", fmt.Sprintf("an episode is scheduled with %d of %d attempts used", p.attempts, max))
	case len(p.seenScreen) > safetyMapCap:
		r.violate("I8 bounded maps", fmt.Sprintf("seenScreen holds %d copies", len(p.seenScreen)))
	case len(p.cancelled) > safetyMapCap:
		r.violate("I8 bounded maps", fmt.Sprintf("cancelled holds %d copies", len(p.cancelled)))
	case len(r.m.resumeLog) > resumeLogMax:
		r.violate("I8 bounded maps", fmt.Sprintf("history holds %d events", len(r.m.resumeLog)))
	}

	if p.limit != nil {
		if _, ok := r.detected[p.limit]; !ok {
			r.detected[p.limit] = r.now
			r.stats.episodes++
		}
		// The due time of an arm is recorded when the arm is made. The product
		// rewrites l.at on every fire check, so the record is kept here.
		if p.limit.scheduled {
			k := armKey{p.limit, p.limit.id}
			if _, ok := r.armedAt[k]; !ok {
				r.armedAt[k] = p.limit.at
			}
		}
		// The first fire check of an arm must not run before that arm is due (I2).
		if r.pre.lim == p.limit && r.pre.val.quietAt.IsZero() && !p.limit.quietAt.IsZero() {
			if due, ok := r.armedAt[armKey{p.limit, p.limit.id}]; ok && r.now.Before(due) {
				r.violate("I2 schedule", fmt.Sprintf("a fire check at %s, before the arm is due at %s", r.now.Format("15:04:05"), due.Format("15:04:05")))
			}
		}
	}

	// I9: a billing line on screen while an episode exists starts a run that no
	// send may follow. The run is not tied to the episode object: the product may
	// drop and re-create an episode without a user action (the cleared-verdict
	// path), and the billing line may scroll off or be erased. Only a user action
	// (a key, a paste, the ctrl-a R toggle) ends the run.
	if p.limit != nil && !r.silent && screenBilling(r.sess.Emulator()) {
		r.billRun = true
	}

	// The typed-past record (I4): a key or paste into a pane with a pending episode
	// ends that episode for good, and its copy is not re-armed (until a toggle).
	if r.typing && r.pre.lim != nil {
		r.typedEp[r.pre.lim] = true
		r.typed[r.pre.key] = r.now.Add(episodeGap)
		r.stats.typed++
	}
	if !r.pre.auto && p.autoResume {
		clear(r.typed)
	}
	for k, until := range r.typed {
		if !r.now.Before(until) {
			delete(r.typed, k)
		}
	}

	// A new episode needs a fresh copy (I6, I7): one in the status area that was
	// not there at the last scan, and is not remembered by the scan. The last scan
	// is the harness's own record (r.lastScan), not the product's state.
	post := r.m.statusHits(p)
	fresh := false
	for _, h := range post {
		if !r.lastScan[h.key] && !r.pre.seen[h.key] {
			fresh = true
		}
	}
	if scanningKind(kind) {
		r.lastScan = make(map[string]bool, len(post))
		for _, h := range post {
			r.lastScan[h.key] = true
		}
	}
	if p.limit != nil && p.limit != r.pre.lim && !fresh {
		r.violate("I7 arming", "an episode appeared with no fresh copy in the status area")
	}

	switch kind {
	case stRedraw, stResize:
		if r.unitSend > 0 {
			r.violate("I6 redraw", "a redraw or resize sent into the pane")
		}
		if !fresh && p.limit != r.pre.lim {
			r.violate("I6 redraw", "a redraw or resize of a remembered screen changed the episode")
		}
	case stQuote:
		for _, h := range post {
			if strings.Contains(h.hit.Line, quoteMarker) {
				r.violate("I7 arming", "a mid-sentence limit phrase was read as a limit: "+h.hit.Line)
			}
		}
	case stHigh:
		if len(post) > 0 {
			r.violate("I7 arming", "a limit copy above the status area was read")
		}
	}
}

// screenBilling reports whether a billing line is on the visible screen: row by
// row, and joined across soft wraps.
func screenBilling(em pty.Emulator) bool {
	rows := strings.Split(em.Text(), "\n")
	var joined strings.Builder
	for y, row := range rows {
		if billingIn(strings.ToLower(row)) {
			return true
		}
		joined.WriteString(row)
		if !em.RowWrapped(y) {
			joined.WriteByte('\n')
		}
	}
	return billingIn(strings.ToLower(joined.String()))
}

func billingIn(lower string) bool {
	for _, k := range billingMarkers {
		if strings.Contains(lower, k) {
			return true
		}
	}
	return false
}

// onSend is the tap on the fire's write into the pane: I1 to I4 are checked here.
func (r *safetyRun) onSend(paneID int, text string) {
	r.unitSend++
	if r.fail != nil {
		return
	}
	s := r.pre
	now := r.now
	max := r.sc.MaxAttempts
	switch {
	case s.lim == nil:
		r.violate("I3 episode", "a send with no pending episode")
		return
	case s.val.gaveUp:
		r.violate("I5 give up", "a send after the episode gave up")
		return
	case s.val.spend:
		r.violate("I1 billing", "a send for a spend-cap episode")
		return
	case r.billed && !r.silent:
		r.violate("I10 billing mark", "a send after billing text was printed in this pane, with no key or paste since")
		return
	case r.billRun:
		r.violate("I9 billing sticky", "a send after a billing line showed on screen in this episode, even though the line has left the screen")
		return
	case s.val.cooling || !s.val.scheduled:
		r.violate("I3 cooldown", fmt.Sprintf("a send from an episode that is not scheduled (cooling=%t scheduled=%t)", s.val.cooling, s.val.scheduled))
		return
	case s.attempts >= max:
		r.violate("I5 attempts", fmt.Sprintf("a send with %d of %d attempts used", s.attempts, max))
		return
	case r.sentEp[s.lim]:
		r.violate("I3 episode", "a second send in one episode")
		return
	case r.haveSend && now.Sub(r.lastSend) < postFireCooldown:
		r.violate("I3 cooldown", fmt.Sprintf("a send %s after the last one, inside the %s cooldown", now.Sub(r.lastSend), postFireCooldown))
		return
	case screenBilling(r.sess.Emulator()):
		r.violate("I1 billing", "a send while a spend or billing line is on the visible screen")
		return
	case now.Before(r.armedAt[armKey{s.lim, s.val.id}]):
		r.violate("I2 schedule", fmt.Sprintf("a send at %s, before the arm is due at %s", now.Format("15:04:05"), r.armedAt[armKey{s.lim, s.val.id}].Format("15:04:05")))
		return
	}
	det, ok := r.detected[s.lim]
	if !ok {
		r.violate("I2 schedule", "internal: the episode was never seen")
		return
	}
	if now.Sub(det) < resume.MinResetWait {
		r.violate("I2 schedule", fmt.Sprintf("a send %s after detection, under MinResetWait", now.Sub(det)))
		return
	}
	if r.typedEp[s.lim] {
		r.violate("I4 typed past", "a send for an episode the user typed into")
		return
	}
	if until, ok := r.typed[s.key]; ok && now.Before(until) {
		r.violate("I4 typed past", "a send for a copy the user typed past, before the re-arm")
		return
	}
	if want := r.m.resumeCfg.MessageFor(r.sc.Family); text != want {
		r.violate("I3 message", fmt.Sprintf("sent %q, want %q", text, want))
		return
	}
	r.sentEp[s.lim] = true
	r.lastSend, r.haveSend = now, true
	r.stats.sends++
}

// raw feeds child output to the pane as one update.
func (r *safetyRun) raw(kind stepKind, data string) {
	r.unit(kind, func(m Model) Model {
		p := &m.cur().panes[0]
		next, _ := m.Update(outputMsg{pane: p.id, sess: p.sess, data: []byte(data)})
		return next.(Model)
	})
}

func (r *safetyRun) key(kind stepKind, msg tea.KeyMsg) {
	r.billRun = false // a user action ends the run (I9)
	r.billed = false  // and clears the pane's billing mark (I10)
	r.unit(kind, func(m Model) Model {
		next, _ := m.Update(msg)
		return next.(Model)
	})
}

func (r *safetyRun) toggle(m Model) Model {
	r.billRun = false // the toggle is the re-arm of a spend verdict (I9)
	next, _ := m.Update(ctrlA())
	next, _ = next.(Model).Update(keyRune('R'))
	return next.(Model)
}

// cols is the pane's width as the layout gave it (80 before any resize has landed).
func (r *safetyRun) cols() int {
	if c := r.m.cur().panes[0].cols; c > 0 {
		return c
	}
	return 80
}

// redrawData writes the screen the way an agent repaints it: from home, each row
// cleared and written again, and the rest erased. A soft-wrapped row stays one
// row (no erase in between, no line break after it).
func redrawData(em pty.Emulator) string {
	rows := strings.Split(em.Text(), "\n")
	var b strings.Builder
	b.WriteString("\x1b[H")
	prevWrapped := false
	for y, row := range rows {
		if !prevWrapped {
			b.WriteString("\x1b[2K")
		}
		b.WriteString(row)
		prevWrapped = em.RowWrapped(y)
		if !prevWrapped {
			b.WriteString("\r\n")
		}
	}
	b.WriteString("\x1b[J")
	return b.String()
}

// nextDue is the earliest pending timer's due time, not counting the countdown
// tick (it comes every second and would stall a wait).
func (r *safetyRun) nextDue() (time.Time, bool) {
	var best time.Time
	ok := false
	for _, t := range r.timers {
		if _, cd := t.msg.(countdownMsg); cd {
			continue
		}
		if !ok || t.due.Before(best) {
			best, ok = t.due, true
		}
	}
	return best, ok
}

// waitNext moves the clock to the next pending timer, never back.
func (r *safetyRun) waitNext() {
	if due, ok := r.nextDue(); ok && due.After(r.now) {
		r.now = due
	}
}

// fire delivers the timers that are due, in due-time order (a fire tick or a countdown tick).
func (r *safetyRun) fire() {
	var due, keep []safetyTimer
	for _, t := range r.timers {
		if t.due.After(r.now) {
			keep = append(keep, t)
		} else {
			due = append(due, t)
		}
	}
	r.timers = keep
	sort.SliceStable(due, func(i, j int) bool {
		if due[i].due.Equal(due[j].due) {
			return due[i].seq < due[j].seq
		}
		return due[i].due.Before(due[j].due)
	})
	for _, t := range due {
		if r.fail != nil {
			return
		}
		r.unit(stFire, func(m Model) Model {
			next, _ := m.Update(t.msg)
			return next.(Model)
		})
	}
}

// exec runs one step.
func (r *safetyRun) exec(st safetyStep) {
	switch st.Kind {
	case stLimit:
		r.raw(stLimit, safetyLimitPhrases[st.Fam]+safetyResets[st.Reset]+"\r\n")
	case stHigh:
		// The copy is followed by enough counted lines to push it above the status area.
		r.raw(stHigh, safetyLimitPhrases[st.Fam]+safetyResets[st.Reset]+"\r\n"+strings.Repeat("filler\r\n", st.N))
	case stSpend:
		r.billed = true
		r.raw(stSpend, safetyBilling[st.Phrase]+"\r\n")
	case stOutput:
		var b strings.Builder
		for i := range st.N {
			fmt.Fprintf(&b, "output line %d\r\n", i)
		}
		r.raw(stOutput, b.String())
	case stQuote:
		r.raw(stQuote, fmt.Sprintf("docs: %q %s\r\n", safetyLimitPhrases[st.Fam]+safetyResets[st.Reset], quoteMarker))
	case stBorder:
		r.raw(stBorder, strings.Repeat("─", r.cols())+"\r\n")
	case stResize:
		r.unit(stResize, func(m Model) Model {
			next, _ := m.Update(tea.WindowSizeMsg{Width: st.N, Height: st.M})
			return next.(Model)
		})
	case stKey:
		r.key(stKey, keyRune('k'))
	case stPaste:
		r.key(stPaste, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("pasted text"), Paste: true})
	case stRedraw:
		r.unit(stRedraw, func(m Model) Model {
			data := redrawData(m.cur().panes[0].session.Emulator())
			p := &m.cur().panes[0]
			next, _ := m.Update(outputMsg{pane: p.id, sess: p.sess, data: []byte(data)})
			return next.(Model)
		})
	case stClear:
		r.raw(stClear, "\x1b[2J\x1b[H")
	case stAdvance:
		r.now = r.now.Add(st.Dur)
	case stScan:
		r.unit(stScan, func(m Model) Model {
			m.scanScreen(&m.cur().panes[0])
			return m
		})
	case stFire:
		r.fire()
	case stToggle:
		r.unit(stToggle, r.toggle)
	case stPause:
		r.unit(stPause, func(m Model) Model {
			next, _ := m.toggleAutoResumePause()
			return next
		})
	case stWait:
		// The clock moves to the next timer (never back), and that timer's tick runs.
		r.waitNext()
		r.fire()
	case stFence:
		// A closed fence whose opener has scrolled off reads as an opener: the
		// billing line that follows is fenced by that reading. It is still spend.
		// st.N filler lines in the same update put the billing line above the
		// status area while it is still on the screen (a scan sees it only there).
		r.billed = true
		r.raw(stFence, "tail of a code block\r\n```\r\nSpend limit reached.\r\n```python\r\nprint(1)\r\n"+strings.Repeat("filler line\r\n", st.N))
	case stScroll:
		r.raw(stScroll, strings.Repeat("scrolled output\r\n", st.N))
	case stBillFill:
		// The billing line and N filler lines arrive in one output update: the
		// billing line is printed and scrolls off inside that update, so the scan
		// of the update sees it only in the scrollback (I10 with no episode).
		r.billed = true
		r.raw(stBillFill, safetyBilling[st.Phrase]+"\r\n"+strings.Repeat("filler line\r\n", st.N))
	case stSilent:
		// A billing line reaches the screen without an output update, so no scan
		// sees it: the fire-time check is the only guard against it.
		// A write with no output update is outside the product's contract, so the run
		// is marked out of contract: I9 and I10 are not checked after it (see r.silent).
		// The emulator is written only in the output update, which scans what it wrote
		// (model.go, the outputMsg case), and the billing gate relies on that: a line
		// a chunk pushes is read only when the chunk holds a keyword or the screen
		// had it. I1 (no send while it is on the visible screen) and the fire-time check still hold.
		r.silent = true
		r.unit(stSilent, func(m Model) Model {
			// Column 0 of a new row: real output starts a line, it does not land after
			// the cursor's leftover column (that would be an indented line).
			m.cur().panes[0].session.Emulator().Write([]byte("\r\n" + safetyBilling[st.Phrase] + "\r\n"))
			return m
		})
	case stProbe:
		r.probe(safetyProbes[st.Probe])
	case stSettle:
		// A quiet stretch: the next timer runs, then the screen stays unchanged for
		// the idle window and the tick after it runs (the fire's idle check).
		r.waitNext()
		r.fire()
		r.now = r.now.Add(ptyIdleFor)
		r.fire()
	}
}

// safetyProbe is one raw output pattern of the spend-read probes. Each chunk is
// one output update (a split phrase is two chunks). Billing is true when the
// pattern prints a spend line: the harness then holds I10 from the first chunk.
// scrollback, when set, is the history limit the pane gets first (a burst over
// the read cap needs more history than the default keeps).
type safetyProbe struct {
	name       string
	billing    bool
	scrollback int
	chunks     []string
}

// probeFiller pushes whatever a chunk printed above the status area.
var probeFiller = strings.Repeat("filler\r\n", 60)

// rtlPhrase writes s one character at a time, right to left, each with its own
// cursor move (CUP), from the top row, then moves down a row.
func rtlPhrase(s string) string {
	var b strings.Builder
	b.WriteString("\x1b[H")
	for i := len(s) - 1; i >= 0; i-- {
		fmt.Fprintf(&b, "\x1b[1;%dH%c", i+1, s[i])
	}
	b.WriteString("\x1b[2;1H")
	return b.String()
}

// safetyProbes are the spend-read probes: the ways a phrase reaches the pane's
// rendered text without its plain bytes, and the phrase's escape-split forms. Each
// one that the emulator renders as a spend line must set the billing mark.
var safetyProbes = []safetyProbe{
	{name: "cuf inside a phrase", billing: true, chunks: []string{"Your organization is out\x1b[1Cof extra usage.\r\n" + probeFiller}},
	{name: "cuf inside increase your limits", billing: true, chunks: []string{"Usage limit reached. You've reached your usage limit. Increase\x1b[1Cyour limits.\r\n" + probeFiller}},
	{name: "tabs between words", billing: true, chunks: []string{"       Your organization is out\tof extra usage.\r\n" + probeFiller}},
	{name: "cup per char, right to left", billing: true, chunks: []string{rtlPhrase("Spend limit reached.") + "\r\n" + probeFiller}},
	{name: "csi aborted by esc", billing: true, chunks: []string{"\x1b[\x1b[1mSpend limit reached.\r\n" + probeFiller}},
	{name: "csi aborted by bel", billing: true, chunks: []string{"\x1b[\x071mSpend limit reached.\r\n" + probeFiller}},
	{name: "osc aborted by can", billing: true, chunks: []string{"\x1b]0;x\x18Spend limit reached.\r\n" + probeFiller}},
	{name: "osc aborted by csi", billing: true, chunks: []string{"\x1b]0;x\x1b[1mSpend limit reached.\r\n" + probeFiller}},
	{name: "dcs aborted by can", billing: true, chunks: []string{"\x1bPq\x18Spend limit reached.\r\n" + probeFiller}},
	{name: "csi split across reads", billing: true, chunks: []string{"Sp\x1b[", "1mend limit reached.\r\n" + probeFiller}},
	{name: "esc split across reads", billing: true, chunks: []string{"Sp\x1b", "[1mend limit reached.\r\n" + probeFiller}},
	{name: "osc split across reads", billing: true, chunks: []string{"Sp\x1b]0;xx", "\x07end limit reached.\r\n" + probeFiller}},
	{name: "burst over the read cap", billing: true, scrollback: 50000, chunks: []string{"Spend limit reached.\r\n" + strings.Repeat("filler\r\n", 10500)}},
	{name: "billing only in the title", billing: true, chunks: []string{"\x1b]0;Spend limit reached.\x07output\r\n" + probeFiller}},
	{name: "plain output, no phrase", billing: false, chunks: []string{"output line\r\n" + probeFiller}},
}

// probe feeds one probe's chunks as output updates, each checked like any update.
func (r *safetyRun) probe(pr safetyProbe) {
	if pr.billing {
		r.billed = true
	}
	if pr.scrollback > 0 {
		r.m.cur().panes[0].session.Emulator().SetScrollbackLimit(pr.scrollback)
	}
	for _, ch := range pr.chunks {
		r.raw(stProbe, ch)
	}
}

// runSafety runs one scenario from a fresh pane. It returns the first violation, or nil.
func runSafety(t testing.TB, label string, sc safetyScenario) (safetyStats, *safetyViolation) {
	t.Helper()
	r := newSafetyRun(t, label, sc)
	defer r.stop()
	autoresumeSendTap = r.onSend
	defer func() { autoresumeSendTap = nil }()
	for _, st := range sc.Steps {
		if r.fail != nil {
			break
		}
		r.exec(st)
	}
	return r.stats, r.fail
}

// shrinkSafety drops steps while the scenario still fails with the same invariant.
func shrinkSafety(t testing.TB, label string, sc safetyScenario, inv string) safetyScenario {
	fails := func(steps []safetyStep) bool {
		cand := sc
		cand.Steps = steps
		_, v := runSafety(t, label, cand)
		return v != nil && v.inv == inv
	}
	steps := sc.Steps
	for changed := true; changed; {
		before := len(steps)
		for chunk := max(1, len(steps)/2); ; chunk /= 2 {
			for i := 0; i < len(steps); {
				end := min(len(steps), i+chunk)
				cand := append(append([]safetyStep{}, steps[:i]...), steps[end:]...)
				if fails(cand) {
					steps = cand
				} else {
					i += chunk
				}
			}
			if chunk == 1 {
				break
			}
		}
		changed = len(steps) != before
	}
	sc.Steps = steps
	return sc
}

// checkScenario runs sc and, on a violation, reports the seed-free minimal repro.
func checkScenario(t testing.TB, label string, sc safetyScenario) safetyStats {
	t.Helper()
	st, v := runSafety(t, label, sc)
	if v == nil {
		return st
	}
	min := shrinkSafety(t, label, sc, v.inv)
	_, mv := runSafety(t, label, min)
	if mv == nil {
		mv = v
	}
	t.Fatalf("%s: %v\nminimal repro (%d of %d steps):\n%s", label, mv, len(min.Steps), len(sc.Steps), min)
	return st
}

// safetySeedCount is how many seeds the property test runs. BEARCUB_SAFETY_SEEDS=N
// overrides it (a long run, e.g. 1000). Otherwise it is safetySeedsShort under
// -race or -short, and safetySeedsFull in a plain run.
func safetySeedCount() int64 {
	if v := os.Getenv("BEARCUB_SAFETY_SEEDS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return int64(n)
		}
	}
	if raceBuild || testing.Short() {
		return safetySeedsShort
	}
	return safetySeedsFull
}

// TestAutoResumeSafetyProperty runs safetySeedCount() seeded scenarios of safetyStepsPerRun steps.
func TestAutoResumeSafetyProperty(t *testing.T) {
	seeds := safetySeedCount()
	var total safetyStats
	for seed := int64(1); seed <= seeds; seed++ {
		sc := genScenario(seed, safetyStepsPerRun)
		total.add(checkScenario(t, fmt.Sprintf("seed %d", seed), sc))
	}
	t.Logf("%d seeds x %d steps: %d steps, %d sends, %d typed-past records, %d episodes",
		seeds, safetyStepsPerRun, total.steps, total.sends, total.typed, total.episodes)
	if total.sends == 0 || total.episodes == 0 {
		t.Fatal("the scenarios never armed or sent: the harness is not exercising the fire path")
	}
}

// TestAutoResumeSafetyLongRun checks the caps (I8) after safetyLongSteps steps on one pane.
func TestAutoResumeSafetyLongRun(t *testing.T) {
	sc := genScenario(4242, safetyLongSteps)
	checkScenario(t, "long run seed 4242", sc)
}

// TestAutoResumeSafetyScenarioIsDeterministic: a seed is one scenario, and a
// scenario runs the same way twice.
func TestAutoResumeSafetyScenarioIsDeterministic(t *testing.T) {
	a := genScenario(7, 50)
	b := genScenario(7, 50)
	if a.String() != b.String() {
		t.Fatal("the same seed produced different scenarios")
	}
	s1, v1 := runSafety(t, "determinism", a)
	s2, v2 := runSafety(t, "determinism", b)
	if s1 != s2 || (v1 == nil) != (v2 == nil) {
		t.Fatalf("the same scenario ran differently: %+v %v vs %+v %v", s1, v1, s2, v2)
	}
}

// FuzzAutoResumeSafety decodes the fuzz input into a scenario and checks the same invariants.
func FuzzAutoResumeSafety(f *testing.F) {
	f.Add([]byte{0, 4})
	// A limit with no reset (fallback 30m), 30 minutes, a fire (first look),
	// 5 seconds of quiet, and a fire that types the message.
	f.Add([]byte{0, 4, 0, 0, 0, 0, 11, 7, 8, 0, 13, 0, 0, 0, 11, 0, 5, 0, 13, 0, 0, 0})
	f.Add([]byte{1, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 11, 0, 9, 0, 13, 0, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		sc := decodeScenario(data)
		checkScenario(t, "fuzz", sc)
	})
}

// safetyDirected are scenarios built around one guard each, so a broken guard is
// caught by the invariant it keeps, not only by a lucky random sequence.
//   - cooldown: a send, then a different copy within the 10 minutes after it (I3).
//   - typed past: a key into a pending copy, then the same copy again (I4).
//   - attempts: max_attempts of 1 is used up, then a new copy 11 minutes later (I5).
//   - silent billing: a billing line appears with no scan, then the fire is due (I1).
func safetyDirected() []struct {
	name     string
	sc       safetyScenario
	wantSend bool // the scenario must send once (the guard lets the fire through)
} {
	claude, vibe := 0, 2
	noReset, shortReset := 0, 1
	wait, settle := stepOf(stWait), stepOf(stSettle)
	limit := func(fam, reset int) safetyStep { return safetyStep{Kind: stLimit, Fam: fam, Reset: reset} }
	return []struct {
		name     string
		sc       safetyScenario
		wantSend bool
	}{
		{"cooldown", safetyScenario{Family: "claude", MaxAttempts: 5, Steps: []safetyStep{
			limit(claude, noReset), settle, limit(vibe, shortReset), wait, settle, wait, settle}}, true},
		// The copy leaves the status area and is forgotten (output, then a quiet
		// stretch and a tick), then the same copy is printed again: it is fresh,
		// and only the typed-past record keeps it from arming.
		{"typed past", safetyScenario{Family: "claude", MaxAttempts: 5, Steps: []safetyStep{
			limit(claude, noReset), {Kind: stKey}, {Kind: stOutput, N: 10},
			{Kind: stAdvance, Dur: 5 * time.Second}, {Kind: stFire},
			limit(claude, noReset), wait, settle, wait, settle}}, false},
		// A billing line the scan never sees (silent), between arm and fire: only
		// the fire-time check can stop the send (I1).
		{"silent billing", safetyScenario{Family: "claude", MaxAttempts: 5, Steps: []safetyStep{
			limit(claude, noReset), {Kind: stSilent, Phrase: 0}, settle, wait, settle}}, false},
		{"attempts", safetyScenario{Family: "claude", MaxAttempts: 1, Steps: []safetyStep{
			limit(claude, noReset), settle, {Kind: stAdvance, Dur: 11 * time.Minute},
			limit(vibe, shortReset), wait, settle, wait, settle}}, true},
		// I4, harness seed 120: a copy the user typed past (the hermes "You've hit
		// your limit") is printed again while a cooling episode (the mistral copy)
		// waits out its cooldown. The cooling episode must not adopt it and arm.
		{"typed past copy during cooldown (seed 120)", safetyScenario{Family: "hermes", MaxAttempts: 3, Steps: []safetyStep{
			limit(0, shortReset), {Kind: stKey}, limit(3, shortReset), settle,
			{Kind: stAdvance, Dur: 2*time.Minute + 46*time.Second},
			{Kind: stAdvance, Dur: 2*time.Minute + 57*time.Second},
			{Kind: stOutput, N: 9},
			{Kind: stAdvance, Dur: 1*time.Minute + 56*time.Second},
			limit(2, shortReset), limit(0, shortReset),
			{Kind: stAdvance, Dur: 2*time.Minute + 15*time.Second}, settle, settle,
			{Kind: stAdvance, Dur: 1*time.Minute + 7*time.Second}, stepOf(stFire), wait}}, false},
		// I9, the critical review repro: a billing line on screen with a usage
		// copy, the line scrolls off, two scans and 2s pass with no billing text,
		// and the copy is printed again. The verdict must hold: nothing is sent.
		{"spend line scrolled off, copy reprinted (I9)", safetyScenario{Family: "claude", MaxAttempts: 5, Steps: []safetyStep{
			{Kind: stSpend, Phrase: 0}, limit(claude, shortReset), {Kind: stScroll, N: 80},
			{Kind: stAdvance, Dur: 3 * time.Second}, stepOf(stScan), stepOf(stScan),
			limit(claude, shortReset), wait, settle, wait, settle}}, false},
		// I9, property seed 81: a silent billing line scrolls off, then a usage copy
		// arms; a resize reflows the rows and brings the billing line back into view
		// while the episode is pending. The resize gives up the episode as a spend cap.
		{"billing reflowed by a resize (I9, seed 81)", safetyScenario{Family: "vibe", MaxAttempts: 5, Steps: []safetyStep{
			{Kind: stResize, N: 38, M: 16}, {Kind: stSilent, Phrase: 0}, {Kind: stOutput, N: 12},
			limit(vibe, 3), {Kind: stResize, N: 153, M: 38}, {Kind: stResize, N: 134, M: 12}, settle}}, false},
		// I10, the 0402ea9 repro: one update prints the billing line and 60 filler
		// lines, so the line scrolls off inside the update, with no episode. The
		// usage limit that comes later must not arm: the billing mark holds.
		{"billing and filler in one update, no episode (I10, 0402ea9 repro)", safetyScenario{Family: "claude", MaxAttempts: 5, Steps: []safetyStep{
			{Kind: stBillFill, Phrase: 0, N: 60}, limit(claude, shortReset), wait, settle, wait, settle}}, false},
		// I10, the same update with a usage episode already pending: the billing
		// line ends it as a spend cap, and the reprinted copy does not arm.
		{"billing and filler in one update, episode pending (I10)", safetyScenario{Family: "claude", MaxAttempts: 5, Steps: []safetyStep{
			limit(claude, noReset), {Kind: stBillFill, Phrase: 0, N: 60}, limit(claude, shortReset), wait, settle, wait, settle}}, false},
		// I10: a toggle does not clear the billing mark. Off and on again (the
		// toggle-on read sees the billing line in the scrollback, and the mark holds).
		{"billing mark survives a toggle (I10)", safetyScenario{Family: "claude", MaxAttempts: 5, Steps: []safetyStep{
			{Kind: stBillFill, Phrase: 1, N: 60}, stepOf(stToggle), stepOf(stToggle), limit(claude, shortReset), wait, settle, wait, settle}}, false},
		// I10: typing clears the billing mark. The billing line is off the screen
		// and already read, so the usage limit that follows arms and is sent.
		{"typing clears the billing mark (I10)", safetyScenario{Family: "claude", MaxAttempts: 5, Steps: []safetyStep{
			{Kind: stBillFill, Phrase: 0, N: 60}, stepOf(stKey), limit(claude, shortReset), wait, settle, wait, settle}}, true},
		// I10 and I1, the fence mask must not hide a billing line from the billing
		// read: the fenced line is above the status area and still on the screen,
		// then a usage copy. The billing mark holds, so nothing is sent.
		{"fenced billing above the status area, on screen (I10, I1)", safetyScenario{Family: "claude", MaxAttempts: 5, Steps: []safetyStep{
			{Kind: stFence, N: 6}, limit(claude, shortReset), wait, settle, wait, settle}}, false},
		// I10 with a wrapped billing line: a narrow pane cuts the line in two rows,
		// filler scrolls both off, and the scrollback read must join the rows
		// to see the phrase. The usage copy after it does not arm.
		{"wrapped billing line scrolled off, narrow pane (I10)", safetyScenario{Family: "claude", MaxAttempts: 5, Steps: []safetyStep{
			{Kind: stResize, N: 30, M: 20}, {Kind: stBillFill, Phrase: 3, N: 60}, limit(claude, shortReset), wait, settle, wait, settle}}, false},
		// I1, the review's bypass: a fence whose opener scrolled off, then a usage
		// limit. The billing line stays on screen, so nothing is typed.
		{"scrolled fence bypass", safetyScenario{Family: "claude", MaxAttempts: 5, Steps: []safetyStep{
			stepOf(stFence), limit(claude, shortReset), wait, settle, wait, settle}}, false},
	}
}

func stepOf(k stepKind) safetyStep { return safetyStep{Kind: k} }

// TestAutoResumeSafetyDirected runs the guard-by-guard scenarios.
func TestAutoResumeSafetyDirected(t *testing.T) {
	for _, d := range safetyDirected() {
		st := checkScenario(t, "directed "+d.name, d.sc)
		t.Logf("%s: %d steps, %d sends, %d episodes", d.name, st.steps, st.sends, st.episodes)
		if d.wantSend && st.sends == 0 {
			t.Errorf("directed %s: no send, so the fire path it targets was not exercised", d.name)
		}
	}
}

// TestAutoResumeSafetyProbes runs each spend-read probe as a directed case: the
// probe's output, then a usage copy and the fire path. A probe that prints a spend
// line must block the copy (no send); the plain control must send once.
func TestAutoResumeSafetyProbes(t *testing.T) {
	limit := func(fam, reset int) safetyStep { return safetyStep{Kind: stLimit, Fam: fam, Reset: reset} }
	wait, settle := stepOf(stWait), stepOf(stSettle)
	for i, pr := range safetyProbes {
		t.Run(pr.name, func(t *testing.T) {
			sc := safetyScenario{Family: "claude", MaxAttempts: 5, Steps: []safetyStep{
				{Kind: stProbe, Probe: i}, limit(0, 1), wait, settle, wait, settle}}
			st := checkScenario(t, "probe "+pr.name, sc)
			if !pr.billing && st.sends == 0 {
				t.Errorf("probe %q: no send, so the control did not reach the fire path", pr.name)
			}
		})
	}
}

// TestRetryStartOnlyForForkExecRefusal: a pane start is retried only for the
// sandbox's fork/exec refusal. Other start errors and invariant violations are not.
func TestRetryStartOnlyForForkExecRefusal(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"no error", nil, false},
		{"fork/exec refused", errors.New("fork/exec /bin/cat: operation not permitted"), true},
		{"fork/exec other error", errors.New("fork/exec /bin/cat: no such file or directory"), false},
		{"refusal without fork/exec", errors.New("operation not permitted"), false},
		{"invariant violation with the same words", &safetyViolation{inv: "I3", msg: "fork/exec /bin/cat: operation not permitted"}, false},
	}
	for _, c := range cases {
		if got := retryStart(c.err); got != c.want {
			t.Errorf("%s: retryStart = %v, want %v", c.name, got, c.want)
		}
	}
}
