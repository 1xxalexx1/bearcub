//go:build unix

package ui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestViewIsExactAtTinySizes shrinks a busy screen (two tabs, splits, a PTY,
// a picker, a chat and zoom) down to sizes below layout.MinSize, and checks
// that every frame is exactly W x H and nothing panics.
func TestViewIsExactAtTinySizes(t *testing.T) {
	f := newFakeACP(t, false)
	d := chatModel(t, f) // tab 1: chat
	d.press(ctrlA())
	d.press(keyRune('|')) // tab 1: chat | picker
	d.press(ctrlA())
	d.press(keyRune('c')) // tab 2: a picker

	sizes := [][2]int{{140, 40}, {80, 24}, {10, 5}, {3, 3}, {2, 2}, {1, 1}, {1, 2}, {2, 1}, {5, 1}, {17, 9}, {7, 4}}
	for _, sz := range sizes {
		for _, zoom := range []bool{false, true} {
			d.m = sized(d.m, sz[0], sz[1])
			if zoom {
				d.press(ctrlA())
				d.press(keyRune('z'))
			}
			checkFrame(t, d.m, sz[0], sz[1])
			if zoom {
				d.press(ctrlA())
				d.press(keyRune('z'))
			}
		}
	}
}

// TestViewIsExactAtTinySizesWithPTYAndPickers covers the PTY path and the
// tab bar at the smallest sizes, including the sizes where the tab bar is dropped.
func TestViewIsExactAtTinySizesWithPTYAndPickers(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	m = prefixed(t, m, '|')
	m = prefixed(t, m, '-')
	m = prefixed(t, m, 'c')
	m = prefixed(t, m, '|')
	for _, sz := range [][2]int{{10, 5}, {3, 3}, {1, 1}, {2, 2}, {1, 2}, {20, 1}} {
		m = sized(m, sz[0], sz[1])
		checkFrame(t, m, sz[0], sz[1])
	}
	// Growing back restores the layout without changing its shape.
	m = sized(m, 80, 24)
	checkFrame(t, m, 80, 24)
}

// TestSizeMessageAfterShrinkKeepsRunningPaneSizes checks that shrinking
// below the minimum gives the child a usable (not negative) size.
func TestSizeMessageAfterShrinkKeepsRunningPaneSizes(t *testing.T) {
	m := detectModel(catAgents)
	m = launch(t, m)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 1, Height: 1})
	m = next.(Model)
	p := m.cur().panes[0]
	if p.cols < 1 || p.rows < 1 {
		t.Fatalf("child size %dx%d must stay at least 1x1", p.cols, p.rows)
	}
}
