package workspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

// Manager provides SQLite-backed CRUD for Multi-Root Workspaces and their attached directory paths.
type Manager struct {
	db *storage.DB
}

// NewManager creates a Workspace Manager backed by the given SQLite storage handle.
func NewManager(db *storage.DB) *Manager {
	return &Manager{db: db}
}

// Create creates a new Workspace with validated & canonicalized root paths.
// Defaults MemoryEnabled=true and MemoryStorageMode=sdk.MemoryStorageAppData.
func (m *Manager) Create(ctx context.Context, name, description string, paths []string) (*sdk.Workspace, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("workspace: name must not be empty")
	}

	// Validate, canonicalize, and deduplicate initial paths while preserving order.
	canonicalPaths := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		canon, err := validateRootDir(raw)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[canon]; dup {
			continue
		}
		seen[canon] = struct{}{}
		canonicalPaths = append(canonicalPaths, canon)
	}

	now := time.Now().UnixMilli()
	ws := &sdk.Workspace{
		ID:                storage.NewID(),
		Name:              name,
		Description:       description,
		MemoryEnabled:     true,
		MemoryStorageMode: sdk.MemoryStorageAppData,
		Paths:             make([]sdk.WorkspacePath, 0, len(canonicalPaths)),
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	tx, err := m.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("workspace: begin create tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Place newly created projects at the top of the sidebar list.
	var minOrder sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MIN(sort_order) FROM workspaces`).Scan(&minOrder); err != nil {
		return nil, fmt.Errorf("workspace: query min sort_order: %w", err)
	}
	if minOrder.Valid {
		ws.SortOrder = int(minOrder.Int64) - 1
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO workspaces(id, name, description, memory_enabled, memory_storage_mode, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, ws.ID, ws.Name, ws.Description, boolToInt(ws.MemoryEnabled), string(ws.MemoryStorageMode), ws.SortOrder, ws.CreatedAt, ws.UpdatedAt); err != nil {
		return nil, fmt.Errorf("workspace: insert workspace: %w", err)
	}

	for i, canon := range canonicalPaths {
		wp := sdk.WorkspacePath{
			ID:          storage.NewID(),
			WorkspaceID: ws.ID,
			Path:        canon,
			Readonly:    false,
			CreatedAt:   now + int64(i),
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO workspace_paths(id, workspace_id, path, readonly, created_at)
			VALUES (?, ?, ?, ?, ?)
		`, wp.ID, wp.WorkspaceID, wp.Path, boolToInt(wp.Readonly), wp.CreatedAt); err != nil {
			return nil, fmt.Errorf("workspace: insert path %q: %w", canon, err)
		}
		ws.Paths = append(ws.Paths, wp)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("workspace: commit create tx: %w", err)
	}
	return ws, nil
}

// Get loads a single Workspace along with its ordered root Paths.
// Returns sdk.ErrNotFound if the workspace does not exist.
func (m *Manager) Get(ctx context.Context, id string) (*sdk.Workspace, error) {
	if strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("%w: empty workspace id", sdk.ErrNotFound)
	}

	var ws sdk.Workspace
	var memEnabled int
	var storageMode string
	err := m.db.Reader().QueryRowContext(ctx, `
		SELECT id, name, description, memory_enabled, memory_storage_mode, sort_order, created_at, updated_at
		FROM workspaces
		WHERE id = ?
	`, id).Scan(&ws.ID, &ws.Name, &ws.Description, &memEnabled, &storageMode, &ws.SortOrder, &ws.CreatedAt, &ws.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: workspace %s", sdk.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("workspace: query workspace %s: %w", id, err)
	}

	ws.MemoryEnabled = memEnabled != 0
	ws.MemoryStorageMode = sdk.MemoryStorageMode(storageMode)

	paths, err := m.loadPathsForWorkspace(ctx, ws.ID)
	if err != nil {
		return nil, err
	}
	ws.Paths = paths
	return &ws, nil
}

// List returns all Workspaces ordered by user-defined sort_order (ascending), each populated with its Paths.
func (m *Manager) List(ctx context.Context) ([]sdk.Workspace, error) {
	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT id, name, description, memory_enabled, memory_storage_mode, sort_order, created_at, updated_at
		FROM workspaces
		ORDER BY sort_order ASC, created_at DESC, id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("workspace: list workspaces: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]sdk.Workspace, 0)
	indexByID := make(map[string]int)

	for rows.Next() {
		var ws sdk.Workspace
		var memEnabled int
		var storageMode string
		if err := rows.Scan(&ws.ID, &ws.Name, &ws.Description, &memEnabled, &storageMode, &ws.SortOrder, &ws.CreatedAt, &ws.UpdatedAt); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("workspace: scan workspace: %w", err)
		}
		ws.MemoryEnabled = memEnabled != 0
		ws.MemoryStorageMode = sdk.MemoryStorageMode(storageMode)
		ws.Paths = make([]sdk.WorkspacePath, 0)
		indexByID[ws.ID] = len(result)
		result = append(result, ws)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("workspace: iterate workspaces: %w", err)
	}
	// Explicitly release reader connection before opening the second cursor.
	_ = rows.Close()

	if len(result) == 0 {
		return result, nil
	}

	pathRows, err := m.db.Reader().QueryContext(ctx, `
		SELECT id, workspace_id, path, readonly, created_at
		FROM workspace_paths
		ORDER BY created_at ASC, rowid ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("workspace: list workspace paths: %w", err)
	}
	defer func() { _ = pathRows.Close() }()

	for pathRows.Next() {
		var wp sdk.WorkspacePath
		var ro int
		if err := pathRows.Scan(&wp.ID, &wp.WorkspaceID, &wp.Path, &ro, &wp.CreatedAt); err != nil {
			return nil, fmt.Errorf("workspace: scan workspace path: %w", err)
		}
		wp.Readonly = ro != 0
		if idx, ok := indexByID[wp.WorkspaceID]; ok {
			result[idx].Paths = append(result[idx].Paths, wp)
		}
	}
	if err := pathRows.Err(); err != nil {
		return nil, fmt.Errorf("workspace: iterate workspace paths: %w", err)
	}

	return result, nil
}

// Reorder persists an explicit display order for workspaces without mutating updated_at.
// Any existing workspaces omitted from orderedIDs are preserved at the end in their previous order.
func (m *Manager) Reorder(ctx context.Context, orderedIDs []string) ([]sdk.Workspace, error) {
	tx, err := m.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("workspace: begin reorder tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		SELECT id FROM workspaces
		ORDER BY sort_order ASC, created_at DESC, id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("workspace: query workspaces for reorder: %w", err)
	}
	existingOrder := make([]string, 0)
	existingSet := make(map[string]struct{})
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("workspace: scan id for reorder: %w", scanErr)
		}
		existingOrder = append(existingOrder, id)
		existingSet[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("workspace: iterate ids for reorder: %w", err)
	}
	_ = rows.Close()

	finalOrder := make([]string, 0, len(existingOrder))
	seen := make(map[string]struct{}, len(existingOrder))
	for _, raw := range orderedIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := existingSet[id]; !ok {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		finalOrder = append(finalOrder, id)
	}
	for _, id := range existingOrder {
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			finalOrder = append(finalOrder, id)
		}
	}

	for idx, id := range finalOrder {
		if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET sort_order = ? WHERE id = ?`, idx, id); err != nil {
			return nil, fmt.Errorf("workspace: set sort_order for %s: %w", id, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("workspace: commit reorder tx: %w", err)
	}
	return m.List(ctx)
}

// Update updates a Workspace's display name and description.
func (m *Manager) Update(ctx context.Context, id, name, description string) (*sdk.Workspace, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("workspace: name must not be empty")
	}

	now := time.Now().UnixMilli()
	res, err := m.db.Writer().ExecContext(ctx, `
		UPDATE workspaces
		SET name = ?, description = ?, updated_at = ?
		WHERE id = ?
	`, name, description, now, id)
	if err != nil {
		return nil, fmt.Errorf("workspace: update workspace %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("workspace: update rows affected: %w", err)
	}
	if affected == 0 {
		return nil, fmt.Errorf("%w: workspace %s", sdk.ErrNotFound, id)
	}
	return m.Get(ctx, id)
}

// SetMemoryConfig updates the per-workspace memory toggle and Markdown storage mode.
func (m *Manager) SetMemoryConfig(ctx context.Context, id string, enabled bool, storageMode sdk.MemoryStorageMode) (*sdk.Workspace, error) {
	if storageMode != sdk.MemoryStorageAppData && storageMode != sdk.MemoryStorageWorkspaceDotOwl {
		return nil, fmt.Errorf("workspace: invalid memory_storage_mode %q", storageMode)
	}

	now := time.Now().UnixMilli()
	res, err := m.db.Writer().ExecContext(ctx, `
		UPDATE workspaces
		SET memory_enabled = ?, memory_storage_mode = ?, updated_at = ?
		WHERE id = ?
	`, boolToInt(enabled), string(storageMode), now, id)
	if err != nil {
		return nil, fmt.Errorf("workspace: update memory config for %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("workspace: memory config rows affected: %w", err)
	}
	if affected == 0 {
		return nil, fmt.Errorf("%w: workspace %s", sdk.ErrNotFound, id)
	}
	return m.Get(ctx, id)
}

// AddPath validates, canonicalizes, and attaches a new root directory to an existing Workspace.
func (m *Manager) AddPath(ctx context.Context, workspaceID, rawPath string, readonly bool) (*sdk.WorkspacePath, error) {
	canon, err := validateRootDir(rawPath)
	if err != nil {
		return nil, err
	}

	now := time.Now().UnixMilli()
	wp := &sdk.WorkspacePath{
		ID:          storage.NewID(),
		WorkspaceID: workspaceID,
		Path:        canon,
		Readonly:    readonly,
		CreatedAt:   now,
	}

	tx, err := m.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("workspace: begin add path tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM workspaces WHERE id = ?`, workspaceID).Scan(&exists); err != nil {
		return nil, fmt.Errorf("workspace: check workspace %s: %w", workspaceID, err)
	}
	if exists == 0 {
		return nil, fmt.Errorf("%w: workspace %s", sdk.ErrNotFound, workspaceID)
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO workspace_paths(id, workspace_id, path, readonly, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, wp.ID, wp.WorkspaceID, wp.Path, boolToInt(wp.Readonly), wp.CreatedAt); err != nil {
		return nil, fmt.Errorf("workspace: insert path %q: %w", canon, err)
	}

	if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET updated_at = ? WHERE id = ?`, now, workspaceID); err != nil {
		return nil, fmt.Errorf("workspace: touch workspace updated_at: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("workspace: commit add path tx: %w", err)
	}
	return wp, nil
}

// RemovePath detaches a root directory path from a Workspace.
func (m *Manager) RemovePath(ctx context.Context, workspaceID, pathID string) error {
	now := time.Now().UnixMilli()
	tx, err := m.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("workspace: begin remove path tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		DELETE FROM workspace_paths
		WHERE id = ? AND workspace_id = ?
	`, pathID, workspaceID)
	if err != nil {
		return fmt.Errorf("workspace: remove path %s: %w", pathID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("workspace: remove path rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: workspace path %s", sdk.ErrNotFound, pathID)
	}

	if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET updated_at = ? WHERE id = ?`, now, workspaceID); err != nil {
		return fmt.Errorf("workspace: touch workspace updated_at: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("workspace: commit remove path tx: %w", err)
	}
	return nil
}

// SetPathReadonly toggles the readonly flag on an attached Workspace root path.
func (m *Manager) SetPathReadonly(ctx context.Context, workspaceID, pathID string, readonly bool) error {
	now := time.Now().UnixMilli()
	tx, err := m.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("workspace: begin set readonly tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		UPDATE workspace_paths
		SET readonly = ?
		WHERE id = ? AND workspace_id = ?
	`, boolToInt(readonly), pathID, workspaceID)
	if err != nil {
		return fmt.Errorf("workspace: update readonly for path %s: %w", pathID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("workspace: update readonly rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: workspace path %s", sdk.ErrNotFound, pathID)
	}

	if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET updated_at = ? WHERE id = ?`, now, workspaceID); err != nil {
		return fmt.Errorf("workspace: touch workspace updated_at: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("workspace: commit set readonly tx: %w", err)
	}
	return nil
}

// Delete deletes a Workspace and atomically removes its sessions, workspace-scoped
// memory/skills/tools/schedules, and mounted path records to preserve database consistency.
func (m *Manager) Delete(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: workspace %s", sdk.ErrNotFound, id)
	}

	tx, err := m.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("workspace: begin delete tx for %s: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM workspaces WHERE id = ?`, id).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: workspace %s", sdk.ErrNotFound, id)
		}
		return fmt.Errorf("workspace: lookup workspace %s: %w", id, err)
	}

	// Collect all sessions belonging to this workspace (including any subagents referencing them)
	// so non-FK references like scheduled_tasks.session_id can also be cleaned up atomically.
	sessRows, err := tx.QueryContext(ctx, `SELECT id FROM sessions WHERE workspace_id = ?`, id)
	if err != nil {
		return fmt.Errorf("workspace: list sessions for delete %s: %w", id, err)
	}
	var sessionIDs []string
	for sessRows.Next() {
		var sid string
		if scanErr := sessRows.Scan(&sid); scanErr != nil {
			_ = sessRows.Close()
			return fmt.Errorf("workspace: scan session id for delete %s: %w", id, scanErr)
		}
		sessionIDs = append(sessionIDs, sid)
	}
	if err := sessRows.Err(); err != nil {
		_ = sessRows.Close()
		return fmt.Errorf("workspace: iterate sessions for delete %s: %w", id, err)
	}
	_ = sessRows.Close()

	// Remove workspace-scoped scheduled tasks (ON DELETE CASCADE removes scheduled_task_runs)
	// and detach any global scheduled task pointing at a deleted session.
	if _, err := tx.ExecContext(ctx, `DELETE FROM scheduled_tasks WHERE workspace_id = ?`, id); err != nil {
		return fmt.Errorf("workspace: delete scheduled_tasks for %s: %w", id, err)
	}
	for _, sid := range sessionIDs {
		if _, err := tx.ExecContext(ctx, `UPDATE scheduled_tasks SET session_id = '' WHERE session_id = ?`, sid); err != nil {
			return fmt.Errorf("workspace: detach scheduled_tasks session %s: %w", sid, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE scheduled_tasks SET last_session_id = '' WHERE last_session_id = ?`, sid); err != nil {
			return fmt.Errorf("workspace: detach scheduled_tasks last_session %s: %w", sid, err)
		}
	}

	// Delete all sessions owned by this workspace. With PRAGMA foreign_keys = ON, SQLite
	// automatically cascades child subagent sessions, session_events, channel_bindings,
	// approvals, session_l2_grants, and background_jobs.
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE workspace_id = ?`, id); err != nil {
		return fmt.Errorf("workspace: delete sessions for %s: %w", id, err)
	}

	// Delete non-FK workspace-scoped records (memory_chunks trigger automatically cleans memory_chunks_fts).
	if _, err := tx.ExecContext(ctx, `DELETE FROM memory_chunks WHERE workspace_id = ?`, id); err != nil {
		return fmt.Errorf("workspace: delete memory_chunks for %s: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM memory_candidates WHERE workspace_id = ?`, id); err != nil {
		return fmt.Errorf("workspace: delete memory_candidates for %s: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM skill_states WHERE workspace_id = ?`, id); err != nil {
		return fmt.Errorf("workspace: delete skill_states for %s: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tool_states WHERE workspace_id = ?`, id); err != nil {
		return fmt.Errorf("workspace: delete tool_states for %s: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM skill_provenance WHERE workspace_id = ?`, id); err != nil {
		return fmt.Errorf("workspace: delete skill_provenance for %s: %w", id, err)
	}

	// Delete the workspace row itself (ON DELETE CASCADE removes workspace_paths and mcp_servers).
	if _, err := tx.ExecContext(ctx, `DELETE FROM workspaces WHERE id = ?`, id); err != nil {
		return fmt.Errorf("workspace: delete workspace %s: %w", id, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("workspace: commit delete tx for %s: %w", id, err)
	}
	return nil
}

func (m *Manager) loadPathsForWorkspace(ctx context.Context, workspaceID string) ([]sdk.WorkspacePath, error) {
	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT id, workspace_id, path, readonly, created_at
		FROM workspace_paths
		WHERE workspace_id = ?
		ORDER BY created_at ASC, rowid ASC
	`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("workspace: load paths for %s: %w", workspaceID, err)
	}
	defer func() { _ = rows.Close() }()

	paths := make([]sdk.WorkspacePath, 0)
	for rows.Next() {
		var wp sdk.WorkspacePath
		var ro int
		if err := rows.Scan(&wp.ID, &wp.WorkspaceID, &wp.Path, &ro, &wp.CreatedAt); err != nil {
			return nil, fmt.Errorf("workspace: scan path: %w", err)
		}
		wp.Readonly = ro != 0
		paths = append(paths, wp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("workspace: iterate paths: %w", err)
	}
	return paths, nil
}

func validateRootDir(rawPath string) (string, error) {
	canon, err := CanonicalizePath(rawPath)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(canon)
	if err != nil {
		return "", fmt.Errorf("workspace: invalid root directory %q: %w", rawPath, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workspace: root path %q is not a directory", rawPath)
	}
	return canon, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
