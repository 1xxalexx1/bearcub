package layout

import (
	"math"
	"testing"
)

// TestNonFiniteRatioSplitsInHalf: NaN and Inf fail the 0 < ratio < 1 check and
// are treated as 0.5, as an unset ratio is.
func TestNonFiniteRatioSplitsInHalf(t *testing.T) {
	for _, r := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 0, 1, 2} {
		n := &Node{Dir: Vertical, Ratio: r, A: Leaf(1), B: Leaf(2)}
		if got := firstCells(n, 10); got != 5 {
			t.Errorf("ratio %v: firstCells = %d, want 5", r, got)
		}
	}
}
