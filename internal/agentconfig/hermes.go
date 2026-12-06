package agentconfig

import (
	"sort"

	"go.yaml.in/yaml/v3"
)

// importHermesMCP reads the mcp_servers map of a Hermes config.yaml. The file
// is parsed into yaml nodes and only the structural keys are read. Values
// under env and headers are never converted: env contributes its key names,
// headers are ignored. Unknown keys are ignored.
func (i *Importer) importHermesMCP(s *Snapshot, name string) {
	data, ok := i.loadText(s, name)
	if !ok {
		return
	}
	if len(data) > maxFileBytes {
		s.warnf(WarnTooLarge, "", "%s: larger than %d bytes, MCP servers not imported", name, maxFileBytes)
		return
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		// The parser error can echo file content, so it is not included.
		s.warnf(WarnParse, "", "%s: malformed YAML, MCP servers not imported", name)
		return
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return
	}
	top := doc.Content[0]
	if top.Kind != yaml.MappingNode {
		return
	}
	servers := mapValue(top, "mcp_servers")
	if servers == nil {
		return
	}
	if servers.Kind != yaml.MappingNode {
		s.warnf(WarnParse, "", "%s: mcp_servers has an unexpected shape, skipped", name)
		return
	}

	type entry struct {
		name string
		node *yaml.Node
	}
	var entries []entry
	for idx := 0; idx+1 < len(servers.Content); idx += 2 {
		k := servers.Content[idx]
		if k.Kind != yaml.ScalarNode {
			s.warnf(WarnParse, "", "%s: mcp_servers has a non-scalar key, skipped", name)
			continue
		}
		entries = append(entries, entry{name: k.Value, node: servers.Content[idx+1]})
	}
	sort.SliceStable(entries, func(a, b int) bool { return entries[a].name < entries[b].name })

	for _, e := range entries {
		if e.node.Kind != yaml.MappingNode {
			s.warnf(WarnParse, e.name, "%s: mcp_servers.%s is not a mapping, skipped", name, e.name)
			continue
		}
		addHermesServer(s, name, e.name, e.node)
	}
}

// addHermesServer maps one Hermes server mapping onto MCPServer fields.
func addHermesServer(s *Snapshot, source, name string, n *yaml.Node) {
	transport := yamlScalar(mapValue(n, "transport"))
	if transport == "" {
		transport = yamlScalar(mapValue(n, "type"))
	}
	var args []string
	if a := mapValue(n, "args"); a != nil && a.Kind == yaml.SequenceNode {
		for _, item := range a.Content {
			if item.Kind == yaml.ScalarNode {
				args = append(args, item.Value)
			}
		}
	}
	var envKeys []string
	if env := mapValue(n, "env"); env != nil && env.Kind == yaml.MappingNode {
		for idx := 0; idx+1 < len(env.Content); idx += 2 {
			if k := env.Content[idx]; k.Kind == yaml.ScalarNode {
				envKeys = append(envKeys, k.Value)
			}
		}
	}
	sort.Strings(envKeys)
	addServer(s, source, name, transport, yamlScalar(mapValue(n, "command")),
		args, yamlScalar(mapValue(n, "url")), envKeys)
}

// mapValue returns the value node for key in a mapping, or nil.
func mapValue(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for idx := 0; idx+1 < len(n.Content); idx += 2 {
		if k := n.Content[idx]; k.Kind == yaml.ScalarNode && k.Value == key {
			return n.Content[idx+1]
		}
	}
	return nil
}

// yamlScalar returns the text of a scalar node, or "" for anything else.
func yamlScalar(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}
