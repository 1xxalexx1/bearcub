// Package secrets stores user API keys for provider presets. Keys live only in
// the OS keyring (or in memory for tests). Nothing here writes to disk, and no
// error returned from this package contains a secret value.
package secrets

import (
	"errors"
	"fmt"
	"sync"

	"github.com/zalando/go-keyring"
)

// Service is the keyring service name. The keyring user is the preset name.
const Service = "bearcub"

// ErrNotFound means no secret is stored for the preset.
var ErrNotFound = errors.New("secret not found")

// Store keeps one secret per preset name.
type Store interface {
	Get(preset string) (string, error)
	Set(preset, secret string) error
	Delete(preset string) error
}

// Keyring is the OS keyring (Secret Service on Linux, Keychain on macOS,
// Credential Manager on Windows) via github.com/zalando/go-keyring.
type Keyring struct{}

// Get returns the secret for preset, or ErrNotFound.
func (Keyring) Get(preset string) (string, error) {
	if preset == "" {
		return "", errors.New("secrets: empty preset name")
	}
	s, err := keyring.Get(Service, preset)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("secrets: keyring get for preset %q failed", preset)
	}
	return s, nil
}

// Set stores the secret for preset.
func (Keyring) Set(preset, secret string) error {
	if preset == "" {
		return errors.New("secrets: empty preset name")
	}
	if secret == "" {
		return errors.New("secrets: empty secret")
	}
	if err := keyring.Set(Service, preset, secret); err != nil {
		return fmt.Errorf("secrets: keyring set for preset %q failed", preset)
	}
	return nil
}

// Delete removes the secret for preset. A missing secret returns ErrNotFound.
func (Keyring) Delete(preset string) error {
	if preset == "" {
		return errors.New("secrets: empty preset name")
	}
	err := keyring.Delete(Service, preset)
	if errors.Is(err, keyring.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("secrets: keyring delete for preset %q failed", preset)
	}
	return nil
}

// Memory is an in-process Store for tests and previews. It is not persistent.
type Memory struct {
	mu sync.Mutex
	m  map[string]string
}

// NewMemory returns an empty Memory store.
func NewMemory() *Memory { return &Memory{m: map[string]string{}} }

// Get returns the secret for preset, or ErrNotFound.
func (s *Memory) Get(preset string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[preset]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

// Set stores the secret for preset.
func (s *Memory) Set(preset, secret string) error {
	if secret == "" {
		return errors.New("secrets: empty secret")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[preset] = secret
	return nil
}

// Delete removes the secret for preset. A missing secret returns ErrNotFound.
func (s *Memory) Delete(preset string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.m[preset]; !ok {
		return ErrNotFound
	}
	delete(s.m, preset)
	return nil
}
