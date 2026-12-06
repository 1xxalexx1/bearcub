package resume

import (
	"testing"
	"time"
)

// A [[resume.pattern]] may name a user-defined agent, and the built-in
// detectors still apply to it.
func TestResumePatternForCustomAgent(t *testing.T) {
	cfg, err := Parse(`
[resume]
enabled = true

[[resume.pattern]]
agent = "aider"
regex = "aider quota window closed until"
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	if _, ok := cfg.Detect("aider", "aider quota window closed until 15:00", now); !ok {
		t.Fatal("custom pattern did not match for aider")
	}
	if _, ok := cfg.Detect("claude", "aider quota window closed until 15:00", now); ok {
		t.Fatal("a pattern for aider must not apply to claude")
	}
	if _, ok := cfg.Detect("aider", "Error: usage limit reached", now); !ok {
		t.Fatal("built-in detectors must still apply to a custom agent")
	}
}
