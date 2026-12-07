//go:build unix

package chat

import (
	"encoding/json"

	"github.com/1xxalexx1/bearcub/internal/claudejson"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// ApplyClaude changes the transcript for one claude stream-json event. Text,
// thinking and tool events become transcript items. The init mode is set here.
// Result and Raw are not handled: the UI turns them into turn state and notices.
func (t *Transcript) ApplyClaude(ev claudejson.Event) {
	switch ev := ev.(type) {
	case claudejson.Init:
		if ev.PermissionMode != "" {
			t.Mode = ev.PermissionMode
		}
	case claudejson.TextDelta:
		t.AppendText(ev.Text)
	case claudejson.Text:
		t.AppendText(ev.Text)
	case claudejson.Thinking:
		t.AppendThought(ev.Text)
	case claudejson.ToolUse:
		t.StartTool(ev.ID, ToolTitle(ev.Name, ev.Input), "")
		if d, ok := toolDiff(ev.Name, ev.Input); ok {
			t.AddDiff(ev.ID, d)
		}
	case claudejson.ToolResult:
		t.FinishTool(ev.ToolUseID, ev.IsError, ev.Content)
	}
}

// toolKeys is the input field that names what a tool works on, by tool name.
var toolKeys = map[string]string{
	"Bash":         "command",
	"Edit":         "file_path",
	"MultiEdit":    "file_path",
	"Write":        "file_path",
	"Read":         "file_path",
	"NotebookEdit": "notebook_path",
	"Grep":         "pattern",
	"Glob":         "pattern",
	"WebFetch":     "url",
	"WebSearch":    "query",
	"Task":         "description",
}

// maxTitleRunes bounds the summary part of a tool title.
const maxTitleRunes = 100

// ToolTitle is the title of a tool call: the tool name and a one-line summary of
// its input, such as "Bash: go test ./..." or "Edit: internal/x.go". A tool
// without a known input field is just its name.
func ToolTitle(name string, input json.RawMessage) string {
	name = sanitize.Chrome(name)
	key, ok := toolKeys[name]
	if !ok {
		return name
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(input, &fields) != nil {
		return name
	}
	var val string
	if raw, ok := fields[key]; !ok || json.Unmarshal(raw, &val) != nil {
		return name
	}
	// The summary is one line of printable text, capped at maxTitleRunes.
	summary := sanitize.Short(val, maxTitleRunes)
	if summary == "" {
		return name
	}
	return name + ": " + summary
}

// toolDiff is the file change of an Edit or Write call, from its input.
func toolDiff(name string, input json.RawMessage) (Diff, bool) {
	var in struct {
		FilePath  string `json:"file_path"`
		OldString string `json:"old_string"`
		NewString string `json:"new_string"`
		Content   string `json:"content"`
	}
	if json.Unmarshal(input, &in) != nil || in.FilePath == "" {
		return Diff{}, false
	}
	switch name {
	case "Edit":
		return Diff{Path: in.FilePath, Old: in.OldString, New: in.NewString}, true
	case "Write":
		return Diff{Path: in.FilePath, New: in.Content}, true
	}
	return Diff{}, false
}
