//go:build unix

package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/presets"
)

// dividerLabel is the label of the "not found" line in the test row lists.
const dividerLabel = "<dividerLabel>"

// orderNames lists the picker lines by label, with the dividerLabel as dividerLabel.
func orderNames(rows []pickRow) []string {
	var out []string
	for _, r := range rows {
		if r.sep {
			out = append(out, dividerLabel)
			continue
		}
		out = append(out, r.label())
	}
	return out
}

func assertOrder(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, " | ") != strings.Join(want, " | ") {
		t.Fatalf("rows\n got: %q\nwant: %q", got, want)
	}
}

func TestPickerOrderFoundFirstThenDivider(t *testing.T) {
	list := []agents.Agent{
		{Name: "claude", Binary: "claude", Path: "/bin/claude", Found: true, StreamJSON: true, ResumeArgs: []string{"--continue"}},
		{Name: "codex", Binary: "codex", Reason: agents.ReasonNotFound},
		{Name: "gemini", Binary: "gemini", Path: "/bin/gemini", Found: true},
		{Name: "aider", Binary: "aider", Reason: agents.ReasonNotFound},
		{Name: "mine", Binary: "mine", Path: "/bin/mine", Found: true},
	}
	assertOrder(t, orderNames(pickerRows(list)), []string{
		"claude",
		"claude · chat (stream-json)",
		"claude · resume last",
		"gemini",
		"mine",
		dividerLabel,
		"codex",
		"aider",
	})
}

func TestPickerOrderWithoutMissingHasNoDivider(t *testing.T) {
	list := []agents.Agent{
		{Name: "codex", Binary: "codex", Path: "/bin/codex", Found: true},
		{Name: "gemini", Binary: "gemini", Path: "/bin/gemini", Found: true},
	}
	assertOrder(t, orderNames(pickerRows(list)), []string{"codex", "gemini"})
}

func TestMissingAgentHasNoVariantRows(t *testing.T) {
	list := []agents.Agent{
		{Name: "claude", Binary: "claude", Reason: agents.ReasonNotFound, StreamJSON: true, ResumeArgs: []string{"--continue"}},
		{Name: "vibe", Binary: "vibe", Path: "/bin/vibe", Found: true, ACPPath: "/bin/vibe-acp", ResumeArgs: []string{"--continue"}},
	}
	ps := []presets.Preset{
		{Name: "router", Agent: "claude"},
		{Name: "vibe-or", Agent: "vibe"},
	}
	assertOrder(t, orderNames(pickerRowsWith(list, ps)), []string{
		"vibe",
		"vibe · chat (acp)",
		"vibe · resume last",
		"vibe · preset vibe-or",
		dividerLabel,
		"claude",
	})
}

func TestDividerIsNotSelectable(t *testing.T) {
	list := []agents.Agent{
		{Name: "codex", Binary: "codex", Path: "/bin/codex", Found: true},
		{Name: "claude", Binary: "claude", Reason: agents.ReasonNotFound},
	}
	rows := pickerRows(list) // 0 codex, 1 dividerLabel, 2 claude
	if rows[1].selectable() {
		t.Fatal("the dividerLabel must not be selectable")
	}
	if got := clampCursor(rows, 1); got != 0 {
		t.Fatalf("clamp onto the dividerLabel = %d, want 0", got)
	}
	if got := moveCursor(rows, 0, 1); got != 2 {
		t.Fatalf("down from codex = %d, want 2 (over the dividerLabel)", got)
	}
	if got := moveCursor(rows, 2, -1); got != 0 {
		t.Fatalf("up from claude = %d, want 0 (over the dividerLabel)", got)
	}
}

func TestMouseClickOnDividerIsNoOp(t *testing.T) {
	m := detectModel([]agents.Agent{
		{Name: "codex", Binary: "codex", Path: "/bin/codex", Found: true},
		{Name: "claude", Binary: "claude", Reason: agents.ReasonNotFound},
	})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyDown})
	if c := selIndex(m); c != 2 {
		t.Fatalf("j should reach claude, got cursor %d", c)
	}
	y := -1
	for i, l := range strings.Split(ansi.Strip(m.View()), "\n") {
		if strings.Contains(l, "── not found ──") {
			y = i
		}
	}
	if y < 0 {
		t.Fatal("no dividerLabel line on screen")
	}
	next, cmd := m.Update(mouseClick(10, y))
	m = next.(Model)
	if c := selIndex(m); c != 2 {
		t.Fatalf("click on the dividerLabel moved the cursor to %d", c)
	}
	if m.notice != "" || cmd != nil || m.cur().panes[0].kind != kindPicker {
		t.Fatalf("click on the dividerLabel must do nothing (notice=%q cmd=%v)", m.notice, cmd != nil)
	}
}

func TestEnterOnMissingNoticeKeepsDetectionReason(t *testing.T) {
	m := detectModel([]agents.Agent{
		{Name: "vibe", Binary: "/opt/vibe", Reason: agents.ReasonNotExecutable},
	})
	next, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || next.cur().panes[0].kind != kindPicker {
		t.Fatal("enter on a non-executable agent must not launch")
	}
	want := "vibe: not executable · bearcub doctor checks your setup"
	if next.notice != want {
		t.Fatalf("notice = %q, want %q", next.notice, want)
	}
}

func TestEnterOnMissingCustomAgentSetsNotice(t *testing.T) {
	m := detectModel([]agents.Agent{
		{Name: "aider", Binary: "aider", Reason: agents.ReasonNotFound},
	})
	next, _ := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	want := "aider is not installed or not on PATH · bearcub doctor checks your setup"
	if next.notice != want {
		t.Fatalf("notice = %q, want %q", next.notice, want)
	}
}

// emptyFrame is the whole screen with no agent found, as the frame is drawn
// at 100x24 (tab bar, picker box, status line).
var emptyPickFrame100x24 = []string{
	" 1:tab 1 ●                                                                                          ",
	"┌ ● pick an agent ─────────────────────────────────────────────────────────────────────────────────┐",
	"│No coding agents found on PATH. Install one (claude, codex, vibe, opencode, hermes, gemini, …) or │",
	"│add your own with [[agent]] in config.toml. `bearcub doctor` checks your setup; r rescans.        │",
	"│AGENT                         STATUS   VERSION           PATH                                     │",
	"│── not found ──                                                                                   │",
	"│› claude                      missing  -                                                          │",
	"│  codex                       missing  -                                                          │",
	"│  vibe                        missing  -                                                          │",
	"│                                                                                                  │",
	"│                                                                                                  │",
	"│                                                                                                  │",
	"│                                                                                                  │",
	"│                                                                                                  │",
	"│                                                                                                  │",
	"│                                                                                                  │",
	"│                                                                                                  │",
	"│                                                                                                  │",
	"│                                                                                                  │",
	"│                                                                                                  │",
	"│                                                                                                  │",
	"│                                                                                                  │",
	"└──────────────────────────────────────────────────────────────────────────────────────────────────┘",
	" j/k move · enter launch · r rescan · ctrl-a then: | side · - stacked · q quit",
}

// emptyPickFrame60x20 is the same screen at 60x20: the hint wraps to four lines.
var emptyPickFrame60x20 = []string{
	" 1:tab 1 ●                                                  ",
	"┌ ● pick an agent ─────────────────────────────────────────┐",
	"│No coding agents found on PATH. Install one (claude,      │",
	"│codex, vibe, opencode, hermes, gemini, …) or add your own │",
	"│with [[agent]] in config.toml. `bearcub doctor` checks    │",
	"│your setup; r rescans.                                    │",
	"│AGENT                         STATUS   PATH               │",
	"│── not found ──                                           │",
	"│› claude                      missing                     │",
	"│  codex                       missing                     │",
	"│  vibe                        missing                     │",
	"│                                                          │",
	"│                                                          │",
	"│                                                          │",
	"│                                                          │",
	"│                                                          │",
	"│                                                          │",
	"│                                                          │",
	"└──────────────────────────────────────────────────────────┘",
	" j/k move · enter launch · r rescan · ctrl-a then: | side ·",
}

func pickFrameLines(t *testing.T, m Model) []string {
	t.Helper()
	lines := strings.Split(ansi.Strip(m.View()), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return lines
}

func assertPickFrame(t *testing.T, got []string, want []string) {
	t.Helper()
	for i := range want {
		w := strings.TrimRight(want[i], " ")
		if i >= len(got) || got[i] != w {
			t.Fatalf("line %d:\n got: %q\nwant: %q\nfull frame:\n%s", i, got[min(i, len(got)-1)], w, strings.Join(got, "\n"))
		}
	}
}

func TestNoAgentsHintFrame100x24(t *testing.T) {
	m := sized(detectModel([]agents.Agent{
		{Name: "claude", Binary: "claude", Reason: agents.ReasonNotFound},
		{Name: "codex", Binary: "codex", Reason: agents.ReasonNotFound},
		{Name: "vibe", Binary: "vibe", Reason: agents.ReasonNotFound},
	}), 100, 24)
	assertPickFrame(t, pickFrameLines(t, m), emptyPickFrame100x24)
	if c := selIndex(m); clampCursor(m.rows(), c) != 1 {
		t.Fatalf("cursor should start on the first row (claude), got %d", c)
	}
}

func TestNoAgentsHintFrame60x20(t *testing.T) {
	m := sized(detectModel([]agents.Agent{
		{Name: "claude", Binary: "claude", Reason: agents.ReasonNotFound},
		{Name: "codex", Binary: "codex", Reason: agents.ReasonNotFound},
		{Name: "vibe", Binary: "vibe", Reason: agents.ReasonNotFound},
	}), 60, 20)
	assertPickFrame(t, pickFrameLines(t, m), emptyPickFrame60x20)
}

func TestNoAgentsHintGoneWhenOneAgentFound(t *testing.T) {
	m := sized(detectModel([]agents.Agent{
		{Name: "claude", Binary: "claude", Reason: agents.ReasonNotFound},
		{Name: "codex", Binary: "codex", Path: "/bin/codex", Found: true},
	}), 100, 24)
	if strings.Contains(ansi.Strip(m.View()), "No coding agents found") {
		t.Fatal("the hint must not show when an agent was found")
	}
}
