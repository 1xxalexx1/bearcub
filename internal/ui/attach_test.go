//go:build unix

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/1xxalexx1/bearcub/internal/acp"
)

// attachFixture is a project with credential files, harmless hidden files,
// and links into the credential files.
func attachFixture(t *testing.T) string {
	t.Helper()
	root := realDir(t, t.TempDir())
	writeTestFile(t, root, "main.go", "package main\n")
	writeTestFile(t, root, ".config/gh/hosts.yml", "oauth_token: x\n")
	writeTestFile(t, root, ".config/tool/settings.json", "{}\n")
	writeTestFile(t, root, ".docker/config.json", "{}\n")
	writeTestFile(t, root, ".git/config", "[core]\n")
	writeTestFile(t, root, ".aws/config", "[default]\n")
	writeTestFile(t, root, ".ssh/notes.txt", "x\n")
	writeTestFile(t, root, ".kube/cache.txt", "x\n")
	writeTestFile(t, root, ".npmrc", "x\n")
	writeTestFile(t, root, "certs/server.pem", "x\n")
	writeTestFile(t, root, "kube/kubeconfig", "x\n")
	writeTestFile(t, root, ".github/workflows/ci.yml", "on: push\n")
	writeTestFile(t, root, ".gitignore", "bin/\n")
	writeTestFile(t, root, ".editorconfig", "root = true\n")
	writeTestFile(t, root, ".golangci.yml", "linters: {}\n")
	writeTestFile(t, root, "nested/.github/x.yml", "x\n")
	writeTestFile(t, root, "other/.gitignore", "x\n")
	link := func(target, name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, target), filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	link(".config/gh/hosts.yml", "gh/hosts.yml")
	link(".git/config", "cfg.txt")
	link(".config/tool/settings.json", "tool.json")
	return root
}

func TestAttachRefusesHiddenAndCredentialPaths(t *testing.T) {
	root := attachFixture(t)
	refused := []string{
		".config/gh/hosts.yml", ".config/tool/settings.json", "gh/hosts.yml",
		".docker/config.json", ".git/config", ".aws/config", ".ssh/notes.txt",
		".kube/cache.txt", ".npmrc", "certs/server.pem", "kube/kubeconfig",
		"nested/.github/x.yml", "other/.gitignore", ".hidden.txt",
		"cfg.txt", "tool.json",
	}
	for _, rel := range refused {
		if got, err := resolveAttach(root, rel); err == nil {
			t.Errorf("resolveAttach(%q) allowed: %s", rel, got)
		}
	}
}

func TestAttachAllowsHarmlessHiddenFiles(t *testing.T) {
	root := attachFixture(t)
	for _, rel := range []string{".github/workflows/ci.yml", ".gitignore", ".editorconfig", ".golangci.yml", "main.go"} {
		if _, err := resolveAttach(root, rel); err != nil {
			t.Errorf("resolveAttach(%q) refused: %v", rel, err)
		}
	}
}

func TestAttachSymlinkToHiddenIsRefusedAfterResolve(t *testing.T) {
	root := attachFixture(t)
	// The link name is harmless; the target is inside the hidden tree.
	_, err := resolveAttach(root, "cfg.txt")
	if err != errSymlink {
		t.Fatalf("symlink into .git: err = %v", err)
	}
	if _, err := resolveAttach(root, "gh/hosts.yml"); err == nil {
		t.Fatal("credential-named link path attached")
	}
	att := buildPromptBlocks("@gh/hosts.yml", root, acp.PromptCapabilities{EmbeddedContext: true})
	if len(att.blocks) != 1 || len(att.files) != 0 || len(att.notices) != 1 {
		t.Fatalf("symlink attached: %+v", att)
	}
}

func TestAttachRefusesSymlinkedIntermediateDir(t *testing.T) {
	root := realDir(t, t.TempDir())
	writeTestFile(t, root, "realdir/f.txt", "hello")
	if err := os.Symlink(filepath.Join(root, "realdir"), filepath.Join(root, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveAttach(root, "dirlink/f.txt"); err != errSymlink {
		t.Fatalf("symlinked intermediate dir: err = %v", err)
	}
	att := buildPromptBlocks("@dirlink/f.txt", root, acp.PromptCapabilities{EmbeddedContext: true})
	if len(att.files) != 0 || len(att.notices) != 1 || !strings.Contains(att.notices[0], "symlinks are not attached") {
		t.Fatalf("notice = %+v", att)
	}
	if _, err := resolveAttach(root, "realdir/f.txt"); err != nil {
		t.Fatalf("real directory refused: %v", err)
	}
}

func TestAttachFIFONotHang(t *testing.T) {
	root := realDir(t, t.TempDir())
	fifo := filepath.Join(root, "pipe.txt")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("no mkfifo: %v", err)
	}
	done := make(chan promptAttachments, 1)
	go func() {
		done <- buildPromptBlocks("@pipe.txt", root, acp.PromptCapabilities{EmbeddedContext: true})
	}()
	select {
	case att := <-done:
		if len(att.files) != 0 || len(att.notices) != 1 {
			t.Fatalf("FIFO attached: %+v", att)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("buildPromptBlocks blocked on a FIFO")
	}
	// The read itself must not block on a FIFO either, even if called directly.
	readDone := make(chan error, 1)
	go func() {
		_, err := readAttached(root, "pipe.txt", attachFileCap)
		readDone <- err
	}()
	select {
	case err := <-readDone:
		if err == nil {
			t.Fatal("readAttached read a FIFO")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readAttached blocked on a FIFO")
	}
}

func TestAttachReadRefusesSymlinkOnFinalElement(t *testing.T) {
	root := realDir(t, t.TempDir())
	writeTestFile(t, root, "real.txt", "hello")
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(filepath.Join(root, "real.txt"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := readAttached(root, "link.txt", attachFileCap); err == nil {
		t.Error("readAttached followed a symlink on the final element")
	}
	data, err := readAttached(root, "real.txt", attachFileCap)
	if err != nil || string(data) != "hello" {
		t.Fatalf("regular file: %q, %v", data, err)
	}
}

func TestAttachCmdDeliversResult(t *testing.T) {
	root := attachFixture(t)
	msg := attachCmd(3, 7, "read @main.go", root, acp.PromptCapabilities{EmbeddedContext: true})()
	ready, ok := msg.(attachReadyMsg)
	if !ok {
		t.Fatalf("cmd returned %T", msg)
	}
	if ready.pane != 3 || ready.sess != 7 || ready.text != "read @main.go" || len(ready.att.files) != 1 {
		t.Fatalf("ready = %+v", ready)
	}
}

// Each element of a symlinked path is refused up front, not only the last one.
func TestResolveAttachRefusesSymlinkAtAnyElement(t *testing.T) {
	root := realDir(t, t.TempDir())
	writeTestFile(t, root, "d/f.txt", "x")
	if err := os.Symlink(filepath.Join(root, "d"), filepath.Join(root, "dl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "d", "f.txt"), filepath.Join(root, "d", "fl.txt")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"dl/f.txt", "dl", "d/fl.txt"} {
		if _, err := resolveAttach(root, rel); err != errSymlink {
			t.Errorf("resolveAttach(%q) err = %v, want errSymlink", rel, err)
		}
	}
}

// Attach keeps the strict name denylist: the skill-tree tiers do not loosen
// it, so docs whose names contain auth or token are still refused here.
func TestAttachStillRefusesSoftDocNames(t *testing.T) {
	for _, rel := range []string{
		"email-auth-checklist.md", "docs/jwt-oauth-testing.md", "precedent-auth.md",
		"notes/my_tokens.md", "seed-003_web-api-auth-bypass.md",
	} {
		if attachAllowed(rel) {
			t.Errorf("attachAllowed(%q) = true, want refused", rel)
		}
	}
}
