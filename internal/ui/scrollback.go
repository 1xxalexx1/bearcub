//go:build unix

package ui

import (
	"errors"
	"os"

	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/safefile"
)

// Scrollback settings. The history of a PTY pane keeps the lines that scroll
// off the top of its main screen (see docs/features/scrollback.md).
const (
	scrollbackDefault = 5000
	scrollbackMax     = 100000
)

// loadScrollbackSetting reads the scrollback key. Tests replace it so they
// never read the real file.
var loadScrollbackSetting = readScrollbackSetting

// readScrollbackSetting returns the scrollback key from config.toml. A missing
// file gives the default.
func readScrollbackSetting() (int, error) {
	path, err := resume.DefaultPath()
	if err != nil {
		return scrollbackDefault, err
	}
	data, err := safefile.ReadFile(path)
	if os.IsNotExist(err) {
		return scrollbackDefault, nil
	}
	if err != nil {
		return scrollbackDefault, err
	}
	return ScrollbackFromTOML(string(data))
}

// ScrollbackFromTOML reads the top-level `scrollback` key: how many lines a
// PTY pane keeps, a whole number from 0 (no history) to 100000. Absent means
// 5000. Larger values are clamped. Errors give the default; the message does
// not echo the file.
func ScrollbackFromTOML(src string) (int, error) {
	v, ok, err := topLevel(src, "scrollback")
	if err != nil {
		return scrollbackDefault, err
	}
	if !ok {
		return scrollbackDefault, nil
	}
	n, isInt := v.(int64)
	if !isInt || n < 0 {
		return scrollbackDefault, errors.New("config: scrollback must be a whole number of lines, 0 or more")
	}
	return int(min(n, scrollbackMax)), nil
}
