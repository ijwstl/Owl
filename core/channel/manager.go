package channel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/pkg/sdk"
)

// ChannelDescriptor describes a built-in or plugin-provided messaging channel.
type ChannelDescriptor struct {
	Key            string         `json:"key"`                       // e.g. "feishu", "telegram", "qq"
	ChannelID      string         `json:"channel_id"`                // canonical "channel:<key>"
	Name           string         `json:"name"`                      // display name
	Description    string         `json:"description,omitempty"`     // short summary
	Source         string         `json:"source"`                    // "builtin" | "plugin"
	PluginID       string         `json:"plugin_id,omitempty"`       // set when Source == "plugin"
	Capabilities   []string       `json:"capabilities,omitempty"`    // e.g. ["streaming", "approval_card", "media", "typing"]
	SecretFields   []string       `json:"secret_fields,omitempty"`   // fields persisted exclusively in SecretStore
	DefaultOptions map[string]any `json:"default_options,omitempty"` // default non-secret platform options
	ConfigSchema   map[string]any `json:"config_schema,omitempty"`   // optional JSON schema for dynamic UI rendering
}

// DriverDeps provides host collaborators to a built-in channel DriverFactory.
type DriverDeps struct {
	DataDir      string
	MediaDir     string
	LogMgr       *logging.Manager
	DefaultProxy string
}

// DriverFactory constructs a fresh sdk.ChannelAdapter from non-secret config + SecretStore secrets.
type DriverFactory func(deps DriverDeps, cfg config.ChannelConfig, secrets map[string]string) (sdk.ChannelAdapter, error)

// ChannelView is the sanitized, frontend-ready state of a single channel.
type ChannelView struct {
	Descriptor   ChannelDescriptor         `json:"descriptor"`
	Enabled      bool                      `json:"enabled"`
	Policy       sdk.ChannelPolicy         `json:"policy"`
	Display      sdk.ChannelDisplayOptions `json:"display"`
	Options      map[string]any            `json:"options"`
	SecretsSet   map[string]bool           `json:"secrets_set"`
	Status       sdk.ChannelStatusSnapshot `json:"status"`
	BindingCount int                       `json:"binding_count"`
}

// UpdateChannelInput updates a channel's non-secret settings and optionally sets/clears secrets.
type UpdateChannelInput struct {
	Enabled      *bool                      `json:"enabled,omitempty"`
	Policy       *sdk.ChannelPolicy         `json:"policy,omitempty"`
	Display      *sdk.ChannelDisplayOptions `json:"display,omitempty"`
	Options      map[string]any             `json:"options,omitempty"`
	Secrets      map[string]string          `json:"secrets,omitempty"`       // non-empty writes to SecretStore
	ClearSecrets []string                   `json:"clear_secrets,omitempty"` // removes specific secret keys
}

// TestChannelInput optionally supplies unsaved form values so users can test credentials before saving.
type TestChannelInput struct {
	Options map[string]any    `json:"options,omitempty"`
	Secrets map[string]string `json:"secrets,omitempty"`
}

// TestChannelResult reports the outcome of a live credential/connectivity probe.
type TestChannelResult struct {
	OK        bool           `json:"ok"`
	ChannelID string         `json:"channel_id"`
	Message   string         `json:"message,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
	LatencyMs int64          `json:"latency_ms"`
}

// BindingView enriches a persisted channel binding with human-friendly session metadata.
type BindingView struct {
	Binding
	SessionTitle  string          `json:"session_title,omitempty"`
	SessionMode   sdk.SessionMode `json:"session_mode,omitempty"`
	SessionStatus sdk.SessionStatus `json:"session_status,omitempty"`
}

// ManagerDeps bundles microkernel dependencies for the Unified Channel Manager.
type ManagerDeps struct {
	AppCtx  context.Context
	Gateway *Gateway
	Config  *config.Manager
	Secrets sdk.SecretStore
	Store   *session.Store
	Bus     *session.EventBus
	LogMgr  *logging.Manager
	DataDir string
}

type managedChannel struct {
	desc      ChannelDescriptor
	factory   DriverFactory
	pluginAdp sdk.ChannelAdapter // non-nil for external plugin-provided channels

	adapter   sdk.ChannelAdapter
	dispose   sdk.DisposeFunc
	status    sdk.ChannelStatusSnapshot
}

// Manager coordinates built-in pure-Go channels (Feishu, Telegram, QQ) and external plugin channels,
// handling SecretStore credential isolation, lifecycle supervision, ACL syncing, and live status SSE.
type Manager struct {
	appCtx  context.Context
	gateway *Gateway
	cfgMgr  *config.Manager
	secrets sdk.SecretStore
	store   *session.Store
	bus     *session.EventBus
	logMgr  *logging.Manager
	dataDir string

	mu       sync.RWMutex
	channels map[string]*managedChannel // keyed by normalized channel key (e.g. "feishu", "telegram", "qq")
	order    []string
}

// NewManager constructs a Unified Channel Manager.
func NewManager(deps ManagerDeps) *Manager {
	appCtx := deps.AppCtx
	if appCtx == nil {
		appCtx = context.Background()
	}
	return &Manager{
		appCtx:   appCtx,
		gateway:  deps.Gateway,
		cfgMgr:   deps.Config,
		secrets:  deps.Secrets,
		store:    deps.Store,
		bus:      deps.Bus,
		logMgr:   deps.LogMgr,
		dataDir:  strings.TrimSpace(deps.DataDir),
		channels: make(map[string]*managedChannel),
	}
}

// NormalizeChannelKey extracts the short key from either "feishu" or "channel:feishu".
func NormalizeChannelKey(raw string) string {
	k := strings.ToLower(strings.TrimSpace(raw))
	k = strings.TrimPrefix(k, "channel:")
	return strings.TrimSpace(k)
}

// CanonicalChannelID returns "channel:<key>".
func CanonicalChannelID(key string) string {
	k := NormalizeChannelKey(key)
	if k == "" {
		return ""
	}
	return "channel:" + k
}

func channelSecretKey(channelKey, field string) string {
	return "channel:" + NormalizeChannelKey(channelKey) + ":" + strings.TrimSpace(field)
}

// RegisterBuiltinDriver registers a pure-Go built-in channel driver (e.g. feishu, telegram, qq).
func (m *Manager) RegisterBuiltinDriver(desc ChannelDescriptor, factory DriverFactory) error {
	key := NormalizeChannelKey(desc.Key)
	if key == "" {
		return errors.New("channel manager: descriptor key must not be empty")
	}
	if factory == nil {
		return fmt.Errorf("channel manager: factory for %q must not be nil", key)
	}
	desc.Key = key
	desc.ChannelID = CanonicalChannelID(key)
	desc.Source = "builtin"

	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.channels[key]; exists {
		return fmt.Errorf("channel manager: channel %q already registered", key)
	}
	m.channels[key] = &managedChannel{
		desc:    desc,
		factory: factory,
		status: sdk.ChannelStatusSnapshot{
			ChannelID: desc.ChannelID,
			State:     sdk.ChannelStateStopped,
		},
	}
	m.order = append(m.order, key)
	return nil
}

// RegisterPluginChannel registers a channel adapter contributed by an external plugin (`channels:register`).
// Disposing the returned function cleanly stops and removes the channel from Gateway and Manager.
func (m *Manager) RegisterPluginChannel(desc ChannelDescriptor, adapter sdk.ChannelAdapter) (sdk.DisposeFunc, error) {
	if adapter == nil {
		return nil, errors.New("channel manager: plugin adapter must not be nil")
	}
	key := NormalizeChannelKey(desc.Key)
	if key == "" {
		key = NormalizeChannelKey(adapter.ID())
	}
	if key == "" || key == "desktop" {
		return nil, fmt.Errorf("channel manager: invalid plugin channel key %q", key)
	}
	desc.Key = key
	desc.ChannelID = CanonicalChannelID(key)
	desc.Source = "plugin"

	m.mu.Lock()
	if _, exists := m.channels[key]; exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("channel manager: channel %q is already registered", key)
	}
	mc := &managedChannel{
		desc:      desc,
		pluginAdp: adapter,
		status: sdk.ChannelStatusSnapshot{
			ChannelID: desc.ChannelID,
			State:     sdk.ChannelStateStopped,
		},
	}
	m.channels[key] = mc
	m.order = append(m.order, key)
	m.mu.Unlock()

	if cb, ok := adapter.(sdk.StatusCallbackChannelAdapter); ok {
		cb.SetStatusHandler(func(snap sdk.ChannelStatusSnapshot) {
			m.onAdapterStatus(key, snap)
		})
	}

	// Auto-start immediately if enabled in config (or if plugin opted in by default).
	cfg := m.effectiveChannelConfig(key, desc)
	if cfg.Enabled {
		if err := m.StartChannel(m.appCtx, key); err != nil {
			m.logger(m.appCtx).Warn("plugin channel failed to auto-start",
				slog.String("channel", key),
				slog.String("error", err.Error()),
			)
		}
	} else {
		m.emitChannelUpdated(key)
	}

	var once sync.Once
	return func() error {
		var stopErr error
		once.Do(func() {
			stopErr = m.StopChannel(context.Background(), key)
			m.mu.Lock()
			if cur, ok := m.channels[key]; ok && cur == mc {
				delete(m.channels, key)
				nextOrder := make([]string, 0, len(m.order))
				for _, k := range m.order {
					if k != key {
						nextOrder = append(nextOrder, k)
					}
				}
				m.order = nextOrder
			}
			m.mu.Unlock()
			m.emitChannelUpdated(key)
		})
		return stopErr
	}, nil
}

// StartEnabled starts every registered channel whose persisted config has Enabled == true.
// Failures are logged and stored on channel status without aborting kernel startup.
func (m *Manager) StartEnabled(ctx context.Context) {
	if ctx == nil {
		ctx = m.appCtx
	}
	m.mu.RLock()
	keys := append([]string(nil), m.order...)
	m.mu.RUnlock()

	for _, key := range keys {
		m.mu.RLock()
		mc := m.channels[key]
		m.mu.RUnlock()
		if mc == nil {
			continue
		}
		cfg := m.effectiveChannelConfig(key, mc.desc)
		if !cfg.Enabled {
			continue
		}
		if err := m.StartChannel(ctx, key); err != nil {
			m.logger(ctx).Warn("failed to start enabled channel on boot",
				slog.String("channel", key),
				slog.String("error", err.Error()),
			)
		}
	}
}

// StartChannel starts (or restarts) a single channel and attaches it to Gateway.
func (m *Manager) StartChannel(ctx context.Context, rawKey string) error {
	if ctx == nil {
		ctx = m.appCtx
	}
	key := NormalizeChannelKey(rawKey)

	m.mu.RLock()
	mc, ok := m.channels[key]
	m.mu.RUnlock()
	if !ok || mc == nil {
		return fmt.Errorf("%w: channel %q", sdk.ErrNotFound, key)
	}

	// Stop existing running instance cleanly first.
	_ = m.StopChannel(ctx, key)

	cfg := m.effectiveChannelConfig(key, mc.desc)
	secrets := m.readChannelSecrets(key, mc.desc.SecretFields)

	var adapter sdk.ChannelAdapter
	var err error
	if mc.factory != nil {
		mediaDir := ""
		if m.dataDir != "" {
			mediaDir = filepath.Join(m.dataDir, "channel-media", key)
			_ = os.MkdirAll(mediaDir, 0o700)
		}
		defaultProxy := ""
		if m.cfgMgr != nil {
			if eff := m.cfgMgr.Current(); eff != nil {
				defaultProxy = strings.TrimSpace(eff.Models.ProxyURL)
			}
		}
		adapter, err = mc.factory(DriverDeps{
			DataDir:      m.dataDir,
			MediaDir:     mediaDir,
			LogMgr:       m.logMgr,
			DefaultProxy: defaultProxy,
		}, cfg, secrets)
		if err != nil {
			m.setStatusError(key, mc.desc.ChannelID, err)
			return err
		}
	} else if mc.pluginAdp != nil {
		adapter = mc.pluginAdp
		if configurable, ok := adapter.(sdk.ConfigurableChannelAdapter); ok {
			configurable.ConfigureChannel(cfg.Options, secrets)
		}
	} else {
		return fmt.Errorf("channel manager: channel %q has no driver", key)
	}

	if cb, ok := adapter.(sdk.StatusCallbackChannelAdapter); ok {
		cb.SetStatusHandler(func(snap sdk.ChannelStatusSnapshot) {
			m.onAdapterStatus(key, snap)
		})
	}

	m.setStatus(key, sdk.ChannelStatusSnapshot{
		ChannelID: mc.desc.ChannelID,
		State:     sdk.ChannelStateConnecting,
	})

	if m.gateway != nil {
		m.gateway.SetChannelPolicy(mc.desc.ChannelID, cfg.Policy)
		m.gateway.SetChannelDisplay(mc.desc.ChannelID, cfg.Display)
		runCtx := m.appCtx
		if runCtx == nil {
			runCtx = context.Background()
		}
		dispose, regErr := m.gateway.RegisterAdapter(runCtx, adapter)
		if regErr != nil {
			m.setStatusError(key, mc.desc.ChannelID, regErr)
			return regErr
		}
		m.mu.Lock()
		mc.adapter = adapter
		mc.dispose = dispose
		if rep, ok := adapter.(sdk.StatusReportingChannelAdapter); ok {
			snap := rep.Status()
			if snap.ChannelID == "" {
				snap.ChannelID = mc.desc.ChannelID
			}
			mc.status = snap
		} else {
			mc.status = sdk.ChannelStatusSnapshot{
				ChannelID:   mc.desc.ChannelID,
				State:       sdk.ChannelStateConnected,
				ConnectedAt: time.Now().UnixMilli(),
			}
		}
		m.mu.Unlock()
		m.emitChannelUpdated(key)
	}

	return nil
}

// StopChannel stops a running channel and unregisters it from Gateway.
func (m *Manager) StopChannel(_ context.Context, rawKey string) error {
	key := NormalizeChannelKey(rawKey)

	m.mu.Lock()
	mc, ok := m.channels[key]
	if !ok || mc == nil {
		m.mu.Unlock()
		return fmt.Errorf("%w: channel %q", sdk.ErrNotFound, key)
	}
	dispose := mc.dispose
	mc.dispose = nil
	mc.adapter = nil
	channelID := mc.desc.ChannelID
	m.mu.Unlock()

	var stopErr error
	if dispose != nil {
		stopErr = dispose()
	}
	if m.gateway != nil {
		m.gateway.ClearChannelRuntime(channelID)
	}

	m.setStatus(key, sdk.ChannelStatusSnapshot{
		ChannelID: channelID,
		State:     sdk.ChannelStateStopped,
	})
	return stopErr
}

// UpdateChannel persists non-secret config in ConfigManager and secrets in SecretStore,
// then starts, restarts, or stops the channel according to Enabled.
func (m *Manager) UpdateChannel(ctx context.Context, rawKey string, in UpdateChannelInput) (*ChannelView, error) {
	if ctx == nil {
		ctx = m.appCtx
	}
	key := NormalizeChannelKey(rawKey)

	m.mu.RLock()
	mc, ok := m.channels[key]
	m.mu.RUnlock()
	if !ok || mc == nil {
		return nil, fmt.Errorf("%w: channel %q", sdk.ErrNotFound, key)
	}

	cur := m.effectiveChannelConfig(key, mc.desc)
	if in.Enabled != nil {
		cur.Enabled = *in.Enabled
	}
	if in.Policy != nil {
		cur.Policy = *in.Policy
	}
	if in.Display != nil {
		cur.Display = *in.Display
	}
	if in.Options != nil {
		if cur.Options == nil {
			cur.Options = map[string]any{}
		}
		secretSet := toStringSet(mc.desc.SecretFields)
		for k, v := range in.Options {
			// Guardrail: never allow declared secret fields into non-secret config.json.
			if secretSet[k] {
				continue
			}
			cur.Options[k] = v
		}
	}

	// Store/clear secrets in SecretStore first.
	if m.secrets != nil {
		for _, field := range in.ClearSecrets {
			field = strings.TrimSpace(field)
			if field == "" {
				continue
			}
			_ = m.secrets.Delete(channelSecretKey(key, field))
		}
		for field, val := range in.Secrets {
			field = strings.TrimSpace(field)
			val = strings.TrimSpace(val)
			if field == "" || val == "" {
				continue
			}
			if err := m.secrets.Set(channelSecretKey(key, field), val); err != nil {
				return nil, fmt.Errorf("channel manager: save secret %s.%s: %w", key, field, err)
			}
		}
	}

	// Persist non-secret channel config into ConfigManager.
	if m.cfgMgr != nil {
		if _, err := m.cfgMgr.Update(ctx, map[string]any{
			"channels": map[string]any{
				key: cur,
			},
		}); err != nil {
			return nil, err
		}
	}

	// Reconcile running state.
	if cur.Enabled {
		// Start/restart with updated credentials & options. Failure is recorded in status
		// while still returning the saved ChannelView so UI shows the exact connection error.
		if err := m.StartChannel(ctx, key); err != nil {
			m.logger(ctx).Warn("channel restart after config update failed",
				slog.String("channel", key),
				slog.String("error", err.Error()),
			)
		}
	} else {
		_ = m.StopChannel(ctx, key)
	}

	return m.GetChannel(ctx, key)
}

// TestChannel probes credentials and platform connectivity without requiring the channel to be running.
func (m *Manager) TestChannel(ctx context.Context, rawKey string, in TestChannelInput) (*TestChannelResult, error) {
	if ctx == nil {
		ctx = m.appCtx
	}
	key := NormalizeChannelKey(rawKey)
	start := time.Now()

	m.mu.RLock()
	mc, ok := m.channels[key]
	m.mu.RUnlock()
	if !ok || mc == nil {
		return nil, fmt.Errorf("%w: channel %q", sdk.ErrNotFound, key)
	}

	cfg := m.effectiveChannelConfig(key, mc.desc)
	if len(in.Options) > 0 {
		merged := map[string]any{}
		for k, v := range cfg.Options {
			merged[k] = v
		}
		for k, v := range in.Options {
			merged[k] = v
		}
		cfg.Options = merged
	}
	secrets := m.readChannelSecrets(key, mc.desc.SecretFields)
	for k, v := range in.Secrets {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			secrets[k] = trimmed
		}
	}

	var testable sdk.TestableChannelAdapter
	if mc.factory != nil {
		defaultProxy := ""
		if m.cfgMgr != nil {
			if eff := m.cfgMgr.Current(); eff != nil {
				defaultProxy = strings.TrimSpace(eff.Models.ProxyURL)
			}
		}
		adp, err := mc.factory(DriverDeps{
			DataDir:      m.dataDir,
			LogMgr:       m.logMgr,
			DefaultProxy: defaultProxy,
		}, cfg, secrets)
		if err != nil {
			return &TestChannelResult{
				OK:        false,
				ChannelID: mc.desc.ChannelID,
				Message:   err.Error(),
				LatencyMs: time.Since(start).Milliseconds(),
			}, nil
		}
		if t, ok := adp.(sdk.TestableChannelAdapter); ok {
			testable = t
		}
	} else if mc.pluginAdp != nil {
		if configurable, ok := mc.pluginAdp.(sdk.ConfigurableChannelAdapter); ok {
			configurable.ConfigureChannel(cfg.Options, secrets)
		}
		if t, ok := mc.pluginAdp.(sdk.TestableChannelAdapter); ok {
			testable = t
		}
	}

	if testable == nil {
		return &TestChannelResult{
			OK:        false,
			ChannelID: mc.desc.ChannelID,
			Message:   "channel does not support connectivity testing",
			LatencyMs: time.Since(start).Milliseconds(),
		}, nil
	}

	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	details, err := testable.TestConnection(probeCtx)
	if err != nil {
		return &TestChannelResult{
			OK:        false,
			ChannelID: mc.desc.ChannelID,
			Message:   err.Error(),
			Details:   details,
			LatencyMs: time.Since(start).Milliseconds(),
		}, nil
	}
	return &TestChannelResult{
		OK:        true,
		ChannelID: mc.desc.ChannelID,
		Message:   "connected",
		Details:   details,
		LatencyMs: time.Since(start).Milliseconds(),
	}, nil
}

// ListChannels returns all registered channels (built-in + plugin) with sanitized config and live status.
func (m *Manager) ListChannels(ctx context.Context) ([]ChannelView, error) {
	if ctx == nil {
		ctx = m.appCtx
	}
	m.mu.RLock()
	keys := append([]string(nil), m.order...)
	m.mu.RUnlock()

	out := make([]ChannelView, 0, len(keys))
	for _, key := range keys {
		view, err := m.GetChannel(ctx, key)
		if err == nil && view != nil {
			out = append(out, *view)
		}
	}
	return out, nil
}

// GetChannel returns the sanitized view for a single channel.
func (m *Manager) GetChannel(ctx context.Context, rawKey string) (*ChannelView, error) {
	if ctx == nil {
		ctx = m.appCtx
	}
	key := NormalizeChannelKey(rawKey)

	m.mu.RLock()
	mc, ok := m.channels[key]
	if !ok || mc == nil {
		m.mu.RUnlock()
		return nil, fmt.Errorf("%w: channel %q", sdk.ErrNotFound, key)
	}
	desc := mc.desc
	status := mc.status
	adapter := mc.adapter
	m.mu.RUnlock()

	if adapter != nil {
		if rep, ok := adapter.(sdk.StatusReportingChannelAdapter); ok {
			snap := rep.Status()
			if snap.ChannelID == "" {
				snap.ChannelID = desc.ChannelID
			}
			status = snap
		}
	}

	cfg := m.effectiveChannelConfig(key, desc)
	secretsSet := make(map[string]bool, len(desc.SecretFields))
	for _, field := range desc.SecretFields {
		val := ""
		if m.secrets != nil {
			if s, err := m.secrets.Get(channelSecretKey(key, field)); err == nil {
				val = strings.TrimSpace(s)
			}
		}
		secretsSet[field] = val != ""
	}

	bindingCount := 0
	if m.gateway != nil && m.gateway.Bindings() != nil {
		if list, err := m.gateway.Bindings().ListByChannel(ctx, desc.ChannelID); err == nil {
			bindingCount = len(list)
		}
	}

	opts := map[string]any{}
	for k, v := range desc.DefaultOptions {
		opts[k] = v
	}
	for k, v := range cfg.Options {
		opts[k] = v
	}

	return &ChannelView{
		Descriptor:   desc,
		Enabled:      cfg.Enabled,
		Policy:       cfg.Policy,
		Display:      cfg.Display,
		Options:      opts,
		SecretsSet:   secretsSet,
		Status:       status,
		BindingCount: bindingCount,
	}, nil
}

// ListBindings returns all active chat-to-session bindings for a channel.
func (m *Manager) ListBindings(ctx context.Context, rawKey string) ([]BindingView, error) {
	if ctx == nil {
		ctx = m.appCtx
	}
	if m.gateway == nil || m.gateway.Bindings() == nil {
		return []BindingView{}, nil
	}
	channelID := CanonicalChannelID(rawKey)
	bindings, err := m.gateway.Bindings().ListByChannel(ctx, channelID)
	if err != nil {
		return nil, err
	}

	out := make([]BindingView, 0, len(bindings))
	for _, b := range bindings {
		bv := BindingView{Binding: b}
		if m.store != nil {
			if sess, sErr := m.store.GetSession(ctx, b.SessionID); sErr == nil && sess != nil {
				bv.SessionTitle = sess.Title
				bv.SessionMode = sess.Mode
				bv.SessionStatus = sess.Status
			}
		}
		out = append(out, bv)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	return out, nil
}

// DeleteBinding removes an IM chat binding so the next message starts fresh.
func (m *Manager) DeleteBinding(ctx context.Context, rawKey, externalChatID string) error {
	if ctx == nil {
		ctx = m.appCtx
	}
	if m.gateway == nil || m.gateway.Bindings() == nil {
		return errors.New("channel manager: bindings store unavailable")
	}
	key := NormalizeChannelKey(rawKey)
	if err := m.gateway.Bindings().Delete(ctx, CanonicalChannelID(key), externalChatID); err != nil {
		return err
	}
	m.emitChannelUpdated(key)
	return nil
}

// Close gracefully stops all managed channels.
func (m *Manager) Close() error {
	m.mu.RLock()
	keys := append([]string(nil), m.order...)
	m.mu.RUnlock()

	var firstErr error
	for _, key := range keys {
		if err := m.StopChannel(context.Background(), key); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (m *Manager) effectiveChannelConfig(key string, desc ChannelDescriptor) config.ChannelConfig {
	cfg := config.ChannelConfig{
		Enabled: false,
		Policy: sdk.ChannelPolicy{
			DMPolicy:       "open",
			GroupPolicy:    "open",
			RequireMention: true,
			AllowFrom:      []string{},
		},
		Display: sdk.ChannelDisplayOptions{
			ShowThinking:        false,
			ShowToolCalls:       false,
			ShowToolResults:     false,
			ToolCallMaxLength:   200,
			ToolResultMaxLength: 500,
			StreamingEnabled:    true,
		},
		Options: map[string]any{},
	}
	for k, v := range desc.DefaultOptions {
		cfg.Options[k] = v
	}

	if m.cfgMgr != nil {
		if eff := m.cfgMgr.Current(); eff != nil && eff.Channels != nil {
			if saved, ok := eff.Channels[key]; ok {
				cfg.Enabled = saved.Enabled
				if saved.Policy.DMPolicy != "" {
					cfg.Policy.DMPolicy = saved.Policy.DMPolicy
				}
				if saved.Policy.GroupPolicy != "" {
					cfg.Policy.GroupPolicy = saved.Policy.GroupPolicy
				}
				cfg.Policy.DMDisabled = saved.Policy.DMDisabled
				cfg.Policy.GroupDisabled = saved.Policy.GroupDisabled
				cfg.Policy.RequireMention = saved.Policy.RequireMention
				if saved.Policy.AllowFrom != nil {
					cfg.Policy.AllowFrom = append([]string(nil), saved.Policy.AllowFrom...)
				}
				cfg.Policy.DenyMessage = saved.Policy.DenyMessage
				cfg.Display = saved.Display
				for k, v := range saved.Options {
					cfg.Options[k] = v
				}
			}
		}
	}
	return cfg
}

func (m *Manager) readChannelSecrets(key string, fields []string) map[string]string {
	out := make(map[string]string, len(fields))
	if m.secrets == nil {
		return out
	}
	for _, f := range fields {
		if val, err := m.secrets.Get(channelSecretKey(key, f)); err == nil && strings.TrimSpace(val) != "" {
			out[f] = strings.TrimSpace(val)
		}
	}
	return out
}

func (m *Manager) onAdapterStatus(key string, snap sdk.ChannelStatusSnapshot) {
	m.mu.Lock()
	mc, ok := m.channels[key]
	if ok && mc != nil {
		if snap.ChannelID == "" {
			snap.ChannelID = mc.desc.ChannelID
		}
		mc.status = snap
	}
	m.mu.Unlock()
	if ok {
		m.emitChannelUpdated(key)
	}
}

func (m *Manager) setStatus(key string, snap sdk.ChannelStatusSnapshot) {
	m.mu.Lock()
	if mc, ok := m.channels[key]; ok && mc != nil {
		mc.status = snap
	}
	m.mu.Unlock()
	m.emitChannelUpdated(key)
}

func (m *Manager) setStatusError(key, channelID string, err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	m.setStatus(key, sdk.ChannelStatusSnapshot{
		ChannelID: channelID,
		State:     sdk.ChannelStateError,
		LastError: msg,
	})
}

func (m *Manager) emitChannelUpdated(key string) {
	if m.bus == nil {
		return
	}
	m.mu.RLock()
	mc := m.channels[key]
	var status sdk.ChannelStatusSnapshot
	if mc != nil {
		status = mc.status
	}
	m.mu.RUnlock()

	m.bus.Publish(session.BusEvent{
		Type: session.BusEventChannelUpdated,
		Payload: map[string]any{
			"key":    key,
			"status": status,
		},
	})
}

func (m *Manager) logger(ctx context.Context) *slog.Logger {
	if m.logMgr != nil {
		return m.logMgr.ForContext(ctx, "channel-manager")
	}
	return slog.Default().With("component", "channel-manager")
}

func toStringSet(items []string) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, it := range items {
		if trimmed := strings.TrimSpace(it); trimmed != "" {
			out[trimmed] = true
		}
	}
	return out
}
