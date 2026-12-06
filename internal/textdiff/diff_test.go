package textdiff

import (
	"strings"
	"testing"
)

func TestHunksEqualInputsGiveNoHunks(t *testing.T) {
	if h := Hunks(Split("a\nb\n"), Split("a\nb\n"), 2); h != nil {
		t.Fatalf("equal inputs gave hunks: %v", h)
	}
}

func TestHunksKeepContextAndNumbers(t *testing.T) {
	var a, b []string
	for i := 0; i < 20; i++ {
		a = append(a, "same\n")
	}
	a[10], b = "old\n", nil
	b = append(b, a...)
	b[10] = "new\n"
	hunks := Hunks(a, b, 2)
	if len(hunks) != 1 {
		t.Fatalf("want one hunk, got %d", len(hunks))
	}
	h := hunks[0]
	if h.Header() != "@@ -9,5 +9,5 @@" {
		t.Fatalf("header = %q", h.Header())
	}
	if len(h.Lines) != 6 || h.Lines[2].Kind != '-' || h.Lines[3].Kind != '+' {
		t.Fatalf("lines = %+v", h.Lines)
	}
}

func TestHunksSplitFarApartChanges(t *testing.T) {
	var a, b []string
	for i := 0; i < 30; i++ {
		a = append(a, "x\n")
		b = append(b, "x\n")
	}
	a[2], b[2] = "p\n", "q\n"
	a[27], b[27] = "p\n", "q\n"
	if n := len(Hunks(a, b, 2)); n != 2 {
		t.Fatalf("far-apart changes should be two hunks, got %d", n)
	}
}

func TestRenderMarksMissingFinalNewline(t *testing.T) {
	out := Render(Hunks(Split("a"), Split("b"), 0))
	if !strings.Contains(out, "-a\n\\ No newline at end of file\n") || !strings.Contains(out, "+b\n") {
		t.Fatalf("render = %q", out)
	}
}
