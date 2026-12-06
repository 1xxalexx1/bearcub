package agentconfig

import (
	"io/fs"
	"strings"
	"testing"
)

func TestRedactArgsForms(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"header separate", []string{"-H", "Authorization: Bearer sk-abcdefghijklmnop1234"}, []string{"-H", "Authorization: <redacted>"}},
		{"header long separate", []string{"--header", "Authorization: Bearer abc"}, []string{"--header", "Authorization: <redacted>"}},
		{"header long equals", []string{"--header=X-Api-Key: hunter2"}, []string{"--header=X-Api-Key: <redacted>"}},
		{"header attached", []string{"-HX-Token: t0p"}, []string{"-HX-Token: <redacted>"}},
		{"header non-auth", []string{"-H", "X-Team: blue"}, []string{"-H", "X-Team: <redacted>"}},
		{"env separate", []string{"-e", "OPENROUTER_API_KEY=sk-or-v1-abcdef"}, []string{"-e", "OPENROUTER_API_KEY=<redacted>"}},
		{"env long separate", []string{"--env", "GITHUB_TOKEN=ghp_abcdefghijklmnopqrstuvwx"}, []string{"--env", "GITHUB_TOKEN=<redacted>"}},
		{"env long equals", []string{"--env=GITHUB_TOKEN=ghp_abcdefghijklmnopqrstuvwx"}, []string{"--env=GITHUB_TOKEN=<redacted>"}},
		{"env attached", []string{"-eDEBUG=1"}, []string{"-eDEBUG=<redacted>"}},
		{"env bare name kept", []string{"--env", "DEBUG"}, []string{"--env", "DEBUG"}},
		{"bare secret assignment", []string{"OPENROUTER_API_KEY=sk-or-v1-abcdef"}, []string{"OPENROUTER_API_KEY=<redacted>"}},
		{"bare assignment non-secret kept", []string{"LOG_LEVEL=debug"}, []string{"LOG_LEVEL=debug"}},
		{"url with api word not env", []string{"https://x.example/api?v=2"}, []string{"https://x.example/api?v=2"}},
		{"secret flag equals", []string{"--api-key=abc123"}, []string{"--api-key=<redacted>"}},
		{"secret flag separate", []string{"--token", "abc123"}, []string{"--token", "<redacted>"}},
		{"known shape bare", []string{"sk-proj-abcdefghijklmnop"}, []string{"<redacted>"}},
		{"known shape inside", []string{"--note=ghp_abcdefghijklmnopqrstuvwx"}, []string{"--note=<redacted>"}},
		{"aws key shape", []string{"AKIAABCDEFGHIJKLMNOP"}, []string{"<redacted>"}},
		{"slack shape", []string{"xoxb-1234567890-abcdef"}, []string{"<redacted>"}},
		{"harmless", []string{"-y", "pkg", "--port=8080"}, []string{"-y", "pkg", "--port=8080"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _ := redactArgs(c.in)
			if strings.Join(got, "\x00") != strings.Join(c.want, "\x00") {
				t.Fatalf("redactArgs(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestRedactedFlagOnlyWhenSomethingChanged(t *testing.T) {
	if _, changed := redactArgs([]string{"-e", "DEBUG"}); changed {
		t.Error("bare env name must not mark the server redacted")
	}
	if _, changed := redactArgs([]string{"-H", "X-Team: blue"}); !changed {
		t.Error("header value was hidden but the server is not marked")
	}
}

// TestMCPSecretFormsNeverLeak imports a .mcp.json that uses every secret form
// and checks that no secret text reaches the snapshot, and that the server is
// marked Redacted so configwrite will not write it back.
func TestMCPSecretFormsNeverLeak(t *testing.T) {
	const cfg = `{"mcpServers": {
  "gateway": {"command": "gw", "args": [
     "-H", "Authorization: Bearer sk-live-0123456789abcdef",
     "--header", "X-Session: sess-9f8e7d6c5b4a",
     "-e", "OPENROUTER_API_KEY=sk-or-v1-0123456789ab",
     "--env", "GITHUB_TOKEN=ghp_0123456789abcdefghijklmnopqrst",
     "OPENAI_KEY=sk-proj-0123456789abcdef",
     "--password=hunter2hunter2"]},
  "plain": {"command": "npx", "args": ["-y", "pkg", "--port=8080"]}
}}`
	imp, _ := fakeImporter(map[string]string{testProject + "/.mcp.json": cfg})
	s := one(t, imp, "claude")
	assertNoSecrets(t, s, "sk-live-0123456789abcdef", "sess-9f8e7d6c5b4a", "sk-or-v1-0123456789ab",
		"ghp_0123456789abcdefghijklmnopqrst", "sk-proj-0123456789abcdef", "hunter2hunter2")
	byName := map[string]MCPServer{}
	for _, m := range s.MCP {
		byName[m.Name] = m
	}
	if !byName["gateway"].Redacted {
		t.Errorf("gateway with redacted args not marked Redacted: %+v", byName["gateway"])
	}
	if byName["plain"].Redacted {
		t.Errorf("plain server wrongly marked Redacted")
	}
	if !strings.Contains(strings.Join(byName["gateway"].Args, "|"), "Authorization: <redacted>") {
		t.Errorf("header name not kept: %q", byName["gateway"].Args)
	}
}

// TestMCPSecretFormsNeverLeakTOML covers the same forms through codex TOML.
func TestMCPSecretFormsNeverLeakTOML(t *testing.T) {
	const cfg = `[mcp_servers.gateway]
command = "gw"
args = ["--header", "Authorization: Bearer sk-live-0123456789abcdef", "-e", "GITHUB_TOKEN=ghp_0123456789abcdefghijklmnopqrst"]
`
	imp, _ := fakeImporter(map[string]string{testHome + "/.codex/config.toml": cfg})
	s := one(t, imp, "codex")
	assertNoSecrets(t, s, "sk-live-0123456789abcdef", "ghp_0123456789abcdefghijklmnopqrst")
	if len(s.MCP) != 1 || !s.MCP[0].Redacted {
		t.Fatalf("codex gateway not marked Redacted: %+v", s.MCP)
	}
}

func TestDenylistNewPatterns(t *testing.T) {
	for _, name := range []string{
		"api_key.txt", "APIKEY-backup", "api_key_old.json", "dev.npmrc", ".npmrc", ".netrc", ".pgpass",
		"keys.json", "login.keychain-db", "id_rsa", "id_rsa.pub", "id_ed25519", "id_ed25519.bak",
	} {
		if !Denied(testHome + "/x/" + name) {
			t.Errorf("%s should be denylisted", name)
		}
	}
	for _, name := range []string{"CLAUDE.md", "SKILL.md", "config.toml"} {
		if Denied(testHome + "/x/" + name) {
			t.Errorf("%s should not be denylisted", name)
		}
	}
}

func TestSymlinkedSkillDirNotFollowed(t *testing.T) {
	imp, reads := fakeImporter(map[string]string{
		testHome + "/.claude/skills/ln/SKILL.md": "---\ndescription: outside\n---\n",
	})
	readDir := imp.ReadDir
	imp.ReadDir = func(name string) ([]fs.DirEntry, error) {
		entries, err := readDir(name)
		if err != nil || !strings.HasSuffix(name, "/.claude/skills") {
			return entries, err
		}
		var out []fs.DirEntry
		for _, e := range entries {
			if e.Name() != "ln" {
				out = append(out, e)
			}
		}
		return append(out, fakeSymlink{"ln"}), nil
	}
	s := one(t, imp, "claude")
	if len(s.Skills) != 0 || !hasWarning(s, "ln: skill dir is a symlink, skipped") {
		t.Fatalf("top-level symlinked skill dir followed: skills=%+v warnings=%v", s.Skills, s.Warnings)
	}
	for _, r := range *reads {
		if strings.Contains(r, "/ln/") {
			t.Errorf("symlinked skill dir was read: %s", r)
		}
	}
}
