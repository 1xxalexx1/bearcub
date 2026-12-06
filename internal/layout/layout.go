// Package layout is the pure geometry of the pane tree: where each pane sits
// on the screen, how a split or a close changes that, and which pane is next
// in a direction. It has no Bubble Tea, PTY or drawing code.
//
// The tree is binary. A leaf is a pane; a split has two children and a
// direction. Borders are shared: two panes that touch share the one cell
// column (or row) on their common edge. A pane's rect includes its own border
// on all four sides, so the inside of a pane is (W-2) x (H-2) cells.
package layout

import "math"

// MinSize is the smallest rect width and height that still leaves one cell of
// content inside the border.
const MinSize = 3

// Rect is a screen area in cells. X and Y are the top-left corner.
type Rect struct{ X, Y, W, H int }

// Dir is the direction of a split's divider.
type Dir int

const (
	// Vertical puts the halves side by side, with a vertical divider.
	Vertical Dir = iota
	// Horizontal stacks the halves, with a horizontal divider.
	Horizontal
)

// Direction is a focus move.
type Direction int

const (
	Left Direction = iota
	Right
	Up
	Down
)

// Node is a leaf (A and B nil, ID set) or a split (Dir, Ratio, A and B set).
// Functions here never change a tree they are given; they return a new one
// that shares the untouched subtrees.
type Node struct {
	ID    int     // pane ID, leaves only
	Dir   Dir     // splits only
	Ratio float64 // share of the first half, splits only; <=0 or >=1 means 0.5
	A, B  *Node   // splits only
}

// Leaf returns a single-pane tree.
func Leaf(id int) *Node { return &Node{ID: id} }

// IsLeaf reports whether n is a pane rather than a split.
func (n *Node) IsLeaf() bool { return n.A == nil }

// Split replaces the leaf id with a split whose halves are the old pane (first)
// and newID (second). It returns false if id is not a leaf of root. newID must
// not already be in the tree.
func Split(root *Node, id int, dir Dir, newID int) (*Node, bool) {
	if root.IsLeaf() {
		if root.ID != id {
			return root, false
		}
		return &Node{Dir: dir, Ratio: 0.5, A: Leaf(id), B: Leaf(newID)}, true
	}
	if a, ok := Split(root.A, id, dir, newID); ok {
		return &Node{Dir: root.Dir, Ratio: root.Ratio, A: a, B: root.B}, true
	}
	if b, ok := Split(root.B, id, dir, newID); ok {
		return &Node{Dir: root.Dir, Ratio: root.Ratio, A: root.A, B: b}, true
	}
	return root, false
}

// Remove closes leaf id. Its sibling takes the place of the split that held
// it. It returns false if id is not a leaf, or if id is the only pane (a tree
// always keeps at least one pane; the caller decides what closing the last
// one means).
func Remove(root *Node, id int) (*Node, bool) {
	if root.IsLeaf() {
		return root, false
	}
	return remove(root, id)
}

func remove(n *Node, id int) (*Node, bool) {
	if n.A.IsLeaf() && n.A.ID == id {
		return n.B, true
	}
	if n.B.IsLeaf() && n.B.ID == id {
		return n.A, true
	}
	if !n.A.IsLeaf() {
		if a, ok := remove(n.A, id); ok {
			return &Node{Dir: n.Dir, Ratio: n.Ratio, A: a, B: n.B}, true
		}
	}
	if !n.B.IsLeaf() {
		if b, ok := remove(n.B, id); ok {
			return &Node{Dir: n.Dir, Ratio: n.Ratio, A: n.A, B: b}, true
		}
	}
	return n, false
}

// Leaves returns the pane IDs in tree order (first half before second).
func Leaves(root *Node) []int {
	var out []int
	var walk func(*Node)
	walk = func(n *Node) {
		if n.IsLeaf() {
			out = append(out, n.ID)
			return
		}
		walk(n.A)
		walk(n.B)
	}
	walk(root)
	return out
}

// Rects returns the rect of every pane when root fills b.
func Rects(root *Node, b Rect) map[int]Rect {
	out := make(map[int]Rect)
	place(root, b, out)
	return out
}

// Zoomed returns only the rect of pane id, set to all of b, when id is a pane
// of root. Otherwise it returns Rects.
func Zoomed(root *Node, b Rect, id int) map[int]Rect {
	for _, l := range Leaves(root) {
		if l == id {
			return map[int]Rect{id: b}
		}
	}
	return Rects(root, b)
}

// Fits reports whether every pane gets at least MinSize cells in each
// direction when root fills b.
func Fits(root *Node, b Rect) bool {
	for _, r := range Rects(root, b) {
		if r.W < MinSize || r.H < MinSize {
			return false
		}
	}
	return true
}

// Neighbor returns the pane that touches from's edge in direction d. Among
// several touching panes it picks the one sharing the longest stretch of that
// edge; ties go to the top-most (for Left/Right) or left-most (for Up/Down)
// pane. It returns false when from has no neighbor that way.
func Neighbor(root *Node, b Rect, from int, d Direction) (int, bool) {
	rects := Rects(root, b)
	f, ok := rects[from]
	if !ok {
		return 0, false
	}
	best, bestRect, bestOverlap := 0, Rect{}, 0
	for _, id := range Leaves(root) {
		if id == from {
			continue
		}
		r := rects[id]
		var touches bool
		var overlap int
		switch d {
		case Right:
			touches = r.X == f.X+f.W-1
			overlap = span(f.Y, f.H, r.Y, r.H)
		case Left:
			touches = r.X+r.W-1 == f.X
			overlap = span(f.Y, f.H, r.Y, r.H)
		case Down:
			touches = r.Y == f.Y+f.H-1
			overlap = span(f.X, f.W, r.X, r.W)
		case Up:
			touches = r.Y+r.H-1 == f.Y
			overlap = span(f.X, f.W, r.X, r.W)
		}
		if !touches || overlap <= 0 {
			continue
		}
		if overlap > bestOverlap || (overlap == bestOverlap && before(d, r, bestRect)) {
			best, bestRect, bestOverlap = id, r, overlap
		}
	}
	return best, bestOverlap > 0
}

// span returns how many cells the ranges [a, a+alen) and [b, b+blen) share.
func span(a, alen, b, blen int) int {
	lo := max(a, b)
	hi := min(a+alen, b+blen)
	return hi - lo
}

// before orders candidates for a tie: top-most for horizontal moves, left-most
// for vertical moves.
func before(d Direction, r, other Rect) bool {
	if d == Left || d == Right {
		return r.Y < other.Y
	}
	return r.X < other.X
}

func place(n *Node, r Rect, out map[int]Rect) {
	if n.IsLeaf() {
		out[n.ID] = r
		return
	}
	a, b := halves(n, r)
	place(n.A, a, out)
	place(n.B, b, out)
}

// halves returns the rects of the two children of split n when it fills r.
// The second half starts on the first half's last cell, so the divider is
// shared.
func halves(n *Node, r Rect) (Rect, Rect) {
	if n.Dir == Vertical {
		wa := firstCells(n, r.W)
		return Rect{X: r.X, Y: r.Y, W: wa, H: r.H}, Rect{X: r.X + wa - 1, Y: r.Y, W: r.W - wa + 1, H: r.H}
	}
	ha := firstCells(n, r.H)
	return Rect{X: r.X, Y: r.Y, W: r.W, H: ha}, Rect{X: r.X, Y: r.Y + ha - 1, W: r.W, H: r.H - ha + 1}
}

// firstCells is the size, in cells along the split's axis, of the first half
// of split n when the split spans total cells. It is the only place a ratio
// becomes cells.
func firstCells(n *Node, total int) int {
	ratio := n.Ratio
	// NaN fails both comparisons, so it is reset as well.
	if !(ratio > 0 && ratio < 1) {
		ratio = 0.5
	}
	return clamp(int(math.Round(ratio*float64(total))), 1, max(1, total-1))
}

// Step is how far Resize moves a divider, as a share of the split's size.
const Step = 0.05

// Resize grows pane id toward direction d by moving the divider on that edge
// of the pane. The divider belongs to the nearest ancestor split that runs
// along d's axis and has the pane on the side d points away from (left or top
// of the divider for Right and Down; right or bottom for Left and Up). The
// divider moves by Step of that split's size (at least one cell). The first
// half keeps at least MinSize cells and so does the second half; if the move
// would break that, it is cut short, and if nothing can move, Resize returns
// false and the tree is unchanged. Only the ratio of the one split changes.
// root must fill b.
func Resize(root *Node, b Rect, id int, d Direction) (*Node, bool) {
	return resize(root, b, id, d)
}

func resize(n *Node, r Rect, id int, d Direction) (*Node, bool) {
	if n.IsLeaf() {
		return n, false
	}
	a, b := halves(n, r)
	if contains(n.A, id) {
		if sub, ok := resize(n.A, a, id, d); ok {
			return &Node{Dir: n.Dir, Ratio: n.Ratio, A: sub, B: n.B}, true
		}
	} else if sub, ok := resize(n.B, b, id, d); ok {
		return &Node{Dir: n.Dir, Ratio: n.Ratio, A: n.A, B: sub}, true
	}
	growA := d == Right || d == Down
	if n.Dir != axisOf(d) || contains(n.A, id) != growA {
		return n, false
	}
	total := r.W
	if n.Dir == Horizontal {
		total = r.H
	}
	cur := firstCells(n, total)
	delta := max(1, int(math.Round(Step*float64(total))))
	lo, hi := MinSize, total-MinSize+1
	next := cur
	switch {
	case growA:
		next = min(cur+delta, hi)
	default:
		next = max(cur-delta, lo)
	}
	if growA && next <= cur || !growA && next >= cur {
		return n, false
	}
	return &Node{Dir: n.Dir, Ratio: float64(next) / float64(total), A: n.A, B: n.B}, true
}

// axisOf is the split direction whose divider lies across d: a Right or Left
// move is across a Vertical divider.
func axisOf(d Direction) Dir {
	if d == Left || d == Right {
		return Vertical
	}
	return Horizontal
}

// contains reports whether pane id is a leaf of n.
func contains(n *Node, id int) bool {
	for _, l := range Leaves(n) {
		if l == id {
			return true
		}
	}
	return false
}

// Equalize sets every split's ratio so that each pane gets the same share of
// the splits that contain it: a split's first half gets as many panes as
// leaves as its second half does, in proportion. Dividers are kept MinSize
// from each edge where the split is big enough for that. root must fill b.
func Equalize(root *Node, b Rect) *Node {
	if root.IsLeaf() {
		return root
	}
	na, nb := len(Leaves(root.A)), len(Leaves(root.B))
	total := b.W
	if root.Dir == Horizontal {
		total = b.H
	}
	wa := int(math.Round(float64(total) * float64(na) / float64(na+nb)))
	if lo, hi := MinSize, total-MinSize+1; lo <= hi {
		wa = clamp(wa, lo, hi)
	}
	wa = clamp(wa, 1, max(1, total-1))
	n := &Node{Dir: root.Dir, Ratio: float64(wa) / float64(max(1, total)), A: root.A, B: root.B}
	a, bb := halves(n, b)
	n.A = Equalize(root.A, a)
	n.B = Equalize(root.B, bb)
	return n
}

func clamp(v, lo, hi int) int {
	return max(lo, min(v, hi))
}

// Swap exchanges the places of panes a and b. Each keeps its ID; pane a takes
// b's leaf and the other way round. The shape of the tree and every ratio stay
// as they are, so only the rects of the two panes change. It returns false when
// a or b is not a pane of root, or when a == b.
func Swap(root *Node, a, b int) (*Node, bool) {
	if a == b || !contains(root, a) || !contains(root, b) {
		return root, false
	}
	return swapLeaves(root, a, b), true
}

func swapLeaves(n *Node, a, b int) *Node {
	if n.IsLeaf() {
		switch n.ID {
		case a:
			return Leaf(b)
		case b:
			return Leaf(a)
		}
		return n
	}
	return &Node{Dir: n.Dir, Ratio: n.Ratio, A: swapLeaves(n.A, a, b), B: swapLeaves(n.B, a, b)}
}
