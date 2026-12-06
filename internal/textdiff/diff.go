// Package textdiff computes line diffs: an LCS edit script, unified-style hunks
// with context, and the rendered text. It also masks secret-looking lines in
// a diff (redact.go). It is pure: no I/O and no UI. configwrite and the chat
// pane's tool-call diffs both use it.
package textdiff

import (
	"fmt"
	"strings"
)

// Line is one line of a hunk. Kind is ' ' for context, '-' for a removed line
// and '+' for an added line. Text keeps its trailing "\n" when the source line
// had one.
type Line struct {
	Kind byte
	Text string
}

// Hunk is one block of changes with its context. The start and count fields
// are 1-based line numbers on each side, as in a unified diff header.
type Hunk struct {
	OldStart, OldLen int
	NewStart, NewLen int
	Lines            []Line
}

// Header returns the "@@ -a,b +c,d @@" line for the hunk, without a newline.
func (h Hunk) Header() string {
	return fmt.Sprintf("@@ -%s +%s @@", rangeText(h.OldStart, h.OldLen), rangeText(h.NewStart, h.NewLen))
}

// Split returns the lines of s, each keeping its trailing "\n" (the last line
// keeps none when s does not end with one). An empty s has no lines.
func Split(s string) []string {
	if s == "" {
		return nil
	}
	out := strings.SplitAfter(s, "\n")
	if out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// Hunks returns the changes between a and b, with context unchanged lines
// around each run of changes. Runs closer than 2*context lines share a hunk.
// It returns nil when a and b are equal. The LCS table is O(len(a)*len(b)), so
// callers cap their inputs.
func Hunks(a, b []string, context int) []Hunk {
	ops := lcsDiff(a, b)
	var changed []int
	for k, o := range ops {
		if o.kind != ' ' {
			changed = append(changed, k)
		}
	}
	var hunks []Hunk
	k := 0
	for k < len(changed) {
		start := changed[k] - context
		if start < 0 {
			start = 0
		}
		end := changed[k] + 1
		// Extend the hunk while the next change is within the context window.
		for k+1 < len(changed) && changed[k+1]-context <= end+context-1 {
			k++
			end = changed[k] + 1
		}
		end += context
		if end > len(ops) {
			end = len(ops)
		}
		oldStart, newStart, oldLen, newLen := hunkCounts(ops, start, end)
		h := Hunk{OldStart: oldStart, OldLen: oldLen, NewStart: newStart, NewLen: newLen}
		for _, o := range ops[start:end] {
			h.Lines = append(h.Lines, Line{Kind: o.kind, Text: o.text})
		}
		hunks = append(hunks, h)
		k++
	}
	return hunks
}

// Render formats hunks as unified diff text: each hunk's header line, then its
// lines. A line without a final newline gets the "\ No newline at end of file"
// marker. The file headers ("--- a", "+++ b") are the caller's to add.
func Render(hunks []Hunk) string {
	var buf strings.Builder
	for _, h := range hunks {
		buf.WriteString(h.Header())
		buf.WriteByte('\n')
		for _, l := range h.Lines {
			text := l.Text
			if !strings.HasSuffix(text, "\n") {
				text += "\n\\ No newline at end of file\n"
			}
			buf.WriteByte(l.Kind)
			buf.WriteString(text)
		}
	}
	return buf.String()
}

type op struct {
	kind byte
	text string
}

// lcsDiff returns an edit script from a to b using a longest common
// subsequence table.
func lcsDiff(a, b []string) []op {
	n, m := len(a), len(b)
	// table[i][j] is the LCS length of a[i:] and b[j:].
	table := make([][]int32, n+1)
	for i := range table {
		table[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				table[i][j] = table[i+1][j+1] + 1
			} else if table[i+1][j] >= table[i][j+1] {
				table[i][j] = table[i+1][j]
			} else {
				table[i][j] = table[i][j+1]
			}
		}
	}
	var out []op
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			out = append(out, op{' ', a[i]})
			i++
			j++
		case table[i+1][j] >= table[i][j+1]:
			out = append(out, op{'-', a[i]})
			i++
		default:
			out = append(out, op{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, op{'-', a[i]})
	}
	for ; j < m; j++ {
		out = append(out, op{'+', b[j]})
	}
	return out
}

// hunkCounts returns the 1-based start line and line count of each side for
// ops[start:end].
func hunkCounts(ops []op, start, end int) (oldStart, newStart, oldLen, newLen int) {
	oldLine, newLine := 1, 1
	for _, o := range ops[:start] {
		if o.kind != '+' {
			oldLine++
		}
		if o.kind != '-' {
			newLine++
		}
	}
	oldStart, newStart = oldLine, newLine
	for _, o := range ops[start:end] {
		if o.kind != '+' {
			oldLen++
		}
		if o.kind != '-' {
			newLen++
		}
	}
	return
}

func rangeText(start, n int) string {
	if n == 1 {
		return fmt.Sprintf("%d", start)
	}
	return fmt.Sprintf("%d,%d", start, n)
}
