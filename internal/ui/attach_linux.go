//go:build linux

package ui

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// openat2 is unix.Openat2. Tests replace it to force the fallback path.
var openat2 = unix.Openat2

// openProjectFile opens rel, a slash-separated path under root, for reading.
// No element may be a symlink, and the path may not leave root. On kernels
// without openat2 (ENOSYS) or where seccomp denies it (EPERM), each element is
// opened in turn with O_NOFOLLOW, so a symlink in any element is still refused.
func openProjectFile(root, rel string) (*os.File, error) {
	dirfd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.New("no working directory")
	}
	defer unix.Close(dirfd)

	rel = cleanRel(rel)
	how := &unix.OpenHow{
		Flags:   uint64(unix.O_RDONLY | unix.O_NONBLOCK | unix.O_CLOEXEC | unix.O_NOFOLLOW),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	}
	fd, err := openat2(dirfd, rel, how)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EPERM) {
		fd, err = walkOpen(dirfd, rel)
	}
	if err != nil {
		return nil, openError(err)
	}
	return os.NewFile(uintptr(fd), rel), nil
}

// walkOpen is the fallback: one Openat per element. Directories are opened
// with O_DIRECTORY and the last element with O_NONBLOCK; every step has
// O_NOFOLLOW, so a symlink at any element fails the open.
func walkOpen(dirfd int, rel string) (int, error) {
	parts := strings.Split(rel, "/")
	cur, owned := dirfd, false
	for i, p := range parts {
		if p == ".." {
			if owned {
				unix.Close(cur)
			}
			return -1, unix.EXDEV
		}
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		if i == len(parts)-1 {
			flags |= unix.O_NONBLOCK
		} else {
			flags |= unix.O_DIRECTORY
		}
		fd, err := unix.Openat(cur, p, flags, 0)
		if owned {
			unix.Close(cur)
		}
		if err != nil {
			return -1, err
		}
		cur, owned = fd, true
	}
	return cur, nil
}

// openError turns an open error into the notice text. A symlink found by the
// kernel (ELOOP) and a path that leaves the root (EXDEV) are named as such.
func openError(err error) error {
	switch {
	case errors.Is(err, unix.ELOOP):
		return errSymlink
	case errors.Is(err, unix.EXDEV):
		return errOutsideProject
	case errors.Is(err, unix.ENOENT), errors.Is(err, unix.ENOTDIR):
		return errors.New("no such file")
	}
	return errors.New("cannot read the file")
}

// cleanRel drops "." elements and doubled slashes. rel was checked by
// checkNames, so it holds no "..".
func cleanRel(rel string) string {
	var keep []string
	for _, e := range strings.Split(rel, "/") {
		if e != "" && e != "." {
			keep = append(keep, e)
		}
	}
	if len(keep) == 0 {
		return "."
	}
	return strings.Join(keep, "/")
}
