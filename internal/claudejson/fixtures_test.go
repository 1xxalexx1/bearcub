//go:build unix

package claudejson

import (
	"encoding/json"
	"strconv"
)

// Hand-written stream-json lines. Shape from docs and the claude --help text,
// NOT captured from a real run of the CLI.

const fixInit = `{"type":"system","subtype":"init","cwd":"/work","session_id":"sess-1","model":"claude-test","permissionMode":"default","tools":["Bash","Read"]}`

const fixMsgStart1 = `{"type":"stream_event","session_id":"sess-1","event":{"type":"message_start","message":{"id":"msg_1"}}}`

const fixBlockStart0 = `{"type":"stream_event","session_id":"sess-1","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`

func fixTextDelta(idx int, text string) string {
	return `{"type":"stream_event","session_id":"sess-1","event":{"type":"content_block_delta","index":` +
		itoa(idx) + `,"delta":{"type":"text_delta","text":` + jsonString(text) + `}}}`
}

const fixThinkingDelta = `{"type":"stream_event","session_id":"sess-1","event":{"type":"content_block_delta","index":2,"delta":{"type":"thinking_delta","thinking":"hmm"}}}`

const fixToolStart1 = `{"type":"stream_event","session_id":"sess-1","event":{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"Bash","input":{}}}}`

const fixInputDelta1 = `{"type":"stream_event","session_id":"sess-1","event":{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"command\":"}}}`

// fixAssistant1 repeats the text block that already streamed, plus the tool call.
const fixAssistant1 = `{"type":"assistant","session_id":"sess-1","message":{"id":"msg_1","role":"assistant","content":[{"type":"text","text":"Hello"},{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"ls"}}]}}`

const fixToolResult = `{"type":"user","session_id":"sess-1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"a.txt\nb.txt","is_error":false}]}}`

// fixAssistant2 has no deltas, so its text must come through as Text.
const fixAssistant2 = `{"type":"assistant","session_id":"sess-1","message":{"id":"msg_2","role":"assistant","content":[{"type":"text","text":"Done."}]}}`

func fixResult(text string) string {
	return `{"type":"result","subtype":"success","is_error":false,"duration_ms":12,"num_turns":2,"result":` +
		jsonString(text) + `,"session_id":"sess-1","total_cost_usd":0.25,"usage":{"input_tokens":3,"output_tokens":5,"cache_creation_input_tokens":11,"cache_read_input_tokens":7}}`
}

func itoa(n int) string { return strconv.Itoa(n) }

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
