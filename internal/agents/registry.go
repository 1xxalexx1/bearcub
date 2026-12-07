// Package agents detects coding-agent CLIs installed on PATH.
//
// Detection only resolves binaries with exec.LookPath and runs their version
// command. It never reads agent config, auth or session files.
package agents

// Spec describes one known agent CLI.
type Spec struct {
	Name string
	// Binary is the executable name looked up on PATH.
	Binary string
	// VersionArgs is the argument list used to print the version. A nil
	// slice means no version call is made (the agent is reported as found
	// with version "-").
	VersionArgs []string
	// ACPBinary is the agent's official ACP entrypoint on PATH, if it has one
	// (vibe -> vibe-acp). When it is found, the picker offers a chat row.
	ACPBinary string
	// StreamJSON is true when the CLI has an official structured mode that bearcub
	// drives over stdio (claude -p --input-format stream-json). When the agent is
	// found, the picker offers a stream-json chat row.
	StreamJSON bool
	// ResumeArgs are the flags that make the CLI continue its last session when
	// relaunched after a usage limit. UNVERIFIED for every agent: see docs/agents. Empty means none is known.
	ResumeArgs []string
	// Args are fixed arguments passed on every PTY launch. Built-in agents have none;
	// a user-defined agent (custom.go) sets them from config.toml.
	Args []string
	// Custom is true for an agent defined in config.toml [[agent]].
	Custom bool
	// Family is the built-in agent whose limit rules a custom agent is read by
	// (config.toml family = "..."). Empty means none. See ui resumeFamily.
	Family string
}

// Registry is the static list of agents bearcub knows about.
var Registry = []Spec{
	{Name: "claude", Binary: "claude", VersionArgs: []string{"--version"}, StreamJSON: true, ResumeArgs: []string{"--continue"}},
	{Name: "codex", Binary: "codex", VersionArgs: []string{"--version"}},
	{Name: "vibe", Binary: "vibe", VersionArgs: []string{"--version"}, ACPBinary: "vibe-acp", ResumeArgs: []string{"--continue"}},
	{Name: "vibe-acp", Binary: "vibe-acp"},
	{Name: "opencode", Binary: "opencode", VersionArgs: []string{"--version"}},
	{Name: "hermes", Binary: "hermes", VersionArgs: []string{"--version"}, ACPBinary: "hermes-acp", ResumeArgs: []string{"--continue"}},
	{Name: "agy", Binary: "agy", VersionArgs: []string{"--version"}},
	{Name: "gemini", Binary: "gemini", VersionArgs: []string{"--version"}},
}

// Agent is the detection result for one Spec.
type Agent struct {
	Name    string
	Binary  string
	Path    string
	Version string
	Found   bool
	// Reason is set when Found is false: ReasonNotFound for a name not on PATH
	// or an absolute path that does not exist, ReasonNotExecutable, or
	// ReasonIsDirectory for an absolute path that is a directory.
	Reason string
	Err    string
	// ACPPath is the path of the spec's ACPBinary, or "" when it is missing
	// or the spec has none.
	ACPPath string
	// StreamJSON is the spec's StreamJSON flag, set only when the agent is found.
	StreamJSON bool
	// ResumeArgs and Args are the spec's, copied so a launch needs no registry lookup.
	ResumeArgs []string
	Args       []string
	// Custom is the spec's Custom flag: true for a [[agent]] entry. A saved pane
	// records it so it relaunches the same kind of agent (see ui findAgentKind).
	Custom bool
	// Family is the spec's Family (see Spec.Family).
	Family string
}
