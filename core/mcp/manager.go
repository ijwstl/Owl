package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	ScopeGlobal    = "global"
	ScopeWorkspace = "workspace"

	TransportStdio = "stdio"
	TransportHTTP  = "http"
	TransportSSE   = "sse"

	SourceKindDB              = "db"
	SourceKindWorkspaceDotOwl = "workspace_dot_owl"

	StatusConnected    = "connected"
	StatusConnecting   = "connecting"
	StatusDisconnected = "disconnected"
	StatusError        = "error"

	defaultConnectTimeout   = 30 * time.Second
	defaultTestTimeout      = 15 * time.Second
	maxConcurrentStartAll   = 8
	dotOwlServerIDPrefix    = "dotowl:"
)

// ServerConfig holds the persistent or workspace-discovered configuration of an MCP server.
type ServerConfig struct {
	ID            string            `json:"id"`
	Scope         string            `json:"scope"` // "global" | "workspace"
	WorkspaceID   string            `json:"workspace_id,omitempty"`
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	Transport     string            `json:"transport"` // "stdio" | "http" | "sse"
	Command       string            `json:"command,omitempty"`
	Args          []string          `json:"args,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	URL           string            `json:"url,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	RiskLevel     sdk.RiskLevel     `json:"risk_level"`
	AllowedInChat bool              `json:"allowed_in_chat"`
	Enabled       bool              `json:"enabled"`
	SourceKind    string            `json:"source_kind"` // "db" | "workspace_dot_owl"
	SourceID      string            `json:"source_id,omitempty"`
	SourceItemID  string            `json:"source_item_id,omitempty"`
	Version       string            `json:"version,omitempty"`
	InstalledAt   int64             `json:"installed_at,omitempty"`
	CreatedAt     int64             `json:"created_at"`
	UpdatedAt     int64             `json:"updated_at"`
}

// ServerView combines a ServerConfig with live connection status and discovered MCP tools.
type ServerView struct {
	ServerConfig
	Status          string           `json:"status"` // "connected" | "connecting" | "disconnected" | "error"
	LastError       string           `json:"last_error,omitempty"`
	ToolCount       int              `json:"tool_count"`
	Tools           []MCPToolSummary `json:"tools,omitempty"`
	LastConnectedAt int64            `json:"last_connected_at,omitempty"`
}

type serverRuntime struct {
	gen             uint64
	status          string
	lastError       string
	lastConnectedAt int64
	client          Client
	tools           []MCPToolSummary
	disposers       []sdk.DisposeFunc
	registeredNames map[string]struct{}
}

// Manager coordinates persistence, workspace .owl/mcp.json discovery, lifecycle management,
// and strictly scoped tool registration for Global and Project/Workspace MCP servers.
type Manager struct {
	db        *storage.DB
	wsMgr     *workspace.Manager
	toolReg   *tools.Registry
	auditSink sdk.AuditSink

	baseCtx    context.Context
	baseCancel context.CancelFunc
	wg         sync.WaitGroup

	mu      sync.Mutex
	closed  bool
	runtime map[string]*serverRuntime
}

// NewManager creates a scoped MCP Manager backed by SQLite, Workspace Manager, Tool Registry, and AuditSink.
func NewManager(db *storage.DB, wsMgr *workspace.Manager, toolReg *tools.Registry, auditSink sdk.AuditSink) *Manager {
	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &Manager{
		db:         db,
		wsMgr:      wsMgr,
		toolReg:    toolReg,
		auditSink:  auditSink,
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
		runtime:    make(map[string]*serverRuntime),
	}
}

// CreateServer validates and persists a new user-managed MCP server in SQLite.
func (m *Manager) CreateServer(ctx context.Context, cfg ServerConfig) (*ServerView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.db == nil {
		return nil, errors.New("mcp: database is not initialized")
	}

	normalized, err := normalizeAndValidateConfig(cfg)
	if err != nil {
		return nil, err
	}
	if normalized.ID == "" {
		normalized.ID = storage.NewID()
	}
	if strings.HasPrefix(normalized.ID, dotOwlServerIDPrefix) {
		return nil, errors.New("mcp: server id prefix is reserved")
	}

	now := time.Now().UnixMilli()
	normalized.SourceKind = SourceKindDB
	normalized.SourceID = strings.TrimSpace(cfg.SourceID)
	normalized.SourceItemID = strings.TrimSpace(cfg.SourceItemID)
	normalized.Version = strings.TrimSpace(cfg.Version)
	normalized.InstalledAt = cfg.InstalledAt
	if normalized.InstalledAt == 0 && (normalized.SourceID != "" || normalized.SourceItemID != "" || normalized.Version != "") {
		normalized.InstalledAt = now
	}
	normalized.CreatedAt = now
	normalized.UpdatedAt = now

	argsJSON, err := marshalStringSlice(normalized.Args)
	if err != nil {
		return nil, err
	}
	envJSON, err := marshalStringMap(normalized.Env)
	if err != nil {
		return nil, err
	}
	headersJSON, err := marshalStringMap(normalized.Headers)
	if err != nil {
		return nil, err
	}

	_, err = m.db.Writer().ExecContext(ctx, `
		INSERT INTO mcp_servers (
			id, scope, workspace_id, name, description, transport,
			command, args_json, env_json, url, headers_json,
			risk_level, allowed_in_chat, enabled,
			source_id, source_item_id, version, installed_at,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		normalized.ID,
		normalized.Scope,
		workspaceIDToDB(normalized.Scope, normalized.WorkspaceID),
		normalized.Name,
		normalized.Description,
		normalized.Transport,
		normalized.Command,
		argsJSON,
		envJSON,
		normalized.URL,
		headersJSON,
		riskLevelToDB(normalized.RiskLevel),
		boolToInt(normalized.AllowedInChat),
		boolToInt(normalized.Enabled),
		normalized.SourceID,
		normalized.SourceItemID,
		normalized.Version,
		normalized.InstalledAt,
		normalized.CreatedAt,
		normalized.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("mcp: insert server %q: %w", normalized.Name, err)
	}

	view := m.buildView(normalized)
	return &view, nil
}

// UpdateServer validates and updates an existing SQLite-managed MCP server, cleanly rolling back
// any previously registered tools and reconnecting if it was previously connected and remains enabled.
func (m *Manager) UpdateServer(ctx context.Context, cfg ServerConfig) (*ServerView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.db == nil {
		return nil, errors.New("mcp: database is not initialized")
	}
	cfg.ID = strings.TrimSpace(cfg.ID)
	if cfg.ID == "" {
		return nil, errors.New("mcp: server id must not be empty")
	}
	if strings.HasPrefix(cfg.ID, dotOwlServerIDPrefix) {
		return nil, errors.New("mcp: workspace .owl/mcp.json server is read-only and cannot be updated")
	}

	existing, err := m.loadDBServerByID(ctx, cfg.ID)
	if err != nil {
		return nil, err
	}

	normalized, err := normalizeAndValidateConfig(cfg)
	if err != nil {
		return nil, err
	}
	normalized.ID = existing.ID
	normalized.SourceKind = SourceKindDB
	normalized.SourceID = existing.SourceID
	if s := strings.TrimSpace(cfg.SourceID); s != "" {
		normalized.SourceID = s
	}
	normalized.SourceItemID = existing.SourceItemID
	if s := strings.TrimSpace(cfg.SourceItemID); s != "" {
		normalized.SourceItemID = s
	}
	normalized.Version = existing.Version
	if s := strings.TrimSpace(cfg.Version); s != "" {
		normalized.Version = s
	}
	normalized.InstalledAt = existing.InstalledAt
	if cfg.InstalledAt > 0 {
		normalized.InstalledAt = cfg.InstalledAt
	}
	normalized.CreatedAt = existing.CreatedAt
	normalized.UpdatedAt = time.Now().UnixMilli()

	argsJSON, err := marshalStringSlice(normalized.Args)
	if err != nil {
		return nil, err
	}
	envJSON, err := marshalStringMap(normalized.Env)
	if err != nil {
		return nil, err
	}
	headersJSON, err := marshalStringMap(normalized.Headers)
	if err != nil {
		return nil, err
	}

	wasConnected := m.isConnected(normalized.ID)

	// Always disconnect and roll back existing registered tools before mutating config.
	_ = m.DisconnectServer(normalized.ID)

	res, err := m.db.Writer().ExecContext(ctx, `
		UPDATE mcp_servers
		SET scope = ?, workspace_id = ?, name = ?, description = ?, transport = ?,
		    command = ?, args_json = ?, env_json = ?, url = ?, headers_json = ?,
		    risk_level = ?, allowed_in_chat = ?, enabled = ?,
		    source_id = ?, source_item_id = ?, version = ?, installed_at = ?,
		    updated_at = ?
		WHERE id = ?
	`,
		normalized.Scope,
		workspaceIDToDB(normalized.Scope, normalized.WorkspaceID),
		normalized.Name,
		normalized.Description,
		normalized.Transport,
		normalized.Command,
		argsJSON,
		envJSON,
		normalized.URL,
		headersJSON,
		riskLevelToDB(normalized.RiskLevel),
		boolToInt(normalized.AllowedInChat),
		boolToInt(normalized.Enabled),
		normalized.SourceID,
		normalized.SourceItemID,
		normalized.Version,
		normalized.InstalledAt,
		normalized.UpdatedAt,
		normalized.ID,
	)
	if err != nil {
		return nil, fmt.Errorf("mcp: update server %s: %w", normalized.ID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("mcp: update rows affected: %w", err)
	}
	if affected == 0 {
		return nil, fmt.Errorf("%w: mcp server %s", sdk.ErrNotFound, normalized.ID)
	}

	if wasConnected && normalized.Enabled {
		view, connErr := m.ConnectServer(ctx, normalized.ID)
		if connErr == nil && view != nil {
			return view, nil
		}
		// Persist succeeded; return view carrying the live error state.
	}

	view := m.buildView(normalized)
	return &view, nil
}

// DeleteServer disconnects and disposes all tools of a DB-managed MCP server and deletes its record.
func (m *Manager) DeleteServer(ctx context.Context, id string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.db == nil {
		return errors.New("mcp: database is not initialized")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty mcp server id", sdk.ErrNotFound)
	}
	if strings.HasPrefix(id, dotOwlServerIDPrefix) {
		return errors.New("mcp: workspace .owl/mcp.json server is read-only and cannot be deleted")
	}

	_ = m.DisconnectServer(id)

	res, err := m.db.Writer().ExecContext(ctx, `DELETE FROM mcp_servers WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("mcp: delete server %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("mcp: delete rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: mcp server %s", sdk.ErrNotFound, id)
	}

	m.mu.Lock()
	delete(m.runtime, id)
	m.mu.Unlock()
	return nil
}

// SetServerEnabled toggles a DB-managed MCP server on or off. Disabling immediately disconnects
// and disposes registered tools; enabling attempts a live connection and returns the resulting view.
func (m *Manager) SetServerEnabled(ctx context.Context, id string, enabled bool) (*ServerView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.db == nil {
		return nil, errors.New("mcp: database is not initialized")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("%w: empty mcp server id", sdk.ErrNotFound)
	}
	if strings.HasPrefix(id, dotOwlServerIDPrefix) {
		return nil, errors.New("mcp: workspace .owl/mcp.json server is read-only")
	}

	now := time.Now().UnixMilli()
	res, err := m.db.Writer().ExecContext(ctx, `
		UPDATE mcp_servers
		SET enabled = ?, updated_at = ?
		WHERE id = ?
	`, boolToInt(enabled), now, id)
	if err != nil {
		return nil, fmt.Errorf("mcp: set server enabled %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("mcp: set enabled rows affected: %w", err)
	}
	if affected == 0 {
		return nil, fmt.Errorf("%w: mcp server %s", sdk.ErrNotFound, id)
	}

	if !enabled {
		_ = m.DisconnectServer(id)
		cfg, err := m.loadDBServerByID(ctx, id)
		if err != nil {
			return nil, err
		}
		view := m.buildView(*cfg)
		return &view, nil
	}

	view, connErr := m.ConnectServer(ctx, id)
	if connErr == nil && view != nil {
		return view, nil
	}
	cfg, err := m.loadDBServerByID(ctx, id)
	if err != nil {
		return nil, err
	}
	fallback := m.buildView(*cfg)
	return &fallback, nil
}

// GetServer retrieves a single MCP server (either DB-persisted or workspace .owl/mcp.json) with live state.
func (m *Manager) GetServer(ctx context.Context, serverID string) (*ServerView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, _, err := m.resolveServerConfig(ctx, serverID)
	if err != nil {
		return nil, err
	}
	view := m.buildView(*cfg)
	return &view, nil
}

// ListServers returns MCP servers filtered by scope ("global", "workspace", or ""/"all") and optional workspaceID,
// merging SQLite-managed servers with read-only <workspace-root>/.owl/mcp.json discoveries.
func (m *Manager) ListServers(ctx context.Context, scope, workspaceID string) ([]ServerView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	scope = strings.ToLower(strings.TrimSpace(scope))
	wsID := strings.TrimSpace(workspaceID)

	configs := make([]ServerConfig, 0)

	if m.db != nil {
		dbConfigs, err := m.queryDBServers(ctx, scope, wsID)
		if err != nil {
			return nil, err
		}
		configs = append(configs, dbConfigs...)
	}

	// Discover read-only <workspace-root>/.owl/mcp.json entries whenever workspace scope is included.
	if scope != ScopeGlobal && m.wsMgr != nil {
		discovered := m.discoverDotOwlServers(ctx, wsID)
		configs = append(configs, discovered...)
	}

	views := make([]ServerView, 0, len(configs))
	for _, cfg := range configs {
		views = append(views, m.buildView(cfg))
	}

	sortServerViews(views)
	return views, nil
}

// StartAll asynchronously connects all enabled MCP servers (Global + Workspace DB + .owl/mcp.json).
// It returns immediately without blocking startup; individual failures are captured on each server's ServerView.
func (m *Manager) StartAll(ctx context.Context) {
	if ctx != nil && ctx.Err() != nil {
		return
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()

	listCtx := ctx
	if listCtx == nil {
		listCtx = m.baseCtx
	}
	servers, err := m.ListServers(listCtx, "", "")
	if err != nil || len(servers) == 0 {
		return
	}

	sem := make(chan struct{}, maxConcurrentStartAll)
	for _, srv := range servers {
		if !srv.Enabled {
			continue
		}
		serverID := srv.ID

		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return
		}
		m.wg.Add(1)
		m.mu.Unlock()

		go func() {
			defer m.wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-m.baseCtx.Done():
				return
			}

			connCtx, cancel := context.WithTimeout(m.baseCtx, defaultConnectTimeout)
			defer cancel()
			_, _ = m.ConnectServer(connCtx, serverID)
		}()
	}
}

// ConnectServer starts/connects an MCP server, runs initialize + tools/list, and registers its
// discovered tools into tools.Registry with strict Global or Workspace scope metadata.
func (m *Manager) ConnectServer(ctx context.Context, serverID string) (*ServerView, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	cfg, workDir, err := m.resolveServerConfig(ctx, serverID)
	if err != nil {
		return nil, err
	}
	if !cfg.Enabled {
		_ = m.DisconnectServer(cfg.ID)
		view := m.buildView(*cfg)
		return &view, fmt.Errorf("mcp: server %q is disabled; enable it before connecting", cfg.Name)
	}

	// Detach and clean up any prior live connection for this server before connecting fresh.
	oldClient, oldDisposers, gen, err := m.beginConnect(cfg.ID)
	if err != nil {
		return nil, err
	}
	cleanupClientAndDisposers(oldClient, oldDisposers)

	connectCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		connectCtx, cancel = context.WithTimeout(ctx, defaultConnectTimeout)
		defer cancel()
	}

	client, err := newClientForConfig(*cfg, workDir)
	if err != nil {
		m.recordConnectError(cfg.ID, gen, err)
		view := m.buildView(*cfg)
		return &view, err
	}

	if err := client.Initialize(connectCtx); err != nil {
		_ = client.Close()
		m.recordConnectError(cfg.ID, gen, err)
		view := m.buildView(*cfg)
		return &view, err
	}

	defs, err := client.ListTools(connectCtx)
	if err != nil {
		_ = client.Close()
		m.recordConnectError(cfg.ID, gen, err)
		view := m.buildView(*cfg)
		return &view, err
	}

	now := time.Now().UnixMilli()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = client.Close()
		return nil, errors.New("mcp: manager is closed")
	}
	rt := m.runtime[cfg.ID]
	if rt == nil || rt.gen != gen {
		// Superseded by a newer DisconnectServer or ConnectServer call.
		m.mu.Unlock()
		_ = client.Close()
		return nil, errors.New("mcp: connection attempt superseded")
	}

	summaries := make([]MCPToolSummary, 0, len(defs))
	disposers := make([]sdk.DisposeFunc, 0, len(defs))
	regNames := make(map[string]struct{}, len(defs))
	baseSlug := slugify(cfg.Name)

	for _, def := range defs {
		origName := strings.TrimSpace(def.Name)
		if origName == "" {
			continue
		}
		safeToolPart := sanitizeToolName(origName)
		canonical := fmt.Sprintf("mcp__%s__%s", baseSlug, safeToolPart)
		if m.isCanonicalNameOwnedByOtherLocked(cfg.ID, canonical) {
			canonical = fmt.Sprintf("mcp__%s_%s__%s", baseSlug, shortHash(cfg.ID), safeToolPart)
		}

		schema := normalizeInputSchema(def.InputSchema)
		wrapped := &mcpTool{
			cfg:           cloneServerConfig(*cfg),
			canonicalName: canonical,
			originalName:  origName,
			description:   strings.TrimSpace(def.Description),
			parameters:    schema,
			client:        client,
			auditSink:     m.auditSink,
		}

		if m.toolReg != nil {
			dispose := m.toolReg.RegisterWithMeta(wrapped, tools.RegisterMeta{
				Category:    "mcp",
				SourceID:    cfg.ID,
				SourceName:  cfg.Name,
				Scope:       cfg.Scope,
				WorkspaceID: cfg.WorkspaceID,
				DefaultRisk: normalizeRiskLevel(cfg.RiskLevel),
			})
			disposers = append(disposers, dispose)
		}

		regNames[canonical] = struct{}{}
		summaries = append(summaries, MCPToolSummary{
			Name:          origName,
			CanonicalName: canonical,
			Description:   strings.TrimSpace(def.Description),
			InputSchema:   schema,
		})
	}

	sort.Slice(summaries, func(i, j int) bool {
		return summaries[i].CanonicalName < summaries[j].CanonicalName
	})

	rt.status = StatusConnected
	rt.lastError = ""
	rt.lastConnectedAt = now
	rt.client = client
	rt.tools = summaries
	rt.disposers = disposers
	rt.registeredNames = regNames
	m.mu.Unlock()

	view := m.buildView(*cfg)
	return &view, nil
}

// DisconnectServer closes a server's active MCP client and cleanly disposes all tools it registered.
func (m *Manager) DisconnectServer(serverID string) error {
	serverID = strings.TrimSpace(serverID)
	if serverID == "" {
		return nil
	}

	m.mu.Lock()
	rt, ok := m.runtime[serverID]
	if !ok {
		m.mu.Unlock()
		return nil
	}
	rt.gen++
	client := rt.client
	disposers := rt.disposers
	rt.client = nil
	rt.disposers = nil
	rt.tools = nil
	rt.registeredNames = nil
	rt.status = StatusDisconnected
	rt.lastError = ""
	m.mu.Unlock()

	return cleanupClientAndDisposers(client, disposers)
}

// TestServer performs an ephemeral initialize + tools/list probe against cfg without persisting
// anything to SQLite or registering tools into tools.Registry.
func (m *Manager) TestServer(ctx context.Context, cfg ServerConfig) (*ServerView, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	normalized, err := normalizeAndValidateConfig(cfg)
	if err != nil {
		view := ServerView{
			ServerConfig: cfg,
			Status:       StatusError,
			LastError:    err.Error(),
		}
		return &view, err
	}

	workDir := ""
	if normalized.Scope == ScopeWorkspace && normalized.WorkspaceID != "" && m.wsMgr != nil {
		if ws, err := m.wsMgr.Get(ctx, normalized.WorkspaceID); err == nil && len(ws.Paths) > 0 {
			workDir = ws.Paths[0].Path
		}
	}

	testCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		testCtx, cancel = context.WithTimeout(ctx, defaultTestTimeout)
		defer cancel()
	}

	client, err := newClientForConfig(normalized, workDir)
	if err != nil {
		view := ServerView{
			ServerConfig: normalized,
			Status:       StatusError,
			LastError:    err.Error(),
		}
		return &view, err
	}
	defer func() { _ = client.Close() }()

	if err := client.Initialize(testCtx); err != nil {
		view := ServerView{
			ServerConfig: normalized,
			Status:       StatusError,
			LastError:    err.Error(),
		}
		return &view, err
	}

	defs, err := client.ListTools(testCtx)
	if err != nil {
		view := ServerView{
			ServerConfig: normalized,
			Status:       StatusError,
			LastError:    err.Error(),
		}
		return &view, err
	}

	baseSlug := slugify(normalized.Name)
	summaries := make([]MCPToolSummary, 0, len(defs))
	for _, def := range defs {
		origName := strings.TrimSpace(def.Name)
		if origName == "" {
			continue
		}
		summaries = append(summaries, MCPToolSummary{
			Name:          origName,
			CanonicalName: fmt.Sprintf("mcp__%s__%s", baseSlug, sanitizeToolName(origName)),
			Description:   strings.TrimSpace(def.Description),
			InputSchema:   normalizeInputSchema(def.InputSchema),
		})
	}
	sort.Slice(summaries, func(i, j int) bool {
		return summaries[i].CanonicalName < summaries[j].CanonicalName
	})

	view := ServerView{
		ServerConfig:    normalized,
		Status:          StatusConnected,
		ToolCount:       len(summaries),
		Tools:           summaries,
		LastConnectedAt: time.Now().UnixMilli(),
	}
	return &view, nil
}

// ActiveServersForSession returns enabled Global MCP servers (filtered by AllowedInChat in Chat mode)
// plus, in Task mode with a bound Workspace, that Workspace's enabled DB and .owl/mcp.json MCP servers.
func (m *Manager) ActiveServersForSession(ctx context.Context, mode sdk.SessionMode, ws *sdk.Workspace) []ServerView {
	if ctx == nil {
		ctx = context.Background()
	}

	out := make([]ServerView, 0)

	// 1. Global servers.
	if m.db != nil {
		if globals, err := m.queryDBServers(ctx, ScopeGlobal, ""); err == nil {
			for _, cfg := range globals {
				if !cfg.Enabled {
					continue
				}
				if mode == sdk.SessionModeChat && !cfg.AllowedInChat {
					continue
				}
				out = append(out, m.buildView(cfg))
			}
		}
	}

	// 2. Workspace servers (strictly Task mode + bound workspace only).
	if mode == sdk.SessionModeTask && ws != nil && strings.TrimSpace(ws.ID) != "" {
		wsID := strings.TrimSpace(ws.ID)
		if m.db != nil {
			if wsConfigs, err := m.queryDBServers(ctx, ScopeWorkspace, wsID); err == nil {
				for _, cfg := range wsConfigs {
					if !cfg.Enabled {
						continue
					}
					out = append(out, m.buildView(cfg))
				}
			}
		}

		// Discover <workspace-root>/.owl/mcp.json directly from ws.Paths (or reload via wsMgr if Paths is empty).
		resolvedWS := ws
		if len(ws.Paths) == 0 && m.wsMgr != nil {
			if loaded, err := m.wsMgr.Get(ctx, wsID); err == nil {
				resolvedWS = loaded
			}
		}
		for _, item := range discoverWorkspaceDotOwl(resolvedWS) {
			if !item.cfg.Enabled {
				continue
			}
			out = append(out, m.buildView(item.cfg))
		}
	}

	sortServerViews(out)
	return out
}

// Close cancels background StartAll tasks, disconnects every active MCP client,
// and disposes all tools registered into tools.Registry.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.baseCancel()

	type toClose struct {
		client    Client
		disposers []sdk.DisposeFunc
	}
	pending := make([]toClose, 0, len(m.runtime))
	for _, rt := range m.runtime {
		rt.gen++
		pending = append(pending, toClose{
			client:    rt.client,
			disposers: rt.disposers,
		})
		rt.client = nil
		rt.disposers = nil
		rt.tools = nil
		rt.registeredNames = nil
		rt.status = StatusDisconnected
	}
	m.mu.Unlock()

	var firstErr error
	for _, item := range pending {
		if err := cleanupClientAndDisposers(item.client, item.disposers); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	m.wg.Wait()
	return firstErr
}

// ---- Internal Helpers ----

func (m *Manager) beginConnect(serverID string) (Client, []sdk.DisposeFunc, uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return nil, nil, 0, errors.New("mcp: manager is closed")
	}

	rt, ok := m.runtime[serverID]
	if !ok {
		rt = &serverRuntime{}
		m.runtime[serverID] = rt
	}
	rt.gen++
	oldClient := rt.client
	oldDisposers := rt.disposers
	rt.client = nil
	rt.disposers = nil
	rt.tools = nil
	rt.registeredNames = nil
	rt.status = StatusConnecting
	rt.lastError = ""
	return oldClient, oldDisposers, rt.gen, nil
}

func (m *Manager) recordConnectError(serverID string, gen uint64, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rt, ok := m.runtime[serverID]
	if !ok || rt.gen != gen {
		return
	}
	rt.status = StatusError
	if err != nil {
		rt.lastError = err.Error()
	}
	rt.tools = nil
}

func (m *Manager) isConnected(serverID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	rt, ok := m.runtime[serverID]
	return ok && rt.status == StatusConnected && rt.client != nil
}

func (m *Manager) isCanonicalNameOwnedByOtherLocked(serverID, canonicalName string) bool {
	for id, rt := range m.runtime {
		if id == serverID || rt == nil {
			continue
		}
		if _, exists := rt.registeredNames[canonicalName]; exists {
			return true
		}
	}
	return false
}

func (m *Manager) buildView(cfg ServerConfig) ServerView {
	view := ServerView{
		ServerConfig: cloneServerConfig(cfg),
		Status:       StatusDisconnected,
	}

	m.mu.Lock()
	rt, ok := m.runtime[cfg.ID]
	if ok && rt != nil {
		if rt.status != "" {
			view.Status = rt.status
		}
		view.LastError = rt.lastError
		view.LastConnectedAt = rt.lastConnectedAt
		if len(rt.tools) > 0 {
			view.Tools = make([]MCPToolSummary, len(rt.tools))
			copy(view.Tools, rt.tools)
			view.ToolCount = len(view.Tools)
		}
	}
	m.mu.Unlock()
	return view
}

func (m *Manager) resolveServerConfig(ctx context.Context, serverID string) (*ServerConfig, string, error) {
	serverID = strings.TrimSpace(serverID)
	if serverID == "" {
		return nil, "", fmt.Errorf("%w: empty mcp server id", sdk.ErrNotFound)
	}

	// 1. Try SQLite first unless explicitly a dotowl ID.
	if m.db != nil && !strings.HasPrefix(serverID, dotOwlServerIDPrefix) {
		cfg, err := m.loadDBServerByID(ctx, serverID)
		if err == nil {
			workDir := ""
			if cfg.Scope == ScopeWorkspace && cfg.WorkspaceID != "" && m.wsMgr != nil {
				if ws, wsErr := m.wsMgr.Get(ctx, cfg.WorkspaceID); wsErr == nil && len(ws.Paths) > 0 {
					workDir = ws.Paths[0].Path
				}
			}
			return cfg, workDir, nil
		}
		if !errors.Is(err, sdk.ErrNotFound) {
			return nil, "", err
		}
	}

	// 2. Try read-only workspace .owl/mcp.json discoveries.
	if m.wsMgr != nil {
		workspaces, err := m.wsMgr.List(ctx)
		if err == nil {
			for i := range workspaces {
				for _, item := range discoverWorkspaceDotOwl(&workspaces[i]) {
					if item.cfg.ID == serverID {
						cfgCopy := item.cfg
						return &cfgCopy, item.workDir, nil
					}
				}
			}
		}
	}

	return nil, "", fmt.Errorf("%w: mcp server %s", sdk.ErrNotFound, serverID)
}

func (m *Manager) loadDBServerByID(ctx context.Context, id string) (*ServerConfig, error) {
	row := m.db.Reader().QueryRowContext(ctx, `
		SELECT id, scope, workspace_id, name, description, transport,
		       command, args_json, env_json, url, headers_json,
		       risk_level, allowed_in_chat, enabled,
		       source_id, source_item_id, version, installed_at,
		       created_at, updated_at
		FROM mcp_servers
		WHERE id = ?
	`, id)

	cfg, err := scanServerRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: mcp server %s", sdk.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("mcp: query server %s: %w", id, err)
	}
	return &cfg, nil
}

func (m *Manager) queryDBServers(ctx context.Context, scope, workspaceID string) ([]ServerConfig, error) {
	var (
		query string
		args  []any
	)

	const cols = `id, scope, workspace_id, name, description, transport,
			       command, args_json, env_json, url, headers_json,
			       risk_level, allowed_in_chat, enabled,
			       source_id, source_item_id, version, installed_at,
			       created_at, updated_at`

	switch scope {
	case ScopeGlobal:
		query = "SELECT " + cols + `
			FROM mcp_servers
			WHERE scope = 'global'
			ORDER BY name ASC, id ASC
		`
	case ScopeWorkspace:
		if workspaceID != "" {
			query = "SELECT " + cols + `
				FROM mcp_servers
				WHERE scope = 'workspace' AND workspace_id = ?
				ORDER BY name ASC, id ASC
			`
			args = append(args, workspaceID)
		} else {
			query = "SELECT " + cols + `
				FROM mcp_servers
				WHERE scope = 'workspace'
				ORDER BY name ASC, id ASC
			`
		}
	default: // "" or "all"
		if workspaceID != "" {
			query = "SELECT " + cols + `
				FROM mcp_servers
				WHERE scope = 'global' OR (scope = 'workspace' AND workspace_id = ?)
				ORDER BY scope ASC, name ASC, id ASC
			`
			args = append(args, workspaceID)
		} else {
			query = "SELECT " + cols + `
				FROM mcp_servers
				ORDER BY scope ASC, name ASC, id ASC
			`
		}
	}

	rows, err := m.db.Reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("mcp: list servers: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ServerConfig, 0)
	for rows.Next() {
		cfg, err := scanServerRow(rows)
		if err != nil {
			return nil, fmt.Errorf("mcp: scan server row: %w", err)
		}
		out = append(out, cfg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("mcp: iterate server rows: %w", err)
	}
	return out, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanServerRow(s rowScanner) (ServerConfig, error) {
	var (
		cfg           ServerConfig
		wsID          sql.NullString
		argsJSON      string
		envJSON       string
		headersJSON   string
		riskRaw       string
		allowedInChat int
		enabled       int
	)
	err := s.Scan(
		&cfg.ID,
		&cfg.Scope,
		&wsID,
		&cfg.Name,
		&cfg.Description,
		&cfg.Transport,
		&cfg.Command,
		&argsJSON,
		&envJSON,
		&cfg.URL,
		&headersJSON,
		&riskRaw,
		&allowedInChat,
		&enabled,
		&cfg.SourceID,
		&cfg.SourceItemID,
		&cfg.Version,
		&cfg.InstalledAt,
		&cfg.CreatedAt,
		&cfg.UpdatedAt,
	)
	if err != nil {
		return ServerConfig{}, err
	}

	if wsID.Valid {
		cfg.WorkspaceID = wsID.String
	}
	cfg.Args = unmarshalStringSlice(argsJSON)
	cfg.Env = unmarshalStringMap(envJSON)
	cfg.Headers = unmarshalStringMap(headersJSON)
	cfg.RiskLevel = riskLevelFromDB(riskRaw)
	cfg.AllowedInChat = allowedInChat != 0
	cfg.Enabled = enabled != 0
	cfg.SourceKind = SourceKindDB
	return cfg, nil
}

// ---- Workspace .owl/mcp.json Discovery ----

type dotOwlMCPFile struct {
	MCPServers map[string]dotOwlServerEntry `json:"mcpServers"`
}

type dotOwlServerEntry struct {
	Description   string            `json:"description,omitempty"`
	Transport     string            `json:"transport,omitempty"`
	Command       string            `json:"command,omitempty"`
	Args          []string          `json:"args,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	URL           string            `json:"url,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	RiskLevel     string            `json:"risk_level,omitempty"`
	AllowedInChat bool              `json:"allowed_in_chat,omitempty"`
	Enabled       *bool             `json:"enabled,omitempty"`
}

type discoveredDotOwlServer struct {
	cfg     ServerConfig
	workDir string
}

func (m *Manager) discoverDotOwlServers(ctx context.Context, workspaceID string) []ServerConfig {
	if m.wsMgr == nil {
		return nil
	}
	var workspaces []sdk.Workspace
	if workspaceID != "" {
		ws, err := m.wsMgr.Get(ctx, workspaceID)
		if err != nil {
			return nil
		}
		workspaces = []sdk.Workspace{*ws}
	} else {
		list, err := m.wsMgr.List(ctx)
		if err != nil {
			return nil
		}
		workspaces = list
	}

	out := make([]ServerConfig, 0)
	for i := range workspaces {
		for _, item := range discoverWorkspaceDotOwl(&workspaces[i]) {
			out = append(out, item.cfg)
		}
	}
	return out
}

func discoverWorkspaceDotOwl(ws *sdk.Workspace) []discoveredDotOwlServer {
	if ws == nil || len(ws.Paths) == 0 {
		return nil
	}

	out := make([]discoveredDotOwlServer, 0)
	for _, wp := range ws.Paths {
		root := strings.TrimSpace(wp.Path)
		if root == "" {
			continue
		}
		cfgPath := filepath.Join(root, ".owl", "mcp.json")
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			continue
		}

		var file dotOwlMCPFile
		if err := json.Unmarshal(raw, &file); err != nil || len(file.MCPServers) == 0 {
			continue
		}

		names := make([]string, 0, len(file.MCPServers))
		for name := range file.MCPServers {
			names = append(names, name)
		}
		sort.Strings(names)

		rootHash := shortHash(root)
		var modTime int64
		if info, statErr := os.Stat(cfgPath); statErr == nil {
			modTime = info.ModTime().UnixMilli()
		}

		for _, name := range names {
			entry := file.MCPServers[name]
			cleanName := strings.TrimSpace(name)
			if cleanName == "" {
				continue
			}

			transport := strings.ToLower(strings.TrimSpace(entry.Transport))
			if transport == "" {
				if strings.TrimSpace(entry.URL) != "" {
					if strings.HasSuffix(strings.ToLower(strings.TrimSpace(entry.URL)), "/sse") {
						transport = TransportSSE
					} else {
						transport = TransportHTTP
					}
				} else if strings.TrimSpace(entry.Command) != "" {
					transport = TransportStdio
				}
			}

			enabled := true
			if entry.Enabled != nil {
				enabled = *entry.Enabled
			}

			cfg := ServerConfig{
				ID:            fmt.Sprintf("%s%s:%s:%s", dotOwlServerIDPrefix, ws.ID, rootHash, slugify(cleanName)),
				Scope:         ScopeWorkspace,
				WorkspaceID:   ws.ID,
				Name:          cleanName,
				Description:   strings.TrimSpace(entry.Description),
				Transport:     transport,
				Command:       strings.TrimSpace(entry.Command),
				Args:          cloneStringSlice(entry.Args),
				Env:           cloneStringMap(entry.Env),
				URL:           strings.TrimSpace(entry.URL),
				Headers:       cloneStringMap(entry.Headers),
				RiskLevel:     normalizeRiskLevel(sdk.RiskLevel(entry.RiskLevel)),
				AllowedInChat: false, // Workspace-scoped MCP servers are never exposed in Chat mode.
				Enabled:       enabled,
				SourceKind:    SourceKindWorkspaceDotOwl,
				CreatedAt:     modTime,
				UpdatedAt:     modTime,
			}

			if _, err := normalizeAndValidateConfig(cfg); err != nil {
				continue
			}
			out = append(out, discoveredDotOwlServer{
				cfg:     cfg,
				workDir: root,
			})
		}
	}
	return out
}

// ---- Wrapped MCP Tool (sdk.Tool) ----

type mcpTool struct {
	cfg           ServerConfig
	canonicalName string
	originalName  string
	description   string
	parameters    json.RawMessage
	client        Client
	auditSink     sdk.AuditSink
}

var _ sdk.Tool = (*mcpTool)(nil)

type mcpRiskSummary struct {
	ServerName string          `json:"server_name"`
	ToolName   string          `json:"tool_name"`
	Arguments  json.RawMessage `json:"arguments"`
}

func (t *mcpTool) Schema() sdk.ToolSchema {
	desc := t.description
	if desc == "" {
		desc = fmt.Sprintf("MCP tool %s provided by server %s", t.originalName, t.cfg.Name)
	}
	return sdk.ToolSchema{
		Name:        t.canonicalName,
		Description: desc,
		Parameters:  t.parameters,
	}
}

func (t *mcpTool) AllowedInChat() bool {
	if t.cfg.Scope == ScopeWorkspace {
		return false
	}
	return t.cfg.AllowedInChat
}

func (t *mcpTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, args json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	cleanArgs := json.RawMessage(`{}`)
	if trimmed := bytes.TrimSpace(args); len(trimmed) > 0 && json.Valid(trimmed) {
		cleanArgs = append(json.RawMessage(nil), trimmed...)
	}
	summary, err := json.Marshal(mcpRiskSummary{
		ServerName: t.cfg.Name,
		ToolName:   t.originalName,
		Arguments:  cleanArgs,
	})
	if err != nil {
		summary = json.RawMessage(`{}`)
	}
	return normalizeRiskLevel(t.cfg.RiskLevel), summary, nil
}

func (t *mcpTool) Execute(ctx context.Context, execCtx sdk.ToolExecContext, args json.RawMessage) (sdk.ToolResult, error) {
	content, isErr, callErr := t.client.CallTool(ctx, t.originalName, args)

	if t.auditSink != nil {
		decision := "allow"
		errText := ""
		if callErr != nil {
			decision = "error"
			errText = callErr.Error()
		} else if isErr {
			decision = "tool_error"
		}
		actor := strings.TrimSpace(execCtx.SourceChannel)
		if actor == "" {
			actor = "local"
		}
		payload, _ := json.Marshal(map[string]any{
			"source_type":    "mcp",
			"source_id":      t.cfg.ID,
			"server_name":    t.cfg.Name,
			"scope":          t.cfg.Scope,
			"workspace_id":   t.cfg.WorkspaceID,
			"tool_name":      t.originalName,
			"canonical_name": t.canonicalName,
			"is_error":       isErr || callErr != nil,
			"error":          errText,
		})
		_ = t.auditSink.Record(ctx, sdk.AuditEvent{
			Actor:          actor,
			Source:         "mcp:" + t.cfg.ID,
			SessionID:      execCtx.SessionID,
			Action:         "mcp.tool_call",
			Decision:       decision,
			PayloadSummary: payload,
			CreatedAt:      time.Now().UnixMilli(),
		})
	}

	if callErr != nil {
		return sdk.ToolResult{
			ToolName: t.canonicalName,
			Content:  fmt.Sprintf("MCP tool %s (%s) failed: %v", t.originalName, t.cfg.Name, callErr),
			IsError:  true,
		}, callErr
	}

	return sdk.ToolResult{
		ToolName: t.canonicalName,
		Content:  content,
		IsError:  isErr,
	}, nil
}

// ---- Validation, Mapping & Formatting Helpers ----

func newClientForConfig(cfg ServerConfig, workDir string) (Client, error) {
	switch cfg.Transport {
	case TransportStdio:
		return NewStdioClient(StdioOptions{
			Command: cfg.Command,
			Args:    cfg.Args,
			Env:     cfg.Env,
			WorkDir: workDir,
		})
	case TransportHTTP, TransportSSE:
		return NewHTTPClient(HTTPOptions{
			URL:       cfg.URL,
			Transport: cfg.Transport,
			Headers:   cfg.Headers,
		})
	default:
		return nil, fmt.Errorf("mcp: unsupported transport %q", cfg.Transport)
	}
}

func cleanupClientAndDisposers(client Client, disposers []sdk.DisposeFunc) error {
	var firstErr error
	for _, fn := range disposers {
		if fn == nil {
			continue
		}
		if err := fn(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if client != nil {
		if err := client.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func normalizeAndValidateConfig(cfg ServerConfig) (ServerConfig, error) {
	out := cloneServerConfig(cfg)
	out.ID = strings.TrimSpace(out.ID)
	out.Name = strings.TrimSpace(out.Name)
	out.Description = strings.TrimSpace(out.Description)
	out.Scope = strings.ToLower(strings.TrimSpace(out.Scope))
	out.WorkspaceID = strings.TrimSpace(out.WorkspaceID)
	out.Transport = strings.ToLower(strings.TrimSpace(out.Transport))
	out.Command = strings.TrimSpace(out.Command)
	out.URL = strings.TrimSpace(out.URL)

	if out.Name == "" {
		return ServerConfig{}, errors.New("mcp: server name must not be empty")
	}

	if out.Scope == "" {
		out.Scope = ScopeGlobal
	}
	switch out.Scope {
	case ScopeGlobal:
		out.WorkspaceID = ""
	case ScopeWorkspace:
		if out.WorkspaceID == "" {
			return ServerConfig{}, errors.New("mcp: workspace_id is required when scope is \"workspace\"")
		}
	default:
		return ServerConfig{}, fmt.Errorf("mcp: invalid scope %q (must be \"global\" or \"workspace\")", out.Scope)
	}

	switch out.Transport {
	case TransportStdio:
		if out.Command == "" {
			return ServerConfig{}, errors.New("mcp: command is required for stdio transport")
		}
	case TransportHTTP, TransportSSE:
		if out.URL == "" {
			return ServerConfig{}, fmt.Errorf("mcp: url is required for %s transport", out.Transport)
		}
		parsed, err := url.Parse(out.URL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return ServerConfig{}, fmt.Errorf("mcp: invalid %s url %q", out.Transport, out.URL)
		}
	default:
		return ServerConfig{}, fmt.Errorf("mcp: invalid transport %q (must be \"stdio\", \"http\", or \"sse\")", out.Transport)
	}

	out.RiskLevel = normalizeRiskLevel(out.RiskLevel)
	if out.SourceKind == "" {
		out.SourceKind = SourceKindDB
	}
	return out, nil
}

func normalizeRiskLevel(r sdk.RiskLevel) sdk.RiskLevel {
	switch strings.TrimSpace(string(r)) {
	case string(sdk.RiskL1Auto), "L1_auto", "l1", "l1_auto":
		return sdk.RiskL1Auto
	case string(sdk.RiskL3Always), "L3_always", "l3", "l3_always":
		return sdk.RiskL3Always
	case string(sdk.RiskL2Session), "L2_session", "l2", "l2_session", "":
		return sdk.RiskL2Session
	default:
		return sdk.RiskL2Session
	}
}

func riskLevelToDB(r sdk.RiskLevel) string {
	switch normalizeRiskLevel(r) {
	case sdk.RiskL1Auto:
		return "L1_auto"
	case sdk.RiskL3Always:
		return "L3_always"
	default:
		return "L2_session"
	}
}

func riskLevelFromDB(raw string) sdk.RiskLevel {
	return normalizeRiskLevel(sdk.RiskLevel(raw))
}

func workspaceIDToDB(scope, workspaceID string) sql.NullString {
	if scope != ScopeWorkspace || strings.TrimSpace(workspaceID) == "" {
		return sql.NullString{Valid: false}
	}
	return sql.NullString{String: strings.TrimSpace(workspaceID), Valid: true}
}

func slugify(s string) string {
	var b strings.Builder
	prevUnderscore := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isAlnum {
			b.WriteRune(r)
			prevUnderscore = false
		} else if !prevUnderscore && b.Len() > 0 {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "server"
	}
	return out
}

func sanitizeToolName(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "tool"
	}
	return out
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

func sortServerViews(views []ServerView) {
	sort.Slice(views, func(i, j int) bool {
		if views[i].Scope != views[j].Scope {
			return views[i].Scope < views[j].Scope // "global" < "workspace"
		}
		if views[i].Name != views[j].Name {
			return views[i].Name < views[j].Name
		}
		return views[i].ID < views[j].ID
	})
}

func cloneServerConfig(cfg ServerConfig) ServerConfig {
	out := cfg
	out.Args = cloneStringSlice(cfg.Args)
	out.Env = cloneStringMap(cfg.Env)
	out.Headers = cloneStringMap(cfg.Headers)
	return out
}

func cloneStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func marshalStringSlice(in []string) (string, error) {
	if in == nil {
		return "[]", nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func marshalStringMap(in map[string]string) (string, error) {
	if len(in) == 0 {
		return "{}", nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func unmarshalStringSlice(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out) == 0 {
		return nil
	}
	return out
}

func unmarshalStringMap(raw string) map[string]string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out) == 0 {
		return nil
	}
	return out
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
