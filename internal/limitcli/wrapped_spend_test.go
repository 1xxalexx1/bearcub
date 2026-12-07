package limitcli

import (
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/resume"
)

// A spend line that a 28-column pane soft-wrapped, drawn in the status area
// under a usage copy, is a spend cap with --width 28 (the spend wall is read over
// the joined lines, as the pane reads it), and exits 4.
func TestPTYWrappedSpendReadWithWidthIsSpendCap(t *testing.T) {
	const spend = "Error: your API key has reached its spend limit for this project"
	var rows []string
	for r := []rune(spend); len(r) > 0; {
		n := min(28, len(r))
		rows = append(rows, string(r[:n]))
		r = r[n:]
	}
	screen := claudeScreen("You've hit your limit · resets 3pm\n" + strings.Join(rows, "\n"))
	code, out, errw := run(t, []string{"--agent", "claude", "--now", nowFlag, "--width", "28", "--exit-code"}, screen, resume.Defaults(), nil)
	if code != exitSpend {
		t.Fatalf("exit %d, want %d (spend cap); stdout %q stderr %q", code, exitSpend, out, errw)
	}
	if first, _, _ := strings.Cut(out, "\n"); !strings.Contains(first, "spend cap") {
		t.Fatalf("verdict %q, want a spend cap", first)
	}
}
