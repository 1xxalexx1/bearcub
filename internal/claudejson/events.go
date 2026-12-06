//go:build unix

// Package claudejson runs the unmodified Claude Code binary in its official
// structured mode (claude -p --input-format stream-json --output-format
// stream-json) and turns the newline-delimited JSON it prints into a small
// Event set. It is an adapter only: it is not wired to the chat pane yet.
//
// Shapes are from the claude --help text and from knowledge of the stream-json
// format. They have not been captured from a real run; see
// docs/features/claude-stream-json.md.
package claudejson

import "encoding/json"

// Event is one item from Process.Events.
type Event interface{ isEvent() }

// Init is the system/init message: the session the CLI opened.
type Init struct {
	SessionID      string
	Model          string
	Cwd            string
	PermissionMode string
	Tools          []string
}

// TextDelta is a piece of text from a stream_event text_delta (only when partial
// messages are enabled). Concatenate the deltas of one block to get its text.
type TextDelta struct {
	MessageID string
	Index     int
	Text      string
}

// Text is a complete text block from an assistant message. It is emitted only
// when that block did not already arrive as TextDelta events.
type Text struct {
	MessageID string
	Index     int
	Text      string
}

// Thinking is a complete thinking block from an assistant message. Thinking
// deltas are not turned into events; the full block arrives here.
type Thinking struct {
	MessageID string
	Index     int
	Text      string
}

// ToolUse is a tool_use block from an assistant message.
type ToolUse struct {
	MessageID string
	ID        string
	Name      string
	Input     json.RawMessage
}

// ToolResult is a tool_result block from a user message.
type ToolResult struct {
	ToolUseID string
	// Content is the result text. Array content is joined with newlines; other
	// block types are dropped.
	Content string
	IsError bool
}

// Usage is the token usage reported with a result. Field names are from the API
// usage object and are unverified for stream-json.
type Usage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
}

// Result is the final message of a turn. Subtype is "success" or an error
// subtype such as "error_max_turns". Raw keeps the whole object.
type Result struct {
	Subtype      string
	IsError      bool
	Result       string
	SessionID    string
	NumTurns     int
	TotalCostUSD float64
	DurationMS   int64
	Usage        Usage
	Raw          json.RawMessage
	// DecodeErr is set when some fields of the result could not be read. The
	// turn still ends; the readable fields are kept.
	DecodeErr error
}

// Raw is anything else: an unknown top-level type (a control_request is one of
// them, and is answered by Process, see controlReply), a system subtype other
// than init, or a line that could not be decoded (then Err is set).
type Raw struct {
	Type    string
	Subtype string
	Line    json.RawMessage
	Err     error
}

func (Init) isEvent()       {}
func (TextDelta) isEvent()  {}
func (Text) isEvent()       {}
func (Thinking) isEvent()   {}
func (ToolUse) isEvent()    {}
func (ToolResult) isEvent() {}
func (Result) isEvent()     {}
func (Raw) isEvent()        {}
