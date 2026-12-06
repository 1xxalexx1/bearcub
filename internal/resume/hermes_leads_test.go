package resume

import (
	"testing"
	"time"
)

// Hermes puts a provider label in front of its lead phrases. Only the labels in
// hermesProviders (taken from the Hermes source) lead a line. A capitalised word
// that is prose ("Then", "Note") is not a label.
func TestHermesLeadNegativesAreProse(t *testing.T) {
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	for _, text := range []string{
		"Also rate-limited every one of 3 attempts",
		"Then rate-limited every one of 3 attempts",
		"Note is rate-limiting requests right now",
		"Still rate-limited every one of 3 attempts",
		"Still is rate-limiting requests right now",
		"Nothing is rate-limiting requests right now",
		"Sorry, Nous Portal rate-limited every one of 3 attempts",
		"Krea rate-limited every one of 3 attempts",
	} {
		if h, ok := Detect("hermes", text, at); ok {
			t.Errorf("Detect(%q) = %+v, want no hit", text, h)
		}
	}
}

// The labels Hermes prints: provider ids and display names from its source,
// matched case-insensitively.
func TestHermesLeadPositivesAreListedLabels(t *testing.T) {
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	for _, text := range []string{
		"openrouter rate-limited every one of 3 attempts",
		"OpenRouter is rate-limiting requests right now",
		"z.ai rate-limited every one of 3 attempts",
		"vLLM is rate-limiting requests right now",
		"nous rate-limited every one of 3 attempts",
		"Anthropic rate-limited every one of 3 attempts",
		"Nous Portal rate-limited every one of 3 attempts",
		"Z.AI / GLM is rate-limiting requests right now",
		"Google AI Studio rate-limited every one of 3 attempts",
	} {
		if _, ok := Detect("hermes", text, at); !ok {
			t.Errorf("Detect(%q): no hit, want the listed label to lead", text)
		}
	}
}

// The allow-list is for Hermes lines only: another agent's copy is not read with it.
func TestHermesLeadListIsHermesOnly(t *testing.T) {
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if _, ok := Detect("claude", "OpenRouter rate-limited every one of 3 attempts", at); ok {
		t.Fatal("a Hermes lead was read for claude")
	}
}
