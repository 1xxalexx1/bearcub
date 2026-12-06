package configwrite

import (
	"strings"
	"testing"
)

const redactSecret = "SUPERSECRET-VALUE-123"

func TestDiffMasksEnvAndSecretLines(t *testing.T) {
	old := []byte("model = \"x\"\n\n[mcp_servers.files]\ncommand = \"npx\"\nenv = { FS_ROOT = \"" + redactSecret + "\" }\n\n[mcp_servers.files.env]\nTOKEN_VALUE = \"" + redactSecret + "\"\n")
	c := Change{Kind: KindUpdate, Path: "/x/config.toml", Old: old, New: append(append([]byte(nil), old...), []byte("# note\n")...)}
	got := Diff(c)
	if strings.Contains(got, redactSecret) {
		t.Fatalf("diff still holds the value:\n%s", got)
	}
	if !strings.Contains(got, "TOKEN_VALUE = <redacted>") || !strings.Contains(got, "+# note") {
		t.Fatalf("unexpected redaction:\n%s", got)
	}
}

func TestDiffMasksInlineEnvInHunk(t *testing.T) {
	old := []byte("[mcp_servers.files]\ncommand = \"npx\"\nenv = { FS_ROOT = \"" + redactSecret + "\" }\n")
	c := Change{Kind: KindUpdate, Path: "/x/config.toml", Old: old, New: append(append([]byte(nil), old...), []byte("# note\n")...)}
	got := Diff(c)
	if strings.Contains(got, redactSecret) || !strings.Contains(got, "env = <redacted>") {
		t.Fatalf("inline env not masked:\n%s", got)
	}
}

// TestDiffMasksTokenShapeUnderInnocentKey: a token under a key that does not
// look secret is still masked by its shape.
func TestDiffMasksTokenShapeUnderInnocentKey(t *testing.T) {
	const tok = "sk-proj-FAKEFAKEFAKEFAKEFAKE1234"
	old := []byte("[agent]\ndescription = \"" + tok + "\"\n")
	c := Change{Kind: KindUpdate, Path: "/x/config.toml", Old: old, New: append(append([]byte(nil), old...), []byte("# note\n")...)}
	got := Diff(c)
	if strings.Contains(got, "FAKEFAKE") {
		t.Fatalf("diff leaks the token under a non-secret key:\n%s", got)
	}
	if !strings.Contains(got, "description = \"••••\"") || !strings.Contains(got, "+# note") {
		t.Fatalf("unexpected masking:\n%s", got)
	}
}
