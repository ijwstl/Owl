package storage

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/owl-agent/owl/pkg/sdk"
	"github.com/zalando/go-keyring"
)

var nonSlugChars = regexp.MustCompile(`[^a-z0-9-]+`)

// KeyringServiceName builds a brand-isolated OS keychain service identifier,
// preventing white-label enterprise builds from colliding with personal Owl keys.
func KeyringServiceName(appName string) string {
	slug := strings.ToLower(strings.TrimSpace(appName))
	slug = nonSlugChars.ReplaceAllString(slug, "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		slug = "owl"
	}
	return "com.owl." + slug
}

// ProviderAPIKeyName returns the canonical secret key for a model provider API key.
func ProviderAPIKeyName(providerID string) string {
	return fmt.Sprintf("provider.%s.api_key", strings.TrimSpace(providerID))
}

// AuthRefreshTokenKeyName returns the canonical secret key for an auth refresh token.
func AuthRefreshTokenKeyName(providerID string) string {
	return fmt.Sprintf("auth.%s.refresh_token", strings.TrimSpace(providerID))
}

// ChannelSecretKeyName returns the canonical secret key for a bot channel secret.
func ChannelSecretKeyName(channelID string) string {
	return fmt.Sprintf("channel.%s.secret", strings.TrimSpace(channelID))
}

// MaskSecret returns a UI-safe masked preview (e.g. "sk-****1234") without exposing raw credentials.
func MaskSecret(secret string) string {
	s := strings.TrimSpace(secret)
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= 6 {
		return "****"
	}
	prefixLen := 3
	if len(runes) < 10 {
		prefixLen = 2
	}
	return string(runes[:prefixLen]) + "****" + string(runes[len(runes)-4:])
}

// OSKeyringStore persists credentials strictly in the OS-native keychain
// (macOS Keychain / Linux Secret Service / Windows Credential Manager) with zero CGO.
type OSKeyringStore struct {
	service string
}

// NewOSKeyringStore creates a brand-namespaced OS keychain store.
func NewOSKeyringStore(appName string) *OSKeyringStore {
	return &OSKeyringStore{service: KeyringServiceName(appName)}
}

func (k *OSKeyringStore) Get(key string) (string, error) {
	val, err := keyring.Get(k.service, key)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", sdk.ErrSecretNotFound
	}
	return val, err
}

func (k *OSKeyringStore) Set(key, value string) error {
	return keyring.Set(k.service, key, value)
}

func (k *OSKeyringStore) Delete(key string) error {
	err := keyring.Delete(k.service, key)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// MemorySecretStore is an in-memory sdk.SecretStore intended strictly for unit tests
// and headless CI environments where no OS keyring daemon is available.
type MemorySecretStore struct {
	mu   sync.RWMutex
	data map[string]string
}

func NewMemorySecretStore() *MemorySecretStore {
	return &MemorySecretStore{data: make(map[string]string)}
}

func (m *MemorySecretStore) Get(key string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.data[key]
	if !ok {
		return "", sdk.ErrSecretNotFound
	}
	return v, nil
}

func (m *MemorySecretStore) Set(key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = value
	return nil
}

func (m *MemorySecretStore) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}
