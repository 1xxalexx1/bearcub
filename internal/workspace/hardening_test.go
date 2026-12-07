package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/safefile"
)

// hasControl reports whether s holds ESC, BEL, a C1 control (U+009B CSI among
// them) or any other C0/C1 control. Newlines are allowed.
func hasControl(s string) bool {
	for _, r := range s {
		if (r < 0x20 && r != '\n') || (r >= 0x7f && r <= 0x9f) {
			return true
		}
	}
	return false
}

// TestDecodeErrorsQuoteFileValues: a hostile split value must not reach the
// error text raw. The old code printed it with %v.
func TestDecodeErrorsQuoteFileValues(t *testing.T) {
	hostile := `"\u001b]52;c;SGk=\u0007\u009b31m"`
	src := "path = \"/d\"\nactive = 0\n[tabs.0]\nroot = 0\n[tabs.0.nodes.0]\nsplit = " +
		hostile + "\nfirst = 1\nsecond = 1\n[tabs.0.nodes.1]\nkind = \"picker\"\n"
	_, err := Decode([]byte(src), "/d")
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	if hasControl(err.Error()) {
		t.Fatalf("error text carries a control character: %q", err.Error())
	}
	if !strings.Contains(err.Error(), `\x1b`) {
		t.Fatalf("error text should show the value quoted, got %q", err.Error())
	}
}

// TestDecodeRatioNaNAndInfResetToHalf: NaN passed `ratio <= 0 || ratio >= 1`.
func TestDecodeRatioNaNAndInfResetToHalf(t *testing.T) {
	for _, v := range []string{"nan", "inf", "-inf", "0", "1", "1.5"} {
		src := "path = \"/d\"\nactive = 0\n[tabs.0]\nroot = 0\n[tabs.0.nodes.0]\nsplit = \"vertical\"\nratio = " +
			v + "\nfirst = 1\nsecond = 2\n[tabs.0.nodes.1]\nkind = \"picker\"\n[tabs.0.nodes.2]\nkind = \"picker\"\n"
		ws, err := Decode([]byte(src), "/d")
		if err != nil {
			t.Fatalf("ratio %s: %v", v, err)
		}
		if got := ws.Tabs[0].Root.Ratio; got != 0.5 {
			t.Errorf("ratio %s: got %v, want 0.5", v, got)
		}
	}
}

// TestDecodeCutsTabNameToMaxRunes: a name over MaxTabName runes is cut, not refused.
func TestDecodeCutsTabNameToMaxRunes(t *testing.T) {
	long := strings.Repeat("é", MaxTabName+8)
	src := "path = \"/d\"\nactive = 0\n[tabs.0]\nname = \"" + long + "\"\nroot = 0\n[tabs.0.nodes.0]\nkind = \"picker\"\n"
	ws, err := Decode([]byte(src), "/d")
	if err != nil {
		t.Fatal(err)
	}
	if got := ws.Tabs[0].Name; got != strings.Repeat("é", MaxTabName) {
		t.Fatalf("name has %d runes, want %d cut runes", len([]rune(got)), MaxTabName)
	}
}

// TestLoadRejectsFileOverMaxFileSize: a file over 1 MiB is not read into memory.
func TestLoadRejectsFileOverMaxFileSize(t *testing.T) {
	file := filepath.Join(t.TempDir(), "big.toml")
	pad := strings.Repeat("# padding padding padding\n", MaxFileSize/25+10)
	if err := os.WriteFile(file, []byte(pad), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(file, "/d")
	if !errors.Is(err, safefile.ErrTooLarge) {
		t.Fatalf("Load of an oversized file: err = %v", err)
	}
}

// TestLoadsAutosaveWrittenByPreviousCode: a workspace file in the schema the
// code before the hardening wrote still loads, with its limits unchanged.
func TestLoadsAutosaveWrittenByPreviousCode(t *testing.T) {
	src := "path = \"/home/a/proj\"\nactive = 1\n" +
		"[tabs.0]\nname = \"work\"\ndir = \"/home/a/proj/beta\"\nroot = 0\n" +
		"[tabs.0.nodes.0]\nsplit = \"horizontal\"\nratio = 0.25\nfirst = 1\nsecond = 2\n" +
		"[tabs.0.nodes.1]\nkind = \"pty\"\nagent = \"claude\"\nauto_resume = true\npreset = \"openrouter\"\n" +
		"[tabs.0.nodes.2]\nkind = \"chat\"\nagent = \"claude\"\ntransport = \"stream-json\"\n" +
		"[tabs.1]\nroot = 0\n[tabs.1.nodes.0]\nkind = \"picker\"\n"
	file := filepath.Join(t.TempDir(), "old.toml")
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := Load(file, "/home/a/proj")
	if err != nil {
		t.Fatalf("old autosave: %v", err)
	}
	if len(ws.Tabs) != 2 || ws.Active != 1 || ws.Tabs[0].Name != "work" || ws.Tabs[0].Root.Ratio != 0.25 {
		t.Fatalf("old autosave decoded wrong: %+v", ws)
	}
	if n := Leaves(ws.Tabs); n != 3 {
		t.Fatalf("leaves = %d, want 3", n)
	}
}

// TestAutosaveTabLimitNotLowered: the autosave still takes 32 tabs; only layouts have 16.
func TestAutosaveTabLimitNotLowered(t *testing.T) {
	if maxTabs != 32 || maxNodes != 128 {
		t.Fatalf("autosave limits changed: maxTabs=%d maxNodes=%d", maxTabs, maxNodes)
	}
}
