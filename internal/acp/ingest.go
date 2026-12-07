//go:build unix

package acp

import (
	"encoding/json"
	"path/filepath"

	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// retryFieldMax caps the category and the detail of a retry notice, in runes.
const retryFieldMax = 40

// parseRetrying reads a session/retrying notice. It needs a sessionId, so a
// notice that cannot be matched to a session is dropped. The category and the
// detail are sanitized here the same way: masked, cut, and masked again, as
// limit lines are, so a token cut at the cap is not shown in part.
func parseRetrying(params json.RawMessage) (Retrying, bool) {
	var p struct {
		SessionID string `json:"sessionId"`
		Category  string `json:"category"`
		Detail    string `json:"detail"`
	}
	if json.Unmarshal(params, &p) != nil || p.SessionID == "" {
		return Retrying{}, false
	}
	return Retrying{
		SessionID: p.SessionID,
		Category:  retryField(p.Category),
		Detail:    retryField(p.Detail),
	}, true
}

// retryField is one retry notice field made safe for display: chrome-sanitized,
// masked, cut, and masked again (a cut can leave a token half shown, and the
// second mask catches the cut form too).
func retryField(s string) string {
	s = sanitize.Redact(sanitize.Short(sanitize.Redact(sanitize.Chrome(s)), retryFieldMax))
	return sanitize.Short(s, retryFieldMax)
}

// Ingestion: every agent-supplied string that bearcub shows in chrome (titles,
// names, mode and command names, plan rows, tool titles, permission option
// names) passes through sanitize.Chrome here, once, where it leaves the wire.
// IDs are never changed: they are sent back to the agent as they came.

// cleanAgentInfo sanitizes the display fields of agentInfo.
func cleanAgentInfo(i AgentInfo) AgentInfo {
	i.Name = sanitize.Chrome(i.Name)
	i.Title = sanitize.Chrome(i.Title)
	i.Version = sanitize.Chrome(i.Version)
	return i
}

// cleanModes sanitizes the mode names of a session's modes.
func cleanModes(m *SessionModes) {
	if m == nil {
		return
	}
	m.CurrentModeID = sanitize.Chrome(m.CurrentModeID)
	for i := range m.AvailableModes {
		m.AvailableModes[i].Name = sanitize.Chrome(m.AvailableModes[i].Name)
		m.AvailableModes[i].Description = sanitize.Chrome(m.AvailableModes[i].Description)
	}
}

// cleanSessions sanitizes session titles and keeps only the sessions whose
// cwd is the requested one. A session that reports no cwd is kept. Paths are
// compared with symlinks resolved, because an agent may report the resolved
// directory for a tab opened through a symlink.
func cleanSessions(list []SessionInfo, cwd string) []SessionInfo {
	want := canonPath(cwd)
	out := list[:0]
	for _, s := range list {
		if s.Cwd != "" && canonPath(s.Cwd) != want {
			continue
		}
		s.Title = sanitize.Chrome(s.Title)
		out = append(out, s)
	}
	return out
}

// canonPath is p cleaned, with symlinks resolved. It falls back to the cleaned
// path alone when p cannot be resolved (for example, it does not exist).
func canonPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(r)
	}
	return filepath.Clean(p)
}

// permissionTitleMax caps the title of a tool call inside a permission
// request, in runes. The permission box wraps and caps what it shows itself,
// so the title is kept long enough to show in full.
const permissionTitleMax = 4096

// cleanToolCall sanitizes the display fields of a tool call in place. The
// title is cut to the chrome cap (sanitize.MaxShort).
func cleanToolCall(tc *ToolCall) {
	if tc == nil {
		return
	}
	tc.Title = sanitize.Chrome(tc.Title)
	tc.Kind = sanitize.Chrome(tc.Kind)
	tc.Status = sanitize.Chrome(tc.Status)
}

// cleanPermissionToolCall is cleanToolCall for the tool call of a permission
// request: the title keeps up to permissionTitleMax runes, and escapes, C0/C1
// and bidi controls are removed the same way.
func cleanPermissionToolCall(tc *ToolCall) {
	if tc == nil {
		return
	}
	tc.Title = sanitize.Short(tc.Title, permissionTitleMax)
	tc.Kind = sanitize.Chrome(tc.Kind)
	tc.Status = sanitize.Chrome(tc.Status)
}

// cleanPlan sanitizes plan rows.
func cleanPlan(entries []PlanEntry) {
	for i := range entries {
		entries[i].Content = sanitize.Chrome(entries[i].Content)
		entries[i].Priority = sanitize.Chrome(entries[i].Priority)
		entries[i].Status = sanitize.Chrome(entries[i].Status)
	}
}

// cleanCommands sanitizes the names and descriptions of slash commands.
func cleanCommands(cmds []AvailableCommand) {
	for i := range cmds {
		cmds[i].Name = sanitize.Chrome(cmds[i].Name)
		cmds[i].Description = sanitize.Chrome(cmds[i].Description)
	}
}

// cleanOptions sanitizes the names of permission options (IDs and kinds are kept).
func cleanOptions(opts []PermissionOption) {
	for i := range opts {
		opts[i].Name = sanitize.Chrome(opts[i].Name)
	}
}
