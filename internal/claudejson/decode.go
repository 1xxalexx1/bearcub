//go:build unix

package claudejson

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// blockKey identifies one content block of one API message.
type blockKey struct {
	message string
	index   int
}

// Decoder turns stream-json lines into Events. It remembers which text blocks
// already arrived as deltas, so the complete assistant message does not repeat
// them. Decoder is not safe for concurrent use.
type Decoder struct {
	msgID    string            // id from the last message_start stream event
	streamed map[blockKey]bool // text blocks that produced TextDelta this turn
}

// NewDecoder returns a Decoder with no state.
func NewDecoder() *Decoder {
	return &Decoder{streamed: make(map[blockKey]bool)}
}

// wireBlock is one entry of a message's content array. Fields are per block type.
type wireBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// Decode parses one line (without its newline). It never fails: a line that
// cannot be decoded comes back as Raw with Err set.
func (d *Decoder) Decode(line []byte) []Event {
	var env struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
	}
	if err := json.Unmarshal(line, &env); err != nil {
		return []Event{Raw{Line: copyBytes(line), Err: err}}
	}
	switch env.Type {
	case "system":
		if env.Subtype == "init" {
			return d.decodeInit(line)
		}
	case "assistant":
		return d.decodeAssistant(line)
	case "user":
		return d.decodeUser(line)
	case "stream_event":
		return d.decodeStream(line)
	case "result":
		return d.decodeResult(line)
	}
	return []Event{Raw{Type: env.Type, Subtype: env.Subtype, Line: copyBytes(line)}}
}

func (d *Decoder) decodeInit(line []byte) []Event {
	var w struct {
		SessionID      string   `json:"session_id"`
		Model          string   `json:"model"`
		Cwd            string   `json:"cwd"`
		PermissionMode string   `json:"permissionMode"`
		Tools          []string `json:"tools"`
	}
	if err := json.Unmarshal(line, &w); err != nil {
		return rawErr(line, "system", "init", err)
	}
	return []Event{Init{SessionID: w.SessionID, Model: sanitize.Chrome(w.Model), Cwd: w.Cwd, PermissionMode: w.PermissionMode, Tools: w.Tools}}
}

func (d *Decoder) decodeAssistant(line []byte) []Event {
	var w struct {
		Message struct {
			ID      string      `json:"id"`
			Content []wireBlock `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(line, &w); err != nil {
		return rawErr(line, "assistant", "", err)
	}
	id := w.Message.ID
	var out []Event
	for i, b := range w.Message.Content {
		switch b.Type {
		case "text":
			if d.streamed[blockKey{id, i}] {
				continue // already delivered as TextDelta
			}
			out = append(out, Text{MessageID: id, Index: i, Text: b.Text})
		case "thinking":
			out = append(out, Thinking{MessageID: id, Index: i, Text: b.Thinking})
		case "tool_use":
			out = append(out, ToolUse{MessageID: id, ID: b.ID, Name: b.Name, Input: b.Input})
		}
	}
	return out
}

func (d *Decoder) decodeUser(line []byte) []Event {
	var w struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(line, &w); err != nil {
		return rawErr(line, "user", "", err)
	}
	// A plain-string user message is an echo of a prompt, not a tool result.
	if c := strings.TrimLeft(string(w.Message.Content), " \t\r\n"); strings.HasPrefix(c, `"`) {
		return nil
	}
	var blocks []wireBlock
	if err := json.Unmarshal(w.Message.Content, &blocks); err != nil {
		return rawErr(line, "user", "", err)
	}
	var out []Event
	for _, b := range blocks {
		if b.Type == "tool_result" {
			out = append(out, ToolResult{ToolUseID: b.ToolUseID, Content: toolResultText(b.Content), IsError: b.IsError})
		}
	}
	return out
}

// toolResultText reads tool_result content, which is either a string or an
// array of blocks.
func toolResultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []wireBlock
	if json.Unmarshal(raw, &parts) == nil {
		var texts []string
		for _, p := range parts {
			if p.Type == "text" {
				texts = append(texts, p.Text)
			}
		}
		return strings.Join(texts, "\n")
	}
	return string(raw)
}

func (d *Decoder) decodeStream(line []byte) []Event {
	var w struct {
		Event struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Message *struct {
				ID string `json:"id"`
			} `json:"message"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		} `json:"event"`
	}
	if err := json.Unmarshal(line, &w); err != nil {
		return rawErr(line, "stream_event", "", err)
	}
	switch w.Event.Type {
	case "message_start":
		if w.Event.Message != nil {
			d.msgID = w.Event.Message.ID
		}
	case "content_block_delta":
		// thinking_delta and input_json_delta are dropped; the complete block
		// arrives later as Thinking or ToolUse.
		if w.Event.Delta.Type == "text_delta" && w.Event.Delta.Text != "" {
			d.streamed[blockKey{d.msgID, w.Event.Index}] = true
			return []Event{TextDelta{MessageID: d.msgID, Index: w.Event.Index, Text: w.Event.Delta.Text}}
		}
	}
	return nil
}

// decodeResult always returns a Result, so the turn ends even when a field
// will not decode. Each field is read on its own: a field that is the wrong
// JSON type, or a number outside its Go type (duration_ms 1234.5, a cost of
// 1e400), is left at its zero value and noted in DecodeErr. Nothing else is lost.
func (d *Decoder) decodeResult(line []byte) []Event {
	// The turn is over: forget which blocks streamed, so the next turn starts clean.
	d.streamed = make(map[blockKey]bool)
	d.msgID = ""
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(line, &fields); err != nil {
		return rawErr(line, "result", "", err)
	}
	var notes []error
	read := func(key string, dst any) bool {
		raw, ok := fields[key]
		if !ok {
			return false
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			notes = append(notes, fmt.Errorf("%s: %w", key, err))
			return false
		}
		return true
	}
	var r Result
	read("subtype", &r.Subtype)
	read("is_error", &r.IsError)
	read("result", &r.Result)
	read("session_id", &r.SessionID)
	read("usage", &r.Usage)
	var turns, dur, cost json.Number
	if read("num_turns", &turns) {
		r.NumTurns = int(numberInt(turns, "num_turns", &notes))
	}
	if read("duration_ms", &dur) {
		r.DurationMS = numberInt(dur, "duration_ms", &notes)
	}
	if read("total_cost_usd", &cost) && cost != "" {
		f, err := strconv.ParseFloat(string(cost), 64)
		if err != nil {
			notes = append(notes, fmt.Errorf("total_cost_usd: %w", err))
		} else {
			r.TotalCostUSD = f
		}
	}
	r.Raw = copyBytes(line)
	r.DecodeErr = errors.Join(notes...)
	return []Event{r}
}

// numberInt reads a JSON number as an integer. A fraction is cut toward zero;
// a value outside int64 is noted and read as 0.
func numberInt(n json.Number, key string, notes *[]error) int64 {
	if v, err := strconv.ParseInt(string(n), 10, 64); err == nil {
		return v
	}
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil || f >= 9.2e18 || f <= -9.2e18 {
		*notes = append(*notes, fmt.Errorf("%s: %q is out of range", key, string(n)))
		return 0
	}
	return int64(f)
}

// controlResponse is the answer bearcub gives to a control_request it cannot
// handle. The shape (response.subtype, response.request_id, response.error) is
// what the stream-json control protocol uses as far as known; it is not yet
// verified against a real CLI run (docs/features/claude-stream-json.md).
type controlResponse struct {
	Type     string `json:"type"`
	Response struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
		Error     string `json:"error"`
	} `json:"response"`
}

// controlReply returns the error response to a control_request line, or false
// when line is not a control_request with a request_id that could be answered.
func controlReply(line []byte) ([]byte, bool) {
	var w struct {
		Type      string          `json:"type"`
		RequestID string          `json:"request_id"`
		Request   json.RawMessage `json:"request"`
	}
	if json.Unmarshal(line, &w) != nil || w.Type != "control_request" || w.RequestID == "" {
		return nil, false
	}
	var req struct {
		Subtype string `json:"subtype"`
	}
	_ = json.Unmarshal(w.Request, &req)
	var resp controlResponse
	resp.Type = "control_response"
	resp.Response.Subtype = "error"
	resp.Response.RequestID = w.RequestID
	resp.Response.Error = "bearcub does not handle control requests (subtype: " + req.Subtype + ")"
	b, err := json.Marshal(resp)
	if err != nil {
		return nil, false
	}
	return append(b, '\n'), true
}

func rawErr(line []byte, typ, sub string, err error) []Event {
	return []Event{Raw{Type: typ, Subtype: sub, Line: copyBytes(line), Err: err}}
}

func copyBytes(b []byte) json.RawMessage {
	return append(json.RawMessage(nil), b...)
}
