//go:build unix

package presets

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A FIFO at the presets path must be refused, not read: an open or read on it
// would block forever. The call runs under a timeout guard.
func TestReadCappedRefusesFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "presets.toml")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, err := ReadCapped(path)
		done <- result{data, err}
	}()
	select {
	case r := <-done:
		if !errors.Is(r.err, ErrNotRegular) {
			t.Fatalf("ReadCapped(FIFO) err = %v, want ErrNotRegular", r.err)
		}
		if r.data != nil {
			t.Fatalf("ReadCapped(FIFO) returned data")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ReadCapped(FIFO) blocked")
	}
	if _, err := Load(path); err == nil {
		t.Fatal("Load(FIFO) = nil error, want refusal")
	}
}
