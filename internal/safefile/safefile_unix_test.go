//go:build unix

package safefile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A FIFO at a config path is refused before any open that could block.
func TestReadFileRefusesFIFO(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	data, err := readWithin(t, p, 2*time.Second)
	if !errors.Is(err, ErrNotRegular) {
		t.Fatalf("FIFO: err = %v, want ErrNotRegular", err)
	}
	if data != nil {
		t.Fatal("FIFO returned data")
	}
	if !strings.Contains(err.Error(), p) {
		t.Fatalf("error does not name the file: %v", err)
	}
}

// A symlink to a regular file is followed: the user's config may be a link into
// a dotfiles repo.
func TestReadFileFollowsSymlinkToRegularFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.toml")
	if err := os.WriteFile(target, []byte("theme = \"mono\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.toml")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	data, err := readWithin(t, link, 2*time.Second)
	if err != nil {
		t.Fatalf("symlink to a regular file: %v", err)
	}
	if string(data) != "theme = \"mono\"\n" {
		t.Fatalf("contents = %q", data)
	}
}

// A symlink to a FIFO is refused quickly: the open is non-blocking and fstat
// on the target says it is not a regular file.
func TestReadFileRefusesSymlinkToFIFO(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	link := filepath.Join(dir, "link.toml")
	if err := os.Symlink(fifo, link); err != nil {
		t.Fatal(err)
	}
	data, err := readWithin(t, link, 2*time.Second)
	if !errors.Is(err, ErrNotRegular) {
		t.Fatalf("symlink to FIFO: err = %v, want ErrNotRegular", err)
	}
	if data != nil {
		t.Fatal("symlink to FIFO returned data")
	}
}

// A dangling symlink gives the not-exist error, as a missing file does.
func TestReadFileDanglingSymlinkIsNotExist(t *testing.T) {
	dir := t.TempDir()
	dangling := filepath.Join(dir, "dangling.toml")
	if err := os.Symlink(filepath.Join(dir, "missing.toml"), dangling); err != nil {
		t.Fatal(err)
	}
	_, err := readWithin(t, dangling, 2*time.Second)
	if !errors.Is(err, fs.ErrNotExist) || !os.IsNotExist(err) {
		t.Fatalf("dangling symlink: err = %v, want a not-exist error", err)
	}
}
