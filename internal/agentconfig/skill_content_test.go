package agentconfig

import (
	"io/fs"
	"strings"
	"testing"
)

// fakeEntry is a directory entry of a chosen type, for SKILL.md checks.
type fakeEntry struct {
	name string
	mode fs.FileMode
}

func (f fakeEntry) Name() string               { return f.name }
func (f fakeEntry) IsDir() bool                { return false }
func (f fakeEntry) Type() fs.FileMode          { return f.mode }
func (f fakeEntry) Info() (fs.FileInfo, error) { return nil, fs.ErrInvalid }

// replaceEntry makes ReadDir of the skill directory "sec" report name with
// the given type, so the file on the map is seen as a symlink or a pipe.
func replaceEntry(imp *Importer, name string, mode fs.FileMode) {
	base := imp.ReadDir
	imp.ReadDir = func(dir string) ([]fs.DirEntry, error) {
		entries, err := base(dir)
		if err != nil || !strings.HasSuffix(dir, "/sec") {
			return entries, err
		}
		for i, e := range entries {
			if e.Name() == name {
				entries[i] = fakeEntry{name, mode}
			}
		}
		return entries, nil
	}
}

const secSkillMD = "---\nname: sec\ndescription: docs\n---\n"

const pemBody = "-----BEGIN RSA PRIVATE KEY-----\nMIIBOgIBAAJBAKj34GkxFhD90vcNLYLInFEX6Ppy1tPf9Cnzj4p4WGeKLs1Pt8Qu\n-----END RSA PRIVATE KEY-----\n"

// Every text file in a skill is content-checked, not only soft-named ones.
func TestSkillContentCheckCoversAllTextFiles(t *testing.T) {
	bad := map[string]string{
		"config.json":  "{\"key\": \"" + strings.ReplaceAll(pemBody, "\n", `\n`) + "\"}\n",
		"setup.md":     "# Setup\n\n" + pemBody,
		"gcp.json":     "{\n  \"type\": \"service_account\",\n  \"private_key\": \"-----BEGIN PRIVATE KEY-----\\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\\n-----END PRIVATE KEY-----\\n\",\n  \"project_id\": \"p\"\n}\n",
		"keyfile.yaml": "  \"private_key\": \"-----BEGIN PRIVATE KEY-----\\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\\n\"\n",
		"deploy.sh":    "#!/bin/sh\nexport DB_PASSWORD=Xk9mQ2vLp7RwT4zYc8N\n",
		"ci.txt":       "API_TOKEN=Ab3dEf7hIj1kLm9nOp5q\n",
	}
	files := map[string]string{"SKILL.md": secSkillMD, "ok.md": harmlessDoc}
	for n, body := range bad {
		files[n] = body
	}
	s := one(t, tierImporter(t, files), "claude")
	got := skillFiles(s)
	if got == nil {
		t.Fatalf("skill sec not imported: %+v", s.Skills)
	}
	for n := range bad {
		if _, ok := got[n]; ok {
			t.Errorf("%s with secret-shaped content was imported", n)
		}
	}
	if _, ok := got["ok.md"]; !ok {
		t.Errorf("harmless doc not imported: %v", s.Warnings)
	}
	for n := range bad {
		if !hasWarning(s, n+": skill file") && !hasWarning(s, n) {
			t.Errorf("no warning for %s", n)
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

// A secret in SKILL.md skips the whole skill.
func TestSkillMDWithSecretSkipsSkill(t *testing.T) {
	files := map[string]string{
		"SKILL.md": "---\nname: sec\ndescription: docs\n---\n\n" + pemBody,
		"ok.md":    harmlessDoc,
	}
	s := one(t, tierImporter(t, files), "claude")
	if len(s.Skills) != 0 {
		t.Fatalf("skill with secret SKILL.md imported: %+v", s.Skills)
	}
	if !hasWarning(s, "secret-shaped content") {
		t.Errorf("no secret-shaped warning: %v", s.Warnings)
	}
}

// Hard-deny names added for the skill tree are never opened.
func TestSkillTierNewHardPatternsNeverOpened(t *testing.T) {
	hard := []string{
		"prod.env", "app.env.local", ".envrc", "vars.tfvars", "terraform.tfstate",
		"service-account-prod.json", "deploy-sa.json", "app.keystore", "release.jks",
	}
	files := map[string]string{"SKILL.md": secSkillMD}
	for _, n := range hard {
		files["hard/"+n] = "harmless looking body\n"
	}
	s := one(t, tierImporter(t, files), "claude")
	for _, n := range hard {
		if !hasWarning(s, n) {
			t.Errorf("no denylist warning for %s: %v", n, s.Warnings)
		}
	}
	if got := skillFiles(s); len(got) != 1 {
		t.Errorf("hard-deny files imported: %v", keysOf(got))
	}
}

// A binary file (NUL in the first 8 KB) is imported as before, not scanned.
// A NUL byte does not exempt a file from the content check: a PEM key behind
// a NUL prefix in a .bin file is refused, and the same for SKILL.md.
func TestSkillNULByteDoesNotHideSecret(t *testing.T) {
	nul := "\x00\x01" + pemBody
	s := one(t, tierImporter(t, map[string]string{"SKILL.md": secSkillMD, "assets/blob.bin": nul}), "claude")
	if _, ok := skillFiles(s)["assets/blob.bin"]; ok {
		t.Errorf("NUL-prefixed secret file imported: %v", s.Warnings)
	}
	if !hasWarning(s, "assets/blob.bin skipped: secret-shaped content") {
		t.Errorf("no secret warning for blob.bin: %v", s.Warnings)
	}
	s = one(t, tierImporter(t, map[string]string{"SKILL.md": "\x00" + pemBody}), "claude")
	if len(s.Skills) != 0 {
		t.Errorf("NUL-prefixed SKILL.md with PEM imported: %+v", s.Skills)
	}
}

// A binary extension alone does not exempt a file: logo.png without PNG magic
// is scanned as text and refused, as the PEM key in it is secret-shaped.
func TestSkillBinaryExtensionWithoutMagicIsScanned(t *testing.T) {
	files := map[string]string{"SKILL.md": secSkillMD, "assets/logo.png": "\x00\x01" + pemBody}
	s := one(t, tierImporter(t, files), "claude")
	if _, ok := skillFiles(s)["assets/logo.png"]; ok {
		t.Errorf("logo.png with a PEM key and no PNG magic was imported")
	}
}

// A symlinked SKILL.md is refused even though the target is an ordinary file.
func TestSkillMDSymlinkRefused(t *testing.T) {
	imp := tierImporter(t, map[string]string{"SKILL.md": secSkillMD})
	replaceEntry(imp, "SKILL.md", fs.ModeSymlink)
	s := one(t, imp, "claude")
	if len(s.Skills) != 0 {
		t.Fatalf("symlinked SKILL.md imported: %+v", s.Skills)
	}
	if !hasWarning(s, "SKILL.md is a symlink, skipped") {
		t.Errorf("no symlink warning: %v", s.Warnings)
	}
}

// A SKILL.md that is not a regular file (a pipe here) is refused too.
func TestSkillMDNotRegularRefused(t *testing.T) {
	imp := tierImporter(t, map[string]string{"SKILL.md": secSkillMD})
	replaceEntry(imp, "SKILL.md", fs.ModeNamedPipe)
	s := one(t, imp, "claude")
	if len(s.Skills) != 0 {
		t.Fatalf("non-regular SKILL.md imported: %+v", s.Skills)
	}
	if !hasWarning(s, "SKILL.md is not a regular file, skipped") {
		t.Errorf("no warning: %v", s.Warnings)
	}
}

// A vendored SKILL.md under node_modules, __pycache__ or a hidden directory is
// not a skill: scanSkills skips the same directories readSkillTree does.
func TestVendoredSkillMDIsNotImported(t *testing.T) {
	const body = "---\ndescription: vendored\n---\n"
	imp, _ := fakeImporter(map[string]string{
		testHome + "/.claude/skills/node_modules/pkg/SKILL.md": body,
		testHome + "/.claude/skills/__pycache__/SKILL.md":      body,
		testHome + "/.claude/skills/.hidden/SKILL.md":          body,
		testHome + "/.claude/skills/real/SKILL.md":             body,
	})
	s := one(t, imp, "claude")
	if len(s.Skills) != 1 || s.Skills[0].Name != "real" {
		var names []string
		for _, sk := range s.Skills {
			names = append(names, sk.Name)
		}
		t.Fatalf("skills = %v, want only real; warnings %v", names, s.Warnings)
	}
}

// Docs that name a credential variable without a real value are not refused:
// the old rule refused these (sk- inside words, Bearer prose, placeholders).
func TestSkillDocsWithPlaceholdersAreImported(t *testing.T) {
	docs := map[string]string{
		"setup.md": "Set `GITHUB_TOKEN=` in your shell.\n" +
			"WANDB_API_KEY=your_key_here\n" +
			"API_KEY=<your key>\n" +
			"export GITHUB_TOKEN=ghp_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n" +
			"Authorization: Bearer $TOKEN\n" +
			"Bearer token auth is used by the API.\n" +
			"The task-execution and risk-assessment steps follow.\n",
		"env-example.txt": "TOKEN=\"\"\nSECRET=changeme-please-1\n",
	}
	files := map[string]string{"SKILL.md": secSkillMD}
	for n, body := range docs {
		files[n] = body
	}
	s := one(t, tierImporter(t, files), "claude")
	got := skillFiles(s)
	for n := range docs {
		if _, ok := got[n]; !ok {
			t.Errorf("%s refused: %v", n, s.Warnings)
		}
	}
}
