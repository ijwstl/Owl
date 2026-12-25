package plugin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/hook"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	maxCrashRestarts     = 3
	crashWindowDuration  = 60 * time.Second
	initialRestartDelay  = 500 * time.Millisecond
)

// ToastEvent is emitted when a plugin triggers host.ui.toast.
type ToastEvent struct {
	PluginID    string `json:"plugin_id"`
	Level       string `json:"level"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

// HostContextProvider supplies read-only host queries to plugins that declare session:read permission.
type HostContextProvider interface {
	ListSessionsSummary(ctx context.Context) ([]map[string]any, error)
	ListWorkspacesSummary(ctx context.Context) ([]map[string]any, error)
}

// PluginFileContent is the normalized payload returned by WorkspaceFileBridge for custom file editors.
type PluginFileContent struct {
	Path         string `json:"path"`
	RelativePath string `json:"relative_path,omitempty"`
	Name         string `json:"name"`
	Ext          string `json:"ext"`
	Content      string `json:"content,omitempty"`
	Base64       string `json:"base64,omitempty"`
	IsBinary     bool   `json:"is_binary"`
	ReadOnly     bool   `json:"read_only"`
	SizeBytes    int64  `json:"size_bytes"`
}

// WorkspaceFileBridge exposes workspace-bounded file read/save operations to custom file editor plugins
// that declare workspace:file_read / workspace:file_write and match the opened file's extension.
type WorkspaceFileBridge interface {
	ReadPluginFile(ctx context.Context, rawPath, sessionID, workspaceID string) (*PluginFileContent, error)
	WritePluginFile(ctx context.Context, rawPath, sessionID, workspaceID, content, contentBase64 string) (*PluginFileContent, error)
}

// ChannelRegistration carries metadata for a plugin-contributed channel adapter.
type ChannelRegistration struct {
	PluginID string
	Decl     ChannelDecl
	Adapter  sdk.ChannelAdapter
}

// Deps bundles microkernel collaborators for the Unified Plugin Manager.
type Deps struct {
	AppCtx           context.Context
	DB               *storage.DB
	PluginsDir       string
	DataDir          string
	ToolReg          *tools.Registry
	HookPipe         *hook.Pipeline
	MarketRegistrar  func(provider sdk.MarketCatalogProvider, pluginID string) sdk.DisposeFunc
	ChannelRegistrar func(reg ChannelRegistration) (sdk.DisposeFunc, error)
	AuditSink        sdk.AuditSink
	LogMgr           *logging.Manager
	HostContext      HostContextProvider
	FileBridge       WorkspaceFileBridge
}

type runningPlugin struct {
	manifest          *Manifest
	installPath       string
	config            map[string]any
	enabled           bool
	status            string
	lastError         string
	installedAt       int64
	updatedAt         int64
	scope             *Scope
	client            *SubprocessClient
	channelAdapter    *subprocessChannelAdapter
	registeredTools   []string
	registeredHooks   []string
	registeredMarket  string
	registeredChannel string
	themes            []ActiveTheme
	fileEditors       []ActiveFileEditor
	slots             map[string]ActiveSlot
	restartTimes      []time.Time
	restartCount      int
}

// Manager orchestrates discovery, installation, permission enforcement, bidirectional JSON-RPC
// subprocesses, PluginScope reversible rollbacks, and dynamic UI slot dispatch for all Owl plugins.
type Manager struct {
	appCtx           context.Context
	db               *storage.DB
	pluginsDir       string
	dataDir          string
	toolReg          *tools.Registry
	hookPipe         *hook.Pipeline
	marketRegistrar  func(provider sdk.MarketCatalogProvider, pluginID string) sdk.DisposeFunc
	channelRegistrar func(reg ChannelRegistration) (sdk.DisposeFunc, error)
	audit            sdk.AuditSink
	logMgr           *logging.Manager
	hostCtx          HostContextProvider
	fileBridge       WorkspaceFileBridge
	kv               *KVStore

	cbMu          sync.RWMutex
	onPluginEvent func(rec PluginRecord)
	onSlotsChange func(slots []ActiveSlot)
	onToast       func(ev ToastEvent)

	mu      sync.RWMutex
	plugins map[string]*runningPlugin
	closing bool
}

// NewManager creates a new Unified Plugin Manager.
func NewManager(deps Deps) *Manager {
	appCtx := deps.AppCtx
	if appCtx == nil {
		appCtx = context.Background()
	}
	return &Manager{
		appCtx:          appCtx,
		db:              deps.DB,
		pluginsDir:      strings.TrimSpace(deps.PluginsDir),
		dataDir:         strings.TrimSpace(deps.DataDir),
		toolReg:         deps.ToolReg,
		hookPipe:         deps.HookPipe,
		marketRegistrar:  deps.MarketRegistrar,
		channelRegistrar: deps.ChannelRegistrar,
		audit:            deps.AuditSink,
		logMgr:          deps.LogMgr,
		hostCtx:         deps.HostContext,
		fileBridge:      deps.FileBridge,
		kv:              NewKVStore(deps.DB),
		plugins:         make(map[string]*runningPlugin),
	}
}

func (m *Manager) KV() *KVStore { return m.kv }

func (m *Manager) PluginsDir() string { return m.pluginsDir }

// SetEventHandlers registers real-time UI/EventBus push hooks.
func (m *Manager) SetEventHandlers(
	onPlugin func(PluginRecord),
	onSlots func([]ActiveSlot),
	onToast func(ToastEvent),
) {
	m.cbMu.Lock()
	m.onPluginEvent = onPlugin
	m.onSlotsChange = onSlots
	m.onToast = onToast
	m.cbMu.Unlock()
}

func (m *Manager) logger(ctx context.Context) *slog.Logger {
	if m.logMgr != nil {
		return m.logMgr.ForContext(ctx, "plugin")
	}
	return slog.Default().With("component", "plugin")
}

func (m *Manager) recordAudit(ctx context.Context, pluginID, action, decision, summary string) {
	if m.audit == nil {
		return
	}
	if ctx == nil {
		ctx = m.appCtx
	}
	payloadRaw, _ := json.Marshal(map[string]string{"summary": summary})
	_ = m.audit.Record(ctx, sdk.AuditEvent{
		ID:             storage.NewID(),
		Actor:          "local",
		Source:         "plugin:" + pluginID,
		Action:         action,
		Decision:       decision,
		PayloadSummary: payloadRaw,
		CreatedAt:      time.Now().UnixMilli(),
	})
}

func (m *Manager) emitPluginUpdate(rec PluginRecord) {
	m.cbMu.RLock()
	fn := m.onPluginEvent
	m.cbMu.RUnlock()
	if fn != nil {
		fn(rec)
	}
}

func (m *Manager) emitSlotsChanged() {
	m.cbMu.RLock()
	fn := m.onSlotsChange
	m.cbMu.RUnlock()
	if fn != nil {
		fn(m.ActiveSlots())
	}
}

func (m *Manager) emitToast(ev ToastEvent) {
	m.cbMu.RLock()
	fn := m.onToast
	m.cbMu.RUnlock()
	if fn != nil {
		fn(ev)
	}
}

// IsEnabled reports whether pluginID is currently installed and enabled.
// Used by /plugins/{plugin_id}/* strict CSP asset middleware to block disabled/uninstalled plugins.
func (m *Manager) IsEnabled(pluginID string) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	rp, ok := m.plugins[strings.TrimSpace(pluginID)]
	enabled := ok && rp.enabled && (rp.status == StatusRunning || rp.status == StatusStarting)
	m.mu.RUnlock()
	return enabled
}

// LoadAll discovers plugins from SQLite and <pluginsDir>/*/plugin.json, reconciles state,
// and activates every enabled plugin cleanly.
func (m *Manager) LoadAll(ctx context.Context) error {
	if ctx == nil {
		ctx = m.appCtx
	}
	if m.pluginsDir != "" {
		_ = os.MkdirAll(m.pluginsDir, 0o755)
	}

	// 1. Load persisted plugin rows from SQLite.
	dbRows := make(map[string]*runningPlugin)
	if m.db != nil {
		rows, err := m.db.Reader().QueryContext(ctx, `
			SELECT id, install_path, manifest_json, config_json, enabled, installed_at, updated_at
			FROM plugins
		`)
		if err != nil {
			return fmt.Errorf("plugin: load plugins table: %w", err)
		}
		for rows.Next() {
			var (
				id, installPath, manifestJSON, configJSON string
				enabledInt                                int
				installedAt, updatedAt                    int64
			)
			if serr := rows.Scan(&id, &installPath, &manifestJSON, &configJSON, &enabledInt, &installedAt, &updatedAt); serr != nil {
				_ = rows.Close()
				return serr
			}
			var man Manifest
			if uerr := json.Unmarshal([]byte(manifestJSON), &man); uerr != nil || man.Validate() != nil {
				// Try reloading fresh manifest from disk if installPath exists.
				if installPath != "" {
					if diskMan, lerr := LoadManifestFile(installPath); lerr == nil {
						man = *diskMan
					} else {
						continue
					}
				} else {
					continue
				}
			}
			// Always prefer fresh manifest from disk when directory exists.
			if installPath != "" {
				if diskMan, lerr := LoadManifestFile(installPath); lerr == nil {
					man = *diskMan
				}
			}
			cfg := map[string]any{}
			if strings.TrimSpace(configJSON) != "" {
				_ = json.Unmarshal([]byte(configJSON), &cfg)
			}
			dbRows[man.ID] = &runningPlugin{
				manifest:    &man,
				installPath: installPath,
				config:      cfg,
				enabled:     enabledInt != 0,
				status:      StatusStopped,
				installedAt: installedAt,
				updatedAt:   updatedAt,
				slots:       make(map[string]ActiveSlot),
			}
		}
		_ = rows.Close()
	}

	// 2. Discover any manually dropped plugin folders under <pluginsDir>/*/plugin.json.
	if m.pluginsDir != "" {
		if entries, err := os.ReadDir(m.pluginsDir); err == nil {
			for _, ent := range entries {
				if !ent.IsDir() {
					continue
				}
				dir := filepath.Join(m.pluginsDir, ent.Name())
				man, err := LoadManifestFile(dir)
				if err != nil {
					continue
				}
				if _, exists := dbRows[man.ID]; !exists {
					now := time.Now().UnixMilli()
					rp := &runningPlugin{
						manifest:    man,
						installPath: dir,
						config:      map[string]any{},
						enabled:     true,
						status:      StatusStopped,
						installedAt: now,
						updatedAt:   now,
						slots:       make(map[string]ActiveSlot),
					}
					dbRows[man.ID] = rp
					_ = m.persistPluginRow(ctx, rp)
				}
			}
		}
	}

	m.mu.Lock()
	for id, rp := range dbRows {
		m.plugins[id] = rp
	}
	m.mu.Unlock()

	// 3. Activate all enabled plugins.
	for id, rp := range dbRows {
		if rp.enabled {
			if err := m.activatePlugin(ctx, id); err != nil {
				m.logger(ctx).Warn("failed to activate plugin on startup",
					slog.String("plugin_id", id),
					slog.String("error", err.Error()),
				)
			}
		}
	}
	m.emitSlotsChanged()
	return nil
}

func (m *Manager) persistPluginRow(ctx context.Context, rp *runningPlugin) error {
	if m.db == nil || rp == nil || rp.manifest == nil {
		return nil
	}
	if ctx == nil {
		ctx = m.appCtx
	}
	manRaw, _ := json.Marshal(rp.manifest)
	permsRaw, _ := json.Marshal(rp.manifest.Permissions)
	cfgRaw, _ := json.Marshal(rp.config)
	enabledInt := 0
	if rp.enabled {
		enabledInt = 1
	}
	_, err := m.db.Writer().ExecContext(ctx, `
		INSERT INTO plugins(
			id, name, version, description, author, runtime_kind,
			install_path, manifest_json, permissions_json, config_json,
			enabled, status, last_error, installed_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name             = excluded.name,
			version          = excluded.version,
			description      = excluded.description,
			author           = excluded.author,
			runtime_kind     = excluded.runtime_kind,
			install_path     = excluded.install_path,
			manifest_json    = excluded.manifest_json,
			permissions_json = excluded.permissions_json,
			config_json      = excluded.config_json,
			enabled          = excluded.enabled,
			status           = excluded.status,
			last_error       = excluded.last_error,
			updated_at       = excluded.updated_at
	`,
		rp.manifest.ID,
		rp.manifest.Name,
		rp.manifest.Version,
		rp.manifest.Description,
		rp.manifest.Author,
		rp.manifest.Runtime,
		rp.installPath,
		string(manRaw),
		string(permsRaw),
		string(cfgRaw),
		enabledInt,
		rp.status,
		rp.lastError,
		rp.installedAt,
		rp.updatedAt,
	)
	return err
}

func (m *Manager) snapshotLocked(rp *runningPlugin) PluginRecord {
	slots := make([]ActiveSlot, 0, len(rp.slots))
	for _, sl := range rp.slots {
		slots = append(slots, sl)
	}
	sort.Slice(slots, func(i, j int) bool {
		if slots[i].Slot != slots[j].Slot {
			return slots[i].Slot < slots[j].Slot
		}
		if slots[i].Order != slots[j].Order {
			return slots[i].Order < slots[j].Order
		}
		return slots[i].ID < slots[j].ID
	})

	perms := append([]string(nil), rp.manifest.Permissions...)
	if perms == nil {
		perms = []string{}
	}
	regTools := append([]string(nil), rp.registeredTools...)
	if regTools == nil {
		regTools = []string{}
	}
	regHooks := append([]string(nil), rp.registeredHooks...)
	if regHooks == nil {
		regHooks = []string{}
	}
	regThemes := make([]string, 0, len(rp.themes))
	for _, th := range rp.themes {
		regThemes = append(regThemes, th.Name)
	}
	regEditors := make([]string, 0, len(rp.fileEditors))
	for _, ed := range rp.fileEditors {
		regEditors = append(regEditors, fmt.Sprintf("%s (%s)", ed.Title, strings.Join(ed.Extensions, ", ")))
	}
	cfgCopy := make(map[string]any, len(rp.config))
	for k, v := range rp.config {
		cfgCopy[k] = v
	}

	pid := 0
	if rp.client != nil {
		pid = rp.client.PID()
	}

	return PluginRecord{
		ID:              rp.manifest.ID,
		Name:            rp.manifest.Name,
		Version:         rp.manifest.Version,
		Description:     rp.manifest.Description,
		Author:          rp.manifest.Author,
		RuntimeKind:     rp.manifest.Runtime,
		InstallPath:     rp.installPath,
		Permissions:     perms,
		Config:          cfgCopy,
		Enabled:         rp.enabled,
		Builtin:         rp.manifest.Runtime == RuntimeBuiltin,
		Status:          rp.status,
		LastError:       rp.lastError,
		PID:             pid,
		RestartCount:    rp.restartCount,
		RegisteredTools:       regTools,
		RegisteredHooks:       regHooks,
		RegisteredThemes:      regThemes,
		RegisteredFileEditors: regEditors,
		RegisteredMarket:      rp.registeredMarket,
		RegisteredChannel: rp.registeredChannel,
		ActiveSlots:       slots,
		InstalledAt:     rp.installedAt,
		UpdatedAt:       rp.updatedAt,
	}
}

// List returns all installed plugins sorted by install time / name.
func (m *Manager) List() []PluginRecord {
	m.mu.RLock()
	out := make([]PluginRecord, 0, len(m.plugins))
	for _, rp := range m.plugins {
		out = append(out, m.snapshotLocked(rp))
	}
	m.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].InstalledAt != out[j].InstalledAt {
			return out[i].InstalledAt < out[j].InstalledAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Get returns a single plugin record by ID.
func (m *Manager) Get(id string) (*PluginRecord, error) {
	m.mu.RLock()
	rp, ok := m.plugins[strings.TrimSpace(id)]
	if !ok {
		m.mu.RUnlock()
		return nil, fmt.Errorf("%w: plugin %s", sdk.ErrNotFound, id)
	}
	rec := m.snapshotLocked(rp)
	m.mu.RUnlock()
	return &rec, nil
}

// ActiveSlots returns all currently mounted UI slots from enabled, running plugins.
func (m *Manager) ActiveSlots() []ActiveSlot {
	m.mu.RLock()
	out := make([]ActiveSlot, 0)
	for _, rp := range m.plugins {
		if !rp.enabled || rp.status != StatusRunning {
			continue
		}
		for _, sl := range rp.slots {
			out = append(out, sl)
		}
	}
	m.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].Slot != out[j].Slot {
			return out[i].Slot < out[j].Slot
		}
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ActiveThemes returns all VS Code-style color/CSS themes contributed by enabled running plugins.
func (m *Manager) ActiveThemes() []ActiveTheme {
	m.mu.RLock()
	out := make([]ActiveTheme, 0)
	for _, rp := range m.plugins {
		if !rp.enabled || rp.status != StatusRunning {
			continue
		}
		out = append(out, rp.themes...)
	}
	m.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].Base != out[j].Base {
			return out[i].Base < out[j].Base
		}
		return out[i].FullID < out[j].FullID
	})
	return out
}

// ActiveFileEditors returns all custom file viewers/editors contributed by enabled, running plugins,
// ordered by descending Priority so specialized plugins can override lower-priority defaults.
func (m *Manager) ActiveFileEditors() []ActiveFileEditor {
	m.mu.RLock()
	out := make([]ActiveFileEditor, 0)
	for _, rp := range m.plugins {
		if !rp.enabled || rp.status != StatusRunning {
			continue
		}
		out = append(out, rp.fileEditors...)
	}
	m.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority > out[j].Priority
		}
		if out[i].PluginID != out[j].PluginID {
			return out[i].PluginID < out[j].PluginID
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// RegisterBuiltinPlugin idempotently mounts a built-in plugin into the unified plugin lifecycle,
// preserving any user-persisted enabled/disabled toggle and config from SQLite across restarts.
func (m *Manager) RegisterBuiltinPlugin(ctx context.Context, man Manifest) (*PluginRecord, error) {
	if ctx == nil {
		ctx = m.appCtx
	}
	man.Runtime = RuntimeBuiltin
	if err := man.Validate(); err != nil {
		return nil, err
	}

	now := time.Now().UnixMilli()
	m.mu.Lock()
	existing, exists := m.plugins[man.ID]
	var shouldActivate bool
	if exists {
		manCopy := man
		existing.manifest = &manCopy
		existing.updatedAt = now
		shouldActivate = existing.enabled
		_ = m.persistPluginRow(ctx, existing)
	} else {
		manCopy := man
		rp := &runningPlugin{
			manifest:    &manCopy,
			installPath: "",
			config:      map[string]any{},
			enabled:     true,
			status:      StatusStopped,
			installedAt: now,
			updatedAt:   now,
			slots:       make(map[string]ActiveSlot),
		}
		m.plugins[man.ID] = rp
		shouldActivate = true
		_ = m.persistPluginRow(ctx, rp)
	}
	m.mu.Unlock()

	if shouldActivate {
		if err := m.activatePlugin(ctx, man.ID); err != nil {
			rec, _ := m.Get(man.ID)
			return rec, err
		}
	}
	return m.Get(man.ID)
}

// Enable activates an installed plugin and persists enabled=true.
func (m *Manager) Enable(ctx context.Context, pluginID string) (*PluginRecord, error) {
	if ctx == nil {
		ctx = m.appCtx
	}
	pluginID = strings.TrimSpace(pluginID)

	m.mu.Lock()
	rp, ok := m.plugins[pluginID]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: plugin %s", sdk.ErrNotFound, pluginID)
	}
	rp.enabled = true
	rp.restartTimes = nil
	rp.restartCount = 0
	rp.updatedAt = time.Now().UnixMilli()
	m.mu.Unlock()

	if err := m.activatePlugin(ctx, pluginID); err != nil {
		rec, _ := m.Get(pluginID)
		return rec, err
	}
	m.recordAudit(ctx, pluginID, "plugin.enable", "allow", "enabled plugin "+pluginID)
	return m.Get(pluginID)
}

// Disable stops an active plugin, executes PluginScope.Dispose() for zero-residue rollback,
// and persists enabled=false.
func (m *Manager) Disable(ctx context.Context, pluginID string) (*PluginRecord, error) {
	if ctx == nil {
		ctx = m.appCtx
	}
	pluginID = strings.TrimSpace(pluginID)

	m.mu.Lock()
	rp, ok := m.plugins[pluginID]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: plugin %s", sdk.ErrNotFound, pluginID)
	}
	rp.enabled = false
	rp.status = StatusStopped
	rp.lastError = ""
	rp.updatedAt = time.Now().UnixMilli()
	scope := rp.scope
	rp.scope = nil
	rp.client = nil
	rp.registeredTools = nil
	rp.registeredHooks = nil
	rp.registeredMarket = ""
	rp.registeredChannel = ""
	rp.channelAdapter = nil
	rp.themes = nil
	rp.fileEditors = nil
	rp.slots = make(map[string]ActiveSlot)
	rec := m.snapshotLocked(rp)
	_ = m.persistPluginRow(ctx, rp)
	m.mu.Unlock()

	if scope != nil {
		_ = scope.Dispose()
	}

	m.recordAudit(ctx, pluginID, "plugin.disable", "allow", "disabled plugin "+pluginID)
	m.emitPluginUpdate(rec)
	m.emitSlotsChanged()
	return &rec, nil
}

// Restart disposes and re-activates an enabled plugin cleanly.
func (m *Manager) Restart(ctx context.Context, pluginID string) (*PluginRecord, error) {
	if ctx == nil {
		ctx = m.appCtx
	}
	pluginID = strings.TrimSpace(pluginID)
	m.mu.Lock()
	rp, ok := m.plugins[pluginID]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: plugin %s", sdk.ErrNotFound, pluginID)
	}
	rp.enabled = true
	rp.restartTimes = nil
	scope := rp.scope
	rp.scope = nil
	rp.client = nil
	rp.registeredTools = nil
	rp.registeredHooks = nil
	rp.registeredMarket = ""
	rp.registeredChannel = ""
	rp.channelAdapter = nil
	rp.themes = nil
	rp.fileEditors = nil
	rp.slots = make(map[string]ActiveSlot)
	m.mu.Unlock()

	if scope != nil {
		_ = scope.Dispose()
	}
	if err := m.activatePlugin(ctx, pluginID); err != nil {
		rec, _ := m.Get(pluginID)
		return rec, err
	}
	m.recordAudit(ctx, pluginID, "plugin.restart", "allow", "restarted plugin "+pluginID)
	return m.Get(pluginID)
}

// UpdateConfig persists updated JSON config for a plugin and restarts it if currently running.
func (m *Manager) UpdateConfig(ctx context.Context, pluginID string, cfg map[string]any) (*PluginRecord, error) {
	if ctx == nil {
		ctx = m.appCtx
	}
	pluginID = strings.TrimSpace(pluginID)
	if cfg == nil {
		cfg = map[string]any{}
	}

	m.mu.Lock()
	rp, ok := m.plugins[pluginID]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: plugin %s", sdk.ErrNotFound, pluginID)
	}
	rp.config = cfg
	rp.updatedAt = time.Now().UnixMilli()
	wasRunning := rp.enabled && rp.status == StatusRunning
	_ = m.persistPluginRow(ctx, rp)
	rec := m.snapshotLocked(rp)
	m.mu.Unlock()

	if wasRunning && rp.manifest.Runtime == RuntimeSubprocess {
		return m.Restart(ctx, pluginID)
	}
	m.emitPluginUpdate(rec)
	return &rec, nil
}

// Uninstall disables, rolls back PluginScope, purges plugin_kv, removes DB row, and deletes install dir.
func (m *Manager) Uninstall(ctx context.Context, pluginID string) error {
	if ctx == nil {
		ctx = m.appCtx
	}
	pluginID = strings.TrimSpace(pluginID)

	m.mu.Lock()
	rp, ok := m.plugins[pluginID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("%w: plugin %s", sdk.ErrNotFound, pluginID)
	}
	if rp.manifest.Runtime == RuntimeBuiltin {
		m.mu.Unlock()
		return errors.New("plugin: built-in plugins cannot be uninstalled")
	}
	delete(m.plugins, pluginID)
	scope := rp.scope
	installPath := rp.installPath
	m.mu.Unlock()

	if scope != nil {
		_ = scope.Dispose()
	}

	if m.db != nil {
		_, _ = m.db.Writer().ExecContext(ctx, `DELETE FROM plugins WHERE id = ?`, pluginID)
		_ = m.kv.PurgePlugin(ctx, pluginID)
	}

	// Only remove directories strictly inside m.pluginsDir so arbitrary paths are never deleted.
	if installPath != "" && m.pluginsDir != "" {
		absDir, err1 := filepath.Abs(installPath)
		absRoot, err2 := filepath.Abs(m.pluginsDir)
		if err1 == nil && err2 == nil && strings.HasPrefix(absDir, absRoot+string(filepath.Separator)) {
			_ = os.RemoveAll(absDir)
		}
	}

	m.recordAudit(ctx, pluginID, "plugin.uninstall", "allow", "uninstalled plugin "+pluginID)
	m.emitSlotsChanged()
	return nil
}

func (m *Manager) activatePlugin(ctx context.Context, pluginID string) error {
	m.mu.Lock()
	rp, ok := m.plugins[pluginID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("%w: plugin %s", sdk.ErrNotFound, pluginID)
	}
	oldScope := rp.scope
	rp.scope = nil
	rp.client = nil
	rp.registeredTools = nil
	rp.registeredHooks = nil
	rp.registeredMarket = ""
	rp.registeredChannel = ""
	rp.channelAdapter = nil
	rp.themes = nil
	rp.fileEditors = nil
	rp.slots = make(map[string]ActiveSlot)
	rp.status = StatusStarting
	rp.lastError = ""
	man := rp.manifest
	installPath := rp.installPath
	cfgCopy := make(map[string]any, len(rp.config))
	for k, v := range rp.config {
		cfgCopy[k] = v
	}
	m.mu.Unlock()

	if oldScope != nil {
		_ = oldScope.Dispose()
	}

	scope := NewScope(pluginID)

	failActivation := func(err error) error {
		_ = scope.Dispose()
		m.mu.Lock()
		if cur, exists := m.plugins[pluginID]; exists {
			cur.status = StatusError
			cur.lastError = err.Error()
			cur.scope = nil
			cur.client = nil
			cur.registeredTools = nil
			cur.registeredHooks = nil
			cur.registeredMarket = ""
			cur.registeredChannel = ""
			cur.channelAdapter = nil
			cur.fileEditors = nil
			cur.slots = make(map[string]ActiveSlot)
			cur.updatedAt = time.Now().UnixMilli()
			_ = m.persistPluginRow(ctx, cur)
			rec := m.snapshotLocked(cur)
			m.mu.Unlock()
			m.emitPluginUpdate(rec)
			m.emitSlotsChanged()
		} else {
			m.mu.Unlock()
		}
		return err
	}

	var client *SubprocessClient
	if man.Runtime == RuntimeSubprocess {
		c, err := StartSubprocess(pluginID, installPath, man.Entry, func(rpcCtx context.Context, method string, params json.RawMessage) (any, error) {
			return m.handleSubprocessHostCall(rpcCtx, pluginID, scope, method, params)
		})
		if err != nil {
			return failActivation(err)
		}
		client = c
		scope.OnDispose(func() error {
			c.Stop()
			return nil
		})

		initCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		var initResp map[string]any
		err = client.Call(initCtx, "plugin.init", map[string]any{
			"plugin_id":   man.ID,
			"version":     man.Version,
			"data_dir":    filepath.Join(m.dataDir, "plugin-data", man.ID),
			"config":      cfgCopy,
			"permissions": man.Permissions,
		}, &initResp)
		cancel()
		if err != nil {
			stderr := client.RecentStderr()
			if stderr != "" {
				err = fmt.Errorf("%w (stderr: %s)", err, stderr)
			}
			return failActivation(err)
		}
	}

	// Register static manifest UI slots into PluginScope.
	manifestSlots := make(map[string]ActiveSlot)
	if man.UI != nil {
		for _, sd := range man.UI.Slots {
			active := ActiveSlot{
				ID:          sd.ID,
				PluginID:    man.ID,
				Slot:        sd.Slot,
				Tier:        sd.Tier,
				Key:         sd.Key,
				Order:       sd.Order,
				Title:       sd.Title,
				Declarative: sd.Declarative,
				Iframe:      sd.Iframe,
			}
			manifestSlots[active.ID] = active
		}
	}

	// Register declared Agent tools (for subprocess plugins) into ToolRegistry via PluginScope.
	var regTools []string
	if client != nil && m.toolReg != nil && len(man.Tools) > 0 {
		for _, td := range man.Tools {
			toolInst := &subprocessTool{
				pluginID: man.ID,
				decl:     td,
				client:   client,
				audit:    m.audit,
			}
			dispose := m.toolReg.RegisterWithMeta(toolInst, tools.RegisterMeta{
				Category:    "plugin",
				SourceID:    man.ID,
				SourceName:  man.Name,
				Scope:       "global",
				DefaultRisk: td.RiskLevel,
			})
			scope.OnDispose(dispose)
			regTools = append(regTools, td.Name)
		}
	}

	// Register declared LifecycleHooks into HookPipeline via PluginScope.
	var regHooks []string
	if client != nil && m.hookPipe != nil && len(man.Hooks) > 0 {
		for _, hd := range man.Hooks {
			hInst := newSubprocessHook(man.ID, hd, client)
			dispose := m.hookPipe.Register(hInst)
			scope.OnDispose(dispose)
			regHooks = append(regHooks, hd.Name)
		}
	}

	// Register declared MarketCatalogProvider into MarketRegistry via PluginScope.
	regMarket := ""
	if client != nil && m.marketRegistrar != nil && man.Market != nil {
		mp := newSubprocessMarketProvider(man.ID, man.Market, client)
		dispose := m.marketRegistrar(mp, man.ID)
		scope.OnDispose(dispose)
		regMarket = mp.ID()
	}

	// Register declared ChannelAdapter into ChannelManager via PluginScope.
	regChannel := ""
	var chAdapter *subprocessChannelAdapter
	if client != nil && m.channelRegistrar != nil && man.Channel != nil {
		chAdapter = newSubprocessChannelAdapter(man.ID, man.Channel, client)
		dispose, chErr := m.channelRegistrar(ChannelRegistration{
			PluginID: man.ID,
			Decl:     *man.Channel,
			Adapter:  chAdapter,
		})
		if chErr != nil {
			return failActivation(chErr)
		}
		scope.OnDispose(dispose)
		regChannel = chAdapter.ID()
	}

	// Load declared VS Code-style color/CSS themes into PluginScope.
	loadedThemes := make([]ActiveTheme, 0, len(man.Themes))
	for _, td := range man.Themes {
		cssContent := ""
		if td.CSSEntry != "" && installPath != "" {
			cssPath := filepath.Join(installPath, filepath.FromSlash(td.CSSEntry))
			if rawCSS, rerr := os.ReadFile(cssPath); rerr == nil {
				if len(rawCSS) > 64*1024 {
					rawCSS = rawCSS[:64*1024]
				}
				cssContent = string(rawCSS)
			}
		}
		tokensCopy := make(map[string]string, len(td.Tokens))
		for k, v := range td.Tokens {
			tokensCopy[k] = v
		}
		loadedThemes = append(loadedThemes, ActiveTheme{
			FullID:      fmt.Sprintf("plugin:%s:%s", man.ID, td.ID),
			PluginID:    man.ID,
			PluginName:  man.Name,
			ID:          td.ID,
			Name:        td.Name,
			Base:        td.Base,
			Description: td.Description,
			Preview:     append([]string(nil), td.Preview...),
			Tokens:      tokensCopy,
			CSS:         cssContent,
		})
	}

	// Load declared custom file editors/viewers into PluginScope.
	loadedFileEditors := make([]ActiveFileEditor, 0, len(man.FileEditors))
	for _, fe := range man.FileEditors {
		loadedFileEditors = append(loadedFileEditors, ActiveFileEditor{
			ID:         fe.ID,
			PluginID:   man.ID,
			PluginName: man.Name,
			Title:      fe.Title,
			Extensions: append([]string(nil), fe.Extensions...),
			URL:        fe.URL,
			NativeKey:  fe.NativeKey,
			CanEdit:    fe.CanEdit,
			Priority:   fe.Priority,
			Icon:       fe.Icon,
		})
	}

	m.mu.Lock()
	cur, exists := m.plugins[pluginID]
	if !exists || m.closing || !cur.enabled {
		m.mu.Unlock()
		_ = scope.Dispose()
		return nil
	}
	cur.scope = scope
	cur.client = client
	cur.registeredTools = regTools
	cur.registeredHooks = regHooks
	cur.registeredMarket = regMarket
	cur.registeredChannel = regChannel
	cur.channelAdapter = chAdapter
	cur.themes = loadedThemes
	cur.fileEditors = loadedFileEditors
	for id, sl := range manifestSlots {
		cur.slots[id] = sl
	}
	cur.status = StatusRunning
	cur.lastError = ""
	cur.updatedAt = time.Now().UnixMilli()
	_ = m.persistPluginRow(ctx, cur)
	rec := m.snapshotLocked(cur)
	m.mu.Unlock()

	m.emitPluginUpdate(rec)
	m.emitSlotsChanged()

	if client != nil {
		go m.watchSubprocess(pluginID, client)
	}
	return nil
}

func (m *Manager) watchSubprocess(pluginID string, client *SubprocessClient) {
	<-client.Done()

	if client.Stopping() {
		return
	}

	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return
	}
	rp, ok := m.plugins[pluginID]
	if !ok || !rp.enabled || rp.client != client {
		m.mu.Unlock()
		return
	}

	exitMsg := "subprocess exited unexpectedly"
	if err := client.ExitError(); err != nil {
		exitMsg = fmt.Sprintf("subprocess crashed: %v", err)
	}
	if stderr := client.RecentStderr(); stderr != "" {
		exitMsg += " | " + stderr
	}

	// Clean up stale scope immediately so dead tools/hooks/slots are never invoked.
	staleScope := rp.scope
	rp.scope = nil
	rp.client = nil
	rp.registeredTools = nil
	rp.registeredHooks = nil
	rp.registeredMarket = ""
	rp.registeredChannel = ""
	rp.channelAdapter = nil
	rp.themes = nil
	rp.fileEditors = nil
	rp.slots = make(map[string]ActiveSlot)

	now := time.Now()
	cutoff := now.Add(-crashWindowDuration)
	recent := rp.restartTimes[:0]
	for _, ts := range rp.restartTimes {
		if ts.After(cutoff) {
			recent = append(recent, ts)
		}
	}
	rp.restartTimes = append(recent, now)
	attempt := len(rp.restartTimes)

	if attempt > maxCrashRestarts {
		rp.status = StatusError
		rp.lastError = fmt.Sprintf("isolated after %d crashes: %s", attempt, exitMsg)
		rp.updatedAt = now.UnixMilli()
		_ = m.persistPluginRow(m.appCtx, rp)
		rec := m.snapshotLocked(rp)
		m.mu.Unlock()

		if staleScope != nil {
			_ = staleScope.Dispose()
		}
		m.recordAudit(m.appCtx, pluginID, "plugin.crash_isolated", "deny", rp.lastError)
		m.emitPluginUpdate(rec)
		m.emitSlotsChanged()
		return
	}

	rp.restartCount++
	rp.status = StatusStarting
	rp.lastError = exitMsg
	rp.updatedAt = now.UnixMilli()
	rec := m.snapshotLocked(rp)
	m.mu.Unlock()

	if staleScope != nil {
		_ = staleScope.Dispose()
	}
	m.emitPluginUpdate(rec)
	m.emitSlotsChanged()

	backoff := initialRestartDelay << (attempt - 1)
	select {
	case <-time.After(backoff):
	case <-m.appCtx.Done():
		return
	}

	if err := m.activatePlugin(m.appCtx, pluginID); err != nil {
		m.logger(m.appCtx).Warn("plugin restart attempt failed",
			slog.String("plugin_id", pluginID),
			slog.Int("attempt", attempt),
			slog.String("error", err.Error()),
		)
	}
}

func (m *Manager) requirePermission(pluginID, perm string) error {
	m.mu.RLock()
	rp, ok := m.plugins[pluginID]
	allowed := ok && rp.manifest != nil && rp.manifest.HasPermission(perm)
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: plugin %s", sdk.ErrNotFound, pluginID)
	}
	if !allowed {
		m.recordAudit(m.appCtx, pluginID, "permission.denied:"+perm, "deny", fmt.Sprintf("plugin %s lacks permission %s", pluginID, perm))
		return fmt.Errorf("%w: plugin %q lacks required permission %q", sdk.ErrUnauthorizedOperator, pluginID, perm)
	}
	return nil
}

func (m *Manager) handleSubprocessHostCall(
	ctx context.Context,
	pluginID string,
	scope *Scope,
	method string,
	rawParams json.RawMessage,
) (any, error) {
	switch method {
	case "host.log":
		var p struct {
			Level   string `json:"level"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(rawParams, &p)
		m.logger(ctx).Info("plugin log",
			slog.String("plugin_id", pluginID),
			slog.String("level", p.Level),
			slog.String("message", p.Message),
		)
		return map[string]any{"ok": true}, nil

	case "host.kv.get":
		if err := m.requirePermission(pluginID, PermStorageKV); err != nil {
			return nil, err
		}
		var p struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		val, found, err := m.kv.Get(ctx, pluginID, p.Key)
		if err != nil {
			return nil, err
		}
		return map[string]any{"found": found, "value": val}, nil

	case "host.kv.set":
		if err := m.requirePermission(pluginID, PermStorageKV); err != nil {
			return nil, err
		}
		var p struct {
			Key   string `json:"key"`
			Value any    `json:"value"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		if err := m.kv.Set(ctx, pluginID, p.Key, p.Value); err != nil {
			return nil, err
		}
		m.recordAudit(ctx, pluginID, "host.kv.set", "allow", "set key "+p.Key)
		return map[string]any{"ok": true}, nil

	case "host.kv.delete":
		if err := m.requirePermission(pluginID, PermStorageKV); err != nil {
			return nil, err
		}
		var p struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		if err := m.kv.Delete(ctx, pluginID, p.Key); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "host.ui.toast":
		if err := m.requirePermission(pluginID, PermUIToast); err != nil {
			return nil, err
		}
		var p struct {
			Level       string `json:"level"`
			Title       string `json:"title"`
			Description string `json:"description"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		if p.Level == "" {
			p.Level = "info"
		}
		m.recordAudit(ctx, pluginID, "host.ui.toast", "allow", p.Title)
		m.emitToast(ToastEvent{
			PluginID:    pluginID,
			Level:       p.Level,
			Title:       p.Title,
			Description: p.Description,
		})
		return map[string]any{"ok": true}, nil

	case "host.ui.registerSlot":
		if err := m.requirePermission(pluginID, PermUISlots); err != nil {
			return nil, err
		}
		var sl SlotDecl
		if err := json.Unmarshal(rawParams, &sl); err != nil {
			return nil, err
		}
		if !validSlotIDs[sl.Slot] || sl.Tier != "declarative" || sl.Declarative == nil {
			return nil, errors.New("host.ui.registerSlot: only valid declarative slots are allowed dynamically")
		}
		if sl.ID == "" {
			sl.ID = pluginID + ".dyn." + storage.NewID()[:8]
		}
		active := ActiveSlot{
			ID:          sl.ID,
			PluginID:    pluginID,
			Slot:        sl.Slot,
			Tier:        sl.Tier,
			Key:         sl.Key,
			Order:       sl.Order,
			Title:       sl.Title,
			Declarative: sl.Declarative,
		}
		m.mu.Lock()
		if rp, ok := m.plugins[pluginID]; ok {
			rp.slots[active.ID] = active
		}
		m.mu.Unlock()
		scope.OnDispose(func() error {
			m.mu.Lock()
			if rp, ok := m.plugins[pluginID]; ok {
				delete(rp.slots, active.ID)
			}
			m.mu.Unlock()
			return nil
		})
		m.recordAudit(ctx, pluginID, "host.ui.registerSlot", "allow", fmt.Sprintf("%s -> %s", active.ID, active.Slot))
		m.emitSlotsChanged()
		return map[string]any{"ok": true, "id": active.ID}, nil

	case "host.ui.unregisterSlot":
		if err := m.requirePermission(pluginID, PermUISlots); err != nil {
			return nil, err
		}
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		m.mu.Lock()
		if rp, ok := m.plugins[pluginID]; ok {
			delete(rp.slots, p.ID)
		}
		m.mu.Unlock()
		m.emitSlotsChanged()
		return map[string]any{"ok": true}, nil

	case "host.session.list":
		if err := m.requirePermission(pluginID, PermSessionRead); err != nil {
			return nil, err
		}
		if m.hostCtx == nil {
			return []map[string]any{}, nil
		}
		return m.hostCtx.ListSessionsSummary(ctx)

	case "host.channel.emit":
		if err := m.requirePermission(pluginID, PermChannelsRegister); err != nil {
			return nil, err
		}
		var evt sdk.ChannelEvent
		if err := json.Unmarshal(rawParams, &evt); err != nil {
			return nil, err
		}
		m.mu.RLock()
		rp := m.plugins[pluginID]
		var chAdp *subprocessChannelAdapter
		if rp != nil {
			chAdp = rp.channelAdapter
		}
		m.mu.RUnlock()
		if chAdp == nil {
			return nil, errors.New("host.channel.emit: plugin has no active channel adapter")
		}
		chAdp.emitInbound(evt)
		return map[string]any{"ok": true}, nil

	case "host.channel.state":
		if err := m.requirePermission(pluginID, PermChannelsRegister); err != nil {
			return nil, err
		}
		var snap sdk.ChannelStatusSnapshot
		if err := json.Unmarshal(rawParams, &snap); err != nil {
			return nil, err
		}
		m.mu.RLock()
		rp := m.plugins[pluginID]
		var chAdp *subprocessChannelAdapter
		if rp != nil {
			chAdp = rp.channelAdapter
		}
		m.mu.RUnlock()
		if chAdp == nil {
			return nil, errors.New("host.channel.state: plugin has no active channel adapter")
		}
		chAdp.updateStatus(snap)
		return map[string]any{"ok": true}, nil

	default:
		return nil, fmt.Errorf("unknown host RPC method %q", method)
	}
}

// InvokeCommand routes a declarative slot button click or micro-app command to the target plugin.
func (m *Manager) InvokeCommand(
	ctx context.Context,
	pluginID, command string,
	payload map[string]any,
) (any, error) {
	if ctx == nil {
		ctx = m.appCtx
	}
	pluginID = strings.TrimSpace(pluginID)
	command = strings.TrimSpace(command)
	if command == "" {
		return nil, errors.New("plugin: command must not be empty")
	}

	m.mu.RLock()
	rp, ok := m.plugins[pluginID]
	if !ok {
		m.mu.RUnlock()
		return nil, fmt.Errorf("%w: plugin %s", sdk.ErrNotFound, pluginID)
	}
	if !rp.enabled || rp.status != StatusRunning {
		m.mu.RUnlock()
		return nil, fmt.Errorf("plugin %q is not running", pluginID)
	}
	client := rp.client
	m.mu.RUnlock()

	if payload == nil {
		payload = map[string]any{}
	}
	m.recordAudit(ctx, pluginID, "ui.command:"+command, "allow", fmt.Sprintf("invoked command %s", command))

	if client == nil {
		return map[string]any{"ok": true, "command": command, "plugin_id": pluginID}, nil
	}

	var result any
	if err := client.Call(ctx, "ui.command", map[string]any{
		"command": command,
		"payload": payload,
	}, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// HandleAgentSDKCall processes host-governed window.AgentSDK calls originating from
// sandboxed L3 iframe micro-apps, enforcing declared permissions and unified AuditSink logging.
func (m *Manager) HandleAgentSDKCall(
	ctx context.Context,
	pluginID, method string,
	params map[string]any,
) (any, error) {
	if ctx == nil {
		ctx = m.appCtx
	}
	pluginID = strings.TrimSpace(pluginID)
	method = strings.TrimSpace(method)

	if !m.IsEnabled(pluginID) {
		return nil, fmt.Errorf("%w: plugin %s is not active", sdk.ErrUnauthorizedOperator, pluginID)
	}
	if params == nil {
		params = map[string]any{}
	}

	switch method {
	case "storage.get":
		if err := m.requirePermission(pluginID, PermStorageKV); err != nil {
			return nil, err
		}
		key, _ := params["key"].(string)
		val, found, err := m.kv.Get(ctx, pluginID, key)
		if err != nil {
			return nil, err
		}
		return map[string]any{"found": found, "value": val}, nil

	case "storage.set":
		if err := m.requirePermission(pluginID, PermStorageKV); err != nil {
			return nil, err
		}
		key, _ := params["key"].(string)
		if err := m.kv.Set(ctx, pluginID, key, params["value"]); err != nil {
			return nil, err
		}
		m.recordAudit(ctx, pluginID, "sdk.storage.set", "allow", "key="+key)
		return map[string]any{"ok": true}, nil

	case "storage.delete":
		if err := m.requirePermission(pluginID, PermStorageKV); err != nil {
			return nil, err
		}
		key, _ := params["key"].(string)
		if err := m.kv.Delete(ctx, pluginID, key); err != nil {
			return nil, err
		}
		m.recordAudit(ctx, pluginID, "sdk.storage.delete", "allow", "key="+key)
		return map[string]any{"ok": true}, nil

	case "storage.list":
		if err := m.requirePermission(pluginID, PermStorageKV); err != nil {
			return nil, err
		}
		entries, err := m.kv.List(ctx, pluginID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"items": entries}, nil

	case "session.list":
		if err := m.requirePermission(pluginID, PermSessionRead); err != nil {
			return nil, err
		}
		m.recordAudit(ctx, pluginID, "sdk.session.list", "allow", "read session list")
		if m.hostCtx == nil {
			return map[string]any{"sessions": []any{}}, nil
		}
		list, err := m.hostCtx.ListSessionsSummary(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"sessions": list}, nil

	case "workspace.list":
		if err := m.requirePermission(pluginID, PermSessionRead); err != nil {
			return nil, err
		}
		m.recordAudit(ctx, pluginID, "sdk.workspace.list", "allow", "read workspace list")
		if m.hostCtx == nil {
			return map[string]any{"workspaces": []any{}}, nil
		}
		list, err := m.hostCtx.ListWorkspacesSummary(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"workspaces": list}, nil

	case "plugin.command":
		cmd, _ := params["command"].(string)
		subPayload, _ := params["payload"].(map[string]any)
		return m.InvokeCommand(ctx, pluginID, cmd, subPayload)

	case "ui.audit":
		action, _ := params["action"].(string)
		if action == "" {
			action = "ui.interaction"
		}
		summary, _ := params["summary"].(string)
		m.recordAudit(ctx, pluginID, "sdk."+action, "allow", summary)
		return map[string]any{"ok": true}, nil

	case "file.read":
		if err := m.requirePermission(pluginID, PermWorkspaceFileRead); err != nil {
			return nil, err
		}
		rawPath, _ := params["path"].(string)
		rawPath = strings.TrimSpace(rawPath)
		if rawPath == "" {
			return nil, errors.New("plugin sdk file.read: path is required")
		}
		if !m.pluginAllowsFilePath(pluginID, rawPath, false) {
			m.recordAudit(ctx, pluginID, "sdk.file.read", "deny", "extension not declared for "+filepath.Base(rawPath))
			return nil, fmt.Errorf("%w: plugin %q is not registered to open %q", sdk.ErrUnauthorizedOperator, pluginID, filepath.Base(rawPath))
		}
		if m.fileBridge == nil {
			return nil, errors.New("plugin sdk file.read: workspace file bridge unavailable")
		}
		sessionID, _ := params["session_id"].(string)
		workspaceID, _ := params["workspace_id"].(string)
		res, err := m.fileBridge.ReadPluginFile(ctx, rawPath, sessionID, workspaceID)
		if err != nil {
			m.recordAudit(ctx, pluginID, "sdk.file.read", "deny", err.Error())
			return nil, err
		}
		m.recordAudit(ctx, pluginID, "sdk.file.read", "allow", res.Name)
		return res, nil

	case "file.save":
		if err := m.requirePermission(pluginID, PermWorkspaceFileWrite); err != nil {
			return nil, err
		}
		rawPath, _ := params["path"].(string)
		rawPath = strings.TrimSpace(rawPath)
		if rawPath == "" {
			return nil, errors.New("plugin sdk file.save: path is required")
		}
		if !m.pluginAllowsFilePath(pluginID, rawPath, true) {
			m.recordAudit(ctx, pluginID, "sdk.file.save", "deny", "write not declared for "+filepath.Base(rawPath))
			return nil, fmt.Errorf("%w: plugin %q is not registered to edit %q", sdk.ErrUnauthorizedOperator, pluginID, filepath.Base(rawPath))
		}
		if m.fileBridge == nil {
			return nil, errors.New("plugin sdk file.save: workspace file bridge unavailable")
		}
		sessionID, _ := params["session_id"].(string)
		workspaceID, _ := params["workspace_id"].(string)
		content, _ := params["content"].(string)
		contentBase64, _ := params["base64"].(string)
		res, err := m.fileBridge.WritePluginFile(ctx, rawPath, sessionID, workspaceID, content, contentBase64)
		if err != nil {
			m.recordAudit(ctx, pluginID, "sdk.file.save", "deny", err.Error())
			return nil, err
		}
		m.recordAudit(ctx, pluginID, "sdk.file.save", "allow", fmt.Sprintf("%s (%d bytes)", res.Name, res.SizeBytes))
		return res, nil

	default:
		return nil, fmt.Errorf("plugin sdk: unsupported method %q", method)
	}
}

func (m *Manager) pluginAllowsFilePath(pluginID, rawPath string, requireEdit bool) bool {
	m.mu.RLock()
	rp, ok := m.plugins[pluginID]
	if !ok || !rp.enabled || rp.status != StatusRunning {
		m.mu.RUnlock()
		return false
	}
	editors := append([]ActiveFileEditor(nil), rp.fileEditors...)
	m.mu.RUnlock()
	for _, ed := range editors {
		if requireEdit && !ed.CanEdit {
			continue
		}
		if MatchesFileExtensions(rawPath, ed.Extensions) {
			return true
		}
	}
	return false
}

// Close cleanly shuts down all running plugins and disposes their scopes on kernel shutdown.
func (m *Manager) Close() error {
	m.mu.Lock()
	m.closing = true
	scopes := make([]*Scope, 0, len(m.plugins))
	for _, rp := range m.plugins {
		if rp.scope != nil {
			scopes = append(scopes, rp.scope)
			rp.scope = nil
		}
		rp.client = nil
		rp.status = StatusStopped
	}
	m.mu.Unlock()

	var errs []error
	for _, sc := range scopes {
		if err := sc.Dispose(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Helper for checking whether a plugin row exists in DB (used internally).
func (m *Manager) existsInDB(ctx context.Context, id string) bool {
	if m.db == nil {
		return false
	}
	var dummy string
	err := m.db.Reader().QueryRowContext(ctx, `SELECT id FROM plugins WHERE id = ?`, id).Scan(&dummy)
	return err != nil && !errors.Is(err, sql.ErrNoRows)
}
