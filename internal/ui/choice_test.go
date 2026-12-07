//go:build unix

package ui

import (
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/resume"
)

// Screen shapes for choiceShown. The asking rows are prompt text seen in the
// vendor sources (Claude Code 2.1.332 binary strings, hermes-agent
// hermes_cli/cli_tui_mixin.py with locales/en.yaml, mistral-vibe
// vibe/acp/utils.py); the on-screen layout of the vibe rows is not verified.
// The not-asking rows are agent replies and ordinary prompt lines.
func TestChoiceShownTable(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		want  bool
	}{
		// Asking: real prompt shapes.
		{"claude permission prompt", []string{
			"Bash command", "  npm test", "Do you want to proceed?",
			"❯ 1. Yes", "  2. Yes, and don't ask again for npm test commands", "  3. No, and tell Claude what to do differently (esc)",
		}, true},
		{"claude connection prompt", []string{"Do you want to allow this connection?", "❯ 1. Yes", "  2. No"}, true},
		{"claude fetch prompt with footer", []string{
			"Do you want to allow Claude to fetch this content?", "❯ 1. Yes",
			"  2. Yes, and don't ask again for", "  3. No, and tell Claude what to do differently (esc)", "Esc to cancel",
		}, true},
		{"hermes dangerous command panel", []string{
			"⚠️  Dangerous Command", "rm -rf build", "❯ 1. Allow once", "  2. Allow for this session",
			"  3. Add to permanent allowlist", "  4. Deny", "  5. Show full command",
		}, true},
		{"vibe option labels (layout not verified)", []string{
			"Allow this tool call?", "1. Allow once", "2. Deny",
		}, true},
		{"y/n bracket", []string{"Proceed? [y/n]"}, true},
		{"y/n paren", []string{"Continue (y/n)"}, true},
		{"Y/n default", []string{"Overwrite the file? [Y/n] "}, true},
		{"yes/no paren", []string{"Replace the stored key (yes/no)"}, true},
		{"cursor numbered with >", []string{"Pick one", "> 1. Yes", "  2. No"}, true},
		{"cursor alone", []string{"❯ 1. Yes"}, true},
		{"plain list with a question", []string{"Which one should I use?", "1. config.toml", "2. settings.json"}, true},
		{"plain list with choose", []string{"Choose a model:", "1. fast", "2. large"}, true},
		{"plain list with select cursor", []string{"▸ 1. Yes", "  2. No"}, true},
		{"plain list with enter a number", []string{"Enter a number", "1. one", "2. two"}, true},
		// Boxed prompts: the border and padding are removed before matching.
		{"boxed claude permission prompt", []string{
			"╭──────────────────────────────────────────────────────╮",
			"│ Do you want to proceed?                              │",
			"│ ❯ 1. Yes                                             │",
			"│   2. Yes, and don't ask again for npm test commands  │",
			"│   3. No, and tell Claude what to do differently (esc) │",
			"╰──────────────────────────────────────────────────────╯",
			"Esc to cancel",
		}, true},
		{"boxed claude permission prompt, ASCII borders", []string{
			"+------------------------------------------------------+",
			"| Do you want to proceed?                              |",
			"| ❯ 1. Yes                                             |",
			"|   2. Yes, and don't ask again for npm test commands  |",
			"|   3. No, and tell Claude what to do differently (esc) |",
			"+------------------------------------------------------+",
			"Esc to cancel",
		}, true},
		{"boxed y/n line with 4 border and footer lines after", []string{
			"│ Proceed? [y/n]                 │",
			"├────────────────────────────────┤",
			"│                                │",
			"╰────────────────────────────────╯",
			"Esc to cancel",
		}, true},
		{"hermes panel cursor inside a box", []string{
			"╭─ ⚠ Dangerous Command ─────────────╮",
			"│ rm -rf build                      │",
			"│ ❯ 1. Allow once                   │",
			"│   2. Allow for this session       │",
			"│   4. Deny                         │",
			"╰───────────────────────────────────╯",
		}, true},
		{"cursor with a parenthesis after the number", []string{"Pick one", "❯ 1) Yes", "  2) No"}, true},
		{"cursor form in the middle of a line", []string{"Allow this? │ ❯ 1. Yes │"}, true},

		// Not asking: agent replies and ordinary prompt lines.
		{"numbered reply, nothing below", []string{"Plan:", "1. read the config", "2. edit main.go", "3. run the tests"}, false},
		{"numbered reply then limit line", []string{
			"1. read the config", "2. edit main.go", "3. run the tests", "usage limit reached, resets 3pm",
		}, false},
		{"numbered reply then empty prompt", []string{"1. read the config", "2. edit main.go", "3. run the tests", ">"}, false},
		{"numbered reply then input box", []string{"1. read the config", "2. edit main.go", "❯"}, false},
		{"numbered item asks a question", []string{"1. check the config", "2. should I edit main.go?", "3. run the tests"}, false},
		{"numbered item says which", []string{"1. find which file changed", "2. read it", "3. fix it"}, false},
		{"lone numbered line", []string{"  2. No, exit"}, false},
		{"one numbered line with a question", []string{"Plan:", "1. should I continue?"}, false},
		{"prose with which", []string{"I checked which files changed."}, false},
		{"y/n four lines up", []string{"Proceed? [y/n]", "a", "b", "c", "done"}, false},
		{"cursor glyph on a non-numbered line", []string{"❯ fix the build", "2. edit main.go", "3. run the tests"}, false},
		{"boxed numbered reply", []string{"╭──────────────╮", "│ 1. read the config │", "│ 2. edit main.go │", "│ 3. run the tests │", "╰──────────────╯"}, false},
		{"boxed numbered reply with a question in its items", []string{"│ 1. check the config │", "│ 2. should I edit main.go? │", "│ 3. run the tests │"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := choiceShown(c.lines); got != c.want {
				t.Fatalf("choiceShown(%q) = %v, want %v", strings.Join(c.lines, " | "), got, c.want)
			}
		})
	}
}

// A numbered list the agent printed above a limit line never blocks the fire,
// and a prompt under the limit line still does.
func TestNumberedListAboveLimitDoesNotBlockFire(t *testing.T) {
	cfg := resume.Defaults()
	cfg.Enabled = true
	m, now, s := resumeModel(claudeAgents, cfg)
	m = startClaude(t, m)
	m = screen(t, m, "1. read the config\r\n2. edit main.go\r\n3. run the tests\r\nusage limit reached\r\n")
	if m.cur().panes[0].limit == nil {
		t.Fatal("limit not recorded")
	}
	next, _ := m.Update(s.msgs[len(s.msgs)-1])
	m = next.(Model)
	*now = now.Add(ptyIdleFor)
	next, _ = m.Update(s.msgs[len(s.msgs)-1])
	m = next.(Model)
	if p := m.cur().panes[0]; p.limit != nil || p.attempts != 1 {
		t.Fatalf("numbered reply above the limit blocked the fire: limit %+v attempts %d notice %q", p.limit, p.attempts, m.notice)
	}
}

// An agent's numbered reply leaves its pane ready for broadcast.
func TestBroadcastNumberedReplyIsReady(t *testing.T) {
	m, id := agentLaunch(t, recordScript(recordFile(t), false))
	paneByID(m, id).session.Emulator().Write([]byte("1. read the config\r\n2. edit main.go\r\n3. run the tests\r\n"))
	m = openBox(t, m)
	if row := bcastRowOf(t, m, id); !row.idle || row.state != "idle" {
		t.Fatalf("row = %+v; want a numbered reply to leave the pane ready", row)
	}
}

// A limit line with a boxed choice prompt under it blocks the fire: the box
// must not hide the cursor line from the check (a Claude permission dialog).
// The limit line must sit in the status area (the last eight counted lines,
// border-only lines not counted), so each dialog here is short enough to leave it there.
func TestBoxedChoicePromptBlocksAutoResume(t *testing.T) {
	for _, prompt := range []string{
		"╭────────────────────╮\r\n│ Do you want to proceed? │\r\n│ ❯ 1. Yes           │\r\n│   2. No            │\r\n╰────────────────────╯",
		"+--------------------+\r\n| Do you want to proceed? |\r\n| ❯ 1. Yes           |\r\n|   2. No            |\r\n+--------------------+",
		"╭────────────────────╮\r\n│ Proceed? [y/n]    │\r\n├────────────────────┤\r\n│                    │\r\n╰────────────────────╯",
	} {
		t.Run(prompt, func(t *testing.T) {
			cfg := resume.Defaults()
			cfg.Enabled = true
			m, now, s := resumeModel(claudeAgents, cfg)
			m = startClaude(t, m)
			m = screen(t, m, "usage limit reached\r\n"+prompt+"\r\n")
			if m.cur().panes[0].limit == nil {
				t.Fatal("limit not recorded")
			}
			next, _ := m.Update(s.msgs[len(s.msgs)-1])
			m = next.(Model)
			*now = now.Add(ptyIdleFor)
			next, _ = m.Update(s.msgs[len(s.msgs)-1])
			m = next.(Model)
			p := m.cur().panes[0]
			if p.limit != nil || p.attempts != 0 {
				t.Fatalf("resume went ahead over a boxed prompt: limit %+v attempts %d notice %q", p.limit, p.attempts, m.notice)
			}
			if !strings.Contains(m.notice, "choice prompt") {
				t.Fatalf("notice = %q", m.notice)
			}
		})
	}
}
