//go:build unix

package ui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// colorOn forces truecolour for the test, so focus, badge and theme changes
// show in the frame's escape codes (the test binary has no terminal).
func colorOn(t *testing.T) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(0) // termenv.TrueColor
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
}

// frameSetup is a 100x30 screen with two pick panes, the second focused, on the
// default theme. The two-cat variant has two agent panes (cat stands in for an
// agent), so badges and copy mode have a session pane to act on.
func frameSetup(t *testing.T) Model {
	t.Helper()
	m := sized(detectModel(catAgents), 100, 30)
	m = prefixed(t, m, '|')
	return m
}

func frameCatSetup(t *testing.T) Model {
	t.Helper()
	m := sized(detectModel(catAgents), 100, 30)
	m = launch(t, m)
	m = prefixed(t, m, '|')
	m = launch(t, m)
	return m
}

// viewBuilt returns the view of m and how many frames that View composed.
func viewBuilt(m Model) (string, int) {
	before := m.frame.composed
	v := m.View()
	return v, m.frame.composed - before
}

// freshView renders m without the frame cache, the reference the cached
// output must equal.
func freshView(m Model) string {
	m.frame = nil
	return m.View()
}

// TestFrameCacheReusesUnchangedFrame checks that a View with nothing changed
// since the last one composes nothing, and gives the same string.
func TestFrameCacheReusesUnchangedFrame(t *testing.T) {
	colorOn(t)
	m := frameSetup(t)
	first, built := viewBuilt(m)
	if built != 1 {
		t.Fatalf("first View composed %d frames, want 1", built)
	}
	again, built := viewBuilt(m)
	if built != 0 {
		t.Fatalf("unchanged View composed %d frames, want 0", built)
	}
	if again != first || again != freshView(m) {
		t.Fatal("cached frame differs from a fresh render")
	}
}

// TestFrameCacheInvalidates checks that each kind of change the frame shows
// makes the next View compose again, and that the result is what a fresh render
// gives. The overlay cases also check that closing restores the earlier frame.
func TestFrameCacheInvalidates(t *testing.T) {
	colorOn(t)
	cases := []struct {
		name  string
		setup func(*testing.T) Model
		// change returns the model after the change.
		change func(*testing.T, Model) Model
	}{
		{"focus change", frameSetup, func(t *testing.T, m Model) Model {
			return prefixed(t, m, 'h')
		}},
		{"tab switch", frameSetup, func(t *testing.T, m Model) Model {
			return prefixed(t, m, 'c')
		}},
		{"notice", frameSetup, func(t *testing.T, m Model) Model {
			m.notice = "saved the config"
			return m
		}},
		{"badge change", frameCatSetup, func(t *testing.T, m Model) Model {
			m.cur().panes[0].state = badgeWaiting
			return m
		}},
		{"resize", frameSetup, func(t *testing.T, m Model) Model {
			return sized(m, 120, 40)
		}},
		{"theme", frameSetup, func(t *testing.T, m Model) Model {
			return m.applyTheme(themeLight)
		}},
		{"sidebar toggle", frameSetup, func(t *testing.T, m Model) Model {
			return prefixed(t, m, 's')
		}},
		{"pane output", frameCatSetup, func(t *testing.T, m Model) Model {
			return screen(t, m, "a new line of output")
		}},
		{"copy-mode status", frameCatSetup, func(t *testing.T, m Model) Model {
			m, _ = m.enterCopyFocused()
			return m
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.setup(t)
			before, _ := viewBuilt(m)
			m = tc.change(t, m)
			after, built := viewBuilt(m)
			if built != 1 {
				t.Fatalf("%s: View composed %d frames, want 1", tc.name, built)
			}
			if after == before {
				t.Fatalf("%s: the frame did not change", tc.name)
			}
			if after != freshView(m) {
				t.Fatalf("%s: cached frame differs from a fresh render", tc.name)
			}
		})
	}
}

// TestFrameCacheOverlays checks that opening an overlay and closing it again
// show the overlay, then the frame as it was before it opened.
func TestFrameCacheOverlays(t *testing.T) {
	colorOn(t)
	m := frameSetup(t)
	plain, _ := viewBuilt(m)

	// Help: ctrl-a ? opens it, esc closes it.
	helpOn, _ := press(t, m, ctrlA())
	helpOn, _ = press(t, helpOn, keyRune('?'))
	open, _ := viewBuilt(helpOn)
	if open == plain {
		t.Fatal("help overlay did not show")
	}
	if freshView(helpOn) != open {
		t.Fatal("help overlay: cached frame differs from a fresh render")
	}
	closed, _ := press(t, helpOn, tea.KeyMsg{Type: tea.KeyEsc})
	if v, _ := viewBuilt(closed); v != plain {
		t.Fatal("help closed: the frame is not the one from before it opened")
	}

	// Palette: opened and closed directly on the model state.
	palOn := m.openPalette()
	pal, _ := viewBuilt(palOn)
	if pal == plain {
		t.Fatal("palette overlay did not show")
	}
	if freshView(palOn) != pal {
		t.Fatal("palette overlay: cached frame differs from a fresh render")
	}
	palOff := palOn
	palOff.pal = palette{}
	if v, _ := viewBuilt(palOff); v != plain {
		t.Fatal("palette closed: the frame is not the one from before it opened")
	}
}
