//go:build unix

package conductor

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// ErrNotARepo is what Root returns in a directory that is not a git work tree.
var ErrNotARepo = errors.New("not a git repository (or any of the parent directories)")

// ErrGit is a failed git command. It never echoes git's stderr beyond the
// first line, which is git's own message (git does not print secrets).
type ErrGit struct {
	Args []string
	Out  string
}

func (e *ErrGit) Error() string {
	msg := strings.TrimSpace(e.Out)
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = msg[:i]
	}
	if msg == "" {
		msg = "git failed"
	}
	return "git " + strings.Join(e.Args, " ") + ": " + msg
}

// Git is the subset of git the conductor uses. dir is the directory git runs
// in. The real implementation shells out to the user's git; tests use a fake.
type Git interface {
	// Root is the absolute path of the git work tree that holds dir.
	Root(dir string) (string, error)
	// Clean reports whether the work tree of dir has no uncommitted change
	// to a tracked or staged file (git status --porcelain with untracked
	// files dropped: a run creates untracked files under .bearcub, and they
	// change nothing the run branch is cut from).
	Clean(dir string) (bool, error)
	// HeadRef is the checked-out branch of dir ("HEAD" when detached).
	HeadRef(dir string) (string, error)
	// HeadSHA is the commit that HEAD names.
	HeadSHA(dir string) (string, error)
	// BranchExists reports whether a local branch exists.
	BranchExists(dir, branch string) (bool, error)
	// WorktreeAdd creates a work tree at path on a new branch cut from HEAD
	// of dir.
	WorktreeAdd(dir, path, branch string) error
	// WorktreeAddAt creates a work tree at path on a new branch cut from an
	// explicit base (a branch, tag or commit).
	WorktreeAddAt(dir, path, branch, base string) error
	// WorktreeDetached creates a work tree at path at base, on no branch.
	WorktreeDetached(dir, path, base string) error
	// WorktreeRemove removes the work tree at path (forced: a reviewer leaves
	// nothing to commit).
	WorktreeRemove(dir, path string) error
}

// RealGit runs the git binary found on PATH.
type RealGit struct{}

// runGit runs one git command in dir and returns its stdout.
func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return "", &ErrGit{Args: args, Out: errb.String()}
	}
	return out.String(), nil
}

// Root implements Git.
func (RealGit) Root(dir string) (string, error) {
	out, err := runGit(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		// rev-parse fails both outside a repo and in a broken one; the
		// message keeps git's own wording.
		return "", ErrNotARepo
	}
	return strings.TrimSpace(out), nil
}

// Clean implements Git.
func (RealGit) Clean(dir string) (bool, error) {
	out, err := runGit(dir, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "", nil
}

// HeadRef implements Git.
func (RealGit) HeadRef(dir string) (string, error) {
	out, err := runGit(dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// HeadSHA implements Git.
func (RealGit) HeadSHA(dir string) (string, error) {
	out, err := runGit(dir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// BranchExists implements Git.
func (RealGit) BranchExists(dir, branch string) (bool, error) {
	_, err := runGit(dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err == nil {
		return true, nil
	}
	var eg *ErrGit
	if errors.As(err, &eg) {
		// --quiet makes a missing branch exit 1 with no message.
		return false, nil
	}
	return false, err
}

// WorktreeAdd implements Git.
func (RealGit) WorktreeAdd(dir, path, branch string) error {
	_, err := runGit(dir, "worktree", "add", "-b", branch, path)
	return err
}

// WorktreeAddAt implements Git.
func (RealGit) WorktreeAddAt(dir, path, branch, base string) error {
	_, err := runGit(dir, "worktree", "add", "-b", branch, path, base)
	return err
}

// WorktreeDetached implements Git.
func (RealGit) WorktreeDetached(dir, path, base string) error {
	_, err := runGit(dir, "worktree", "add", "--detach", path, base)
	return err
}

// WorktreeRemove implements Git.
func (RealGit) WorktreeRemove(dir, path string) error {
	_, err := runGit(dir, "worktree", "remove", "--force", path)
	return err
}

// errNotGitBinary reports whether the environment has no git at all.
func errNotGitBinary(err error) bool {
	var eg *ErrGit
	return !errors.As(err, &eg) && err != nil && execErrNotFound(err)
}

// execErrNotFound reports whether err is exec's "executable file not found".
func execErrNotFound(err error) bool {
	var ee *exec.Error
	return errors.As(err, &ee)
}

// fmtGitErr keeps a git error's user-facing shape (first line only).
func fmtGitErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrNotARepo) {
		return err
	}
	var eg *ErrGit
	if errors.As(err, &eg) {
		return eg
	}
	return fmt.Errorf("git: %w", err)
}
