package agentconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

// Size caps for a skill tree. A file over maxSkillFileBytes, or a tree over
// maxSkillTreeBytes, skips the whole skill with a warning: a partial copy would
// never match the canonical skill.
const (
	maxSkillFileBytes = 1 << 20
	maxSkillTreeBytes = 10 << 20
	skillMarkerName   = ".bearcub-managed"
)

// errSecretSkill is readSkillTree's refusal when SKILL.md itself holds
// secret-shaped content. The whole skill is then skipped.
var errSecretSkill = errors.New("secret-shaped content")

// scanSkills finds SKILL.md files under root, descending while levels > 1.
// Directories that SkipSkillDir names (hidden, __pycache__, node_modules) are
// skipped here and inside each skill tree alike.
func (i *Importer) scanSkills(s *Snapshot, root string, levels int) {
	entries, err := i.ReadDir(root)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.warnf(WarnRead, "", "%s: skills dir not read: %v", root, err)
		}
		return
	}
	for _, e := range entries {
		name := e.Name()
		if SkipSkillDir(name) || (!e.IsDir() && e.Type()&fs.ModeSymlink == 0) {
			continue
		}
		if e.Type()&fs.ModeSymlink != 0 {
			// A symlinked skill directory may point anywhere, even at a
			// credentials folder. It is reported and not followed.
			p := filepath.Join(root, name)
			s.add(i.symlinkWarning(p, name,
				fmt.Sprintf("%s: skill dir is a symlink, skipped", p),
				fmt.Sprintf("%s: skill dir is a dangling symlink (target missing), skipped", p)))
			continue
		}
		dir := filepath.Join(root, name)
		skillPath := filepath.Join(dir, "SKILL.md")
		// The entry type comes from ReadDir, which does not follow links, so
		// a SKILL.md symlink is seen as one before anything is read through it.
		typ, err := i.skillMDType(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			s.warnf(WarnRead, name, "%s: not read: %v", skillPath, err)
		case typ&fs.ModeSymlink != 0:
			s.warnf(WarnSymlink, name, "%s: SKILL.md is a symlink, skipped", dir)
		case !typ.IsRegular():
			s.warnf(WarnNotRegular, name, "%s: SKILL.md is not a regular file, skipped", dir)
		default:
			data, err := i.readFile(skillPath)
			if errors.Is(err, ErrTooLarge) {
				s.warnf(WarnTooLarge, name, "%s: skill skipped: SKILL.md is larger than %d bytes", dir, maxFileBytes)
				break
			}
			if err != nil {
				s.warnf(WarnRead, name, "%s: not read: %v", skillPath, err)
				break
			}
			// Levels below dir that scanSkills will still visit: a nested
			// SKILL.md within that depth is its own skill.
			i.addSkill(s, dir, skillPath, data, levels-1)
		}
		// A category can hold a SKILL.md and still contain skills, so always
		// descend while depth remains. Symlink loops end at the depth limit.
		if levels > 1 {
			i.scanSkills(s, dir, levels-1)
		}
	}
}

func (i *Importer) addSkill(s *Snapshot, dir, skillPath string, data []byte, nested int) {
	files, warns, err := i.readSkillTree(dir, nested)
	for _, w := range warns {
		w.Agent = s.Agent
		w.Message = dir + ": " + w.Message
		s.Warnings = append(s.Warnings, w)
	}
	if errors.Is(err, errSecretSkill) {
		s.warnf(WarnDenylisted, filepath.Base(dir), "%s: skill skipped: SKILL.md has secret-shaped content", dir)
		return
	}
	if err != nil {
		kind := WarnRead
		var capErr capError
		if errors.As(err, &capErr) {
			kind = WarnTooLarge
		}
		s.warnf(kind, filepath.Base(dir), "%s: skill skipped: %v", dir, err)
		return
	}
	files[FileSkillName] = data
	dirName := filepath.Base(dir)
	name, desc := parseFrontmatter(string(data))
	if name == "" {
		name = dirName
	}
	s.Skills = append(s.Skills, Skill{Name: name, Path: skillPath, Description: desc,
		Content: string(data), Files: files})
}

// FileSkillName is the skill entry file, SKILL.md.
const FileSkillName = "SKILL.md"

// skillMDType is the entry type of SKILL.md inside dir, as ReadDir reports it
// (no link is followed). A missing entry is fs.ErrNotExist.
func (i *Importer) skillMDType(dir string) (fs.FileMode, error) {
	entries, err := i.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		if e.Name() == FileSkillName {
			return e.Type(), nil
		}
	}
	return 0, fs.ErrNotExist
}

// binaryExts are extensions of blobs. A file with one of them is checked by its
// bytes, not as text, but only when its bytes really are that kind of blob (see
// binaryMagics). Every other file is scanned as text, including one with NUL
// bytes, so a binary extension alone exempts nothing.
var binaryExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true,
	".pdf": true, ".zip": true, ".gz": true, ".tar": true,
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true,
	".wasm": true, ".so": true, ".dylib": true, ".exe": true,
}

// binaryMagics are leading bytes of the formats behind binaryExts. RIFF is
// checked together with WEBP in magicMatch.
var binaryMagics = []string{
	"\x89PNG", "\xff\xd8\xff", "GIF8", "%PDF", "PK\x03\x04", "\x1f\x8b",
	"\x7fELF", "\xfe\xed\xfa\xce", "\xfe\xed\xfa\xcf", "\xce\xfa\xed\xfe", "\xcf\xfa\xed\xfe",
	"\xca\xfe\xba\xbe", "MZ", "\x00asm", "wOFF", "wOF2", "\x00\x01\x00\x00", "OTTO", "\x00\x00\x01\x00",
}

// magicMatch reports whether data starts with the magic of a binary format.
func magicMatch(data []byte) bool {
	for _, m := range binaryMagics {
		if bytes.HasPrefix(data, []byte(m)) {
			return true
		}
	}
	return len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP"
}

// minBlobRun is the shortest printable run of a binary blob that is checked.
const minBlobRun = 20

// blobSecret checks a binary blob the way strings(1) would read it: each run of
// at least minBlobRun printable ASCII bytes is checked for a PEM private key
// block or a secret-shaped token. A secret that is split by a non-printable byte
// is not seen; the text check does not apply to blobs.
func blobSecret(data []byte) bool {
	// A PEM block or service-account key spans the newlines between its runs,
	// so both are looked for on the whole blob first.
	if pemKeyFound(string(data)) || serviceAccountKey.MatchString(string(data)) {
		return true
	}
	start := -1
	check := func(run []byte) bool {
		s := string(run)
		return secretText(s)
	}
	for i := 0; i <= len(data); i++ {
		isPrint := i < len(data) && data[i] >= 0x20 && data[i] <= 0x7e
		switch {
		case isPrint && start < 0:
			start = i
		case !isPrint && start >= 0:
			if i-start >= minBlobRun && check(data[start:i]) {
				return true
			}
			start = -1
		}
	}
	return false
}

// secretIn reports whether a skill file's content holds a secret. A file with a
// binary extension whose bytes start with a binary magic is checked with
// blobSecret. Any other file is checked as text, with its NUL bytes removed.
func secretIn(name string, data []byte) bool {
	if binaryExts[strings.ToLower(filepath.Ext(name))] && magicMatch(data) {
		return blobSecret(data)
	}
	return secretText(string(printable(data)))
}

// printable returns data without its NUL bytes, so a secret next to a NUL
// byte is still seen by the content check.
func printable(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte{0}, nil)
}

// capError is a size cap being exceeded. It is a distinct type so the
// warning can be classed as too-large.
type capError struct{ msg string }

func (e capError) Error() string { return e.msg }

// symlinkWarning reports a symlink that is not followed. p is its path and
// subject the entry name for summaries. When Stat is set, a dangling link
// (Lstat ok, target missing) gets the dangling message; a live one, or one
// whose state is unknown, gets live.
func (i *Importer) symlinkWarning(p, subject, live, dangling string) Warning {
	w := Warning{Kind: WarnSymlink, Subject: subject, Message: live}
	if i.Stat == nil {
		return w
	}
	switch _, err := i.Stat(p); {
	case err == nil:
		w.Variant = "live"
	case errors.Is(err, fs.ErrNotExist):
		w.Variant = "dangling"
		w.Message = dangling
	}
	return w
}

// readSkillTree copies every regular file under dir, recursively. Symlinks,
// denylisted names, text files with secret-shaped content and the bearcub marker
// are skipped with a warning. Hidden directories and __pycache__ and
// node_modules are skipped silently (SkipSkillDir). An SKILL.md with secret-
// shaped content makes the whole tree an errSecretSkill. The
// returned warnings are relative to dir. An error means the skill must not be
// imported.
//
// A subdirectory that holds its own SKILL.md is a separate skill, imported by
// scanSkills, so it is not copied into dir. That only applies within nested
// levels: a subdirectory deeper than the scanner reaches (Claude and Codex scan
// one level) is not a skill there and stays part of dir.
func (i *Importer) readSkillTree(dir string, nested int) (map[string][]byte, []Warning, error) {
	files := map[string][]byte{}
	var warns []Warning
	skill := filepath.Base(dir)
	total := 0
	add := func(kind, relp, msg string) {
		warns = append(warns, Warning{Kind: kind, Subject: skill + "/" + relp, Message: msg})
	}
	skillRefused := false
	var walk func(abs, rel string) error
	walk = func(abs, rel string) error {
		entries, err := i.ReadDir(abs)
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			relp := name
			if rel != "" {
				relp = rel + "/" + name
			}
			p := filepath.Join(abs, name)
			switch {
			case e.Type()&fs.ModeSymlink != 0:
				w := i.symlinkWarning(p, skill+"/"+relp,
					fmt.Sprintf("skill file %s skipped: symlink", relp),
					fmt.Sprintf("skill file %s skipped: dangling symlink (target missing)", relp))
				warns = append(warns, w)
			case e.IsDir():
				if SkipSkillDir(name) {
					continue
				}
				if depth := strings.Count(relp, "/") + 1; depth <= nested && i.hasSkillFile(p) {
					continue
				}
				if err := walk(p, relp); err != nil {
					return err
				}
			case e.Type().IsRegular():
				if relp == skillMarkerName {
					add(WarnReserved, relp, fmt.Sprintf("skill file %s skipped: reserved name", relp))
					continue
				}
				// Name tiers decide before any read: a hard hit is never
				// opened, and a soft hit needs a documentation extension.
				tier := skillNameTier(relp)
				if tier == tierHard || (tier == tierSoft && !skillDocExt(name)) {
					add(WarnDenylisted, relp, fmt.Sprintf("skill file %s skipped: denylisted name", relp))
					continue
				}
				// Not readFile: its strict name check would refuse the soft
				// docs that skillNameTier has just allowed. readChecked still
				// applies the type and size checks.
				data, err := i.readChecked(p, false, false)
				if errors.Is(err, ErrTooLarge) {
					return capError{fmt.Sprintf("file %s is larger than %d bytes", relp, maxSkillFileBytes)}
				}
				if err != nil {
					add(WarnRead, relp, fmt.Sprintf("skill file %s not read: %v", relp, err))
					continue
				}
				if len(data) > maxSkillFileBytes {
					return capError{fmt.Sprintf("file %s is larger than %d bytes", relp, maxSkillFileBytes)}
				}
				// Every file is checked. A NUL byte cannot hide a secret in
				// SKILL.md or any other text file; a binary-extension file is
				// checked by its bytes only when they are really that format.
				if secretIn(name, data) {
					add(WarnDenylisted, relp, fmt.Sprintf("skill file %s skipped: secret-shaped content", relp))
					if relp == FileSkillName {
						skillRefused = true
					}
					continue
				}
				total += len(data)
				if total > maxSkillTreeBytes {
					return capError{fmt.Sprintf("skill is larger than %d bytes", maxSkillTreeBytes)}
				}
				files[relp] = data
			default:
				add(WarnNotRegular, relp, fmt.Sprintf("skill file %s skipped: not a regular file", relp))
			}
		}
		return nil
	}
	if err := walk(dir, ""); err != nil {
		return nil, warns, err
	}
	if skillRefused {
		return nil, warns, errSecretSkill
	}
	return files, warns, nil
}

// hasSkillFile reports whether dir holds a SKILL.md. Any error except absence
// counts as present, so a nested skill that cannot be read is still kept out
// of its parent and reported by scanSkills.
func (i *Importer) hasSkillFile(dir string) bool {
	_, err := i.readFile(filepath.Join(dir, "SKILL.md"))
	return !errors.Is(err, fs.ErrNotExist)
}

// SkipSkillDir reports directories that are never part of a skill's content:
// hidden directories, __pycache__ and node_modules. The importer skips them
// and configwrite ignores them on the target side when comparing a skill.
func SkipSkillDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "__pycache__" || name == "node_modules"
}

// SkipSkillPath reports whether a slash path relative to a skill directory
// lies inside a directory SkipSkillDir skips. The file name itself is not
// checked, only the directories above it.
func SkipSkillPath(rel string) bool {
	parts := strings.Split(rel, "/")
	for _, d := range parts[:len(parts)-1] {
		if SkipSkillDir(d) {
			return true
		}
	}
	return false
}

// parseFrontmatter reads only the top-level name and description keys from a
// YAML frontmatter block. It is a line parser, not a YAML parser: it handles
// plain, quoted and folded (>, |) single values, and nothing else.
func parseFrontmatter(src string) (name, description string) {
	lines := strings.Split(strings.TrimPrefix(src, "\uFEFF"), "\n")
	if len(lines) == 0 || strings.TrimRight(lines[0], " \t\r") != "---" {
		return "", ""
	}
	for n := 1; n < len(lines); n++ {
		line := strings.TrimRight(lines[n], "\r")
		if strings.TrimSpace(line) == "---" {
			break
		}
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '#' {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "name":
			name = unquote(v)
		case "description":
			if v == ">" || v == "|" || v == ">-" || v == "|-" {
				var parts []string
				for n+1 < len(lines) && (strings.HasPrefix(lines[n+1], " ") || strings.HasPrefix(lines[n+1], "\t")) {
					n++
					parts = append(parts, strings.TrimSpace(lines[n]))
				}
				v = strings.Join(parts, " ")
			}
			description = unquote(v)
		}
	}
	return name, description
}

func unquote(v string) string {
	if len(v) >= 2 {
		switch {
		case v[0] == '"' && v[len(v)-1] == '"':
			return v[1 : len(v)-1]
		case v[0] == '\'' && v[len(v)-1] == '\'':
			return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
		}
	}
	return v
}
