package main

import (
	"fmt"
	"io"
	"runtime"
	"runtime/debug"
	"strings"
)

// version is the release version. Set it at link time:
//
//	go build -ldflags "-X main.version=v0.3.0" ./cmd/bearcub
//
// When it is empty, the module version from the build info is used.
var version string

// versionString is the one-line version shown by `bearcub --version`, by the
// doctor header, and by the help text's version line.
func versionString() string {
	bi, ok := debug.ReadBuildInfo()
	return describeVersion(version, bi, ok)
}

// describeVersion builds "<version> (<rev>[+dirty] <time>)". override is the
// -X value; bi is the build info (ok false when it is unavailable). A build
// without VCS data has no parenthesised part.
func describeVersion(override string, bi *debug.BuildInfo, ok bool) string {
	ver := override
	if ver == "" && ok && bi.Main.Version != "" {
		ver = bi.Main.Version
	}
	if ver == "" {
		ver = "(devel)"
	}
	var rev, when string
	modified := false
	if ok {
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.time":
				when = s.Value
			case "vcs.modified":
				modified = s.Value == "true"
			}
		}
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	// A pseudo-version already carries the revision and time; do not repeat them.
	if rev == "" || strings.Contains(ver, rev) {
		return ver
	}
	out := ver + " (" + rev
	if modified {
		out += "+dirty"
	}
	if when != "" {
		out += " " + when
	}
	return out + ")"
}

// printVersion writes the version and the Go toolchain version.
func printVersion(w io.Writer) error {
	_, err := fmt.Fprintf(w, "bearcub %s\ngo %s\n", versionString(), runtime.Version())
	return err
}
