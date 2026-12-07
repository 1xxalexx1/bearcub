package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// sample is a two-tab layout: a PTY and a picker split vertically, and a
// stacked chat over a picker in the second tab.
func sample(cwd string) Workspace {
	return Workspace{
		Path:   cwd,
		Active: 1,
		Tabs: []Tab{
			{Name: "hermes", Root: &Node{
				Split: SplitVertical, Ratio: 0.5,
				First:  &Node{Kind: KindPTY, Agent: "hermes"},
				Second: &Node{Split: SplitHorizontal, Ratio: 0.5, First: &Node{Kind: KindPicker}, Second: &Node{Kind: KindChat, Agent: "vibe"}},
			}},
			{Name: "", Root: &Node{Kind: KindPicker}},
		},
	}
}

// isolate points XDG_CONFIG_HOME and HOME at temp directories, so nothing
// touches the real configuration.
func isolate(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "xdg"))
	t.Setenv("HOME", filepath.Join(dir, "home"))
	return dir
}

func TestFileNameIsStableAndPerDirectory(t *testing.T) {
	a := FileName("/home/alex/coding/bearcub")
	if a != FileName("/home/alex/coding/bearcub") {
		t.Fatal("file name must be deterministic")
	}
	if a == FileName("/home/alex/coding/other") {
		t.Fatal("different directories must get different file names")
	}
	if len(a) != len("0123456789abcdef.toml") || !strings.HasSuffix(a, ".toml") {
		t.Fatalf("file name %q, want 16 hex digits and .toml", a)
	}
}

func TestDefaultPathUsesXDGAndWorkspacesDir(t *testing.T) {
	dir := isolate(t)
	xdg := filepath.Join(dir, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	got, err := DefaultPath("/work/dir")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(xdg, "bearcub", "workspaces", FileName("/work/dir"))
	if got != want {
		t.Fatalf("DefaultPath = %q, want %q", got, want)
	}
}

func TestDefaultPathFallsBackToHomeWhenXDGIsRelative(t *testing.T) {
	dir := isolate(t)
	t.Setenv("XDG_CONFIG_HOME", "relative/xdg")
	got, err := DefaultPath("/work/dir")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, filepath.Join(dir, "home", ".config", "bearcub")) {
		t.Fatalf("DefaultPath = %q, want it under HOME/.config", got)
	}
}

func TestSaveLoadRoundTripKeepsStructure(t *testing.T) {
	dir := isolate(t)
	cwd := filepath.Join(dir, "project")
	file := filepath.Join(dir, "xdg", "bearcub", "workspaces", "w.toml")
	want := sample(cwd)
	if err := Save(file, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(file, cwd)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("saved file not found")
	}
	if !reflect.DeepEqual(got, &want) {
		t.Fatalf("round trip changed the layout:\n got %+v\nwant %+v", got, want)
	}
	// Saving again replaces the file atomically; nothing else is left behind.
	if err := Save(file, want); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Dir(file))
	if len(entries) != 1 {
		t.Fatalf("directory has %d entries after save, want 1", len(entries))
	}
}

func TestSavedFileHoldsOnlyLayout(t *testing.T) {
	cwd := "/work/dir"
	data, err := Encode(sample(cwd))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, `path = "/work/dir"`) {
		t.Fatalf("file must name its directory:\n%s", text)
	}
	for _, banned := range []string{"output", "prompt", "env", "secret", "token"} {
		if strings.Contains(strings.ToLower(text), banned) {
			t.Fatalf("file mentions %q:\n%s", banned, text)
		}
	}
}

func TestLoadMissingFileIsNotAnError(t *testing.T) {
	dir := isolate(t)
	ws, err := Load(filepath.Join(dir, "none.toml"), "/x")
	if err != nil || ws != nil {
		t.Fatalf("Load of a missing file = (%v, %v), want (nil, nil)", ws, err)
	}
}

func TestLoadRejectsAnotherDirectory(t *testing.T) {
	dir := isolate(t)
	file := filepath.Join(dir, "w.toml")
	if err := Save(file, sample("/one")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(file, "/two"); !errors.Is(err, ErrMismatch) {
		t.Fatalf("err = %v, want ErrMismatch", err)
	}
}

func TestDecodeRejectsBadFiles(t *testing.T) {
	const head = "path = \"/d\"\nactive = 0\n"
	cases := map[string]string{
		"not toml":        "path = ",
		"no tabs":         head,
		"unknown kind":    head + "[tabs.0]\nroot = 0\n[tabs.0.nodes.0]\nkind = \"shell\"\n",
		"agent missing":   head + "[tabs.0]\nroot = 0\n[tabs.0.nodes.0]\nkind = \"pty\"\n",
		"agent bad chars": head + "[tabs.0]\nroot = 0\n[tabs.0.nodes.0]\nkind = \"pty\"\nagent = \"../x\"\n",
		"bad split":       head + "[tabs.0]\nroot = 0\n[tabs.0.nodes.0]\nsplit = \"diagonal\"\nfirst = 1\nsecond = 1\n[tabs.0.nodes.1]\nkind = \"picker\"\n",
		"cycle":           head + "[tabs.0]\nroot = 0\n[tabs.0.nodes.0]\nsplit = \"vertical\"\nfirst = 0\nsecond = 0\n",
		"dangling index":  head + "[tabs.0]\nroot = 0\n[tabs.0.nodes.0]\nsplit = \"vertical\"\nfirst = 1\nsecond = 7\n[tabs.0.nodes.1]\nkind = \"picker\"\n",
	}
	for name, src := range cases {
		if _, err := Decode([]byte(src), "/d"); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestDecodeLimitsTabsAndDepth(t *testing.T) {
	var b strings.Builder
	b.WriteString("path = \"/d\"\n")
	for i := 0; i <= maxTabs; i++ {
		b.WriteString("[tabs." + strconv.Itoa(i) + "]\nroot = 0\n[tabs." + strconv.Itoa(i) + ".nodes.0]\nkind = \"picker\"\n")
	}
	if _, err := Decode([]byte(b.String()), "/d"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "tabs") {
		t.Fatalf("more than %d tabs: err = %v, want ErrInvalid about tabs", maxTabs, err)
	}
}

func TestDecodeReplacesBadActiveIndex(t *testing.T) {
	ws, err := Decode([]byte("path = \"/d\"\nactive = 9\n[tabs.0]\nroot = 0\n[tabs.0.nodes.0]\nkind = \"picker\"\n"), "/d")
	if err != nil {
		t.Fatal(err)
	}
	if ws.Active != 0 {
		t.Fatalf("Active = %d, want 0", ws.Active)
	}
}

func TestSaveRejectsRelativePath(t *testing.T) {
	dir := isolate(t)
	ws := sample("relative/dir")
	if err := Save(filepath.Join(dir, "w.toml"), ws); err == nil {
		t.Fatal("a relative directory must not be saved")
	}
}

func TestAutoResumeFlagRoundTrips(t *testing.T) {
	dir := isolate(t)
	cwd := filepath.Join(dir, "proj")
	ws := Workspace{Path: cwd, Tabs: []Tab{{Root: &Node{Kind: KindPTY, Agent: "claude", AutoResume: true}}}}
	file, err := DefaultPath(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(file, ws); err != nil {
		t.Fatal(err)
	}
	got, err := Load(file, cwd)
	if err != nil || got == nil {
		t.Fatalf("load: %v", err)
	}
	if !got.Tabs[0].Root.AutoResume {
		t.Fatal("auto_resume lost on round trip")
	}
	data, _ := Encode(Workspace{Path: cwd, Tabs: []Tab{{Root: &Node{Kind: KindPTY, Agent: "claude"}}}})
	if strings.Contains(string(data), "auto_resume") {
		t.Fatal("false is the default and is not written")
	}
}

// TestMain fails the run if any test left a workspace file in this package
// directory (a relative path once wrote <hash>.toml here).
func TestMain(m *testing.M) {
	code := m.Run()
	if code == 0 {
		entries, _ := os.ReadDir(".")
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".toml") {
				fmt.Fprintf(os.Stderr, "workspace tests leaked %s into the package directory\n", e.Name())
				code = 1
			}
		}
	}
	os.Exit(code)
}

func TestSaveRejectsRelativeFilePath(t *testing.T) {
	if err := Save("rel.toml", Workspace{Path: "/x", Tabs: []Tab{{Root: &Node{Kind: KindPicker}}}}); err == nil {
		t.Fatal("a relative file path must be refused")
	}
	if _, err := os.Stat("rel.toml"); err == nil {
		os.Remove("rel.toml")
		t.Fatal("relative save wrote into the package directory")
	}
}

func TestChatTransportRoundTripAndRejectsBadTransport(t *testing.T) {
	cwd := "/tmp/ws-transport"
	ws := Workspace{Path: cwd, Tabs: []Tab{{Root: &Node{Kind: KindChat, Agent: "claude", Transport: TransportStream}}}}
	data, err := Encode(ws)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(data, cwd)
	if err != nil {
		t.Fatal(err)
	}
	if n := got.Tabs[0].Root; n.Kind != KindChat || n.Transport != TransportStream {
		t.Fatalf("node = %#v, want stream-json chat", n)
	}

	bad := strings.Replace(string(data), `transport = "stream-json"`, `transport = "bypass"`, 1)
	if _, err := Decode([]byte(bad), cwd); err == nil {
		t.Fatal("unknown transport was accepted")
	}
	onPTY := strings.Replace(string(data), `kind = "chat"`, `kind = "pty"`, 1)
	if _, err := Decode([]byte(onPTY), cwd); err == nil {
		t.Fatal("transport on a pty leaf was accepted")
	}
}

func TestTabDirRoundTripAndRejectsRelative(t *testing.T) {
	dir := isolate(t)
	cwd := filepath.Join(dir, "project")
	file := filepath.Join(dir, "xdg", "bearcub", "workspaces", "d.toml")
	want := sample(cwd)
	want.Tabs[1].Dir = filepath.Join(dir, "elsewhere")
	if err := Save(file, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(file, cwd)
	if err != nil || got == nil {
		t.Fatalf("load: %v", err)
	}
	if got.Tabs[0].Dir != "" || got.Tabs[1].Dir != want.Tabs[1].Dir {
		t.Fatalf("tab dirs = %q %q", got.Tabs[0].Dir, got.Tabs[1].Dir)
	}

	// A file written before tabs had directories decodes with the start directory.
	old, err := Encode(sample(cwd))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(old), "dir =") {
		t.Fatalf("a tab without a directory wrote one:\n%s", old)
	}
	if ws, err := Decode(old, cwd); err != nil || ws.Tabs[0].Dir != "" {
		t.Fatalf("old file: %v %q", err, ws.Tabs[0].Dir)
	}

	// A hand-edited relative directory is refused, not used.
	bad := strings.Replace(string(old), "[tabs.0]", "[tabs.0]\ndir = \"relative/path\"", 1)
	if _, err := Decode([]byte(bad), cwd); !errors.Is(err, ErrInvalid) {
		t.Fatalf("relative tab dir: err = %v, want ErrInvalid", err)
	}
	none := sample(cwd)
	none.Tabs[0].Dir = "relative"
	if err := Save(file, none); err == nil {
		t.Fatal("saved a relative tab directory")
	}
}

// The custom flag is written only for a leaf that ran a custom agent, and it
// survives a save and load.
func TestCustomFlagRoundTripsAndIsWrittenOnlyWhenSet(t *testing.T) {
	cwd := "/work/custom"
	ws := Workspace{Path: cwd, Tabs: []Tab{{Root: &Node{
		Split: SplitVertical, Ratio: 0.5,
		First:  &Node{Kind: KindPTY, Agent: "aider", Custom: true},
		Second: &Node{Kind: KindPTY, Agent: "hermes"},
	}}}}
	data, err := Encode(ws)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "custom = true"); n != 1 {
		t.Fatalf("file has %d custom flags, want 1 (only the custom leaf):\n%s", n, data)
	}
	got, err := Decode(data, cwd)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Tabs, ws.Tabs) {
		t.Fatalf("round trip changed the tree:\n got %+v\nwant %+v", got.Tabs[0].Root, ws.Tabs[0].Root)
	}

	layout, err := EncodeLayout(ws.Tabs)
	if err != nil {
		t.Fatal(err)
	}
	tabs, err := DecodeLayout(layout)
	if err != nil {
		t.Fatal(err)
	}
	if !tabs[0].Root.First.Custom || tabs[0].Root.Second.Custom {
		t.Fatalf("layout round trip lost the custom flag: %+v", tabs[0].Root)
	}
}

// A file saved before the flag existed has no custom key and loads as built-in.
func TestFileWithoutCustomFlagLoadsAsBuiltIn(t *testing.T) {
	src := "path = \"/w\"\nactive = 0\n\n[tabs.0]\nroot = 0\n\n" +
		"[tabs.0.nodes.0]\nkind = \"pty\"\nagent = \"aider\"\n"
	ws, err := Decode([]byte(src), "/w")
	if err != nil {
		t.Fatal(err)
	}
	if n := ws.Tabs[0].Root; n.Agent != "aider" || n.Custom {
		t.Fatalf("node = %+v, want aider as a built-in (Custom false)", n)
	}
}
