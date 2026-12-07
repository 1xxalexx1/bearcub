//go:build linux

package ui

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/1xxalexx1/bearcub/internal/acp"
)

// openPaths runs the body once with the kernel's openat2 and once with each
// fallback trigger: ENOSYS (old kernel) and EPERM (seccomp).
func openPaths(t *testing.T, body func(t *testing.T)) {
	t.Helper()
	orig := openat2
	t.Cleanup(func() { openat2 = orig })
	cases := []struct {
		name string
		fn   func(int, string, *unix.OpenHow) (int, error)
	}{
		{"openat2", orig},
		{"fallback-enosys", func(int, string, *unix.OpenHow) (int, error) { return -1, unix.ENOSYS }},
		{"fallback-eperm", func(int, string, *unix.OpenHow) (int, error) { return -1, unix.EPERM }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			openat2 = c.fn
			body(t)
		})
	}
}

func TestReadAttachedNestedRegularFile(t *testing.T) {
	openPaths(t, func(t *testing.T) {
		root := realDir(t, t.TempDir())
		writeTestFile(t, root, "a/b/c.txt", "deep")
		data, err := readAttached(root, "a/b/c.txt", attachFileCap)
		if err != nil || string(data) != "deep" {
			t.Fatalf("nested read: %q, %v", data, err)
		}
		if _, err := readAttached(root, "a/b", attachFileCap); err == nil {
			t.Error("a directory was read")
		}
		if _, err := readAttached(root, "../x", attachFileCap); err == nil {
			t.Error("a path with .. was read")
		}
	})
}

// A directory swapped for a symlink after resolveAttach and before readAttached
// must be refused at read time, on every open path.
func TestReadAttachedRefusesDirSwappedAfterResolve(t *testing.T) {
	openPaths(t, func(t *testing.T) {
		root := realDir(t, t.TempDir())
		writeTestFile(t, root, "sub/f.txt", "original")
		writeTestFile(t, root, "elsewhere/f.txt", "swapped in")
		if _, err := resolveAttach(root, "sub/f.txt"); err != nil {
			t.Fatalf("resolve before swap: %v", err)
		}
		swapDirForLink(t, root, "sub", "elsewhere")
		data, err := readAttached(root, "sub/f.txt", attachFileCap)
		if err == nil {
			t.Fatalf("read through a swapped-in symlink: %q", data)
		}
	})
}

// The same swap, seen through buildPromptBlocks: resolve passes, the read is
// refused and the token becomes a notice, never a block.
func TestBuildPromptBlocksSwapNoticeNotBlock(t *testing.T) {
	openPaths(t, func(t *testing.T) {
		root := realDir(t, t.TempDir())
		writeTestFile(t, root, "sub/f.txt", "original")
		writeTestFile(t, root, "elsewhere/f.txt", "swapped in")
		if _, err := resolveAttach(root, "sub/f.txt"); err != nil {
			t.Fatal(err)
		}
		swapDirForLink(t, root, "sub", "elsewhere")
		if _, err := readAttached(root, "sub/f.txt", attachFileCap); err == nil {
			t.Fatal("swapped read succeeded")
		}
		att := buildPromptBlocks("@sub/f.txt", root, acp.PromptCapabilities{EmbeddedContext: true})
		if len(att.files) != 0 || len(att.notices) != 1 {
			t.Fatalf("swapped token attached: %+v", att)
		}
	})
}

func TestFallbackRefusesSymlinkedIntermediateAtOpen(t *testing.T) {
	orig := openat2
	t.Cleanup(func() { openat2 = orig })
	openat2 = func(int, string, *unix.OpenHow) (int, error) { return -1, unix.ENOSYS }
	root := realDir(t, t.TempDir())
	writeTestFile(t, root, "realdir/f.txt", "hello")
	if err := os.Symlink(filepath.Join(root, "realdir"), filepath.Join(root, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if data, err := readAttached(root, "dirlink/f.txt", attachFileCap); err == nil {
		t.Fatalf("fallback followed an intermediate symlink: %q", data)
	}
	if data, err := readAttached(root, "realdir/f.txt", attachFileCap); err != nil || string(data) != "hello" {
		t.Fatalf("fallback real path: %q, %v", data, err)
	}
}

func TestOpenat2UsesNoSymlinkFlags(t *testing.T) {
	orig := openat2
	t.Cleanup(func() { openat2 = orig })
	var got *unix.OpenHow
	openat2 = func(dirfd int, path string, how *unix.OpenHow) (int, error) {
		got = how
		return orig(dirfd, path, how)
	}
	root := realDir(t, t.TempDir())
	writeTestFile(t, root, "x.txt", "x")
	if _, err := readAttached(root, "x.txt", attachFileCap); err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("openat2 not called")
	}
	const want = unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS
	if got.Resolve&want != want {
		t.Errorf("resolve flags %#x missing %#x", got.Resolve, want)
	}
	if got.Flags&uint64(unix.O_NOFOLLOW) == 0 || got.Flags&uint64(unix.O_NONBLOCK) == 0 {
		t.Errorf("open flags %#x lack O_NOFOLLOW or O_NONBLOCK", got.Flags)
	}
}

// swapDirForLink renames root/dir to dir.old and puts a symlink to target in
// its place.
func swapDirForLink(t *testing.T, root, dir, target string) {
	t.Helper()
	if err := os.Rename(filepath.Join(root, dir), filepath.Join(root, dir+".old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, target), filepath.Join(root, dir)); err != nil {
		t.Fatal(err)
	}
}
