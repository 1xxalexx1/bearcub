//go:build unix

package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/presets"
)

// found is a found agent that launches /bin/cat, the stand-in for an agent.
func found(name string) agents.Agent {
	return agents.Agent{Name: name, Binary: "cat", Path: "/bin/cat", Found: true}
}

// missing is an agent that was not found on PATH.
func missing(name string) agents.Agent {
	return agents.Agent{Name: name, Binary: name, Reason: agents.ReasonNotFound}
}

// detect delivers a detection result to m, as a rescan would.
func detect(t *testing.T, m Model, list []agents.Agent) Model {
	t.Helper()
	next, _ := m.Update(detectedMsg{scan: m.scan, agents: list})
	return next.(Model)
}

// loadPresets delivers a presets.toml load with list to m.
func loadPresets(t *testing.T, m Model, list []presets.Preset) Model {
	t.Helper()
	next, _ := m.Update(presetsLoadedMsg{list: list, fromFile: true})
	return next.(Model)
}

// selectedLabel is the label of the line the picker selection is on.
func selectedLabel(m Model) string {
	rows := m.rows()
	return rows[selIndex(m)].label()
}

func TestSelectionSurvivesRescanInsertingAbove(t *testing.T) {
	m := detectModel([]agents.Agent{found("alpha"), found("beta"), found("gamma")})
	m, _ = press(t, m, keyRune('j'))
	m, _ = press(t, m, keyRune('j'))
	if got := selectedLabel(m); got != "gamma" {
		t.Fatalf("setup: selection = %q, want gamma", got)
	}
	m = detect(t, m, []agents.Agent{found("aardvark"), found("alpha"), found("beta"), found("gamma")})
	if got := selectedLabel(m); got != "gamma" {
		t.Fatalf("after a rescan inserted aardvark above, selection = %q, want gamma", got)
	}
	m = launch(t, m)
	if name := m.cur().panes[0].name; name != "gamma" {
		t.Fatalf("enter launched %q, want gamma", name)
	}
}

func TestSelectionSurvivesPresetRowAddedAbove(t *testing.T) {
	m := detectModel([]agents.Agent{found("alpha"), found("beta")})
	m, _ = press(t, m, keyRune('j'))
	if got := selectedLabel(m); got != "beta" {
		t.Fatalf("setup: selection = %q, want beta", got)
	}
	m = loadPresets(t, m, []presets.Preset{{Name: "router", Agent: "alpha"}})
	if got := selectedLabel(m); got != "beta" {
		t.Fatalf("after a preset row was added above, selection = %q, want beta", got)
	}
	if !strings.Contains(m.View(), "› beta") {
		t.Fatalf("the frame does not draw the cursor on beta:\n%s", m.View())
	}
}

func TestSelectedPresetRowRemovedFallsToAgentBase(t *testing.T) {
	m := detectModel([]agents.Agent{found("alpha"), found("beta")})
	m = loadPresets(t, m, []presets.Preset{{Name: "router", Agent: "alpha"}})
	m, _ = press(t, m, keyRune('j'))
	if got := selectedLabel(m); got != "alpha · preset router" {
		t.Fatalf("setup: selection = %q, want the preset row", got)
	}
	m = loadPresets(t, m, nil)
	if got := selectedLabel(m); got != "alpha" {
		t.Fatalf("after the selected preset was removed, selection = %q, want alpha's base row", got)
	}
}

func TestSelectedAgentBecomesMissingStaysOnItsRow(t *testing.T) {
	m := detectModel([]agents.Agent{found("alpha"), found("beta"), found("gamma")})
	m, _ = press(t, m, keyRune('j'))
	m = detect(t, m, []agents.Agent{found("alpha"), missing("beta"), found("gamma")})
	if got := selectedLabel(m); got != "beta" {
		t.Fatalf("after beta went missing, selection = %q, want beta", got)
	}
	rows := m.rows()
	sep := -1
	for i, r := range rows {
		if r.sep {
			sep = i
		}
	}
	if idx := selIndex(m); sep < 0 || idx <= sep {
		t.Fatalf("selection %d should be in the not found group below the divider at %d", idx, sep)
	}
	next, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || !strings.Contains(next.notice, "beta is not installed") {
		t.Fatalf("enter on missing beta: cmd=%v notice=%q", cmd != nil, next.notice)
	}
}

func TestSelectionOnDividerPositionFallsToNearestRow(t *testing.T) {
	m := detectModel([]agents.Agent{found("alpha"), found("beta"), found("gamma")})
	m, _ = press(t, m, keyRune('j'))
	if got := selectedLabel(m); got != "beta" {
		t.Fatalf("setup: selection = %q, want beta", got)
	}
	// beta is gone, so the old index 1 is now the divider. The nearest line is
	// gamma, below it; the top line (alpha) would be the wrong answer.
	m = detect(t, m, []agents.Agent{found("alpha"), missing("gamma"), missing("delta")})
	if sep := m.rows()[1].sep; !sep {
		t.Fatalf("setup: index 1 should be the divider, rows=%q", orderNames(m.rows()))
	}
	if got := selectedLabel(m); got != "gamma" {
		t.Fatalf("selection after beta vanished = %q, want gamma (nearest to its old slot)", got)
	}
}

// TestTinyPickerEnterDoesNothing: a picker pane with no inner line shows no
// agent, so Enter must not launch the invisible selection.
func TestTinyPickerEnterDoesNothing(t *testing.T) {
	for _, h := range []int{3, 4} {
		m := sized(detectModel([]agents.Agent{found("alpha"), found("beta")}), 80, h)
		next, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil {
			t.Fatalf("height %d: enter started a launch", h)
		}
		if k := next.cur().panes[0].kind; k != kindPicker {
			t.Fatalf("height %d: the pane turned into kind %v", h, k)
		}
		want := "the pane is too small to pick an agent · zoom it (ctrl-a z)"
		if next.notice != want {
			t.Fatalf("height %d: notice = %q, want %q", h, next.notice, want)
		}
	}
}

// TestPickerEnterAtSmallestVisibleHeight: one inner line shows the selection,
// so Enter still launches it.
func TestPickerEnterAtSmallestVisibleHeight(t *testing.T) {
	m := sized(detectModel([]agents.Agent{found("alpha"), found("beta")}), 80, 5)
	m = launch(t, m)
	if name := m.cur().panes[0].name; name != "alpha" {
		t.Fatalf("enter launched %q, want alpha", name)
	}
}
