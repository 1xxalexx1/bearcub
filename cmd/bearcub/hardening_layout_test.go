//go:build unix

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/layouts"
)

// writeRawLayout writes a layout file called name with the given TOML text,
// bypassing the encoder so the file can hold anything a hand edit could.
func writeRawLayout(t *testing.T, name, src string) {
	t.Helper()
	dir, err := layouts.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".toml"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
}

// hasControls reports ESC, BEL, a C1 control or a raw 0x9b byte in s. Newlines are fine.
func hasControls(s string) bool {
	for _, r := range s {
		if (r < 0x20 && r != '\n') || (r >= 0x7f && r <= 0x9f) {
			return true
		}
	}
	return strings.ContainsRune(s, 0x9b) || strings.Contains(s, "\x9b")
}

// TestLayoutCLIStripsHostileFileText: a layout file with escape sequences in a
// tab name, a split, or an agent field gives no control bytes on stdout or stderr.
func TestLayoutCLIStripsHostileFileText(t *testing.T) {
	isolateConfig(t)
	const osc = `\u001b]52;c;SGVsbG8=\u0007`
	cases := map[string]struct {
		src  string
		code int
	}{
		"tab name": {"[tabs.0]\nname = \"" + osc + "pwn\\u009b31m\"\nroot = 0\n[tabs.0.nodes.0]\nkind = \"picker\"\n", 0},
		"split": {"[tabs.0]\nroot = 0\n[tabs.0.nodes.0]\nsplit = \"" + osc + "\"\nfirst = 1\nsecond = 2\n" +
			"[tabs.0.nodes.1]\nkind = \"picker\"\n[tabs.0.nodes.2]\nkind = \"picker\"\n", 1},
		"agent": {"[tabs.0]\nroot = 0\n[tabs.0.nodes.0]\nkind = \"pty\"\nagent = \"" + osc + "\"\n", 1},
	}
	for name, c := range cases {
		writeRawLayout(t, "hostile", c.src)
		var out, errw bytes.Buffer
		code := layoutMain([]string{"show", "hostile"}, &out, &errw)
		if code != c.code {
			t.Errorf("%s: exit %d, want %d (stderr %q)", name, code, c.code, errw.String())
		}
		if hasControls(out.String()) || hasControls(errw.String()) {
			t.Errorf("%s: control bytes on output: stdout %q stderr %q", name, out.String(), errw.String())
		}
	}
}

// TestPrintableStripsControlsFromErrors: the start-up error path prints through printable.
func TestPrintableStripsControlsFromErrors(t *testing.T) {
	got := printable(errors.New("layout \x1b]52;c;x\x07 bad \u009b31m"))
	if hasControls(got) || !strings.Contains(got, "bad") {
		t.Fatalf("printable = %q", got)
	}
}
