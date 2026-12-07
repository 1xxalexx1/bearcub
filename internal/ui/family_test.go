//go:build unix

package ui

import (
	"testing"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/resume"
)

// Item 5: the family an agent's limit rules are read by (resumeFamily). A built-in
// agent is its own family. A custom agent names its family with family = "...";
// without it, the family is the binary's name when that is a built-in name. A
// wrapper script with another name and no family reads with the generic rules.

func TestResumeFamilyResolution(t *testing.T) {
	cases := []struct {
		name string
		a    agents.Agent
		want string
	}{
		{"built-in claude", agents.Agent{Name: "claude", Binary: "claude"}, "claude"},
		{"custom claude-work that runs claude", agents.Agent{Name: "claude-work", Binary: "claude", Custom: true}, "claude"},
		{"wrapper with family = claude", agents.Agent{Name: "claude-wrap", Binary: "/opt/x/claude-wrap.sh", Family: "claude", Custom: true}, "claude"},
		{"wrapper without family is generic", agents.Agent{Name: "claude-wrap", Binary: "/opt/x/claude-wrap.sh", Custom: true}, ""},
		{"family wins over the binary", agents.Agent{Name: "x", Binary: "/opt/x/codex", Family: "vibe", Custom: true}, "vibe"},
		{"binary named like a built-in, no family", agents.Agent{Name: "mine", Binary: "/opt/x/codex", Custom: true}, "codex"},
		{"custom name like a built-in, binary not (config rejects this name; direct value only)", agents.Agent{Name: "claude", Binary: "mytool", Custom: true}, "claude"},
		{"aider is generic", agents.Agent{Name: "aider", Binary: "aider", Custom: true}, ""},
	}
	for _, c := range cases {
		if got := resumeFamily(c.a); got != c.want {
			t.Errorf("%s: family %q, want %q", c.name, got, c.want)
		}
	}
}

// wrapperAgents is a custom agent /opt/x/claude-wrap.sh with the given family
// (empty for none). Its launch runs cat, so the PTY is real.
func wrapperAgents(family string) []agents.Agent {
	return []agents.Agent{{Name: "claude-wrap", Binary: "/opt/x/claude-wrap.sh", Family: family, Path: "/bin/cat", Found: true, Custom: true, ResumeArgs: []string{"--continue"}}}
}

// A wrapper with family = "claude" reads with the claude rules: a tool-result 429
// line does not arm, claude's own API Error line does.
func TestWrapperWithFamilyClaudeReadsWithClaudeRules(t *testing.T) {
	m, _, s := resumeModel(wrapperAgents("claude"), guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("⎿  Error: 429 Too Many Requests from fetch tool"))
	if len(s.msgs) != 0 || m.cur().panes[0].limit != nil {
		t.Fatal("a wrapper with family = claude armed on a tool-result 429 line")
	}
	m = redraw(t, m, claudeFrame("API Error: 429 Too Many Requests"))
	if m.cur().panes[0].limit == nil {
		t.Fatal("a wrapper with family = claude did not arm on claude's API Error 429 line")
	}
}

// Without family, the same wrapper reads with the generic rules, so the tool-result
// 429 line arms. This is why a wrapper needs family = "claude" to get claude's rules.
func TestWrapperWithoutFamilyReadsWithGenericRules(t *testing.T) {
	m, _, _ := resumeModel(wrapperAgents(""), guardCfg())
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("⎿  Error: 429 Too Many Requests from fetch tool"))
	if m.cur().panes[0].limit == nil {
		t.Fatal("a wrapper without family read with the claude rules")
	}
}

// A [[resume.pattern]] that names a custom agent with no family still matches that
// agent: the pattern is matched against the family or the pane's own agent name.
func TestPatternNamingCustomAgentMatchesWithoutFamily(t *testing.T) {
	cfg, err := resume.Parse("[resume]\nenabled = true\n\n[[resume.pattern]]\nagent = \"aider\"\nregex = \"cap reached\"\n")
	if err != nil {
		t.Fatal(err)
	}
	list := []agents.Agent{{Name: "aider", Binary: "aider", Path: "/bin/cat", Found: true, Custom: true}}
	m, _, _ := resumeModel(list, cfg)
	m = startClaude(t, m)
	m = redraw(t, m, claudeFrame("cap reached"))
	if m.cur().panes[0].limit == nil {
		t.Fatal("a pattern naming the custom agent did not match its pane")
	}
}
