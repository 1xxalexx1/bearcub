package agentconfig

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

// tierImporter is an in-memory importer whose ReadFile fails the test when it
// is asked for anything under a hard-deny directory. Names are relative to
// the skill-tree root "/home/t/.claude/skills/sec".
func tierImporter(t *testing.T, files map[string]string) *Importer {
	t.Helper()
	m := fstest.MapFS{}
	for rel, body := range files {
		m[strings.TrimPrefix(testHome+"/.claude/skills/sec/"+rel, "/")] = &fstest.MapFile{Data: []byte(body)}
	}
	return &Importer{
		Home:       testHome,
		ProjectDir: testProject,
		ReadDir:    func(name string) ([]fs.DirEntry, error) { return fs.ReadDir(m, strings.TrimPrefix(name, "/")) },
		ReadFile: func(name string) ([]byte, error) {
			if strings.Contains(name, "/sec/hard/") {
				t.Errorf("hard-deny file was opened: %s", name)
				return nil, errors.New("opened")
			}
			return fs.ReadFile(m, strings.TrimPrefix(name, "/"))
		},
	}
}

// skillFiles returns the files of the single skill named sec, or nil.
func skillFiles(s Snapshot) map[string][]byte {
	for _, sk := range s.Skills {
		if sk.Name == "sec" {
			return sk.Files
		}
	}
	return nil
}

const harmlessDoc = "# Checklist\n\nCheck SPF and DKIM before sending.\n"

// The real examples from the dev machine must import.
func TestSkillTierRealDocsImported(t *testing.T) {
	names := []string{
		"email-auth-checklist.md",
		"jwt-oauth-testing.md",
		"precedent-auth.md",
		"seed-003_web-api-auth-bypass.md",
		"portal-auth-for-third-party-apps.md",
		"notes/author.md",
	}
	files := map[string]string{"SKILL.md": "---\nname: sec\ndescription: docs\n---\n"}
	for _, n := range names {
		files[n] = harmlessDoc
	}
	s := one(t, tierImporter(t, files), "claude")
	got := skillFiles(s)
	if got == nil {
		t.Fatalf("skill sec not imported: %+v", s.Skills)
	}
	for _, n := range names {
		if _, ok := got[n]; !ok {
			t.Errorf("%s not imported; warnings: %v", n, s.Warnings)
		}
	}
	if n := countNonNotice(s); n != 0 {
		t.Errorf("unexpected warnings: %v", s.Warnings)
	}
}

// countNonNotice counts warnings other than the always-present Claude
// user-scope notice.
func countNonNotice(s Snapshot) int {
	n := 0
	for _, w := range s.Warnings {
		if w.Kind != WarnNotImported {
			n++
		}
	}
	return n
}

// Soft names with secret-shaped content are refused with the content warning.
func TestSkillTierSoftNameWithSecretRefused(t *testing.T) {
	secrets := map[string]string{
		"email-auth-checklist.md": "Use sk-live-0123456789abcdef in the header.\n",
		"auth-keys-notes.txt":     pemBody,
		"precedent-auth.rst":      "Authorization: Bearer 0123456789abcdef.ghi.jkl\n",
	}
	files := map[string]string{"SKILL.md": "---\nname: sec\ndescription: docs\n---\n"}
	for n, body := range secrets {
		files[n] = body
	}
	s := one(t, tierImporter(t, files), "claude")
	got := skillFiles(s)
	for n := range secrets {
		if _, ok := got[n]; ok {
			t.Errorf("%s with a secret was imported", n)
		}
		if !hasWarning(s, n) {
			t.Errorf("no warning for %s: %v", n, s.Warnings)
		}
	}
	for _, w := range s.Warnings {
		if w.Kind == WarnNotImported {
			continue
		}
		if !strings.Contains(w.Message, "secret-shaped content") {
			t.Errorf("warning should name the content: %q", w.Line())
		}
	}
}

// Soft names outside the documentation extensions stay refused, even with
// harmless content. Scripts with soft names are never imported.
func TestSkillTierSoftScriptsRefused(t *testing.T) {
	files := map[string]string{
		"SKILL.md":                "---\nname: sec\ndescription: docs\n---\n",
		"git-credential-token.py": "print('hello')\n",
		"auth-helper.sh":          "echo hi\n",
		"auth-data.json":          "{}\n",
	}
	s := one(t, tierImporter(t, files), "claude")
	got := skillFiles(s)
	for _, n := range []string{"git-credential-token.py", "auth-helper.sh", "auth-data.json"} {
		if _, ok := got[n]; ok {
			t.Errorf("%s was imported", n)
		}
		if !hasWarning(s, n) {
			t.Errorf("no warning for %s: %v", n, s.Warnings)
		}
	}
}

// Hard-deny names are refused without the file being opened: the importer's
// ReadFile fails the test for anything under hard/.
func TestSkillTierHardDenyNeverOpened(t *testing.T) {
	hard := []string{
		"auth.json", "credentials", "credentials.json", ".credentials.json",
		".env", ".env.local", "server.pem", "deploy.key", "bundle.p12", "bundle.pfx",
		"id_rsa", "id_ed25519.bak", "id_ecdsa", "vault.kdbx", "hosts.yml",
		".netrc", ".npmrc", ".pypirc", ".git-credentials", "kubeconfig",
		"token", "token.json", "gh.token", "oauth-client.json", "session-1.json",
		"cookies.txt", "keys.json", ".claude.json", ".pgpass", "api_key.txt",
		"login.keychain-db",
	}
	files := map[string]string{"SKILL.md": "---\nname: sec\ndescription: docs\n---\n"}
	for _, n := range hard {
		files["hard/"+n] = "harmless looking body\n"
	}
	s := one(t, tierImporter(t, files), "claude")
	if got := skillFiles(s); got != nil {
		if len(got) != 1 {
			t.Errorf("hard-deny files imported: %v", keysOf(got))
		}
	}
	for _, n := range hard {
		if !hasWarning(s, n) {
			t.Errorf("no denylist warning for %s", n)
		}
	}
	for _, w := range s.Warnings {
		if w.Kind != WarnDenylisted && w.Kind != WarnNotImported {
			t.Errorf("unexpected warning kind: %s", w.Line())
		}
	}
	// .config is hidden, so a walk never reaches gh/ under it. The directory
	// rule is still applied to the path itself.
	if tier := skillNameTier("tools/.config/gh/config.txt"); tier != tierHard {
		t.Errorf("DeniedPath dir: tier = %v, want hard", tier)
	}
}

// The strict name rule still applies to everything outside skill trees.
func TestSkillTierInstructionNamesStayStrict(t *testing.T) {
	if !Denied(testHome + "/x/email-auth-checklist.md") {
		t.Error("Denied must stay strict for non-skill callers (attach, configwrite)")
	}
	if _, err := (&Importer{ReadFile: nil}).readFile(testHome + "/x/email-auth-checklist.md"); !errors.Is(err, ErrDenied) {
		t.Errorf("readFile err = %v, want ErrDenied", err)
	}
}
