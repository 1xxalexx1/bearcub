//go:build unix

package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/chat"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
	"github.com/1xxalexx1/bearcub/internal/textdiff"
)

// permCapLines is how many lines of what is being approved the permission box
// shows before it says how many more there are. v shows all of them.
const permCapLines = 6

// permBear is the fixed line under the options: what approving does. The
// options' names are the agent's; this line is bearcub's.
const permBear = "approving lets the agent run the above"

// permissionLines is the box that replaces the input while the agent waits for
// an answer: what is being approved (capped at permCapLines), the options and
// the keys. Keys 1-9 pick an option, v shows the whole request. maxH bounds it.
func permissionLines(th Theme, md *mdCache, req acp.PermissionRequest, width, maxH int) []string {
	return permissionBox(th, md, req, width, maxH, false, 0)
}

// permissionScrollLines is the box with the whole request shown, from line
// scroll on (v opened it). The options stay at the bottom.
func permissionScrollLines(th Theme, md *mdCache, req acp.PermissionRequest, width, maxH, scroll int) []string {
	return permissionBox(th, md, req, width, maxH, true, scroll)
}

// permInputCap is how many bytes of a request's raw input are wrapped: the first
// bytes of its compact JSON or command, and a count of the rest.
const permInputCap = 64 << 10

func permissionBox(th Theme, md *mdCache, req acp.PermissionRequest, width, maxH int, full bool, scroll int) []string {
	inner := max(1, width-6) // box width less the border and the padding
	var opts []string
	for k, o := range req.Options {
		opts = append(opts, fmt.Sprintf("%d  %s", k+1, o.Name))
	}
	// The lines the box takes besides the request text: the two borders, the
	// head, the options, the bearcub line and the key hint.
	budget := max(0, maxH-(len(opts)+5))
	body := md.permBody(th, req, inner, full)
	hint := "1-9 choose · esc cancel"
	var shown []string
	if full {
		budget = max(1, budget)
		off := min(max(0, scroll), max(0, len(body)-budget))
		end := min(off+budget, len(body))
		shown = body[off:end]
		hint = fmt.Sprintf("lines %d-%d of %d · up/down scroll · v collapse", off+min(1, end-off), end, len(body))
	} else {
		limit := max(1, min(permCapLines, budget))
		shown = body
		if len(body) > limit {
			keep := limit - 1
			shown = append(append([]string{}, body[:keep]...),
				th.Dim.Render(fmt.Sprintf("… (%d more lines, press v to view all)", len(body)-keep)))
		}
	}

	content := []string{th.Perm.Render("Permission request")}
	content = append(content, shown...)
	content = append(content, opts...)
	content = append(content, permBear, th.Dim.Render(hint))
	lines := strings.Split(th.PermBox.Width(max(1, width-4)).Render(strings.Join(content, "\n")), "\n")
	if len(lines) > maxH {
		lines = lines[:maxH]
	}
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], width, "")
	}
	return lines
}

// permRequestLines is what a permission request asks to approve, as plain
// lines wrapped to width: the tool kind, the title, the input and the content.
// Every agent string is sanitized here. A diff is summarized; with full it is
// shown as hunks too.
func permRequestLines(th Theme, req acp.PermissionRequest, width int, full bool) []string {
	tc := req.ToolCall
	var out []string
	if k := sanitize.Chrome(tc.Kind); k != "" {
		out = append(out, "kind: "+k)
	}
	title := strings.TrimSpace(sanitize.Text(tc.Title))
	if title == "" {
		title = "tool call"
	}
	out = append(out, wrapText(title, width)...)
	if in := permRawInput(tc.RawInput); in != "" {
		// A command is hard-wrapped: a long word would otherwise leave its label alone on a line.
		out = append(out, strings.Split(ansi.Hardwrap(stripC1(in), width, true), "\n")...)
	}
	for _, c := range tc.Content {
		switch c.Type {
		case "content":
			if t := strings.TrimSpace(sanitize.Text(c.Text)); t != "" {
				out = append(out, wrapText(t, width)...)
			}
		case "diff":
			out = append(out, wrapText(diffSummary(c.Path, c.OldText, c.NewText), width)...)
			if full {
				out = append(out, diffBlock(th, []chat.Diff{{Path: c.Path, Old: c.OldText, New: c.NewText}}, width, true)...)
			}
		}
	}
	return out
}

// permRawInput is the raw input of a tool call as one text: the "command" field
// when the input has one, otherwise the input as compact JSON. "" when there is none.
func permRawInput(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil {
		if cmd, ok := obj["command"].(string); ok && strings.TrimSpace(cmd) != "" {
			return "command: " + sanitize.Text(capBytes(cmd, permInputCap))
		}
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return "input: " + sanitize.Text(capBytes(string(raw), permInputCap))
	}
	return "input: " + sanitize.Text(capBytes(buf.String(), permInputCap))
}

// capBytes keeps the first limit bytes of s, cut on a rune boundary, and says
// how many bytes it left out.
func capBytes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return fmt.Sprintf("%s… (%d more bytes)", s[:cut], len(s)-cut)
}

// diffSummary is one line for a diff in a permission request: its path and the
// number of lines added and removed.
func diffSummary(path, oldText, newText string) string {
	s := "diff " + sanitize.Text(path)
	o, n := textdiff.Split(sanitize.Text(oldText)), textdiff.Split(sanitize.Text(newText))
	if len(o)*len(n) > diffCellCap {
		return fmt.Sprintf("%s (%d -> %d lines)", s, len(o), len(n))
	}
	add, del := 0, 0
	for _, h := range textdiff.Hunks(o, n, 0) {
		for _, l := range h.Lines {
			switch l.Kind {
			case '+':
				add++
			case '-':
				del++
			}
		}
	}
	return fmt.Sprintf("%s (+%d -%d)", s, add, del)
}

// permBodyCache keeps the lines of the request a permission box shows, so a
// redraw (a spinner tick, say) does not build them again. builds counts the
// builds; the tests read it.
type permBodyCache struct {
	opts   []acp.PermissionOption // the request the lines belong to; see permBody
	width  int
	theme  string
	full   bool
	lines  []string
	builds int
}

// permBody is permRequestLines for req, from the cache when it is the request
// last built at this width, theme and full. admitPermission gives every admitted
// request its own Options slice, so the first element's address tells requests
// apart; the cache holds the slice, so that address cannot be reused by another.
func (m *mdCache) permBody(th Theme, req acp.PermissionRequest, width int, full bool) []string {
	if m == nil {
		return permRequestLines(th, req, width, full)
	}
	c := &m.perm
	if len(req.Options) > 0 && len(c.opts) > 0 && &c.opts[0] == &req.Options[0] &&
		c.width == width && c.theme == th.Name && c.full == full {
		return c.lines
	}
	c.opts, c.width, c.theme, c.full = req.Options, width, th.Name, full
	c.lines = permRequestLines(th, req, width, full)
	c.builds++
	return c.lines
}
