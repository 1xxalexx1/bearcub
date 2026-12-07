//go:build unix

package resume

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/1xxalexx1/bearcub/internal/safefile"
)

// A config.toml that is a symlink to a regular file loads: dotfiles repos link
// the user's config in.
func TestLoadFollowsSymlinkToConfig(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.toml")
	if err := os.WriteFile(target, []byte("[resume]\nenabled = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadWithin(t, p)
	if err != nil || !cfg.Enabled {
		t.Fatalf("symlinked config: enabled=%v err=%v", cfg.Enabled, err)
	}
}

// Load refuses a config.toml that is a FIFO or over 1 MiB, quickly and with an
// error that names the file, and it never reads the contents.
func TestLoadRefusesUnsafeConfigFiles(t *testing.T) {
	cases := map[string]func(p string) error{
		"oversized": func(p string) error {
			return os.WriteFile(p, make([]byte, 2<<20), 0o600)
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "config.toml")
			if err := mk(p); err != nil {
				t.Fatal(err)
			}
			cfg, err := loadWithin(t, p)
			if err == nil {
				t.Fatalf("Load accepted a %s config: %+v", name, cfg)
			}
			if !strings.Contains(err.Error(), p) {
				t.Fatalf("error does not name the file: %v", err)
			}
			if cfg.Enabled {
				t.Fatal("refused config came back enabled")
			}
		})
	}

	t.Run("fifo", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "config.toml")
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Skipf("mkfifo: %v", err)
		}
		_, err := loadWithin(t, p)
		if !errors.Is(err, safefile.ErrNotRegular) {
			t.Fatalf("FIFO config: err = %v, want ErrNotRegular", err)
		}
	})
}

func loadWithin(t *testing.T, p string) (Config, error) {
	t.Helper()
	type result struct {
		cfg Config
		err error
	}
	done := make(chan result, 1)
	go func() {
		cfg, err := Load(p)
		done <- result{cfg, err}
	}()
	select {
	case r := <-done:
		return r.cfg, r.err
	case <-time.After(5 * time.Second):
		t.Fatal("Load did not return: a FIFO or huge file was read")
		return Config{}, nil
	}
}
