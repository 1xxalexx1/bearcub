// Package workspace saves and restores the tab and pane layout of one working
// directory. A workspace file holds tab names, split trees (direction and
// ratio) and, per pane, what was launched: a picker, a PTY agent or a chat
// agent. It never holds agent output, prompts, environment or secrets.
//
// Files live in $XDG_CONFIG_HOME/bearcub/workspaces, named after the first 16
// hex digits of the SHA-256 of the absolute working directory. Each file has a
// `path` field so a hash collision cannot restore the wrong layout.
package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"unicode/utf8"

	tomledit "github.com/npikall/toml-edit"

	"github.com/1xxalexx1/bearcub/internal/canon"
	"github.com/1xxalexx1/bearcub/internal/safefile"
)

// Leaf kinds. A leaf is a pane; a split is a node with Split set.
const (
	KindPicker = "picker"
	KindPTY    = "pty"
	KindChat   = "chat"

	// TransportStream marks a chat leaf that runs claude in stream-json mode
	// instead of ACP. Absent means ACP.
	TransportStream = "stream-json"
)

// Split directions.
const (
	SplitVertical   = "vertical"
	SplitHorizontal = "horizontal"
)

// Limits that keep a hand-edited file from making bearcub build something huge.
// maxTabs and maxNodes apply to workspace (autosave) files and are not lowered
// for them. A named layout file has its own, smaller limits (layoutTabs and
// layoutLeaves), since a layout can be opened on top of an existing session.
const (
	maxTabs  = 32
	maxNodes = 128

	// layoutTabs is the most tabs a layout file may hold.
	layoutTabs = 16
	// layoutLeaves is the most panes (leaves) a layout file may hold, all tabs together.
	layoutLeaves = 32

	// MaxTabName is the longest tab name kept from a file; a longer one is cut.
	MaxTabName = 32

	// MaxFileSize is the largest workspace or layout file that is read.
	MaxFileSize = safefile.MaxSize
)

// ErrInvalid means a workspace file exists but cannot be used.
var ErrInvalid = errors.New("workspace: invalid file")

// ErrMismatch means a workspace file belongs to another directory.
var ErrMismatch = errors.New("workspace: file is for another directory")

var agentRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// presetRe matches a preset name as presets.Validate accepts it.
var presetRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// presetNameOK reports whether s is a usable preset name in a workspace file.
func presetNameOK(s string) bool { return presetRe.MatchString(s) }

// Workspace is the saved layout of one directory.
type Workspace struct {
	Path   string // absolute working directory
	Active int    // index of the tab shown at start
	Tabs   []Tab
}

// Tab is one tab: its name ("" means the default name), its working directory
// (absolute; "" means the directory bearcub started in) and its split tree.
type Tab struct {
	Name string
	Dir  string
	Root *Node
}

// Node is a split (Split set, First and Second set) or a leaf (Kind set, and
// Agent for pty and chat leaves).
type Node struct {
	Split         string
	Ratio         float64
	First, Second *Node
	Kind          string
	Agent         string
	// AutoResume is the pane's auto-resume flag. Only pty and chat leaves keep it.
	AutoResume bool
	// Billing is the pane's billing mark (billing text was seen in the pane). It
	// is written only when true, and only for pty leaves. A restored pane keeps
	// the mark until the user types into it.
	Billing bool
	// Transport is "" (ACP for chat leaves) or TransportStream. Chat leaves only.
	Transport string
	// Preset is the name of the API-key preset a pty leaf was launched with.
	// Only the name is saved: the key is resolved again on restore. Pty leaves only.
	Preset string
	// Custom is true when the leaf ran a custom [[agent]] entry rather than the
	// built-in of the same name. It is written only when true, so a file without
	// it loads as built-in (and, for a name only a custom entry has, as custom).
	// Pty and chat leaves only.
	Custom bool
}

// IsLeaf reports whether n is a pane rather than a split.
func (n *Node) IsLeaf() bool { return n.Split == "" }

// FileName is the file name for the workspace of cwd (an absolute path).
func FileName(cwd string) string {
	sum := sha256.Sum256([]byte(cwd))
	return hex.EncodeToString(sum[:])[:16] + ".toml"
}

// ConfigDir is $XDG_CONFIG_HOME/bearcub, or ~/.config/bearcub when XDG_CONFIG_HOME
// is unset or not absolute. It reads the environment on every call.
func ConfigDir() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.New("workspace: cannot find home directory")
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "bearcub"), nil
}

// DefaultPath returns the workspace file for cwd under ConfigDir/workspaces.
func DefaultPath(cwd string) (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "workspaces", FileName(cwd)), nil
}

// Save writes ws to file, creating its directory. The write is atomic: a temp
// file is renamed over the old one.
func Save(file string, ws Workspace) error {
	if !filepath.IsAbs(file) {
		return fmt.Errorf("workspace: file %q is not an absolute path", file)
	}
	if !filepath.IsAbs(ws.Path) {
		return fmt.Errorf("workspace: path %q is not absolute", ws.Path)
	}
	data, err := Encode(ws)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return canon.WriteFileAtomic(file, data, 0o600)
}

// Load reads the workspace file for cwd. A missing file is not an error: it
// returns nil. A file for another directory or a malformed one is an error,
// and the caller starts fresh. A file over MaxFileSize is an error.
func Load(file, cwd string) (*Workspace, error) {
	data, err := ReadLimited(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return Decode(data, cwd)
}

// ReadLimited reads file through safefile.ReadFile. A symlink is followed; the
// target is refused if it is not a regular file or is over MaxFileSize (1 MiB),
// and the error names the file. A
// missing file returns an error wrapping fs.ErrNotExist.
func ReadLimited(file string) ([]byte, error) {
	return safefile.ReadFile(file)
}

// Encode returns ws as TOML. Nodes are written in pre-order, each under
// [tabs.<t>.nodes.<n>], and the tree refers to them by index.
func Encode(ws Workspace) ([]byte, error) {
	doc, err := tomledit.Parse("")
	if err != nil {
		return nil, err
	}
	if err := doc.Insert([]string{"path"}, ws.Path); err != nil {
		return nil, err
	}
	if err := doc.Insert([]string{"active"}, int64(ws.Active)); err != nil {
		return nil, err
	}
	if err := encodeTabs(doc, ws.Tabs, false); err != nil {
		return nil, err
	}
	return []byte(doc.String()), nil
}

// EncodeLayout returns tabs as a named layout (no path, no active tab). A tab
// directory must be relative to the directory the layout is opened in, and
// inside it; "" means that directory itself.
func EncodeLayout(tabs []Tab) ([]byte, error) {
	if len(tabs) == 0 {
		return nil, fmt.Errorf("%w: no tabs", ErrInvalid)
	}
	doc, err := tomledit.Parse("")
	if err != nil {
		return nil, err
	}
	if err := encodeTabs(doc, tabs, true); err != nil {
		return nil, err
	}
	return []byte(doc.String()), nil
}

// encodeTabs writes the tabs into doc. rel selects relative (layout) directories.
func encodeTabs(doc *tomledit.Document, tabs []Tab, rel bool) error {
	for ti, t := range tabs {
		if t.Root == nil {
			return fmt.Errorf("workspace: tab %d has no layout", ti)
		}
		base := key("tabs", ti)
		if err := doc.Insert(key(base, "name"), t.Name); err != nil {
			return err
		}
		if t.Dir != "" {
			if rel && !filepath.IsLocal(t.Dir) {
				return fmt.Errorf("workspace: tab %d directory %q is not inside the layout directory", ti, t.Dir)
			}
			if !rel && !filepath.IsAbs(t.Dir) {
				return fmt.Errorf("workspace: tab %d directory %q is not absolute", ti, t.Dir)
			}
			if err := doc.Insert(key(base, "dir"), t.Dir); err != nil {
				return err
			}
		}
		var order []*Node
		index := map[*Node]int{}
		preorder(t.Root, func(n *Node) {
			index[n] = len(order)
			order = append(order, n)
		})
		if err := doc.Insert(key(base, "root"), int64(index[t.Root])); err != nil {
			return err
		}
		for _, n := range order {
			nb := key(base, "nodes", index[n])
			if n.IsLeaf() {
				if err := doc.Insert(key(nb, "kind"), n.Kind); err != nil {
					return err
				}
				if n.Agent != "" {
					if err := doc.Insert(key(nb, "agent"), n.Agent); err != nil {
						return err
					}
				}
				if n.AutoResume {
					if err := doc.Insert(key(nb, "auto_resume"), true); err != nil {
						return err
					}
				}
				if n.Billing && n.Kind == KindPTY {
					if err := doc.Insert(key(nb, "billing_seen"), true); err != nil {
						return err
					}
				}
				if n.Transport != "" {
					if err := doc.Insert(key(nb, "transport"), n.Transport); err != nil {
						return err
					}
				}
				if n.Preset != "" {
					if err := doc.Insert(key(nb, "preset"), n.Preset); err != nil {
						return err
					}
				}
				if n.Custom {
					if err := doc.Insert(key(nb, "custom"), true); err != nil {
						return err
					}
				}
				continue
			}
			if err := doc.Insert(key(nb, "split"), n.Split); err != nil {
				return err
			}
			if err := doc.Insert(key(nb, "ratio"), n.Ratio); err != nil {
				return err
			}
			if err := doc.Insert(key(nb, "first"), int64(index[n.First])); err != nil {
				return err
			}
			if err := doc.Insert(key(nb, "second"), int64(index[n.Second])); err != nil {
				return err
			}
		}
	}
	return nil
}

// Decode parses data and checks it against cwd and the format's limits.
func Decode(data []byte, cwd string) (*Workspace, error) {
	doc, err := tomledit.Parse(string(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalid, quoteErr(err))
	}
	p, err := doc.GetString("path")
	if err != nil {
		return nil, fmt.Errorf("%w: path: %s", ErrInvalid, quoteErr(err))
	}
	if p != cwd {
		return nil, ErrMismatch
	}
	ws := &Workspace{Path: p}
	if active, err := doc.GetInt("active"); err == nil {
		ws.Active = int(active)
	}
	ws.Tabs, err = decodeTabs(doc, false)
	if err != nil {
		return nil, err
	}
	if ws.Active < 0 || ws.Active >= len(ws.Tabs) {
		ws.Active = 0
	}
	return ws, nil
}

// DecodeLayout parses a named layout file. Tab directories are relative and
// must stay inside the directory the layout is opened in.
func DecodeLayout(data []byte) ([]Tab, error) {
	doc, err := tomledit.Parse(string(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalid, quoteErr(err))
	}
	tabs, err := decodeTabs(doc, true)
	if err != nil {
		return nil, err
	}
	if len(tabs) > layoutTabs {
		return nil, fmt.Errorf("%w: a layout has more than %d tabs", ErrInvalid, layoutTabs)
	}
	if n := Leaves(tabs); n > layoutLeaves {
		return nil, fmt.Errorf("%w: a layout has more than %d panes in all", ErrInvalid, layoutLeaves)
	}
	return tabs, nil
}

// Leaves is the number of panes (leaves) in tabs, all tabs together.
func Leaves(tabs []Tab) int {
	n := 0
	for _, t := range tabs {
		if t.Root != nil {
			n += leaves(t.Root)
		}
	}
	return n
}

func leaves(n *Node) int {
	if n.IsLeaf() {
		return 1
	}
	return leaves(n.First) + leaves(n.Second)
}

// decodeTabs reads the tabs of doc. rel selects relative (layout) directories.
func decodeTabs(doc *tomledit.Document, rel bool) ([]Tab, error) {
	var tabs []Tab
	for ti := 0; ; ti++ {
		if _, ok := doc.Get("tabs", strconv.Itoa(ti)); !ok {
			break
		}
		if ti >= maxTabs {
			return nil, fmt.Errorf("%w: more than %d tabs", ErrInvalid, maxTabs)
		}
		name, _ := doc.GetString("tabs", strconv.Itoa(ti), "name")
		name = truncateRunes(name, MaxTabName)
		dir, _ := doc.GetString("tabs", strconv.Itoa(ti), "dir")
		if rel && dir != "" && !filepath.IsLocal(dir) {
			return nil, fmt.Errorf("%w: tab %d directory is outside the layout directory", ErrInvalid, ti)
		}
		if !rel && dir != "" && !filepath.IsAbs(dir) {
			return nil, fmt.Errorf("%w: tab %d directory is not absolute", ErrInvalid, ti)
		}
		rootIdx, err := doc.GetInt("tabs", strconv.Itoa(ti), "root")
		if err != nil {
			return nil, fmt.Errorf("%w: tab %d root: %s", ErrInvalid, ti, quoteErr(err))
		}
		d := &decoder{doc: doc, tab: ti, seen: map[int64]bool{}}
		root, err := d.node(rootIdx, 0)
		if err != nil {
			return nil, err
		}
		tabs = append(tabs, Tab{Name: name, Dir: dir, Root: root})
	}
	if len(tabs) == 0 {
		return nil, fmt.Errorf("%w: no tabs", ErrInvalid)
	}
	return tabs, nil
}

// truncateRunes returns s cut to at most n runes. It never splits a rune.
func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// quoteErr is the text of err as a quoted Go string. Library errors can echo
// bytes of the file, so they are quoted like any other file value.
func quoteErr(err error) string { return strconv.Quote(err.Error()) }

// fileValue is a value read from a file, quoted for an error message. A value
// of another type than a string is shown by its type only.
func fileValue(v any) string {
	if s, ok := v.(string); ok {
		return strconv.Quote(s)
	}
	return fmt.Sprintf("(%T)", v)
}

// decoder reads the nodes of one tab. seen stops a cycle and counts nodes.
type decoder struct {
	doc  *tomledit.Document
	tab  int
	seen map[int64]bool
}

const maxDepth = 64

func (d *decoder) node(idx int64, depth int) (*Node, error) {
	if depth > maxDepth || len(d.seen) >= maxNodes {
		return nil, fmt.Errorf("%w: layout too deep or too large", ErrInvalid)
	}
	if d.seen[idx] {
		return nil, fmt.Errorf("%w: node %d used twice", ErrInvalid, idx)
	}
	d.seen[idx] = true
	nb := key("tabs", d.tab, "nodes", idx)
	if split, ok := d.doc.Get(key(nb, "split")...); ok {
		s, isStr := split.(string)
		if !isStr || (s != SplitVertical && s != SplitHorizontal) {
			return nil, fmt.Errorf("%w: node %d split %s", ErrInvalid, idx, fileValue(split))
		}
		ratio, err := d.doc.GetFloat(key(nb, "ratio")...)
		// NaN fails both comparisons, so it is reset too; so are Inf and out-of-range values.
		if err != nil || !(ratio > 0 && ratio < 1) {
			ratio = 0.5
		}
		first, err := d.doc.GetInt(key(nb, "first")...)
		if err != nil {
			return nil, fmt.Errorf("%w: node %d first: %s", ErrInvalid, idx, quoteErr(err))
		}
		second, err := d.doc.GetInt(key(nb, "second")...)
		if err != nil {
			return nil, fmt.Errorf("%w: node %d second: %s", ErrInvalid, idx, quoteErr(err))
		}
		a, err := d.node(first, depth+1)
		if err != nil {
			return nil, err
		}
		b, err := d.node(second, depth+1)
		if err != nil {
			return nil, err
		}
		return &Node{Split: s, Ratio: ratio, First: a, Second: b}, nil
	}
	kind, err := d.doc.GetString(key(nb, "kind")...)
	if err != nil {
		return nil, fmt.Errorf("%w: node %d kind: %s", ErrInvalid, idx, quoteErr(err))
	}
	switch kind {
	case KindPicker:
		return &Node{Kind: KindPicker}, nil
	case KindPTY, KindChat:
		agent, err := d.doc.GetString(key(nb, "agent")...)
		if err != nil || !agentRe.MatchString(agent) {
			return nil, fmt.Errorf("%w: node %d has no valid agent name", ErrInvalid, idx)
		}
		ar, _ := d.doc.GetBool(key(nb, "auto_resume")...)
		bs, _ := d.doc.GetBool(key(nb, "billing_seen")...)
		tr, _ := d.doc.GetString(key(nb, "transport")...)
		if tr != "" && (kind != KindChat || tr != TransportStream) {
			return nil, fmt.Errorf("%w: node %d transport %q", ErrInvalid, idx, tr)
		}
		preset, _ := d.doc.GetString(key(nb, "preset")...)
		if preset != "" && (kind != KindPTY || !presetNameOK(preset)) {
			return nil, fmt.Errorf("%w: node %d has an invalid preset name", ErrInvalid, idx)
		}
		cu, _ := d.doc.GetBool(key(nb, "custom")...)
		return &Node{Kind: kind, Agent: agent, AutoResume: ar, Billing: bs && kind == KindPTY, Transport: tr, Preset: preset, Custom: cu}, nil
	}
	return nil, fmt.Errorf("%w: node %d kind %q", ErrInvalid, idx, kind)
}

// key joins path parts into a TOML key path. Parts are strings or integers.
func key(parts ...any) []string {
	var out []string
	for _, p := range parts {
		switch v := p.(type) {
		case string:
			out = append(out, v)
		case int:
			out = append(out, strconv.Itoa(v))
		case int64:
			out = append(out, strconv.FormatInt(v, 10))
		case []string:
			out = append(out, v...)
		default:
			panic(fmt.Sprintf("workspace: key part %T", p))
		}
	}
	return out
}

func preorder(n *Node, visit func(*Node)) {
	visit(n)
	if !n.IsLeaf() {
		preorder(n.First, visit)
		preorder(n.Second, visit)
	}
}
