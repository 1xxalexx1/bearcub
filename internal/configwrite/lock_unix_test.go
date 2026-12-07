//go:build unix

package configwrite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A lock held by another apply makes this one give up after lockWait, with
// the message the user sees.
func TestApplyFailsFastWhileLockHeld(t *testing.T) {
	f := newFixture(t)
	f.put(".claude/CLAUDE.md", "claude original\n")
	cs := mustPlan(t, "claude", f.store(), f)

	old := lockWait
	lockWait = 200 * time.Millisecond
	t.Cleanup(func() { lockWait = old })

	if err := os.MkdirAll(f.root, 0o700); err != nil {
		t.Fatal(err)
	}
	fh, err := openLockFile(filepath.Join(f.root, applyLockName))
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	if err := tryLock(fh); err != nil {
		t.Fatalf("test could not take the lock: %v", err)
	}
	defer unlockFile(fh)

	start := time.Now()
	_, err = Apply(cs, f.backup)
	if err == nil || !strings.Contains(err.Error(), "another bearcub apply is running") {
		t.Fatalf("Apply under a held lock: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("Apply waited far longer than lockWait")
	}
	if f.exists(filepath.Join(f.backup)) {
		t.Fatal("a refused apply created a backup directory")
	}
}
