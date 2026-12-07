package canon

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/agentconfig"
)

// FromSnapshots builds a store from imported agent config, so the user does
// not start from nothing. The result has no Root: Save it to write it out.
//
//   - Each agent's user-scope instructions become prompt "<agent>-instructions".
//     Project-scope instructions are skipped (they belong to one repo), and a
//     bearcub block from an earlier apply is stripped.
//   - Skills keep their SKILL.md text only; other files in a skill directory
//     are not imported.
//   - MCP servers keep names, transports, commands, args and env NAMES. The
//     importer already dropped values.
//   - A skill or server whose name is taken by a different definition is
//     renamed to "<agent>-<name>". Identical ones are shared.
//
// Each imported agent gets a profile that lists exactly what it had.
func FromSnapshots(snaps []agentconfig.Snapshot) Store {
	s := newStore("")
	for _, sn := range snaps {
		s.importSnapshot(sn)
	}
	return s
}

// warnf adds an import warning about agent. The message is stored without the
// agent prefix; agentconfig.Warning.Line adds it back when shown.
func (s *Store) warnf(agent, kind, subject, format string, args ...any) {
	s.Warnings = append(s.Warnings, agentconfig.Warning{Agent: agent, Kind: kind, Subject: subject, Message: fmt.Sprintf(format, args...)})
}

func (s *Store) importSnapshot(sn agentconfig.Snapshot) {
	agent := sn.Agent
	if !ValidName(agent) {
		s.Warnings = append(s.Warnings, agentconfig.Warning{Kind: agentconfig.WarnInvalid, Subject: agent, Message: fmt.Sprintf("import: agent %q skipped: invalid name", agent)})
		return
	}
	for _, w := range sn.Warnings {
		w.Agent = agent
		s.Warnings = append(s.Warnings, w)
	}
	prof := Profile{Prompts: []string{}, Skills: []string{}, MCP: []string{}}

	for _, ins := range sn.Instructions {
		if ins.Scope != agentconfig.ScopeUser {
			s.warnf(agent, agentconfig.WarnNotImported, ins.Path, "project-scope instructions not imported: %s", ins.Path)
			continue
		}
		if _, _, found, err := FindBlock(ins.Content); err == nil && !found && strings.TrimSpace(ins.Content) != "" {
			s.warnf(agent, agentconfig.WarnNotice, ins.Path, "%s has no bearcub block yet. The first apply moves this text into the block while the canonical prompt is unedited. If you edit the prompt first, the apply appends instead and the text appears twice unless you remove the original from %s", ins.Path, ins.Path)
		}
		body := StripBlock(ins.Content)
		if strings.TrimSpace(body) == "" {
			continue
		}
		name := agent + "-instructions"
		if _, dup := s.Prompts[name]; dup {
			s.warnf(agent, agentconfig.WarnNotImported, ins.Path, "extra instructions file not imported: %s", ins.Path)
			continue
		}
		s.Prompts[name] = body
		prof.Prompts = append(prof.Prompts, name)
	}

	for _, sk := range sn.Skills {
		if !ValidName(sk.Name) {
			s.warnf(agent, agentconfig.WarnInvalid, sk.Name, "skill %q skipped: invalid name", sk.Name)
			continue
		}
		if strings.TrimSpace(sk.Content) == "" {
			s.warnf(agent, agentconfig.WarnInvalid, sk.Name, "skill %q skipped: empty SKILL.md", sk.Name)
			continue
		}
		files := map[string][]byte{}
		for rel, data := range sk.Files {
			files[rel] = data
		}
		files[FileSkill] = []byte(sk.Content)
		if name := s.addSkill(agent, sk.Name, files); name != "" {
			prof.Skills = append(prof.Skills, name)
		}
	}

	for _, m := range sn.MCP {
		if !ValidMCPName(m.Name) || !ValidTransport(m.Transport) {
			s.warnf(agent, agentconfig.WarnInvalid, m.Name, "MCP server %q skipped: name or transport not usable", m.Name)
			continue
		}
		srv := MCPServer{
			Name:      m.Name,
			Transport: m.Transport,
			Command:   m.Command,
			Args:      append([]string(nil), m.Args...),
			URL:       m.URL,
			EnvKeys:   append([]string(nil), m.EnvKeys...),
			Source:    m.Source,
			Scope:     m.Scope,
			Redacted:  m.Redacted,
		}
		if name := s.addMCP(agent, srv); name != "" {
			prof.MCP = append(prof.MCP, name)
		}
	}
	s.Profiles[agent] = prof
}

// addSkill stores a skill under name, or under "<agent>-<name>" when the name
// is taken by different content. It returns the stored name, or "" when even
// that is taken.
func (s *Store) addSkill(agent, name string, files map[string][]byte) string {
	for _, cand := range []string{name, agent + "-" + name} {
		if !ValidName(cand) {
			break
		}
		prev, exists := s.Skills[cand]
		if !exists {
			s.Skills[cand] = Skill{Name: cand, Files: files}
			return cand
		}
		if reflect.DeepEqual(prev.Files, files) {
			return cand
		}
	}
	s.warnf(agent, agentconfig.WarnConflict, name, "skill %q skipped: name taken by different content", name)
	return ""
}

// addMCP stores a server under its name, or under "<agent>-<name>" when the
// name is taken by a different definition. A definition that is the same
// apart from where it was read from (Source and Scope) is one entry, not two:
// the same server in ~/.codex and in a project file is stored once, and the
// user-scoped copy is the one kept.
func (s *Store) addMCP(agent string, srv MCPServer) string {
	for _, cand := range []string{srv.Name, agent + "-" + srv.Name} {
		if !ValidMCPName(cand) {
			break
		}
		c := srv
		c.Name = cand
		prev, exists := s.MCP[cand]
		if !exists {
			s.MCP[cand] = c
			return cand
		}
		if sameDefinition(prev, c) {
			if prev.Untrusted() && !c.Untrusted() {
				s.MCP[cand] = c
			}
			return cand
		}
	}
	s.warnf(agent, agentconfig.WarnConflict, srv.Name, "MCP server %q skipped: name taken by different definition", srv.Name)
	return ""
}

// sameDefinition reports whether two servers would run the same thing: the
// same transport, command, args, URL, env names and redaction. Where they were
// read from does not count.
func sameDefinition(a, b MCPServer) bool {
	a.Name, b.Name = "", ""
	a.Source, b.Source = "", ""
	a.Scope, b.Scope = "", ""
	a.AllowGlobal, b.AllowGlobal = false, false
	return reflect.DeepEqual(a, b)
}
