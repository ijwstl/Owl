package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

// KeychainCredentialResolver resolves model provider authentication headers from an
// sdk.SecretStore (typically OS keychain) and merges configured provider ExtraHeaders
// dynamically from the live ConfigManager snapshot.
type KeychainCredentialResolver struct {
	store  sdk.SecretStore
	cfgMgr *config.Manager
}

var _ sdk.CredentialResolver = (*KeychainCredentialResolver)(nil)

// NewKeychainCredentialResolver creates a KeychainCredentialResolver.
// Both store and cfgMgr may be nil (e.g. keyless local servers or standalone tests).
func NewKeychainCredentialResolver(store sdk.SecretStore, cfgMgr *config.Manager) *KeychainCredentialResolver {
	return &KeychainCredentialResolver{
		store:  store,
		cfgMgr: cfgMgr,
	}
}

// Resolve builds per-request headers for providerID.
//   - Looks up storage.ProviderAPIKeyName(providerID) in SecretStore.
//   - If found and non-empty, sets "Authorization: Bearer <key>".
//   - If sdk.ErrSecretNotFound, treats the provider as a keyless local server and
//     returns an empty (or ExtraHeaders-only) map without failing.
//   - Any unexpected SecretStore error is returned directly.
//   - Merges live configured provider ExtraHeaders without clobbering Authorization
//     unless an ExtraHeader explicitly sets a non-empty Authorization override.
func (r *KeychainCredentialResolver) Resolve(ctx context.Context, providerID string, _ *sdk.UserSession) (*sdk.Credentials, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	headers := make(map[string]string)
	pid := strings.TrimSpace(providerID)

	if r.store != nil && pid != "" {
		secretKey := storage.ProviderAPIKeyName(pid)
		apiKey, err := r.store.Get(secretKey)
		if err != nil {
			if !errors.Is(err, sdk.ErrSecretNotFound) {
				return nil, fmt.Errorf("resolve secret %q: %w", secretKey, err)
			}
		} else if trimmed := strings.TrimSpace(apiKey); trimmed != "" {
			headers["Authorization"] = "Bearer " + trimmed
		}
	}

	if r.cfgMgr != nil && pid != "" {
		if providerCfg, ok := findProviderConfig(r.cfgMgr.Current(), pid); ok {
			for rawKey, val := range providerCfg.ExtraHeaders {
				key := strings.TrimSpace(rawKey)
				if key == "" {
					continue
				}
				if strings.EqualFold(key, "Authorization") {
					if strings.TrimSpace(val) == "" {
						// Do not clobber an Authorization header resolved from SecretStore.
						continue
					}
					deleteHeaderFold(headers, "Authorization")
					headers[key] = val
					continue
				}
				headers[key] = val
			}
		}
	}

	return &sdk.Credentials{Headers: headers}, nil
}

func findProviderConfig(cfg *config.EffectiveConfig, providerID string) (config.ModelProviderConfig, bool) {
	if cfg == nil || providerID == "" {
		return config.ModelProviderConfig{}, false
	}
	for _, p := range cfg.Models.Providers {
		if p.ID == providerID {
			return p, true
		}
	}
	return config.ModelProviderConfig{}, false
}

func deleteHeaderFold(headers map[string]string, target string) {
	for k := range headers {
		if strings.EqualFold(k, target) {
			delete(headers, k)
		}
	}
}
