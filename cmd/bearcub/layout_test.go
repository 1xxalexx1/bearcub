//go:build unix

package main

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/layouts"
	"github.com/1xxalexx1/bearcub/internal/workspace"
)

// saveTwoTabLayout writes a layout called pair with a PTY pane and a chat.
func saveTwoTabLayout(t *testing.T) {
	t.Helper()
	tabs := []workspace.Tab{
		{Name: "cat", Root: &workspace.Node{Split: workspace.SplitVertical, Ratio: 0.5,
			First:  &workspace.Node{Kind: workspace.KindPTY, Agent: "cat"},
			Second: &workspace.Node{Kind: workspace.KindPicker}}},
		{Name: "talk", Root: &workspace.Node{Kind: workspace.KindChat, Agent: "vibe"}},
	}
	if err := layouts.Save("pair", tabs, true); err != nil {
		t.Fatal(err)
	}
}

func TestLayoutListEmptyAndWithNames(t *testing.T) {
	isolateConfig(t)
	var out, errw bytes.Buffer
	if code := layoutMain([]string{"list"}, &out, &errw); code != 0 || !strings.Contains(out.String(), "no saved layouts") {
		t.Fatalf("list empty = %d %q", code, out.String())
	}
	saveTwoTabLayout(t)
	out.Reset()
	if code := layoutMain([]string{"list"}, &out, &errw); code != 0 || out.String() != "pair\n" {
		t.Fatalf("list = %d %q", code, out.String())
	}
}

func TestLayoutShowPrintsTree(t *testing.T) {
	isolateConfig(t)
	saveTwoTabLayout(t)
	var out, errw bytes.Buffer
	if code := layoutMain([]string{"show", "pair"}, &out, &errw); code != 0 {
		t.Fatalf("show = %d, stderr %q", code, errw.String())
	}
	want := "layout pair: 2 tabs\ntab 1 cat\n  split vertical 50%\n    agent cat\n    picker\ntab 2 talk\n  chat vibe\n"
	if out.String() != want {
		t.Fatalf("show output:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestLayoutDeleteRemovesAndUnknownNameExitsTwo(t *testing.T) {
	isolateConfig(t)
	saveTwoTabLayout(t)
	var out, errw bytes.Buffer
	if code := layoutMain([]string{"delete", "pair"}, &out, &errw); code != 0 {
		t.Fatalf("delete = %d, stderr %q", code, errw.String())
	}
	if ok, _ := layouts.Exists("pair"); ok {
		t.Fatal("delete left the file")
	}
	errw.Reset()
	for _, args := range [][]string{{"show", "pair"}, {"delete", "pair"}} {
		if code := layoutMain(args, &out, &errw); code != 2 {
			t.Fatalf("%v on a missing layout = %d, want 2", args, code)
		}
	}
	if !strings.Contains(errw.String(), "no saved layout with that name") {
		t.Fatalf("stderr %q does not name the problem", errw.String())
	}
}

func TestLayoutBadUsageExitsTwo(t *testing.T) {
	isolateConfig(t)
	for _, args := range [][]string{{}, {"nope"}, {"show"}, {"show", "../x"}, {"list", "extra"}, {"delete"}} {
		var out, errw bytes.Buffer
		if code := layoutMain(args, &out, &errw); code != 2 {
			t.Fatalf("layoutMain(%v) = %d, want 2", args, code)
		}
	}
}

func TestLayoutHelpExitsZero(t *testing.T) {
	isolateConfig(t)
	var out, errw bytes.Buffer
	code, handled := dispatch([]string{"layout", "help"}, strings.NewReader(""), &out, &errw)
	if !handled || code != 0 || !strings.Contains(out.String(), "bearcub layout list") {
		t.Fatalf("layout help = %d, handled %v, out %q", code, handled, out.String())
	}
}

func TestLayoutFlagWithFreshIsUsageError(t *testing.T) {
	isolateConfig(t)
	saveTwoTabLayout(t)
	if code := runTUI([]string{"--layout", "pair", "--fresh"}); code != 2 {
		t.Fatalf("--layout with --fresh = %d, want 2", code)
	}
}

func TestLayoutFlagUnknownNameIsUsageError(t *testing.T) {
	isolateConfig(t)
	if code := runTUI([]string{"--layout", "nope"}); code != 2 {
		t.Fatalf("--layout nope = %d, want 2", code)
	}
	if code := runTUI([]string{"--layout", ""}); code != 2 {
		t.Fatalf("--layout \"\" = %d, want 2", code)
	}
}

func TestStartLayoutNamesTheProblem(t *testing.T) {
	isolateConfig(t)
	_, err := startLayout("nope", false)
	if err == nil || !strings.Contains(err.Error(), `no saved layout named "nope"`) {
		t.Fatalf("startLayout error %v", err)
	}
	var ue usageError
	if !errors.As(err, &ue) {
		t.Fatalf("unknown layout should be a usage error: %v", err)
	}
}

func TestBuildLayoutModelStartsWithLayoutNotSavedDirectory(t *testing.T) {
	isolateConfig(t)
	cwd := t.TempDir()
	savedFor(t, cwd, "autosaved", &workspace.Node{Kind: workspace.KindPicker})
	saveTwoTabLayout(t)
	tabs, err := startLayout("pair", false)
	if err != nil {
		t.Fatal(err)
	}
	m, err := buildLayoutModel(fakeDetector{}, cwd, tabs)
	if err != nil {
		t.Fatalf("unexpected warning: %v", err)
	}
	_, v := sizedView(t, m)
	if !strings.Contains(v, "1:cat") || !strings.Contains(v, "2:talk") || strings.Contains(v, "autosaved") {
		t.Fatalf("layout tabs not shown:\n%s", v)
	}
	file, err := workspace.DefaultPath(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the autosave file should still be the one from before (saved on quit): %v", err)
	}
}
