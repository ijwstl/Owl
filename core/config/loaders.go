package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/owl-agent/owl/pkg/sdk"
)

// BrandEmbeddedLoader loads compile-time white-label defaults and locked sections
// from embedded brand.config.json bytes.
type BrandEmbeddedLoader struct {
	raw []byte
}

func NewBrandEmbeddedLoader(raw []byte) *BrandEmbeddedLoader {
	return &BrandEmbeddedLoader{raw: raw}
}

func (l *BrandEmbeddedLoader) Name() string { return "brand_embedded" }

func (l *BrandEmbeddedLoader) Load(_ context.Context) (*sdk.ConfigPatch, error) {
	if len(l.raw) == 0 {
		return &sdk.ConfigPatch{Data: map[string]any{}}, nil
	}
	var bc BrandConfig
	if err := json.Unmarshal(l.raw, &bc); err != nil {
		return nil, fmt.Errorf("parse brand.config.json: %w", err)
	}

	data := map[string]any{}
	var locked []string

	if bc.AppName != "" {
		data["app_name"] = bc.AppName
	}
	if bc.AppID != "" {
		data["app_id"] = bc.AppID
	}
	if len(bc.BuiltinPlugins) > 0 {
		data["builtin_plugins"] = bc.BuiltinPlugins
	}

	authMap := map[string]any{}
	if bc.Auth.Provider != "" {
		authMap["provider"] = bc.Auth.Provider
	}
	if bc.Auth.IssuerURL != "" {
		authMap["issuer_url"] = bc.Auth.IssuerURL
	}
	if len(authMap) > 0 {
		data["auth"] = authMap
	}
	if bc.Auth.Locked {
		locked = append(locked, "auth")
	}

	modelsMap := map[string]any{
		"allow_custom_providers": bc.Models.AllowCustomProviders,
	}
	if bc.Models.DefaultBaseURL != "" {
		modelsMap["default_base_url"] = bc.Models.DefaultBaseURL
	}
	data["models"] = modelsMap
	if bc.Models.Locked {
		locked = append(locked, "models.default_base_url", "models.allow_custom_providers")
	}

	if bc.Approval.ShellExec != "" {
		data["approval"] = map[string]any{
			"shell_exec": bc.Approval.ShellExec,
		}
	}
	if bc.Approval.Locked {
		locked = append(locked, "approval.shell_exec")
	}

	return &sdk.ConfigPatch{
		Data:        data,
		LockedPaths: locked,
	}, nil
}

// EnvConfigLoader reads OWL_* environment variables as a configuration overlay.
type EnvConfigLoader struct {
	lookup func(string) (string, bool)
}

func NewEnvConfigLoader() *EnvConfigLoader {
	return &EnvConfigLoader{lookup: os.LookupEnv}
}

func NewEnvConfigLoaderWithLookup(fn func(string) (string, bool)) *EnvConfigLoader {
	return &EnvConfigLoader{lookup: fn}
}

func (l *EnvConfigLoader) Name() string { return "env" }

func (l *EnvConfigLoader) Load(_ context.Context) (*sdk.ConfigPatch, error) {
	data := map[string]any{}
	models := map[string]any{}
	runtimeCfg := map[string]any{}

	if v, ok := l.lookup("OWL_MODEL_BASE_URL"); ok && strings.TrimSpace(v) != "" {
		models["default_base_url"] = strings.TrimSpace(v)
	}
	if v, ok := l.lookup("OWL_PROXY_URL"); ok && strings.TrimSpace(v) != "" {
		models["proxy_url"] = strings.TrimSpace(v)
	}
	if v, ok := l.lookup("OWL_LOG_LEVEL"); ok && strings.TrimSpace(v) != "" {
		runtimeCfg["log_level"] = strings.ToLower(strings.TrimSpace(v))
	}
	if v, ok := l.lookup("OWL_LLM_TIMEOUT_SEC"); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			runtimeCfg["llm_timeout_sec"] = n
		}
	}
	if v, ok := l.lookup("OWL_MAX_RETRIES"); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
			runtimeCfg["max_retries"] = n
		}
	}
	if v, ok := l.lookup("OWL_MEMORY_ENABLED"); ok {
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			runtimeCfg["memory_enabled"] = b
		}
	}
	if v, ok := l.lookup("OWL_GLOBAL_MEMORY_ENABLED"); ok {
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			runtimeCfg["global_memory_enabled"] = b
		}
	}
	if v, ok := l.lookup("OWL_WORKSPACE_MEMORY_ENABLED"); ok {
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			runtimeCfg["workspace_memory_enabled"] = b
		}
	}

	if len(models) > 0 {
		data["models"] = models
	}
	if len(runtimeCfg) > 0 {
		data["runtime"] = runtimeCfg
	}
	return &sdk.ConfigPatch{Data: data}, nil
}

// LocalFileConfigLoader reads user local overrides from a JSON file on disk.
type LocalFileConfigLoader struct {
	path string
}

func NewLocalFileConfigLoader(path string) *LocalFileConfigLoader {
	return &LocalFileConfigLoader{path: path}
}

func (l *LocalFileConfigLoader) Name() string { return "local_file" }

func (l *LocalFileConfigLoader) Load(_ context.Context) (*sdk.ConfigPatch, error) {
	if l.path == "" {
		return &sdk.ConfigPatch{Data: map[string]any{}}, nil
	}
	raw, err := os.ReadFile(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return &sdk.ConfigPatch{Data: map[string]any{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read local config %s: %w", l.path, err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return &sdk.ConfigPatch{Data: map[string]any{}}, nil
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("parse local config %s: %w", l.path, err)
	}
	return &sdk.ConfigPatch{Data: data}, nil
}

// NoopRemoteConfigLoader is the v1.0 reserved stub for enterprise remote policy sync.
// It performs zero network calls while preserving the exact pipeline hook for enterprises
// to plug in an HTTP/gRPC policy loader in custom/.
type NoopRemoteConfigLoader struct{}

func NewNoopRemoteConfigLoader() *NoopRemoteConfigLoader {
	return &NoopRemoteConfigLoader{}
}

func (l *NoopRemoteConfigLoader) Name() string { return "remote_stub" }

func (l *NoopRemoteConfigLoader) Load(_ context.Context) (*sdk.ConfigPatch, error) {
	return nil, nil
}
