package layout

import "testing"

// widthOf returns the rect width of pane id when root fills b.
func widthOf(root *Node, b Rect, id int) int { return Rects(root, b)[id].W }

func heightOf(root *Node, b Rect, id int) int { return Rects(root, b)[id].H }

func TestResizeRightGrowsLeftPaneByFivePercent(t *testing.T) {
	root := build(t, step{1, Vertical, 2}) // 1 | 2, 80 wide: divider at 40
	next, ok := Resize(root, screen, 1, Right)
	if !ok {
		t.Fatal("resize right of the left pane was refused")
	}
	// 5% of 80 is 4 cells.
	if got := widthOf(next, screen, 1); got != 44 {
		t.Fatalf("left pane width = %d, want 44", got)
	}
	if got := widthOf(next, screen, 2); got != 37 {
		t.Fatalf("right pane width = %d, want 37 (shared column)", got)
	}
	if root.Ratio != 0.5 {
		t.Fatal("Resize must not change the tree it was given")
	}
}

func TestResizeLeftFromRightPaneShrinksTheSplit(t *testing.T) {
	root := build(t, step{1, Vertical, 2})
	next, ok := Resize(root, screen, 2, Left)
	if !ok {
		t.Fatal("resize left of the right pane was refused")
	}
	// The divider moves left by 4 cells: the right pane gets 4 more.
	if got := widthOf(next, screen, 2); got != 45 {
		t.Fatalf("right pane width = %d, want 45", got)
	}
	if got := widthOf(next, screen, 1); got != 36 {
		t.Fatalf("left pane width = %d, want 36", got)
	}
}

func TestResizeWrongSideOrAxisIsNoOp(t *testing.T) {
	root := build(t, step{1, Vertical, 2})
	if _, ok := Resize(root, screen, 2, Right); ok {
		t.Fatal("the right pane touches the screen edge: growing right must be a no-op")
	}
	if _, ok := Resize(root, screen, 1, Left); ok {
		t.Fatal("the left pane touches the screen edge: growing left must be a no-op")
	}
	if _, ok := Resize(root, screen, 1, Up); ok {
		t.Fatal("a vertical split has no divider above or below")
	}
	if _, ok := Resize(Leaf(1), screen, 1, Right); ok {
		t.Fatal("a single pane cannot resize")
	}
}

func TestResizeUsesNearestAncestorOnThatAxis(t *testing.T) {
	// 1 | (2 over 3): pane 2 grows down inside the horizontal split, the
	// vertical split outside it is not touched.
	root := build(t, step{1, Vertical, 2}, step{2, Horizontal, 3})
	before := Rects(root, screen)
	next, ok := Resize(root, screen, 2, Down)
	if !ok {
		t.Fatal("resize down was refused")
	}
	after := Rects(next, screen)
	if after[1] != before[1] {
		t.Fatalf("pane 1 moved: %v -> %v", before[1], after[1])
	}
	if after[2].H <= before[2].H {
		t.Fatalf("pane 2 height %d -> %d, want it to grow", before[2].H, after[2].H)
	}
	// Pane 3 is the bottom of the inner split, so pane 2 growing down is
	// the only thing that moves; pane 3 shrinks by the same amount.
	if after[3].H != before[3].H-(after[2].H-before[2].H) {
		t.Fatalf("pane 3 height %d -> %d does not match pane 2's growth", before[3].H, after[3].H)
	}
}

func TestResizeFallsBackToOuterSplitWhenInnerHasNoDividerOnThatSide(t *testing.T) {
	// (1 over 2) | 3: pane 2 is at the bottom of its split, so growing
	// down has no divider; growing right uses the outer vertical split.
	root := build(t, step{1, Vertical, 3}, step{1, Horizontal, 2})
	if _, ok := Resize(root, screen, 2, Down); ok {
		t.Fatal("pane 2 touches the bottom edge: growing down must be a no-op")
	}
	next, ok := Resize(root, screen, 2, Right)
	if !ok {
		t.Fatal("growing right should move the outer divider")
	}
	if got := widthOf(next, screen, 2); got != 44 {
		t.Fatalf("pane 2 width = %d, want 44", got)
	}
}

func TestResizeHorizontalAxis(t *testing.T) {
	root := build(t, step{1, Horizontal, 2}) // 24 high: divider at 12
	next, ok := Resize(root, screen, 1, Down)
	if !ok {
		t.Fatal("grow down was refused")
	}
	// 5% of 24 is 1.2, rounded to 1 cell.
	if got := heightOf(next, screen, 1); got != 13 {
		t.Fatalf("top pane height = %d, want 13", got)
	}
	next, ok = Resize(next, screen, 2, Up)
	if !ok {
		t.Fatal("grow up was refused")
	}
	if got := heightOf(next, screen, 1); got != 12 {
		t.Fatalf("top pane height = %d after grow up, want 12", got)
	}
}

func TestResizeStopsAtMinSize(t *testing.T) {
	root := build(t, step{1, Vertical, 2})
	cur := root
	steps := 0
	for {
		next, ok := Resize(cur, screen, 1, Right)
		if !ok {
			break
		}
		cur = next
		steps++
		if steps > 100 {
			t.Fatal("resize never stopped")
		}
	}
	if got := widthOf(cur, screen, 2); got != MinSize {
		t.Fatalf("right pane width = %d at the limit, want MinSize %d", got, MinSize)
	}
	if _, ok := Resize(cur, screen, 1, Right); ok {
		t.Fatal("at the limit a further resize must be a no-op")
	}
	if !Fits(cur, screen) {
		t.Fatal("resizing to the limit must keep every pane at MinSize")
	}
}

func TestResizeCutsStepShortAtMinSize(t *testing.T) {
	// 5% of 20 is 1 cell. Pane 2 grows left until pane 1 is down to
	// MinSize, which leaves pane 2 with 20-MinSize+1 = 18 cells.
	small := Rect{W: 20, H: 5}
	root := build(t, step{1, Vertical, 2})
	cur := root
	for {
		next, ok := Resize(cur, small, 2, Left)
		if !ok {
			break
		}
		cur = next
	}
	if got := widthOf(cur, small, 1); got != MinSize {
		t.Fatalf("pane 1 width = %d, want MinSize %d", got, MinSize)
	}
	if got := widthOf(cur, small, 2); got != 18 {
		t.Fatalf("pane 2 width = %d, want 18", got)
	}
}

func TestResizeRefusedWhenNoRoomForBothPanes(t *testing.T) {
	tiny := Rect{W: 4, H: 5} // 2*MinSize-1 = 5 cannot fit in 4
	root := build(t, step{1, Vertical, 2})
	if _, ok := Resize(root, tiny, 1, Right); ok {
		t.Fatal("a split too small for two MinSize panes must not move")
	}
}

func TestEqualizeGivesEqualSharesToAChain(t *testing.T) {
	// Three panes in a row, built as 1 | (2 | 3) with the default 0.5 ratios:
	// after equalising, each should get a third of the width.
	root := build(t, step{1, Vertical, 2}, step{2, Vertical, 3})
	root = Equalize(root, screen)
	rects := Rects(root, screen)
	for _, id := range []int{1, 2, 3} {
		if got := rects[id].W; got < 26 || got > 28 {
			t.Fatalf("pane %d width = %d, want about 80/3 (26..28)", id, got)
		}
	}
	if !Fits(root, screen) {
		t.Fatal("equalised layout does not fit")
	}
	coverage(t, rects, screen)
}

func TestEqualizeAfterResizeRestoresEvenSplit(t *testing.T) {
	root := build(t, step{1, Vertical, 2})
	root, _ = Resize(root, screen, 1, Right)
	root, _ = Resize(root, screen, 1, Right)
	root = Equalize(root, screen)
	if got := widthOf(root, screen, 1); got != 40 {
		t.Fatalf("left pane width = %d after equalise, want 40", got)
	}
}

func TestEqualizeKeepsMinSize(t *testing.T) {
	// Equal shares of a 10-wide screen would be 5 and 5 with a shared
	// column, both above MinSize; a 3-leaf chain in 8 cells cannot meet
	// MinSize for all, so the result must still split without panicking.
	small := Rect{W: 8, H: 4}
	root := build(t, step{1, Vertical, 2}, step{2, Vertical, 3})
	root = Equalize(root, small)
	coverage(t, Rects(root, small), small)
}

func TestEqualizeLeafIsUnchanged(t *testing.T) {
	leaf := Leaf(7)
	if got := Equalize(leaf, screen); got != leaf {
		t.Fatal("equalising a single pane must return it unchanged")
	}
}
