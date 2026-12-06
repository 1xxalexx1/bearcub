//go:build unix

package agentconfig

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// readWithin runs ReadFileSafe and fails instead of hanging if the call does
// not return (a FIFO that was opened for reading would block forever).
func readWithin(t *testing.T, name string, project bool) ([]byte, error) {
	t.Helper()
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, err := ReadFileSafe(name, project)
		done <- result{data, err}
	}()
	select {
	case r := <-done:
		return r.data, r.err
	case <-time.After(5 * time.Second):
		t.Fatalf("ReadFileSafe(%s) did not return: a special file was opened", filepath.Base(name))
		return nil, nil
	}
}

func TestReadFileSafeReadsRegularFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "CLAUDE.md")
	if err := os.WriteFile(p, []byte("be brief\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, project := range []bool{false, true} {
		data, err := readWithin(t, p, project)
		if err != nil || string(data) != "be brief\n" {
			t.Fatalf("project=%v: data %q, err %v", project, data, err)
		}
	}
}

func TestReadFileSafeRefusesFIFOInBothScopes(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "config.toml")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	for _, project := range []bool{false, true} {
		if _, err := readWithin(t, fifo, project); !errors.Is(err, errNotRegular) {
			t.Fatalf("project=%v: FIFO error = %v, want errNotRegular", project, err)
		}
	}
}

func TestReadFileSafeRefusesProjectSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "user-secret-notes")
	if err := os.WriteFile(target, []byte("private\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, ".mcp.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	data, err := readWithin(t, link, true)
	if !errors.Is(err, errProjectSymlink) || data != nil {
		t.Fatalf("project symlink: data %q, err %v; want errProjectSymlink and no data", data, err)
	}
}

func TestReadFileSafeFollowsHomeSymlinkToRegularFile(t *testing.T) {
	dir := t.TempDir()
	dotfiles := filepath.Join(dir, "dotfiles")
	if err := os.MkdirAll(dotfiles, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dotfiles, "agents.md")
	if err := os.WriteFile(target, []byte("from dotfiles\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "AGENTS.md")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	data, err := readWithin(t, link, false)
	if err != nil || string(data) != "from dotfiles\n" {
		t.Fatalf("home symlink: data %q, err %v", data, err)
	}
}

func TestReadFileSafeRefusesHomeSymlinkToFIFO(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	link := filepath.Join(dir, "config.toml")
	if err := os.Symlink(fifo, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readWithin(t, link, false); !errors.Is(err, errNotRegular) {
		t.Fatalf("home symlink to FIFO: error = %v, want errNotRegular", err)
	}
}

func TestReadFileSafeRefusesOversize(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "big.md")
	if err := os.WriteFile(p, bytes.Repeat([]byte("x"), maxFileBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readWithin(t, p, false); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversize: error = %v, want ErrTooLarge", err)
	}
}

// TestImporterWithReadSafeRefusesProjectFIFO: the production wiring (ReadSafe
// set, no name-based pre-check) still gives a warning and no hang for a FIFO
// named like the project's MCP file.
func TestImporterWithReadSafeRefusesProjectFIFO(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(project, ".mcp.json"), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	imp := realImporter(home, project)
	s := importWithin(t, imp, "claude")
	if len(s.MCP) != 0 || !hasWarning(s, "not a regular file") {
		t.Fatalf("FIFO: mcp=%v warnings=%v", s.MCP, s.Warnings)
	}
	if strings.Contains(strings.Join(imp.read, "\n"), ".mcp.json") {
		t.Fatalf("the FIFO was recorded as read: %v", imp.read)
	}
}
