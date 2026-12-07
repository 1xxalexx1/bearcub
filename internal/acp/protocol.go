//go:build unix

package acp

import "encoding/json"

// InitializeResult is the agent's answer to initialize.
type InitializeResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AuthMethods       []AuthMethod      `json:"authMethods"`
	AgentInfo         AgentInfo         `json:"agentInfo"`
}

// AgentCapabilities holds the parts of agentCapabilities bearcub reads. Other fields are ignored.
type AgentCapabilities struct {
	LoadSession         bool                `json:"loadSession"`
	PromptCapabilities  PromptCapabilities  `json:"promptCapabilities"`
	SessionCapabilities SessionCapabilities `json:"sessionCapabilities"`
}

// SessionCapabilities lists the optional session methods the agent offers. A
// non-nil field means the agent advertised that method.
type SessionCapabilities struct {
	List *struct{} `json:"list,omitempty"`
}

// SessionInfo is one entry of a session/list result. UNVERIFIED shapes: see
// docs/features/session-resume.md.
type SessionInfo struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updatedAt"`
}

// ListSessionsResult is the answer to session/list. NextCursor is empty on the last page.
type ListSessionsResult struct {
	Sessions   []SessionInfo `json:"sessions"`
	NextCursor string        `json:"nextCursor"`
}

// LoadSessionResult is the answer to session/load. The session's history comes
// as session/update notifications before this answer.
type LoadSessionResult struct {
	Modes         *SessionModes   `json:"modes,omitempty"`
	ConfigOptions json.RawMessage `json:"configOptions,omitempty"`
}

// PromptCapabilities says which content types session/prompt accepts.
type PromptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

// AuthMethod is advertised by the agent. bearcub never calls authenticate.
type AuthMethod struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// AgentInfo identifies the agent implementation.
type AgentInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Version string `json:"version"`
}

// NewSessionResult is the answer to session/new.
type NewSessionResult struct {
	SessionID     string          `json:"sessionId"`
	Modes         *SessionModes   `json:"modes,omitempty"`
	ConfigOptions json.RawMessage `json:"configOptions,omitempty"`
}

// SessionModes lists the modes a session can switch between.
type SessionModes struct {
	CurrentModeID  string        `json:"currentModeId"`
	AvailableModes []SessionMode `json:"availableModes"`
}

// SessionMode is one selectable mode.
type SessionMode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}
