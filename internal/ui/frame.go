//go:build unix

package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/layout"
)

// box is one pane as drawn: its rect (border included), the text on its top
// and bottom border, and its inner lines. body has exactly rect.H-2 lines,
// each exactly rect.W-2 cells. When hasDot is set, a badge dot of kind dot
// is drawn before the title.
type box struct {
	rect    layout.Rect
	title   string
	footer  string
	dot     badge
	hasDot  bool
	focused bool
	body    []string
}

// Border edge bits. A border cell records which arms of the box-drawing glyph
// it has; cells shared by two panes get the union, so junctions come out right.
const (
	bitUp uint8 = 1 << iota
	bitDown
	bitLeft
	bitRight
)

// cell is one border cell of the frame.
type cell struct {
	bits    uint8
	focused bool   // on the border of the focused pane
	label   string // title or footer text drawn over the border, if any
	isDot   bool   // the cell is a badge dot
	dot     badge  // which badge's style the dot uses
}

// Run kinds, used to batch cells with the same style into one Render call.
const (
	runBorder = iota
	runBorderFocus
	runLabel
	runLabelFocus
)

// runKey is the style of a run of cells.
type runKey struct {
	kind  int
	dot   badge
	isDot bool
}

// composeFrame draws the boxes onto a w x h screen and returns h lines, each
// exactly w cells wide. Boxes are expected not to overlap except on their
// shared edges. Boxes that do not fit inside the screen are skipped.
func composeFrame(th Theme, w, h int, boxes []box) []string {
	grid := make([][]cell, h)
	for y := range grid {
		grid[y] = make([]cell, w)
	}
	// bodyAt maps the (y, x) of an inner row's first cell to its box index.
	bodyAt := make(map[[2]int]int)

	for bi, b := range boxes {
		r := b.rect
		if r.W < 2 || r.H < 2 || r.X < 0 || r.Y < 0 || r.X+r.W > w || r.Y+r.H > h {
			continue
		}
		// Top and bottom edges: arms to the left and right, not at the ends.
		for x := r.X; x < r.X+r.W; x++ {
			for _, y := range [2]int{r.Y, r.Y + r.H - 1} {
				c := &grid[y][x]
				c.focused = c.focused || b.focused
				if x > r.X {
					c.bits |= bitLeft
				}
				if x < r.X+r.W-1 {
					c.bits |= bitRight
				}
			}
		}
		// Left and right edges: arms up and down, not at the ends.
		for y := r.Y; y < r.Y+r.H; y++ {
			for _, x := range [2]int{r.X, r.X + r.W - 1} {
				c := &grid[y][x]
				c.focused = c.focused || b.focused
				if y > r.Y {
					c.bits |= bitUp
				}
				if y < r.Y+r.H-1 {
					c.bits |= bitDown
				}
			}
		}
		setLabel(grid[r.Y], r.X+1, r.W-2, b.title, b.dot, b.hasDot)
		setLabel(grid[r.Y+r.H-1], r.X+1, r.W-2, b.footer, 0, false)
		if r.W >= 3 && r.H >= 3 {
			for y := r.Y + 1; y < r.Y+r.H-1; y++ {
				bodyAt[[2]int{y, r.X + 1}] = bi
			}
		}
	}

	lines := make([]string, h)
	for y := 0; y < h; y++ {
		var out, run strings.Builder
		kind := runKey{kind: -1}
		flush := func() {
			if run.Len() == 0 {
				return
			}
			out.WriteString(styleFor(th, kind).Render(run.String()))
			run.Reset()
		}
		for x := 0; x < w; {
			if bi, ok := bodyAt[[2]int{y, x}]; ok {
				flush()
				b := boxes[bi]
				out.WriteString(b.body[y-b.rect.Y-1])
				out.WriteString("\x1b[0m")
				x += b.rect.W - 2
				continue
			}
			c := grid[y][x]
			k := runKey{kind: runBorder, dot: c.dot, isDot: c.isDot}
			switch {
			case c.label != "" && c.focused:
				k.kind = runLabelFocus
			case c.label != "":
				k.kind = runLabel
			case c.focused:
				k.kind = runBorderFocus
			}
			if k != kind {
				flush()
				kind = k
			}
			if c.label != "" {
				run.WriteString(c.label)
			} else {
				run.WriteRune(glyph(c.bits))
			}
			x++
		}
		flush()
		lines[y] = out.String()
	}
	return lines
}

// setLabel writes text over the cells x0..x0+n-1 of a border row, with a space
// on each side. When hasDot is set, a dot of badge dot's style comes first.
// Text that does not fit is cut.
func setLabel(row []cell, x0, n int, text string, dot badge, hasDot bool) {
	if n <= 0 || (text == "" && !hasDot) {
		return
	}
	cells := []cell{{label: " "}}
	if hasDot {
		cells = append(cells, cell{label: "●", isDot: true, dot: dot}, cell{label: " "})
	}
	room := n - len(cells) - 1
	for _, r := range ansi.Truncate(text, max(0, room), "") {
		cells = append(cells, cell{label: string(r)})
	}
	cells = append(cells, cell{label: " "})
	if len(cells) > n {
		cells = cells[:n]
	}
	for i, c := range cells {
		if x0+i < len(row) {
			row[x0+i].label = c.label
			row[x0+i].isDot = c.isDot
			row[x0+i].dot = c.dot
		}
	}
}

func styleFor(th Theme, k runKey) lipgloss.Style {
	if k.isDot {
		return th.Badge[k.dot]
	}
	switch k.kind {
	case runBorderFocus:
		return th.BorderFocus
	case runLabel:
		return th.Label
	case runLabelFocus:
		return th.LabelFocus
	}
	return th.Border
}

// glyph returns the box-drawing character for the arms in bits.
func glyph(bits uint8) rune {
	const (
		u, d, l, r = bitUp, bitDown, bitLeft, bitRight
	)
	switch bits {
	case l | r, l, r:
		return '─'
	case u | d, u, d:
		return '│'
	case r | d:
		return '┌'
	case l | d:
		return '┐'
	case r | u:
		return '└'
	case l | u:
		return '┘'
	case u | d | r:
		return '├'
	case u | d | l:
		return '┤'
	case l | r | d:
		return '┬'
	case l | r | u:
		return '┴'
	case u | d | l | r:
		return '┼'
	}
	return ' '
}
