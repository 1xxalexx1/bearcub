//go:build unix

package ui

import (
	"io/fs"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/acp"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// Completion for the chat input. A "/" at the start of an ACP pane's input
// lists the slash commands the agent advertised; an "@" starts a project file
// path. Tab completes, esc closes the popup. Nothing here does I/O except the
// file walk, which runs in a tea.Cmd.

const (
	popupRows   = 8                // most popup rows shown at once
	fileListCap = 5000             // most files one walk lists
	fileListTTL = 30 * time.Second // the file list is rescanned after this, on the next "@"
)

type popupKind int

const (
	popupNone popupKind = iota
	popupSlash
	popupFile
)

// popupItem is one row. label and desc are chrome text (sanitized); insert
// replaces the popup's token when the item is completed.
type popupItem struct {
	label  string
	desc   string
	hint   string
	insert string
}

// popupState is the popup for the current input. token is the input's active
// token, the text Tab replaces.
type popupState struct {
	kind    popupKind
	token   string
	items   []popupItem
	loading bool   // the file list has not been scanned yet
	note    string // a one-line notice shown instead of items (no items)
}

// noSlashNote is the popup line for a lone "/" when the agent advertised no
// commands. The "/" stays in the input as text, so a path like /tmp still works.
const noSlashNote = "this agent advertised no / commands"

// activeToken is the last whitespace-separated token of value (the whole value
// when it has no whitespace).
func activeToken(value string) string {
	i := strings.LastIndexFunc(value, unicode.IsSpace)
	if i < 0 {
		return value
	}
	_, n := utf8.DecodeRuneInString(value[i:])
	return value[i+n:]
}

// isSubsequence reports whether the runes of q appear in s in order.
func isSubsequence(q, s string) bool {
	qr := []rune(q)
	i := 0
	for _, r := range s {
		if i < len(qr) && r == qr[i] {
			i++
		}
	}
	return i == len(qr)
}

// rankMatches keeps the items whose key starts with query (case-insensitive),
// then the ones whose key contains query as a subsequence. The order inside
// each group is kept.
func rankMatches[T any](items []T, key func(T) string, query string) []T {
	q := strings.ToLower(query)
	var prefix, loose []T
	for _, it := range items {
		k := strings.ToLower(key(it))
		switch {
		case strings.HasPrefix(k, q):
			prefix = append(prefix, it)
		case isSubsequence(q, k):
			loose = append(loose, it)
		}
	}
	return append(prefix, loose...)
}

// slashItems are the advertised commands matching query (the text after "/").
func slashItems(cmds []acp.AvailableCommand, query string) []popupItem {
	var out []popupItem
	for _, cmd := range rankMatches(cmds, func(c acp.AvailableCommand) string { return c.Name }, query) {
		it := popupItem{
			label:  "/" + sanitize.Chrome(cmd.Name),
			desc:   sanitize.Chrome(cmd.Description),
			insert: "/" + cmd.Name + " ",
		}
		if cmd.Input != nil {
			it.hint = sanitize.Chrome(cmd.Input.Hint)
		}
		out = append(out, it)
	}
	return out
}

// popupFor works out the popup for the input value. It is empty when the popup
// is closed, when the input is not a command or path being typed, or when
// nothing matches.
func (c *chatState) popupFor(value string) popupState {
	if c.popupOff || !c.ready {
		return popupState{}
	}
	tok := activeToken(value)
	if strings.HasPrefix(tok, "@") {
		ps := popupState{kind: popupFile, token: tok}
		if c.filesAt.IsZero() {
			ps.loading = true
			return ps
		}
		for _, f := range rankMatches(c.files, func(s string) string { return s }, tok[1:]) {
			ps.items = append(ps.items, popupItem{label: sanitize.Chrome(f), insert: "@" + f + " "})
		}
		if len(ps.items) == 0 {
			return popupState{}
		}
		return ps
	}
	if c.claude == nil && value == "/" && len(c.commands) == 0 {
		return popupState{kind: popupSlash, token: value, note: noSlashNote}
	}
	if c.claude == nil && strings.HasPrefix(value, "/") && tok == value && len(c.commands) > 0 {
		items := slashItems(c.commands, value[1:])
		if len(items) == 0 {
			return popupState{}
		}
		return popupState{kind: popupSlash, token: value, items: items}
	}
	return popupState{}
}

// needsFileScan reports whether the input is typing a path and the file list
// is missing or older than fileListTTL, and no scan is running.
func (c *chatState) needsFileScan(value string, now time.Time) bool {
	return strings.HasPrefix(activeToken(value), "@") && !c.filesBusy &&
		(c.filesAt.IsZero() || now.Sub(c.filesAt) > fileListTTL)
}

// completeToken returns value with the popup's token replaced by item's insert text.
func completeToken(value string, ps popupState, item popupItem) string {
	return strings.TrimSuffix(value, ps.token) + item.insert
}

// walkFiles lists regular files under root as slash-separated paths relative
// to root, at most limit of them. Directories and files are kept only when
// attachAllowed accepts their relative path, so every listed file passes
// resolveAttach. It also skips node_modules, symlinks, and paths with spaces or
// control characters (the popup cannot insert those as one token).
func walkFiles(root string, limit int) (files []string, truncated bool) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if d.Name() == "node_modules" || !attachAllowed(rel) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !attachAllowed(rel) {
			return nil
		}
		if strings.IndexFunc(rel, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return nil
		}
		if len(files) >= limit {
			truncated = true
			return fs.SkipAll
		}
		files = append(files, rel)
		return nil
	})
	return files, truncated
}

// fileListMsg is the result of a walk of the pane's working directory.
type fileListMsg struct {
	pane, sess int
	files      []string
	truncated  bool
}

// fileListCmd walks dir, the pane's working directory, in the background.
func fileListCmd(pane, sess int, dir string) tea.Cmd {
	return func() tea.Msg {
		if dir == "" {
			return fileListMsg{pane: pane, sess: sess}
		}
		files, trunc := walkFiles(dir, fileListCap)
		return fileListMsg{pane: pane, sess: sess, files: files, truncated: trunc}
	}
}
