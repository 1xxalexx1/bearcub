package configwrite

import (
	"strings"
	"testing"
)

func mustPatch(t *testing.T, pre, post string) []patchHunk {
	t.Helper()
	hs, err := makePatch(pre, post)
	if err != nil {
		t.Fatalf("makePatch: %v", err)
	}
	return hs
}

// Every pair of texts must round-trip: the patch made from pre and post, once
// encoded and decoded again, turns post back into pre exactly.
func TestReversePatchRoundTrip(t *testing.T) {
	cases := []struct{ name, pre, post string }{
		{"same", "a\nb\n", "a\nb\n"},
		{"insert at end", "a\n", "a\nb\n"},
		{"insert at start", "b\n", "a\nb\n"},
		{"replace middle", "a\nb\nc\n", "a\nX\nc\n"},
		{"delete", "a\nb\nc\n", "a\nc\n"},
		{"empty to text", "", "x\n"},
		{"text to empty", "x\ny\n", ""},
		{"no final newline before", "a\nb", "a\nb\nc\n"},
		{"no final newline after", "a\nb\n", "a\nb"},
		{"two separated edits", "1\n2\n3\n4\n5\n6\n", "1\nX\n3\n4\nY\n6\n"},
		{"crlf and blank", "a\r\n\n\nb\n", "a\r\n\nQ\nb\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hs := mustPatch(t, c.pre, c.post)
			dec, err := decodePatch(string(encodePatch(hs)))
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			got, err := applyReverse(textSplitForTest(c.post), dec)
			if err != nil {
				t.Fatalf("applyReverse: %v", err)
			}
			if strings.Join(got, "") != c.pre {
				t.Fatalf("reverse gave %q, want %q", strings.Join(got, ""), c.pre)
			}
		})
	}
}

// A patch refuses lines that are not where it says they are.
func TestReversePatchRefusesMovedLines(t *testing.T) {
	hs := mustPatch(t, "a\n", "a\nb\n")
	if _, err := applyReverse([]string{"a\n", "c\n"}, hs); err == nil {
		t.Fatal("patch applied to lines it was not made for")
	}
}

// Secret-shaped text in either side of a patch is detected.
func TestPatchHoldsSecretDetectsBothSides(t *testing.T) {
	if !patchHoldsSecret(mustPatch(t, "x\n", "x\n"+bkToken+"\n")) {
		t.Fatal("secret in written lines not detected")
	}
	if !patchHoldsSecret(mustPatch(t, "x\n"+bkToken+"\n", "x\n")) {
		t.Fatal("secret in original lines not detected")
	}
	if patchHoldsSecret(mustPatch(t, "x\n", "x\ny\n")) {
		t.Fatal("ordinary text flagged as a secret")
	}
}

func textSplitForTest(s string) []string {
	var out []string
	for s != "" {
		l, rest := cutLine(s)
		out = append(out, l)
		s = rest
	}
	return out
}
