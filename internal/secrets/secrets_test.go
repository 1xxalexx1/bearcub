package secrets

import (
	"errors"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

const canary = "sk-or-v1-CANARY-0123456789abcdef"

// Keyring tests use go-keyring's in-memory mock. MockInit replaces the
// provider, so the real OS keyring is never touched.
func TestKeyringRoundTrip(t *testing.T) {
	keyring.MockInit()
	var s Keyring

	if _, err := s.Get("openrouter"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get missing: want ErrNotFound, got %v", err)
	}
	if err := s.Set("openrouter", canary); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, err := s.Get("openrouter")
	if err != nil || got != canary {
		t.Fatalf("Get: got %q, %v", got, err)
	}
	if err := s.Delete("openrouter"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := s.Delete("openrouter"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete missing: want ErrNotFound, got %v", err)
	}
}

func TestKeyringInputChecks(t *testing.T) {
	keyring.MockInit()
	var s Keyring
	if _, err := s.Get(""); err == nil {
		t.Error("Get empty preset: want error")
	}
	if err := s.Set("", canary); err == nil {
		t.Error("Set empty preset: want error")
	}
	if err := s.Set("p", ""); err == nil {
		t.Error("Set empty secret: want error")
	}
	if err := s.Delete(""); err == nil {
		t.Error("Delete empty preset: want error")
	}
}

func TestKeyringErrorsDoNotLeakSecret(t *testing.T) {
	keyring.MockInitWithError(errors.New("backend exploded"))
	var s Keyring
	err := s.Set("openrouter", canary)
	if err == nil {
		t.Fatal("Set with failing backend: want error")
	}
	if strings.Contains(err.Error(), canary) {
		t.Fatalf("error leaks secret: %v", err)
	}
	_, err = s.Get("openrouter")
	if err == nil || strings.Contains(err.Error(), canary) {
		t.Fatalf("Get error: %v", err)
	}
}

func TestMemory(t *testing.T) {
	m := NewMemory()
	if _, err := m.Get("p"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get missing: %v", err)
	}
	if err := m.Set("p", canary); err != nil {
		t.Fatal(err)
	}
	if v, err := m.Get("p"); err != nil || v != canary {
		t.Fatalf("Get: %q %v", v, err)
	}
	if err := m.Set("p", ""); err == nil {
		t.Error("Set empty: want error")
	}
	if err := m.Delete("p"); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete("p"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete missing: %v", err)
	}
}
