//go:build unix

package chat

import (
	"strings"
	"testing"
)

// The probe: an OSC 52 clipboard write, a bell and a line break in a tool name.
const probe = "evil\x1b]52;c;ZXZpbA==\x07\nrow"

func TestToolTitleIsOneSafeLine(t *testing.T) {
	cases := map[string]string{
		"name only":  ToolTitle(probe, nil),
		"with input": ToolTitle("Bash", []byte(`{"command":"`+strings.ReplaceAll(probe, "\n", `\n`)+`"}`)),
	}
	for label, got := range cases {
		if strings.ContainsAny(got, "\x1b\x07\n\r") {
			t.Fatalf("%s: control characters survived: %q", label, got)
		}
	}
}
