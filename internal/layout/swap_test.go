package layout

import (
	"reflect"
	"testing"
)

func TestSwapExchangesLeavesKeepingShapeAndRatios(t *testing.T) {
	// 1 | (2 over 3), with a ratio on each split.
	root := &Node{Dir: Vertical, Ratio: 0.3, A: Leaf(1), B: &Node{Dir: Horizontal, Ratio: 0.6, A: Leaf(2), B: Leaf(3)}}
	got, ok := Swap(root, 3, 1)
	if !ok {
		t.Fatal("Swap(3, 1) returned false")
	}
	if want := []int{3, 2, 1}; !reflect.DeepEqual(Leaves(got), want) {
		t.Fatalf("leaf order = %v, want %v", Leaves(got), want)
	}
	if got.Ratio != 0.3 || got.B.Ratio != 0.6 || got.B.Dir != Horizontal {
		t.Fatalf("ratios or directions changed: %+v", got)
	}
	if !reflect.DeepEqual(Leaves(root), []int{1, 2, 3}) {
		t.Fatal("Swap changed the tree it was given")
	}
}

func TestSwapRejectsUnknownOrSameIDs(t *testing.T) {
	root := &Node{Dir: Vertical, Ratio: 0.5, A: Leaf(1), B: Leaf(2)}
	if _, ok := Swap(root, 1, 1); ok {
		t.Error("Swap with a == b must return false")
	}
	if _, ok := Swap(root, 1, 9); ok {
		t.Error("Swap with an unknown pane must return false")
	}
	if got, ok := Swap(Leaf(1), 1, 2); ok || got.ID != 1 {
		t.Error("Swap on a single pane must return false")
	}
}
