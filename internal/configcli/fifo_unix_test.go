//go:build unix

package configcli

import (
	"syscall"
	"testing"
)

// fifoMake creates a named pipe at p.
func fifoMake(t *testing.T, p string) {
	t.Helper()
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
}
