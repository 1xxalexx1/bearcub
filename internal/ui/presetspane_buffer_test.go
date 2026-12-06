//go:build unix

package ui

import (
	"strings"
	"testing"
)

// TestPresetsInputBufferNeverReallocates: the typed key lives in one fixed
// buffer. Typing past the old growth points does not move it, and the cap
// refuses with a notice. Wipe zeroes the whole backing array, not only the
// used part.
func TestPresetsInputBufferNeverReallocates(t *testing.T) {
	var s presetsState
	s.add('a')
	full := s.input[:cap(s.input)]
	first := &full[0]
	for i := 0; i < 2*presetsMaxKey; i++ {
		s.add(rune('A' + i%26))
	}
	if len(s.input) != presetsMaxKey {
		t.Fatalf("len = %d, want the cap %d", len(s.input), presetsMaxKey)
	}
	if &s.input[0] != first {
		t.Fatal("typing reallocated the key buffer; old copies would stay unzeroed")
	}
	if !strings.Contains(s.notice, "longer than") {
		t.Fatalf("no notice when the cap is hit: %q", s.notice)
	}
	s.wipe()
	for i, r := range full {
		if r != 0 {
			t.Fatalf("backing array not zeroed at %d: %q", i, r)
		}
	}
	if s.input != nil {
		t.Fatal("wipe left the buffer in place")
	}
}
