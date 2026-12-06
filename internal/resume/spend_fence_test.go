package resume

import "testing"

// HasSpend reads a billing line wherever it sits, fenced or not. A fence marker
// that scrolled off can make a real billing line look fenced, so fenced text
// counts: failing safe here means never typing into a billing wall.
func TestHasSpendReadsFencedCode(t *testing.T) {
	const line = "Spend limit reached."
	cases := []struct {
		name, text string
		want       bool
	}{
		{"backtick fence", "here is the log:\n```\n" + line + "\n```\nend", true},
		{"tilde fence", "~~~\n" + line + "\n~~~", true},
		{"indented fence", "  ```text\n  " + line + "\n  ```", true},
		{"outside a fence", "```\nexample\n```\n" + line, true},
		{"unclosed fence", "```\n" + line, true},
		{"mismatched fence", "```\nnote\n~~~\n" + line, true},
		// The review's bypass: the closing fence of an earlier block (its opener
		// scrolled off) reads as an opener, and the billing line sits inside it.
		{"scrolled opener bypass", "tail of a code block\r\n```\r\nSpend limit reached.\r\n```python\r\nprint(1)\r\n", true},
		{"no billing text", "```\nexample\n```\nall good", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := HasSpend("claude", c.text); got != c.want {
				t.Fatalf("HasSpend(%q) = %v, want %v", c.text, got, c.want)
			}
		})
	}
}
