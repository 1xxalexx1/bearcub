package mdlite

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

// Timing checks compare two sizes instead of reading one wall-clock number.
// The shape of the cost is what matters: a linear renderer takes about 4 times
// as long for 4 times the input, and a quadratic search about 16 times. A busy
// machine slows both sizes alike, so the ratio holds where an absolute bound
// does not. The absolute ceiling is only a backstop for a renderer that is
// slow at every size.
const (
	scaleSmall   = 50 << 10 // the input size N; the large size is 4N
	scaleMaxRate = 8        // time(4N) / time(N) must stay below this
	scaleCeiling = 2 * time.Second
)

// pathological returns inputs of n bytes built to make each unmatched opener
// scan far: many openers and no closers, or closers only at the very end.
func pathological(n int) map[string]string {
	rep := func(unit string) string { return strings.Repeat(unit, n/len(unit)) }
	return map[string]string{
		"star openers":      rep("*a "),
		"underscore":        rep("_a "),
		"double star":       rep("**a "),
		"backtick runs":     rep("`a "),
		"brackets no close": rep("[a "),
		"links no paren":    rep("[a](x "),
		"links long url":    rep("[a](") + ")",
		"alternating":       rep("*_`[ ") + "end",
	}
}

// bestOf is the fastest of five renders, so a one-off stall does not decide
// the measurement. A GC before each timed render keeps a collection from
// landing inside one of them.
func bestOf(src string) time.Duration {
	best := time.Duration(1 << 62)
	for run := 0; run < 5; run++ {
		runtime.GC()
		start := time.Now()
		Render(src, 80, plainStyles)
		best = min(best, time.Since(start))
	}
	return best
}

// checkScaling renders src at N and 4N bytes (build makes an input of a given
// size) and fails when the cost grows faster than linear. A violation is
// measured once more, and the check fails only when both measurements violate:
// a quadratic renderer shows about 16x both times, a noisy run does not.
func checkScaling(t *testing.T, name string, build func(n int) string) {
	t.Helper()
	var small, large time.Duration
	for attempt := 1; attempt <= 2; attempt++ {
		small, large = bestOf(build(scaleSmall)), bestOf(build(4*scaleSmall))
		ratio := float64(large) / float64(max(small, time.Microsecond))
		if large <= scaleCeiling && ratio < scaleMaxRate {
			return
		}
		if attempt == 1 {
			t.Logf("%s: first measurement over bounds (%v -> %v, %.1fx); measuring again", name, small, large, ratio)
		}
	}
	if large > scaleCeiling {
		t.Errorf("%s: %d KB took %v, want < %v", name, 4*scaleSmall>>10, large, scaleCeiling)
	}
	ratio := float64(large) / float64(max(small, time.Microsecond))
	if ratio >= scaleMaxRate {
		t.Errorf("%s: 4x the input took %.1fx the time (%v -> %v), want < %dx: the cost is not linear",
			name, ratio, small, large, scaleMaxRate)
	}
}

// TestPathologicalInputIsLinear: inputs of unmatched openers and closers at the
// very end must cost about linearly in their size. Shapes with many valid spans,
// which each cost a style render, are linear in their output, and the same
// ratio bound catches a return to quadratic search, which took seconds at 200KB.
func TestPathologicalInputIsLinear(t *testing.T) {
	if raceBuild {
		t.Skip("timing bounds do not hold under -race (3 to 5 times slower)")
	}
	Render("warm up the style renderer", 80, plainStyles) // one-time setup is not timed
	for name := range pathological(0) {
		checkScaling(t, name, func(n int) string { return pathological(n)[name] })
	}
}

func BenchmarkPathologicalInline(b *testing.B) {
	src := strings.Repeat("*a ", 60<<10/3)
	for i := 0; i < b.N; i++ {
		Render(src, 80, plainStyles)
	}
}
