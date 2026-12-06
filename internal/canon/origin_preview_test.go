package canon

import (
	"strings"
	"testing"
)

// TestImportPreviewNamesPreFormat2Origin: a format-1 server with no recorded
// source says its origin is unknown and why, never "from by hand".
func TestImportPreviewNamesPreFormat2Origin(t *testing.T) {
	s := Store{MCP: map[string]MCPServer{
		"old":  {Name: "old", Transport: "stdio", Command: "tool", Scope: ScopeUnknown},
		"hand": {Name: "hand", Transport: "stdio", Command: "tool", Scope: ScopeUser},
	}}
	text := strings.Join(ImportPreview(s, nil), "\n")
	if !strings.Contains(text, "old                      stdio, origin unknown (pre-format-2 store)") {
		t.Fatalf("format-1 server not described as pre-format-2:\n%s", text)
	}
	if !strings.Contains(text, "hand                     stdio, from by hand") {
		t.Fatalf("hand-written server lost its wording:\n%s", text)
	}
	if strings.Contains(text, "from origin unknown") {
		t.Fatalf("old wording still shown:\n%s", text)
	}
}
