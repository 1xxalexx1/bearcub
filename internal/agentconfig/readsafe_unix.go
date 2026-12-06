//go:build unix

package agentconfig

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// ReadFileSafe reads one import file without a window between the type check
// and the open. The check is on the open descriptor, not on the name:
//
//   - A project file is opened with O_NOFOLLOW, so a symlink at that name is
//     refused by the kernel (errProjectSymlink), not followed.
//   - A home file that is a symlink is resolved first and its target is opened.
//     The target is still checked through the descriptor below.
//   - O_NONBLOCK makes opening a FIFO return at once instead of waiting for a
//     writer. The descriptor's type is then checked (fstat), and anything that
//     is not a regular file is refused (errNotRegular) and never read.
//   - The read is bounded by maxFileBytes, and a file over the cap is refused.
//
// project is true for a file in the project directory.
func ReadFileSafe(name string, project bool) ([]byte, error) {
	flags := os.O_RDONLY | syscall.O_NONBLOCK
	target := name
	if project {
		flags |= syscall.O_NOFOLLOW
	} else {
		fi, err := os.Lstat(name)
		if err != nil {
			return nil, err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			if target, err = filepath.EvalSymlinks(name); err != nil {
				return nil, err
			}
		}
	}
	f, err := os.OpenFile(target, flags, 0)
	if err != nil {
		if project && errors.Is(err, syscall.ELOOP) {
			return nil, errProjectSymlink
		}
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errNotRegular
	}
	if fi.Size() > maxFileBytes {
		return nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}
