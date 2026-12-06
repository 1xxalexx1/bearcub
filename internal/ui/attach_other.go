//go:build unix && !linux

package ui

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// openProjectFile opens rel under root with O_NOFOLLOW on the final element
// only. Off Linux there is no openat2, so an intermediate directory swapped
// for a symlink after resolveAttach is not caught here; resolveAttach's Lstat
// walk is the only check on the directories.
func openProjectFile(root, rel string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(root, filepath.FromSlash(rel)), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.New("cannot read the file")
	}
	return f, nil
}
