package agentconfig

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	testHome    = "/home/t"
	testProject = "/work/proj"
)

// fakeImporter builds an Importer over an in-memory filesystem. Keys are
// absolute paths. The returned slice records every name that reached the
// injected ReadFile, so tests can check what was touched.
func fakeImporter(files map[string]string) (*Importer, *[]string) {
	m := fstest.MapFS{}
	for p, body := range files {
		m[strings.TrimPrefix(p, "/")] = &fstest.MapFile{Data: []byte(body)}
	}
	var reads []string
	imp := &Importer{
		Home:       testHome,
		ProjectDir: testProject,
		ReadFile: func(name string) ([]byte, error) {
			reads = append(reads, name)
			return fs.ReadFile(m, strings.TrimPrefix(name, "/"))
		},
		ReadDir: func(name string) ([]fs.DirEntry, error) {
			return fs.ReadDir(m, strings.TrimPrefix(name, "/"))
		},
	}
	return imp, &reads
}

func one(t *testing.T, imp *Importer, agent string) Snapshot {
	t.Helper()
	snaps := imp.ImportAll(context.Background(), []string{agent})
	if len(snaps) != 1 {
		t.Fatalf("ImportAll returned %d snapshots, want 1", len(snaps))
	}
	return snaps[0]
}

func hasWarning(s Snapshot, sub string) bool {
	for _, w := range s.Warnings {
		if strings.Contains(w.Line(), sub) {
			return true
		}
	}
	return false
}

func assertNoSecrets(t *testing.T, s Snapshot, secrets ...string) {
	t.Helper()
	dump := fmt.Sprintf("%#v", s)
	for _, sec := range secrets {
		if strings.Contains(dump, sec) {
			t.Errorf("snapshot leaks secret %q", sec)
		}
	}
}

func TestClaudeFixture(t *testing.T) {
	imp, _ := fakeImporter(map[string]string{
		testHome + "/.claude/CLAUDE.md":                 "# global\nbe terse\n",
		testProject + "/CLAUDE.md":                      "project rules",
		testHome + "/.claude/skills/alpha/SKILL.md":     "---\nname: alpha\ndescription: Does alpha things\n---\n# body",
		testHome + "/.claude/skills/beta/SKILL.md":      "---\ndescription: \"Quoted: desc\"\n---\n",
		testHome + "/.claude/skills/gamma/SKILL.md":     "---\nname: gamma\ndescription: >\n  folded first\n  second line\nmodel: x\n---\n",
		testHome + "/.claude/skills/.hidden/SKILL.md":   "---\ndescription: hidden\n---\n",
		testHome + "/.claude/skills/nofront/readme.txt": "no SKILL.md here",
		testProject + "/.mcp.json": `{"mcpServers": {
			"local": {"command": "npx", "args": ["-y", "pkg", "--api-key=ARGSECRET"],
				"env": {"GITHUB_TOKEN": "ghp_SECRETVALUE", "DEBUG": "1"},
				"headers": {"Authorization": "Bearer HDRSECRET"}},
			"remote": {"type": "http", "url": "https://u:PASSSECRET@example.com/mcp?token=URLSECRET"},
			"events": {"type": "sse", "url": "https://example.com/sse"}
		}}`,
	})

	s := one(t, imp, "claude")

	if len(s.Instructions) != 2 {
		t.Fatalf("instructions = %d, want 2", len(s.Instructions))
	}
	if s.Instructions[0].Scope != ScopeUser || s.Instructions[1].Scope != ScopeProject {
		t.Errorf("scopes = %q, %q", s.Instructions[0].Scope, s.Instructions[1].Scope)
	}
	if s.Instructions[0].Content != "# global\nbe terse\n" || s.Instructions[0].Bytes != len("# global\nbe terse\n") {
		t.Errorf("user instruction = %+v", s.Instructions[0])
	}

	byName := map[string]Skill{}
	for _, sk := range s.Skills {
		byName[sk.Name] = sk
	}
	if len(s.Skills) != 3 {
		t.Fatalf("skills = %d (%v), want 3 (hidden and non-SKILL dirs skipped)", len(s.Skills), s.Skills)
	}
	if got := byName["alpha"].Description; got != "Does alpha things" {
		t.Errorf("alpha description = %q", got)
	}
	if got := byName["beta"].Description; got != "Quoted: desc" {
		t.Errorf("beta description = %q (dir name used as fallback name)", got)
	}
	if got := byName["gamma"].Description; got != "folded first second line" {
		t.Errorf("gamma description = %q", got)
	}

	if len(s.MCP) != 3 {
		t.Fatalf("mcp = %d, want 3: %+v", len(s.MCP), s.MCP)
	}
	// Servers come out sorted by name: events, local, remote.
	mcp := map[string]MCPServer{}
	for _, m := range s.MCP {
		mcp[m.Name] = m
	}
	local := mcp["local"]
	if local.Transport != "stdio" || local.Command != "npx" {
		t.Errorf("local = %+v", local)
	}
	if strings.Join(local.EnvKeys, ",") != "DEBUG,GITHUB_TOKEN" {
		t.Errorf("local env keys = %v", local.EnvKeys)
	}
	if len(local.Args) != 3 || local.Args[2] != "--api-key=<redacted>" {
		t.Errorf("secret arg not redacted: %q", local.Args)
	}
	if remote := mcp["remote"]; remote.Transport != "http" || remote.URL != "https://example.com/mcp" {
		t.Errorf("remote = %+v (userinfo and query must be stripped)", remote)
	}
	if mcp["events"].Transport != "sse" {
		t.Errorf("events transport = %q", mcp["events"].Transport)
	}
	if !hasWarning(s, "user-scope Claude MCP servers not imported") {
		t.Errorf("missing user-scope warning: %v", s.Warnings)
	}

	assertNoSecrets(t, s, "ghp_SECRETVALUE", "HDRSECRET", "ARGSECRET", "PASSSECRET", "URLSECRET")
}

func TestCodexFixture(t *testing.T) {
	imp, reads := fakeImporter(map[string]string{
		testHome + "/.codex/AGENTS.md":              "codex rules",
		testHome + "/.codex/skills/review/SKILL.md": "---\ndescription: Review code\n---\n",
		testHome + "/.codex/auth.json":              `{"tokens":"AUTHSECRET"}`,
		testHome + "/.codex/config.toml": `model = "x"

[mcp_servers.fs]
command = "uvx"
args = ["mcp-fs"]

[mcp_servers.fs.env]
FS_ROOT_TOKEN = "CODEX_ENVSECRET"

[mcp_servers.api]
url = "https://api.example.com/mcp"
env_vars = ["API_KEY_NAME"]

[mcp_servers.api.http_headers]
X-Key = "HDRSECRET2"
`,
	})

	s := one(t, imp, "codex")

	if len(s.Instructions) != 1 || s.Instructions[0].Content != "codex rules" {
		t.Fatalf("instructions = %+v", s.Instructions)
	}
	if len(s.Skills) != 1 || s.Skills[0].Name != "review" || s.Skills[0].Description != "Review code" {
		t.Fatalf("skills = %+v", s.Skills)
	}
	if len(s.MCP) != 2 {
		t.Fatalf("mcp = %+v", s.MCP)
	}
	fsSrv := s.MCP[0]
	if fsSrv.Name != "fs" || fsSrv.Transport != "stdio" || fsSrv.Command != "uvx" || len(fsSrv.Args) != 1 {
		t.Errorf("fs = %+v", fsSrv)
	}
	if strings.Join(fsSrv.EnvKeys, ",") != "FS_ROOT_TOKEN" {
		t.Errorf("fs env keys = %v", fsSrv.EnvKeys)
	}
	api := s.MCP[1]
	if api.Transport != "http" || api.URL != "https://api.example.com/mcp" || strings.Join(api.EnvKeys, ",") != "API_KEY_NAME" {
		t.Errorf("api = %+v", api)
	}
	assertNoSecrets(t, s, "CODEX_ENVSECRET", "HDRSECRET2", "AUTHSECRET")
	for _, r := range *reads {
		if strings.Contains(r, "auth.json") {
			t.Errorf("auth.json was requested: %s", r)
		}
	}
}

func TestVibeFixture(t *testing.T) {
	imp, reads := fakeImporter(map[string]string{
		testHome + "/.vibe/AGENTS.md": "vibe rules",
		testHome + "/.vibe/.env":      "VIBE_ENVSECRET=abc",
		testHome + "/.vibe/config.toml": `active_model = "m"

[[mcp_servers]]
name = "bm"
transport = "stdio"
command = "basic-memory"
args = ["mcp"]

[[mcp_servers]]
name = "web"
transport = "streamable-http"
url = "http://localhost:9000/mcp"

[mcp_servers.env]
WEB_KEY = "VIBE_ENVSECRET2"
`,
	})

	s := one(t, imp, "vibe")

	if len(s.Instructions) != 1 {
		t.Fatalf("instructions = %+v", s.Instructions)
	}
	if len(s.Skills) != 0 {
		t.Errorf("skills = %+v, want none", s.Skills)
	}
	if len(s.MCP) != 2 {
		t.Fatalf("mcp = %+v", s.MCP)
	}
	if s.MCP[0].Name != "bm" || s.MCP[0].Transport != "stdio" || s.MCP[0].Command != "basic-memory" {
		t.Errorf("bm = %+v", s.MCP[0])
	}
	if s.MCP[1].Transport != "http" || s.MCP[1].URL != "http://localhost:9000/mcp" {
		t.Errorf("web = %+v", s.MCP[1])
	}
	assertNoSecrets(t, s, "VIBE_ENVSECRET", "VIBE_ENVSECRET2")
	for _, r := range *reads {
		if strings.HasSuffix(r, ".env") {
			t.Errorf(".env was requested: %s", r)
		}
	}
}

func TestHermesFixture(t *testing.T) {
	imp, _ := fakeImporter(map[string]string{
		testHome + "/.hermes/SOUL.md":                               "soul text",
		testHome + "/.hermes/config.yaml":                           "mcp_servers:\n  x:\n    command: srv\n    env:\n      K: HERMESSECRET\n",
		testHome + "/.hermes/skills/apple/imessage/SKILL.md":        "---\ndescription: Send iMessage\n---\n",
		testHome + "/.hermes/skills/.archive/old/SKILL.md":          "---\ndescription: archived\n---\n",
		testHome + "/.hermes/skills/reverse/SKILL.md":               "---\ndescription: Category with its own SKILL.md\n---\n",
		testHome + "/.hermes/skills/reverse/skills/deep/SKILL.md":   "---\ndescription: Nested skill\n---\n",
		testHome + "/.hermes/skills/apple/imessage/references/x.md": "ignored",
	})

	s := one(t, imp, "hermes")

	if len(s.Instructions) != 1 || s.Instructions[0].Path != testHome+"/.hermes/SOUL.md" {
		t.Fatalf("instructions = %+v", s.Instructions)
	}
	// Sorted walk: apple/imessage, reverse (category SKILL.md), then the nested
	// reverse/skills/deep. .archive is skipped.
	if len(s.Skills) != 3 || s.Skills[0].Name != "imessage" || s.Skills[0].Description != "Send iMessage" ||
		s.Skills[1].Name != "reverse" || s.Skills[2].Name != "deep" || s.Skills[2].Description != "Nested skill" {
		t.Fatalf("skills = %+v (nested skills under a SKILL.md category found, .archive skipped)", s.Skills)
	}
	if len(s.MCP) != 1 || s.MCP[0].Name != "x" || s.MCP[0].Command != "srv" || len(s.MCP[0].EnvKeys) != 1 {
		t.Errorf("hermes MCP = %+v, want one stdio server with env name K", s.MCP)
	}
	if hasWarning(s, "hermes") {
		t.Errorf("unexpected hermes warning: %v", s.Warnings)
	}
	assertNoSecrets(t, s, "HERMESSECRET")
}

func TestMissingEverythingIsNotAnError(t *testing.T) {
	imp, _ := fakeImporter(map[string]string{})
	for _, snap := range imp.ImportAll(context.Background(), []string{"claude", "codex", "vibe", "hermes"}) {
		if len(snap.Instructions)+len(snap.Skills)+len(snap.MCP) != 0 {
			t.Errorf("%s: unexpected content %+v", snap.Agent, snap)
		}
		for _, w := range snap.Warnings {
			if !strings.Contains(w.Message, "user-scope") {
				t.Errorf("%s: unexpected warning %q", snap.Agent, w.Line())
			}
		}
	}
}

func TestMalformedConfigsWarnButDoNotFail(t *testing.T) {
	imp, _ := fakeImporter(map[string]string{
		testHome + "/.codex/config.toml": "[[[broken = ",
		testHome + "/.vibe/config.toml":  "[[mcp_servers]\nname = \"x\"",
		testProject + "/.mcp.json":       "{not json",
		testHome + "/.codex/AGENTS.md":   "still imported",
	})
	for _, agent := range []string{"codex", "vibe", "claude"} {
		s := one(t, imp, agent)
		if len(s.MCP) != 0 {
			t.Errorf("%s: MCP = %+v, want none", agent, s.MCP)
		}
		if !hasWarning(s, "malformed") {
			t.Errorf("%s: no malformed warning: %v", agent, s.Warnings)
		}
	}
	s := one(t, imp, "codex")
	if len(s.Instructions) != 1 {
		t.Errorf("codex instructions should survive a broken config.toml: %+v", s.Instructions)
	}
}

func TestUnknownAgentWarns(t *testing.T) {
	imp, _ := fakeImporter(nil)
	s := one(t, imp, "nope")
	if !hasWarning(s, `unknown agent "nope"`) {
		t.Errorf("warnings = %v", s.Warnings)
	}
}

func TestDenylistRefusesCredentialNames(t *testing.T) {
	imp, reads := fakeImporter(map[string]string{
		testHome + "/.vibe/.env":         "x",
		testHome + "/.codex/auth.json":   "x",
		testHome + "/.claude.json":       "x",
		testHome + "/.ssh/id.pem":        "x",
		testHome + "/keys/deploy.KEY":    "x",
		testHome + "/x/Secret-Notes.txt": "x",
		testHome + "/x/my_tokens.md":     "x",
		testHome + "/x/credentials.toml": "x",
		testHome + "/x/oauth_cache.json": "x",
		testHome + "/x/session.json":     "x",
		testHome + "/x/CLAUDE.md":        "fine",
	})
	denied := []string{
		testHome + "/.vibe/.env",
		testHome + "/.vibe/.ENV.local",
		testHome + "/.codex/auth.json",
		testHome + "/.claude.json",
		testHome + "/.ssh/id.pem",
		testHome + "/keys/deploy.KEY",
		testHome + "/x/Secret-Notes.txt",
		testHome + "/x/my_tokens.md",
		testHome + "/x/credentials.toml",
		testHome + "/x/oauth_cache.json",
		testHome + "/x/session.json",
	}
	for _, p := range denied {
		_, err := imp.readFile(p)
		if !errors.Is(err, ErrDenied) {
			t.Errorf("readFile(%s) err = %v, want ErrDenied", p, err)
		}
	}
	if len(*reads) != 0 {
		t.Errorf("denied names reached the injected ReadFile: %v", *reads)
	}
	if _, err := imp.readFile(testHome + "/x/CLAUDE.md"); err != nil {
		t.Errorf("CLAUDE.md should be readable: %v", err)
	}
}

func TestInstructionSizeCap(t *testing.T) {
	// An instruction over the cap is refused, not truncated: a cut prompt is a
	// different prompt.
	big := strings.Repeat("e", maxFileBytes+1)
	imp, _ := fakeImporter(map[string]string{testHome + "/.codex/AGENTS.md": big})
	s := one(t, imp, "codex")
	if len(s.Instructions) != 0 {
		t.Fatalf("oversize instruction imported: %d bytes", len(s.Instructions[0].Content))
	}
	if !hasWarning(s, "too large") {
		t.Errorf("no too-large warning: %v", s.Warnings)
	}
}

func TestOversizeSkillIsSkipped(t *testing.T) {
	body := "---\ndescription: big skill\n---\n" + strings.Repeat("x", maxSkillFileBytes+5)
	imp, _ := fakeImporter(map[string]string{testHome + "/.claude/skills/big/SKILL.md": body})
	s := one(t, imp, "claude")
	if len(s.Skills) != 0 {
		t.Fatalf("oversize skill imported: %+v", s.Skills)
	}
	if !hasWarning(s, "skill skipped") {
		t.Errorf("no skip warning: %v", s.Warnings)
	}
}

func TestSkillTreeCopiesFilesAndSkipsJunk(t *testing.T) {
	bin := "\x00\x01\xff binary \x80"
	imp, _ := fakeImporter(map[string]string{
		testHome + "/.claude/skills/tool/SKILL.md":            "---\ndescription: tool\n---\n",
		testHome + "/.claude/skills/tool/scripts/run.sh":      "echo run\n",
		testHome + "/.claude/skills/tool/assets/blob.bin":     bin,
		testHome + "/.claude/skills/tool/.git/HEAD":           "ref",
		testHome + "/.claude/skills/tool/__pycache__/x.pyc":   "pyc",
		testHome + "/.claude/skills/tool/node_modules/m/i.js": "js",
		testHome + "/.claude/skills/tool/token.txt":           "sk-live-0123456789abcdef",
		testHome + "/.claude/skills/tool/.bearcub-managed":    "marker",
	})
	s := one(t, imp, "claude")
	if len(s.Skills) != 1 {
		t.Fatalf("skills = %+v", s.Skills)
	}
	files := s.Skills[0].Files
	want := map[string]bool{"SKILL.md": true, "scripts/run.sh": true, "assets/blob.bin": true}
	if len(files) != len(want) {
		t.Fatalf("files = %v, want %v", keysOf(files), want)
	}
	for k := range want {
		if _, ok := files[k]; !ok {
			t.Errorf("missing %s", k)
		}
	}
	if string(files["assets/blob.bin"]) != bin {
		t.Errorf("binary file not byte-exact")
	}
	if !hasWarning(s, "token.txt") || !hasWarning(s, ".bearcub-managed") {
		t.Errorf("expected warnings for denylisted and reserved names: %v", s.Warnings)
	}
	for _, w := range s.Warnings {
		if strings.Contains(w.Line(), ".git") || strings.Contains(w.Line(), "pyc") {
			t.Errorf("hidden or cache dir should be silent, got %q", w.Line())
		}
	}
}

func TestSkillTreeSkipsSymlinks(t *testing.T) {
	imp, _ := fakeImporter(map[string]string{testHome + "/.claude/skills/ln/SKILL.md": "---\ndescription: ln\n---\n"})
	base := imp.ReadDir
	imp.ReadDir = func(name string) ([]fs.DirEntry, error) {
		entries, err := base(name)
		if err != nil || !strings.HasSuffix(name, "/ln") {
			return entries, err
		}
		return append(entries, fakeSymlink{"link"}), nil
	}
	s := one(t, imp, "claude")
	if len(s.Skills) != 1 || !hasWarning(s, "link skipped: symlink") {
		t.Fatalf("symlink not skipped with a warning: %+v %v", s.Skills, s.Warnings)
	}
}

type fakeSymlink struct{ name string }

func (f fakeSymlink) Name() string               { return f.name }
func (f fakeSymlink) IsDir() bool                { return false }
func (f fakeSymlink) Type() fs.FileMode          { return fs.ModeSymlink }
func (f fakeSymlink) Info() (fs.FileInfo, error) { return nil, fs.ErrInvalid }

func keysOf[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestParseFrontmatter(t *testing.T) {
	cases := []struct {
		src, name, desc string
	}{
		{"", "", ""},
		{"no frontmatter\ndescription: nope", "", ""},
		{"---\nname: a\ndescription: b\n---", "a", "b"},
		{"---\r\nname: 'it''s'\r\ndescription: \"c\"\r\n---", "it's", "c"},
		{"---\ndescription: x: y\n---", "", "x: y"},
		{"---\n  description: indented\n---", "", ""},
		{"\ufeff---\ndescription: bom\n---", "", "bom"},
		{"---\ndescription: |\n  line1\n  line2\nname: n\n---", "n", "line1 line2"},
		{"---\ndescription: unterminated", "", "unterminated"},
	}
	for _, c := range cases {
		n, d := parseFrontmatter(c.src)
		if n != c.name || d != c.desc {
			t.Errorf("parseFrontmatter(%q) = (%q, %q), want (%q, %q)", c.src, n, d, c.name, c.desc)
		}
	}
}

func TestRedactArgs(t *testing.T) {
	got, changed := redactArgs([]string{"serve", "--token", "TOK1", "--port=80", "--password=PW", "--api-key", "--verbose"})
	want := []string{"serve", "--token", "<redacted>", "--port=80", "--password=<redacted>", "--api-key", "--verbose"}
	if strings.Join(got, "|") != strings.Join(want, "|") || !changed {
		t.Errorf("redactArgs = %q (changed %v), want %q", got, changed, want)
	}
	if out, changed := redactArgs(nil); out != nil || changed {
		t.Errorf("nil args: got %q, %v", out, changed)
	}
	if _, changed := redactArgs([]string{"--port=80", "stdio"}); changed {
		t.Error("harmless args must not be marked as redacted")
	}
}

func TestReadErrorIsWarningNotFailure(t *testing.T) {
	imp := &Importer{
		Home: testHome,
		ReadFile: func(name string) ([]byte, error) {
			return nil, errors.New("permission denied")
		},
		ReadDir: func(name string) ([]fs.DirEntry, error) {
			return nil, errors.New("permission denied")
		},
	}
	s := one(t, imp, "claude")
	if len(s.Instructions) != 0 || !hasWarning(s, "not read") || !hasWarning(s, "skills dir not read") {
		t.Errorf("snapshot = %+v", s)
	}
}

func TestImportAllCancelled(t *testing.T) {
	imp, _ := fakeImporter(nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	snaps := imp.ImportAll(ctx, []string{"claude", "vibe"})
	if len(snaps) != 2 || !hasWarning(snaps[0], "cancelled") || !hasWarning(snaps[1], "cancelled") {
		t.Errorf("snaps = %+v", snaps)
	}
}
