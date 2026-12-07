//go:build unix

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

// isolateHome points HOME and XDG_CONFIG_HOME at fresh temp dirs and returns
// the fake home. Nothing under the real home is read or written.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "xdg"))
	return home
}

func TestDispatchLeavesTUIArgsAlone(t *testing.T) {
	for _, args := range [][]string{nil, {"--fresh"}, {"configure"}, {}} {
		var out, errw bytes.Buffer
		code, handled := dispatch(args, strings.NewReader(""), &out, &errw)
		if handled || code != 0 || out.Len() != 0 {
			t.Fatalf("dispatch(%q) = %d, handled %v; want the TUI to start", args, code, handled)
		}
	}
}

func TestDispatchHelpExitsZeroAndListsFlagsAndConfig(t *testing.T) {
	for _, args := range [][]string{{"-h"}, {"--help"}, {"-help"}} {
		var out, errw bytes.Buffer
		code, handled := dispatch(args, strings.NewReader(""), &out, &errw)
		if !handled || code != 0 {
			t.Fatalf("dispatch(%q) = %d, handled %v", args, code, handled)
		}
		for _, want := range []string{"--fresh", "bearcub config import", "bearcub config plan", "bearcub config restore", "bearcub key list", "bearcub key set", "bearcub key test"} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("help for %q lacks %q:\n%s", args, want, out.String())
			}
		}
	}
}

func TestConfigHelpExitsZero(t *testing.T) {
	isolateHome(t)
	var out, errw bytes.Buffer
	code, handled := dispatch([]string{"config", "help"}, strings.NewReader(""), &out, &errw)
	if !handled || code != 0 {
		t.Fatalf("config help = %d, handled %v; stderr %q", code, handled, errw.String())
	}
	if !strings.Contains(out.String(), "import") {
		t.Fatalf("config help printed no usage:\n%s", out.String())
	}
}

func TestConfigUnknownCommandExitsOne(t *testing.T) {
	isolateHome(t)
	var out, errw bytes.Buffer
	code, handled := dispatch([]string{"config", "nope"}, strings.NewReader(""), &out, &errw)
	if !handled || code != 1 {
		t.Fatalf("config nope = %d, handled %v", code, handled)
	}
}

// Plan needs a canonical store, so import runs first against the empty fake
// home. Then plan finds nothing to write and exits 0.
func TestConfigPlanEmptyHomeExitsZero(t *testing.T) {
	home := isolateHome(t)
	var out, errw bytes.Buffer
	if code, _ := dispatch([]string{"config", "import", "--yes"}, strings.NewReader(""), &out, &errw); code != 0 {
		t.Fatalf("config import = %d; stdout %q stderr %q", code, out.String(), errw.String())
	}
	out.Reset()
	code, handled := dispatch([]string{"config", "plan"}, strings.NewReader(""), &out, &errw)
	if !handled || code != 0 {
		t.Fatalf("config plan = %d, handled %v; stdout %q stderr %q", code, handled, out.String(), errw.String())
	}
	if !strings.Contains(out.String(), "No changes.") {
		t.Fatalf("plan output: %q", out.String())
	}
	// The canonical store went to XDG_CONFIG_HOME, not the home dir.
	if _, err := os.Stat(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "bearcub")); err != nil {
		t.Fatalf("store not under XDG_CONFIG_HOME: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "bearcub")); !os.IsNotExist(err) {
		t.Fatalf("store written under the home dir: %v", err)
	}
}

func TestCanonRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	if got, want := canonRoot(home), filepath.Join(home, ".config", "bearcub"); got != want {
		t.Fatalf("default = %q, want %q", got, want)
	}
	t.Setenv("XDG_CONFIG_HOME", "relative/dir")
	if got, want := canonRoot(home), filepath.Join(home, ".config", "bearcub"); got != want {
		t.Fatalf("relative XDG = %q, want %q", got, want)
	}
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if got, want := canonRoot(home), filepath.Join(xdg, "bearcub"); got != want {
		t.Fatalf("absolute XDG = %q, want %q", got, want)
	}
	if got := canonRoot(""); got != filepath.Join(xdg, "bearcub") {
		t.Fatalf("empty home with XDG = %q", got)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	if got := canonRoot(""); got != "" {
		t.Fatalf("empty home without XDG = %q, want empty", got)
	}
}

// Key tests use go-keyring's in-memory mock, so the real OS keyring is never
// touched. The presets file lives under the temp XDG_CONFIG_HOME.
const keyCanary = "sk-or-v1-CANARY-0123456789abcdef"

func TestKeyHelpExitsZero(t *testing.T) {
	isolateHome(t)
	var out, errw bytes.Buffer
	code, handled := dispatch([]string{"key", "help"}, strings.NewReader(""), &out, &errw)
	if !handled || code != 0 || !strings.Contains(out.String(), "bearcub key set") {
		t.Fatalf("key help = %d, handled %v; stdout %q stderr %q", code, handled, out.String(), errw.String())
	}
}

func TestKeySetListDeleteThroughDispatch(t *testing.T) {
	isolateHome(t)
	keyring.MockInit()
	var out, errw bytes.Buffer

	if code, _ := dispatch([]string{"key", "set", "openrouter"}, strings.NewReader(keyCanary+"\n"), &out, &errw); code != 0 {
		t.Fatalf("key set = %d; stderr %q", code, errw.String())
	}
	if !strings.Contains(out.String(), "stored (sk-or-…cdef)") {
		t.Fatalf("key set output: %q", out.String())
	}
	out.Reset()
	if code, _ := dispatch([]string{"key", "list"}, strings.NewReader(""), &out, &errw); code != 0 {
		t.Fatalf("key list = %d", code)
	}
	if !strings.Contains(out.String(), "sk-or-…cdef") {
		t.Fatalf("key list does not show the masked key:\n%s", out.String())
	}
	out.Reset()
	if code, _ := dispatch([]string{"key", "delete", "openrouter", "--yes"}, strings.NewReader(""), &out, &errw); code != 0 {
		t.Fatalf("key delete = %d; stderr %q", code, errw.String())
	}
	if strings.Contains(out.String()+errw.String(), keyCanary) {
		t.Fatal("key commands printed the key")
	}
}

func TestKeyWithNoArgsFails(t *testing.T) {
	isolateHome(t)
	var out, errw bytes.Buffer
	code, handled := dispatch([]string{"key"}, strings.NewReader(""), &out, &errw)
	if !handled || code != 1 {
		t.Fatalf("key with no args = %d, handled %v", code, handled)
	}
}

func TestDoctorFlagErrorsDoNotRunChecks(t *testing.T) {
	isolateHome(t)
	var out, errw bytes.Buffer
	code, handled := dispatch([]string{"doctor", "extra"}, strings.NewReader(""), &out, &errw)
	if !handled || code != 2 || out.Len() != 0 {
		t.Fatalf("doctor extra = %d, handled %v, stdout %q", code, handled, out.String())
	}
	code, handled = dispatch([]string{"doctor", "-h"}, strings.NewReader(""), &out, &errw)
	if !handled || code != 0 || !strings.Contains(errw.String(), "--json") {
		t.Fatalf("doctor -h = %d, handled %v, stderr %q", code, handled, errw.String())
	}
}

func TestHelpListsDoctor(t *testing.T) {
	var out, errw bytes.Buffer
	dispatch([]string{"--help"}, strings.NewReader(""), &out, &errw)
	if !strings.Contains(out.String(), "bearcub doctor [--json]") {
		t.Fatalf("help lacks doctor:\n%s", out.String())
	}
}
