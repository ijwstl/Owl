package config

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"time"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
	"golang.org/x/crypto/argon2"
)

const (
	BundleSchemaVersion = 1
	SecretPlaceholder   = "$KEYCHAIN_REQUIRED"
)

// EncryptedSecretsBlob stores passphrase-protected credentials using Argon2id + AES-256-GCM.
type EncryptedSecretsBlob struct {
	KDF        string `json:"kdf"`
	Cipher     string `json:"cipher"`
	SaltB64    string `json:"salt_b64"`
	NonceB64   string `json:"nonce_b64"`
	PayloadB64 string `json:"payload_b64"`
}

// ConfigBundle is the portable JSON format for exporting and importing Owl configurations.
type ConfigBundle struct {
	SchemaVersion      int                   `json:"schema_version"`
	ExportedAt         int64                 `json:"exported_at"`
	AppName            string                `json:"app_name"`
	Config             map[string]any        `json:"config"`
	SecretPlaceholders map[string]string     `json:"secret_placeholders,omitempty"`
	EncryptedSecrets   *EncryptedSecretsBlob `json:"encrypted_secrets,omitempty"`
}

// ExportOptions controls whether credentials are stripped (default) or encrypted with a passphrase.
type ExportOptions struct {
	IncludeSecrets bool
	Passphrase     string
}

// ImportOptions controls credential decryption when importing a bundle.
type ImportOptions struct {
	Passphrase string
}

// ImportDiffEntry represents a single field change previewed before importing.
type ImportDiffEntry struct {
	Path   string `json:"path"`
	OldVal any    `json:"old_val,omitempty"`
	NewVal any    `json:"new_val,omitempty"`
}

// ImportDiff summarizes additions, updates, and enterprise-locked fields skipped on import.
type ImportDiff struct {
	Added            []ImportDiffEntry `json:"added"`
	Updated          []ImportDiffEntry `json:"updated"`
	SkippedLocked    []string          `json:"skipped_locked"`
	HasSecretPayload bool              `json:"has_secret_payload"`
}

// ExportBundle exports the active configuration cleanly.
// By default all credentials are stripped and replaced with SecretPlaceholder.
// When opts.IncludeSecrets is true, a non-empty Passphrase is required and secrets
// are encrypted with Argon2id + AES-256-GCM.
func (m *Manager) ExportBundle(secrets sdk.SecretStore, opts ExportOptions) ([]byte, error) {
	eff := m.Current().Clone()
	cfgMap, err := structToMap(eff)
	if err != nil {
		return nil, err
	}
	// Never export locked_paths metadata or brand identity as user-mutable overrides.
	delete(cfgMap, "locked_paths")

	bundle := ConfigBundle{
		SchemaVersion: BundleSchemaVersion,
		ExportedAt:    time.Now().UnixMilli(),
		AppName:       eff.AppName,
		Config:        cfgMap,
	}

	rawSecrets := map[string]string{}
	placeholders := map[string]string{}
	if secrets != nil {
		for _, p := range eff.Models.Providers {
			key := storage.ProviderAPIKeyName(p.ID)
			val, err := secrets.Get(key)
			if err == nil && val != "" {
				placeholders[key] = SecretPlaceholder
				rawSecrets[key] = val
			}
		}
	}

	if opts.IncludeSecrets {
		if opts.Passphrase == "" {
			return nil, fmt.Errorf("passphrase is required when IncludeSecrets is enabled")
		}
		if len(rawSecrets) > 0 {
			enc, err := encryptSecrets(rawSecrets, opts.Passphrase)
			if err != nil {
				return nil, err
			}
			bundle.EncryptedSecrets = enc
		}
	} else if len(placeholders) > 0 {
		bundle.SecretPlaceholders = placeholders
	}

	return json.MarshalIndent(bundle, "", "  ")
}

// PreviewImportDiff parses a ConfigBundle and computes what would be added, updated,
// or skipped due to enterprise locks without mutating state.
func (m *Manager) PreviewImportDiff(rawBundle []byte) (*ImportDiff, error) {
	bundle, err := parseBundle(rawBundle)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	curMap, err := structToMap(m.current.Load())
	if err != nil {
		return nil, err
	}
	delete(bundle.Config, "locked_paths")

	diff := &ImportDiff{
		Added:            []ImportDiffEntry{},
		Updated:          []ImportDiffEntry{},
		SkippedLocked:    []string{},
		HasSecretPayload: bundle.EncryptedSecrets != nil,
	}

	for _, path := range flattenLeafPaths("", bundle.Config) {
		if m.isPathLockedLocked(path) {
			diff.SkippedLocked = append(diff.SkippedLocked, path)
			continue
		}
		newVal, _ := getNested(bundle.Config, path)
		oldVal, exists := getNested(curMap, path)
		if !exists {
			diff.Added = append(diff.Added, ImportDiffEntry{Path: path, NewVal: newVal})
		} else if !reflect.DeepEqual(oldVal, newVal) {
			diff.Updated = append(diff.Updated, ImportDiffEntry{Path: path, OldVal: oldVal, NewVal: newVal})
		}
	}
	sort.Strings(diff.SkippedLocked)
	return diff, nil
}

// ImportBundle applies all non-locked settings from a ConfigBundle, optionally restores
// passphrase-encrypted credentials into SecretStore, and hot-reloads the live snapshot.
func (m *Manager) ImportBundle(_ context.Context, rawBundle []byte, secrets sdk.SecretStore, opts ImportOptions) (*EffectiveConfig, *ImportDiff, error) {
	bundle, err := parseBundle(rawBundle)
	if err != nil {
		return nil, nil, err
	}

	var decryptedSecrets map[string]string
	if bundle.EncryptedSecrets != nil && secrets != nil {
		if opts.Passphrase == "" {
			return nil, nil, fmt.Errorf("passphrase is required to import encrypted secrets")
		}
		decryptedSecrets, err = decryptSecrets(bundle.EncryptedSecrets, opts.Passphrase)
		if err != nil {
			return nil, nil, err
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	curMap, err := structToMap(m.current.Load())
	if err != nil {
		return nil, nil, err
	}

	sanitized := cloneMap(bundle.Config)
	delete(sanitized, "locked_paths")

	diff := &ImportDiff{
		Added:            []ImportDiffEntry{},
		Updated:          []ImportDiffEntry{},
		SkippedLocked:    []string{},
		HasSecretPayload: bundle.EncryptedSecrets != nil,
	}

	for _, path := range flattenLeafPaths("", sanitized) {
		if m.isPathLockedLocked(path) {
			diff.SkippedLocked = append(diff.SkippedLocked, path)
			deleteNested(sanitized, path)
			continue
		}
		newVal, _ := getNested(sanitized, path)
		oldVal, exists := getNested(curMap, path)
		if !exists {
			diff.Added = append(diff.Added, ImportDiffEntry{Path: path, NewVal: newVal})
		} else if !reflect.DeepEqual(oldVal, newVal) {
			diff.Updated = append(diff.Updated, ImportDiffEntry{Path: path, OldVal: oldVal, NewVal: newVal})
		}
	}
	sort.Strings(diff.SkippedLocked)

	eff, err := m.applyLocalPatchLocked(sanitized)
	if err != nil {
		return nil, nil, err
	}

	for k, v := range decryptedSecrets {
		if err := secrets.Set(k, v); err != nil {
			return nil, nil, fmt.Errorf("restore secret %q: %w", k, err)
		}
	}

	return eff, diff, nil
}

func parseBundle(raw []byte) (*ConfigBundle, error) {
	var bundle ConfigBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return nil, fmt.Errorf("parse config bundle: %w", err)
	}
	if bundle.SchemaVersion <= 0 || bundle.SchemaVersion > BundleSchemaVersion {
		return nil, fmt.Errorf("unsupported config bundle schema_version %d", bundle.SchemaVersion)
	}
	if bundle.Config == nil {
		bundle.Config = map[string]any{}
	}
	return &bundle, nil
}

func deriveKeyArgon2id(passphrase string, salt []byte) []byte {
	return argon2.IDKey([]byte(passphrase), salt, 3, 64*1024, 4, 32)
}

func encryptSecrets(secrets map[string]string, passphrase string) (*EncryptedSecretsBlob, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key := deriveKeyArgon2id(passphrase, salt)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}

	plain, err := json.Marshal(secrets)
	if err != nil {
		return nil, err
	}
	ciphertext := gcm.Seal(nil, nonce, plain, nil)

	return &EncryptedSecretsBlob{
		KDF:        "argon2id",
		Cipher:     "aes-256-gcm",
		SaltB64:    base64.StdEncoding.EncodeToString(salt),
		NonceB64:   base64.StdEncoding.EncodeToString(nonce),
		PayloadB64: base64.StdEncoding.EncodeToString(ciphertext),
	}, nil
}

func decryptSecrets(blob *EncryptedSecretsBlob, passphrase string) (map[string]string, error) {
	if blob == nil {
		return nil, nil
	}
	salt, err := base64.StdEncoding.DecodeString(blob.SaltB64)
	if err != nil {
		return nil, fmt.Errorf("decode salt: %w", err)
	}
	nonce, err := base64.StdEncoding.DecodeString(blob.NonceB64)
	if err != nil {
		return nil, fmt.Errorf("decode nonce: %w", err)
	}
	ciphertext, err := base64.StdEncoding.DecodeString(blob.PayloadB64)
	if err != nil {
		return nil, fmt.Errorf("decode payload: %w", err)
	}

	key := deriveKeyArgon2id(passphrase, salt)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, errors.New("decrypt secrets failed: invalid passphrase or corrupted payload")
	}

	var out map[string]string
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, fmt.Errorf("parse decrypted secrets: %w", err)
	}
	return out, nil
}
