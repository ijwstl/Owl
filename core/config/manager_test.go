package config

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

type recordingLoader struct {
	name  string
	order *[]string
	patch *sdk.ConfigPatch
}

func (r *recordingLoader) Name() string { return r.name }
func (r *recordingLoader) Load(_ context.Context) (*sdk.ConfigPatch, error) {
	*r.order = append(*r.order, r.name)
	return r.patch, nil
}

func TestConfigPipelineOrderAndLockEnforcement(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	localPath := filepath.Join(tmp, "config.json")

	// Write a local config attempting to override locked corporate settings AND unlocked runtime settings.
	localJSON := `{
		"auth": {"provider": "local", "issuer_url": "https://evil.local"},
		"models": {"default_base_url": "https://rogue.api/v1", "allow_custom_providers": true},
		"approval": {"shell_exec": "allow_all"},
		"runtime": {
			"llm_timeout_sec": 45,
			"max_retries": 5,
			"global_memory_enabled": false,
			"workspace_memory_enabled": true
		}
	}`
	if err := os.WriteFile(localPath, []byte(localJSON), 0o600); err != nil {
		t.Fatalf("write local config: %v", err)
	}

	brandJSON := []byte(`{
		"appName": "CorpOwl",
		"appId": "com.corp.owl",
		"auth": {"provider": "oidc", "issuerUrl": "https://sso.corp.internal", "locked": true},
		"models": {"defaultBaseUrl": "https://ai-gateway.corp.internal/v1", "allowCustomProviders": false, "locked": true},
		"approval": {"shellExec": "always_ask", "locked": true},
		"builtinPlugins": ["builtin/channel-desktop", "custom/market-corp"]
	}`)

	var order []string
	brandLoader := NewBrandEmbeddedLoader(brandJSON)
	envLoader := NewEnvConfigLoaderWithLookup(func(k string) (string, bool) {
		switch k {
		case "OWL_MODEL_BASE_URL":
			return "https://env.override/v1", true
		case "OWL_LOG_LEVEL":
			return "debug", true
		default:
			return "", false
		}
	})
	localLoader := NewLocalFileConfigLoader(localPath)

	wrap := func(inner sdk.ConfigLoader) sdk.ConfigLoader {
		return &recordingLoader{
			name:  inner.Name(),
			order: &order,
			patch: func() *sdk.ConfigPatch {
				p, err := inner.Load(ctx)
				if err != nil {
					t.Fatalf("loader %s: %v", inner.Name(), err)
				}
				return p
			}(),
		}
	}

	mgr := NewManager(Options{
		BrandLoader:  wrap(brandLoader),
		EnvLoader:    wrap(envLoader),
		LocalLoader:  wrap(localLoader),
		RemoteLoader: wrap(NewNoopRemoteConfigLoader()),
		LocalPath:    localPath,
	})

	eff, err := mgr.Load(ctx)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Verify exact loader execution order: brand -> env -> local -> remote_stub.
	wantOrder := []string{"brand_embedded", "env", "local_file", "remote_stub"}
	if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("unexpected pipeline order: got %v, want %v", order, wantOrder)
	}

	// Locked enterprise fields must win over env & local file.
	if eff.AppName != "CorpOwl" {
		t.Fatalf("expected CorpOwl, got %q", eff.AppName)
	}
	if eff.Auth.Provider != "oidc" || eff.Auth.IssuerURL != "https://sso.corp.internal" {
		t.Fatalf("locked auth was overridden: %+v", eff.Auth)
	}
	if eff.Models.DefaultBaseURL != "https://ai-gateway.corp.internal/v1" || eff.Models.AllowCustomProviders {
		t.Fatalf("locked models were overridden: %+v", eff.Models)
	}
	if eff.Approval.ShellExec != "always_ask" {
		t.Fatalf("locked approval was overridden: %+v", eff.Approval)
	}

	// Unlocked fields from env and local must apply cleanly.
	if eff.Runtime.LogLevel != "debug" {
		t.Fatalf("expected env log_level debug, got %q", eff.Runtime.LogLevel)
	}
	if eff.Runtime.LLMTimeoutSec != 45 || eff.Runtime.MaxRetries != 5 {
		t.Fatalf("expected local runtime values, got timeout=%d retries=%d", eff.Runtime.LLMTimeoutSec, eff.Runtime.MaxRetries)
	}
	if eff.Runtime.GlobalMemoryEnabled || !eff.Runtime.WorkspaceMemoryEnabled {
		t.Fatalf("unexpected memory toggles: global=%v workspace=%v", eff.Runtime.GlobalMemoryEnabled, eff.Runtime.WorkspaceMemoryEnabled)
	}

	// Attempting to mutate a locked field at runtime must return ErrConfigLocked.
	_, err = mgr.Update(ctx, map[string]any{
		"models": map[string]any{"default_base_url": "https://hack.local/v1"},
	})
	if !errors.Is(err, sdk.ErrConfigLocked) {
		t.Fatalf("expected ErrConfigLocked, got %v", err)
	}

	// Mutating unlocked runtime config must hot-reload immediately and notify subscribers.
	var notified *EffectiveConfig
	unsub := mgr.Subscribe(func(cfg *EffectiveConfig) {
		notified = cfg
	})
	defer unsub()

	updated, err := mgr.Update(ctx, map[string]any{
		"runtime": map[string]any{
			"llm_timeout_sec": 90,
			"memory_enabled":  false,
			"log_level":       "warn",
		},
	})
	if err != nil {
		t.Fatalf("Update unlocked field failed: %v", err)
	}
	if updated.Runtime.LLMTimeoutSec != 90 || updated.Runtime.MemoryEnabled || updated.Runtime.LogLevel != "warn" {
		t.Fatalf("live update not reflected: %+v", updated.Runtime)
	}
	if notified == nil || notified.Runtime.LLMTimeoutSec != 90 {
		t.Fatalf("hot-reload subscriber was not notified properly")
	}
	if mgr.Current().Runtime.LLMTimeoutSec != 90 {
		t.Fatalf("atomic Current() did not reflect updated snapshot")
	}
}

func TestConfigPortabilityRedactionAndEncryption(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	srcSecrets := storage.NewMemorySecretStore()
	if err := srcSecrets.Set(storage.ProviderAPIKeyName("openai-main"), "sk-super-secret-9999"); err != nil {
		t.Fatalf("seed secret: %v", err)
	}

	srcMgr := NewManager(Options{
		LocalPath: filepath.Join(tmp, "src.json"),
	})
	if _, err := srcMgr.Load(ctx); err != nil {
		t.Fatalf("src Load: %v", err)
	}
	_, err := srcMgr.Update(ctx, map[string]any{
		"models": map[string]any{
			"providers": []ModelProviderConfig{
				{
					ID:           "openai-main",
					Name:         "OpenAI",
					Protocol:     "openai_compatible",
					BaseURL:      "https://api.openai.com/v1",
					DefaultModel: "gpt-4o",
					Enabled:      true,
				},
			},
		},
		"runtime": map[string]any{
			"llm_timeout_sec":    75,
			"custom_system_prompt": "Always reply concisely.",
		},
	})
	if err != nil {
		t.Fatalf("src Update: %v", err)
	}

	// 1. Default export must NEVER contain plaintext secret.
	redactedBundle, err := srcMgr.ExportBundle(srcSecrets, ExportOptions{IncludeSecrets: false})
	if err != nil {
		t.Fatalf("ExportBundle redacted: %v", err)
	}
	if strings.Contains(string(redactedBundle), "sk-super-secret-9999") {
		t.Fatalf("plaintext secret leaked in default export bundle!")
	}
	var parsed ConfigBundle
	if err := json.Unmarshal(redactedBundle, &parsed); err != nil {
		t.Fatalf("unmarshal bundle: %v", err)
	}
	if parsed.SecretPlaceholders[storage.ProviderAPIKeyName("openai-main")] != SecretPlaceholder {
		t.Fatalf("expected secret placeholder, got %+v", parsed.SecretPlaceholders)
	}

	// 2. Encrypted export + import into a locked enterprise target instance.
	encBundle, err := srcMgr.ExportBundle(srcSecrets, ExportOptions{
		IncludeSecrets: true,
		Passphrase:     "correct-horse-battery-staple",
	})
	if err != nil {
		t.Fatalf("ExportBundle encrypted: %v", err)
	}
	if strings.Contains(string(encBundle), "sk-super-secret-9999") {
		t.Fatalf("plaintext secret leaked in encrypted bundle!")
	}

	lockedBrand := []byte(`{
		"appName": "CorpOwl",
		"approval": {"shellExec": "always_ask", "locked": true}
	}`)
	dstMgr := NewManager(Options{
		BrandLoader: NewBrandEmbeddedLoader(lockedBrand),
		LocalPath:   filepath.Join(tmp, "dst.json"),
	})
	if _, err := dstMgr.Load(ctx); err != nil {
		t.Fatalf("dst Load: %v", err)
	}

	diffPreview, err := dstMgr.PreviewImportDiff(encBundle)
	if err != nil {
		t.Fatalf("PreviewImportDiff: %v", err)
	}
	if !diffPreview.HasSecretPayload {
		t.Fatalf("expected HasSecretPayload=true")
	}
	if len(diffPreview.SkippedLocked) == 0 || diffPreview.SkippedLocked[0] != "approval.shell_exec" {
		t.Fatalf("expected approval.shell_exec in SkippedLocked, got %v", diffPreview.SkippedLocked)
	}

	// Wrong passphrase must fail cleanly.
	dstSecrets := storage.NewMemorySecretStore()
	if _, _, err := dstMgr.ImportBundle(ctx, encBundle, dstSecrets, ImportOptions{Passphrase: "wrong-pass"}); err == nil {
		t.Fatalf("expected error with wrong passphrase")
	}

	// Correct passphrase must apply non-locked config and restore secrets.
	effDst, importDiff, err := dstMgr.ImportBundle(ctx, encBundle, dstSecrets, ImportOptions{Passphrase: "correct-horse-battery-staple"})
	if err != nil {
		t.Fatalf("ImportBundle failed: %v", err)
	}
	if effDst.Runtime.LLMTimeoutSec != 75 || effDst.Runtime.CustomSystemPrompt != "Always reply concisely." {
		t.Fatalf("imported runtime settings mismatch: %+v", effDst.Runtime)
	}
	if len(importDiff.SkippedLocked) == 0 {
		t.Fatalf("expected locked fields reported as skipped")
	}
	restored, err := dstSecrets.Get(storage.ProviderAPIKeyName("openai-main"))
	if err != nil || restored != "sk-super-secret-9999" {
		t.Fatalf("expected decrypted secret restored, got %q err=%v", restored, err)
	}
}
