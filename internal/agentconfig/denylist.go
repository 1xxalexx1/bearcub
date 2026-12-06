package agentconfig

import (
	"errors"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrDenied is returned instead of reading a file whose name looks like
// credentials, auth state, or a secret.
var ErrDenied = errors.New("agentconfig: file name is on the credential denylist")

// denyPatterns are matched against the lowercased base name only. They are
// deliberately broad: a false positive just skips a file.
var denyPatterns = []string{
	".env*",
	"*auth*",
	"*credential*",
	"*token*",
	"*oauth*",
	"*secret*",
	"*session*",
	".claude.json",
	"*.key",
	"*.pem",
	"api_key*",
	"apikey*",
	"*.npmrc",
	".netrc",
	".pgpass",
	"keys.json",
	"*keychain*",
	"id_rsa*",
	"id_ed25519*",
	"hosts.yml",
	"*kubeconfig*",
	".pypirc",
	".git-credentials",
}

// Denied reports whether name must never be read or written.
func Denied(name string) bool { return denied(name) }

// denied reports whether name must never be read.
func denied(name string) bool {
	base := strings.ToLower(filepath.Base(name))
	for _, p := range denyPatterns {
		if ok, _ := path.Match(p, base); ok {
			return true
		}
	}
	return false
}

// deniedDirs are path elements (lowercased) whose whole subtree DeniedPath
// refuses: credential stores and VCS metadata.
var deniedDirs = []string{".aws", ".ssh", ".gnupg", ".docker", ".kube", ".git"}

// DeniedPath reports whether the slash-separated relative path rel runs through
// a credential directory (deniedDirs, or .config/gh). It is for paths, where
// denied is for single names, and it is not used by the agent importer, whose
// config directories are never in this list.
func DeniedPath(rel string) bool {
	elems := strings.Split(strings.ToLower(filepath.ToSlash(rel)), "/")
	for i, e := range elems {
		for _, d := range deniedDirs {
			if e == d {
				return true
			}
		}
		if e == ".config" && i+1 < len(elems) && elems[i+1] == "gh" {
			return true
		}
	}
	return false
}

// Skill trees use a two-tier rule instead of denyPatterns, so ordinary docs
// such as email-auth-checklist.md can be imported (see skillNameTier).

// skillHardPatterns are exact credential names and shapes. A match is refused
// without the file being opened, whatever its content. They are matched
// against the lowercased base name, except that DeniedPath covers directories.
var skillHardPatterns = []string{
	"auth.json",
	"credentials",
	"credentials.json",
	".credentials.json",
	".env",
	".env.*",
	"*.pem",
	"*.key",
	"*.p12",
	"*.pfx",
	"id_rsa*",
	"id_ed25519*",
	"id_ecdsa*",
	"*.kdbx",
	"hosts.yml",
	".netrc",
	".npmrc",
	".pypirc",
	".git-credentials",
	"*kubeconfig*",
	"token",
	"token.json",
	"*.token",
	"oauth*.json",
	"session*.json",
	"cookies*",
	// Exact names the agent-level denylist already refused.
	".claude.json",
	".pgpass",
	"keys.json",
	"api_key*",
	"apikey*",
	"*keychain*",
	// Env files, Terraform state and variables, cloud service-account keys
	// and Java or Android keystores.
	"*.env",
	"*.env.*",
	".envrc",
	"*.tfvars",
	"*.tfstate",
	"service-account*.json",
	"*-sa.json",
	"*.keystore",
	"*.jks",
}

// skillSoftWords are substrings of a base name that make it suspect. A soft hit
// is allowed only for a documentation text file whose content passes
// skillContentSecret; any other extension with a soft name is refused.
var skillSoftWords = []string{"auth", "credential", "token", "secret", "password", "oauth", "session"}

// skillDocExts are the extensions a soft-named file may have (lowercased).
var skillDocExts = map[string]bool{".md": true, ".markdown": true, ".txt": true, ".rst": true, ".adoc": true}

// envAssignRe matches an env-file or shell line that assigns a credential-
// named variable. Group 1 is the value as written (quotes included).
var envAssignRe = regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?[A-Z][A-Z0-9_]*(?:KEY|TOKEN|SECRET|PASSWORD|PASS|PWD|CREDENTIALS?)[ \t]*=[ \t]*(\S*)`)

// envPlaceholderMarks are substrings that make an env value a placeholder or
// a reference rather than a secret.
var envPlaceholderMarks = []string{"***", "...", "\u2026", "changeme", "example", "placeholder", "redacted", "your", "xxxx", "dummy"}

// realEnvSecret reports whether an env-style value looks like a real secret:
// at least 16 characters, no shell reference or template marker ($, <, >, {,
// }, backtick), no placeholder word, and at least two of lower case, upper
// case and digits. Empty quotes and names such as GITHUB_TOKEN= are not
// secrets.
func realEnvSecret(raw string) bool {
	v := strings.Trim(raw, `"'`)
	if len(v) < 16 || strings.ContainsAny(v, "$<>{}`") {
		return false
	}
	lower := strings.ToLower(v)
	for _, m := range envPlaceholderMarks {
		if strings.Contains(lower, m) {
			return false
		}
	}
	var lo, up, dg bool
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z':
			lo = true
		case r >= 'A' && r <= 'Z':
			up = true
		case r >= '0' && r <= '9':
			dg = true
		}
	}
	n := 0
	for _, b := range []bool{lo, up, dg} {
		if b {
			n++
		}
	}
	return n >= 2
}

// hasEnvSecret reports whether data holds an env-style assignment of a real-
// looking secret value (see realEnvSecret).
func hasEnvSecret(s string) bool {
	for _, m := range envAssignRe.FindAllStringSubmatch(s, -1) {
		if realEnvSecret(m[1]) {
			return true
		}
	}
	return false
}

// denyTier is how a skill-tree file name is judged before it is read.
type denyTier int

const (
	tierAllowed denyTier = iota // no credential-looking name
	tierSoft                    // name contains a suspect word: a doc may pass after a content check
	tierHard                    // never opened
)

// skillNameTier judges a slash-separated path relative to a skill directory.
// The result is a heuristic: a credential with an ordinary name and a text
// extension is not caught by the name, only by skillContentSecret.
func skillNameTier(relp string) denyTier {
	if DeniedPath(relp) {
		return tierHard
	}
	base := strings.ToLower(path.Base(filepath.ToSlash(relp)))
	for _, p := range skillHardPatterns {
		if ok, _ := path.Match(p, base); ok {
			return tierHard
		}
	}
	for _, w := range skillSoftWords {
		if strings.Contains(base, w) {
			return tierSoft
		}
	}
	return tierAllowed
}

// skillDocExt reports whether name has a documentation text extension.
func skillDocExt(name string) bool {
	return skillDocExts[strings.ToLower(filepath.Ext(name))]
}
