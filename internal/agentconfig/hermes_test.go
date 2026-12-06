package agentconfig

import (
	"strings"
	"testing"
)

const hermesConfigPath = testHome + "/.hermes/config.yaml"

func TestHermesMCPStdioAndHTTP(t *testing.T) {
	cfg := `model: something
mcp_servers:
  local:
    command: npx
    args: ["-y", "pkg", "--token", "HERMES_ARG_SECRET", "--port=8080"]
    env:
      API_KEY: HERMES_ENV_SECRET_VALUE
      ZED_FLAG: HERMES_ENV_SECRET_TWO
    futurekey: ignored
  remote:
    transport: streamable-http
    url: "https://user:HERMES_URL_SECRET@example.com/mcp?token=HERMES_QUERY_SECRET#HERMES_FRAG_SECRET"
    headers:
      Authorization: Bearer HERMES_HDR_SECRET
`
	imp, _ := fakeImporter(map[string]string{hermesConfigPath: cfg})
	s := one(t, imp, "hermes")

	if len(s.MCP) != 2 {
		t.Fatalf("MCP = %+v, want 2 servers", s.MCP)
	}
	local, remote := s.MCP[0], s.MCP[1]
	if local.Name != "local" || local.Transport != "stdio" || local.Command != "npx" {
		t.Errorf("local = %+v", local)
	}
	if strings.Join(local.Args, "|") != "-y|pkg|--token|<redacted>|--port=8080" {
		t.Errorf("local args = %q", local.Args)
	}
	if strings.Join(local.EnvKeys, "|") != "API_KEY|ZED_FLAG" {
		t.Errorf("local env names = %q", local.EnvKeys)
	}
	if local.Source != hermesConfigPath {
		t.Errorf("local source = %q", local.Source)
	}
	if remote.Name != "remote" || remote.Transport != "http" || remote.URL != "https://example.com/mcp" {
		t.Errorf("remote = %+v", remote)
	}
	if len(remote.EnvKeys) != 0 || remote.Command != "" {
		t.Errorf("remote should have no command or env: %+v", remote)
	}
	if hasWarning(s, "hermes") || hasWarning(s, "MCP") {
		t.Errorf("unexpected warnings: %v", s.Warnings)
	}
	assertNoSecrets(t, s,
		"HERMES_ARG_SECRET", "HERMES_ENV_SECRET_VALUE", "HERMES_ENV_SECRET_TWO",
		"HERMES_URL_SECRET", "HERMES_QUERY_SECRET", "HERMES_FRAG_SECRET", "HERMES_HDR_SECRET")
}

func TestHermesMCPBadShapesWarnAndSkip(t *testing.T) {
	cfg := `mcp_servers:
  nocmd:
    env:
      K: v
  scalar: just-a-string
  ok:
    command: uvx
    args: [a, {nested: HERMES_NESTED_SECRET}]
`
	imp, _ := fakeImporter(map[string]string{hermesConfigPath: cfg})
	s := one(t, imp, "hermes")
	if len(s.MCP) != 1 || s.MCP[0].Name != "ok" || strings.Join(s.MCP[0].Args, "|") != "a" {
		t.Fatalf("MCP = %+v, want only ok with scalar args", s.MCP)
	}
	if !hasWarning(s, `"nocmd"`) || !hasWarning(s, "mcp_servers.scalar is not a mapping") {
		t.Errorf("warnings = %v", s.Warnings)
	}
	assertNoSecrets(t, s, "HERMES_NESTED_SECRET")
}

func TestHermesMCPMalformedYAMLWarnsWithoutContent(t *testing.T) {
	cfg := "mcp_servers:\n  x: [HERMES_MALFORMED_SECRET\n    command: {\n"
	imp, _ := fakeImporter(map[string]string{hermesConfigPath: cfg})
	s := one(t, imp, "hermes")
	if len(s.MCP) != 0 {
		t.Errorf("MCP = %+v, want none", s.MCP)
	}
	if !hasWarning(s, "malformed YAML") {
		t.Errorf("warnings = %v, want malformed YAML", s.Warnings)
	}
	assertNoSecrets(t, s, "HERMES_MALFORMED_SECRET")
}

func TestHermesMCPMissingSectionIsNothing(t *testing.T) {
	imp, _ := fakeImporter(map[string]string{hermesConfigPath: "model: x\nother: [1, 2]\n"})
	s := one(t, imp, "hermes")
	if len(s.MCP) != 0 || len(s.Warnings) != 0 {
		t.Errorf("snapshot = %+v, want no MCP and no warnings", s)
	}
}

func TestHermesMCPEmptyFileIsNothing(t *testing.T) {
	imp, _ := fakeImporter(map[string]string{hermesConfigPath: ""})
	s := one(t, imp, "hermes")
	if len(s.MCP) != 0 || len(s.Warnings) != 0 {
		t.Errorf("snapshot = %+v", s)
	}
}

func TestHermesMCPNoConfigNoWarning(t *testing.T) {
	imp, _ := fakeImporter(nil)
	s := one(t, imp, "hermes")
	if len(s.MCP) != 0 || len(s.Warnings) != 0 {
		t.Errorf("snapshot = %+v", s)
	}
}
