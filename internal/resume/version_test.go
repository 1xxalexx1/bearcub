package resume

import "testing"

func TestVersionOf(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"claude", "2.1.332 (Claude Code)", "2.1.332"},
		{"vibe", "vibe 3.1.3", "3.1.3"},
		{"hermes", "Hermes Agent v0.23.3", "0.23.3"},
		{"codex", "codex-cli 0.172.0", "0.172.0"},
		{"", "1.4.2", "1.4.2"},
		{"claude", "no version here", ""},
		{"claude", "", ""},
		{"claude", "build 12", ""},
		{"claude", "first 1.2.3 then 4.5.6", "1.2.3"},
		// The x.y.z after the agent's name wins over other tools' versions.
		{"claude", "node 18.1.0 claude 2.1.332", "2.1.332"},
		{"codex", "node 18.1.0 codex-cli 0.172.0", "0.172.0"},
		// Without the name, a "v" prefix wins over a bare number.
		{"", "node 18.1.0 tool v2.0.1", "2.0.1"},
		// A year-like major is not a version.
		{"claude", "built 2026.11.30 claude 2.1.332", "2.1.332"},
		{"claude", "2026.11.30", ""},
		// A version that starts the text wins over one after the name.
		{"claude", "2.1.332 (Claude Code) node 22.1.0", "2.1.332"},
		{"codex", "0.172.0 (codex, rustc 1.90.0)", "0.172.0"},
		// Not at the start: the name rule still applies.
		{"codex", "rustc 1.90.0 codex 0.172.0", "0.172.0"},
		// The name is found case-insensitively.
		{"claude", "CLAUDE 2.1.332 node 18.1.0", "2.1.332"},
		// Non-ASCII text before the name keeps its offsets: the version
		// after the name is 4.5.6, not the one just before it.
		{"claude", "\u0130\u0130\u0130\u0130\u0130\u01301.2.3claude 4.5.6", "4.5.6"},
	}
	for _, c := range cases {
		if got := VersionOf(c.name, c.in); got != c.want {
			t.Errorf("VersionOf(%q, %q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		cmp  int
		ok   bool
	}{
		{"2.1.332", "2.1.332", 0, true},
		{"2.1.400", "2.1.332", 1, true},
		{"2.1.9", "2.1.332", -1, true},
		{"2.10.0", "2.9.9", 1, true},
		{"0.23.3", "0.23.5", -1, true},
		{"", "0.23.5", 0, false},
		{"2.1", "2.1.0", 0, false},
		{"2.1.332 (Claude Code)", "2.1.332", 0, false},
	}
	for _, c := range cases {
		cmp, ok := CompareVersions(c.a, c.b)
		if cmp != c.cmp || ok != c.ok {
			t.Errorf("CompareVersions(%q, %q) = %d, %v; want %d, %v", c.a, c.b, cmp, ok, c.cmp, c.ok)
		}
	}
}

func TestCheckedAgainstTable(t *testing.T) {
	want := map[string]string{"claude": "2.1.332", "vibe": "3.1.3", "hermes": "0.23.5", "codex": "0.172.0"}
	for name, v := range want {
		if CheckedAgainst[name] != v {
			t.Errorf("CheckedAgainst[%q] = %q, want %q", name, CheckedAgainst[name], v)
		}
	}
	if len(CheckedAgainst) != len(want) {
		t.Errorf("CheckedAgainst has %d entries, want %d", len(CheckedAgainst), len(want))
	}
}

func TestIndexFoldReturnsOriginalOffsets(t *testing.T) {
	cases := []struct {
		s, sub string
		want   int
	}{
		{"Hello CLAUDE", "claude", 6},
		{"\u0130\u0130claude", "claude", 4},
		{"\u212Aelvin", "kelvin", -1}, // KELVIN SIGN is not ASCII k
		{"abc", "", 0},
		{"ab", "abc", -1},
		{"x\u00e9claude", "\u00e9claude", -1}, // non-ASCII name never matches
	}
	for _, c := range cases {
		if got := indexFold(c.s, c.sub); got != c.want {
			t.Errorf("indexFold(%q, %q) = %d, want %d", c.s, c.sub, got, c.want)
		}
	}
}
