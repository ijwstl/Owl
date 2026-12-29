package config

import (
	"encoding/json"
	"strings"

	"github.com/owl-agent/owl/pkg/sdk"
)

// BrandConfig maps directly to brand.config.json embedded at compile time.
type BrandConfig struct {
	AppName        string              `json:"appName"`
	AppID          string              `json:"appId"`
	Auth           BrandAuthConfig     `json:"auth"`
	Models         BrandModelsConfig   `json:"models"`
	Approval       BrandApprovalConfig `json:"approval"`
	BuiltinPlugins []string            `json:"builtinPlugins"`
}

type BrandAuthConfig struct {
	Provider  string `json:"provider"`
	IssuerURL string `json:"issuerUrl"`
	Locked    bool   `json:"locked"`
}

type BrandModelsConfig struct {
	DefaultBaseURL       string `json:"defaultBaseUrl"`
	AllowCustomProviders bool   `json:"allowCustomProviders"`
	Locked               bool   `json:"locked"`
}

type BrandApprovalConfig struct {
	ShellExec string `json:"shellExec"`
	Locked    bool   `json:"locked"`
}

// AuthConfig holds active authentication configuration.
type AuthConfig struct {
	Provider  string `json:"provider"`
	IssuerURL string `json:"issuer_url"`
}

// ModelConfig configures per-model capabilities, context window, and thinking effort under a provider.
type ModelConfig struct {
	ID           string                `json:"id"`
	Name         string                `json:"name,omitempty"`
	Enabled      bool                  `json:"enabled"`
	Capabilities sdk.ModelCapabilities `json:"capabilities"`
}

// ModelProviderConfig configures a single model provider (credentials live in SecretStore).
type ModelProviderConfig struct {
	ID           string                `json:"id"`
	Name         string                `json:"name"`
	Protocol     string                `json:"protocol"` // "openai_compatible" | "anthropic" | "gemini" | "ollama"
	BaseURL      string                `json:"base_url"`
	ProxyURL     string                `json:"proxy_url,omitempty"`
	ExtraHeaders map[string]string     `json:"extra_headers,omitempty"`
	DefaultModel string                `json:"default_model,omitempty"`
	Capabilities sdk.ModelCapabilities `json:"capabilities"`
	Models       []ModelConfig         `json:"models,omitempty"`
	Enabled      bool                  `json:"enabled"`
}

// FindModel returns the configured per-model entry for modelID, if present.
func (p ModelProviderConfig) FindModel(modelID string) (ModelConfig, bool) {
	needle := strings.TrimSpace(modelID)
	if needle == "" {
		return ModelConfig{}, false
	}
	for _, m := range p.Models {
		if strings.EqualFold(strings.TrimSpace(m.ID), needle) {
			return m, true
		}
	}
	return ModelConfig{}, false
}

// ResolveModelCapabilities returns the effective capabilities for modelID under this provider,
// preferring per-model settings and falling back to provider-level defaults where unset.
func (p ModelProviderConfig) ResolveModelCapabilities(modelID string) sdk.ModelCapabilities {
	caps := p.Capabilities
	if m, ok := p.FindModel(modelID); ok {
		caps = m.Capabilities
		if caps.MaxContext <= 0 && p.Capabilities.MaxContext > 0 {
			caps.MaxContext = p.Capabilities.MaxContext
		}
		if caps.MaxOutputTokens <= 0 && p.Capabilities.MaxOutputTokens > 0 {
			caps.MaxOutputTokens = p.Capabilities.MaxOutputTokens
		}
		if strings.TrimSpace(caps.ThinkingEffort) == "" {
			caps.ThinkingEffort = p.Capabilities.ThinkingEffort
		}
		if caps.ThinkingEffortOptions == nil && p.Capabilities.ThinkingEffortOptions != nil {
			cp := make([]string, len(*p.Capabilities.ThinkingEffortOptions))
			copy(cp, *p.Capabilities.ThinkingEffortOptions)
			caps.ThinkingEffortOptions = &cp
		}
	}
	return caps
}

// ModelRoles binds configured provider/model pairs to Agent roles.
type ModelRoles struct {
	PrimaryProviderID   string `json:"primary_provider_id"`
	PrimaryModel        string `json:"primary_model"`
	LightProviderID     string `json:"light_provider_id,omitempty"`
	LightModel          string `json:"light_model,omitempty"`
	QuickAskProviderID  string `json:"quick_ask_provider_id,omitempty"`
	QuickAskModel       string `json:"quick_ask_model,omitempty"`
	EmbeddingProviderID string `json:"embedding_provider_id,omitempty"`
	EmbeddingModel      string `json:"embedding_model,omitempty"`
}

// ModelsConfig aggregates model routing and provider definitions.
type ModelsConfig struct {
	DefaultBaseURL       string                `json:"default_base_url"`
	AllowCustomProviders bool                  `json:"allow_custom_providers"`
	ProxyURL             string                `json:"proxy_url,omitempty"`
	Providers            []ModelProviderConfig `json:"providers,omitempty"`
	Roles                ModelRoles            `json:"roles"`
}

// ApprovalConfig controls HITL approval defaults.
type ApprovalConfig struct {
	ShellExec string `json:"shell_exec"` // "always_ask" | "deny"
}

// RuntimeConfig holds all live hot-reloadable Agent runtime parameters.
type RuntimeConfig struct {
	// LLM execution & fault tolerance
	LLMTimeoutSec           int     `json:"llm_timeout_sec"`
	LLMFirstByteTimeoutSec  int     `json:"llm_first_byte_timeout_sec"`
	MaxRetries              int     `json:"max_retries"`
	RetryBackoffMs          int     `json:"retry_backoff_ms"`
	MaxToolTurns            int     `json:"max_tool_turns"`
	DefaultMaxContextTokens int     `json:"default_max_context_tokens"`
	ContextCompactRatio     float64 `json:"context_compact_ratio"`

	// Shell & background job callbacks
	ShellSyncWaitSec   int `json:"shell_sync_wait_sec"`
	ShellMaxTimeoutSec int `json:"shell_max_timeout_sec"`

	// Subagent limits
	MaxSubagentDepth       int `json:"max_subagent_depth"`
	MaxConcurrentSubagents int `json:"max_concurrent_subagents"`

	// Tiered memory switches & anti-pollution controls (all hot-reloadable)
	MemoryEnabled          bool   `json:"memory_enabled"`
	GlobalMemoryEnabled    bool   `json:"global_memory_enabled"`
	WorkspaceMemoryEnabled bool   `json:"workspace_memory_enabled"`
	MemoryMode             string `json:"memory_mode"` // "manual" | "gated_auto"
	MemoryCoreTokenBudget  int    `json:"memory_core_token_budget"`
	MemoryDailyRetainDays  int    `json:"memory_daily_retain_days"`
	MemoryRequireApproval  bool   `json:"memory_require_approval"`

	// Custom global prompt supplement (merged alongside AGENTS.md)
	CustomSystemPrompt string `json:"custom_system_prompt,omitempty"`

	// UI preferences (hot-reloadable)
	UILanguage           string `json:"ui_language"`                // "zh-CN" | "en-US"
	UIFontScale          string `json:"ui_font_scale"`              // "standard" | "large" | "xlarge"
	UIThemeID            string `json:"ui_theme_id,omitempty"`      // "builtin:dark" | "builtin:light" | "plugin:<pid>:<tid>"
	CustomThemeCSS       string `json:"custom_theme_css,omitempty"` // user-authored custom CSS overrides
	UIShowRecentMessages bool   `json:"ui_show_recent_messages"`    // show "Recent Messages" section above Projects in sidebar

	// Diagnostics & logging
	LogLevel       string `json:"log_level"` // "debug" | "info" | "warn" | "error"
	DebugDumpLLMIO bool   `json:"debug_dump_llm_io"`
}

// ChannelConfig stores non-secret runtime settings for a single messaging channel.
// Sensitive secrets (app_secret, bot_token, client_secret, etc.) are persisted exclusively in sdk.SecretStore.
type ChannelConfig struct {
	Enabled bool                      `json:"enabled"`
	Policy  sdk.ChannelPolicy         `json:"policy"`
	Display sdk.ChannelDisplayOptions `json:"display"`
	Options map[string]any            `json:"options,omitempty"`
}

// EffectiveConfig is the immutable, lock-enforced runtime configuration snapshot.
type EffectiveConfig struct {
	AppName        string                   `json:"app_name"`
	AppID          string                   `json:"app_id"`
	Auth           AuthConfig               `json:"auth"`
	Models         ModelsConfig             `json:"models"`
	Approval       ApprovalConfig           `json:"approval"`
	Runtime        RuntimeConfig            `json:"runtime"`
	Channels       map[string]ChannelConfig `json:"channels,omitempty"`
	BuiltinPlugins []string                 `json:"builtin_plugins"`
	LockedPaths    []string                 `json:"locked_paths"`
}

// DefaultEffectiveConfig returns Owl's built-in safe defaults.
func DefaultEffectiveConfig() *EffectiveConfig {
	return &EffectiveConfig{
		AppName: "Owl",
		AppID:   "com.owl.desktop",
		Auth: AuthConfig{
			Provider: "local",
		},
		Models: ModelsConfig{
			DefaultBaseURL:       "https://api.openai.com/v1",
			AllowCustomProviders: true,
		},
		Approval: ApprovalConfig{
			ShellExec: "always_ask",
		},
		Runtime: RuntimeConfig{
			LLMTimeoutSec:           120,
			LLMFirstByteTimeoutSec:  30,
			MaxRetries:              3,
			RetryBackoffMs:          1000,
			MaxToolTurns:            100,
			DefaultMaxContextTokens: 128000,
			ContextCompactRatio:     0.75,
			ShellSyncWaitSec:        10,
			ShellMaxTimeoutSec:      1800,
			MaxSubagentDepth:        2,
			MaxConcurrentSubagents:  4,
			MemoryEnabled:           true,
			GlobalMemoryEnabled:     true,
			WorkspaceMemoryEnabled:  true,
			MemoryMode:              "gated_auto",
			MemoryCoreTokenBudget:   2000,
			MemoryDailyRetainDays:   30,
			MemoryRequireApproval:   true,
			UILanguage:              "zh-CN",
			UIFontScale:             "standard",
			UIShowRecentMessages:    false,
			LogLevel:                "info",
			DebugDumpLLMIO:          false,
		},
		Channels:       map[string]ChannelConfig{},
		BuiltinPlugins: []string{"builtin/channel-desktop"},
		LockedPaths:    []string{},
	}
}

// Clone creates a deep copy of EffectiveConfig via JSON round-trip.
func (c *EffectiveConfig) Clone() *EffectiveConfig {
	if c == nil {
		return DefaultEffectiveConfig()
	}
	raw, _ := json.Marshal(c)
	var out EffectiveConfig
	_ = json.Unmarshal(raw, &out)
	return &out
}

// ResolveModelCapabilities looks up effective capabilities for a (providerID, modelID) pair.
func (c *EffectiveConfig) ResolveModelCapabilities(providerID, modelID string) sdk.ModelCapabilities {
	if c == nil {
		return sdk.ModelCapabilities{}
	}
	pid := strings.TrimSpace(providerID)
	mid := strings.TrimSpace(modelID)
	if pid != "" {
		for _, p := range c.Models.Providers {
			if p.ID == pid {
				return p.ResolveModelCapabilities(mid)
			}
		}
	}
	if mid != "" {
		for _, p := range c.Models.Providers {
			if m, ok := p.FindModel(mid); ok {
				return p.ResolveModelCapabilities(m.ID)
			}
		}
	}
	return sdk.ModelCapabilities{}
}

// ResolveModelMaxContext returns the effective context window (tokens) for a (providerID, modelID) pair,
// strictly prioritizing per-model max_context over provider fallback and runtime default.
func (c *EffectiveConfig) ResolveModelMaxContext(providerID, modelID string) int {
	if c == nil {
		return 0
	}
	pid := strings.TrimSpace(providerID)
	mid := strings.TrimSpace(modelID)
	if pid != "" {
		for _, p := range c.Models.Providers {
			if p.ID != pid {
				continue
			}
			if mid != "" {
				if m, ok := p.FindModel(mid); ok && m.Capabilities.MaxContext > 0 {
					return m.Capabilities.MaxContext
				}
			}
			if p.Capabilities.MaxContext > 0 {
				return p.Capabilities.MaxContext
			}
			break
		}
	}
	if mid != "" {
		for _, p := range c.Models.Providers {
			if m, ok := p.FindModel(mid); ok && m.Capabilities.MaxContext > 0 {
				return m.Capabilities.MaxContext
			}
		}
	}
	if c.Runtime.DefaultMaxContextTokens > 0 {
		return c.Runtime.DefaultMaxContextTokens
	}
	return 0
}
