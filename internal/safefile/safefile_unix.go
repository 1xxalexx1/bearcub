//go:build unix

package safefile

import (
	"os"
	"syscall"
)

// ReadFile reads the regular file at path, at most MaxSize bytes. A symlink is
// followed, as the user's own config files often are (dotfiles repos). The
// open is O_NONBLOCK, so a FIFO cannot block it; the descriptor is then checked
// with fstat, and anything that is not a regular file is refused without a read.
func ReadFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readOpen(path, f)
}
