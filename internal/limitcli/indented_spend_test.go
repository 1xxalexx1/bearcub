package limitcli

import (
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/resume"
)

// A billing line whose logical line starts with spaces, or sits inside a box
// edge, is still the spend wall of the screen: the verdict is a spend cap, the
// same as the pane's fire-time read (resume.HasSpend).
func TestPTYIndentedOrBoxedSpendAboveStatusAreaIsSpendCap(t *testing.T) {
	cases := []struct {
		name, spend string
	}{
		{"indented", "      Your organization is out of usage credits."},
		{"boxed", "│ Your organization is out of usage credits. │"},
		{"pipe-framed", "| Your organization is out of usage credits. |"},
		{"after a blank full-width row", strings.Repeat(" ", 60) + "Your organization is out of usage credits."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			screen := c.spend + "\n" + pad(9) + claudeScreen("  ⎿  You've hit your limit · resets 3pm")
			code, out, errw := run(t, []string{"--agent", "claude", "--now", nowFlag, "--exit-code"}, screen, resume.Defaults(), nil)
			if code != exitSpend {
				t.Fatalf("exit %d, want %d (spend cap); stdout %q stderr %q", code, exitSpend, out, errw)
			}
			if first, _, _ := strings.Cut(out, "\n"); first != "spend cap: would not resume" {
				t.Fatalf("verdict %q, want a spend cap", first)
			}
		})
	}
}
