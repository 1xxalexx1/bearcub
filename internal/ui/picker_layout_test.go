//go:build unix

package ui

import (
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/secrets"
)

// sharedPrefixPicker is a picker with one found agent and two presets whose
// names share a long prefix and differ at the end.
func sharedPrefixPicker(t *testing.T, w, h int) Model {
	t.Helper()
	path := writeFakeAgent(t, "opencode")
	list := []agents.Agent{{Name: "opencode", Binary: "opencode", Path: path, Found: true}}
	ps := []presets.Preset{
		{Name: "opencode-zen-coding-plan-subscription-monthly", Agent: "opencode", KeyEnv: "OPENCODE_KEY", Key: presets.KeyKeyring},
		{Name: "opencode-zen-coding-plan-subscription-annual", Agent: "opencode", KeyEnv: "OPENCODE_KEY", Key: presets.KeyKeyring},
	}
	m := presetModel(t, list, ps, secrets.NewMemory(), []string{"PATH=" + os.Getenv("PATH")})
	return sized(m, w, h)
}

// presetLines are the picker lines of the preset rows, stripped of styling.
func presetLines(t *testing.T, m Model) []string {
	t.Helper()
	var out []string
	for _, l := range pickFrameLines(t, m) {
		if strings.Contains(l, "· preset ") {
			out = append(out, l)
		}
	}
	if len(out) != 2 {
		t.Fatalf("want two preset rows, got %d:\n%s", len(out), strings.Join(pickFrameLines(t, m), "\n"))
	}
	return out
}

func TestPresetRowsShowTheirEndsAt120Columns(t *testing.T) {
	m := sharedPrefixPicker(t, 120, 24)
	checkFrame(t, m, 120, 24)
	rows := presetLines(t, m)
	for i, end := range []string{"monthly", "annual"} {
		if !strings.Contains(rows[i], "opencode-zen-coding-plan-subscription-"+end) {
			t.Errorf("row %d lost its name at 120 columns: %q", i, rows[i])
		}
	}
}

// At 60 columns the name is cut from the middle, the end still shows, and the
// status word keeps at least two spaces before it.
func TestPresetRowsKeepEndAndGapAt60Columns(t *testing.T) {
	m := sharedPrefixPicker(t, 60, 20)
	checkFrame(t, m, 60, 20)
	rows := presetLines(t, m)
	for i, end := range []string{"monthly", "annual"} {
		row := rows[i]
		if !strings.Contains(row, end) {
			t.Errorf("row %d lost the end of its name at 60 columns: %q", i, row)
		}
		idx := strings.Index(row, "found")
		if idx < 2 || row[idx-2:idx] != "  " {
			t.Errorf("row %d: status word not set off by two spaces: %q", i, row)
		}
		if ansi.StringWidth(row) != 60 {
			t.Errorf("row %d is %d cells", i, ansi.StringWidth(row))
		}
	}
}
