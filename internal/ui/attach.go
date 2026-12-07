//go:build unix

package ui

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/agentconfig"
)

// @file attachments for ACP prompts. Each "@path" token in a sent message names
// a file under the working directory. With embeddedContext the file's text goes
// in the prompt as an embedded resource; without it the file goes as a
// resource_link. claude panes get no attachments: claude resolves @ itself.

const (
	attachFileCap  = 256 << 10 // most bytes of one embedded file
	attachTotalCap = 1 << 20   // most embedded bytes in one prompt
)

// errOutsideProject is refused: no "..", no absolute paths, and the resolved
// target must stay inside the working directory.
var errOutsideProject = errors.New("only files inside the project can be attached")

// errSymlink is refused: a symlink at any element of the path, in the project.
var errSymlink = errors.New("symlinks are not attached")

var (
	errHidden     = errors.New("hidden names are refused")
	errCredential = errors.New("credential-like names are refused")
)

// attachHidden are the only hidden names that may be attached, and only at the
// top of the project. Everything else that starts with "." is refused, as the
// file popup refuses hidden directories.
var attachHidden = map[string]bool{
	".github":       true,
	".gitignore":    true,
	".editorconfig": true,
	".golangci.yml": true,
}

// promptAttachments is what an ACP prompt sends besides the typed text.
type promptAttachments struct {
	blocks  []acp.ContentBlock // the text block first, then one per attached file
	files   []string           // attached paths as typed (without "@"), for the transcript chips
	notices []string           // one line per token that was not attached
}

// attachReadyMsg carries a built ACP prompt back to the pane it was typed in.
type attachReadyMsg struct {
	pane, sess int
	text       string
	att        promptAttachments
}

// attachCmd builds the prompt blocks of text in the background: reading files
// can be slow, and Update must not wait for it.
func attachCmd(pane, sess int, text, cwd string, caps acp.PromptCapabilities) tea.Cmd {
	return func() tea.Msg {
		return attachReadyMsg{pane: pane, sess: sess, text: text, att: buildPromptBlocks(text, cwd, caps)}
	}
}

// buildPromptBlocks turns text into prompt blocks. cwd is the working
// directory that "@" paths are relative to. A token that cannot be attached
// adds a notice and is sent as plain text only.
func buildPromptBlocks(text, cwd string, caps acp.PromptCapabilities) promptAttachments {
	out := promptAttachments{blocks: []acp.ContentBlock{acp.TextBlock(text)}}
	seen := map[string]bool{}
	total := 0
	for _, tok := range strings.Fields(text) {
		if len(tok) < 2 || tok[0] != '@' {
			continue
		}
		rel := tok[1:]
		if seen[rel] {
			continue
		}
		seen[rel] = true
		real, err := resolveAttach(cwd, rel)
		if err != nil {
			out.notices = append(out.notices, "@"+rel+" not attached: "+err.Error())
			continue
		}
		uri := (&url.URL{Scheme: "file", Path: real}).String()
		mt := mimeFor(real)
		name := filepath.Base(rel)
		if !caps.EmbeddedContext {
			out.blocks = append(out.blocks, acp.ResourceLinkBlock(uri, name, mt))
			out.files = append(out.files, rel)
			continue
		}
		data, err := readAttached(cwd, rel, attachFileCap)
		switch {
		case err != nil:
			out.notices = append(out.notices, "@"+rel+" not attached: "+err.Error())
			continue
		case len(data) > attachFileCap:
			out.notices = append(out.notices, "@"+rel+" not attached: over 256 KB")
			continue
		case total+len(data) > attachTotalCap:
			out.notices = append(out.notices, "@"+rel+" not attached: the prompt would be over 1 MB")
			continue
		case !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0:
			out.notices = append(out.notices, "@"+rel+" not attached: not UTF-8 text")
			continue
		}
		total += len(data)
		out.blocks = append(out.blocks, acp.EmbeddedResourceBlock(uri, mt, string(data)))
		out.files = append(out.files, rel)
	}
	return out
}

// resolveAttach checks that rel names a regular file inside cwd and returns
// its path. Every element is checked with Lstat: a symlink anywhere in the path
// is refused (errSymlink), so an in-project link is not attachable at all. The
// name is also checked as typed, so a path into a hidden or credential name is
// refused. The read opens the file again from cwd (readAttached), so a swap
// after this check is caught there.
func resolveAttach(cwd, rel string) (string, error) {
	if cwd == "" || rel == "" || filepath.IsAbs(rel) {
		return "", errOutsideProject
	}
	if err := checkNames(rel); err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", errors.New("no working directory")
	}
	cur := root
	var fi os.FileInfo
	for _, e := range strings.Split(path.Clean(filepath.ToSlash(rel)), "/") {
		cur = filepath.Join(cur, e)
		fi, err = os.Lstat(cur)
		if err != nil {
			return "", errors.New("no such file")
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return "", errSymlink
		}
	}
	if !fi.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	return cur, nil
}

// attachAllowed reports whether rel, a slash-separated path relative to the
// working directory, passes the name rules attach applies. The file popup uses
// this same predicate, so it never offers a path that attach would refuse.
func attachAllowed(rel string) bool {
	return checkNames(rel) == nil
}

// checkNames refuses a slash-separated relative path with "..", a hidden
// element (except attachHidden at the top), a denied name, or a denied path.
// attachAllowed is the boolean form; resolveAttach uses the error for notices.
func checkNames(rel string) error {
	elems := strings.Split(filepath.ToSlash(rel), "/")
	for i, e := range elems {
		if e == "" || e == "." {
			continue
		}
		if e == ".." {
			return errOutsideProject
		}
		if strings.HasPrefix(e, ".") && !(i == 0 && attachHidden[e]) {
			return errHidden
		}
		if agentconfig.Denied(e) {
			return errCredential
		}
	}
	if agentconfig.DeniedPath(rel) {
		return errCredential
	}
	return nil
}

// readAttached reads at most limit+1 bytes of rel, a path under root. The file
// is opened by openProjectFile, which refuses a symlink at any element (see
// attach_linux.go), so a directory swapped for a link after resolveAttach is
// refused here. The fd is checked to be a regular file and the read goes
// through that fd; a FIFO never blocks.
func readAttached(root, rel string, limit int) ([]byte, error) {
	f, err := openProjectFile(root, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, errors.New("cannot read the file")
	}
	return data, nil
}

// mimeFor is the MIME type of path by extension, text/plain when unknown.
func mimeFor(path string) string {
	if t := mime.TypeByExtension(filepath.Ext(path)); t != "" {
		return t
	}
	return "text/plain"
}
