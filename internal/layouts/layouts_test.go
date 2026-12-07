package layouts

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// useConfigHome points XDG_CONFIG_HOME at a fresh temp dir for the test.
func useConfigHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	return dir
}

func twoTabs() []workspace.Tab {
	return []workspace.Tab{
		{Name: "work", Dir: "beta", Root: &workspace.Node{
			Split: workspace.SplitVertical, Ratio: 0.5,
			First:  &workspace.Node{Kind: workspace.KindPTY, Agent: "cat", AutoResume: true, Preset: "openrouter"},
			Second: &workspace.Node{Kind: workspace.KindPicker},
		}},
		{Name: "talk", Root: &workspace.Node{Kind: workspace.KindChat, Agent: "vibe", Transport: workspace.TransportStream}},
	}
}

func TestValidName(t *testing.T) {
	ok := []string{"a", "pair", "my-layout_2.v1", "A", "x-", strings.Repeat("a", 64)}
	bad := []string{"", ".hidden", "..", ".", "a/b", "a b", "naïve", "a:b", strings.Repeat("a", 65), "a\n", "../etc"}
	for _, n := range ok {
		if err := ValidName(n); err != nil {
			t.Errorf("ValidName(%q) = %v, want ok", n, err)
		}
	}
	for _, n := range bad {
		err := ValidName(n)
		if !errors.Is(err, ErrName) {
			t.Errorf("ValidName(%q) = %v, want ErrName", n, err)
		}
	}
}

func TestPathRefusesInvalidNames(t *testing.T) {
	useConfigHome(t)
	if _, err := Path("../x"); !errors.Is(err, ErrName) {
		t.Fatalf("Path(../x) = %v, want ErrName", err)
	}
	if err := Save("../x", twoTabs(), true); !errors.Is(err, ErrName) {
		t.Fatalf("Save(../x) = %v, want ErrName", err)
	}
}

func TestSaveWritesTOMLWithRelativeDirsAndNoKeyMaterial(t *testing.T) {
	home := useConfigHome(t)
	const secret = "sk-or-SECRET-VALUE-123"
	t.Setenv("OPENROUTER_API_KEY", secret)
	if err := Save("pair", twoTabs(), true); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(home, "bearcub", "layouts", "pair.toml")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if strings.Contains(text, secret) || strings.Contains(text, "OPENROUTER_API_KEY") || strings.Contains(text, "api_key") {
		t.Fatalf("layout file holds key material:\n%s", text)
	}
	if !strings.Contains(text, `preset = "openrouter"`) || !strings.Contains(text, `dir = "beta"`) {
		t.Fatalf("expected preset name and relative dir:\n%s", text)
	}
	if strings.Contains(text, "path =") || strings.Contains(text, "active =") {
		t.Fatalf("layout file must not bind a path or active tab:\n%s", text)
	}
	allowed := regexp.MustCompile(`^\s*(\[.*\]|(name|dir|root|kind|agent|auto_resume|transport|split|ratio|first|second|preset)\s*=.*|)$`)
	for _, line := range strings.Split(text, "\n") {
		if !allowed.MatchString(line) {
			t.Fatalf("unexpected line %q in layout file:\n%s", line, text)
		}
	}
}

func TestSaveUsesPrivatePermissions(t *testing.T) {
	home := useConfigHome(t)
	if err := Save("pair", twoTabs(), true); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(home, "bearcub", "layouts", "pair.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v, want 0600", fi.Mode().Perm())
	}
	di, err := os.Stat(filepath.Join(home, "bearcub", "layouts"))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v, want 0700", di.Mode().Perm())
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	useConfigHome(t)
	want := twoTabs()
	if err := Save("pair", want, true); err != nil {
		t.Fatal(err)
	}
	got, err := Load("pair")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "work" || got[0].Dir != "beta" || got[1].Name != "talk" {
		t.Fatalf("loaded %+v", got)
	}
	n := got[0].Root
	if n.IsLeaf() || n.First.Agent != "cat" || !n.First.AutoResume || n.First.Preset != "openrouter" {
		t.Fatalf("pane lost in round trip: %+v", n.First)
	}
	if got[1].Root.Transport != workspace.TransportStream {
		t.Fatalf("transport lost: %+v", got[1].Root)
	}
}

func TestLoadMissingIsErrNotFound(t *testing.T) {
	useConfigHome(t)
	if _, err := Load("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load(nope) = %v, want ErrNotFound", err)
	}
	if err := Delete("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete(nope) = %v, want ErrNotFound", err)
	}
	if ok, err := Exists("nope"); err != nil || ok {
		t.Fatalf("Exists(nope) = %v, %v", ok, err)
	}
}

func TestSaveRejectsAbsoluteTabDir(t *testing.T) {
	useConfigHome(t)
	tabs := twoTabs()
	tabs[0].Dir = filepath.Join(t.TempDir(), "x")
	if err := Save("pair", tabs, true); err == nil {
		t.Fatal("an absolute tab directory must not be written to a layout")
	}
}

func TestListSortsAndSkipsForeignFiles(t *testing.T) {
	home := useConfigHome(t)
	if names, err := List(); err != nil || names != nil {
		t.Fatalf("List with no directory = %v, %v", names, err)
	}
	for _, n := range []string{"zeta", "alpha"} {
		if err := Save(n, twoTabs(), true); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(home, "bearcub", "layouts")
	for _, junk := range []string{".hidden.toml", "notes.txt", "bad name.toml"} {
		if err := os.WriteFile(filepath.Join(dir, junk), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	names, err := List()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, ",") != "alpha,zeta" {
		t.Fatalf("List = %v", names)
	}
}

func TestDeleteRemovesLayout(t *testing.T) {
	useConfigHome(t)
	if err := Save("pair", twoTabs(), true); err != nil {
		t.Fatal(err)
	}
	if err := Delete("pair"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := Exists("pair"); ok {
		t.Fatal("layout still exists after Delete")
	}
}

func TestFromTabsKeepsInsideDirsRelativeAndDropsOthers(t *testing.T) {
	cwd := "/work/project"
	tabs := []workspace.Tab{
		{Dir: ""},
		{Dir: "/work/project/sub/deep"},
		{Dir: "/work/project"},
		{Dir: "/work/other"},
		{Dir: "/work/project/../escape"},
	}
	out, dropped := FromTabs(tabs, cwd)
	want := []string{"", "sub/deep", ".", "", ""}
	for i, w := range want {
		if out[i].Dir != w {
			t.Errorf("tab %d dir = %q, want %q", i, out[i].Dir, w)
		}
	}
	if dropped != 2 {
		t.Errorf("dropped = %d, want 2", dropped)
	}
	if tabs[1].Dir != "/work/project/sub/deep" {
		t.Error("FromTabs changed its input")
	}
}

func TestResolveJoinsRelativeDirs(t *testing.T) {
	out := Resolve([]workspace.Tab{{Dir: ""}, {Dir: "sub"}, {Dir: "."}}, "/start")
	if out[0].Dir != "" || out[1].Dir != "/start/sub" || out[2].Dir != "/start" {
		t.Fatalf("Resolve = %+v", out)
	}
}

func TestDecodeLayoutRejectsDirsOutsideLayout(t *testing.T) {
	for _, dir := range []string{"../up", "/abs/path"} {
		data := []byte("[tabs.0]\ndir = \"" + dir + "\"\nroot = 0\n[tabs.0.nodes.0]\nkind = \"picker\"\n")
		if _, err := workspace.DecodeLayout(data); !errors.Is(err, workspace.ErrInvalid) {
			t.Errorf("dir %q: DecodeLayout = %v, want ErrInvalid", dir, err)
		}
	}
}

func TestDescribeShowsTabsSplitsAndAgents(t *testing.T) {
	got := Describe("pair", twoTabs())
	for _, want := range []string{
		"layout pair: 2 tabs",
		"tab 1 work (dir beta)",
		"split vertical 50%",
		"agent cat (preset openrouter) (auto-resume)",
		"picker",
		"tab 2 talk",
		"chat vibe (stream-json)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Describe lacks %q:\n%s", want, got)
		}
	}
}

// A pane that ran a custom [[agent]] says so, so the layout shows which
// binary a name means.
func TestDescribeMarksCustomAgents(t *testing.T) {
	tabs := []workspace.Tab{{Root: &workspace.Node{Split: workspace.SplitVertical, Ratio: 0.5,
		First:  &workspace.Node{Kind: workspace.KindPTY, Agent: "aider", Custom: true},
		Second: &workspace.Node{Kind: workspace.KindPTY, Agent: "cat"},
	}}}
	got := Describe("c", tabs)
	if !strings.Contains(got, "agent aider (custom)") {
		t.Errorf("Describe lacks the custom mark:\n%s", got)
	}
	if strings.Contains(got, "agent cat (custom)") {
		t.Errorf("a built-in pane is marked custom:\n%s", got)
	}
}
