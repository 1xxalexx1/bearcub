// Package safefile reads the small config files bearcub owns (config.toml,
// presets.toml, workspace and layout files, the canonical store). A symlink is
// followed to its target, which must be a regular file of at most 1 MiB.
//
// A symlink is followed: the user's config files are often links into a dotfiles
// repo. A refused file is never read. The error names the file and the reason,
// and never echoes contents. A missing file (or a dangling symlink) gives the
// usual os error, so callers can still test errors.Is(err, fs.ErrNotExist).
package safefile

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// MaxSize is the largest file ReadFile returns. A file over it is refused.
const MaxSize = 1 << 20

// Reasons a file is refused. Match them with errors.Is on the error returned by
// ReadFile.
var (
	ErrNotRegular = errors.New("is not a regular file (FIFO, device, socket or directory)")
	ErrTooLarge   = errors.New("is larger than 1 MiB")
)

// RefusedError names the file and the reason it was not read.
type RefusedError struct {
	Path   string
	Reason error
}

func (e *RefusedError) Error() string { return e.Path + " " + e.Reason.Error() + ": refused" }

// Unwrap returns the reason, one of the Err values above.
func (e *RefusedError) Unwrap() error { return e.Reason }

func refuse(path string, reason error) error {
	return &RefusedError{Path: path, Reason: reason}
}

// readOpen checks an open file by its descriptor and reads it, up to MaxSize.
// It is the second half of ReadFile on every platform: the type and size are
// judged on the file that is read, not on the name.
func readOpen(path string, f *os.File) ([]byte, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, refuse(path, ErrNotRegular)
	}
	if fi.Size() > MaxSize {
		return nil, refuse(path, ErrTooLarge)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxSize+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, errReadFailed(err))
	}
	if len(data) > MaxSize {
		return nil, refuse(path, ErrTooLarge)
	}
	return data, nil
}

// errReadFailed strips the path from a read error so the message stays short.
func errReadFailed(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}
