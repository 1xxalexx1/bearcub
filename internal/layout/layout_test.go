package layout

import (
	"reflect"
	"testing"
)

var screen = Rect{W: 80, H: 24}

// build splits the tree as the UI does: each new pane goes into the second
// half of the split.
type step struct {
	target int
	dir    Dir
	newID  int
}

func build(t *testing.T, steps ...step) *Node {
	t.Helper()
	root := Leaf(1)
	for _, s := range steps {
		var ok bool
		root, ok = Split(root, s.target, s.dir, s.newID)
		if !ok {
			t.Fatalf("split %d failed", s.target)
		}
	}
	return root
}

func TestSplitLeafMakesTwoPanesInOrder(t *testing.T) {
	root, ok := Split(Leaf(1), 1, Vertical, 2)
	if !ok {
		t.Fatal("split of the only pane failed")
	}
	if got := Leaves(root); !reflect.DeepEqual(got, []int{1, 2}) {
		t.Fatalf("leaves = %v, want [1 2]", got)
	}
	if root.Dir != Vertical || root.Ratio != 0.5 {
		t.Fatalf("split = dir %v ratio %v, want vertical 0.5", root.Dir, root.Ratio)
	}
}

func TestSplitUnknownPaneFails(t *testing.T) {
	root := Leaf(1)
	got, ok := Split(root, 9, Horizontal, 2)
	if ok || got != root {
		t.Fatal("splitting an unknown pane must not change the tree")
	}
}

func TestSplitNestedKeepsSiblingsAndDirections(t *testing.T) {
	root := build(t, step{1, Vertical, 2}, step{2, Horizontal, 3})
	if got := Leaves(root); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Fatalf("leaves = %v, want [1 2 3]", got)
	}
	if root.Dir != Vertical || root.B.Dir != Horizontal {
		t.Fatalf("directions = %v/%v, want vertical then horizontal", root.Dir, root.B.Dir)
	}
}

func TestRectsSingleLeafFillsBounds(t *testing.T) {
	got := Rects(Leaf(1), screen)
	if want := map[int]Rect{1: screen}; !reflect.DeepEqual(got, want) {
		t.Fatalf("rects = %v, want %v", got, want)
	}
}

func TestRectsVerticalSplitSharesOneColumn(t *testing.T) {
	root := build(t, step{1, Vertical, 2})
	got := Rects(root, screen)
	// 80 columns, ratio 0.5: first pane 40 wide (0..39), second 41 wide
	// (39..79). Column 39 is the shared border.
	if got[1] != (Rect{X: 0, Y: 0, W: 40, H: 24}) {
		t.Fatalf("pane 1 = %+v", got[1])
	}
	if got[2] != (Rect{X: 39, Y: 0, W: 41, H: 24}) {
		t.Fatalf("pane 2 = %+v", got[2])
	}
}

func TestRectsHorizontalSplitSharesOneRow(t *testing.T) {
	root := build(t, step{1, Horizontal, 2})
	got := Rects(root, Rect{W: 80, H: 23})
	// 23 rows: first pane 12 tall (0..11), second 12 tall (11..22).
	if got[1] != (Rect{X: 0, Y: 0, W: 80, H: 12}) {
		t.Fatalf("pane 1 = %+v", got[1])
	}
	if got[2] != (Rect{X: 0, Y: 11, W: 80, H: 12}) {
		t.Fatalf("pane 2 = %+v", got[2])
	}
}

// coverage checks that every cell of b belongs to some pane rect and that
// every rect stays inside b.
func coverage(t *testing.T, rects map[int]Rect, b Rect) {
	t.Helper()
	seen := make([][]bool, b.H)
	for y := range seen {
		seen[y] = make([]bool, b.W)
	}
	for id, r := range rects {
		if r.X < b.X || r.Y < b.Y || r.X+r.W > b.X+b.W || r.Y+r.H > b.Y+b.H {
			t.Fatalf("pane %d rect %+v is outside %+v", id, r, b)
		}
		for y := r.Y; y < r.Y+r.H; y++ {
			for x := r.X; x < r.X+r.W; x++ {
				seen[y-b.Y][x-b.X] = true
			}
		}
	}
	for y := range seen {
		for x := range seen[y] {
			if !seen[y][x] {
				t.Fatalf("cell (%d,%d) belongs to no pane", x, y)
			}
		}
	}
}

func TestRectsCoverBoundsForSeveralLayouts(t *testing.T) {
	layouts := map[string]*Node{
		"one":        Leaf(1),
		"vertical":   build(t, step{1, Vertical, 2}),
		"horizontal": build(t, step{1, Horizontal, 2}),
		"grid": build(t,
			step{1, Vertical, 2}, step{1, Horizontal, 3}, step{2, Horizontal, 4}),
		"deep": build(t,
			step{1, Vertical, 2}, step{2, Vertical, 3}, step{3, Horizontal, 4}, step{1, Horizontal, 5}),
	}
	for name, root := range layouts {
		for _, b := range []Rect{screen, {X: 3, Y: 2, W: 100, H: 30}, {W: 23, H: 9}} {
			t.Run(name, func(t *testing.T) {
				coverage(t, Rects(root, b), b)
			})
		}
	}
}

func TestRemoveSiblingTakesSpace(t *testing.T) {
	root := build(t, step{1, Vertical, 2})
	got, ok := Remove(root, 2)
	if !ok {
		t.Fatal("remove of pane 2 failed")
	}
	if !got.IsLeaf() || got.ID != 1 {
		t.Fatalf("after removing 2 the tree should be the leaf 1, got %+v", got)
	}
	if r := Rects(got, screen)[1]; r != screen {
		t.Fatalf("pane 1 should take the whole screen, got %+v", r)
	}
}

func TestRemoveDeepLeafKeepsOtherSplits(t *testing.T) {
	root := build(t, step{1, Vertical, 2}, step{2, Horizontal, 3})
	got, ok := Remove(root, 3)
	if !ok {
		t.Fatal("remove of pane 3 failed")
	}
	if want := []int{1, 2}; !reflect.DeepEqual(Leaves(got), want) {
		t.Fatalf("leaves = %v, want %v", Leaves(got), want)
	}
	if got.Dir != Vertical || !got.B.IsLeaf() || got.B.ID != 2 {
		t.Fatalf("pane 2 should replace the horizontal split, got %+v", got.B)
	}
	// The original tree is untouched.
	if want := []int{1, 2, 3}; !reflect.DeepEqual(Leaves(root), want) {
		t.Fatalf("input tree changed: %v", Leaves(root))
	}
}

func TestRemoveRefusesLastPaneAndUnknownIDs(t *testing.T) {
	if _, ok := Remove(Leaf(1), 1); ok {
		t.Fatal("the only pane must not be removable")
	}
	root := build(t, step{1, Vertical, 2})
	if _, ok := Remove(root, 9); ok {
		t.Fatal("unknown pane must not be removable")
	}
}

func TestNeighborGrid(t *testing.T) {
	// 1 | 2 on top, 3 | 4 below 1 and 2 (stacked on the left/right halves).
	root := build(t,
		step{1, Vertical, 2}, step{1, Horizontal, 3}, step{2, Horizontal, 4})
	cases := []struct {
		from int
		dir  Direction
		want int
		ok   bool
	}{
		{1, Right, 2, true},
		{1, Down, 3, true},
		{2, Left, 1, true},
		{2, Down, 4, true},
		{3, Right, 4, true},
		{4, Left, 3, true},
		{4, Up, 2, true},
		{3, Up, 1, true},
		{1, Left, 0, false},
		{1, Up, 0, false},
		{4, Right, 0, false},
		{4, Down, 0, false},
	}
	for _, c := range cases {
		got, ok := Neighbor(root, screen, c.from, c.dir)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("neighbor of %d dir %v = (%d, %v), want (%d, %v)",
				c.from, c.dir, got, ok, c.want, c.ok)
		}
	}
}

func TestNeighborTieGoesToTopMost(t *testing.T) {
	// Pane 1 is the full left column. The right column is split into 2 (top)
	// and 3 (bottom), 12 rows each on a 23-row screen. Both share 12 rows of
	// pane 1's right edge, so the top one wins. From 3, going left reaches 1.
	root := build(t, step{1, Vertical, 2}, step{2, Horizontal, 3})
	b := Rect{W: 80, H: 23}
	if got, ok := Neighbor(root, b, 1, Right); !ok || got != 2 {
		t.Fatalf("right of 1 = (%d, %v), want (2, true)", got, ok)
	}
	if got, ok := Neighbor(root, b, 3, Left); !ok || got != 1 {
		t.Fatalf("left of 3 = (%d, %v), want (1, true)", got, ok)
	}
}

func TestNeighborIgnoresMissingPane(t *testing.T) {
	if _, ok := Neighbor(Leaf(1), screen, 7, Left); ok {
		t.Fatal("unknown focus must have no neighbor")
	}
}

func TestZoomedGivesFocusedPaneAllBounds(t *testing.T) {
	root := build(t, step{1, Vertical, 2})
	got := Zoomed(root, screen, 2)
	if want := map[int]Rect{2: screen}; !reflect.DeepEqual(got, want) {
		t.Fatalf("zoomed = %v, want %v", got, want)
	}
	if got := Zoomed(root, screen, 9); !reflect.DeepEqual(got, Rects(root, screen)) {
		t.Fatalf("zoom of an unknown pane should return the normal rects, got %v", got)
	}
}

func TestFitsRejectsTooSmallPanes(t *testing.T) {
	if !Fits(Leaf(1), Rect{W: 3, H: 3}) {
		t.Fatal("one pane of MinSize must fit")
	}
	// 4 wide split vertically gives 2 + 3 columns: the first is too narrow.
	narrow := build(t, step{1, Vertical, 2})
	if Fits(narrow, Rect{W: 4, H: 10}) {
		t.Fatal("a 4-wide vertical split must not fit")
	}
	if !Fits(narrow, Rect{W: 5, H: 10}) {
		t.Fatal("a 5-wide vertical split should fit (3 + 3)")
	}
	stacked := build(t, step{1, Horizontal, 2})
	// 4 tall stacked gives 2 + 3 rows: the first is too short.
	if Fits(stacked, Rect{W: 80, H: 4}) {
		t.Fatal("a 4-tall horizontal split must not fit")
	}
	if !Fits(stacked, Rect{W: 80, H: 5}) {
		t.Fatal("a 5-tall horizontal split should fit (3 + 3)")
	}
}
