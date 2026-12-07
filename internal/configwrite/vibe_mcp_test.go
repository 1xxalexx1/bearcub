package configwrite

import (
	"os"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// vibeOriginal is a hand-written Vibe config. Comments, key order and the
// unowned [[mcp_servers]] entry must survive every write byte for byte.
const vibeOriginal = `# Vibe settings, kept by hand.
model = "devstral"

[ui]
theme = "dark" # trailing comment stays

# Not managed by bearcub.
[[mcp_servers]]
name = "other"
transport = "stdio"
command = "other-bin"

[profiles.work]
api = "x"
`

// vibeIdenticalFiles is an unowned entry with the same shape as the Vibe test
// server "files" (stdio, npx, args, no env).
const vibeIdenticalFiles = vibeOriginal + `
[[mcp_servers]]
name = "files"
transport = "stdio"
command = "npx"
args = ["-y", "fs-server"]
`

// vibeOnly is onlyMCP without the env name on "files": Vibe cannot be given
// env references, so an env-bearing server is skipped (see TestVibeEnvServerSkipped).
func vibeOnly(f fixture) canon.Store {
	s := onlyMCP(f)
	s.MCP["files"] = canon.MCPServer{Name: "files", Transport: "stdio", Command: "npx",
		Args: []string{"-y", "fs-server"}}
	return s
}

func TestVibeOwnedRoundTrip(t *testing.T) {
	f := newFixture(t)
	p := f.put(".vibe/config.toml", vibeOriginal)
	s := vibeOnly(f)

	mustApply(t, mustPlan(t, "vibe", s, f), f.backup)
	got := f.read(p)
	if !strings.HasPrefix(got, vibeOriginal) {
		t.Fatalf("unowned bytes changed on add:\n%s", got)
	}
	if !strings.Contains(got, vibeBegin) || !strings.Contains(got, `name = "files"`) {
		t.Fatalf("owned server not written:\n%s", got)
	}
	if strings.Contains(got, "env") {
		t.Fatalf("no env table may be written for vibe:\n%s", got)
	}
	if left := actionable(mustPlan(t, "vibe", s, f)); len(left) != 0 {
		t.Fatalf("second plan not empty: %+v", left)
	}

	// Update the owned entry in place.
	s.MCP["files"] = canon.MCPServer{Name: "files", Transport: "stdio", Command: "npx",
		Args: []string{"-y", "fs-server", "--v2"}}
	mustApply(t, mustPlan(t, "vibe", s, f), f.backup)
	got = f.read(p)
	if !strings.HasPrefix(got, vibeOriginal) || !strings.Contains(got, `"--v2"`) {
		t.Fatalf("update wrong:\n%s", got)
	}

	// Drop it from the profile: the file goes back to the original bytes.
	s.MCP = map[string]canon.MCPServer{}
	s.Profiles = allProfiles(s)
	mustApply(t, mustPlan(t, "vibe", s, f), f.backup)
	if got := f.read(p); got != vibeOriginal {
		t.Fatalf("remove did not restore the original bytes:\n%q", got)
	}
}

func TestVibeRestoreReturnsExactBytes(t *testing.T) {
	f := newFixture(t)
	p := f.put(".vibe/config.toml", vibeOriginal)
	ts, err := Apply(mustPlan(t, "vibe", vibeOnly(f), f), f.backup)
	if err != nil || ts == "" {
		t.Fatalf("apply: ts=%q err=%v", ts, err)
	}
	if err := Restore(f.backup, ts); err != nil {
		t.Fatal(err)
	}
	if got := f.read(p); got != vibeOriginal {
		t.Fatalf("restore changed the file:\n%q", got)
	}
	if f.exists(ownedFile(f.root, "vibe")) {
		t.Fatal("restore left the ownership record")
	}
}

func TestVibeUnownedSameNameConflicts(t *testing.T) {
	f := newFixture(t)
	content := vibeOriginal + "\n[[mcp_servers]]\nname = \"files\"\ntransport = \"stdio\"\ncommand = \"someone-else\"\n"
	p := f.put(".vibe/config.toml", content)
	cs := mustPlan(t, "vibe", vibeOnly(f), f)
	_, conflicts, _ := SplitChanges(cs)
	if len(conflicts) != 1 {
		t.Fatalf("want 1 conflict, got %+v", cs)
	}
	if _, err := Apply(cs, f.backup); err == nil {
		t.Fatal("Apply must refuse a conflicting batch")
	}
	if f.read(p) != content || f.exists(ownedFile(f.root, "vibe")) {
		t.Fatal("conflicting server was adopted or the file changed")
	}
}

func TestVibeIdenticalEntryAdopted(t *testing.T) {
	f := newFixture(t)
	p := f.put(".vibe/config.toml", vibeIdenticalFiles)
	s := vibeOnly(f)

	cs := mustPlan(t, "vibe", s, f)
	if len(actionable(cs)) != 1 {
		t.Fatalf("want only the ownership record to change, got %+v", actionable(cs))
	}
	adoptChange(t, cs, ownedFile(f.root, "vibe"))
	mustApply(t, cs, f.backup)
	if got := f.read(p); got != vibeIdenticalFiles {
		t.Fatalf("adoption changed the file:\n%s", got)
	}
	if left := actionable(mustPlan(t, "vibe", s, f)); len(left) != 0 {
		t.Fatalf("second plan not empty: %+v", left)
	}

	// An adopted entry is never edited. Leaving the profile only drops the
	// record; the entry's text stays in the file.
	s.MCP = map[string]canon.MCPServer{}
	s.Profiles = allProfiles(s)
	mustApply(t, mustPlan(t, "vibe", s, f), f.backup)
	if got := f.read(p); got != vibeIdenticalFiles {
		t.Fatalf("adopted entry was edited on removal:\n%s", got)
	}
}

func TestVibeAdoptedEntryChangedIsConflict(t *testing.T) {
	f := newFixture(t)
	p := f.put(".vibe/config.toml", vibeIdenticalFiles)
	s := vibeOnly(f)
	mustApply(t, mustPlan(t, "vibe", s, f), f.backup)

	changed := strings.Replace(vibeIdenticalFiles, `"fs-server"`, `"other"`, 1)
	if err := writeFile(p, changed); err != nil {
		t.Fatal(err)
	}
	cs := mustPlan(t, "vibe", s, f)
	if _, conflicts, _ := SplitChanges(cs); len(conflicts) != 1 {
		t.Fatalf("want a conflict for the changed adopted entry, got %+v", cs)
	}
	if _, err := Apply(cs, f.backup); err == nil {
		t.Fatal("Apply must refuse")
	}
	if f.read(p) != changed {
		t.Fatal("file changed")
	}
}

func TestVibeDriftDetection(t *testing.T) {
	f := newFixture(t)
	p := f.put(".vibe/config.toml", vibeOriginal)
	s := vibeOnly(f)
	if d, err := Drift("vibe", s, f.home, f.project); err != nil || !d {
		t.Fatalf("before apply: drift=%v err=%v, want true", d, err)
	}
	mustApply(t, mustPlan(t, "vibe", s, f), f.backup)
	if d, err := Drift("vibe", s, f.home, f.project); err != nil || d {
		t.Fatalf("after apply: drift=%v err=%v, want false", d, err)
	}
	if err := writeFile(p, strings.Replace(f.read(p), `"fs-server"`, `"edited"`, 1)); err != nil {
		t.Fatal(err)
	}
	if d, err := Drift("vibe", s, f.home, f.project); err != nil || !d {
		t.Fatalf("after hand edit of the region: drift=%v err=%v, want true", d, err)
	}
}

func TestVibeRedactedServerNotWritten(t *testing.T) {
	f := newFixture(t)
	f.put(".vibe/config.toml", vibeOriginal)
	s := vibeOnly(f)
	s.MCP["files"] = canon.MCPServer{Name: "files", Transport: "stdio", Command: "npx",
		Args: []string{"-y", "<redacted>"}, Redacted: true}
	cs := mustPlan(t, "vibe", s, f)
	if len(actionable(cs)) != 0 {
		t.Fatalf("redacted server must not be written: %+v", actionable(cs))
	}
	if !findNote(cs, "redacted") {
		t.Fatal("want a note about the redacted server")
	}
}

func TestVibeRedactedOwnedServerKept(t *testing.T) {
	f := newFixture(t)
	p := f.put(".vibe/config.toml", vibeOriginal)
	s := vibeOnly(f)
	mustApply(t, mustPlan(t, "vibe", s, f), f.backup)
	before := f.read(p)

	s.MCP["files"] = canon.MCPServer{Name: "files", Transport: "stdio", Command: "npx",
		Args: []string{"-y", "<redacted>"}, Redacted: true}
	cs := mustPlan(t, "vibe", s, f)
	if len(actionable(cs)) != 0 {
		t.Fatalf("owned redacted server must be kept, not rewritten: %+v", actionable(cs))
	}
	mustApply(t, cs, f.backup)
	if f.read(p) != before {
		t.Fatal("owned redacted server was edited")
	}
}

func TestVibeStrayRegionEntryIsConflict(t *testing.T) {
	f := newFixture(t)
	content := vibeOriginal + vibeBegin + "\n[[mcp_servers]]\nname = \"ghost\"\ntransport = \"stdio\"\ncommand = \"g\"\n" + vibeEnd + "\n"
	p := f.put(".vibe/config.toml", content)
	cs := mustPlan(t, "vibe", vibeOnly(f), f)
	if _, conflicts, _ := SplitChanges(cs); len(conflicts) != 1 {
		t.Fatalf("want 1 conflict for ghost, got %+v", cs)
	}
	if _, err := Apply(cs, f.backup); err == nil {
		t.Fatal("Apply must refuse")
	}
	if f.read(p) != content {
		t.Fatal("unrecorded region content was touched")
	}
}

func TestVibeBrokenMarkersRefused(t *testing.T) {
	f := newFixture(t)
	f.put(".vibe/config.toml", vibeOriginal+vibeBegin+"\n")
	if _, err := Plan("vibe", vibeOnly(f), f.home, f.project); err == nil {
		t.Fatal("unpaired markers must be an error")
	}
}

func TestVibeTableShapeRefused(t *testing.T) {
	f := newFixture(t)
	p := f.put(".vibe/config.toml", "[mcp_servers.files]\ncommand = \"x\"\n")
	before := f.read(p)
	if _, err := Plan("vibe", vibeOnly(f), f.home, f.project); err == nil {
		t.Fatal("a non array-of-tables mcp_servers must be an error")
	}
	if f.read(p) != before {
		t.Fatal("file changed")
	}
}

func TestVibeVerifyRefusesOutsideChange(t *testing.T) {
	changed := strings.Replace(vibeOriginal, "other-bin", "changed-bin", 1)
	if err := verifyVibe(vibeOriginal, changed, nil); err == nil {
		t.Fatal("a change to an unowned entry must be refused")
	}
	if err := verifyVibe(vibeOriginal, vibeOriginal, nil); err != nil {
		t.Fatalf("unchanged file refused: %v", err)
	}
}

func TestVibeVerifyComparesWholeFile(t *testing.T) {
	// A region is present in both files, so any stripping of region text would
	// hide an edit made next to it. Edits outside the region must still show.
	orig := vibeOriginal + vibeBegin + "\n" + vibeEnd + "\n"
	for name, next := range map[string]string{
		"unowned entry": strings.Replace(orig, "other-bin", "changed-bin", 1),
		"top-level key": strings.Replace(orig, `model = "devstral"`, `model = "other"`, 1),
	} {
		if err := verifyVibe(orig, next, nil); err == nil {
			t.Errorf("%s: change outside the region must be refused", name)
		}
	}
	if err := verifyVibe(orig, orig, nil); err != nil {
		t.Fatalf("unchanged file refused: %v", err)
	}
}

func TestVibeEnvServerSkipped(t *testing.T) {
	f := newFixture(t)
	p := f.put(".vibe/config.toml", vibeOriginal)
	cs := mustPlan(t, "vibe", onlyMCP(f), f) // "files" has env names
	if len(actionable(cs)) != 0 {
		t.Fatalf("env-bearing server must not be written: %+v", actionable(cs))
	}
	if !findNote(cs, "vibe does not expand ${NAME}; add env to this server yourself") {
		t.Fatalf("want the env note, got %+v", cs)
	}
	if f.read(p) != vibeOriginal {
		t.Fatal("file changed")
	}
}

func TestVibeHTTPEntryAdopted(t *testing.T) {
	f := newFixture(t)
	content := vibeOriginal + "\n[[mcp_servers]]\nname = \"files\"\ntransport = \"http\"\nurl = \"https://example.test/mcp\"\n"
	p := f.put(".vibe/config.toml", content)
	s := canon.Store{Root: f.root, MCP: map[string]canon.MCPServer{
		"files": {Name: "files", Transport: "http", URL: "https://example.test/mcp"}}, Profiles: map[string]canon.Profile{"vibe": {Prompts: []string{}, Skills: []string{}, MCP: []string{"files"}}}}
	cs := mustPlan(t, "vibe", s, f)
	if len(actionable(cs)) != 1 {
		t.Fatalf("want only the ownership record, got %+v", actionable(cs))
	}
	mustApply(t, cs, f.backup)
	if f.read(p) != content {
		t.Fatal("http entry was edited on adoption")
	}
}

func TestVibeBlockFormat(t *testing.T) {
	b, err := vibeBlock(canon.MCPServer{Name: "files", Transport: "http", URL: "https://example.test/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	want := "[[mcp_servers]]\nname = \"files\"\ntransport = \"streamable-http\"\nurl = \"https://example.test/mcp\"\n"
	if b != want {
		t.Fatalf("block:\n%q\nwant:\n%q", b, want)
	}
}

func writeFile(p, content string) error {
	return os.WriteFile(p, []byte(content), 0o644)
}
