//go:build !unix

package configwrite

import "os"

// Without flock (Windows) there is no apply lock. Two applies can then
// interleave, and the per-file check against the plan is the only guard.
// Restore and Apply still work; only the mutual exclusion is missing.

// errLockBusy is never returned here.
var errLockBusy = os.ErrInvalid

func openLockFile(p string) (*os.File, error) {
	return os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o600)
}

func tryLock(f *os.File) error { return nil }

func unlockFile(f *os.File) {}
