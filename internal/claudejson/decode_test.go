//go:build unix

package claudejson

import (
	"bufio"
	"bytes"
	"io"
	"reflect"
	"strings"
	"testing"
)

func decodeAll(t *testing.T, lines ...string) []Event {
	t.Helper()
	d := NewDecoder()
	var out []Event
	for _, l := range lines {
		out = append(out, d.Decode([]byte(l))...)
	}
	return out
}

func TestSequenceNoDuplicateText(t *testing.T) {
	evs := decodeAll(t, fixInit, fixMsgStart1, fixBlockStart0,
		fixTextDelta(0, "Hel"), fixTextDelta(0, "lo"), fixThinkingDelta,
		fixToolStart1, fixInputDelta1,
		fixAssistant1, fixToolResult, fixAssistant2, fixResult("x"))

	want := []Event{
		Init{SessionID: "sess-1", Model: "claude-test", Cwd: "/work", PermissionMode: "default", Tools: []string{"Bash", "Read"}},
		TextDelta{MessageID: "msg_1", Index: 0, Text: "Hel"},
		TextDelta{MessageID: "msg_1", Index: 0, Text: "lo"},
		ToolUse{MessageID: "msg_1", ID: "toolu_1", Name: "Bash", Input: []byte(`{"command":"ls"}`)},
		ToolResult{ToolUseID: "toolu_1", Content: "a.txt\nb.txt", IsError: false},
		Text{MessageID: "msg_2", Index: 0, Text: "Done."},
	}
	if len(evs) != len(want)+1 {
		t.Fatalf("got %d events, want %d: %#v", len(evs), len(want)+1, evs)
	}
	for i := range want {
		if !reflect.DeepEqual(evs[i], want[i]) {
			t.Errorf("event %d = %#v, want %#v", i, evs[i], want[i])
		}
	}
	if _, ok := evs[len(evs)-1].(Result); !ok {
		t.Errorf("last event = %T, want Result", evs[len(evs)-1])
	}
}

func TestResultFields(t *testing.T) {
	evs := decodeAll(t, fixResult("hi"))
	r, ok := evs[0].(Result)
	if !ok {
		t.Fatalf("got %T, want Result", evs[0])
	}
	if r.Subtype != "success" || r.IsError || r.Result != "hi" || r.SessionID != "sess-1" ||
		r.NumTurns != 2 || r.TotalCostUSD != 0.25 || r.DurationMS != 12 {
		t.Errorf("result fields wrong: %+v", r)
	}
	if r.Usage != (Usage{InputTokens: 3, OutputTokens: 5, CacheCreationInputTokens: 11, CacheReadInputTokens: 7}) {
		t.Errorf("usage = %+v", r.Usage)
	}
	if len(r.Raw) == 0 {
		t.Error("Raw not kept")
	}
}

func TestErrorResultSubtype(t *testing.T) {
	line := `{"type":"result","subtype":"error_max_turns","is_error":true,"num_turns":40,"session_id":"sess-1"}`
	r := decodeAll(t, line)[0].(Result)
	if r.Subtype != "error_max_turns" || !r.IsError || r.NumTurns != 40 || r.Result != "" {
		t.Errorf("error result = %+v", r)
	}
}

func TestUnknownTypeIsRaw(t *testing.T) {
	line := `{"type":"rate_limit_event","x":1}`
	evs := decodeAll(t, line)
	raw, ok := evs[0].(Raw)
	if !ok || raw.Type != "rate_limit_event" || raw.Err != nil || string(raw.Line) != line {
		t.Fatalf("got %#v, want Raw of rate_limit_event", evs[0])
	}
}

func TestOtherSystemSubtypeIsRaw(t *testing.T) {
	evs := decodeAll(t, `{"type":"system","subtype":"hook_response"}`)
	raw := evs[0].(Raw)
	if raw.Type != "system" || raw.Subtype != "hook_response" {
		t.Errorf("got %#v", raw)
	}
}

func TestMalformedLineIsRawWithErr(t *testing.T) {
	evs := decodeAll(t, `{"type":"assistant",`)
	raw, ok := evs[0].(Raw)
	if !ok || raw.Err == nil {
		t.Fatalf("got %#v, want Raw with Err", evs[0])
	}
}

func TestPlainUserStringIgnored(t *testing.T) {
	evs := decodeAll(t, `{"type":"user","message":{"role":"user","content":"hello"}}`)
	if len(evs) != 0 {
		t.Errorf("got %#v, want nothing", evs)
	}
}

func TestToolResultArrayContent(t *testing.T) {
	line := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t9","is_error":true,"content":[{"type":"text","text":"boom"},{"type":"image"},{"type":"text","text":"again"}]}]}}`
	tr := decodeAll(t, line)[0].(ToolResult)
	if tr.ToolUseID != "t9" || !tr.IsError || tr.Content != "boom\nagain" {
		t.Errorf("tool result = %+v", tr)
	}
}

func TestThinkingBlockWithoutDeltas(t *testing.T) {
	line := `{"type":"assistant","message":{"id":"m3","content":[{"type":"thinking","thinking":"plan it","signature":"s"},{"type":"text","text":"ok"}]}}`
	evs := decodeAll(t, line)
	if !reflect.DeepEqual(evs, []Event{
		Thinking{MessageID: "m3", Index: 0, Text: "plan it"},
		Text{MessageID: "m3", Index: 1, Text: "ok"},
	}) {
		t.Errorf("got %#v", evs)
	}
}

// The deltas of a turn are forgotten at its result, so a later message with
// the same id and index is not swallowed.
func TestStreamStateResetsAfterResult(t *testing.T) {
	evs := decodeAll(t, fixMsgStart1, fixBlockStart0, fixTextDelta(0, "a"), fixResult(""),
		fixAssistant1)
	var texts int
	for _, ev := range evs {
		if _, ok := ev.(Text); ok {
			texts++
		}
	}
	if texts != 1 {
		t.Errorf("Text events after reset = %d, want 1", texts)
	}
}

func TestReadLineLargeAndTooLong(t *testing.T) {
	big := strings.Repeat("b", 1<<20) // 1MB line
	huge := strings.Repeat("h", MaxLineBytes+10)
	input := big + "\n" + huge + "\nafter\npartial"
	br := bufio.NewReaderSize(strings.NewReader(input), 4096)

	line, tooLong, err := readLine(br, MaxLineBytes)
	if err != nil || tooLong || !bytes.Equal(line, []byte(big)) {
		t.Fatalf("1MB line: len=%d tooLong=%v err=%v", len(line), tooLong, err)
	}
	line, tooLong, err = readLine(br, MaxLineBytes)
	if err != nil || !tooLong || line != nil {
		t.Fatalf("huge line: len=%d tooLong=%v err=%v", len(line), tooLong, err)
	}
	line, _, err = readLine(br, MaxLineBytes)
	if err != nil || string(line) != "after" {
		t.Fatalf("line after huge: %q err=%v", line, err)
	}
	line, _, err = readLine(br, MaxLineBytes)
	if err != nil || string(line) != "partial" {
		t.Fatalf("partial last line: %q err=%v", line, err)
	}
	if _, _, err = readLine(br, MaxLineBytes); err != io.EOF {
		t.Fatalf("after end: err=%v, want EOF", err)
	}
}

func TestBigAssistantLineDecodes(t *testing.T) {
	big := strings.Repeat("a", 1<<20)
	line := `{"type":"assistant","message":{"id":"m","content":[{"type":"text","text":"` + big + `"}]}}`
	txt := decodeAll(t, line)[0].(Text)
	if len(txt.Text) != 1<<20 {
		t.Errorf("text length = %d", len(txt.Text))
	}
}

func TestUserLineFormat(t *testing.T) {
	got, err := userLine("hi \"there\"\nline2")
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"hi \"there\"\nline2"}]}}` + "\n"
	if string(got) != want {
		t.Errorf("userLine = %q\nwant      %q", got, want)
	}
}

// A result with a fractional duration and a cost that overflows float64 still
// ends the turn as a Result. The fields that cannot be read are noted.
func TestResultWithFractionalDurationAndHugeCostStillEndsTurn(t *testing.T) {
	evs := decodeAll(t, `{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"s1","num_turns":2,"duration_ms":1234.5,"total_cost_usd":1e400,"usage":{"input_tokens":5,"output_tokens":7}}`)
	if len(evs) != 1 {
		t.Fatalf("events = %#v, want one", evs)
	}
	r, ok := evs[0].(Result)
	if !ok {
		t.Fatalf("event = %T, want Result (the turn must end)", evs[0])
	}
	if r.Subtype != "success" || r.Result != "ok" || r.SessionID != "s1" || r.NumTurns != 2 {
		t.Errorf("result fields = %+v", r)
	}
	if r.DurationMS != 1234 || r.Usage.InputTokens != 5 || r.Usage.OutputTokens != 7 {
		t.Errorf("duration/usage = %d %+v", r.DurationMS, r.Usage)
	}
	if r.DecodeErr == nil {
		t.Error("the out-of-range cost was not noted in DecodeErr")
	}
}

// A result whose count is the wrong JSON type still ends the turn, with the
// readable fields kept and the bad one noted.
func TestResultWithBadFieldStillEndsTurn(t *testing.T) {
	evs := decodeAll(t, `{"type":"result","subtype":"error_max_turns","is_error":true,"result":"","session_id":"s2","num_turns":"many"}`)
	r, ok := evs[0].(Result)
	if len(evs) != 1 || !ok {
		t.Fatalf("events = %#v, want one Result", evs)
	}
	if r.Subtype != "error_max_turns" || !r.IsError || r.SessionID != "s2" || r.DecodeErr == nil {
		t.Fatalf("result = %+v", r)
	}
}
