//go:build unix

package configwrite

import (
	"errors"
	"os"
	"syscall"
)

// errLockBusy means another process holds the apply lock.
var errLockBusy = errors.New("lock busy")

// openLockFile opens (creating if needed) the lock file. It refuses a symlink.
func openLockFile(p string) (*os.File, error) {
	if info, err := os.Lstat(p); err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("apply lock is not a regular file")
	}
	return os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o600)
}

// tryLock takes an exclusive flock without waiting.
func tryLock(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return errLockBusy
		}
		return err
	}
}

func unlockFile(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
