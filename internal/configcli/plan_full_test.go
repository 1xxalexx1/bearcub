package configcli

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// plan caps each diff at 400 lines and says how to see the rest. --full
// prints every line.
func TestPlanFullPrintsEveryDiffLine(t *testing.T) {
	h := newHarness(t)
	var b strings.Builder
	b.WriteString("---\nname: big\n---\n")
	for i := 0; i < 500; i++ {
		fmt.Fprintf(&b, "rule %d\n", i)
	}
	h.put("home/.claude/skills/big/SKILL.md", b.String())
	h.mustRun("", false, "import", "--yes")
	// Import copied the skill; removing the target makes plan create it, so
	// the diff is one long insertion.
	if err := os.RemoveAll(h.abs("home/.claude/skills/big")); err != nil {
		t.Fatal(err)
	}

	code, capped := h.run("", false, "plan", "claude")
	if code != 2 {
		t.Fatalf("plan exit %d, want 2 (changes pending):\n%s", code, capped)
	}
	if strings.Contains(capped, "rule 499") || !strings.Contains(capped, "more diff lines not shown") {
		t.Fatalf("plan should cap the diff and say how to see all:\n%s", capped)
	}
	if !strings.Contains(capped, "plan --full") {
		t.Fatalf("cap notice does not name plan --full:\n%s", capped)
	}

	_, full := h.run("", false, "plan", "claude", "--full")
	if !strings.Contains(full, "rule 499") || strings.Contains(full, "more diff lines not shown") {
		t.Fatalf("plan --full must print every line:\n%s", full)
	}
}

// A masked line is named in the footer, and the footer says the written
// content is not masked.
func TestPlanFooterCountsMaskedLines(t *testing.T) {
	h := newHarness(t)
	h.put("home/.claude/CLAUDE.md", "api_key = \"not-a-real-key\"\n")
	h.mustRun("", false, "import", "--yes")
	_, out := h.run("", false, "plan", "claude")
	if !strings.Contains(out, "lines masked in this view; the written content is unmasked.") {
		t.Fatalf("plan footer missing the masking note:\n%s", out)
	}
}

// restore refuses a backup whose files were edited since, and names --force.
func TestRestoreRefusalNamesForce(t *testing.T) {
	h := newHarness(t)
	h.mustRun("", false, "import", "--yes")
	ts := backupTimestamp(t, h.mustRun("", false, "apply", "--yes"))
	h.put("home/.claude/CLAUDE.md", "edited by hand\n")
	code, out := h.run("", true, "restore", ts, "--yes")
	if code == 0 || !strings.Contains(out, "--force") {
		t.Fatalf("restore after an edit: exit %d\n%s", code, out)
	}
}
