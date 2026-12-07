//go:build unix

package main

import (
	"bytes"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

func TestDescribeVersionFromVCS(t *testing.T) {
	bi := &debug.BuildInfo{
		Main: debug.Module{Version: "v0.3.0"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "0123456789abcdef0123"},
			{Key: "vcs.time", Value: "2026-11-29T10:00:00Z"},
			{Key: "vcs.modified", Value: "false"},
		},
	}
	if got, want := describeVersion("", bi, true), "v0.3.0 (0123456789ab 2026-11-29T10:00:00Z)"; got != want {
		t.Fatalf("clean build = %q, want %q", got, want)
	}
	bi.Settings[2].Value = "true"
	if got, want := describeVersion("", bi, true), "v0.3.0 (0123456789ab+dirty 2026-11-29T10:00:00Z)"; got != want {
		t.Fatalf("dirty build = %q, want %q", got, want)
	}
}

func TestDescribeVersionLdflagsWins(t *testing.T) {
	bi := &debug.BuildInfo{Main: debug.Module{Version: "v0.0.1"}}
	if got := describeVersion("v1.2.3", bi, true); got != "v1.2.3" {
		t.Fatalf("override = %q", got)
	}
}

func TestDescribeVersionNoBuildInfo(t *testing.T) {
	if got := describeVersion("", nil, false); got != "(devel)" {
		t.Fatalf("no build info = %q", got)
	}
	bi := &debug.BuildInfo{}
	if got := describeVersion("", bi, true); got != "(devel)" {
		t.Fatalf("empty module version = %q", got)
	}
}

func TestVersionStringNonEmpty(t *testing.T) {
	if got := versionString(); got == "" {
		t.Fatal("versionString is empty")
	}
}

func TestPrintVersionAndDispatch(t *testing.T) {
	var out, errw bytes.Buffer
	for _, args := range [][]string{{"version"}, {"--version"}, {"-version"}} {
		out.Reset()
		code, handled := dispatch(args, strings.NewReader(""), &out, &errw)
		if !handled || code != 0 {
			t.Fatalf("%v: code %d, handled %v", args, code, handled)
		}
		s := out.String()
		if !strings.HasPrefix(s, "bearcub ") || !strings.Contains(s, "\ngo "+runtime.Version()+"\n") {
			t.Fatalf("%v printed %q", args, s)
		}
	}
}

func TestHelpListsVersion(t *testing.T) {
	var out, errw bytes.Buffer
	dispatch([]string{"--help"}, strings.NewReader(""), &out, &errw)
	if !strings.Contains(out.String(), "--version") || !strings.Contains(out.String(), "bearcub version") {
		t.Fatalf("help lacks version:\n%s", out.String())
	}
}

func TestDescribeVersionPseudoVersionNotRepeated(t *testing.T) {
	bi := &debug.BuildInfo{
		Main: debug.Module{Version: "v0.0.0-20261129200813-c69ce46991c6+dirty"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "c69ce46991c6ffffffffffffffffffffffffffff"},
			{Key: "vcs.time", Value: "2026-11-29T20:08:13Z"},
		},
	}
	if got, want := describeVersion("", bi, true), "v0.0.0-20261129200813-c69ce46991c6+dirty"; got != want {
		t.Fatalf("pseudo-version = %q, want %q", got, want)
	}
}
