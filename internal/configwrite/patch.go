package configwrite

// Reverse patches. A backup of an updated file does not copy the file. It
// stores only the lines Apply changed, with no context, plus where they sit in
// the file after the apply. Everything bearcub did not touch, including any
// credential outside its regions, is never copied. Restore uses the patch to
// turn the post-apply file back into the original.
//
// Format (raw bytes, one hunk after another):
//
//	bearcub-reverse-patch 1
//	@@ at=<0-based line of the first written line> old=<n> new=<m> @@
//	-<original line>      (n lines)
//	+<written line>       (m lines)
//
// A line without a final newline is followed by "\ No newline at end of file".

import (
	"errors"
	"fmt"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/agentconfig"
	"github.com/1xxalexx1/bearcub/internal/textdiff"
)

const (
	patchHeader   = "bearcub-reverse-patch 1\n"
	patchNoNL     = "\\ No newline at end of file\n"
	patchSuffix   = ".patch"
	patchFormatV2 = 2
)

// patchHunk is one run of changed lines. At indexes the post-apply file.
type patchHunk struct {
	At       int
	Written  []string
	Original []string
}

// makePatch returns the hunks that turn post back into pre. Common leading and
// trailing lines are cut first, so only the changed middle is compared. The
// middle is what the LCS table is built from, so it is capped: when both sides
// of the middle are longer than maxDiffInput lines, makePatch refuses with an
// error and nothing is built. A pure insertion or deletion needs no table and is
// never refused.
func makePatch(pre, post string) ([]patchHunk, error) {
	a, b := textdiff.Split(pre), textdiff.Split(post)
	p := 0
	for p < len(a) && p < len(b) && a[p] == b[p] {
		p++
	}
	s := 0
	for s < len(a)-p && s < len(b)-p && a[len(a)-1-s] == b[len(b)-1-s] {
		s++
	}
	am, bm := a[p:len(a)-s], b[p:len(b)-s]
	if len(am) > maxDiffInput && len(bm) > 0 || len(bm) > maxDiffInput && len(am) > 0 {
		return nil, fmt.Errorf("configwrite: a change of %d lines replaces %d lines; over the %d-line diff limit, so not written", len(bm), len(am), maxDiffInput)
	}
	var out []patchHunk
	for _, h := range textdiff.Hunks(am, bm, 1) {
		pos := h.NewStart - 1 + p
		open := false
		for _, l := range h.Lines {
			if l.Kind == ' ' {
				open = false
				pos++
				continue
			}
			if !open {
				out = append(out, patchHunk{At: pos})
				open = true
			}
			cur := &out[len(out)-1]
			if l.Kind == '+' {
				cur.Written = append(cur.Written, l.Text)
				pos++
			} else {
				cur.Original = append(cur.Original, l.Text)
			}
		}
	}
	return out, nil
}

// changeHunks returns the reverse patch hunks for one change, as Apply and Plan
// compute them: from the old bytes to the new ones, or to nothing for a delete.
func changeHunks(c Change) ([]patchHunk, error) {
	post := ""
	if c.Kind != KindDelete {
		post = string(c.New)
	}
	return makePatch(string(c.Old), post)
}

// patchHoldsSecret reports whether any hunk's written or original lines hold a
// secret, by the same detector the importer uses (agentconfig.SecretLine). Each
// side of a hunk is checked as one text, so a PEM block inside a hunk is seen
// whole. Such a patch is never written to a backup.
func patchHoldsSecret(hs []patchHunk) bool {
	for _, h := range hs {
		for _, group := range [][]string{h.Written, h.Original} {
			if _, found := agentconfig.SecretLine("", []byte(strings.Join(group, ""))); found {
				return true
			}
		}
	}
	return false
}

func encodePatch(hs []patchHunk) []byte {
	var b strings.Builder
	b.WriteString(patchHeader)
	for _, h := range hs {
		fmt.Fprintf(&b, "@@ at=%d old=%d new=%d @@\n", h.At, len(h.Original), len(h.Written))
		for _, l := range h.Original {
			writePatchLine(&b, '-', l)
		}
		for _, l := range h.Written {
			writePatchLine(&b, '+', l)
		}
	}
	return []byte(b.String())
}

func writePatchLine(b *strings.Builder, tag byte, l string) {
	b.WriteByte(tag)
	b.WriteString(l)
	if !strings.HasSuffix(l, "\n") {
		b.WriteString("\n" + patchNoNL)
	}
}

// decodePatch parses encodePatch output. It refuses anything it does not
// fully understand.
func decodePatch(data string) ([]patchHunk, error) {
	if !strings.HasPrefix(data, patchHeader) {
		return nil, errors.New("unknown patch format")
	}
	rest := data[len(patchHeader):]
	var out []patchHunk
	for rest != "" {
		var head string
		head, rest = cutLine(rest)
		var at, old, nw int
		if _, err := fmt.Sscanf(strings.TrimSuffix(head, "\n"), "@@ at=%d old=%d new=%d @@", &at, &old, &nw); err != nil || at < 0 || old < 0 || nw < 0 {
			return nil, errors.New("malformed patch hunk header")
		}
		h := patchHunk{At: at}
		for i := 0; i < old+nw; i++ {
			tag := byte('-')
			if i >= old {
				tag = '+'
			}
			var line string
			var err error
			line, rest, err = readPatchLine(rest, tag)
			if err != nil {
				return nil, err
			}
			if tag == '-' {
				h.Original = append(h.Original, line)
			} else {
				h.Written = append(h.Written, line)
			}
		}
		out = append(out, h)
	}
	return out, nil
}

// cutLine returns the first line of s (with its newline) and the rest.
func cutLine(s string) (string, string) {
	i := strings.IndexByte(s, '\n')
	if i < 0 {
		return s, ""
	}
	return s[:i+1], s[i+1:]
}

func readPatchLine(rest string, tag byte) (string, string, error) {
	if rest == "" {
		return "", "", errors.New("truncated patch")
	}
	raw, next := cutLine(rest)
	if raw[0] != tag {
		return "", "", errors.New("malformed patch line")
	}
	content := raw[1:]
	if strings.HasPrefix(next, patchNoNL) {
		content = strings.TrimSuffix(content, "\n")
		next = next[len(patchNoNL):]
	}
	return content, next, nil
}

// applyReverse turns the post-apply lines back into the original. Each hunk
// must find its written lines at its recorded offset, or the whole patch is
// refused and nothing is returned.
func applyReverse(lines []string, hs []patchHunk) ([]string, error) {
	out := append([]string(nil), lines...)
	for i := len(hs) - 1; i >= 0; i-- {
		h := hs[i]
		end := h.At + len(h.Written)
		if h.At < 0 || end > len(out) || !equalLines(out[h.At:end], h.Written) {
			return nil, fmt.Errorf("the lines bearcub wrote are not at line %d any more", h.At+1)
		}
		res := make([]string, 0, len(out)-len(h.Written)+len(h.Original))
		res = append(res, out[:h.At]...)
		res = append(res, h.Original...)
		res = append(res, out[end:]...)
		out = res
	}
	return out, nil
}

func equalLines(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
