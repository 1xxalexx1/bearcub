package configwrite

import (
	"fmt"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/sanitize"
	"github.com/1xxalexx1/bearcub/internal/textdiff"
)

const (
	// diffContext is the number of unchanged lines kept around each change.
	diffContext = 3
	// maxDiffLines caps the lines Diff returns. The rest are counted, not shown.
	maxDiffLines = 400
	// maxDiffInput caps each side. Larger inputs are reported without a diff.
	maxDiffInput = 2000
)

// Diff returns a unified diff of one change, for showing before Apply. It is
// capped: at most maxDiffLines lines are returned, and very large inputs get a
// one-line note instead of a diff. Sensitive lines (env values, secret-looking
// keys) are masked; see redact.go. Every line is then passed through
// sanitize.Redact for token shapes.
func Diff(c Change) string {
	text, _ := DiffView(c, false)
	return text
}

// DiffFull is Diff without the maxDiffLines cap. The input cap still applies:
// a file over maxDiffInput lines is not diffed at all.
func DiffFull(c Change) string {
	text, _ := DiffView(c, true)
	return text
}

// DiffView returns the masked diff for display and the number of its lines
// that masking changed. The written content is never masked. full lifts the
// line cap. The count lets the caller print an exact footer.
func DiffView(c Change, full bool) (string, int) {
	raw := diffText(c, full)
	if c.Kind == KindConflict || c.Kind == KindUnsupported {
		return raw, 0
	}
	masked := redactLines(textdiff.Redact(raw, c.Old, c.New))
	return masked, countChangedLines(raw, masked)
}

// countChangedLines counts the lines that differ between two renderings of
// the same diff.
func countChangedLines(before, after string) int {
	a, b := strings.SplitAfter(before, "\n"), strings.SplitAfter(after, "\n")
	n := 0
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			n++
		}
	}
	return n
}

// redactLines applies sanitize.Redact to each line of a rendered diff, so a
// token shape under a key that does not look secret is masked too. Each line
// is masked on its own, so a separator cannot join two lines into one match.
func redactLines(d string) string {
	lines := strings.SplitAfter(d, "\n")
	for i, l := range lines {
		lines[i] = sanitize.Redact(l)
	}
	return strings.Join(lines, "")
}

func diffText(c Change, full bool) string {
	switch c.Kind {
	case KindConflict:
		return fmt.Sprintf("# conflict: %s\n# %s\n", label(c), c.Reason)
	case KindUnsupported:
		return "# unsupported: " + c.Reason + "\n"
	}
	rel := strings.TrimPrefix(c.Path, "/")
	oldName, newName := "a/"+rel, "b/"+rel
	if c.Kind == KindCreate || c.Old == nil {
		oldName = "/dev/null"
	}
	if c.Kind == KindDelete || c.New == nil {
		newName = "/dev/null"
	}
	if c.Dir {
		return fmt.Sprintf("# remove empty directory %s\n", c.Path)
	}
	a, b := textdiff.Split(string(c.Old)), textdiff.Split(string(c.New))
	if len(a) > maxDiffInput || len(b) > maxDiffInput {
		return fmt.Sprintf("# diff not shown: %s is %d -> %d lines (limit %d; --full does not lift it)\n", c.Path, len(a), len(b), maxDiffInput)
	}
	body := textdiff.Render(textdiff.Hunks(a, b, diffContext))
	if body == "" {
		return ""
	}
	header := "--- " + oldName + "\n+++ " + newName + "\n"
	lines := strings.SplitAfter(body, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	if !full && len(lines) > maxDiffLines {
		return header + strings.Join(lines[:maxDiffLines], "") +
			fmt.Sprintf("... %d more diff lines not shown; `bearcub config plan --full` shows them\n", len(lines)-maxDiffLines)
	}
	return header + body
}
