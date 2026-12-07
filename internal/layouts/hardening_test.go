package layouts

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/safefile"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// chainTabs returns one tab with n picker panes, in a vertical chain.
func chainTabs(name string, n int) workspace.Tab {
	root := &workspace.Node{Kind: workspace.KindPicker}
	for i := 1; i < n; i++ {
		root = &workspace.Node{Split: workspace.SplitVertical, Ratio: 0.5,
			First: &workspace.Node{Kind: workspace.KindPicker}, Second: root}
	}
	return workspace.Tab{Name: name, Root: root}
}

func manyTabs(tabs, panesEach int) []workspace.Tab {
	var out []workspace.Tab
	for i := 0; i < tabs; i++ {
		out = append(out, chainTabs("t", panesEach))
	}
	return out
}

// TestLayoutFileCapsTabsAndPanes: at most 16 tabs and 32 panes in all.
func TestLayoutFileCapsTabsAndPanes(t *testing.T) {
	useConfigHome(t)
	cases := []struct {
		name string
		tabs []workspace.Tab
		ok   bool
	}{
		{"16 tabs of 2", manyTabs(16, 2), true},
		{"17 tabs", manyTabs(17, 1), false},
		{"32 panes in all", manyTabs(2, 16), true},
		{"33 panes in all", append(manyTabs(1, 16), chainTabs("x", 17)), false},
	}
	for _, c := range cases {
		if err := Save("cap", c.tabs, true); err != nil {
			t.Fatalf("%s: save: %v", c.name, err)
		}
		_, err := Load("cap")
		if c.ok && err != nil {
			t.Errorf("%s: Load: %v, want ok", c.name, err)
		}
		if !c.ok && !errors.Is(err, workspace.ErrInvalid) {
			t.Errorf("%s: Load: %v, want ErrInvalid", c.name, err)
		}
	}
}

func TestSessionFitsLimits(t *testing.T) {
	cases := []struct {
		tabs, panes int
		want        bool
	}{{32, 64, true}, {33, 1, false}, {1, 65, false}, {0, 0, true}}
	for _, c := range cases {
		if got := SessionFits(c.tabs, c.panes); got != c.want {
			t.Errorf("SessionFits(%d, %d) = %v, want %v", c.tabs, c.panes, got, c.want)
		}
	}
}

// TestSaveWithoutOverwriteRefusesFileMadeAfterCheck: the file appears between
// the check and the save. The save must not replace it.
func TestSaveWithoutOverwriteRefusesFileMadeAfterCheck(t *testing.T) {
	useConfigHome(t)
	p, err := Path("pair")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	other := []byte("# someone else's layout\n")
	if err := os.WriteFile(p, other, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Save("pair", manyTabs(1, 1), false); !errors.Is(err, ErrExists) {
		t.Fatalf("Save without overwrite = %v, want ErrExists", err)
	}
	if got, _ := os.ReadFile(p); string(got) != string(other) {
		t.Fatalf("file was replaced: %q", got)
	}
	// Nothing but the layout is left behind: no temp file.
	ents, _ := os.ReadDir(filepath.Dir(p))
	if len(ents) != 1 {
		t.Fatalf("directory has %d entries, want 1", len(ents))
	}
}

func TestSaveWithoutOverwriteCreatesNewLayoutPrivately(t *testing.T) {
	useConfigHome(t)
	if err := Save("fresh", manyTabs(1, 2), false); err != nil {
		t.Fatal(err)
	}
	p, _ := Path("fresh")
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("stat = %v, %v; want mode 0600", fi, err)
	}
}

// TestFindNameAndListFoldCase: with case folding (darwin), "pair" finds "Pair"
// and two names differing in case are one layout. Without it they are two.
func TestFindNameAndListFoldCase(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"Pair.toml", "solo.toml"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if real, ok, err := findName(dir, "pair", true); err != nil || !ok || real != "Pair" {
		t.Fatalf("fold: findName(pair) = %q %v %v, want Pair", real, ok, err)
	}
	if real, ok, err := findName(dir, "pair", false); err != nil || ok || real != "" {
		t.Fatalf("no fold: findName(pair) = %q %v %v, want nothing", real, ok, err)
	}
	if real, ok, _ := findName(dir, "Pair", false); !ok || real != "Pair" {
		t.Fatalf("no fold: findName(Pair) = %q %v", real, ok)
	}

	if err := os.WriteFile(filepath.Join(dir, "pair.toml"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	folded, err := listNames(dir, true)
	if err != nil || strings.Join(folded, ",") != "Pair,solo" {
		t.Fatalf("fold: listNames = %v %v, want [Pair solo]", folded, err)
	}
	plain, err := listNames(dir, false)
	if err != nil || strings.Join(plain, ",") != "Pair,pair,solo" {
		t.Fatalf("no fold: listNames = %v %v, want [Pair pair solo]", plain, err)
	}
}

// TestLoadRejectsOversizedLayoutFile: 1 MiB is the most a layout file may be.
func TestLoadRejectsOversizedLayoutFile(t *testing.T) {
	useConfigHome(t)
	p, _ := Path("huge")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Repeat("# x\n", 1<<18+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load("huge"); !errors.Is(err, safefile.ErrTooLarge) {
		t.Fatalf("Load huge = %v, want a too-large refusal", err)
	}
}

// TestDescribeStripsTerminalControls: tab names and directories printed by
// `bearcub layout show` go through the sanitizer.
func TestDescribeStripsTerminalControls(t *testing.T) {
	hostile := "\x1b]52;c;SGk=\x07evil\u009b31m"
	tabs := []workspace.Tab{{Name: hostile, Dir: "d" + hostile, Root: &workspace.Node{
		Kind: workspace.KindChat, Agent: "a" + hostile,
	}}}
	out := Describe("n", tabs)
	if hasControl(out) {
		t.Fatalf("Describe output carries control characters: %q", out)
	}
	if !strings.Contains(out, "evil") {
		t.Fatalf("Describe dropped the visible text: %q", out)
	}
}

func hasControl(s string) bool {
	for _, r := range s {
		if (r < 0x20 && r != '\n') || (r >= 0x7f && r <= 0x9f) {
			return true
		}
	}
	return false
}
