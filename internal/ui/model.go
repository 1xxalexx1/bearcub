//go:build unix

// Package ui holds the Bubble Tea model. State lives in Model; View only
// renders it. All I/O happens inside tea.Cmd values.
package ui

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/canon"
	"github.com/1xxalexx1/bearcub/internal/copymode"
	"github.com/1xxalexx1/bearcub/internal/layout"
	"github.com/1xxalexx1/bearcub/internal/notify"
	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/pty"
	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
	"github.com/1xxalexx1/bearcub/internal/secrets"
)

// Detector is the subset of agents.Detector the UI needs.
type Detector interface {
	Detect(ctx context.Context) []agents.Agent
}

// paneKind says what a pane shows.
type paneKind int

const (
	kindPicker  paneKind = iota // agent list; enter launches an agent here
	kindSession                 // an agent on a PTY, running or exited
	kindChat                    // an agent over ACP, rendered by bearcub
	kindConfig                  // the config manager (config.go)
	kindPresets                 // the API-key presets pane (presetspane.go)
)

// restoreSpec is an agent a restored pane should launch once detection has run.
type restoreSpec struct {
	agent   string
	chat    bool
	stream  bool   // a chat over claude stream-json, not ACP
	auto    bool   // auto-resume flag saved with the pane
	billing bool   // billing mark saved with the pane (a PTY pane)
	preset  string // API-key preset name; the key is resolved again on restore
	custom  bool   // the pane ran a custom [[agent]]; see restoredAgent
}

// rowKind is the row a restore names.
func (w restoreSpec) rowKind() rowKind {
	switch {
	case !w.chat:
		return rowPTY
	case w.stream:
		return rowStream
	}
	return rowACP
}

// launchSpec is the picker line a pane was launched from, so {prefix} r can
// repeat it. The agent is named, not its path, and a preset is kept by name
// (pane.preset): both are looked up again on restart, so a key is never kept.
type launchSpec struct {
	kind    rowKind
	agent   string
	resume  bool
	session string
	// custom is the identity of the agent launched: a [[agent]] entry or a
	// built-in. Restart and auto-resume look the agent up by it, not by name.
	custom bool
}

// pane is the state of one pane. Pane IDs are unique across all tabs and are
// never reused.
type pane struct {
	id   int
	kind paneKind

	// dir is the directory the pane was launched in. Its child and its
	// file attachments use it, even when the tab's directory changes later.
	dir string

	// picker
	sel    pickKey // the selected picker line, by identity; see resolveCursor
	cursor int     // index of the selected line when sel was last set: the fallback position
	err    string  // why the last launch from this pane failed
	want   *restoreSpec

	// session
	name    string       // agent name
	sess    int          // ID of the current launch, see startedMsg
	session *pty.Session // nil while starting
	exited  bool
	code    int
	state   badge     // PTY badge; chat badges are derived from the chat state
	lastOut time.Time // when PTY output last arrived
	// gen counts the output written to the emulator. The rendered body is
	// cached per gen (see bodyCache), so a pane is only re-rendered after
	// its screen changed.
	gen uint64
	// workSince is when the current run of PTY output began (pty_idle_done).
	workSince time.Time

	// attention (attention.go): attn is the kind last seen for the pane and
	// attnAt when it began; unseen is a done or error the user has not looked
	// at; note is an explicit event for the next attention pass.
	attn     attention
	attnAt   time.Time
	unseen   bool
	note     attention // an explicit event for the next attention pass (notifyPane)
	noteBody string    // its detail text

	// starting is true from launch until the start command reports back.
	starting bool

	// chat, for kindChat: the ACP client and the transcript.
	chat *chatState

	// cfg, for kindConfig: the config manager state.
	cfg *configState

	// pres, for kindPresets: the presets pane state. Its typed key is wiped
	// by release, so a closed pane keeps none.
	pres *presetsState

	// auto-resume: autoResume is the pane flag; limit is the pending limit episode, if any.
	autoResume bool
	limit      *limitState
	// relaunchText is the auto-resume message to send once a relaunched ACP chat
	// is ready (relaunchChat). Empty otherwise.
	relaunchText string
	attempts     int                 // counted resume attempts in the current episode run (countFire, countAttempt)
	lastFire     time.Time           // when the last resume was sent or relaunched (the cooldown)
	lastAttempt  time.Time           // when the last counted attempt was made: a fire, a relaunch, or a check that found the agent still printing
	seenScreen   map[string]seenText // limit copies seen in the status area, by freshKey (autoresume.go)
	histCursor   int                 // scrollback lines already read for spend (historySpend, autoresume.go)
	titleRead    string              // the window title last read for spend (titleSpend, autoresume.go)
	// billing is the pane's spend mark: billing text was seen in this pane (the
	// screen, or a scrollback line). A usage limit never arms while it is set.
	// Only typing into the pane clears it (typedInPane); a relaunch keeps it,
	// a user restart drops it. See docs/features/auto-resume.md, Billing wall.
	billing bool
	// cancelled holds the limit copies the user typed past, by freshKey, with the
	// time until which they do not arm again on this pane (typedInPane).
	cancelled map[string]time.Time
	// typedPast is set when a limit copy was skipped because the user typed past
	// it (noteLimit). The title says so until a copy arms or auto-resume is toggled.
	typedPast bool
	// status is the last read of the status area and its limit copies (statusHits).
	status *statusCache

	// preset is the API-key preset a PTY session was launched with. Only the
	// name is kept; the key is never stored in the pane.
	preset string
	// launch is the line the pane was started from; nil for a picker and for
	// the config and presets panes. Restart (restart.go) repeats it.
	launch *launchSpec

	// cols and rows are the size last applied to the pane's emulator and PTY:
	// the pane's inner area, without its border.
	cols, rows int

	// cm is the pane's copy mode (copy.go), nil when it is off.
	cm *copymode.State
}

// release returns the work that stops what the pane holds (a PTY child or an
// ACP agent), or nil when it holds nothing.
func (p pane) release() func() {
	if p.pres != nil {
		p.pres.wipe()
	}
	switch {
	case p.session != nil:
		s := p.session
		return func() { s.Stop(stopGrace) }
	case p.chat != nil && p.chat.client != nil:
		return p.chat.shutdown()
	}
	return nil
}

// rowKind says what a picker line launches.
type rowKind int

const (
	rowPTY    rowKind = iota // the agent's own TUI on a PTY
	rowACP                   // the agent's ACP entrypoint, rendered as a chat
	rowStream                // claude in stream-json mode, rendered as a chat
)

// pickRow is one line of a picker or a palette launch entry.
type pickRow struct {
	agent agents.Agent
	kind  rowKind
	// preset, for a PTY line with an API-key preset, is the preset launched.
	preset *presets.Preset
	// resume, for a PTY line, adds the agent's own resume flags (registry
	// ResumeArgs); for a stream-json line it passes --continue to claude.
	resume bool
	// session, for an ACP line, is the session to load (session/load) instead of a new one.
	session string
	// sep marks the "not found" divider drawn above the missing agents. It is
	// never selected or launched; it carries no agent.
	sep bool
}

// pickKey is the identity of a picker line: what it launches. A picker pane
// keeps its selection as a pickKey, not as an index, so the selection stays on
// its line when lines are added or removed above it.
type pickKey struct {
	agent  string
	custom bool
	kind   rowKind
	resume bool
	preset string
}

// key is the identity of r. A divider has the zero key.
func (r pickRow) key() pickKey {
	k := pickKey{agent: r.agent.Name, custom: r.agent.Custom, kind: r.kind, resume: r.resume}
	if r.preset != nil {
		k.preset = r.preset.Name
	}
	return k
}

// pickerRows lists the picker lines without presets: found agents first, then
// a divider and the missing ones. See pickerRowsWith.
func pickerRows(list []agents.Agent) []pickRow {
	return pickerRowsWith(list, nil)
}

// pickerRowsWith lists the picker lines. Found agents come first, in list
// order (registry order, then custom agents). Missing agents follow a "not
// found" divider line, in the same order. A found agent has its variant lines:
// an ACP chat for an ACP binary that was found, stream-json for claude, a
// resume line when the agent has resume flags, and one PTY line per preset
// that names it. A missing agent has only its own line, which is info only.
func pickerRowsWith(list []agents.Agent, ps []presets.Preset) []pickRow {
	var rows []pickRow
	missing := false
	for _, a := range list {
		if a.Found {
			rows = append(rows, agentRows(list, a, ps)...)
		} else {
			missing = true
		}
	}
	if missing {
		rows = append(rows, pickRow{sep: true})
		for _, a := range list {
			if !a.Found {
				rows = append(rows, pickRow{agent: a})
			}
		}
	}
	return rows
}

// agentRows is the picker lines of one agent: its own line, then its variants
// when it was found.
func agentRows(list []agents.Agent, a agents.Agent, ps []presets.Preset) []pickRow {
	rows := []pickRow{{agent: a}}
	if !a.Found {
		return rows
	}
	if a.ACPPath != "" {
		rows = append(rows, pickRow{agent: a, kind: rowACP})
	}
	if a.StreamJSON {
		rows = append(rows, pickRow{agent: a, kind: rowStream})
	}
	if len(a.ResumeArgs) > 0 {
		rows = append(rows, pickRow{agent: a, resume: true})
	}
	for i := range ps {
		// A preset gets a line under the agent it resolves to, and only there.
		if owner, ok := presetAgent(list, ps[i]); ok && owner.Name == a.Name && owner.Custom == a.Custom {
			rows = append(rows, pickRow{agent: a, preset: &ps[i]})
		}
	}
	return rows
}

// rows is the picker and palette line list for the current state.
func (m Model) rows() []pickRow { return pickerRowsWith(m.agents, m.presets) }

// findAgentKind returns the detected agent called name with the given identity:
// the custom [[agent]] of that name, or the built-in of that name.
func findAgentKind(list []agents.Agent, name string, custom bool) (agents.Agent, bool) {
	for _, a := range list {
		if a.Name == name && a.Custom == custom {
			return a, true
		}
	}
	return agents.Agent{}, false
}

// restoredAgent returns the detected agent a saved pane names. A pane saved as
// custom matches only the custom agent of that name: if a built-in now has the
// name, the custom entry is skipped and the pane is not restored. A pane saved
// without the flag matches the built-in of that name first, and falls back to
// a custom agent of that name: that is how files saved before the flag existed
// load.
func restoredAgent(list []agents.Agent, name string, custom bool) (agents.Agent, bool) {
	if custom {
		return findAgentKind(list, name, true)
	}
	if a, ok := findAgentKind(list, name, false); ok {
		return a, true
	}
	return findAgentKind(list, name, true)
}

// presetAgent returns the detected agent preset p launches. A preset with
// custom = true names only the custom [[agent]] of that name. Without the flag
// the built-in of that name comes first, else the custom one (restoredAgent).
func presetAgent(list []agents.Agent, p presets.Preset) (agents.Agent, bool) {
	if p.Custom {
		return findAgentKind(list, p.Agent, true)
	}
	return restoredAgent(list, p.Agent, false)
}

// presetMissing is the reason a preset's agent cannot be found, as shown in
// notices. A custom-flagged preset names the custom agent in it.
func presetMissing(p presets.Preset) string {
	if p.Custom {
		return "custom agent " + p.Agent + " not found"
	}
	return "agent " + p.Agent + " not found"
}

// presetIdentityMatches reports whether the agent preset p resolves to now is
// the identity its pane was saved with (savedCustom). A pane saved before the
// identity was recorded has custom = false; for a preset without the flag that
// is accepted when the name resolves to a custom agent, as restoredAgent does.
func presetIdentityMatches(p presets.Preset, ag agents.Agent, savedCustom bool) bool {
	if ag.Custom == savedCustom {
		return true
	}
	return !p.Custom && ag.Custom && !savedCustom
}

// found reports whether the line can be launched.
func (r pickRow) found() bool {
	switch r.kind {
	case rowACP:
		return r.agent.ACPPath != ""
	case rowStream:
		return r.agent.Found && r.agent.StreamJSON
	}
	return r.agent.Found
}

// selectable reports whether the cursor can rest on the line and Enter acts on
// it: every agent line, found or missing, but not the divider.
func (r pickRow) selectable() bool { return !r.sep }

// isPreset reports whether the line launches an API-key preset.
func (r pickRow) isPreset() bool { return r.preset != nil }

// path is the binary the line launches.
func (r pickRow) path() string {
	if r.kind == rowACP {
		return r.agent.ACPPath
	}
	return r.agent.Path
}

// label is the name shown in the picker.
func (r pickRow) label() string {
	switch {
	case r.isPreset():
		return r.agent.Name + " · preset " + r.preset.Name
	case r.kind == rowACP:
		return r.agent.Name + " · chat (acp)"
	case r.kind == rowStream:
		return r.agent.Name + " · chat (stream-json)"
	case r.resume:
		return r.agent.Name + " · resume last"
	}
	return r.agent.Name
}

// custom reports whether the pane was launched from a custom [[agent]] entry,
// by the identity recorded in its launch line.
func (p pane) custom() bool { return p.launch != nil && p.launch.custom }

// running reports whether the pane has a live child that gets keys.
func (p pane) running() bool {
	return p.kind == kindSession && p.session != nil && !p.exited
}

// tab is one screen of panes: its own tree, panes, focus and zoom. Only the
// active tab is drawn; the others keep running.
type tab struct {
	name string // "" means the default name, "tab N"
	// dir is the directory new panes of the tab start in. "" means the
	// directory bearcub started in (see Model.tabDir).
	dir   string
	root  *layout.Node
	panes []pane
	focus int  // ID of the focused pane
	zoom  bool // focused pane fills the tab's area
	// swallow is set by a left press that only focused a pane. Its drag and
	// release are not the child's: a release it never pressed is a stray event
	// for the child that became focused. The release clears it, and so does the
	// next press. Only the update loop reads or writes it (mouse.go).
	swallow bool
}

// index returns the position of pane id in t.panes, or -1.
func (t *tab) index(id int) int {
	for i, p := range t.panes {
		if p.id == id {
			return i
		}
	}
	return -1
}

// Model is the application state.
type Model struct {
	detector Detector
	agents   []agents.Agent
	loading  bool
	// scan numbers each detection run so results from an older run that
	// arrive late are ignored.
	scan int

	// width and height are the last known terminal size.
	width, height int

	// tabs holds every tab in order; active is the one drawn and driven by keys.
	tabs   []*tab
	active int
	// renaming is true while the rename prompt for the active tab is open.
	renaming  bool
	renameBuf []rune
	// dirIn is the directory prompt (new tab in directory, set tab directory).
	dirIn dirInput
	// layoutIn is the save-name prompt of "save layout as…"; layoutAsk is the
	// open y/n prompt about a saved layout (layouts.go).
	layoutIn  layoutInput
	layoutAsk layoutAsk
	// prefix is true after the prefix key, until the next key. pfx is the
	// prefix key in use (config `prefix`; see prefix.go).
	prefix bool
	pfx    prefixSpec
	// notice is a one-line message for the status bar, cleared by the next key.
	notice string

	// nextPane and nextSess number panes and launches. They only grow.
	nextPane int
	nextSess int

	// clock gives the time. Tests replace it. ticking is true while a PTY
	// badge tick is pending.
	clock   func() time.Time
	ticking bool
	// countTicking is true while the shared auto-resume countdown tick is pending.
	countTicking bool

	// bodies caches each session pane's rendered body between Views. It is a
	// pointer so the copies of Model that Update returns share it.
	bodies *bodyCache
	// frame keeps the last composed frame (frameLines), so a View with nothing
	// changed skips composing it. A pointer for the same reason as bodies.
	frame *frameCache

	// startACP starts an ACP agent for chat panes. Tests replace it.
	startACP startFunc
	// startClaude starts claude in stream-json mode for stream chat panes. Tests replace it.
	startClaude claudeStartFunc

	// workspace is the file the layout is saved to on quit, and cwd the
	// directory it belongs to. An empty workspace means nothing is saved.
	workspace string
	cwd       string
	// quitting is set by the prefix and q. Keys are ignored while the quit waits for
	// launches that are still starting. finished is set once the final
	// command is returned. quitStops are the stops that command runs.
	quitting  bool
	finished  bool
	quitStops []func()
	// termSig is the SIGTERM or SIGHUP that started the quit (signal.go), 0
	// when none did. saveDone is set once the quit has saved the layout (or
	// given up on it).
	termSig  syscall.Signal
	saveDone bool
	// quitSave is the save of the quit that finish started (nil before that).
	quitSave *saveState
	// quitAsk is set while the {prefix} q prompt waits for y. closeAsk is the
	// pane a {prefix} x prompt asks about (pane 0: no prompt), tabAsk the tab a
	// {prefix} & prompt asks about (nil: no prompt). See confirm.go.
	quitAsk  bool
	closeAsk closeRef
	tabAsk   tabAskRef
	// restartAsk is the pane a {prefix} r prompt asks about (pane 0: no prompt). See restart.go.
	restartAsk closeRef
	// confirmQuitOff and confirmCloseOff are the confirm_quit and confirm_close
	// config switches, kept as "off" so the zero Model still confirms.
	confirmQuitOff, confirmCloseOff bool
	// windowTitleOff is the window_title config switch, kept as "off" so the
	// zero Model sets no title. windowTitle is the title last sent (windowtitle.go).
	windowTitleOff bool
	windowTitle    string
	// lateStops counts stops of children that reported after quit had
	// finished. The program stays up until they have run.
	lateStops int
	// resumeCfg is the [resume] config; nextEpisode numbers limit episodes.
	resumeCfg   resume.Config
	nextEpisode int
	// paused is the session-wide auto-resume pause (autopause.go). Not saved: a start is unpaused.
	paused bool
	// after schedules a message (a tea.Tick in the app; tests replace it).
	after func(time.Duration, tea.Msg) tea.Cmd
	// startPTY starts an agent on a PTY (tests replace it).
	startPTY ptyStartFunc
	// saveErr is the error from saving the workspace on quit, if any.
	saveErr error
	// mouse is whether mouse capture is on (config `mouse`, palette toggle).
	mouse bool
	// notifyCfg is the [notify] config; notifyLimit rate-limits it per pane.
	// bellOut gets the BEL, runNotify runs the desktop program at path, and
	// lookPath finds it. goos picks the program (macOS: osascript). Tests
	// replace the last four.
	notifyCfg   notify.Config
	notifyLimit *notify.Limiter
	// termFocused is whether the terminal window has focus. It starts true and
	// follows tea.FocusMsg and tea.BlurMsg (focus_tracking). A terminal that
	// never reports focus leaves it true.
	termFocused bool
	bellOut     io.Writer
	goos        string
	// scrollback is the `scrollback` key: lines of history per PTY pane.
	// clipOut gets the OSC 52 sequence of a yank (stdout; tests replace it).
	scrollback int
	clipOut    io.Writer
	runNotify  func(path string, args ...string) error
	lookPath   func(file string) (string, error)
	// pal is the command palette. While it is open it takes every key.
	pal palette
	// resumeLog is the session's auto-resume history (resumelog.go); resumeView is its overlay.
	resumeLog  []resumeEvent
	resumeView resumeLogView
	// help is the help overlay (prefix ?); bcast is the broadcast box (prefix b).
	// Each takes every key while open.
	help  helpState
	bcast broadcastState
	// theme is the style set used by every render; noColor is NO_COLOR.
	theme   Theme
	noColor bool
	// cfgEnv is where the config manager reads and writes. New fills it from
	// the real home and working directory; tests point it at temp dirs.
	cfgEnv configEnv
	// presetPath is presets.toml. presets are its rows, valid once presetsReady
	// is set by the load command. keys is where a preset launch reads its key
	// from, and environ the environment the preset child inherits (nil means the
	// user's). Tests inject an in-memory store and a fixed environ.
	presetPath   string
	presets      []presets.Preset
	presetsReady bool
	// presetsFromFile is true when presets.toml was read; presetsErr when it
	// could not be used (no presets then). Both are set with presetsReady.
	presetsFromFile bool
	presetsErr      bool
	presetsErrMsg   string
	keys            secrets.Store
	environ         []string
	// sidebar (sidebar.go): sidebar is whether it is on (config `sidebar`, prefix s);
	// sideWidth its width in cells; sideFocus is true while keys go to it, with
	// sideCur the cursor and sideOff the first line shown. sideNotice is set once
	// the narrow-window notice was shown; sideConfirm is the pane a close is
	// waiting for y on (pane 0 when none). side caches its content lines.
	sidebar     bool
	sideWidth   int
	sideFocus   bool
	sideCur     int
	sideOff     int
	sideNotice  bool
	sideConfirm closeRef
	side        *sideCache
}

// detectedMsg carries the result of one detection run.
type detectedMsg struct {
	scan   int
	agents []agents.Agent
}

// startedMsg reports the result of spawning an agent for pane, launch sess.
// shown means err is already the complete text for the pane (a preset launch).
type startedMsg struct {
	pane, sess int
	name       string
	session    *pty.Session
	err        error
	shown      bool
}

// outputMsg carries child output for pane, launch sess. It is re-armed after
// each use.
type outputMsg struct {
	pane, sess int
	data       []byte
}

// exitMsg reports that the child of pane, launch sess, exited with code.
type exitMsg struct {
	pane, sess int
	code       int
}

// stopGrace is how long a child gets after SIGTERM before SIGKILL.
const stopGrace = 2 * time.Second

// Fallback size used until the first tea.WindowSizeMsg arrives.
const defaultCols, defaultRows = 80, 24

// New returns a Model with one tab holding one picker pane. Detection starts
// on Init.
func New(d Detector) Model {
	m := Model{
		detector:    d,
		loading:     true,
		clock:       time.Now,
		startACP:    startACPProcess,
		startClaude: defaultClaudeStart,
		after:       tickAfter,
		startPTY:    defaultPTYStart,
	}
	// Every loader reports its own error. They are shown together in one
	// notice, "; " between them, each config error as "config: ...". Two
	// loaders can read the same bad file, so a repeated message is shown once.
	var problems []string
	note := func(msg string) {
		if !slices.Contains(problems, msg) {
			problems = append(problems, msg)
		}
	}
	noteErr := func(err error) {
		if err == nil {
			return
		}
		if msg := err.Error(); strings.HasPrefix(msg, "config: ") {
			note(msg)
		} else {
			note("config: " + msg)
		}
	}

	cfg, err := loadResumeConfig()
	m.resumeCfg = cfg
	noteErr(err)
	name, noColor, err := loadThemeSettings()
	m.noColor = noColor
	noteErr(err)
	th, notice := resolveTheme(name, noColor)
	m.theme = th
	if notice != "" {
		note(notice)
	}
	mouseOn, err := loadMouseSetting()
	m.mouse = mouseOn
	noteErr(err)
	pfx, err := loadPrefixSetting()
	m.pfx = pfx
	noteErr(err)
	cs, err := loadConfirmSetting()
	m.confirmQuitOff, m.confirmCloseOff = !cs.quit, !cs.close
	noteErr(err)
	wt, err := loadWindowTitleSetting()
	m.windowTitleOff = !wt
	noteErr(err)
	ncfg, err := loadNotifyConfig()
	m.notifyCfg = ncfg
	noteErr(err)
	m.bodies = newBodyCache()
	m.frame = &frameCache{}
	m.side = &sideCache{}
	sb, err := loadScrollbackSetting()
	m.scrollback = sb
	noteErr(err)
	m.clipOut = os.Stdout
	on, sw, err := loadSidebarSetting()
	m.sidebar, m.sideWidth = on, sw
	noteErr(err)
	m.notifyLimit = notify.NewLimiter(ncfg.Quiet)
	m.termFocused = true
	m.bellOut = defaultBellOut
	m.runNotify = defaultRunNotify
	m.lookPath = defaultLookPath
	m.goos = runtime.GOOS
	m.tabs = []*tab{m.newTab()}
	m.cfgEnv = realConfigEnv()
	path, err := presets.DefaultPath()
	if err != nil {
		note("presets: " + err.Error())
	}
	m.presetPath = path
	m.keys = secrets.Keyring{}
	if c, ok := d.(interface{ ConfigError() error }); ok {
		noteErr(c.ConfigError())
	}
	m.notice = strings.Join(problems, "; ")
	return m
}

// realConfigEnv is the config manager's paths for this user: the home
// directory, the working directory (for Claude's project .mcp.json) and the
// canonical store under XDG_CONFIG_HOME. Missing values stay empty, which the
// config backend reports as an error.
func realConfigEnv() configEnv {
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	if !filepath.IsAbs(cwd) {
		cwd = ""
	}
	return configEnv{Home: home, Project: cwd, CanonRoot: canon.DefaultRoot(home)}
}

// newTab returns a tab with one picker pane, focused. It takes a new pane ID.
func (m *Model) newTab() *tab {
	m.nextPane++
	id := m.nextPane
	return &tab{root: layout.Leaf(id), panes: []pane{{id: id, kind: kindPicker}}, focus: id}
}

// cur is the active tab.
func (m Model) cur() *tab { return m.tabs[m.active] }

// Init starts the first agent scan and reads presets.toml.
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.scanCmd(), loadPresetsCmd(m.presetPath))
}

// update handles messages. It never performs I/O itself. Update (attention.go)
// wraps it with the attention pass.
func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m = m.relayoutOverlays()
		m = m.sideWidthChanged()
		cmd := m.syncSizes()
		return m, cmd

	case detectedMsg:
		if msg.scan != m.scan {
			return m, nil
		}
		m.agents = msg.agents
		m.loading = false
		m.syncPickers()
		cmd := m.relaunchPending()
		return m, cmd

	case startedMsg:
		return m.handleStarted(msg)

	case presetsLoadedMsg:
		return m.handlePresetsLoaded(msg)

	case presetsStatusMsg:
		return m.handlePresetsStatus(msg)

	case presetsReloadMsg:
		return m.handlePresetsReload(msg)

	case presetsActionMsg:
		return m.handlePresetsAction(msg)

	case sessionsListedMsg:
		return m.handleSessionsListed(msg)

	case outputMsg:
		p := m.sessionPane(msg.pane, msg.sess)
		if p == nil {
			return m, nil
		}
		_, _ = p.session.Emulator().Write(msg.data)
		p.gen++
		if p.cm != nil {
			p.cm.Output(paneSource{p.session.Emulator()}, copyRows(p))
		}
		started := p.state != badgeWorking
		if started {
			p.workSince = m.clock()
		}
		p.state = badgeWorking
		p.lastOut = m.clock()
		// The badge tick runs only while some pane is working, so it is
		// armed here, once this pane is working.
		var tick tea.Cmd
		if started {
			tick = m.armTick()
		}
		scan := m.scanScreen(p)
		return m, tea.Batch(scan, tick, nextEventCmd(p.id, p.sess, p.session))

	case exitMsg:
		p := m.sessionPane(msg.pane, msg.sess)
		if p == nil {
			return m, nil
		}
		p.exited = true
		p.code = msg.code
		// Copy mode of an exited pane has no keys (handleKey skips them), so it
		// is left here, or its hints would stay on screen.
		p.cm = nil
		p.state = badgeDone
		if msg.code != 0 {
			p.state = badgeError
		}
		return m, nil

	case ptyTickMsg:
		return m.handlePTYTick()

	case countdownMsg:
		m.countTicking = false
		m.expireAbsentAll()
		cool := m.endCooling()
		return m, tea.Batch(cool, m.armCountdown())

	case quitCapMsg:
		if m.quitting && !m.finished {
			cmd := m.finish()
			return m, cmd
		}
		return m, nil

	case TermMsg:
		return m.handleTerm(msg.Sig)

	case termCapMsg:
		return m.handleTermCap()

	case quitDoneMsg:
		m.saveErr = msg.err
		m.saveDone = true
		if m.pending() == 0 && m.lateStops == 0 {
			return m, m.exitCmd()
		}
		// A launch is still starting. Keep the program up so its child can be
		// stopped if it reports, but not for longer than quitLateGrace.
		return m, tea.Tick(quitLateGrace, func(time.Time) tea.Msg { return quitLateCapMsg{} })

	case quitLateCapMsg:
		if m.finished {
			return m, m.exitCmd()
		}
		return m, nil

	case quitIdleMsg:
		return m.quitWhenIdle()

	case lateStopDoneMsg:
		m.lateStops--
		return m.quitWhenIdle()

	case resumeMsg:
		return m.handleResume(msg)

	case heldSendMsg:
		return m.handleHeldSend(msg)

	case helpConfigMsg:
		if m.help.open {
			m.help.cfg = msg.cfg
			m.help.loaded = true
		}
		return m, nil

	case transcriptSavedMsg:
		if msg.err != nil {
			m.notice = msg.err.Error()
		} else {
			m.notice = "transcript written to " + sanitize.ShortPath(msg.path, noticePathMax)
		}
		return m, nil

	case chatStartedMsg:
		return m.handleChatStarted(msg)

	case chatEventMsg:
		return m.handleChatEvent(msg)

	case chatEndedMsg:
		return m.handleChatEnded(msg)

	case chatPromptMsg:
		return m.handleChatPrompt(msg)

	case chatTickMsg:
		return m.handleChatTick(msg)

	case fileListMsg:
		return m.handleFileList(msg)

	case attachReadyMsg:
		return m.handleAttachReady(msg)

	case chatModeMsg:
		return m.handleChatMode(msg)

	case chatNoticeMsg:
		return m.handleChatNotice(msg)

	case chatRestartedMsg:
		return m.handleChatRestarted(msg)

	case cfgStoreMsg:
		return m.handleConfigStore(msg)

	case cfgPlanMsg:
		return m.handleConfigPlan(msg)

	case cfgApplyMsg:
		return m.handleConfigApply(msg)

	case cfgBackupsMsg:
		return m.handleConfigBackups(msg)

	case cfgRestoreMsg:
		return m.handleConfigRestore(msg)

	case tea.KeyMsg:
		return m.handleKey(msg)

	case tea.MouseMsg:
		return m.handleMouse(msg)

	case tea.FocusMsg:
		return m.terminalFocus(true)

	case tea.BlurMsg:
		return m.terminalFocus(false)
	}
	return m, nil
}

// handleKey routes a key. The prefix key arms the prefix; the next key is a pane or tab
// command. Any other key goes to the focused pane of the active tab.
func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.quitting {
		return m, nil
	}
	if m.quitAsk || m.closeAsk.pane != 0 || m.tabAsk.tab != nil || m.restartAsk.pane != 0 || m.bcast.ask > 0 {
		return m.askKey(msg)
	}
	if m.layoutAsk.kind != askNone {
		return m.layoutAskKey(msg)
	}
	// A close waiting for y belongs to the sidebar focus it was asked in. Any
	// key that comes without that focus (left by the prefix or a click, or an
	// overlay opened) drops it, so a later y closes nothing.
	if !m.sideFocus || m.sideCols() == 0 || m.prefix || m.help.open || m.resumeView.open || m.bcast.open || m.pal.open || m.renaming || m.dirIn.open {
		m.sideConfirm = closeRef{}
	}
	if m.resumeView.open {
		return m.resumeLogKey(msg)
	}
	if m.help.open {
		return m.helpKey(msg)
	}
	if m.bcast.open {
		return m.bcastKey(msg)
	}
	if m.pal.open {
		return m.paletteKey(msg)
	}
	if m.renaming {
		return m.renameKey(msg)
	}
	if m.dirIn.open {
		return m.dirKey(msg)
	}
	if m.layoutIn.open {
		return m.layoutKey(msg)
	}
	t := m.cur()
	i := t.index(t.focus)
	if m.sideFocus && m.sideCols() > 0 && !m.prefix {
		if msg.String() != m.prefixCfg().key {
			return m.sideKey(msg)
		}
		// The prefix key leaves the sidebar and starts a prefix command for the panes.
		m.sideFocus = false
	}
	if msg.Paste {
		// Bubble Tea v1 delivers bracketed paste as a KeyMsg with Paste set.
		// A paste is not a prefix command: it disarms an armed prefix, so the
		// next typed key is not read as a command.
		m.prefix = false
		if i >= 0 && t.panes[i].running() && t.panes[i].cm == nil {
			// A paste is input to the agent: it cancels a pending resume like a key.
			m.typedText(&t.panes[i])
			t.panes[i].session.Paste(string(msg.Runes))
		}
		if i >= 0 && t.panes[i].kind == kindChat && !t.panes[i].exited {
			return m.chatKey(i, msg)
		}
		if i >= 0 && t.panes[i].kind == kindPresets {
			return m.presetsKey(i, msg)
		}
		return m, nil
	}
	m.notice = ""
	if m.prefix {
		m.prefix = false
		return m.prefixKey(msg)
	}
	if msg.String() == m.prefixCfg().key {
		m.prefix = true
		return m, nil
	}
	if msg.String() == "ctrl+p" && m.paletteAllowed() {
		return m.openPalette(), nil
	}
	if i < 0 {
		return m, nil
	}
	p := &t.panes[i]
	if p.kind == kindPicker {
		return m.pickerKey(i, msg)
	}
	if p.kind == kindConfig {
		return m.configKey(i, msg)
	}
	if p.kind == kindPresets {
		return m.presetsKey(i, msg)
	}
	if p.exited {
		if msg.Type == tea.KeyEnter {
			return m.toPicker(i)
		}
		return m, nil
	}
	if p.kind == kindChat {
		return m.chatKey(i, msg)
	}
	if p.cm != nil {
		return m.copyKey(i, msg)
	}
	if p.running() {
		appCursor := p.session.Emulator().ApplicationCursorKeys()
		if b := keyBytes(msg, appCursor); b != nil {
			if textInput(msg) {
				m.typedText(p)
			} else {
				m.typedInPane(p)
			}
			p.session.Input(b)
		}
	}
	return m, nil
}

// prefixKey handles the key after the prefix. Unknown keys are dropped. The
// prefix key itself sends its control byte to the focused agent.
func (m Model) prefixKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "|":
		return m.split(layout.Vertical)
	case "-":
		return m.split(layout.Horizontal)
	case "h", "left":
		return m.move(layout.Left)
	case "j", "down":
		return m.move(layout.Down)
	case "k", "up":
		return m.move(layout.Up)
	case "l", "right":
		return m.move(layout.Right)
	case "x":
		return m.askCloseFocused()
	case "z":
		t := m.cur()
		t.zoom = !t.zoom
		cmd := m.syncSizes()
		return m, cmd
	case "c":
		return m.newTabCmd()
	case "n":
		m.active = (m.active + 1) % len(m.tabs)
		return m, nil
	case "p":
		m.active = (m.active + len(m.tabs) - 1) % len(m.tabs)
		return m, nil
	case ",":
		return m.startRename()
	case ":":
		return m.openPalette(), nil
	case "&":
		return m.askCloseTab()
	case "<":
		return m.moveTab(-1)
	case ">":
		return m.moveTab(1)
	case "{":
		return m.swapPane(-1)
	case "}":
		return m.swapPane(1)
	case "!":
		return m.breakPane()
	case "a":
		return m.jumpAttention()
	case "s":
		return m.toggleSidebar()
	case "S":
		return m.focusSidebar()
	case "b":
		return m.openBroadcast()
	case "?":
		return m.openHelp()
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		if n := int(msg.Runes[0] - '1'); n < len(m.tabs) {
			m.active = n
		}
		return m, nil
	case "H":
		return m.resize(layout.Left)
	case "J":
		return m.resize(layout.Down)
	case "K":
		return m.resize(layout.Up)
	case "L":
		return m.resize(layout.Right)
	case "=":
		return m.equalise()
	case "R":
		return m.toggleAutoResume()
	case "r":
		return m.restartFocused()
	case "[":
		return m.enterCopyFocused()
	case "C":
		return m.openConfig()
	case "q":
		return m.askQuit()
	case m.prefixCfg().key:
		t := m.cur()
		if i := t.index(t.focus); i >= 0 && t.panes[i].running() {
			// The prefix byte goes to the agent: it is input like any other key.
			m.typedInPane(&t.panes[i])
			t.panes[i].session.Input([]byte{m.prefixCfg().b})
		}
	}
	return m, nil
}

// pickerKey handles keys on a picker pane. q and ctrl-c do nothing here:
// only the prefix then q quits.
func (m Model) pickerKey(i int, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 {
		// Bubble Tea v1 delivers a burst of typed keys as one message. Apply each rune in order.
		var cmds []tea.Cmd
		for _, r := range msg.Runes {
			var cmd tea.Cmd
			var next tea.Model
			next, cmd = m.pickerKey(i, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
			m = next.(Model)
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)
	}
	t := m.cur()
	p := &t.panes[i]
	rows := m.rows()
	switch msg.String() {
	case "r":
		return m.rescan()
	case "up", "k":
		p.selectRow(rows, moveCursor(rows, resolveCursor(rows, *p), -1))
	case "down", "j":
		p.selectRow(rows, moveCursor(rows, resolveCursor(rows, *p), 1))
	case "g", "home":
		p.selectRow(rows, clampCursor(rows, 0))
	case "G", "end":
		p.selectRow(rows, lastCursor(rows))
	case "pgup", "pgdown":
		dir := -1
		if msg.String() == "pgdown" {
			dir = 1
		}
		c := resolveCursor(rows, *p)
		for range m.pickerHeight(p.id) {
			c = moveCursor(rows, c, dir)
		}
		p.selectRow(rows, c)
	case "enter":
		cmd := m.launch(i)
		return m, cmd
	}
	return m, nil
}

// pickerHeight is the number of picker lines pane id shows, at least 1 for
// paging. It is 1 when the pane is not laid out.
func (m Model) pickerHeight(id int) int {
	r, ok := m.visibleRects()[id]
	if !ok {
		return 1
	}
	return max(1, r.H-2)
}

// pickerCursorVisible reports whether the selected line of picker p is drawn
// in its pane now. A pane with no inner line (too small to show one) has no
// visible line. A pane that is not laid out counts as visible.
func (m Model) pickerCursorVisible(p pane) bool {
	r, ok := m.visibleRects()[p.id]
	if !ok {
		return true
	}
	ih := r.H - 2
	if ih <= 0 {
		return false
	}
	pl := m.pickerList(p, max(1, r.W-2))
	start := pickerWindow(len(pl.lines), pl.cursorLine, ih)
	return pl.cursorLine >= start && pl.cursorLine < start+ih
}

// selectRow makes line i of rows the selected line of picker p.
func (p *pane) selectRow(rows []pickRow, i int) {
	p.cursor = i
	if i >= 0 && i < len(rows) {
		p.sel = rows[i].key()
	}
}

// resolveCursor is the index in rows of the selected line of picker p. The
// line with the selection's identity is used. When that line is gone (a
// preset was removed, an agent lost a variant) the agent's base line is used
// while the agent is still listed. Otherwise it is the nearest selectable line
// to the position the selection last had, see nearestSelectable.
func resolveCursor(rows []pickRow, p pane) int {
	for i, r := range rows {
		if r.selectable() && r.key() == p.sel {
			return i
		}
	}
	if p.sel.agent != "" {
		base := pickKey{agent: p.sel.agent}
		for i, r := range rows {
			if r.selectable() && r.key() == base {
				return i
			}
		}
	}
	return nearestSelectable(rows, p.cursor)
}

// nearestSelectable is the selectable line closest to pos (clamped to rows).
// At equal distance the line below wins, so a divider at pos gives the line
// that moved into that slot. It is 0 when no line is selectable.
func nearestSelectable(rows []pickRow, pos int) int {
	if len(rows) == 0 {
		return 0
	}
	pos = min(max(pos, 0), len(rows)-1)
	for d := range len(rows) {
		if i := pos + d; i < len(rows) && rows[i].selectable() {
			return i
		}
		if i := pos - d; i >= 0 && rows[i].selectable() {
			return i
		}
	}
	return 0
}

// syncPickers stores the selection of every picker again against the current
// rows. Call it whenever the rows change (detection, presets), so the fallback
// position of each picker follows the list.
func (m *Model) syncPickers() {
	rows := m.rows()
	for _, t := range m.tabs {
		for i := range t.panes {
			if p := &t.panes[i]; p.kind == kindPicker {
				p.selectRow(rows, resolveCursor(rows, *p))
			}
		}
	}
}

// lastCursor is the last selectable line, or 0 when there is none.
func lastCursor(list []pickRow) int {
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].selectable() {
			return i
		}
	}
	return 0
}

// rescan starts a new detection run and clears the launch errors shown in the
// pickers. Results from the run it replaces are dropped (see scan).
func (m Model) rescan() (Model, tea.Cmd) {
	m.scan++
	m.loading = true
	for _, tb := range m.tabs {
		for j := range tb.panes {
			tb.panes[j].err = ""
		}
	}
	return m, m.scanCmd()
}

// launch turns picker pane i of the active tab into the session or chat under
// its cursor. It does nothing while detection runs. On a missing agent's line
// it sets the notice instead of starting anything.
func (m *Model) launch(i int) tea.Cmd {
	if m.loading {
		return nil
	}
	list := m.rows()
	if len(list) == 0 {
		return nil
	}
	p := &m.cur().panes[i]
	if !m.pickerCursorVisible(*p) {
		m.notice = "the pane is too small to pick an agent · zoom it (" + m.prefixName() + " z)"
		return nil
	}
	r := list[resolveCursor(list, *p)]
	if !r.found() {
		m.notice = missingNotice(r.agent)
		return nil
	}
	return m.launchRow(m.active, i, r)
}

// missingNotice is the status line text for Enter on a missing agent. A
// binary that exists but cannot be used keeps its own reason from detection.
func missingNotice(a agents.Agent) string {
	reason := a.Reason
	if reason == "" || reason == agents.ReasonNotFound {
		return a.Name + " is not installed or not on PATH · bearcub doctor checks your setup"
	}
	return a.Name + ": " + reason + " · bearcub doctor checks your setup"
}

// launchRow starts line r in pane i of tab ti: a PTY session or a chat. A tab
// without a name takes the agent's name.
func (m *Model) launchRow(ti, i int, r pickRow) tea.Cmd {
	t := m.tabs[ti]
	p := &t.panes[i]
	if t.name == "" {
		t.name = r.agent.Name
	}
	m.nextSess++
	cols, rows := m.innerOf(t, p.id)
	dir := m.tabDir(t)
	spec := &launchSpec{kind: r.kind, agent: r.agent.Name, resume: r.resume, session: r.session, custom: r.agent.Custom}
	switch {
	case r.kind == rowACP:
		*p = pane{id: p.id, kind: kindChat, name: r.agent.Name, sess: m.nextSess, cols: cols, rows: rows, chat: newChatState(m.theme), starting: true, autoResume: m.resumeCfg.Enabled, dir: dir, launch: spec}
		p.chat.resize(cols)
		if r.session != "" {
			return chatResumeCmd(p.id, p.sess, r.path(), r.session, dir, m.startACP)
		}
		return chatStartCmd(p.id, p.sess, r.path(), dir, m.startACP)
	case r.kind == rowStream:
		*p = pane{id: p.id, kind: kindChat, name: r.agent.Name, sess: m.nextSess, cols: cols, rows: rows, chat: newChatState(m.theme), starting: true, autoResume: m.resumeCfg.Enabled, dir: dir, launch: spec}
		p.chat.resize(cols)
		l := claudeLaunch{path: r.path(), dir: dir, start: m.startClaude, continueLast: r.resume, resumeID: r.session}
		p.chat.claude = &l
		return claudeStartCmd(p.id, p.sess, l)
	case r.isPreset():
		// An API-key pane auto-resumes only with [resume] api_key_panes (apiKeyBlocked).
		*p = pane{id: p.id, kind: kindSession, name: r.agent.Name, sess: m.nextSess, cols: cols, rows: rows, starting: true, autoResume: m.resumeCfg.Enabled && m.resumeCfg.APIKeyPanes, preset: r.preset.Name, dir: dir, launch: spec}
		return m.presetLaunchCmd(p, r.path(), *r.preset, r.agent.Args, cols, rows)
	}
	*p = pane{id: p.id, kind: kindSession, name: r.agent.Name, sess: m.nextSess, cols: cols, rows: rows, starting: true, autoResume: m.resumeCfg.Enabled, dir: dir, launch: spec}
	// A user-defined agent's fixed args come first; the resume flags follow.
	args := slices.Clone(r.agent.Args)
	if r.resume {
		args = append(args, r.agent.ResumeArgs...)
	}
	return startArgsCmd(m.startPTY, p.id, p.sess, r.agent.Name, r.agent.Path, dir, args, cols, rows)
}

// handleStarted stores the new session, or puts the pane back to the picker
// with the error. A result for a launch that has moved on stops its child.
func (m Model) handleStarted(msg startedMsg) (tea.Model, tea.Cmd) {
	t, i := m.locate(msg.pane)
	if t == nil || t.panes[i].kind != kindSession || t.panes[i].sess != msg.sess || t.panes[i].session != nil {
		if msg.session != nil {
			// The user already left this launch. Do not leave the child running.
			cmd := m.retire(func() { msg.session.Stop(stopGrace) })
			return m, cmd
		}
		cmd := m.maybeFinish()
		return m, cmd
	}
	p := &t.panes[i]
	p.starting = false
	if msg.err != nil {
		text := "could not start " + msg.name + ": " + msg.err.Error()
		if msg.shown {
			text = msg.err.Error()
		}
		*p = pane{id: p.id, kind: kindPicker, err: text}
		cmd := m.maybeFinish()
		return m, cmd
	}
	p.session = msg.session
	p.session.Emulator().Resize(p.cols, p.rows)
	p.session.Emulator().SetScrollbackLimit(m.scrollback)
	if m.quitting {
		// Quit is waiting for this launch, or has finished without it. Either
		// way its child must be stopped.
		stop := m.retire(func() { msg.session.Stop(stopGrace) })
		return m, tea.Batch(stop, m.maybeFinish())
	}
	cmd := tea.Batch(nextEventCmd(p.id, p.sess, p.session), resizePTYCmd(p.session, p.cols, p.rows))
	return m, cmd
}

// toPicker turns pane i of the active tab back into a picker. Its child, if
// any, has already exited, so stopping it only releases the PTY or closes the
// ACP client.
func (m Model) toPicker(i int) (tea.Model, tea.Cmd) {
	p := &m.cur().panes[i]
	stop := p.release()
	*p = pane{id: p.id, kind: kindPicker}
	if stop == nil {
		return m, nil
	}
	return m, runCmd(stop)
}

// split divides the focused pane. The new pane is a picker and takes focus.
// It refuses when the result would leave a pane too small.
func (m Model) split(dir layout.Dir) (tea.Model, tea.Cmd) {
	t := m.cur()
	newID := m.nextPane + 1
	root, ok := layout.Split(t.root, t.focus, dir, newID)
	if !ok {
		return m, nil
	}
	if !layout.Fits(root, m.bounds()) {
		m.notice = "no room to split"
		return m, nil
	}
	m.nextPane = newID
	t.root = root
	t.panes = append(t.panes, pane{id: newID, kind: kindPicker})
	t.focus = newID
	cmd := m.syncSizes()
	return m, cmd
}

// move changes focus to the neighbor in direction d, if there is one.
func (m Model) move(d layout.Direction) (tea.Model, tea.Cmd) {
	t := m.cur()
	if id, ok := layout.Neighbor(t.root, m.bounds(), t.focus, d); ok {
		t.focus = id
	}
	cmd := m.syncSizes()
	return m, cmd
}

// closeFocused stops the focused pane's child and removes the pane. Focus
// goes to the pane before it in tree order, or the one after it. Closing the
// last pane turns it into a picker.
func (m Model) closeFocused() (tea.Model, tea.Cmd) {
	t := m.cur()
	i := t.index(t.focus)
	if i < 0 {
		return m, nil
	}
	p := t.panes[i]
	var stop tea.Cmd
	if f := p.release(); f != nil {
		stop = runCmd(f)
	}
	m.notifyLimit.Forget(p.id)

	ids := layout.Leaves(t.root)
	root, ok := layout.Remove(t.root, p.id)
	if !ok {
		// The only pane: it becomes a fresh picker.
		t.panes[i] = pane{id: p.id, kind: kindPicker}
		cmd := m.syncSizes()
		return m, tea.Batch(stop, cmd)
	}

	pos := 0
	for k, id := range ids {
		if id == p.id {
			pos = k
		}
	}
	if pos > 0 {
		t.focus = ids[pos-1]
	} else {
		t.focus = ids[pos+1]
	}
	t.root = root
	t.panes = append(t.panes[:i], t.panes[i+1:]...)
	cmd := m.syncSizes()
	return m, tea.Batch(stop, cmd)
}

// bounds is the area the panes of one tab tile: the screen minus the status
// line, the tab bar when there are two rows or more, and the sidebar column.
func (m Model) bounds() layout.Rect {
	w, h := m.size()
	return layout.Rect{W: w - m.sideCols(), H: max(0, h-1-tabRows(h))}
}

// size is the terminal size, or the fallback size before the first window
// size message.
func (m Model) size() (w, h int) {
	w, h = m.width, m.height
	if w <= 0 {
		w = defaultCols
	}
	if h <= 0 {
		h = defaultRows
	}
	return w, h
}

// innerOf is the size of pane id's content area in tab t. A zoomed pane gets
// the whole area; every other pane keeps its tiled size so unzooming restores it.
func (m Model) innerOf(t *tab, id int) (cols, rows int) {
	r := layout.Rects(t.root, m.bounds())[id]
	if t.zoom && id == t.focus {
		r = m.bounds()
	}
	return max(1, r.W-2), max(1, r.H-2)
}

// visibleRects is where each pane of the active tab is drawn, origin at the
// top of the pane area. Zoom shows only the focused pane.
func (m Model) visibleRects() map[int]layout.Rect {
	t := m.cur()
	if t.zoom {
		return layout.Zoomed(t.root, m.bounds(), t.focus)
	}
	return layout.Rects(t.root, m.bounds())
}

// syncSizes gives every pane of every tab whose inner size changed the new
// size: the emulator in place, and the PTY through a command. Call it after
// anything that changes the layout, the window size or the zoom.
func (m *Model) syncSizes() tea.Cmd {
	var cmds []tea.Cmd
	for _, t := range m.tabs {
		for i := range t.panes {
			p := &t.panes[i]
			cols, rows := m.innerOf(t, p.id)
			if p.chat != nil {
				p.chat.resize(cols)
			}
			if cols == p.cols && rows == p.rows {
				continue
			}
			p.cols, p.rows = cols, rows
			if p.running() {
				p.session.Emulator().Resize(cols, rows)
				m.spendAfterResize(p)
				cmds = append(cmds, resizePTYCmd(p.session, cols, rows))
			}
		}
	}
	return tea.Batch(cmds...)
}

// locate finds pane id in any tab. It returns the tab and the pane's position
// in it, or a nil tab.
func (m Model) locate(id int) (*tab, int) {
	for _, t := range m.tabs {
		if i := t.index(id); i >= 0 {
			return t, i
		}
	}
	return nil, -1
}

// sessionPane returns the pane in any tab that is running launch sess, or
// nil. Messages from an older launch of the same pane fail this check.
func (m Model) sessionPane(id, sess int) *pane {
	t, i := m.locate(id)
	if t == nil || t.panes[i].session == nil || t.panes[i].sess != sess {
		return nil
	}
	return &t.panes[i]
}

// clampCursor returns c if it is a found line. Otherwise it returns the first
// found line, or 0 when there is none.
func clampCursor(list []pickRow, c int) int {
	if c >= 0 && c < len(list) && list[c].selectable() {
		return c
	}
	for i, r := range list {
		if r.selectable() {
			return i
		}
	}
	return 0
}

// moveCursor returns the next selectable line in direction dir (-1 or +1)
// from from, or the clamped cursor if there is none. The divider is skipped.
func moveCursor(list []pickRow, from, dir int) int {
	c := clampCursor(list, from)
	for i := c + dir; i >= 0 && i < len(list); i += dir {
		if list[i].selectable() {
			return i
		}
	}
	return c
}

// View renders the current state.
func (m Model) View() string {
	return renderView(m)
}

// scanCmd captures the current scan number and runs detection off the
// update loop.
func (m Model) scanCmd() tea.Cmd {
	scan := m.scan
	d := m.detector
	return func() tea.Msg {
		return detectedMsg{scan: scan, agents: d.Detect(context.Background())}
	}
}
