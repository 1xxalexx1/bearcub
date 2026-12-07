//go:build unix

// Package chat holds the state of a native chat pane: the transcript that an
// ACP agent builds up through session/update notifications. It is pure: no
// Bubble Tea, no I/O. The UI renders a Transcript; Apply changes it.
package chat

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/1xxalexx1/bearcub/internal/acp"
)

// maxTextBytes caps the text of one agent message or thought. Past it the
// oldest text is dropped, and the text starts with a line saying how many bytes
// went. keepTextBytes is what is kept when a cut happens, so a cut is not
// repeated on every chunk.
const (
	maxTextBytes  = 4 << 20
	keepTextBytes = 3 << 20
)

// Update kinds that acp does not parse, read from the raw object here.
// usageUpdate is vibe's context usage update. configOptionUpdate is how vibe
// reports a mode change: its session does not send current_mode_update.
const (
	usageUpdate        = "usage_update"
	configOptionUpdate = "config_option_update"
)

// Item is one entry of the transcript. The concrete types are pointers, so a
// Transcript can change an item in place.
type Item interface{ isItem() }

// UserMessage is something the user sent. Files are the @file attachments
// sent with it (paths as typed, without "@").
type UserMessage struct {
	Text  string
	Files []string
}

// AgentMessage is agent text. Consecutive chunks are joined into one item.
// Text is capped at 4 MiB; see maxTextBytes.
type AgentMessage struct {
	Text string
	run  textRun
}

// Gen counts the cuts made to Text. Text only grows between cuts; a cut replaces
// its head, so a renderer that keeps what it drew must start again when Gen moves.
func (m *AgentMessage) Gen() int { return m.run.gen }

// Thought is agent reasoning. Consecutive chunks are joined into one item.
// Text is capped like AgentMessage.Text.
type Thought struct {
	Text string
	run  textRun
}

// Gen counts the cuts made to Text; see AgentMessage.Gen.
func (m *Thought) Gen() int { return m.run.gen }

// textRun is the growing text of one AgentMessage or Thought. The text lives in
// a strings.Builder, so an append costs amortised O(len(chunk)) instead of a
// copy of everything before it.
type textRun struct {
	buf       strings.Builder
	markerLen int // bytes of the dropped-bytes line at the head of buf
	dropped   int // bytes cut from the head so far
	gen       int // cuts made so far; see AgentMessage.Gen
}

// add appends s to cur, the text the run holds, and returns the new text. A
// cur that the run did not build (the field was set from outside) is copied in
// first.
func (r *textRun) add(cur, s string) string {
	if r.buf.Len() != len(cur) {
		r.buf.Reset()
		r.buf.WriteString(cur)
		r.markerLen, r.dropped = 0, 0
	}
	r.buf.WriteString(s)
	if r.buf.Len() > maxTextBytes {
		r.cut()
	}
	return r.buf.String()
}

// cut drops the oldest text, keeping keepTextBytes of tail (cut on a rune
// boundary) behind a "[… N earlier bytes dropped]" line.
func (r *textRun) cut() {
	all := r.buf.String()
	body := all[r.markerLen:]
	n := len(body) - keepTextBytes
	for n < len(body) && !utf8.RuneStart(body[n]) {
		n++
	}
	r.dropped += n
	r.gen++
	marker := fmt.Sprintf("[… %d earlier bytes dropped]\n", r.dropped)
	tail := body[n:]
	// Reset drops the old array; tail still refers to it, so copying it is safe.
	r.buf.Reset()
	r.buf.Grow(len(marker) + len(tail))
	r.buf.WriteString(marker)
	r.buf.WriteString(tail)
	r.markerLen = len(marker)
}

// ToolCall is one tool invocation, merged by ID from tool_call and tool_call_update.
type ToolCall struct {
	ID     string
	Title  string
	Kind   string
	Status string // pending, in_progress, completed or failed
	// Text is the text content of the call, its items joined by newlines.
	Text  string
	Diffs []Diff

	rev int // bumped by every change to the call; see Rev
}

// Rev counts the changes made to the call. A renderer can keep what it drew
// for a call and draw it again only when Rev has moved.
func (c *ToolCall) Rev() int { return c.rev }

// Diff is one file change from a tool call.
type Diff struct {
	Path string
	Old  string
	New  string
}

// Plan is the agent's plan. A plan update replaces the entries of the last plan.
type Plan struct {
	Entries []PlanEntry
}

// PlanEntry is one step of a plan.
type PlanEntry struct {
	Content  string
	Status   string // pending, in_progress or completed
	Priority string
}

// Level says how a Notice is shown.
type Level int

const (
	Info  Level = iota // mode changes, stop reasons, cancellation
	Error              // failures
)

// Notice is a line from bearcub or the agent that is not part of the conversation.
// Stderr marks agent stderr output, which is never exported.
type Notice struct {
	Level  Level
	Text   string
	Stderr bool
}

func (*UserMessage) isItem()  {}
func (*AgentMessage) isItem() {}
func (*Thought) isItem()      {}
func (*ToolCall) isItem()     {}
func (*Plan) isItem()         {}
func (*Notice) isItem()       {}

// Usage is the latest usage_update: tokens in context out of the window size.
type Usage struct {
	Used, Size int
	Known      bool
}

// Transcript is the whole conversation of one chat pane.
type Transcript struct {
	Items []Item
	// Usage is the latest usage_update, for the footer.
	Usage Usage
	// Mode is the current mode ID (current_mode_update), "" until the agent says.
	Mode string

	toolIdx map[string]int
	planIdx int
}

// New returns an empty transcript.
func New() *Transcript {
	return &Transcript{toolIdx: make(map[string]int), planIdx: -1}
}

// AddUser appends a message the user sent.
func (t *Transcript) AddUser(text string) {
	t.AddUserFiles(text, nil)
}

// AddUserFiles appends a message the user sent, with the files attached to it.
func (t *Transcript) AddUserFiles(text string, files []string) {
	t.Items = append(t.Items, &UserMessage{Text: text, Files: files})
}

// SetMode records the current mode. A change adds an info notice; setting the
// mode it already has does nothing.
func (t *Transcript) SetMode(id string) {
	if id == "" || id == t.Mode {
		return
	}
	t.Mode = id
	t.AddNotice(Info, "mode: "+id)
}

// AddNotice appends a notice line.
func (t *Transcript) AddNotice(level Level, text string) {
	t.Items = append(t.Items, &Notice{Level: level, Text: text})
}

// AddStderr appends agent stderr output as an error notice. It is kept out of
// transcript exports.
func (t *Transcript) AddStderr(text string) {
	t.Items = append(t.Items, &Notice{Level: Error, Text: text, Stderr: true})
}

// Apply changes the transcript for one event. Permission requests and other
// notifications do not change it, and neither do session updates of a kind
// this package does not know. A Dropped marker adds an error notice.
func (t *Transcript) Apply(ev acp.Event) {
	if d, ok := ev.(acp.Dropped); ok {
		t.AddNotice(Error, fmt.Sprintf("%d agent events were dropped: the agent sent output faster than the pane could show it", d.Count))
		return
	}
	su, ok := ev.(acp.SessionUpdate)
	if !ok {
		return
	}
	u := su.Update
	switch u.Kind {
	case acp.UpdateAgentMessageChunk:
		t.AppendText(u.Text)

	case acp.UpdateAgentThoughtChunk:
		t.AppendThought(u.Text)

	case acp.UpdateUserMessageChunk:
		// Ignored: bearcub adds the user's own messages (AddUser), and vibe
		// echoes each prompt back as a user chunk, which would show it twice.

	case acp.UpdateToolCall, acp.UpdateToolCallUpdate:
		t.mergeToolCall(u.ToolCall)

	case acp.UpdatePlan:
		t.setPlan(u.Plan)

	case acp.UpdateCurrentMode:
		t.SetMode(u.ModeID)

	case configOptionUpdate:
		var v struct {
			ConfigOptions []struct {
				Category     string `json:"category"`
				CurrentValue string `json:"currentValue"`
			} `json:"configOptions"`
		}
		if json.Unmarshal(u.Raw, &v) == nil {
			for _, o := range v.ConfigOptions {
				if o.Category == "mode" {
					t.SetMode(o.CurrentValue)
				}
			}
		}

	case usageUpdate:
		var v struct {
			Used int `json:"used"`
			Size int `json:"size"`
		}
		if json.Unmarshal(u.Raw, &v) == nil {
			t.Usage = Usage{Used: v.Used, Size: v.Size, Known: true}
		}
	}
}

// AppendText adds agent text. It joins the last item when that is agent text.
func (t *Transcript) AppendText(text string) {
	if text == "" {
		return
	}
	if last, ok := t.last().(*AgentMessage); ok {
		last.Text = last.run.add(last.Text, text)
		return
	}
	m := &AgentMessage{}
	m.Text = m.run.add("", text)
	t.Items = append(t.Items, m)
}

// AppendThought adds agent reasoning. It joins the last item when that is a thought.
func (t *Transcript) AppendThought(text string) {
	if text == "" {
		return
	}
	if last, ok := t.last().(*Thought); ok {
		last.Text = last.run.add(last.Text, text)
		return
	}
	th := &Thought{}
	th.Text = th.run.add("", text)
	t.Items = append(t.Items, th)
}

// StartTool records a tool call that has started (status in_progress), or
// updates the call with that ID.
func (t *Transcript) StartTool(id, title, kind string) {
	t.mergeToolCall(&acp.ToolCall{ID: id, Title: title, Kind: kind, Status: "in_progress"})
}

// FinishTool marks the tool call with ID completed, or failed when failed is
// set, and sets its text. An unknown ID creates the call.
func (t *Transcript) FinishTool(id string, failed bool, text string) {
	status := "completed"
	if failed {
		status = "failed"
	}
	var content []acp.ToolContent
	if text != "" {
		content = []acp.ToolContent{{Type: "content", Text: text}}
	}
	t.mergeToolCall(&acp.ToolCall{ID: id, Status: status, Content: content})
}

// AddDiff sets the diff content of the tool call with ID, replacing any earlier
// diff. It does nothing for an unknown ID.
func (t *Transcript) AddDiff(id string, d Diff) {
	idx, ok := t.toolIdx[id]
	if !ok {
		return
	}
	if c, ok := t.Items[idx].(*ToolCall); ok {
		c.Diffs = []Diff{d}
		c.rev++
	}
}

func (t *Transcript) last() Item {
	if len(t.Items) == 0 {
		return nil
	}
	return t.Items[len(t.Items)-1]
}

// mergeToolCall creates the call for an ID the first time it is seen, and
// merges later updates into it. Non-empty scalar fields replace the old value.
// Content, when the update carries any, replaces the old content.
func (t *Transcript) mergeToolCall(tc *acp.ToolCall) {
	if tc == nil || tc.ID == "" {
		return
	}
	idx, ok := t.toolIdx[tc.ID]
	var c *ToolCall
	if ok {
		c = t.Items[idx].(*ToolCall)
	} else {
		c = &ToolCall{ID: tc.ID, Status: "pending"}
		t.toolIdx[tc.ID] = len(t.Items)
		t.Items = append(t.Items, c)
	}
	c.rev++
	if tc.Title != "" {
		c.Title = tc.Title
	}
	if tc.Kind != "" {
		c.Kind = tc.Kind
	}
	if tc.Status != "" {
		c.Status = tc.Status
	}
	if len(tc.Content) > 0 {
		var text []string
		c.Diffs = nil
		for _, ct := range tc.Content {
			switch ct.Type {
			case "content":
				if ct.Text != "" {
					text = append(text, ct.Text)
				}
			case "diff":
				c.Diffs = append(c.Diffs, Diff{Path: ct.Path, Old: ct.OldText, New: ct.NewText})
			}
		}
		c.Text = strings.Join(text, "\n")
	}
}

func (t *Transcript) setPlan(entries []acp.PlanEntry) {
	p := &Plan{}
	for _, e := range entries {
		p.Entries = append(p.Entries, PlanEntry{Content: e.Content, Status: e.Status, Priority: e.Priority})
	}
	if t.planIdx >= 0 && t.planIdx < len(t.Items) {
		if _, ok := t.Items[t.planIdx].(*Plan); ok {
			t.Items[t.planIdx] = p
			return
		}
	}
	t.planIdx = len(t.Items)
	t.Items = append(t.Items, p)
}
