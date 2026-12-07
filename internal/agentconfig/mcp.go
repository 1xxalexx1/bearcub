package agentconfig

import (
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"

	tomledit "github.com/npikall/toml-edit"
	"github.com/npikall/toml-edit/eval"

	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// importJSONMCP reads a .mcp.json file ({"mcpServers": {...}}). Only the
// structural fields are decoded, so header values are never parsed. Every
// server it finds gets scope: the file is a project file (ScopeProject) and
// its servers stay project-scoped.
func (i *Importer) importJSONMCP(s *Snapshot, name, scope string) {
	data, ok := i.loadFile(s, name, scope == ScopeProject)
	if !ok {
		return
	}
	var file struct {
		MCPServers map[string]struct {
			Type    string                     `json:"type"`
			Command string                     `json:"command"`
			Args    []string                   `json:"args"`
			URL     string                     `json:"url"`
			Env     map[string]json.RawMessage `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		// The decoder error can echo file content, so it is not included.
		s.warnf(WarnParse, "", "%s: malformed JSON, MCP servers not imported", name)
		return
	}
	// encoding/json keeps the last of two equal keys and drops the other.
	if key, _ := JSONDuplicateKey(data); key != "" {
		s.warnf(WarnParse, "", "%s: duplicate key %q, MCP servers not imported", name, key)
		return
	}
	names := make([]string, 0, len(file.MCPServers))
	for n := range file.MCPServers {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		raw := file.MCPServers[n]
		envKeys := make([]string, 0, len(raw.Env))
		for k := range raw.Env {
			envKeys = append(envKeys, k)
		}
		sort.Strings(envKeys)
		before := len(s.MCP)
		addServer(s, name, n, raw.Type, raw.Command, raw.Args, raw.URL, envKeys)
		for j := before; j < len(s.MCP); j++ {
			s.MCP[j].Scope = scope
		}
	}
}

// importTOMLMCP reads MCP servers from a TOML config. Codex uses a table
// ([mcp_servers.<name>]); Vibe uses an array of tables ([[mcp_servers]] with
// a name field). Both shapes are accepted.
func (i *Importer) importTOMLMCP(s *Snapshot, name string) {
	data, ok := i.loadText(s, name)
	if !ok {
		return
	}
	doc, err := tomledit.Parse(string(data))
	if err != nil {
		// The parser error can echo a source line, so it is not included.
		s.warnf(WarnParse, "", "%s: malformed TOML, MCP servers not imported", name)
		return
	}
	raw, found := doc.Get("mcp_servers")
	if !found {
		return
	}
	switch v := raw.(type) {
	case *eval.Table:
		for _, n := range v.Keys() {
			val, _ := v.Get(n)
			t, ok := val.(*eval.Table)
			if !ok {
				s.warnf(WarnParse, "", "%s: mcp_servers.%s is not a table, skipped", name, n)
				continue
			}
			addTOMLServer(s, name, n, t)
		}
	case []any:
		for idx, item := range v {
			t, ok := item.(*eval.Table)
			if !ok {
				s.warnf(WarnParse, "", "%s: mcp_servers[%d] is not a table, skipped", name, idx)
				continue
			}
			n, _ := t.Get("name")
			ns, _ := n.(string)
			if ns == "" {
				s.warnf(WarnInvalid, "", "%s: mcp_servers[%d] has no name, skipped", name, idx)
				continue
			}
			addTOMLServer(s, name, ns, t)
		}
	default:
		s.warnf(WarnParse, "", "%s: mcp_servers has an unexpected shape, skipped", name)
	}
}

// addTOMLServer reads only the structural keys of one TOML server table.
// Values under env and http_headers are never read: env is taken from Keys()
// and headers are ignored.
func addTOMLServer(s *Snapshot, source, name string, t *eval.Table) {
	transport := tomlString(t, "transport")
	if transport == "" {
		transport = tomlString(t, "type")
	}
	envKeys := tomlTableKeys(t, "env")
	envKeys = append(envKeys, tomlStrings(t, "env_vars")...)
	sort.Strings(envKeys)
	addServer(s, source, name, transport, tomlString(t, "command"),
		tomlStrings(t, "args"), tomlString(t, "url"), envKeys)
}

// addServer normalizes and sanitizes one server, then appends it.
func addServer(s *Snapshot, source, name, rawTransport, command string, args []string, rawURL string, envKeys []string) {
	transport, ok := normTransport(rawTransport, command, rawURL)
	if !ok {
		s.warnf(WarnInvalid, name, "%s: MCP server %q: unsupported or missing transport %q, skipped", source, name, rawTransport)
		return
	}
	if commandSecretShaped(command) {
		// A command is copied verbatim, so a token written as the program
		// path would otherwise reach the store. The server is dropped, not
		// redacted: a blanked command would not run.
		s.warnf(WarnInvalid, name, "%s: MCP server %q: command looks like a secret, server skipped", source, name)
		return
	}
	cleanArgs, redacted := redactArgs(args)
	m := MCPServer{
		Name:      name,
		Transport: transport,
		Command:   command,
		Args:      cleanArgs,
		URL:       sanitizeURL(rawURL),
		EnvKeys:   envKeys,
		Source:    source,
		Scope:     ScopeUser,
		Redacted:  redacted,
	}
	s.MCP = append(s.MCP, m)
}

// commandSecretShaped reports whether a command, or its last path element,
// holds a token shape that sanitize.Redact would hide.
func commandSecretShaped(command string) bool {
	if command == "" {
		return false
	}
	base := command
	if i := strings.LastIndexAny(command, `/\`); i >= 0 {
		base = command[i+1:]
	}
	return sanitize.Redact(command) != command || sanitize.Redact(base) != base
}

func normTransport(raw, command, rawURL string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		if command != "" {
			return "stdio", true
		}
		if rawURL != "" {
			return "http", true
		}
		return "", false
	case "stdio":
		return "stdio", true
	case "http", "streamable-http", "streamable_http", "streamablehttp":
		return "http", true
	case "sse":
		return "sse", true
	}
	return "", false
}

// sanitizeURL drops userinfo, query and fragment, which often hold tokens.
func sanitizeURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

var secretArgName = regexp.MustCompile(`(?i)(token|secret|key|password|passwd|auth|bearer|credential|api)`)

// envNameLike is what a bare NAME=VALUE argument's NAME must look like.
var envNameLike = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)

// knownKeyRe matches token shapes that are recognizable on their own, so they
// are hidden wherever they appear, even as a bare argument.
var knownKeyRe = regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[abposr]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}`)

// Argument roles while redactArgs walks an argv.
const (
	roleNone = iota
	roleSecretValue
	roleHeaderValue
	roleEnvValue
)

// redactArgs hides secrets in an MCP server's argv. It returns the cleaned
// copy and whether anything changed. The rules, from strongest to weakest:
//
//   - -H / --header VALUE: the header name is kept, the value becomes
//     "<redacted>" (any header, not only auth ones).
//   - -e / --env NAME=VALUE: NAME is kept, VALUE becomes "<redacted>".
//   - a secret-looking flag (--token, --api-key, ...) followed by a value, or
//     written as --token=VALUE: the value becomes "<redacted>".
//   - a bare NAME=VALUE whose NAME looks secret-ish: the value is hidden.
//   - known key shapes (sk-, ghp_, xox, AKIA, ...) are hidden anywhere.
//
// This is a heuristic, so it errs toward redacting. A server whose args were
// changed is marked, and configwrite will not write it back.
func redactArgs(args []string) ([]string, bool) {
	if args == nil {
		return nil, false
	}
	out := make([]string, len(args))
	role := roleNone
	for idx, a := range args {
		out[idx] = a
		cur := role
		role = roleNone
		switch {
		case cur == roleHeaderValue:
			out[idx] = redactHeader(a)
			continue
		case cur == roleEnvValue:
			out[idx] = redactEnv(a)
			continue
		case cur == roleSecretValue && !strings.HasPrefix(a, "-"):
			out[idx] = "<redacted>"
			continue
		}

		if strings.HasPrefix(a, "-") {
			flag, val, hasEq := strings.Cut(a, "=")
			switch {
			case flag == "-H" || flag == "--header":
				if hasEq {
					out[idx] = flag + "=" + redactHeader(val)
				} else {
					role = roleHeaderValue
				}
				continue
			case strings.HasPrefix(a, "-H") && !strings.HasPrefix(a, "--"):
				out[idx] = "-H" + redactHeader(a[2:])
				continue
			case flag == "-e" || flag == "--env":
				if hasEq {
					out[idx] = flag + "=" + redactEnv(val)
				} else {
					role = roleEnvValue
				}
				continue
			case strings.HasPrefix(a, "-e") && !strings.HasPrefix(a, "--"):
				out[idx] = "-e" + redactEnv(a[2:])
				continue
			case secretArgName.MatchString(flag):
				if hasEq {
					out[idx] = flag + "=<redacted>"
				} else {
					role = roleSecretValue
				}
				continue
			}
		} else if name, _, ok := strings.Cut(a, "="); ok && envNameLike.MatchString(name) && secretArgName.MatchString(name) {
			out[idx] = name + "=<redacted>"
			continue
		}
		out[idx] = knownKeyRe.ReplaceAllString(a, "<redacted>")
	}
	changed := false
	for i := range args {
		if out[i] != args[i] {
			changed = true
			break
		}
	}
	return out, changed
}

// redactHeader keeps a header's name and hides its value: "Name: <redacted>".
func redactHeader(v string) string {
	if i := strings.IndexAny(v, ":="); i > 0 {
		return strings.TrimSpace(v[:i]) + v[i:i+1] + " <redacted>"
	}
	return "<redacted>"
}

// redactEnv keeps an environment variable's NAME and hides its value. A bare
// NAME has no value and is kept as it is.
func redactEnv(v string) string {
	if name, _, ok := strings.Cut(v, "="); ok {
		return name + "=<redacted>"
	}
	return v
}

func tomlString(t *eval.Table, key string) string {
	v, _ := t.Get(key)
	s, _ := v.(string)
	return s
}

func tomlStrings(t *eval.Table, key string) []string {
	v, _ := t.Get(key)
	arr, _ := v.([]any)
	var out []string
	for _, e := range arr {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// tomlTableKeys returns the key names of an inline or dotted table. It never
// reads the values.
func tomlTableKeys(t *eval.Table, key string) []string {
	v, _ := t.Get(key)
	sub, ok := v.(*eval.Table)
	if !ok {
		return nil
	}
	return append([]string(nil), sub.Keys()...)
}
