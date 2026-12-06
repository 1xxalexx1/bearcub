//go:build !unix

package agentconfig

import (
	"io/fs"
	"os"
)

// ReadFileSafe is the non-unix form. Without O_NOFOLLOW and O_NONBLOCK it
// keeps the name-based checks: Lstat decides the type, then the bounded read.
// project is true for a file in the project directory.
func ReadFileSafe(name string, project bool) ([]byte, error) {
	fi, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		if project {
			return nil, errProjectSymlink
		}
		if fi, err = os.Stat(name); err != nil {
			return nil, err
		}
	}
	if !fi.Mode().IsRegular() {
		return nil, errNotRegular
	}
	if fi.Size() > maxFileBytes {
		return nil, ErrTooLarge
	}
	return ReadFileBounded(name)
}
