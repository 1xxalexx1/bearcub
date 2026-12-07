package notify

import "strings"

// Desktop notification programs. On macOS the program is /usr/bin/osascript,
// which is always there; notify-send is normally absent. On other Unix systems
// it is notify-send. Selection takes the OS name and a PATH lookup from the
// caller, so it is pure and testable.

// OSAScriptPath is the macOS osascript binary. It is looked up by absolute path.
const OSAScriptPath = "/usr/bin/osascript"

// osaScript is the constant AppleScript run by osascript. Title and body are
// never written into it: they arrive as the argv of the run handler, so a value
// such as `" & do shell script "rm` stays one plain string.
const osaScript = "on run argv\n" +
	"display notification (item 2 of argv) with title (item 1 of argv)\n" +
	"end run"

// Backend names the program a Program runs.
type Backend int

const (
	BackendNotifySend Backend = iota + 1 // notify-send -a bearcub TITLE BODY
	BackendOSAScript                     // osascript -e SCRIPT TITLE BODY (macOS)
)

// Program is a chosen desktop notification program: its absolute path and how
// to build its arguments.
type Program struct {
	Path    string
	Backend Backend
}

// Select picks the desktop program for goos. On darwin it prefers osascript at
// OSAScriptPath, then notify-send if it is on PATH (some users install it). On
// other systems it is notify-send only. ok is false when none is available.
func Select(goos string, lookPath func(file string) (string, error)) (p Program, ok bool) {
	if goos == "darwin" {
		if _, err := lookPath(OSAScriptPath); err == nil {
			return Program{Path: OSAScriptPath, Backend: BackendOSAScript}, true
		}
	}
	if path, err := lookPath("notify-send"); err == nil {
		return Program{Path: path, Backend: BackendNotifySend}, true
	}
	return Program{}, false
}

// Args returns the argument list for p: no shell, and title and body as
// separate elements.
func (p Program) Args(title, body string) []string {
	if p.Backend == BackendOSAScript {
		return OSAScriptArgs(title, body)
	}
	return Args(title, body)
}

// BackendName is the name of the desktop program expected on goos, for notices.
func BackendName(goos string) string {
	if goos == "darwin" {
		return "osascript"
	}
	return "notify-send"
}

// OSAScriptArgs is the osascript argument list: the constant script after -e,
// then title and body, which osascript passes to the run handler as argv.
// Title and body go through argSafe, so neither can read as an option.
func OSAScriptArgs(title, body string) []string {
	return []string{"-e", osaScript, argSafe(title), argSafe(body)}
}

// argSafe makes a title or body safe to pass as a positional argument: leading
// spaces are dropped, and a leading "-" gets a U+2010 HYPHEN in front, so no
// program reads the value as an option. The hyphen is visible, so the text
// still shows what was sent.
func argSafe(s string) string {
	s = strings.TrimLeft(s, " ")
	if strings.HasPrefix(s, "-") {
		s = "\u2010" + s
	}
	return s
}
