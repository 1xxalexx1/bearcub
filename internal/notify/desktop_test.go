package notify

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// fakePath returns a lookup that finds only the names in have. Absolute names
// are looked up by their full path, as exec.LookPath does.
func fakePath(have ...string) func(string) (string, error) {
	set := map[string]bool{}
	for _, h := range have {
		set[h] = true
	}
	return func(file string) (string, error) {
		if set[file] {
			if strings.HasPrefix(file, "/") {
				return file, nil
			}
			return "/usr/bin/" + file, nil
		}
		return "", errors.New("not found")
	}
}

func TestSelectBackend(t *testing.T) {
	cases := []struct {
		name string
		goos string
		have []string
		want Program
		ok   bool
	}{
		{"darwin prefers osascript", "darwin", []string{OSAScriptPath, "notify-send"},
			Program{Path: OSAScriptPath, Backend: BackendOSAScript}, true},
		{"darwin osascript only", "darwin", []string{OSAScriptPath},
			Program{Path: OSAScriptPath, Backend: BackendOSAScript}, true},
		{"darwin falls back to notify-send", "darwin", []string{"notify-send"},
			Program{Path: "/usr/bin/notify-send", Backend: BackendNotifySend}, true},
		{"darwin nothing", "darwin", nil, Program{}, false},
		{"linux notify-send", "linux", []string{"notify-send"},
			Program{Path: "/usr/bin/notify-send", Backend: BackendNotifySend}, true},
		{"linux never uses osascript", "linux", []string{OSAScriptPath},
			Program{}, false},
		{"linux nothing", "linux", nil, Program{}, false},
		{"freebsd uses notify-send too", "freebsd", []string{"notify-send"},
			Program{Path: "/usr/bin/notify-send", Backend: BackendNotifySend}, true},
		{"unset goos is not darwin", "", []string{OSAScriptPath}, Program{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := Select(c.goos, fakePath(c.have...))
			if ok != c.ok || got != c.want {
				t.Fatalf("Select(%q) = %+v, %v; want %+v, %v", c.goos, got, ok, c.want, c.ok)
			}
		})
	}
}

func TestOSAScriptArgsExact(t *testing.T) {
	got := OSAScriptArgs("bearcub: done", "claude in review")
	want := []string{"-e", osaScript, "bearcub: done", "claude in review"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
	if !strings.HasPrefix(osaScript, "on run argv\n") ||
		!strings.Contains(osaScript, "display notification (item 2 of argv) with title (item 1 of argv)") ||
		!strings.HasSuffix(osaScript, "end run") {
		t.Fatalf("script constant changed: %q", osaScript)
	}
}

func TestProgramArgsPerBackend(t *testing.T) {
	p := Program{Path: OSAScriptPath, Backend: BackendOSAScript}
	if got := p.Args("t", "b"); !reflect.DeepEqual(got, []string{"-e", osaScript, "t", "b"}) {
		t.Fatalf("osascript args = %q", got)
	}
	p = Program{Path: "/usr/bin/notify-send", Backend: BackendNotifySend}
	if got := p.Args("t", "b"); !reflect.DeepEqual(got, []string{"-a", "bearcub", "t", "b"}) {
		t.Fatalf("notify-send args = %q", got)
	}
}

// A title or body that tries to break out of the AppleScript source stays one
// argv element, and the script constant is the same as always.
func TestOSAScriptInjectionStaysInArgv(t *testing.T) {
	evil := `bearcub: " & do shell script "rm -rf ~" & "`
	before := osaScript
	got := OSAScriptArgs(evil, `x" & do shell script "id`)
	if len(got) != 4 {
		t.Fatalf("got %d args, want 4: %q", len(got), got)
	}
	if got[1] != before || osaScript != before {
		t.Fatal("script constant changed")
	}
	if got[2] != evil {
		t.Fatalf("title argv altered: %q", got[2])
	}
	if strings.Contains(got[1], "rm -rf") || strings.Contains(got[1], "do shell script \"") {
		t.Fatal("title or body reached the script")
	}
}

// A title or body that starts with a dash, or with spaces before one, reaches
// osascript as an argument that cannot read as an option.
func TestOSAScriptArgsNeverStartWithDash(t *testing.T) {
	got := OSAScriptArgs("-e", "   --body")
	if got[2] != "\u2010-e" || got[3] != "\u2010--body" {
		t.Fatalf("args = %q", got)
	}
	for _, a := range got[2:] {
		if strings.HasPrefix(a, "-") || strings.HasPrefix(a, " ") {
			t.Fatalf("positional arg %q starts with - or space", a)
		}
	}
	if got := OSAScriptArgs("bearcub: done", "  agent"); got[2] != "bearcub: done" || got[3] != "agent" {
		t.Fatalf("plain values altered: %q", got)
	}
}

func TestBackendName(t *testing.T) {
	if BackendName("darwin") != "osascript" || BackendName("linux") != "notify-send" || BackendName("freebsd") != "notify-send" {
		t.Fatal("backend name per GOOS is wrong")
	}
}
