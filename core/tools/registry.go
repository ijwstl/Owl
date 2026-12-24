package tools

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

// RegisterMeta supplies optional provenance and scope metadata when registering a tool.
type RegisterMeta struct {
	Category    string        // "builtin" | "mcp" | "skill" | "subagent" | "plugin"
	SourceID    string        // "core" | mcp server id | plugin id
	SourceName  string        // display source name
	Scope       string        // "global" | "workspace"
	WorkspaceID string        // non-empty when Scope == "workspace"
	DefaultRisk sdk.RiskLevel // hint for UI display
}

type registeredTool struct {
	id   uint64
	tool sdk.Tool
	meta RegisterMeta
}

// Registry is a thread-safe container of callable tools (built-in, MCP, skill, or plugin tools)
// with Global + Project (Workspace) scope isolation and live enable/disable toggles.
type Registry struct {
	mu       sync.RWMutex
	nextID   uint64
	tools    map[string]registeredTool
	db       *storage.DB
	disabled map[string]bool // key: "<scope>|<workspace_id>|<tool_name>" -> true if disabled
}

// NewRegistry creates an empty tool Registry.
func NewRegistry() *Registry {
	return &Registry{
		tools:    make(map[string]registeredTool),
		disabled: make(map[string]bool),
	}
}

// AttachDB attaches SQLite storage to persist per-scope tool enable/disable toggles and loads existing states.
func (r *Registry) AttachDB(ctx context.Context, db *storage.DB) error {
	if r == nil || db == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := db.Reader().QueryContext(ctx, `SELECT tool_name, scope, workspace_id, enabled FROM tool_states`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	loaded := make(map[string]bool)
	for rows.Next() {
		var name, scope, wsID string
		var enabled int
		if err := rows.Scan(&name, &scope, &wsID, &enabled); err != nil {
			return err
		}
		if enabled == 0 {
			loaded[toolStateKey(scope, wsID, name)] = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	r.mu.Lock()
	r.db = db
	r.disabled = loaded
	r.mu.Unlock()
	return nil
}

// ClearWorkspaceOverrides removes in-memory disable overrides for a deleted workspace.
func (r *Registry) ClearWorkspaceOverrides(workspaceID string) {
	if r == nil {
		return
	}
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return
	}
	prefix := "workspace|" + workspaceID + "|"
	r.mu.Lock()
	for k := range r.disabled {
		if strings.HasPrefix(k, prefix) {
			delete(r.disabled, k)
		}
	}
	r.mu.Unlock()
}

func toolStateKey(scope, workspaceID, name string) string {
	scope = strings.TrimSpace(scope)
	if scope != "workspace" {
		scope = "global"
		workspaceID = ""
	}
	return scope + "|" + strings.TrimSpace(workspaceID) + "|" + strings.TrimSpace(name)
}

func inferDefaultMeta(t sdk.Tool) RegisterMeta {
	name := strings.TrimSpace(t.Schema().Name)
	meta := RegisterMeta{
		Category:    "builtin",
		SourceID:    "core",
		SourceName:  "Owl Built-in",
		Scope:       "global",
		DefaultRisk: sdk.RiskL1Auto,
	}
	switch {
	case name == "fs_write" || name == "fs_edit":
		meta.DefaultRisk = sdk.RiskL2Session
	case name == "fs_delete" || name == "shell_exec":
		meta.DefaultRisk = sdk.RiskL3Always
	case name == "spawn_subagent":
		meta.Category = "subagent"
		meta.SourceName = "Subagent Orchestrator"
	case name == "skill_read":
		meta.Category = "skill"
		meta.SourceName = "Skill Runtime"
	case strings.HasPrefix(name, "mcp__"):
		meta.Category = "mcp"
	}
	return meta
}

// Register adds or replaces a tool by its schema name with inferred global built-in metadata.
func (r *Registry) Register(t sdk.Tool) sdk.DisposeFunc {
	if t == nil {
		return func() error { return nil }
	}
	return r.RegisterWithMeta(t, inferDefaultMeta(t))
}

// RegisterWithMeta adds or replaces a tool with explicit provenance and scope metadata
// and returns a reversible DisposeFunc suitable for MCP/Plugin rollback.
func (r *Registry) RegisterWithMeta(t sdk.Tool, meta RegisterMeta) sdk.DisposeFunc {
	if t == nil {
		return func() error { return nil }
	}
	name := strings.TrimSpace(t.Schema().Name)
	if name == "" {
		return func() error { return nil }
	}

	if strings.TrimSpace(meta.Category) == "" {
		meta.Category = inferDefaultMeta(t).Category
	}
	if strings.TrimSpace(meta.SourceID) == "" {
		meta.SourceID = "core"
	}
	if strings.TrimSpace(meta.SourceName) == "" {
		meta.SourceName = meta.SourceID
	}
	if strings.TrimSpace(meta.Scope) != "workspace" {
		meta.Scope = "global"
		meta.WorkspaceID = ""
	} else {
		meta.WorkspaceID = strings.TrimSpace(meta.WorkspaceID)
	}
	if meta.DefaultRisk == "" {
		meta.DefaultRisk = inferDefaultMeta(t).DefaultRisk
	}

	r.mu.Lock()
	r.nextID++
	regID := r.nextID
	r.tools[name] = registeredTool{id: regID, tool: t, meta: meta}
	r.mu.Unlock()

	return func() error {
		r.mu.Lock()
		if cur, ok := r.tools[name]; ok && cur.id == regID {
			delete(r.tools, name)
		}
		r.mu.Unlock()
		return nil
	}
}

// SetToolEnabled toggles a tool on/off in either global scope or a specific workspace scope.
func (r *Registry) SetToolEnabled(ctx context.Context, toolName, scope, workspaceID string, enabled bool) error {
	toolName = strings.TrimSpace(toolName)
	if toolName == "" {
		return nil
	}
	if scope != "workspace" {
		scope = "global"
		workspaceID = ""
	} else {
		workspaceID = strings.TrimSpace(workspaceID)
	}
	key := toolStateKey(scope, workspaceID, toolName)

	r.mu.Lock()
	db := r.db
	if enabled {
		delete(r.disabled, key)
	} else {
		r.disabled[key] = true
	}
	r.mu.Unlock()

	if db != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		enabledInt := 0
		if enabled {
			enabledInt = 1
		}
		_, err := db.Writer().ExecContext(ctx, `
			INSERT INTO tool_states (tool_name, scope, workspace_id, enabled, updated_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(tool_name, scope, workspace_id) DO UPDATE SET
				enabled = excluded.enabled,
				updated_at = excluded.updated_at
		`, toolName, scope, workspaceID, enabledInt, time.Now().UnixMilli())
		return err
	}
	return nil
}

// isEnabledLocked checks whether toolName is enabled for the given workspaceID (global disable
// or workspace-specific disable both turn off the tool).
func (r *Registry) isEnabledLocked(toolName, workspaceID string) bool {
	if r.disabled[toolStateKey("global", "", toolName)] {
		return false
	}
	if workspaceID != "" && r.disabled[toolStateKey("workspace", workspaceID, toolName)] {
		return false
	}
	return true
}

// IsEnabled reports whether toolName is active for workspaceID.
func (r *Registry) IsEnabled(toolName, workspaceID string) bool {
	r.mu.RLock()
	ok := r.isEnabledLocked(toolName, strings.TrimSpace(workspaceID))
	r.mu.RUnlock()
	return ok
}

// Get retrieves a registered tool by name.
func (r *Registry) Get(name string) (sdk.Tool, bool) {
	r.mu.RLock()
	entry, ok := r.tools[name]
	r.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return entry.tool, true
}

// GetForSession retrieves a registered tool only if it is visible and enabled for (mode, workspaceID).
func (r *Registry) GetForSession(name string, mode sdk.SessionMode, workspaceID string) (sdk.Tool, bool) {
	wsID := strings.TrimSpace(workspaceID)
	r.mu.RLock()
	entry, ok := r.tools[name]
	if !ok {
		r.mu.RUnlock()
		return nil, false
	}
	visible := r.matchesSessionLocked(entry, mode, wsID)
	r.mu.RUnlock()
	if !visible {
		return nil, false
	}
	return entry.tool, true
}

func (r *Registry) matchesSessionLocked(entry registeredTool, mode sdk.SessionMode, workspaceID string) bool {
	if mode == sdk.SessionModeChat && !entry.tool.AllowedInChat() {
		return false
	}
	if entry.meta.Scope == "workspace" {
		if workspaceID == "" || entry.meta.WorkspaceID != workspaceID {
			return false
		}
	}
	return r.isEnabledLocked(entry.tool.Schema().Name, workspaceID)
}

// SchemasForMode returns globally visible tool schemas for mode (backward compatible helper).
func (r *Registry) SchemasForMode(mode sdk.SessionMode) []sdk.ToolSchema {
	return r.SchemasForSession(mode, "")
}

// SchemasForSession returns tool schemas available in (mode, workspaceID), strictly enforcing
// Chat vs Task permissions, Global vs Project MCP scope isolation, and live disable toggles.
func (r *Registry) SchemasForSession(mode sdk.SessionMode, workspaceID string) []sdk.ToolSchema {
	wsID := strings.TrimSpace(workspaceID)
	r.mu.RLock()
	schemas := make([]sdk.ToolSchema, 0, len(r.tools))
	for _, entry := range r.tools {
		if !r.matchesSessionLocked(entry, mode, wsID) {
			continue
		}
		schemas = append(schemas, entry.tool.Schema())
	}
	r.mu.RUnlock()

	sort.Slice(schemas, func(i, j int) bool {
		return schemas[i].Name < schemas[j].Name
	})
	return schemas
}

// ListDescriptors returns rich metadata descriptors for all tools visible in the requested scope
// ("global" shows global tools; "workspace" shows global + that workspace's scoped tools).
func (r *Registry) ListDescriptors(scope, workspaceID string) []sdk.ToolMetadata {
	wsID := strings.TrimSpace(workspaceID)
	r.mu.RLock()
	out := make([]sdk.ToolMetadata, 0, len(r.tools))
	for _, entry := range r.tools {
		if scope == "global" && entry.meta.Scope == "workspace" {
			continue
		}
		if scope == "workspace" && entry.meta.Scope == "workspace" && entry.meta.WorkspaceID != wsID {
			continue
		}
		sch := entry.tool.Schema()
		enabled := r.isEnabledLocked(sch.Name, wsID)
		if scope == "global" {
			enabled = !r.disabled[toolStateKey("global", "", sch.Name)]
		}
		out = append(out, sdk.ToolMetadata{
			Name:          sch.Name,
			Description:   sch.Description,
			Category:      entry.meta.Category,
			SourceID:      entry.meta.SourceID,
			SourceName:    entry.meta.SourceName,
			Scope:         entry.meta.Scope,
			WorkspaceID:   entry.meta.WorkspaceID,
			AllowedInChat: entry.tool.AllowedInChat(),
			DefaultRisk:   entry.meta.DefaultRisk,
			Enabled:       enabled,
		})
	}
	r.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// ListDescriptorsForSession returns descriptors of tools currently active for (mode, workspaceID).
func (r *Registry) ListDescriptorsForSession(mode sdk.SessionMode, workspaceID string) []sdk.ToolMetadata {
	wsID := strings.TrimSpace(workspaceID)
	r.mu.RLock()
	out := make([]sdk.ToolMetadata, 0, len(r.tools))
	for _, entry := range r.tools {
		if !r.matchesSessionLocked(entry, mode, wsID) {
			continue
		}
		sch := entry.tool.Schema()
		out = append(out, sdk.ToolMetadata{
			Name:          sch.Name,
			Description:   sch.Description,
			Category:      entry.meta.Category,
			SourceID:      entry.meta.SourceID,
			SourceName:    entry.meta.SourceName,
			Scope:         entry.meta.Scope,
			WorkspaceID:   entry.meta.WorkspaceID,
			AllowedInChat: entry.tool.AllowedInChat(),
			DefaultRisk:   entry.meta.DefaultRisk,
			Enabled:       true,
		})
	}
	r.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// List returns all registered tools sorted deterministically by schema name.
func (r *Registry) List() []sdk.Tool {
	r.mu.RLock()
	list := make([]sdk.Tool, 0, len(r.tools))
	for _, entry := range r.tools {
		list = append(list, entry.tool)
	}
	r.mu.RUnlock()

	sort.Slice(list, func(i, j int) bool {
		return list[i].Schema().Name < list[j].Schema().Name
	})
	return list
}

// RegisterBuiltinTools registers the standard local filesystem and shell tools
// and returns a combined DisposeFunc that unregisters all of them cleanly.
func RegisterBuiltinTools(reg *Registry, owlDataDir string, cfgMgr *config.Manager, promoter ShellJobPromoter) sdk.DisposeFunc {
	disposers := []sdk.DisposeFunc{
		reg.Register(NewFSReadTool()),
		reg.Register(NewFSListTool()),
		reg.Register(NewFSSearchTool()),
		reg.Register(NewFSWriteTool(owlDataDir)),
		reg.Register(NewFSEditTool(owlDataDir)),
		reg.Register(NewFSDeleteTool(owlDataDir)),
		reg.Register(NewShellExecTool(cfgMgr, promoter)),
		reg.Register(NewWebSearchTool(cfgMgr)),
	}
	return func() error {
		var firstErr error
		for _, fn := range disposers {
			if err := fn(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	}
}
