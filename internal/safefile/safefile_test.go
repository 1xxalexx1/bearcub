package safefile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readWithin runs ReadFile and fails if it does not return within d. A FIFO
// that was opened for read would block forever, so every test goes through it.
func readWithin(t *testing.T, path string, d time.Duration) ([]byte, error) {
	t.Helper()
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, err := ReadFile(path)
		done <- result{data, err}
	}()
	select {
	case r := <-done:
		return r.data, r.err
	case <-time.After(d):
		t.Fatalf("ReadFile(%s) did not return within %v", filepath.Base(path), d)
		return nil, nil
	}
}

func TestReadFileLoadsNormalFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte("theme = \"mono\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := readWithin(t, p, 5*time.Second)
	if err != nil {
		t.Fatalf("normal file: %v", err)
	}
	if string(data) != "theme = \"mono\"\n" {
		t.Fatalf("contents = %q", data)
	}
}

func TestReadFileAtCapLoadsAndOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	atCap := filepath.Join(dir, "cap.toml")
	if err := os.WriteFile(atCap, make([]byte, MaxSize), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := readWithin(t, atCap, 5*time.Second); err != nil || len(data) != MaxSize {
		t.Fatalf("file of exactly MaxSize: len=%d err=%v", len(data), err)
	}

	big := filepath.Join(dir, "big.toml")
	if err := os.WriteFile(big, make([]byte, 2<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := readWithin(t, big, 5*time.Second)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("2 MiB file: err = %v, want ErrTooLarge", err)
	}
	if data != nil {
		t.Fatalf("2 MiB file returned %d bytes", len(data))
	}
	if !strings.Contains(err.Error(), big) {
		t.Fatalf("error does not name the file: %v", err)
	}
}

func TestReadFileMissingKeepsNotExist(t *testing.T) {
	_, err := ReadFile(filepath.Join(t.TempDir(), "nope.toml"))
	if !errors.Is(err, fs.ErrNotExist) || !os.IsNotExist(err) {
		t.Fatalf("missing file: err = %v, want a not-exist error that os.IsNotExist accepts", err)
	}
}
