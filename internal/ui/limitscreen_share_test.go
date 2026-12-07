//go:build unix

package ui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/limitscreen"
	"github.com/1xxalexx1/bearcub/internal/resume"
)

// The PTY pane and `bearcub limit-check` read a screen with one set of rules,
// internal/limitscreen. Two checks keep that true: the pane's status-area read
// matches the shared read of the same capture, and both call sites go through
// the shared package (no local copy of the choice or status-area rules).

func TestPaneStatusAreaMatchesSharedRead(t *testing.T) {
	screens := []string{
		"⏺ Reading.\r\n  ⎿  You've hit your limit · resets 3pm\r\n╭──────────────╮\r\n│ > try        │\r\n╰──────────────╯\r\n  ? for shortcuts\r\n",
		"Your organization is out of usage credits.\r\n" + strings.Repeat("output\r\n", 9) +
			"  ⎿  You've hit your limit · resets 3pm\r\n  ? for shortcuts\r\n",
		"⏺ Nothing to see here.\r\n  ? for shortcuts\r\n",
	}
	// A copy is read on its own line and with each neighbour, so the count is not
	// the number of copies; the check is that a limit is seen or not.
	wantAny := []bool{true, true, false}
	for i, s := range screens {
		cfg := resume.Defaults()
		cfg.Enabled = true
		m, _, _ := resumeModel(claudeAgents, cfg)
		m = startClaude(t, m)
		m = raw(t, m, s)
		p := &m.cur().panes[0]

		got := m.statusHits(p)
		em := p.session.Emulator()
		rows := strings.Split(em.Text(), "\n")
		wrapped := make([]bool, len(rows))
		for y := range rows {
			wrapped[y] = em.RowWrapped(y)
		}
		sc := limitscreen.Scan(rows, wrapped)
		want := limitscreen.Hits(m.resumeCfg, m.resumeName(p), sc.Lines[sc.Start:], m.clock(), p.name)
		if len(got) != len(want) {
			t.Fatalf("screen %d: pane found %d limit reads, shared read found %d", i, len(got), len(want))
		}
		if (len(got) > 0) != wantAny[i] {
			t.Fatalf("screen %d: limit seen = %v, want %v", i, len(got) > 0, wantAny[i])
		}
		for k := range got {
			if got[k].hit.Phrase != want[k].Hit.Phrase || got[k].hit.Pattern != want[k].Hit.Pattern || got[k].hit.ResetAt != want[k].Hit.ResetAt {
				t.Fatalf("screen %d read %d differs: pane %+v, shared %+v", i, k, got[k].hit, want[k].Hit)
			}
		}
	}
}

// TestSharedRulesCallSites parses the two call sites and checks that the
// status-area, choice and scan rules are reached through internal/limitscreen.
// It also checks that the UI keeps no copy of the choice rules.
func TestSharedRulesCallSites(t *testing.T) {
	need := map[string][]string{
		"autoresume.go":          {"Scan", "TailFrom", "Hits", "ChoiceShown", "Window", "NormaliseChoiceLine"},
		"../limitcli/analyze.go": {"Scan", "TailFrom", "Hits", "ChoiceShown"},
	}
	forbidden := []string{"plainListPrompt", "choiceBorder", "choiceYNRE", "choiceCursorRE", "choiceNumberRE", "choiceSelectRE"}
	for file, names := range need {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		called := map[string]bool{}
		declared := map[string]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok && id.Name == "limitscreen" {
					called[x.Sel.Name] = true
				}
			case *ast.FuncDecl:
				declared[x.Name.Name] = true
			case *ast.ValueSpec:
				for _, id := range x.Names {
					declared[id.Name] = true
				}
			}
			return true
		})
		for _, n := range names {
			if !called[n] {
				t.Errorf("%s does not call limitscreen.%s", file, n)
			}
		}
		for _, d := range forbidden {
			if declared[d] {
				t.Errorf("%s declares %s: the rule must live in internal/limitscreen", file, d)
			}
		}
	}
}
