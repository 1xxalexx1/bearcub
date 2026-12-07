//go:build unix

package ui

// The config manager pane (kindConfig). It shows the canonical store as a
// tree, the details and per-agent checkboxes of the selected node, and runs
// import, plan, apply, backups/restore and drift through the backend packages
// (canon, configwrite). All I/O is in tea.Cmd values; Update only changes the
// state. Rendering is in configview.go.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agentconfig"
	"github.com/1xxalexx1/bearcub/internal/canon"
	"github.com/1xxalexx1/bearcub/internal/configwrite"
	"github.com/1xxalexx1/bearcub/internal/layout"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// configEnv is the paths the pane works on. Tests point it at t.TempDir();
// the real program fills it from the user's home, the working directory and
// XDG_CONFIG_HOME.
type configEnv struct {
	Home      string // absolute home directory
	Project   string // absolute project directory (Claude's .mcp.json), may be empty
	CanonRoot string // canonical store, normally $XDG_CONFIG_HOME/bearcub
}

// Tree groups. The group ids of prompts, skills and MCP are the profile keys.
const (
	cfgGroupAgents  = "agents"
	cfgGroupPrompts = canon.KindPrompts
	cfgGroupSkills  = canon.KindSkills
	cfgGroupMCP     = canon.KindMCP
)

// cfgRowKind is what one tree line is.
type cfgRowKind int

const (
	cfgRowGroup cfgRowKind = iota
	cfgRowAgent
	cfgRowItem
	cfgRowInfo
)

// cfgRow is one visible line of the tree.
type cfgRow struct {
	kind  cfgRowKind
	group string // tree group the row belongs to
	name  string // agent name or item name
	text  string // label for groups and info lines
}

// cfgColumn is the column that has the keyboard.
type cfgColumn int

const (
	cfgColTree cfgColumn = iota
	cfgColDetails
)

// cfgMode is what the body shows besides the tree.
type cfgMode int

const (
	cfgModeTree cfgMode = iota
	cfgModeText         // scrollable text: plan, import report
	cfgModeBackups
)

// cfgConfirm is the open yes/no question, if any.
type cfgConfirm int

const (
	cfgConfirmNone cfgConfirm = iota
	cfgConfirmApply
	cfgConfirmRestore
	cfgConfirmProject // read the project files for an import (lists them first)
	cfgConfirmImport  // save the staged import
	cfgConfirmTrust   // trust one MCP server of unknown scope (its details are shown first)
)

// errNoStore is what plan and apply say before anything is imported.
var errNoStore = errors.New("no canonical store yet: press i to import from your agents")

// cfgBackup is one line of the backups list.
type cfgBackup struct {
	ts     string
	covers string
}

// configState is the pane state. The pointer lives in pane.cfg.
type configState struct {
	env configEnv

	loading  bool   // the first load has not come back yet
	busy     string // label of the running operation; "" when idle
	loadErr  string // why the store could not be read
	has      bool   // a canonical store with content exists
	store    canon.Store
	drift    map[string]bool
	driftErr map[string]string

	open   map[string]bool // expanded groups and agents
	rows   []cfgRow        // rebuilt by rebuild
	cursor int             // index into rows
	col    cfgColumn
	agent  int // checkbox cursor in the details column

	mode    cfgMode
	title   string
	text    []string // lines for cfgModeText; the plan for apply
	scroll  int
	backups []cfgBackup
	bcursor int

	// seen marks the wrapped rows of the text view that a page has shown
	// (textWindow). seenKey is the width, text and question they belong to.
	// A question over a text view is confirmed only when every row is marked.
	seen    []bool
	seenKey cfgSeenKey

	confirm  cfgConfirm
	question string
	scope    []string // agents the pending apply or plan covers
	fp       string   // fingerprint of the changes the question was asked for
	restore  string   // backup timestamp a restore asks about

	notice    string
	noticeErr bool
	lastTS    string // timestamp of the last apply, shown in details

	// The last import, kept so the warnings view can be rebuilt. verbose
	// lists every warning instead of grouped summaries (key v).
	imported cfgImported
	verbose  bool

	// An import that was read but is not saved yet. It is saved only when the
	// user answers y to the preview.
	staged cfgStaged

	// trust is the MCP server a pending trust question is about.
	trust string
}

// cfgStaged is an import built by canon.Build and waiting for confirmation.
type cfgStaged struct {
	store   canon.Store
	project bool // the project files were read for it
	ok      bool
}

// cfgImported is what an import produced: the store root and the store that
// was built, whose Warnings the report lists.
type cfgImported struct {
	root  string
	store canon.Store
	ok    bool
}

// newConfigState is the pane state before the first load. Groups start open,
// agents closed.
func newConfigState(env configEnv) *configState {
	return &configState{
		env:      env,
		loading:  true,
		busy:     "loading",
		drift:    map[string]bool{},
		driftErr: map[string]string{},
		open: map[string]bool{
			cfgGroupAgents:  true,
			cfgGroupPrompts: true,
			cfgGroupSkills:  true,
			cfgGroupMCP:     true,
		},
	}
}

func (c *configState) setNotice(s string, isErr bool) {
	c.notice, c.noticeErr = s, isErr
}

// rebuild recomputes the visible rows from the store and the open flags, and
// keeps the cursor in range.
func (c *configState) rebuild() {
	var rows []cfgRow
	rows = append(rows, cfgRow{kind: cfgRowGroup, group: cfgGroupAgents, text: "Agents"})
	if c.open[cfgGroupAgents] {
		for _, a := range configwrite.Agents {
			rows = append(rows, cfgRow{kind: cfgRowAgent, group: cfgGroupAgents, name: a, text: a})
			if c.open["agent:"+a] {
				rows = append(rows, c.agentInfo(a)...)
			}
		}
	}
	groups := []struct {
		id, label string
		names     []string
	}{
		{cfgGroupPrompts, "Prompts", sortedNames(c.store.Prompts)},
		{cfgGroupSkills, "Skills", sortedNames(c.store.Skills)},
		{cfgGroupMCP, "MCP", sortedNames(c.store.MCP)},
	}
	for _, g := range groups {
		rows = append(rows, cfgRow{kind: cfgRowGroup, group: g.id, text: fmt.Sprintf("%s (%d)", g.label, len(g.names))})
		if !c.open[g.id] {
			continue
		}
		for _, n := range g.names {
			rows = append(rows, cfgRow{kind: cfgRowItem, group: g.id, name: n, text: n})
		}
	}
	c.rows = rows
	c.cursor = max(0, min(c.cursor, len(rows)-1))
}

// agentInfo is the expanded part of an agent: what its profile resolves to.
func (c *configState) agentInfo(agent string) []cfgRow {
	if !c.has {
		return []cfgRow{{kind: cfgRowInfo, group: cfgGroupAgents, name: agent, text: "no store yet"}}
	}
	r, err := c.store.Resolve(agent)
	if err != nil {
		return []cfgRow{{kind: cfgRowInfo, group: cfgGroupAgents, name: agent, text: err.Error()}}
	}
	return []cfgRow{
		{kind: cfgRowInfo, group: cfgGroupAgents, name: agent, text: fmt.Sprintf("instructions: %d", len(r.PromptNames))},
		{kind: cfgRowInfo, group: cfgGroupAgents, name: agent, text: fmt.Sprintf("skills: %d", len(r.Skills))},
		{kind: cfgRowInfo, group: cfgGroupAgents, name: agent, text: fmt.Sprintf("mcp: %d", len(r.MCP))},
	}
}

// selected is the row under the cursor, if any.
func (c *configState) selected() (cfgRow, bool) {
	if c.cursor < 0 || c.cursor >= len(c.rows) {
		return cfgRow{}, false
	}
	return c.rows[c.cursor], true
}

// included reports whether agent's profile takes item name of group. An
// absent profile or key means nothing of that kind.
func (c *configState) included(agent, group, name string) bool {
	p, ok := c.store.Profiles[agent]
	if !ok {
		return false
	}
	var list []string
	switch group {
	case cfgGroupPrompts:
		list = p.Prompts
	case cfgGroupSkills:
		list = p.Skills
	case cfgGroupMCP:
		list = p.MCP
	}
	return list == nil || slices.Contains(list, name)
}

// scopeFor is the agents a plan or apply covers: the agent on the cursor, or
// every agent.
func (c *configState) scopeFor() []string {
	if r, ok := c.selected(); ok && r.kind == cfgRowAgent {
		return []string{r.name}
	}
	return append([]string(nil), configwrite.Agents...)
}

func sortedNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// cfgSnapshot is the store as read from disk, with drift per agent.
type cfgSnapshot struct {
	store    canon.Store
	has      bool
	drift    map[string]bool
	driftErr map[string]string
	err      error
}

// readConfigState reads the store and the drift of every agent. It does no
// writes. A missing store is not an error: it gives has=false.
func readConfigState(env configEnv) cfgSnapshot {
	s := cfgSnapshot{drift: map[string]bool{}, driftErr: map[string]string{}}
	if env.CanonRoot == "" {
		s.err = errors.New("no canonical store path")
		return s
	}
	st, err := canon.Load(env.CanonRoot)
	if err != nil {
		s.err = err
		return s
	}
	s.store = st
	s.has = !st.Empty()
	if !s.has {
		return s
	}
	for _, a := range configwrite.Agents {
		d, err := configwrite.Drift(a, st, env.Home, env.Project)
		if err != nil {
			s.driftErr[a] = err.Error()
			continue
		}
		s.drift[a] = d
	}
	return s
}

// --- messages -------------------------------------------------------------

// cfgStoreMsg reports a read, an import or a profile toggle. imported, when
// ok, is shown as the import report. The staged import uses op "stage" (the
// preview, not yet saved) and op "projects" (the project files found, listed
// before anything in them is read).
type cfgStoreMsg struct {
	pane     int
	op       string
	snap     cfgSnapshot
	notice   string
	imported cfgImported
	staged   cfgStaged
	projects []string
	err      error
}

// cfgPlanMsg is the result of a plan (purpose "plan") or of the plan that
// asks for an apply (purpose "apply").
type cfgPlanMsg struct {
	pane    int
	purpose string
	scope   []string
	changes []configwrite.Change
	err     error
}

// cfgApplyMsg reports an apply.
type cfgApplyMsg struct {
	pane    int
	ts      string
	changes int
	files   int
	err     error
}

// cfgBackupsMsg is the backups list.
type cfgBackupsMsg struct {
	pane int
	list []cfgBackup
	err  error
}

// cfgRestoreMsg reports a restore.
type cfgRestoreMsg struct {
	pane int
	ts   string
	err  error
}

// --- commands (all I/O) ---------------------------------------------------

func cfgLoadCmd(id int, env configEnv, op string) tea.Cmd {
	return func() tea.Msg {
		return cfgStoreMsg{pane: id, op: op, snap: readConfigState(env)}
	}
}

// cfgStageCmd reads the import without saving it. project adds the project
// directory's files; the pane asks for that first (cfgProjectCmd lists them).
func cfgStageCmd(id int, env configEnv, project bool) tea.Cmd {
	return func() tea.Msg {
		dir := ""
		if project {
			dir = env.Project
		}
		st, err := canon.Build(context.Background(), env.Home, dir, configwrite.Agents)
		return cfgStoreMsg{pane: id, op: "stage", staged: cfgStaged{store: st, project: project, ok: err == nil}, err: err}
	}
}

// cfgProjectCmd lists the project files an import with project files would
// read. It only checks that they exist (Lstat); nothing is read.
func cfgProjectCmd(id int, env configEnv) tea.Cmd {
	return func() tea.Msg {
		var found []string
		if env.Project != "" {
			for _, name := range []string{".mcp.json", "CLAUDE.md"} {
				p := filepath.Join(env.Project, name)
				if _, err := os.Lstat(p); err == nil {
					found = append(found, p)
				}
			}
		}
		return cfgStoreMsg{pane: id, op: "projects", projects: found}
	}
}

// cfgSaveImportCmd saves a staged import, with the backups an overwrite makes.
func cfgSaveImportCmd(id int, env configEnv, st canon.Store) tea.Cmd {
	return func() tea.Msg {
		backupDir, backed, err := st.SaveWithBackups(env.CanonRoot, canon.SaveOptions{})
		for _, rel := range backed {
			st.Warnings = append(st.Warnings, agentconfig.Warning{Kind: agentconfig.WarnNotice, Subject: rel,
				Message: "backed up " + rel + " to " + filepath.Join(backupDir, filepath.FromSlash(rel))})
		}
		msg := cfgStoreMsg{pane: id, op: "import", snap: readConfigState(env), err: err}
		if err == nil {
			msg.imported = cfgImported{root: env.CanonRoot, store: st, ok: true}
			msg.notice = importNotice(env.CanonRoot)
		}
		return msg
	}
}

// stagedLines is the preview shown before an import is saved: where it goes,
// what it read, every MCP server with its source, then the warnings.
func stagedLines(root string, st canon.Store, project, verbose bool) []string {
	out := []string{"Import to " + sanitize.ShortPath(root, noticePathMax) + " (nothing is written yet)", ""}
	if project {
		out = append(out, "project files included in this import", "")
	} else {
		out = append(out, "home files only", "")
	}
	out = append(out, canon.ImportPreview(st, configwrite.Agents)...)
	out = append(out, "")
	if len(st.Warnings) == 0 {
		return append(out, "No warnings.")
	}
	out = append(out, "Warnings:")
	for _, s := range agentconfig.Summarize(st.Warnings, agentconfig.SummaryOptions{Verbose: verbose, Hint: "press v to list all"}) {
		out = append(out, "  - "+s.Text)
	}
	return out
}

// importNotice is the status row after an import: the store root, shortened
// to keep its leaf.
func importNotice(root string) string {
	return "imported into " + sanitize.ShortPath(root, noticePathMax)
}

// importReport is the text shown after an import: counts per agent, then the
// warnings the import collected. Runs of similar warnings are grouped unless
// verbose is set (key v in the view).
func importReport(root string, st canon.Store, verbose bool) []string {
	out := []string{"Imported into " + sanitize.ShortPath(root, noticePathMax), ""}
	for _, a := range configwrite.Agents {
		p := st.Profiles[a]
		out = append(out, fmt.Sprintf("  %-7s %d instruction(s), %d skill(s), %d MCP server(s)",
			a, len(p.Prompts), len(p.Skills), len(p.MCP)))
	}
	out = append(out, "")
	if len(st.Warnings) == 0 {
		return append(out, "No warnings.")
	}
	out = append(out, "Warnings:")
	for _, s := range agentconfig.Summarize(st.Warnings, agentconfig.SummaryOptions{Verbose: verbose, Hint: "press v to list all"}) {
		out = append(out, "  - "+s.Text)
	}
	return out
}

func cfgToggleCmd(id int, env configEnv, agent, group, name string, include bool) tea.Cmd {
	return func() tea.Msg {
		err := canon.SetInProfile(env.CanonRoot, agent, group, name, include)
		verb := "off"
		if include {
			verb = "on"
		}
		return cfgStoreMsg{
			pane:   id,
			op:     "toggle",
			snap:   readConfigState(env),
			notice: fmt.Sprintf("%s: %s %s for %s", agent, group, name, verb),
			err:    err,
		}
	}
}

// cfgPlanCmd plans scope against the store as it is on disk now.
func cfgPlanCmd(id int, env configEnv, scope []string, purpose string) tea.Cmd {
	return func() tea.Msg {
		cs, err := planFromDisk(env, scope)
		return cfgPlanMsg{pane: id, purpose: purpose, scope: scope, changes: cs, err: err}
	}
}

func planFromDisk(env configEnv, scope []string) ([]configwrite.Change, error) {
	st, err := canon.Load(env.CanonRoot)
	if err != nil {
		return nil, err
	}
	if st.Empty() {
		return nil, errNoStore
	}
	return configwrite.PlanAgents(st, scope, env.Home, env.Project)
}

// cfgApplyCmd plans again and writes only if the plan is the one the user
// confirmed (same fingerprint of what would be written).
func cfgApplyCmd(id int, env configEnv, scope []string, fp string) tea.Cmd {
	return func() tea.Msg {
		cs, err := planFromDisk(env, scope)
		if err != nil {
			return cfgApplyMsg{pane: id, err: err}
		}
		act, conflicts, _ := configwrite.SplitChanges(cs)
		switch {
		case len(conflicts) > 0:
			return cfgApplyMsg{pane: id, err: fmt.Errorf("apply refused: %d conflict(s); resolve them first", len(conflicts))}
		case len(act) == 0:
			return cfgApplyMsg{pane: id, err: errors.New("nothing to apply")}
		case configwrite.Fingerprint(act) != fp:
			return cfgApplyMsg{pane: id, err: errors.New("the plan changed since you were asked; press a again")}
		}
		ts, err := configwrite.Apply(cs, configwrite.BackupRoot(env.CanonRoot))
		return cfgApplyMsg{pane: id, ts: ts, changes: len(act), files: configwrite.CountFiles(act), err: err}
	}
}

// cfgTrustCmd trusts one MCP server of unknown scope, after the user said y.
func cfgTrustCmd(id int, env configEnv, name string) tea.Cmd {
	return func() tea.Msg {
		_, err := canon.TrustMCP(env.CanonRoot, []string{name}, time.Now())
		return cfgStoreMsg{pane: id, op: "trust", snap: readConfigState(env),
			notice: "trusted " + name + ": written to the configs its profiles list", err: err}
	}
}

// trustLines is the review shown before a server is trusted: where it came
// from, its command, args, URL and env names (never values), and the warnings.
func trustLines(name string, m canon.MCPServer) []string {
	from := canon.OriginUnknown
	if m.Source != "" {
		from = sanitize.ShortPath(m.Source, noticePathMax)
	}
	out := []string{
		"Trust MCP server " + sanitize.Short(name, 64) + "?",
		"It was read from an agent config before scopes were recorded, so its origin is unknown.",
		"",
		fmt.Sprintf("transport: %s, from %s", sanitize.Short(m.Transport, 20), from),
	}
	if m.Command != "" {
		out = append(out, "command: "+sanitize.Short(m.Command, 200))
	}
	for _, a := range m.Args {
		out = append(out, "arg: "+sanitize.Short(a, 200))
	}
	if m.URL != "" {
		out = append(out, "url: "+sanitize.Short(m.URL, 200))
	}
	env := "none"
	if len(m.EnvKeys) > 0 {
		env = strings.Join(m.EnvKeys, ", ")
	}
	out = append(out, "env names: "+env, "")
	for _, note := range m.Notes() {
		if strings.HasPrefix(note, "scope unknown") {
			continue
		}
		out = append(out, "warning: "+sanitize.Short(note, 200))
	}
	if m.Redacted {
		out = append(out, "note: secret-looking args were redacted at import; the server is not written back")
	}
	return out
}

func cfgBackupsCmd(id int, env configEnv) tea.Cmd {
	return func() tea.Msg {
		root := configwrite.BackupRoot(env.CanonRoot)
		list, err := configwrite.ListBackups(root)
		msg := cfgBackupsMsg{pane: id, err: err}
		for _, ts := range list {
			msg.list = append(msg.list, cfgBackup{ts: ts, covers: strings.Join(configwrite.BackupAgents(filepath.Join(root, ts)), ", ")})
		}
		return msg
	}
}

func cfgRestoreCmd(id int, env configEnv, ts string) tea.Cmd {
	return func() tea.Msg {
		err := configwrite.Restore(configwrite.BackupRoot(env.CanonRoot), ts)
		return cfgRestoreMsg{pane: id, ts: ts, err: err}
	}
}

// --- pane -----------------------------------------------------------------

// cfgPane returns the config state of pane id, or nil when the pane is gone
// or is not a config pane. Results for such panes are dropped.
func (m Model) cfgPane(id int) *configState {
	t, i := m.locate(id)
	if t == nil || t.panes[i].kind != kindConfig {
		return nil
	}
	return t.panes[i].cfg
}

// openConfig turns the focused pane into the config manager. A picker is
// used as it is; any other pane is split first, so no running child is
// replaced.
func (m Model) openConfig() (Model, tea.Cmd) {
	t := m.cur()
	i := t.index(t.focus)
	if i < 0 {
		return m, nil
	}
	var splitCmd tea.Cmd
	if t.panes[i].kind != kindPicker {
		before := m.nextPane
		next, cmd := m.split(layout.Vertical)
		m = next.(Model)
		splitCmd = cmd
		if m.nextPane == before {
			return m, splitCmd
		}
		t = m.cur()
		i = t.index(t.focus)
	}
	id := t.panes[i].id
	env := m.cfgEnv
	t.panes[i] = pane{id: id, kind: kindConfig, cfg: newConfigState(env)}
	return m, tea.Batch(splitCmd, cfgLoadCmd(id, env, "load"))
}

// handleConfigStore applies a read, an import or a toggle.
func (m Model) handleConfigStore(msg cfgStoreMsg) (tea.Model, tea.Cmd) {
	c := m.cfgPane(msg.pane)
	if c == nil {
		return m, nil
	}
	c.busy = ""
	switch msg.op {
	case "projects":
		return m.handleConfigProjects(c, msg)
	case "stage":
		return m.handleConfigStage(c, msg)
	}
	c.loading = false
	c.store, c.has, c.drift, c.driftErr = msg.snap.store, msg.snap.has, msg.snap.drift, msg.snap.driftErr
	c.loadErr = ""
	if msg.snap.err != nil {
		c.loadErr = msg.snap.err.Error()
	}
	c.rebuild()
	unknown := c.store.UnknownScopes()
	switch {
	case msg.err != nil:
		c.setNotice(msg.err.Error(), true)
	case c.loadErr != "":
		c.setNotice("could not read the store: "+c.loadErr, true)
	case msg.notice != "":
		c.setNotice(msg.notice, false)
	case msg.op == "load" && len(unknown) > 0:
		// Shown once, when the pane opens: the list is in the MCP group.
		c.setNotice(fmt.Sprintf("%d MCP server(s) not trusted yet (the store predates scopes): open MCP, select one, press t to review it", len(unknown)), false)
	}
	if msg.imported.ok {
		c.imported = msg.imported
		c.mode, c.title, c.scroll = cfgModeText, "import", 0
		c.text = importReport(c.imported.root, c.imported.store, c.verbose)
	}
	return m, nil
}

// handleConfigProjects lists the project files the import would read and asks
// before reading any of them.
func (m Model) handleConfigProjects(c *configState, msg cfgStoreMsg) (tea.Model, tea.Cmd) {
	if len(msg.projects) == 0 {
		c.setNotice("no .mcp.json or CLAUDE.md in the project directory", false)
		return m, nil
	}
	c.mode, c.title, c.scroll = cfgModeText, "project files", 0
	c.text = append([]string{
		"These project files would be read for the import.",
		"Their MCP servers stay project-scoped: they are never written to a global config.",
		"",
	}, msg.projects...)
	c.confirm = cfgConfirmProject
	c.question = "Read these project files? [y/N]"
	return m, nil
}

// handleConfigStage shows the import preview and asks before it is saved.
func (m Model) handleConfigStage(c *configState, msg cfgStoreMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil || !msg.staged.ok {
		c.staged = cfgStaged{}
		c.setNotice("import failed: "+errText(msg.err), true)
		return m, nil
	}
	c.staged = msg.staged
	c.mode, c.title, c.scroll = cfgModeText, "import preview", 0
	c.text = stagedLines(c.env.CanonRoot, msg.staged.store, msg.staged.project, c.verbose)
	c.confirm = cfgConfirmImport
	c.question = "Save this import? [y/N]"
	c.setNotice("review what would be saved: y saves, n cancels", false)
	return m, nil
}

func errText(err error) string {
	if err == nil {
		return "unknown error"
	}
	return err.Error()
}

func (m Model) handleConfigPlan(msg cfgPlanMsg) (tea.Model, tea.Cmd) {
	c := m.cfgPane(msg.pane)
	if c == nil {
		return m, nil
	}
	c.busy = ""
	if msg.err != nil {
		c.setNotice(msg.err.Error(), true)
		return m, nil
	}
	act, conflicts, notes := configwrite.SplitChanges(msg.changes)
	c.mode, c.title, c.text, c.scroll = cfgModeText, "plan", planLines(msg.changes, msg.scope), 0
	if msg.purpose == "plan" {
		if len(act) == 0 && len(conflicts) == 0 {
			c.setNotice("no changes", false)
		} else {
			c.setNotice(fmt.Sprintf("%d change(s) to %d file(s), %d conflict(s), %d note(s)",
				len(act), configwrite.CountFiles(act), len(conflicts), len(notes)), len(conflicts) > 0)
		}
		return m, nil
	}
	switch {
	case len(conflicts) > 0:
		c.setNotice(fmt.Sprintf("apply refused: %d conflict(s)", len(conflicts)), true)
	case len(act) == 0:
		c.setNotice("no changes to apply", false)
	default:
		c.confirm = cfgConfirmApply
		c.scope = msg.scope
		c.fp = configwrite.Fingerprint(act)
		c.question = fmt.Sprintf("Apply %d changes to %d files? backups go to %s [y/N]",
			len(act), configwrite.CountFiles(act), configwrite.BackupRoot(c.env.CanonRoot))
	}
	return m, nil
}

func (m Model) handleConfigApply(msg cfgApplyMsg) (tea.Model, tea.Cmd) {
	c := m.cfgPane(msg.pane)
	if c == nil {
		return m, nil
	}
	c.busy = ""
	if msg.err != nil {
		c.setNotice(msg.err.Error(), true)
		return m, nil
	}
	c.lastTS = msg.ts
	c.mode = cfgModeTree
	c.setNotice(fmt.Sprintf("applied %d change(s) to %d file(s); backup %s (restore with u)", msg.changes, msg.files, msg.ts), false)
	c.busy = "refreshing"
	return m, cfgLoadCmd(msg.pane, c.env, "refresh")
}

func (m Model) handleConfigBackups(msg cfgBackupsMsg) (tea.Model, tea.Cmd) {
	c := m.cfgPane(msg.pane)
	if c == nil {
		return m, nil
	}
	c.busy = ""
	if msg.err != nil {
		c.setNotice("backups: "+msg.err.Error(), true)
		return m, nil
	}
	if len(msg.list) == 0 {
		c.setNotice("no backups yet", false)
		return m, nil
	}
	c.backups = msg.list
	c.bcursor = len(msg.list) - 1
	c.mode = cfgModeBackups
	return m, nil
}

func (m Model) handleConfigRestore(msg cfgRestoreMsg) (tea.Model, tea.Cmd) {
	c := m.cfgPane(msg.pane)
	if c == nil {
		return m, nil
	}
	c.busy = ""
	if msg.err != nil {
		c.setNotice("restore failed: "+msg.err.Error(), true)
		return m, nil
	}
	c.mode = cfgModeTree
	c.setNotice("restored backup "+msg.ts, false)
	c.busy = "refreshing"
	return m, cfgLoadCmd(msg.pane, c.env, "refresh")
}

// configKey handles a key on the config pane at index i of the active tab.
func (m Model) configKey(i int, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	t := m.cur()
	c := t.panes[i].cfg
	if c == nil {
		return m, nil
	}
	key := msg.String()
	if c.confirm != cfgConfirmNone {
		id := t.panes[i].id
		switch key {
		case "y":
			iw, ih := m.configSize(id)
			if !cfgQuestionFits(m.theme, c, iw, ih) {
				// Refused: the question is not all on screen with a text row.
				// The app's status row says so too, for a frame too short to draw
				// the pane's body. The note is short so it fits 40 cells with the
				// help hint.
				c.setNotice(cfgTooSmall+"; y did not confirm", true)
				m.notice = "pane too small"
				return m, nil
			}
			// A question over a text view is confirmed only after y has paged
			// through every wrapped row. While rows are unmarked, y moves to
			// the first unmarked row (one page) and marks that page.
			if c.mode == cfgModeText {
				page := configTextPage(m.theme, c, iw, ih)
				if w := c.textWindow(m.theme, iw, page, true); w.unseen > 0 {
					c.scrollTo(w.first, page, w.total)
					c.textWindow(m.theme, iw, page, true)
					return m, nil
				}
			}
			return m.configConfirmed(i)
		case "n", "esc":
			c.confirm = cfgConfirmNone
			c.staged = cfgStaged{}
			c.trust = ""
			if c.title == "trust" {
				c.mode = cfgModeTree
			}
			c.setNotice("aborted; nothing written", false)
			return m, nil
		}
		if c.mode == cfgModeText {
			page, total := m.configTextView(id, c)
			c.scrollBy(key, page, total)
		}
		return m, nil
	}
	switch c.mode {
	case cfgModeText:
		switch key {
		case "esc":
			c.mode = cfgModeTree
			return m, nil
		case "p", "P", "a", "u", "r", "i", "x", "t":
			// Work keys leave the text view and act on the tree.
			c.mode = cfgModeTree
		case "v":
			// The import report toggles between grouped and full warnings.
			if c.title == "import" {
				c.verbose = !c.verbose
				c.text = importReport(c.imported.root, c.imported.store, c.verbose)
				c.scroll = 0
				if c.verbose {
					c.setNotice("warnings: listing every one", false)
				} else {
					c.setNotice("warnings: grouped", false)
				}
			}
			return m, nil
		default:
			page, total := m.configTextView(t.panes[i].id, c)
			c.scrollBy(key, page, total)
			return m, nil
		}
	case cfgModeBackups:
		return m.configBackupsKey(i, key)
	}
	return m.configTreeKey(i, key)
}

// scrollBy moves the text scroll for the keys j/k, pgup/pgdown, g/G and
// home/end (home is g, end is G). The scroll counts wrapped rows: page is how
// many fit, total how many there are.
func (c *configState) scrollBy(key string, page, total int) {
	step := max(1, page-1)
	switch key {
	case "j", "down":
		c.scroll++
	case "k", "up":
		c.scroll--
	case "pgdown":
		c.scroll += step
	case "pgup":
		c.scroll -= step
	case "g", "home":
		c.scroll = 0
	case "G", "end":
		c.scroll = total
	}
	c.scrollTo(c.scroll, page, total)
}

// scrollTo sets the scroll to row, clamped so the last page stays full.
func (c *configState) scrollTo(row, page, total int) {
	c.scroll = max(0, min(row, total-page))
}

// configSize is the body size (iw x ih) of the config pane id at the live
// size. It is 1x1 when the pane is not visible.
func (m Model) configSize(id int) (iw, ih int) {
	if r, ok := m.visibleRects()[id]; ok {
		return max(1, r.W-2), max(1, r.H-2)
	}
	return 1, 1
}

// configTextView is the text view's page size and its total wrapped rows, at
// the size the pane has now. Keys and rendering use the same numbers.
func (m Model) configTextView(id int, c *configState) (page, total int) {
	iw, ih := m.configSize(id)
	return configTextPage(m.theme, c, iw, ih), len(textRows(m.theme, c.text, iw))
}

// configConfirmed runs the question the user said yes to.
func (m Model) configConfirmed(i int) (tea.Model, tea.Cmd) {
	c := m.cur().panes[i].cfg
	id := m.cur().panes[i].id
	switch {
	case c.confirm == cfgConfirmImport:
		st := c.staged.store
		c.staged = cfgStaged{}
		c.confirm = cfgConfirmNone
		c.busy = "saving import"
		return m, cfgSaveImportCmd(id, c.env, st)
	case c.confirm == cfgConfirmProject:
		c.confirm = cfgConfirmNone
		c.busy = "reading project files"
		return m, cfgStageCmd(id, c.env, true)
	case c.confirm == cfgConfirmTrust:
		name := c.trust
		c.trust = ""
		c.confirm = cfgConfirmNone
		c.mode = cfgModeTree
		c.busy = "trusting"
		return m, cfgTrustCmd(id, c.env, name)
	case c.restore != "":
		ts := c.restore
		c.restore = ""
		c.confirm = cfgConfirmNone
		c.busy = "restoring"
		return m, cfgRestoreCmd(id, c.env, ts)
	default:
		c.confirm = cfgConfirmNone
		c.busy = "applying"
		return m, cfgApplyCmd(id, c.env, c.scope, c.fp)
	}
}

func (m Model) configBackupsKey(i int, key string) (tea.Model, tea.Cmd) {
	c := m.cur().panes[i].cfg
	switch key {
	case "esc":
		c.mode = cfgModeTree
	case "up", "k":
		c.bcursor = max(0, c.bcursor-1)
	case "down", "j":
		c.bcursor = min(len(c.backups)-1, c.bcursor+1)
	case "enter":
		if c.bcursor < 0 || c.bcursor >= len(c.backups) {
			return m, nil
		}
		b := c.backups[c.bcursor]
		c.restore = b.ts
		c.confirm = cfgConfirmRestore
		c.question = fmt.Sprintf("Restore backup %s (%s)? Files it saved are overwritten with their original bytes. [y/N]", b.ts, b.covers)
	}
	return m, nil
}

func (m Model) configTreeKey(i int, key string) (tea.Model, tea.Cmd) {
	t := m.cur()
	p := &t.panes[i]
	c := p.cfg
	id := p.id
	sel, hasSel := c.selected()

	switch key {
	case "esc":
		return m.toPicker(i)
	case "tab":
		if c.col == cfgColTree {
			c.col = cfgColDetails
		} else {
			c.col = cfgColTree
		}
		return m, nil
	case "up", "k":
		if c.col == cfgColTree {
			c.cursor = max(0, c.cursor-1)
		} else {
			c.agent = max(0, c.agent-1)
		}
		return m, nil
	case "down", "j":
		if c.col == cfgColTree {
			c.cursor = min(len(c.rows)-1, c.cursor+1)
		} else {
			c.agent = min(len(configwrite.Agents)-1, c.agent+1)
		}
		return m, nil
	case "enter", " ", "space":
		if !hasSel {
			return m, nil
		}
		switch {
		case sel.kind == cfgRowItem && key == "enter":
			c.col = cfgColDetails
		case sel.kind == cfgRowGroup:
			c.open[sel.group] = !c.open[sel.group]
			c.rebuild()
		case sel.kind == cfgRowAgent:
			c.open["agent:"+sel.name] = !c.open["agent:"+sel.name]
			c.rebuild()
		}
		return m, nil
	}

	// Everything below starts work, so it waits for the running operation.
	switch key {
	case "i", "P", "p", "a", "u", "r", "x", "t":
	default:
		return m, nil
	}
	if c.busy != "" {
		c.setNotice("busy: "+c.busy, false)
		return m, nil
	}
	switch key {
	case "i":
		if c.has {
			c.setNotice("a store exists; to replace it run bearcub config import --force in a terminal", false)
			return m, nil
		}
		c.busy = "reading home files"
		return m, cfgStageCmd(id, c.env, false)
	case "P":
		if c.has {
			c.setNotice("a store exists; to replace it run bearcub config import --force in a terminal", false)
			return m, nil
		}
		c.busy = "listing project files"
		return m, cfgProjectCmd(id, c.env)
	case "t":
		if !hasSel || sel.kind != cfgRowItem || sel.group != cfgGroupMCP {
			c.setNotice("t reviews an MCP server and trusts it when it is of unknown scope", false)
			return m, nil
		}
		if c.loadErr != "" || !c.has {
			c.setNotice(errNoStore.Error(), true)
			return m, nil
		}
		srv := c.store.MCP[sel.name]
		if !srv.IsUnknown() {
			c.setNotice(sel.name+": scope is "+mcpScopeLabel(srv)+"; nothing to trust", false)
			return m, nil
		}
		c.trust = sel.name
		c.mode, c.title, c.scroll = cfgModeText, "trust", 0
		c.text = trustLines(sel.name, srv)
		c.confirm = cfgConfirmTrust
		c.question = "Trust " + sanitize.Short(sel.name, 64) + "? It becomes user-scoped. [y/N]"
		c.setNotice("review the server: y trusts it, n cancels", false)
		return m, nil
	case "r":
		c.busy = "refreshing"
		return m, cfgLoadCmd(id, c.env, "refresh")
	case "u":
		c.busy = "listing backups"
		return m, cfgBackupsCmd(id, c.env)
	case "x":
		if c.col != cfgColDetails {
			c.setNotice("tab to the details column, then x toggles the agent under the cursor", false)
			return m, nil
		}
		if !hasSel || sel.kind != cfgRowItem {
			c.setNotice("x works on a prompt, skill or MCP server", false)
			return m, nil
		}
		if c.loadErr != "" || !c.has {
			c.setNotice(errNoStore.Error(), true)
			return m, nil
		}
		agent := configwrite.Agents[c.agent]
		include := !c.included(agent, sel.group, sel.name)
		c.busy = "saving"
		return m, cfgToggleCmd(id, c.env, agent, sel.group, sel.name, include)
	case "p", "a":
		if c.loadErr != "" || !c.has {
			c.setNotice(errNoStore.Error(), true)
			return m, nil
		}
		purpose := "plan"
		if key == "a" {
			purpose = "apply"
		}
		c.busy = "planning"
		c.scope = c.scopeFor()
		return m, cfgPlanCmd(id, c.env, c.scope, purpose)
	}
	return m, nil
}

// planLines is the plan as text: a summary, then per change a header line and
// its diff. Diffs come from configwrite.Diff, which already masks env values.
func planLines(cs []configwrite.Change, scope []string) []string {
	act, conflicts, notes := configwrite.SplitChanges(cs)
	out := []string{fmt.Sprintf("plan for %s: %d change(s) to %d file(s), %d conflict(s), %d note(s)",
		strings.Join(scope, ", "), len(act), configwrite.CountFiles(act), len(conflicts), len(notes))}
	if len(cs) == 0 {
		return append(out, "", "No changes.")
	}
	for _, c := range cs {
		out = append(out, "")
		switch c.Kind {
		case configwrite.KindUnsupported:
			out = append(out, fmt.Sprintf("[%s] note: %s", c.Agent, c.Reason))
			continue
		case configwrite.KindConflict:
			out = append(out, fmt.Sprintf("[%s] conflict: %s", c.Agent, c.Path))
		default:
			head := fmt.Sprintf("[%s] %s %s", c.Agent, c.Kind, c.Path)
			if c.Owned != "" {
				head += " (" + c.Owned + ")"
			}
			out = append(out, head)
		}
		if d := strings.TrimRight(configwrite.Diff(c), "\n"); d != "" {
			out = append(out, strings.Split(d, "\n")...)
		}
	}
	return out
}
