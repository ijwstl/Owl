package skill

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

// SaveSkillInput carries parameters for creating or updating a pure SKILL.md package.
type SaveSkillInput struct {
	Key                    string            `json:"key,omitempty"`          // Canonical directory slug (falls back to SanitizeSlug(Name))
	Scope                  string            `json:"scope"`                  // "global" | "workspace" (defaults to "global")
	WorkspaceID            string            `json:"workspace_id,omitempty"` // Required when Scope == "workspace"
	Name                   string            `json:"name,omitempty"`
	Description            string            `json:"description,omitempty"`
	Tags                   []string          `json:"tags,omitempty"`
	AllowedTools           []string          `json:"allowed_tools,omitempty"`
	DisableModelInvocation bool              `json:"disable_model_invocation,omitempty"`
	Body                   string            `json:"body,omitempty"`
	Content                string            `json:"content,omitempty"`        // Full raw SKILL.md; when non-empty, written directly instead of formatting fields
	Scripts                map[string]string      `json:"scripts,omitempty"`        // Optional relative paths under scripts/ -> file content
	References             map[string]string      `json:"references,omitempty"`     // Optional relative paths under references/ -> file content
	ExtraFiles             map[string][]byte      `json:"-"`                        // Optional arbitrary relative paths under skillDir -> raw bytes (text or binary)
	ExtraFileModes         map[string]os.FileMode `json:"-"`                        // Optional file mode hints for ExtraFiles (e.g. executable bit from ZIP)
	ReplaceAssets          bool                   `json:"replace_assets,omitempty"` // If true, prunes existing scripts/ or references/ (and extra files when ExtraFiles != nil)
	SourceID               string            `json:"source_id,omitempty"`
	SourceItemID           string            `json:"source_item_id,omitempty"`
	Version                string            `json:"version,omitempty"`
	InstalledAt            int64             `json:"installed_at,omitempty"`
}

type skillProvenance struct {
	SourceID     string
	SourceItemID string
	Version      string
	InstalledAt  int64
}

// Manager implements Owl's scoped pure SKILL.md runtime with Global + Workspace discovery,
// SQLite-persisted enable/disable states, atomic CRUD, and progressive prompt summaries.
type Manager struct {
	dataDir string
	db      *storage.DB
	wsMgr   *workspace.Manager
	now     func() time.Time

	mu            sync.RWMutex
	memStates     map[string]bool            // Fallback state map when db == nil
	memProvenance map[string]skillProvenance // Fallback provenance map when db == nil
}

// NewManager creates a Skill Manager backed by Owl's data directory, SQLite DB, and Workspace Manager.
func NewManager(dataDir string, db *storage.DB, wsMgr *workspace.Manager) *Manager {
	cleanDataDir := strings.TrimSpace(dataDir)
	if cleanDataDir != "" {
		if abs, err := filepath.Abs(cleanDataDir); err == nil {
			cleanDataDir = filepath.Clean(abs)
		} else {
			cleanDataDir = filepath.Clean(cleanDataDir)
		}
	}
	return &Manager{
		dataDir:       cleanDataDir,
		db:            db,
		wsMgr:         wsMgr,
		now:           time.Now,
		memStates:     make(map[string]bool),
		memProvenance: make(map[string]skillProvenance),
	}
}

// SetClock overrides the current time source (primarily for deterministic tests).
func (m *Manager) SetClock(fn func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fn == nil {
		m.now = time.Now
		return
	}
	m.now = fn
}

// GlobalSkillsDir returns the managed global skills root (<dataDir>/skills).
func (m *Manager) GlobalSkillsDir() string {
	return filepath.Join(m.dataDir, "skills")
}

// WorkspaceAppDataSkillsDir returns the AppData project skills root (<dataDir>/workspaces/<wsID>/skills).
func (m *Manager) WorkspaceAppDataSkillsDir(workspaceID string) string {
	return filepath.Join(m.dataDir, "workspaces", strings.TrimSpace(workspaceID), "skills")
}

// SetEnabled persists an enable/disable toggle for a skill in global or workspace scope.
func (m *Manager) SetEnabled(ctx context.Context, key, scope, workspaceID string, enabled bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	slug := SanitizeSlug(key)
	if slug == "" {
		return fmt.Errorf("skill: invalid skill key %q", key)
	}

	normScope, normWSID, err := normalizeScopeAndWorkspace(scope, workspaceID, false)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.db == nil {
		m.memStates[stateMapKey(normScope, normWSID, slug)] = enabled
		return nil
	}

	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	_, err = m.db.Writer().ExecContext(ctx, `
		INSERT INTO skill_states (skill_key, scope, workspace_id, enabled, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(skill_key, scope, workspace_id) DO UPDATE SET
			enabled = excluded.enabled,
			updated_at = excluded.updated_at
	`, slug, normScope, normWSID, enabledInt, m.now().UnixMilli())
	if err != nil {
		return fmt.Errorf("skill: persist skill_states for %q (%s): %w", slug, normScope, err)
	}
	return nil
}

// ListSkills discovers and lists skills for the requested scope:
//   - "global": lists global skills with global enabled states.
//   - "workspace": lists project-level skills for workspaceID with workspace enabled states.
//   - "all" or "": lists the effective merged view (global + project when workspaceID != ""),
//     with project skills overriding global skills of the same key/name and each record tagged with Scope.
func (m *Manager) ListSkills(ctx context.Context, scope, workspaceID string) ([]SkillRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	normScope := strings.TrimSpace(scope)
	if normScope == "" {
		normScope = ScopeAll
	}
	wsID := strings.TrimSpace(workspaceID)

	var ws *sdk.Workspace
	if (normScope == ScopeWorkspace || normScope == ScopeAll) && wsID != "" {
		var err error
		ws, err = m.resolveWorkspace(ctx, wsID)
		if err != nil {
			return nil, err
		}
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	switch normScope {
	case ScopeGlobal:
		return m.listGlobalLocked(ctx, false)
	case ScopeWorkspace:
		if ws == nil {
			return []SkillRecord{}, nil
		}
		return m.listWorkspaceLocked(ctx, ws, false)
	case ScopeAll:
		globals, err := m.listGlobalLocked(ctx, false)
		if err != nil {
			return nil, err
		}
		if ws == nil {
			return globals, nil
		}
		wsSkills, err := m.listWorkspaceLocked(ctx, ws, false)
		if err != nil {
			return nil, err
		}
		return mergeGlobalAndWorkspace(globals, wsSkills), nil
	default:
		return nil, fmt.Errorf("skill: invalid scope %q (expected global, workspace, or all)", scope)
	}
}

// ActiveSkillsForSession returns all enabled skills active for the given session mode and workspace.
// Global enabled skills are always included. In Task mode with a workspace, enabled workspace skills
// are merged on top and override any global skill sharing the same key or case-insensitive name.
func (m *Manager) ActiveSkillsForSession(ctx context.Context, mode sdk.SessionMode, ws *sdk.Workspace) ([]SkillRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	globals, err := m.listGlobalLocked(ctx, false)
	if err != nil {
		return nil, err
	}
	activeGlobal := filterEnabled(globals)

	if mode != sdk.SessionModeTask || ws == nil || strings.TrimSpace(ws.ID) == "" {
		return activeGlobal, nil
	}

	wsSkills, err := m.listWorkspaceLocked(ctx, ws, false)
	if err != nil {
		return nil, err
	}
	activeWS := filterEnabled(wsSkills)

	return mergeGlobalAndWorkspace(activeGlobal, activeWS), nil
}

// BuildPromptSummaries builds compact progressive-disclosure catalog entries for PromptComposer P4.
// Skills with DisableModelInvocation=true are excluded from the prompt catalog.
func (m *Manager) BuildPromptSummaries(ctx context.Context, mode sdk.SessionMode, ws *sdk.Workspace) ([]string, error) {
	skills, err := m.ActiveSkillsForSession(ctx, mode, ws)
	if err != nil {
		return nil, err
	}

	summaries := make([]string, 0, len(skills))
	for _, s := range skills {
		if s.DisableModelInvocation {
			continue
		}
		name := strings.TrimSpace(s.Name)
		if name == "" {
			name = s.Key
		}
		desc := collapseWhitespace(s.Description)
		if desc == "" {
			desc = "No description provided."
		}
		summaries = append(summaries, fmt.Sprintf(
			"- **%s** [%s]: %s (call `skill_read` with name=%q to load full instructions)",
			name, s.Scope, desc, s.Key,
		))
	}
	return summaries, nil
}

// GetSkill loads a single skill with full raw Content, parsed Body, Scripts, and References.
// When scope is "" or "all" and workspaceID is provided, project skills take precedence over global skills.
func (m *Manager) GetSkill(ctx context.Context, key, scope, workspaceID string) (*SkillRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	rawKey := strings.TrimSpace(key)
	if rawKey == "" || strings.Contains(rawKey, "..") || strings.ContainsAny(rawKey, "/\\\x00") {
		return nil, fmt.Errorf("skill: invalid skill key %q", key)
	}

	normScope := strings.TrimSpace(scope)
	if normScope == "" {
		normScope = ScopeAll
	}
	wsID := strings.TrimSpace(workspaceID)

	var ws *sdk.Workspace
	if (normScope == ScopeWorkspace || normScope == ScopeAll) && wsID != "" {
		var err error
		ws, err = m.resolveWorkspace(ctx, wsID)
		if err != nil {
			return nil, err
		}
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.getSkillLocked(ctx, rawKey, normScope, ws)
}

// ResolveForSession resolves an enabled skill by key or name within the session's active scope
// (Chat mode: enabled global skills only; Task mode: enabled workspace skills overriding global skills)
// and returns the fully populated SkillRecord (with Content, Body, Scripts, and References).
func (m *Manager) ResolveForSession(ctx context.Context, nameOrKey string, mode sdk.SessionMode, ws *sdk.Workspace) (*SkillRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	rawQuery := strings.TrimSpace(nameOrKey)
	if rawQuery == "" || strings.Contains(rawQuery, "..") || strings.ContainsAny(rawQuery, "/\\\x00") {
		return nil, fmt.Errorf("skill: invalid skill name %q", nameOrKey)
	}

	active, err := m.ActiveSkillsForSession(ctx, mode, ws)
	if err != nil {
		return nil, err
	}

	matched := findMatchingSkill(active, rawQuery)
	if matched == nil {
		return nil, fmt.Errorf("%w: skill %q", sdk.ErrNotFound, rawQuery)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	rawBytes, err := os.ReadFile(matched.FilePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: skill %q", sdk.ErrNotFound, rawQuery)
		}
		return nil, fmt.Errorf("skill: read %q: %w", matched.FilePath, err)
	}
	rec := *matched
	rec.Content = string(rawBytes)
	parsed := ParseSkillMarkdown(rec.Key, rec.Content)
	rec.Body = parsed.Body
	return &rec, nil
}

// SaveSkill creates or updates a SKILL.md package (plus optional scripts/ and references/ assets)
// atomically in the appropriate Global or Workspace managed skill root.
func (m *Manager) SaveSkill(ctx context.Context, in SaveSkillInput) (*SkillRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	normScope, normWSID, err := normalizeScopeAndWorkspace(in.Scope, in.WorkspaceID, false)
	if err != nil {
		return nil, err
	}

	var ws *sdk.Workspace
	if normScope == ScopeWorkspace {
		ws, err = m.resolveWorkspace(ctx, normWSID)
		if err != nil {
			return nil, err
		}
	}

	slug, err := resolveSaveSlug(in)
	if err != nil {
		return nil, err
	}

	rawContent := in.Content
	if strings.TrimSpace(rawContent) == "" {
		displayName := strings.TrimSpace(in.Name)
		if displayName == "" {
			displayName = slug
		}
		rawContent = formatSkillMarkdown(
			displayName,
			in.Description,
			in.Tags,
			in.AllowedTools,
			in.DisableModelInvocation,
			in.Body,
		)
	}

	// Validate all relative script/reference/extra paths before touching disk.
	cleanScripts, err := validateAssetMap("scripts", in.Scripts)
	if err != nil {
		return nil, err
	}
	cleanRefs, err := validateAssetMap("references", in.References)
	if err != nil {
		return nil, err
	}
	cleanExtra, err := validateExtraFileMap(in.ExtraFiles)
	if err != nil {
		return nil, err
	}

	rootDir := m.resolveSaveRootDir(normScope, ws)
	if rootDir == "" {
		return nil, errors.New("skill: dataDir must not be empty")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := os.MkdirAll(rootDir, 0o700); err != nil {
		return nil, fmt.Errorf("skill: create skills root %q: %w", rootDir, err)
	}

	skillDir := filepath.Join(rootDir, slug)
	if err := ensureStrictSubpath(skillDir, rootDir); err != nil {
		return nil, fmt.Errorf("skill: unsafe skill directory %q: %w", slug, err)
	}

	// Reject overwriting through a symlinked skill directory.
	if info, lerr := os.Lstat(skillDir); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("skill: refusing to overwrite symlinked skill directory %q", skillDir)
	}

	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		return nil, fmt.Errorf("skill: create skill directory %q: %w", skillDir, err)
	}

	skillFilePath := filepath.Join(skillDir, SkillFileName)
	if err := writeFileAtomic(skillFilePath, rawContent, 0o600); err != nil {
		return nil, fmt.Errorf("skill: write SKILL.md: %w", err)
	}

	if in.ReplaceAssets && in.ExtraFiles != nil {
		if err := pruneNonSkillMDEntries(skillDir); err != nil {
			return nil, err
		}
	}

	if len(cleanScripts) > 0 || (in.ReplaceAssets && in.Scripts != nil) {
		if err := writeAssetsAtomic(skillDir, "scripts", cleanScripts, in.ReplaceAssets, true); err != nil {
			return nil, err
		}
	}
	if len(cleanRefs) > 0 || (in.ReplaceAssets && in.References != nil) {
		if err := writeAssetsAtomic(skillDir, "references", cleanRefs, in.ReplaceAssets, false); err != nil {
			return nil, err
		}
	}
	if len(cleanExtra) > 0 {
		if err := writeExtraFilesAtomic(skillDir, cleanExtra, in.ExtraFileModes); err != nil {
			return nil, err
		}
	}

	if strings.TrimSpace(in.SourceID) != "" || strings.TrimSpace(in.SourceItemID) != "" || strings.TrimSpace(in.Version) != "" {
		installedAt := in.InstalledAt
		if installedAt <= 0 {
			installedAt = m.now().UnixMilli()
		}
		if err := m.saveProvenanceLocked(ctx, slug, normScope, normWSID, skillProvenance{
			SourceID:     strings.TrimSpace(in.SourceID),
			SourceItemID: strings.TrimSpace(in.SourceItemID),
			Version:      strings.TrimSpace(in.Version),
			InstalledAt:  installedAt,
		}); err != nil {
			return nil, err
		}
	}

	return m.getSkillLocked(ctx, slug, normScope, ws)
}

// DeleteSkill removes an Owl-managed skill directory and cleans up its skill_states record.
// It strictly refuses to delete paths outside Owl-managed skill roots or read-only external skills
// (.agents/skills, .claude/skills, or readonly workspace paths).
func (m *Manager) DeleteSkill(ctx context.Context, key, scope, workspaceID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	slug := SanitizeSlug(key)
	if slug == "" {
		return fmt.Errorf("skill: invalid skill key %q", key)
	}

	normScope, normWSID, err := normalizeScopeAndWorkspace(scope, workspaceID, false)
	if err != nil {
		return err
	}

	var ws *sdk.Workspace
	if normScope == ScopeWorkspace {
		ws, err = m.resolveWorkspace(ctx, normWSID)
		if err != nil {
			return err
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	allowedRoots := m.deletableRoots(normScope, ws)
	var targetDir string
	var matchedRoot string
	for _, root := range allowedRoots {
		candidate := filepath.Join(root, slug)
		info, lerr := os.Lstat(candidate)
		if errors.Is(lerr, os.ErrNotExist) {
			continue
		}
		if lerr != nil {
			return fmt.Errorf("skill: stat %q: %w", candidate, lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			// Verify link location itself sits inside root, and only unlink the symlink.
			if err := ensureStrictSubpath(filepath.Dir(candidate), root); err != nil && filepath.Clean(filepath.Dir(candidate)) != filepath.Clean(root) {
				return fmt.Errorf("skill: refusing to delete symlink outside Owl root: %w", err)
			}
			targetDir = candidate
			matchedRoot = root
			break
		}
		if !info.IsDir() {
			continue
		}
		if _, serr := os.Stat(filepath.Join(candidate, SkillFileName)); serr != nil {
			continue
		}
		if err := ensureStrictSubpath(candidate, root); err != nil {
			return fmt.Errorf("skill: refusing to delete outside Owl root: %w", err)
		}
		targetDir = candidate
		matchedRoot = root
		break
	}

	if targetDir == "" {
		// Check if the skill exists as a read-only external skill so we give an actionable error.
		if rec, gerr := m.getSkillLocked(ctx, slug, normScope, ws); gerr == nil && rec != nil && rec.ReadOnly {
			return fmt.Errorf("skill: %q (%s) is read-only and outside Owl-managed roots; disable it instead", slug, rec.SourceKind)
		}
		return fmt.Errorf("%w: skill %q", sdk.ErrNotFound, key)
	}

	info, lerr := os.Lstat(targetDir)
	if lerr != nil {
		return fmt.Errorf("skill: lstat %q: %w", targetDir, lerr)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(targetDir); err != nil {
			return fmt.Errorf("skill: remove symlink %q: %w", targetDir, err)
		}
	} else {
		if err := ensureStrictSubpath(targetDir, matchedRoot); err != nil {
			return fmt.Errorf("skill: containment check failed for %q: %w", targetDir, err)
		}
		if err := os.RemoveAll(targetDir); err != nil {
			return fmt.Errorf("skill: remove directory %q: %w", targetDir, err)
		}
	}

	if m.db == nil {
		k := stateMapKey(normScope, normWSID, slug)
		delete(m.memStates, k)
		delete(m.memProvenance, k)
		return nil
	}

	if _, err := m.db.Writer().ExecContext(ctx, `
		DELETE FROM skill_states
		WHERE skill_key = ? AND scope = ? AND workspace_id = ?
	`, slug, normScope, normWSID); err != nil {
		return fmt.Errorf("skill: clean up skill_states for %q: %w", slug, err)
	}
	_, _ = m.db.Writer().ExecContext(ctx, `
		DELETE FROM skill_provenance
		WHERE skill_key = ? AND scope = ? AND workspace_id = ?
	`, slug, normScope, normWSID)
	return nil
}

// --- Internal discovery, resolution, and persistence helpers ---

type discoveryRoot struct {
	dir        string
	scope      string
	wsID       string
	sourceKind string
	readOnly   bool
}

func (m *Manager) resolveWorkspace(ctx context.Context, workspaceID string) (*sdk.Workspace, error) {
	wsID := strings.TrimSpace(workspaceID)
	if wsID == "" {
		return nil, fmt.Errorf("skill: workspace_id must not be empty")
	}
	if strings.Contains(wsID, "..") || strings.ContainsAny(wsID, "/\\\x00") {
		return nil, fmt.Errorf("skill: invalid workspace_id %q", workspaceID)
	}
	if m.wsMgr != nil {
		return m.wsMgr.Get(ctx, wsID)
	}
	return &sdk.Workspace{
		ID:                wsID,
		MemoryStorageMode: sdk.MemoryStorageAppData,
	}, nil
}

func (m *Manager) resolveSaveRootDir(scope string, ws *sdk.Workspace) string {
	if scope == ScopeGlobal {
		if m.dataDir == "" {
			return ""
		}
		return m.GlobalSkillsDir()
	}
	if ws != nil && ws.MemoryStorageMode == sdk.MemoryStorageWorkspaceDotOwl {
		if writablePath := firstWritableWorkspacePath(ws); writablePath != "" {
			return filepath.Join(writablePath, ".owl", "skills")
		}
	}
	if m.dataDir == "" || ws == nil {
		return ""
	}
	return m.WorkspaceAppDataSkillsDir(ws.ID)
}

func (m *Manager) deletableRoots(scope string, ws *sdk.Workspace) []string {
	if scope == ScopeGlobal {
		if m.dataDir == "" {
			return nil
		}
		return []string{m.GlobalSkillsDir()}
	}
	if ws == nil || strings.TrimSpace(ws.ID) == "" {
		return nil
	}

	var dotOwlRoots []string
	for _, wp := range ws.Paths {
		if wp.Readonly || strings.TrimSpace(wp.Path) == "" {
			continue
		}
		dotOwlRoots = append(dotOwlRoots, filepath.Join(filepath.Clean(wp.Path), ".owl", "skills"))
	}

	var appDataRoots []string
	if m.dataDir != "" {
		appDataRoots = append(appDataRoots, m.WorkspaceAppDataSkillsDir(ws.ID))
	}

	if ws.MemoryStorageMode == sdk.MemoryStorageWorkspaceDotOwl {
		return append(dotOwlRoots, appDataRoots...)
	}
	return append(appDataRoots, dotOwlRoots...)
}

func (m *Manager) workspaceDiscoveryRoots(ws *sdk.Workspace) []discoveryRoot {
	if ws == nil || strings.TrimSpace(ws.ID) == "" {
		return nil
	}

	var appData []discoveryRoot
	if m.dataDir != "" {
		appData = append(appData, discoveryRoot{
			dir:        m.WorkspaceAppDataSkillsDir(ws.ID),
			scope:      ScopeWorkspace,
			wsID:       ws.ID,
			sourceKind: SourceOwlWorkspace,
			readOnly:   false,
		})
	}

	var dotOwlWritable []discoveryRoot
	var dotOwlReadonly []discoveryRoot
	var agents []discoveryRoot
	var claude []discoveryRoot
	for _, wp := range ws.Paths {
		p := strings.TrimSpace(wp.Path)
		if p == "" {
			continue
		}
		cleanPath := filepath.Clean(p)
		dotOwlEntry := discoveryRoot{
			dir:        filepath.Join(cleanPath, ".owl", "skills"),
			scope:      ScopeWorkspace,
			wsID:       ws.ID,
			sourceKind: SourceWorkspaceDotOwl,
			readOnly:   wp.Readonly,
		}
		if wp.Readonly {
			dotOwlReadonly = append(dotOwlReadonly, dotOwlEntry)
		} else {
			dotOwlWritable = append(dotOwlWritable, dotOwlEntry)
		}
		agents = append(agents, discoveryRoot{
			dir:        filepath.Join(cleanPath, ".agents", "skills"),
			scope:      ScopeWorkspace,
			wsID:       ws.ID,
			sourceKind: SourceWorkspaceAgents,
			readOnly:   true,
		})
		claude = append(claude, discoveryRoot{
			dir:        filepath.Join(cleanPath, ".claude", "skills"),
			scope:      ScopeWorkspace,
			wsID:       ws.ID,
			sourceKind: SourceWorkspaceClaude,
			readOnly:   true,
		})
	}

	dotOwl := append(dotOwlWritable, dotOwlReadonly...)
	roots := make([]discoveryRoot, 0, len(appData)+len(dotOwl)+len(agents)+len(claude))
	if ws.MemoryStorageMode == sdk.MemoryStorageWorkspaceDotOwl {
		roots = append(roots, dotOwl...)
		roots = append(roots, appData...)
	} else {
		roots = append(roots, appData...)
		roots = append(roots, dotOwl...)
	}
	roots = append(roots, agents...)
	roots = append(roots, claude...)
	return roots
}

func (m *Manager) listGlobalLocked(ctx context.Context, includeContent bool) ([]SkillRecord, error) {
	if m.dataDir == "" {
		return []SkillRecord{}, nil
	}
	roots := []discoveryRoot{{
		dir:        m.GlobalSkillsDir(),
		scope:      ScopeGlobal,
		wsID:       "",
		sourceKind: SourceOwlGlobal,
		readOnly:   false,
	}}
	states, err := m.loadStatesLocked(ctx, ScopeGlobal, "")
	if err != nil {
		return nil, err
	}
	records, err := discoverSkills(roots, states, includeContent)
	if err != nil {
		return nil, err
	}
	m.attachProvenanceLocked(ctx, ScopeGlobal, "", records)
	return records, nil
}

func (m *Manager) listWorkspaceLocked(ctx context.Context, ws *sdk.Workspace, includeContent bool) ([]SkillRecord, error) {
	if ws == nil || strings.TrimSpace(ws.ID) == "" {
		return []SkillRecord{}, nil
	}
	roots := m.workspaceDiscoveryRoots(ws)
	states, err := m.loadStatesLocked(ctx, ScopeWorkspace, ws.ID)
	if err != nil {
		return nil, err
	}
	records, err := discoverSkills(roots, states, includeContent)
	if err != nil {
		return nil, err
	}
	m.attachProvenanceLocked(ctx, ScopeWorkspace, ws.ID, records)
	return records, nil
}

func (m *Manager) saveProvenanceLocked(ctx context.Context, slug, scope, workspaceID string, prov skillProvenance) error {
	if m.db == nil {
		m.memProvenance[stateMapKey(scope, workspaceID, slug)] = prov
		return nil
	}
	_, err := m.db.Writer().ExecContext(ctx, `
		INSERT INTO skill_provenance (skill_key, scope, workspace_id, source_id, source_item_id, version, installed_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(skill_key, scope, workspace_id) DO UPDATE SET
			source_id = excluded.source_id,
			source_item_id = excluded.source_item_id,
			version = excluded.version,
			installed_at = excluded.installed_at,
			updated_at = excluded.updated_at
	`, slug, scope, workspaceID, prov.SourceID, prov.SourceItemID, prov.Version, prov.InstalledAt, m.now().UnixMilli())
	if err != nil {
		return fmt.Errorf("skill: persist skill_provenance for %q: %w", slug, err)
	}
	return nil
}

func (m *Manager) attachProvenanceLocked(ctx context.Context, scope, workspaceID string, records []SkillRecord) {
	if len(records) == 0 {
		return
	}
	provMap := make(map[string]skillProvenance)
	if m.db == nil {
		prefix := scope + "|" + workspaceID + "|"
		for k, v := range m.memProvenance {
			if strings.HasPrefix(k, prefix) {
				provMap[strings.TrimPrefix(k, prefix)] = v
			}
		}
	} else {
		rows, err := m.db.Reader().QueryContext(ctx, `
			SELECT skill_key, source_id, source_item_id, version, installed_at
			FROM skill_provenance
			WHERE scope = ? AND workspace_id = ?
		`, scope, workspaceID)
		if err == nil {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var key string
				var p skillProvenance
				if scanErr := rows.Scan(&key, &p.SourceID, &p.SourceItemID, &p.Version, &p.InstalledAt); scanErr == nil {
					provMap[key] = p
				}
			}
		}
	}
	for i := range records {
		if p, ok := provMap[records[i].Key]; ok {
			records[i].SourceID = p.SourceID
			records[i].SourceItemID = p.SourceItemID
			records[i].Version = p.Version
			records[i].InstalledAt = p.InstalledAt
		}
	}
}

func (m *Manager) getSkillLocked(ctx context.Context, query, scope string, ws *sdk.Workspace) (*SkillRecord, error) {
	switch scope {
	case ScopeGlobal:
		list, err := m.listGlobalLocked(ctx, true)
		if err != nil {
			return nil, err
		}
		if rec := findMatchingSkill(list, query); rec != nil {
			return rec, nil
		}
		return nil, fmt.Errorf("%w: skill %q", sdk.ErrNotFound, query)
	case ScopeWorkspace:
		if ws == nil {
			return nil, fmt.Errorf("skill: workspace_id is required for workspace scope")
		}
		list, err := m.listWorkspaceLocked(ctx, ws, true)
		if err != nil {
			return nil, err
		}
		if rec := findMatchingSkill(list, query); rec != nil {
			return rec, nil
		}
		return nil, fmt.Errorf("%w: skill %q", sdk.ErrNotFound, query)
	case ScopeAll:
		if ws != nil {
			wsList, err := m.listWorkspaceLocked(ctx, ws, true)
			if err != nil {
				return nil, err
			}
			if rec := findMatchingSkill(wsList, query); rec != nil {
				return rec, nil
			}
		}
		globalList, err := m.listGlobalLocked(ctx, true)
		if err != nil {
			return nil, err
		}
		if rec := findMatchingSkill(globalList, query); rec != nil {
			return rec, nil
		}
		return nil, fmt.Errorf("%w: skill %q", sdk.ErrNotFound, query)
	default:
		return nil, fmt.Errorf("skill: invalid scope %q (expected global, workspace, or all)", scope)
	}
}

func (m *Manager) loadStatesLocked(ctx context.Context, scope, workspaceID string) (map[string]bool, error) {
	states := make(map[string]bool)
	if m.db == nil {
		prefix := scope + "|" + workspaceID + "|"
		for k, v := range m.memStates {
			if strings.HasPrefix(k, prefix) {
				states[strings.TrimPrefix(k, prefix)] = v
			}
		}
		return states, nil
	}

	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT skill_key, enabled
		FROM skill_states
		WHERE scope = ? AND workspace_id = ?
	`, scope, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("skill: query skill_states (%s): %w", scope, err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var key string
		var enabled int
		if err := rows.Scan(&key, &enabled); err != nil {
			return nil, fmt.Errorf("skill: scan skill_states: %w", err)
		}
		states[key] = enabled != 0
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("skill: iterate skill_states: %w", err)
	}
	return states, nil
}

func discoverSkills(roots []discoveryRoot, states map[string]bool, includeContent bool) ([]SkillRecord, error) {
	seenRoots := make(map[string]struct{}, len(roots))
	seenKeys := make(map[string]struct{})
	records := make([]SkillRecord, 0)

	for _, root := range roots {
		if strings.TrimSpace(root.dir) == "" {
			continue
		}
		canonRoot := canonicalOrClean(root.dir)
		if _, dup := seenRoots[canonRoot]; dup {
			continue
		}
		seenRoots[canonRoot] = struct{}{}

		entries, err := os.ReadDir(root.dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("skill: read skills directory %q: %w", root.dir, err)
		}

		for _, entry := range entries {
			entryName := entry.Name()
			if strings.HasPrefix(entryName, ".") {
				continue
			}
			slug := SanitizeSlug(entryName)
			if slug == "" {
				continue
			}
			if _, exists := seenKeys[slug]; exists {
				continue
			}

			skillDir := filepath.Join(root.dir, entryName)
			dirInfo, serr := os.Stat(skillDir)
			if serr != nil || !dirInfo.IsDir() {
				continue
			}

			skillFile := filepath.Join(skillDir, SkillFileName)
			fileInfo, ferr := os.Stat(skillFile)
			if ferr != nil || fileInfo.IsDir() {
				continue
			}

			rawBytes, rerr := os.ReadFile(skillFile)
			if rerr != nil {
				return nil, fmt.Errorf("skill: read %q: %w", skillFile, rerr)
			}

			raw := string(rawBytes)
			parsed := ParseSkillMarkdown(slug, raw)
			enabled := true
			if v, ok := states[slug]; ok {
				enabled = v
			}

			scripts := listSubdirFiles(filepath.Join(skillDir, "scripts"))
			refs := listSubdirFiles(filepath.Join(skillDir, "references"))
			extraFiles := listExtraSkillFiles(skillDir)

			rec := SkillRecord{
				Key:                    slug,
				Name:                   parsed.Name,
				Description:            parsed.Description,
				Scope:                  root.scope,
				WorkspaceID:            root.wsID,
				SourceKind:             root.sourceKind,
				DirPath:                filepath.Clean(skillDir),
				FilePath:               filepath.Clean(skillFile),
				Tags:                   parsed.Tags,
				AllowedTools:           parsed.AllowedTools,
				DisableModelInvocation: parsed.DisableModelInvocation,
				Enabled:                enabled,
				ReadOnly:               root.readOnly,
				Scripts:                scripts,
				References:             refs,
				Files:                  extraFiles,
				UpdatedAt:              fileInfo.ModTime().UnixMilli(),
			}
			if includeContent {
				rec.Content = raw
				rec.Body = parsed.Body
			}

			seenKeys[slug] = struct{}{}
			records = append(records, rec)
		}
	}

	sortSkillRecords(records)
	return records, nil
}

func listSubdirFiles(subdir string) []string {
	info, err := os.Stat(subdir)
	if err != nil || !info.IsDir() {
		return nil
	}
	canonSubdir := canonicalOrClean(subdir)
	var files []string
	_ = filepath.WalkDir(subdir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if path == subdir {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		// Skip symlinks pointing outside the asset subdirectory.
		if d.Type()&os.ModeSymlink != 0 {
			canonPath, cerr := workspace.CanonicalizePath(path)
			if cerr != nil || !workspace.IsWithinDir(canonPath, canonSubdir) {
				return nil
			}
			st, serr := os.Stat(path)
			if serr != nil || st.IsDir() {
				return nil
			}
		}
		rel, rerr := filepath.Rel(subdir, path)
		if rerr != nil {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if len(files) == 0 {
		return nil
	}
	sort.Strings(files)
	return files
}

func listExtraSkillFiles(skillDir string) []string {
	info, err := os.Stat(skillDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	canonRoot := canonicalOrClean(skillDir)
	var files []string
	_ = filepath.WalkDir(skillDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if path == skillDir {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") || name == "__MACOSX" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(skillDir, path)
		if rerr != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		if d.IsDir() {
			if slashRel == "scripts" || slashRel == "references" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(slashRel, SkillFileName) {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			canonPath, cerr := workspace.CanonicalizePath(path)
			if cerr != nil || !workspace.IsWithinDir(canonPath, canonRoot) {
				return nil
			}
			st, serr := os.Stat(path)
			if serr != nil || st.IsDir() {
				return nil
			}
		}
		files = append(files, slashRel)
		return nil
	})
	if len(files) == 0 {
		return nil
	}
	sort.Strings(files)
	return files
}

func mergeGlobalAndWorkspace(globals, wsSkills []SkillRecord) []SkillRecord {
	merged := make([]SkillRecord, 0, len(globals)+len(wsSkills))
	merged = append(merged, globals...)

	for _, wsRec := range wsSkills {
		wsName := strings.TrimSpace(wsRec.Name)
		filtered := merged[:0]
		for _, g := range merged {
			sameKey := g.Key == wsRec.Key
			sameName := wsName != "" && strings.EqualFold(strings.TrimSpace(g.Name), wsName)
			if sameKey || sameName {
				continue
			}
			filtered = append(filtered, g)
		}
		merged = append(filtered, wsRec)
	}

	sortSkillRecords(merged)
	return merged
}

func filterEnabled(in []SkillRecord) []SkillRecord {
	out := make([]SkillRecord, 0, len(in))
	for _, s := range in {
		if s.Enabled {
			out = append(out, s)
		}
	}
	return out
}

func findMatchingSkill(list []SkillRecord, query string) *SkillRecord {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil
	}
	qSlug := SanitizeSlug(q)

	// 1. Exact key match.
	for i := range list {
		if list[i].Key == q {
			rec := list[i]
			return &rec
		}
	}
	// 2. Normalized slug match.
	if qSlug != "" {
		for i := range list {
			if list[i].Key == qSlug {
				rec := list[i]
				return &rec
			}
		}
	}
	// 3. Case-insensitive display name match.
	for i := range list {
		if strings.EqualFold(strings.TrimSpace(list[i].Name), q) {
			rec := list[i]
			return &rec
		}
	}
	return nil
}

func sortSkillRecords(records []SkillRecord) {
	sort.Slice(records, func(i, j int) bool {
		if records[i].Key != records[j].Key {
			return records[i].Key < records[j].Key
		}
		if records[i].Scope != records[j].Scope {
			return records[i].Scope < records[j].Scope
		}
		return records[i].SourceKind < records[j].SourceKind
	})
}

func normalizeScopeAndWorkspace(scope, workspaceID string, allowAll bool) (string, string, error) {
	s := strings.TrimSpace(scope)
	if s == "" {
		s = ScopeGlobal
	}
	wsID := strings.TrimSpace(workspaceID)

	switch s {
	case ScopeGlobal:
		return ScopeGlobal, "", nil
	case ScopeWorkspace:
		if wsID == "" {
			return "", "", errors.New("skill: workspace_id is required when scope is 'workspace'")
		}
		if strings.Contains(wsID, "..") || strings.ContainsAny(wsID, "/\\\x00") {
			return "", "", fmt.Errorf("skill: invalid workspace_id %q", workspaceID)
		}
		return ScopeWorkspace, wsID, nil
	case ScopeAll:
		if allowAll {
			return ScopeAll, wsID, nil
		}
		return "", "", fmt.Errorf("skill: scope must be 'global' or 'workspace', got %q", scope)
	default:
		return "", "", fmt.Errorf("skill: invalid scope %q (expected global or workspace)", scope)
	}
}

func resolveSaveSlug(in SaveSkillInput) (string, error) {
	if strings.TrimSpace(in.Key) != "" {
		slug := SanitizeSlug(in.Key)
		if slug == "" {
			return "", fmt.Errorf("skill: invalid skill key %q", in.Key)
		}
		return slug, nil
	}
	if strings.TrimSpace(in.Name) != "" {
		slug := SanitizeSlug(in.Name)
		if slug == "" {
			return "", fmt.Errorf("skill: invalid skill name %q", in.Name)
		}
		return slug, nil
	}
	if strings.TrimSpace(in.Content) != "" {
		parsed := ParseSkillMarkdown("", in.Content)
		if parsed.Key != "" {
			return parsed.Key, nil
		}
	}
	return "", errors.New("skill: key or name is required")
}

func firstWritableWorkspacePath(ws *sdk.Workspace) string {
	if ws == nil {
		return ""
	}
	for _, wp := range ws.Paths {
		if !wp.Readonly && strings.TrimSpace(wp.Path) != "" {
			return filepath.Clean(wp.Path)
		}
	}
	return ""
}

func validateAssetMap(subdirName string, assets map[string]string) (map[string]string, error) {
	if len(assets) == 0 {
		return nil, nil
	}
	prefix := subdirName + "/"
	clean := make(map[string]string, len(assets))
	for rawRel, content := range assets {
		rel := strings.TrimSpace(rawRel)
		if rel == "" {
			return nil, fmt.Errorf("skill: empty %s asset path", subdirName)
		}
		if strings.ContainsRune(rel, '\x00') || strings.ContainsRune(rel, '\\') || strings.Contains(rel, "..") {
			return nil, fmt.Errorf("skill: invalid %s asset path %q", subdirName, rawRel)
		}
		if strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) {
			return nil, fmt.Errorf("skill: %s asset path %q must be relative", subdirName, rawRel)
		}
		rel = strings.TrimPrefix(rel, prefix)
		cleaned := filepath.ToSlash(filepath.Clean(rel))
		if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
			return nil, fmt.Errorf("skill: unsafe %s asset path %q", subdirName, rawRel)
		}
		for _, seg := range strings.Split(cleaned, "/") {
			if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
				return nil, fmt.Errorf("skill: unsafe segment in %s asset path %q", subdirName, rawRel)
			}
		}
		clean[cleaned] = content
	}
	return clean, nil
}

func writeAssetsAtomic(skillDir, subdirName string, assets map[string]string, replaceAll, executableHint bool) error {
	assetRoot := filepath.Join(skillDir, subdirName)
	if replaceAll {
		if info, err := os.Lstat(assetRoot); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("skill: refusing to modify symlinked %s directory", subdirName)
			}
			if err := ensureStrictSubpath(assetRoot, skillDir); err != nil {
				return fmt.Errorf("skill: unsafe %s directory: %w", subdirName, err)
			}
			if err := os.RemoveAll(assetRoot); err != nil {
				return fmt.Errorf("skill: clean %s directory: %w", subdirName, err)
			}
		}
	}
	if len(assets) == 0 {
		return nil
	}
	if err := os.MkdirAll(assetRoot, 0o700); err != nil {
		return fmt.Errorf("skill: create %s directory: %w", subdirName, err)
	}

	keys := make([]string, 0, len(assets))
	for k := range assets {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, rel := range keys {
		content := assets[rel]
		fullPath := filepath.Join(assetRoot, filepath.FromSlash(rel))
		if err := ensureStrictSubpath(fullPath, assetRoot); err != nil {
			return fmt.Errorf("skill: unsafe %s file %q: %w", subdirName, rel, err)
		}
		perm := os.FileMode(0o600)
		if executableHint && isExecutableScript(rel, content) {
			perm = 0o700
		}
		if err := writeFileAtomic(fullPath, content, perm); err != nil {
			return fmt.Errorf("skill: write %s/%s: %w", subdirName, rel, err)
		}
	}
	return nil
}

func validateExtraFileMap(files map[string][]byte) (map[string][]byte, error) {
	if len(files) == 0 {
		return nil, nil
	}
	clean := make(map[string][]byte, len(files))
	for rawRel, content := range files {
		rel := strings.TrimSpace(rawRel)
		if rel == "" {
			return nil, errors.New("skill: empty bundled file path")
		}
		if strings.ContainsRune(rel, '\x00') || strings.ContainsRune(rel, '\\') || strings.Contains(rel, "..") {
			return nil, fmt.Errorf("skill: invalid bundled file path %q", rawRel)
		}
		if strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) {
			return nil, fmt.Errorf("skill: bundled file path %q must be relative", rawRel)
		}
		cleaned := filepath.ToSlash(filepath.Clean(rel))
		if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
			return nil, fmt.Errorf("skill: unsafe bundled file path %q", rawRel)
		}
		if strings.EqualFold(cleaned, SkillFileName) {
			return nil, fmt.Errorf("skill: bundled file cannot overwrite %s", SkillFileName)
		}
		for _, seg := range strings.Split(cleaned, "/") {
			if seg == "" || seg == "." || seg == ".." || seg == ".git" || seg == ".DS_Store" || seg == "__MACOSX" {
				return nil, fmt.Errorf("skill: unsafe segment in bundled file path %q", rawRel)
			}
		}
		clean[cleaned] = content
	}
	return clean, nil
}

func pruneNonSkillMDEntries(skillDir string) error {
	entries, err := os.ReadDir(skillDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("skill: read directory for prune: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.EqualFold(name, SkillFileName) {
			continue
		}
		target := filepath.Join(skillDir, name)
		info, lerr := os.Lstat(target)
		if lerr != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			_ = os.Remove(target)
			continue
		}
		if err := ensureStrictSubpath(target, skillDir); err != nil {
			return fmt.Errorf("skill: refuse pruning outside skill dir: %w", err)
		}
		if err := os.RemoveAll(target); err != nil {
			return fmt.Errorf("skill: prune stale bundled asset %q: %w", name, err)
		}
	}
	return nil
}

func writeExtraFilesAtomic(skillDir string, files map[string][]byte, modes map[string]os.FileMode) error {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, rel := range keys {
		data := files[rel]
		fullPath := filepath.Join(skillDir, filepath.FromSlash(rel))
		if err := ensureStrictSubpath(fullPath, skillDir); err != nil {
			return fmt.Errorf("skill: unsafe bundled file %q: %w", rel, err)
		}
		perm := os.FileMode(0o600)
		if modes != nil {
			if m, ok := modes[rel]; ok && m&0o111 != 0 {
				perm = 0o700
			}
		}
		if perm == 0o600 && isExecutableScript(rel, string(data[:minInt(len(data), 64)])) {
			perm = 0o700
		}
		if err := writeFileBytesAtomic(fullPath, data, perm); err != nil {
			return fmt.Errorf("skill: write bundled file %s: %w", rel, err)
		}
	}
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func isExecutableScript(relPath, content string) bool {
	if strings.HasPrefix(content, "#!") {
		return true
	}
	switch strings.ToLower(filepath.Ext(relPath)) {
	case ".sh", ".bash", ".zsh", ".py", ".rb", ".pl":
		return true
	default:
		return false
	}
}

func ensureStrictSubpath(target, root string) error {
	canonRoot, err := workspace.CanonicalizePath(root)
	if err != nil {
		return err
	}
	canonTarget, err := workspace.CanonicalizePath(target)
	if err != nil {
		return err
	}
	if canonTarget == canonRoot || !workspace.IsWithinDir(canonTarget, canonRoot) {
		return fmt.Errorf("path %q escapes root %q", target, root)
	}
	return nil
}

func canonicalOrClean(p string) string {
	if canon, err := workspace.CanonicalizePath(p); err == nil {
		return canon
	}
	return filepath.Clean(p)
}

func writeFileAtomic(path, content string, perm os.FileMode) error {
	return writeFileBytesAtomic(path, []byte(content), perm)
}

func writeFileBytesAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create directory %q: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".owl-skill-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}

	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write temp file %q: %w", tmpName, err)
	}
	if err := tmp.Chmod(perm); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp file %q: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close temp file %q: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("rename temp file to %q: %w", path, err)
	}
	return nil
}

func stateMapKey(scope, workspaceID, slug string) string {
	return scope + "|" + workspaceID + "|" + slug
}

func collapseWhitespace(s string) string {
	fields := strings.Fields(strings.TrimSpace(s))
	return strings.Join(fields, " ")
}
