//go:build unix

package acp

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

const (
	methodSessionUpdate     = "session/update"
	methodRequestPermission = "session/request_permission"
	// methodSessionRetrying is the extension notification vibe sends while it
	// retries a model call. The `_` prefix is the ACP rule for extension
	// methods; vibe adds it on the wire (mistral-vibe 3.1.3, vibe/acp/agent.py:404-408).
	methodSessionRetrying = "_session/retrying"
)

// sessionUpdate kinds (the sessionUpdate discriminator).
const (
	UpdateAgentMessageChunk = "agent_message_chunk"
	UpdateAgentThoughtChunk = "agent_thought_chunk"
	UpdateUserMessageChunk  = "user_message_chunk"
	UpdateToolCall          = "tool_call"
	UpdateToolCallUpdate    = "tool_call_update"
	UpdatePlan              = "plan"
	UpdateAvailableCommands = "available_commands_update"
	UpdateCurrentMode       = "current_mode_update"
)

// ErrAlreadyAnswered is returned when a PermissionRequest is answered twice.
var ErrAlreadyAnswered = errors.New("acp: permission request already answered")

// Event is one item from Conn.Events: SessionUpdate, PermissionRequest or Notification.
type Event interface{ isEvent() }

// SessionUpdate is a session/update notification.
type SessionUpdate struct {
	SessionID string
	Update    Update
}

// Dropped says that the consumer fell behind and Count events were dropped
// just before the next event. The oldest queued events are the ones dropped.
type Dropped struct{ Count int }

// Notification is any other notification the agent sent. Kept so new methods are visible, not dropped.
type Notification struct {
	Method string
	Params json.RawMessage
}

// Retrying is a session/retrying notification: the agent is retrying a failed
// model call itself (vibe sends it as the ext method `_session/retrying`). The
// fields are sanitized for chrome; the retry ends when the turn goes on or ends.
type Retrying struct {
	SessionID string
	Category  string // for example rate_limited; unknown categories are kept
	Detail    string // for example "HTTP 429"
}

// PermissionRequest is a session/request_permission call from the agent. Exactly one of
// Respond or Cancel must be called; the agent is blocked until then.
type PermissionRequest struct {
	SessionID string
	ToolCall  ToolCall
	Options   []PermissionOption
	reply     *permissionReply
}

// TurnEnd is the end of a session/prompt sent with Client.StartPrompt: its stop
// reason, or the error that ended it. It is queued behind every update the agent
// sent before the prompt's response, so it is the last event of the turn.
type TurnEnd struct {
	SessionID string
	Stop      StopReason
	Err       error
}

func (Dropped) isEvent() {}

func (SessionUpdate) isEvent()     {}
func (Notification) isEvent()      {}
func (Retrying) isEvent()          {}
func (PermissionRequest) isEvent() {}
func (TurnEnd) isEvent()           {}

// Respond selects one of Options by optionId.
func (p PermissionRequest) Respond(optionID string) error {
	if p.reply == nil {
		return errors.New("acp: permission request has no reply channel")
	}
	found := false
	for _, o := range p.Options {
		if o.ID == optionID {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("acp: option %q not offered by agent", optionID)
	}
	return p.reply.send(map[string]any{
		"outcome": map[string]any{"outcome": "selected", "optionId": optionID},
	})
}

// Cancel answers the request with outcome "cancelled".
func (p PermissionRequest) Cancel() error {
	if p.reply == nil {
		return errors.New("acp: permission request has no reply channel")
	}
	return p.reply.send(map[string]any{
		"outcome": map[string]any{"outcome": "cancelled"},
	})
}

type permissionReply struct {
	conn *Conn
	id   json.RawMessage
	mu   sync.Mutex
	sent bool
}

func (r *permissionReply) send(result any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sent {
		return ErrAlreadyAnswered
	}
	if err := r.conn.reply(r.id, result); err != nil {
		return err
	}
	r.sent = true
	return nil
}

// PermissionOption is one choice offered in a permission request.
// Kind is allow_once, allow_always, reject_once or reject_always.
type PermissionOption struct {
	ID   string `json:"optionId"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Update is the parsed payload of a session/update. Kind is always set.
// Raw always holds the full update object, so unknown kinds (for example
// vibe's usage_update) are still available. Typed fields are filled only for
// the kinds listed below; the rest are zero.
type Update struct {
	Kind string
	Raw  json.RawMessage

	// Text: agent_message_chunk, agent_thought_chunk, user_message_chunk (text blocks only; other blocks give "").
	Text string
	// ToolCall: tool_call and tool_call_update. In an update, empty Title, Kind or Status means "not changed".
	ToolCall *ToolCall
	// Plan: plan.
	Plan []PlanEntry
	// AvailableCommands: available_commands_update.
	AvailableCommands []AvailableCommand
	// ModeID: current_mode_update.
	ModeID string
}

// ToolCall is a tool invocation, from tool_call / tool_call_update or a permission request.
type ToolCall struct {
	ID       string          `json:"toolCallId"`
	Title    string          `json:"title"`
	Kind     string          `json:"kind"`
	Status   string          `json:"status"`
	Content  []ToolContent   `json:"content"`
	RawInput json.RawMessage `json:"rawInput,omitempty"`
}

// ToolContent is one content item of a tool call. Type is "content" (Text is set)
// or "diff" (Path, OldText and NewText are set). Other types leave the fields empty.
type ToolContent struct {
	Type    string
	Text    string
	Path    string
	OldText string
	NewText string
}

func (t *ToolContent) UnmarshalJSON(b []byte) error {
	var raw struct {
		Type    string `json:"type"`
		Content struct {
			Text string `json:"text"`
		} `json:"content"`
		Path    string `json:"path"`
		OldText string `json:"oldText"`
		NewText string `json:"newText"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*t = ToolContent{Type: raw.Type, Path: raw.Path, OldText: raw.OldText, NewText: raw.NewText}
	if raw.Type == "content" {
		t.Text = raw.Content.Text
	}
	return nil
}

// PlanEntry is one row of a plan update.
type PlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority"`
	Status   string `json:"status"`
}

// AvailableCommand is a slash command the agent advertises.
type AvailableCommand struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Input       *struct {
		Hint string `json:"hint"`
	} `json:"input,omitempty"`
}

func parseUpdate(raw json.RawMessage) Update {
	u := Update{Raw: raw}
	var head struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return u
	}
	u.Kind = head.SessionUpdate
	switch u.Kind {
	case UpdateAgentMessageChunk, UpdateAgentThoughtChunk, UpdateUserMessageChunk:
		var p struct {
			Content struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(raw, &p) == nil && p.Content.Type == "text" {
			u.Text = p.Content.Text
		}
	case UpdateToolCall, UpdateToolCallUpdate:
		var tc ToolCall
		if json.Unmarshal(raw, &tc) == nil {
			cleanToolCall(&tc)
			u.ToolCall = &tc
		}
	case UpdatePlan:
		var p struct {
			Entries []PlanEntry `json:"entries"`
		}
		if json.Unmarshal(raw, &p) == nil {
			cleanPlan(p.Entries)
			u.Plan = p.Entries
		}
	case UpdateAvailableCommands:
		var p struct {
			Commands []AvailableCommand `json:"availableCommands"`
		}
		if json.Unmarshal(raw, &p) == nil {
			cleanCommands(p.Commands)
			u.AvailableCommands = p.Commands
		}
	case UpdateCurrentMode:
		var p struct {
			ModeID string `json:"currentModeId"`
		}
		if json.Unmarshal(raw, &p) == nil {
			u.ModeID = sanitize.Chrome(p.ModeID)
		}
	}
	return u
}

func parsePermissionRequest(c *Conn, id, params json.RawMessage) (PermissionRequest, error) {
	var p struct {
		SessionID string             `json:"sessionId"`
		ToolCall  ToolCall           `json:"toolCall"`
		Options   []PermissionOption `json:"options"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return PermissionRequest{}, err
	}
	if !hasID(id) {
		return PermissionRequest{}, errors.New("permission request without id")
	}
	cleanPermissionToolCall(&p.ToolCall)
	cleanOptions(p.Options)
	return PermissionRequest{
		SessionID: p.SessionID,
		ToolCall:  p.ToolCall,
		Options:   p.Options,
		reply:     &permissionReply{conn: c, id: id},
	}, nil
}

// isAuthError reports whether an agent error looks like "log in first".
// Vibe's exact code for auth_required is not confirmed (see docs/agents/vibe.md).
func isAuthError(e *RPCError) bool {
	return strings.Contains(strings.ToLower(e.Message), "auth") ||
		strings.Contains(string(e.Data), "auth_required")
}
