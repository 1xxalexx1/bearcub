package agentconfig

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// This file holds the one secret detector. Plan (configwrite.Plan), Apply
// (configwrite.Apply), the importer (skill files and instructions) and canon
// save all ask SecretLine, so a text that passes one of them passes the
// others. The detector is precise: it accepts real key shapes and refuses
// documentation placeholders. It is not sanitize.Redact, which masks
// everything token-shaped for display.

// pemKeyBody matches a PEM private key header followed by a base64 body. The
// separator is whitespace, or the JSON escapes \n and \r that a key inside a
// JSON string carries. The body is the first run of base64 characters after
// the header, so a header with no body (a note that the key goes here) does
// not match.
var pemKeyBody = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----(?:\s|\\[nr])+([A-Za-z0-9+/=]+)`)

// serviceAccountKey matches a service-account key whose private_key value is a
// PEM block, in JSON or YAML. A private_key field with any other value (or no
// value, as in documentation) does not match.
var serviceAccountKey = regexp.MustCompile(`["']private_key["']\s*[:=]\s*["']\s*-----BEGIN`)

// minPEMBody is the shortest base64 body that counts as a key. A real key body
// is far longer; the bound keeps "MIIB" and similar stubs out.
const minPEMBody = 32

// pemKeyFound reports whether text holds a PEM private key with a real body:
// at least minPEMBody base64 characters, several distinct ones, so a body of
// one repeated character (a placeholder) does not count.
func pemKeyFound(text string) bool {
	for _, m := range pemKeyBody.FindAllStringSubmatch(text, -1) {
		body := m[1]
		if len(body) < minPEMBody {
			continue
		}
		seen := map[byte]bool{}
		for i := 0; i < len(body); i++ {
			seen[body[i]] = true
		}
		if len(seen) >= 4 {
			return true
		}
	}
	return false
}

// secretText reports whether one text (a line, or a whole file) holds a secret
// by the precise rules: a token shape that sanitize.SecretShaped accepts, a PEM
// private key with a real body, a service-account private_key PEM, or an
// env-style assignment of a real-looking credential value.
func secretText(s string) bool {
	return sanitize.SecretShaped(s) || pemKeyFound(s) || serviceAccountKey.MatchString(s) || hasEnvSecret(s)
}

// SecretLine reports whether a file's content holds a secret, by secretText,
// and if so the 1-based line where it starts. Binary blobs have no text line:
// they report line 0. The secret itself is never returned. A PEM block or a
// service-account key can span lines, so those are found on the whole text.
func SecretLine(name string, data []byte) (line int, found bool) {
	if !secretIn(name, data) {
		return 0, false
	}
	if binaryExts[strings.ToLower(filepath.Ext(name))] && magicMatch(data) {
		return 0, true
	}
	text := printable(data)
	lineNo := 1
	for _, l := range bytes.Split(text, []byte("\n")) {
		if secretText(string(l)) {
			return lineNo, true
		}
		lineNo++
	}
	if loc := serviceAccountKey.FindIndex(text); loc != nil {
		return 1 + bytes.Count(text[:loc[0]], []byte("\n")), true
	}
	if loc := pemKeyBody.FindIndex(text); loc != nil {
		return 1 + bytes.Count(text[:loc[0]], []byte("\n")), true
	}
	return 1, true
}
