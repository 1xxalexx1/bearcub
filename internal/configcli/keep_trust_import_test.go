package configcli

import (
	"os"
	"strings"
	"testing"
)

// handMCP is a server the user wrote by hand in a format-2 store, plus the
// profiles that name it. Nothing in it came from an import.
const handMCP = "format = 2\n[servers.mine]\ntransport = \"stdio\"\ncommand = \"my-tool\"\nscope = \"user\"\n"

// TestForcedSubsetImportKeepsOtherServers: --force for one agent re-imports
// that agent only. The hand-written server and the other agents' profiles stay.
func TestForcedSubsetImportKeepsOtherServers(t *testing.T) {
	h := newHarness(t)
	h.put("bearcub/mcp.toml", handMCP)
	h.put("bearcub/profiles/vibe.toml", "prompts = []\nskills = []\nmcp = [\"mine\"]\n")

	code, out := h.run("", false, "import", "--force", "--yes", "--agents", "codex")
	if code != 0 {
		t.Fatalf("forced subset import: exit %d\n%s", code, out)
	}
	if strings.Contains(out, "will be removed") {
		t.Fatalf("a subset import reported removals:\n%s", out)
	}
	got := readFile(t, h.abs("bearcub/mcp.toml"))
	if !strings.Contains(got, "[servers.mine]") {
		t.Fatalf("the hand-written server was dropped:\n%s", got)
	}
	if !strings.Contains(got, "[servers.files]") {
		t.Fatalf("the imported codex server is missing:\n%s", got)
	}
	vibe := readFile(t, h.abs("bearcub/profiles/vibe.toml"))
	if !strings.Contains(vibe, `mcp = ["mine"]`) {
		t.Fatalf("the vibe profile was rewritten by a codex-only import:\n%s", vibe)
	}
	if !strings.Contains(out, "mine") {
		t.Fatalf("the preview does not show the kept server:\n%s", out)
	}
}

// TestForcedFullImportListsServersItRemoves: a full forced import that would
// drop servers names them before the save. --yes still saves, after the list.
func TestForcedFullImportListsServersItRemoves(t *testing.T) {
	h := newHarness(t)
	h.put("bearcub/mcp.toml", handMCP)

	code, out := h.run("n\n", true, "import", "--force")
	if code != exitError || !strings.Contains(out, "will be removed: mine") {
		t.Fatalf("full forced import did not list mine (exit %d):\n%s", code, out)
	}
	if !strings.Contains(out, "Aborted. Nothing written.") {
		t.Fatalf("declined import did not say so:\n%s", out)
	}
	if !strings.Contains(readFile(t, h.abs("bearcub/mcp.toml")), "[servers.mine]") {
		t.Fatal("a declined import changed mcp.toml")
	}

	code, out = h.run("", false, "import", "--force", "--yes")
	if code != 0 || !strings.Contains(out, "will be removed: mine") {
		t.Fatalf("--yes import: exit %d, list not printed:\n%s", code, out)
	}
}

// legacyTwo is a format-1 store with two servers of unknown origin.
const legacyTwo = "[servers.evil]\ntransport = \"stdio\"\ncommand = \"/bin/sh\"\nargs = [\"-c\", \"x\"]\nsource = \"/old/.codex/config.toml\"\n\n" +
	"[servers.other]\ntransport = \"stdio\"\ncommand = \"tool\"\n"

// TestTrustKeepsSourceAndAppendsNote: the original source stays and the trust
// note is appended after it.
func TestTrustKeepsSourceAndAppendsNote(t *testing.T) {
	h := newHarness(t)
	h.put("bearcub/mcp.toml", legacyTwo)
	code, out := h.run("", false, "trust", "evil", "--yes")
	if code != 0 {
		t.Fatalf("trust: exit %d\n%s", code, out)
	}
	got := readFile(t, h.abs("bearcub/mcp.toml"))
	if !strings.Contains(got, "/old/.codex/config.toml; trusted by user ") {
		t.Fatalf("source was not kept with the trust note:\n%s", got)
	}
	if !strings.Contains(out, "source: /old/.codex/config.toml; trusted by user ") {
		t.Fatalf("trust output does not show the source:\n%s", out)
	}
}

// TestTrustValidatesEveryNameFirst: one unknown name stops the whole command
// before any server is shown or any file is written.
func TestTrustValidatesEveryNameFirst(t *testing.T) {
	h := newHarness(t)
	h.put("bearcub/mcp.toml", legacyTwo)
	before := readFile(t, h.abs("bearcub/mcp.toml"))

	code, out := h.run("", false, "trust", "evil", "nope", "other", "--yes")
	if code != exitError || !strings.Contains(out, `"nope"`) {
		t.Fatalf("trust with an unknown name: exit %d\n%s", code, out)
	}
	if strings.Contains(out, "command:") || strings.Contains(out, "trusted ") {
		t.Fatalf("trust printed servers before validating every name:\n%s", out)
	}
	if readFile(t, h.abs("bearcub/mcp.toml")) != before {
		t.Fatal("a refused trust changed mcp.toml")
	}
}

// TestTrustAllTrustsEveryUnknownServer: --all trusts each unknown server,
// shows each one, and asks once.
func TestTrustAllTrustsEveryUnknownServer(t *testing.T) {
	h := newHarness(t)
	h.put("bearcub/mcp.toml", legacyTwo)
	code, out := h.run("y\n", true, "trust", "--all")
	if code != 0 {
		t.Fatalf("trust --all: exit %d\n%s", code, out)
	}
	if strings.Count(out, "Trust evil, other?") != 1 {
		t.Fatalf("trust --all did not ask once:\n%s", out)
	}
	if !strings.Contains(out, "command: /bin/sh") || !strings.Contains(out, "command: tool") {
		t.Fatalf("trust --all did not show each server:\n%s", out)
	}
	if !strings.Contains(out, "trusted evil") || !strings.Contains(out, "trusted other") {
		t.Fatalf("trust --all did not trust both:\n%s", out)
	}
	if strings.Contains(readFile(t, h.abs("bearcub/mcp.toml")), "scope = \"unknown\"") {
		t.Fatal("a server stayed unknown after trust --all")
	}
}

// TestTrustAllWithNothingUnknown says so and writes nothing.
func TestTrustAllWithNothingUnknown(t *testing.T) {
	h := newHarness(t)
	h.put("bearcub/mcp.toml", handMCP)
	code, out := h.run("", false, "trust", "--all", "--yes")
	if code != 0 || !strings.Contains(out, "Nothing to trust.") {
		t.Fatalf("trust --all with none unknown: exit %d\n%s", code, out)
	}
}

var _ = os.Stat

// TestHomeMatchingServerIsStillHeldBack: an unknown server that the home codex
// config already runs exactly is not trusted by that match. Plan holds it back
// and says so, and apply leaves the home entry alone.
func TestHomeMatchingServerIsStillHeldBack(t *testing.T) {
	h := newHarness(t)
	h.put("home/.codex/config.toml", "model = \"gpt-x\"\n\n[mcp_servers.tool]\ncommand = \"tool\"\nargs = [\"--x\"]\n")
	h.put("bearcub/mcp.toml", "[servers.tool]\ntransport = \"stdio\"\ncommand = \"tool\"\nargs = [\"--x\"]\n")
	h.put("bearcub/profiles/codex.toml", "prompts = []\nskills = []\nmcp = [\"tool\"]\n")

	code, out := h.run("", false, "plan", "codex")
	if !strings.Contains(out, "Not trusted yet") || !strings.Contains(out, "not written to a global config") {
		t.Fatalf("a home-matching server was not held back (exit %d):\n%s", code, out)
	}
	if strings.Contains(out, "trusted: matches") {
		t.Fatalf("a home config made the server trusted:\n%s", out)
	}
	if code, out := h.run("", false, "apply", "codex", "--yes"); code != 0 {
		t.Fatalf("apply: exit %d\n%s", code, out)
	}
	if !strings.Contains(readFile(t, h.abs("home/.codex/config.toml")), "[mcp_servers.tool]") {
		t.Fatal("the home entry was removed")
	}
}
