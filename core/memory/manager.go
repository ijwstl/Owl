package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/retrieval"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	ScopeGlobal    = "global"
	ScopeWorkspace = "workspace"

	TierL1Core    = "L1_core"
	TierL2Daily   = "L2_daily"
	TierKnowledge = "knowledge"

	CandidateStatusPending  = "pending"
	CandidateStatusAccepted = "accepted"
	CandidateStatusRejected = "rejected"

	defaultCoreTokenBudget = 2000
	defaultDailyRetainDays = 30
	dailyDateLayout        = "2006-01-02"
	conflictJaccardCutoff  = 0.30
)

var (
	// ErrMemoryBudgetExceeded is returned when accepting an L1_core candidate would push
	// MEMORY.md over RuntimeConfig.MemoryCoreTokenBudget, signaling the user to consolidate first.
	ErrMemoryBudgetExceeded = errors.New("owl: memory core token budget exceeded")

	// ErrCandidateAlreadyResolved is returned when attempting to accept or reject a non-pending candidate.
	ErrCandidateAlreadyResolved = errors.New("owl: memory candidate already resolved")
)

// Manager implements Owl's file-native tiered memory system (L0 AGENTS.md, L1 MEMORY.md,
// L2 daily notes + archive) with Staging Inbox anti-pollution guardrails and auto-reindexing.
type Manager struct {
	dataDir   string
	db        *storage.DB
	retriever *retrieval.SQLiteRetriever
	cfgMgr    *config.Manager
	now       func() time.Time

	mu sync.Mutex
}

// NewManager creates a file-native tiered memory manager.
func NewManager(dataDir string, db *storage.DB, retriever *retrieval.SQLiteRetriever, cfgMgr *config.Manager) *Manager {
	if retriever == nil && db != nil {
		retriever = retrieval.NewSQLiteRetriever(db)
	}
	return &Manager{
		dataDir:   dataDir,
		db:        db,
		retriever: retriever,
		cfgMgr:    cfgMgr,
		now:       time.Now,
	}
}

// Retriever returns the underlying SQLiteRetriever.
func (m *Manager) Retriever() *retrieval.SQLiteRetriever {
	return m.retriever
}

// SetClock overrides the current time source (primarily for deterministic tests).
func (m *Manager) SetClock(fn func() time.Time) {
	if fn == nil {
		m.now = time.Now
		return
	}
	m.now = fn
}

func (m *Manager) runtimeConfig() config.RuntimeConfig {
	if m.cfgMgr == nil {
		return config.DefaultEffectiveConfig().Runtime
	}
	cfg := m.cfgMgr.Current()
	if cfg == nil {
		return config.DefaultEffectiveConfig().Runtime
	}
	return cfg.Runtime
}

// IsGlobalMemoryActive evaluates live global memory toggles and incognito state.
func (m *Manager) IsGlobalMemoryActive(incognito bool) bool {
	if incognito {
		return false
	}
	rt := m.runtimeConfig()
	return rt.MemoryEnabled && rt.GlobalMemoryEnabled
}

// IsWorkspaceMemoryActive evaluates live workspace memory toggles, per-workspace toggle,
// and incognito state.
func (m *Manager) IsWorkspaceMemoryActive(ws *sdk.Workspace, incognito bool) bool {
	if incognito || ws == nil {
		return false
	}
	rt := m.runtimeConfig()
	return rt.MemoryEnabled && rt.WorkspaceMemoryEnabled && ws.MemoryEnabled
}

// GlobalAgentsPath returns the path to the global L0 AGENTS.md file.
func (m *Manager) GlobalAgentsPath() string {
	return filepath.Join(m.dataDir, "memory", "AGENTS.md")
}

// scopeRootDir resolves the Markdown storage root for global or workspace memory.
func (m *Manager) scopeRootDir(scope string, ws *sdk.Workspace) (string, error) {
	switch scope {
	case ScopeGlobal:
		return filepath.Join(m.dataDir, "memory"), nil
	case ScopeWorkspace:
		if ws == nil || strings.TrimSpace(ws.ID) == "" {
			return "", fmt.Errorf("workspace with non-empty ID is required for workspace memory scope")
		}
		if ws.MemoryStorageMode == sdk.MemoryStorageWorkspaceDotOwl &&
			len(ws.Paths) > 0 && strings.TrimSpace(ws.Paths[0].Path) != "" {
			return filepath.Join(ws.Paths[0].Path, ".owl"), nil
		}
		return filepath.Join(m.dataDir, "memory", "workspaces", ws.ID), nil
	default:
		return "", fmt.Errorf("invalid memory scope %q", scope)
	}
}

// CoreMemoryPath returns the path to MEMORY.md for the given scope and workspace.
func (m *Manager) CoreMemoryPath(scope string, ws *sdk.Workspace) (string, error) {
	root, err := m.scopeRootDir(scope, ws)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "MEMORY.md"), nil
}

// DailyDir returns the daily notes directory for the given scope and workspace.
func (m *Manager) DailyDir(scope string, ws *sdk.Workspace) (string, error) {
	root, err := m.scopeRootDir(scope, ws)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "daily"), nil
}

// DailyNotePath returns the Markdown file path for a specific date's L2 daily note.
func (m *Manager) DailyNotePath(scope string, ws *sdk.Workspace, date time.Time) (string, error) {
	dir, err := m.DailyDir(scope, ws)
	if err != nil {
		return "", err
	}
	if date.IsZero() {
		date = m.now()
	}
	return filepath.Join(dir, date.Format(dailyDateLayout)+".md"), nil
}

// ReadGlobalAgents hot-reads <dataDir>/memory/AGENTS.md. Returns empty string if absent.
func (m *Manager) ReadGlobalAgents() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return readFileIfExists(m.GlobalAgentsPath())
}

// SaveGlobalAgents atomically writes <dataDir>/memory/AGENTS.md.
func (m *Manager) SaveGlobalAgents(content string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return writeFileAtomic(m.GlobalAgentsPath(), content)
}

// ReadCoreMemory reads MEMORY.md for the given scope/workspace. Returns empty string if absent.
func (m *Manager) ReadCoreMemory(scope string, ws *sdk.Workspace) (string, error) {
	path, err := m.CoreMemoryPath(scope, ws)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return readFileIfExists(path)
}

// SaveCoreMemory writes MEMORY.md and atomically refreshes its derived memory_chunks index.
func (m *Manager) SaveCoreMemory(ctx context.Context, scope string, ws *sdk.Workspace, content string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveCoreMemoryLocked(ctx, scope, ws, content)
}

func (m *Manager) saveCoreMemoryLocked(ctx context.Context, scope string, ws *sdk.Workspace, content string) error {
	path, err := m.CoreMemoryPath(scope, ws)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, content); err != nil {
		return fmt.Errorf("write core memory %q: %w", path, err)
	}
	return m.reindexFileLocked(ctx, scope, TierL1Core, ws, path, content, m.now())
}

// ReadDailyNote reads a specific date's daily note file. Returns empty string if absent.
func (m *Manager) ReadDailyNote(scope string, ws *sdk.Workspace, date time.Time) (string, error) {
	path, err := m.DailyNotePath(scope, ws, date)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return readFileIfExists(path)
}

// AppendDailyNote appends an entry to daily/YYYY-MM-DD.md and re-indexes it as L2_daily chunks.
func (m *Manager) AppendDailyNote(ctx context.Context, scope string, ws *sdk.Workspace, date time.Time, entry string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.appendDailyNoteLocked(ctx, scope, ws, date, entry)
}

func (m *Manager) appendDailyNoteLocked(ctx context.Context, scope string, ws *sdk.Workspace, date time.Time, entry string) error {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return fmt.Errorf("daily note entry must not be empty")
	}
	if date.IsZero() {
		date = m.now()
	}

	path, err := m.DailyNotePath(scope, ws, date)
	if err != nil {
		return err
	}
	existing, err := readFileIfExists(path)
	if err != nil {
		return err
	}

	var updated string
	formatted := formatBulletEntry(entry)
	if strings.TrimSpace(existing) == "" {
		updated = fmt.Sprintf("# %s\n\n%s\n", date.Format(dailyDateLayout), formatted)
	} else {
		updated = strings.TrimRight(existing, "\r\n") + "\n\n" + formatted + "\n"
	}

	if err := writeFileAtomic(path, updated); err != nil {
		return fmt.Errorf("write daily note %q: %w", path, err)
	}
	return m.reindexFileLocked(ctx, scope, TierL2Daily, ws, path, updated, date)
}

func (m *Manager) reindexFileLocked(
	ctx context.Context,
	scope, tier string,
	ws *sdk.Workspace,
	filePath, content string,
	ts time.Time,
) error {
	if m.retriever == nil {
		return nil
	}
	if err := m.retriever.DeleteByFile(ctx, filePath); err != nil {
		return fmt.Errorf("clear existing index for %q: %w", filePath, err)
	}

	chunks := splitMarkdownChunks(content)
	if len(chunks) == 0 {
		return nil
	}

	var mtime int64
	if info, err := os.Stat(filePath); err == nil {
		mtime = info.ModTime().UnixMilli()
	}
	if ts.IsZero() {
		ts = m.now()
	}
	tsMs := ts.UnixMilli()

	var wsID string
	if scope == ScopeWorkspace && ws != nil {
		wsID = ws.ID
	}

	for _, chunkText := range chunks {
		if err := m.retriever.Index(ctx, sdk.MemoryChunk{
			ID:          storage.NewID(),
			Scope:       scope,
			Tier:        tier,
			WorkspaceID: wsID,
			FilePath:    filePath,
			FileMtime:   mtime,
			Archived:    false,
			Content:     chunkText,
			CreatedAt:   tsMs,
			UpdatedAt:   tsMs,
		}); err != nil {
			return fmt.Errorf("index chunk for %q: %w", filePath, err)
		}
	}
	return nil
}

// ArchiveExpiredDailyNotes moves daily notes older than RuntimeConfig.MemoryDailyRetainDays
// into daily/archive/ and marks their indexed memory_chunks as archived = 1.
// Returns the list of archived destination file paths.
func (m *Manager) ArchiveExpiredDailyNotes(ctx context.Context, scope string, ws *sdk.Workspace, now time.Time) ([]string, error) {
	if now.IsZero() {
		now = m.now()
	}

	retainDays := m.runtimeConfig().MemoryDailyRetainDays
	if retainDays <= 0 {
		retainDays = defaultDailyRetainDays
	}

	dailyDir, err := m.DailyDir(scope, ws)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	entries, err := os.ReadDir(dailyDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read daily directory %q: %w", dailyDir, err)
	}

	cutoff := startOfDay(now).AddDate(0, 0, -retainDays)
	archiveDir := filepath.Join(dailyDir, "archive")
	var archivedPaths []string

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		base := strings.TrimSuffix(e.Name(), ".md")
		noteDate, err := time.ParseInLocation(dailyDateLayout, base, now.Location())
		if err != nil {
			continue
		}
		if !noteDate.Before(cutoff) {
			continue
		}

		if err := os.MkdirAll(archiveDir, 0o700); err != nil {
			return archivedPaths, fmt.Errorf("create archive directory %q: %w", archiveDir, err)
		}

		srcPath := filepath.Join(dailyDir, e.Name())
		dstPath := filepath.Join(archiveDir, e.Name())
		if err := os.Rename(srcPath, dstPath); err != nil {
			return archivedPaths, fmt.Errorf("archive daily note %q: %w", srcPath, err)
		}

		if m.retriever != nil {
			if err := m.retriever.MarkFileArchived(ctx, srcPath, true); err != nil {
				return archivedPaths, fmt.Errorf("mark archived in index %q: %w", srcPath, err)
			}
			if err := m.retriever.RelocateFile(ctx, srcPath, dstPath); err != nil {
				return archivedPaths, fmt.Errorf("relocate archived path %q: %w", dstPath, err)
			}
		}

		archivedPaths = append(archivedPaths, dstPath)
	}

	sort.Strings(archivedPaths)
	return archivedPaths, nil
}

// EstimateTokens provides a fast, deterministic token count estimate:
// CJK runes count ~1.2 tokens each, and non-CJK runes count ~0.25 tokens each (len/4).
func EstimateTokens(text string) int {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	var cjkCount, otherCount int
	for _, r := range text {
		if isCJKRune(r) {
			cjkCount++
		} else {
			otherCount++
		}
	}
	est := int(math.Ceil(float64(cjkCount)*1.2 + float64(otherCount)/4.0))
	if est < 1 {
		return 1
	}
	return est
}

// EstimateTokens exposes token estimation as a Manager method as well.
func (m *Manager) EstimateTokens(text string) int {
	return EstimateTokens(text)
}

// ProposeCandidate evaluates anti-pollution guardrails before staging or writing a proposed memory:
//   - Respects live memory toggles (returns nil, false, nil if disabled).
//   - Deduplicates against indexed memory chunks and pending candidates (returns nil, false, nil on exact match).
//   - Detects strong lexical overlap with an existing chunk and sets ConflictChunkID for UI diff review.
//   - Stages into memory_candidates(status='pending') and returns (cand, true, nil) when target_tier == "L1_core"
//     or Runtime.MemoryRequireApproval is true.
//   - Appends directly to today's daily note and returns (cand, false, nil) when target_tier == "L2_daily"
//     and Runtime.MemoryRequireApproval is false.
func (m *Manager) ProposeCandidate(
	ctx context.Context,
	cand sdk.MemoryCandidate,
	ws *sdk.Workspace,
) (*sdk.MemoryCandidate, bool, error) {
	cand.ProposedContent = strings.TrimSpace(cand.ProposedContent)
	if cand.ProposedContent == "" {
		return nil, false, fmt.Errorf("proposed memory content must not be empty")
	}
	if cand.Scope == "" {
		cand.Scope = ScopeGlobal
	}
	if cand.Scope != ScopeGlobal && cand.Scope != ScopeWorkspace {
		return nil, false, fmt.Errorf("invalid candidate scope %q", cand.Scope)
	}
	if cand.TargetTier == "" {
		cand.TargetTier = TierL1Core
	}
	if cand.TargetTier != TierL1Core && cand.TargetTier != TierL2Daily {
		return nil, false, fmt.Errorf("invalid candidate target tier %q", cand.TargetTier)
	}

	// Enforce live memory toggles.
	switch cand.Scope {
	case ScopeGlobal:
		if !m.IsGlobalMemoryActive(false) {
			return nil, false, nil
		}
		cand.WorkspaceID = ""
	case ScopeWorkspace:
		if !m.IsWorkspaceMemoryActive(ws, false) {
			return nil, false, nil
		}
		if cand.WorkspaceID == "" {
			cand.WorkspaceID = ws.ID
		}
	}

	normProposed := normalizeForDedupe(cand.ProposedContent)
	if normProposed == "" {
		return nil, false, fmt.Errorf("proposed memory content contains no meaningful text")
	}

	// Deduplicate & detect conflicts via retriever search in the same scope.
	if m.retriever != nil {
		hits, err := m.retriever.Search(ctx, sdk.SearchQuery{
			Query:       cand.ProposedContent,
			Scopes:      []string{cand.Scope},
			WorkspaceID: cand.WorkspaceID,
			TopK:        5,
		})
		if err != nil {
			return nil, false, fmt.Errorf("dedupe search: %w", err)
		}
		for _, h := range hits {
			if containsNormalizedDuplicate(h.Chunk.Content, normProposed) {
				return nil, false, nil
			}
		}
		if len(hits) > 0 && cand.ConflictChunkID == "" {
			if hasStrongConflictOverlap(cand.ProposedContent, hits[0].Chunk.Content) {
				cand.ConflictChunkID = hits[0].Chunk.ID
			}
		}
	}

	// Also skip exact duplicates already waiting in the Staging Inbox.
	dupPending, err := m.hasDuplicatePendingCandidate(ctx, cand.Scope, cand.WorkspaceID, normProposed)
	if err != nil {
		return nil, false, fmt.Errorf("check pending candidates: %w", err)
	}
	if dupPending {
		return nil, false, nil
	}

	rt := m.runtimeConfig()
	if cand.TargetTier == TierL1Core || rt.MemoryRequireApproval {
		if cand.ID == "" {
			cand.ID = storage.NewID()
		}
		cand.Status = CandidateStatusPending
		cand.CreatedAt = m.now().UnixMilli()
		cand.ResolvedAt = nil

		var wsArg any
		if cand.WorkspaceID != "" {
			wsArg = cand.WorkspaceID
		}
		_, err := m.db.Writer().ExecContext(ctx, `
			INSERT INTO memory_candidates (
				id, scope, workspace_id, target_tier, source_session_id,
				proposed_content, conflict_chunk_id, status, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			cand.ID, cand.Scope, wsArg, cand.TargetTier, cand.SourceSessionID,
			cand.ProposedContent, cand.ConflictChunkID, cand.Status, cand.CreatedAt,
		)
		if err != nil {
			return nil, false, fmt.Errorf("insert memory candidate: %w", err)
		}
		return &cand, true, nil
	}

	// L2_daily with MemoryRequireApproval == false: append directly to today's daily note.
	now := m.now()
	if err := m.AppendDailyNote(ctx, cand.Scope, ws, now, cand.ProposedContent); err != nil {
		return nil, false, err
	}
	nowMs := now.UnixMilli()
	if cand.ID == "" {
		cand.ID = storage.NewID()
	}
	cand.Status = CandidateStatusAccepted
	cand.CreatedAt = nowMs
	cand.ResolvedAt = &nowMs
	return &cand, false, nil
}

// ListCandidates returns Staging Inbox candidates filtered by status (or all when status is empty).
func (m *Manager) ListCandidates(ctx context.Context, status string) ([]sdk.MemoryCandidate, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if status != "" {
		rows, err = m.db.Reader().QueryContext(ctx, `
			SELECT id, scope, workspace_id, target_tier, source_session_id,
			       proposed_content, conflict_chunk_id, status, created_at, resolved_at
			FROM memory_candidates
			WHERE status = ?
			ORDER BY created_at DESC
		`, status)
	} else {
		rows, err = m.db.Reader().QueryContext(ctx, `
			SELECT id, scope, workspace_id, target_tier, source_session_id,
			       proposed_content, conflict_chunk_id, status, created_at, resolved_at
			FROM memory_candidates
			ORDER BY created_at DESC
		`)
	}
	if err != nil {
		return nil, fmt.Errorf("list memory candidates: %w", err)
	}
	defer func() { _ = rows.Close() }()

	candidates := make([]sdk.MemoryCandidate, 0)
	for rows.Next() {
		var (
			c          sdk.MemoryCandidate
			wsID       sql.NullString
			resolvedAt sql.NullInt64
		)
		if err := rows.Scan(
			&c.ID, &c.Scope, &wsID, &c.TargetTier, &c.SourceSessionID,
			&c.ProposedContent, &c.ConflictChunkID, &c.Status, &c.CreatedAt, &resolvedAt,
		); err != nil {
			return nil, fmt.Errorf("scan memory candidate: %w", err)
		}
		c.WorkspaceID = wsID.String
		if resolvedAt.Valid {
			v := resolvedAt.Int64
			c.ResolvedAt = &v
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate memory candidates: %w", err)
	}
	return candidates, nil
}

// AcceptCandidate approves a pending Staging Inbox candidate, optionally substituting editedContent,
// enforces MemoryCoreTokenBudget for L1_core targets, persists & re-indexes the target Markdown file,
// and marks the candidate as accepted.
func (m *Manager) AcceptCandidate(ctx context.Context, id string, editedContent string, ws *sdk.Workspace) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cand, err := m.getCandidateByID(ctx, id)
	if err != nil {
		return err
	}
	if cand.Status != CandidateStatusPending {
		return fmt.Errorf("%w: candidate %s is %s", ErrCandidateAlreadyResolved, id, cand.Status)
	}

	finalContent := strings.TrimSpace(editedContent)
	if finalContent == "" {
		finalContent = strings.TrimSpace(cand.ProposedContent)
	}
	if finalContent == "" {
		return fmt.Errorf("accepted memory content must not be empty")
	}

	if cand.Scope == ScopeWorkspace {
		if ws == nil || strings.TrimSpace(ws.ID) == "" {
			return fmt.Errorf("workspace is required to accept workspace-scoped candidate %s", id)
		}
		if cand.WorkspaceID != "" && ws.ID != cand.WorkspaceID {
			return fmt.Errorf("workspace ID mismatch: candidate belongs to %q, got %q", cand.WorkspaceID, ws.ID)
		}
	}

	switch cand.TargetTier {
	case TierL1Core:
		path, err := m.CoreMemoryPath(cand.Scope, ws)
		if err != nil {
			return err
		}
		existing, err := readFileIfExists(path)
		if err != nil {
			return err
		}
		updated := appendCoreMemoryEntry(existing, finalContent)

		budget := m.runtimeConfig().MemoryCoreTokenBudget
		if budget <= 0 {
			budget = defaultCoreTokenBudget
		}
		estimated := EstimateTokens(updated)
		if estimated > budget {
			return fmt.Errorf(
				"%w: %d tokens exceeds MemoryCoreTokenBudget (%d); please consolidate MEMORY.md before accepting",
				ErrMemoryBudgetExceeded, estimated, budget,
			)
		}

		if err := m.saveCoreMemoryLocked(ctx, cand.Scope, ws, updated); err != nil {
			return err
		}

	case TierL2Daily:
		if err := m.appendDailyNoteLocked(ctx, cand.Scope, ws, m.now(), finalContent); err != nil {
			return err
		}

	default:
		return fmt.Errorf("unsupported target tier %q", cand.TargetTier)
	}

	nowMs := m.now().UnixMilli()
	res, err := m.db.Writer().ExecContext(ctx, `
		UPDATE memory_candidates
		SET status = ?, proposed_content = ?, resolved_at = ?
		WHERE id = ? AND status = ?
	`, CandidateStatusAccepted, finalContent, nowMs, id, CandidateStatusPending)
	if err != nil {
		return fmt.Errorf("mark candidate %s accepted: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check candidate %s rows affected: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: candidate %s", ErrCandidateAlreadyResolved, id)
	}
	return nil
}

// RejectCandidate marks a pending Staging Inbox candidate as rejected.
func (m *Manager) RejectCandidate(ctx context.Context, id string) error {
	nowMs := m.now().UnixMilli()
	res, err := m.db.Writer().ExecContext(ctx, `
		UPDATE memory_candidates
		SET status = ?, resolved_at = ?
		WHERE id = ? AND status = ?
	`, CandidateStatusRejected, nowMs, id, CandidateStatusPending)
	if err != nil {
		return fmt.Errorf("reject candidate %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("reject candidate %s rows affected: %w", id, err)
	}
	if affected > 0 {
		return nil
	}

	// Distinguish missing record from already-resolved candidate.
	cand, err := m.getCandidateByID(ctx, id)
	if err != nil {
		return err
	}
	return fmt.Errorf("%w: candidate %s is %s", ErrCandidateAlreadyResolved, id, cand.Status)
}

func (m *Manager) getCandidateByID(ctx context.Context, id string) (*sdk.MemoryCandidate, error) {
	var (
		c          sdk.MemoryCandidate
		wsID       sql.NullString
		resolvedAt sql.NullInt64
	)
	err := m.db.Reader().QueryRowContext(ctx, `
		SELECT id, scope, workspace_id, target_tier, source_session_id,
		       proposed_content, conflict_chunk_id, status, created_at, resolved_at
		FROM memory_candidates
		WHERE id = ?
	`, id).Scan(
		&c.ID, &c.Scope, &wsID, &c.TargetTier, &c.SourceSessionID,
		&c.ProposedContent, &c.ConflictChunkID, &c.Status, &c.CreatedAt, &resolvedAt,
	)
	if err == sql.ErrNoRows {
		return nil, sdk.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get candidate %s: %w", id, err)
	}
	c.WorkspaceID = wsID.String
	if resolvedAt.Valid {
		v := resolvedAt.Int64
		c.ResolvedAt = &v
	}
	return &c, nil
}

func (m *Manager) hasDuplicatePendingCandidate(ctx context.Context, scope, workspaceID, normProposed string) (bool, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if scope == ScopeWorkspace {
		rows, err = m.db.Reader().QueryContext(ctx, `
			SELECT proposed_content
			FROM memory_candidates
			WHERE status = ? AND scope = ? AND workspace_id = ?
		`, CandidateStatusPending, ScopeWorkspace, workspaceID)
	} else {
		rows, err = m.db.Reader().QueryContext(ctx, `
			SELECT proposed_content
			FROM memory_candidates
			WHERE status = ? AND scope = ?
		`, CandidateStatusPending, ScopeGlobal)
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			return false, err
		}
		if normalizeForDedupe(content) == normProposed {
			return true, nil
		}
	}
	return false, rows.Err()
}

func readFileIfExists(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %q: %w", path, err)
	}
	return string(raw), nil
}

func writeFileAtomic(path, content string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create directory %q: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".owl-mem-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}

	if _, err := tmp.WriteString(content); err != nil {
		cleanup()
		return fmt.Errorf("write temp file %q: %w", tmpName, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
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

func appendCoreMemoryEntry(existing, entry string) string {
	formatted := formatBulletEntry(entry)
	if strings.TrimSpace(existing) == "" {
		return formatted + "\n"
	}
	return strings.TrimRight(existing, "\r\n") + "\n\n" + formatted + "\n"
}

func formatBulletEntry(entry string) string {
	trimmed := strings.TrimSpace(entry)
	if strings.HasPrefix(trimmed, "- ") ||
		strings.HasPrefix(trimmed, "* ") ||
		strings.HasPrefix(trimmed, "#") {
		return trimmed
	}
	return "- " + trimmed
}

// splitMarkdownChunks splits a Markdown document into paragraph/section blocks
// suitable for fine-grained BM25 and vector indexing.
func splitMarkdownChunks(content string) []string {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var chunks []string
	var cur []string

	flush := func() {
		if len(cur) == 0 {
			return
		}
		block := strings.TrimSpace(strings.Join(cur, "\n"))
		cur = cur[:0]
		if block != "" {
			chunks = append(chunks, block)
		}
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			flush()
			continue
		}
		if strings.HasPrefix(trimmed, "#") && len(cur) > 0 {
			flush()
		}
		cur = append(cur, line)
	}
	flush()

	return chunks
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func isCJKRune(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

func normalizeForDedupe(s string) string {
	s = strings.TrimSpace(s)
	for {
		switch {
		case strings.HasPrefix(s, "- "):
			s = strings.TrimSpace(s[2:])
		case strings.HasPrefix(s, "* "):
			s = strings.TrimSpace(s[2:])
		case strings.HasPrefix(s, "+ "):
			s = strings.TrimSpace(s[2:])
		default:
			goto donePrefix
		}
	}
donePrefix:
	// Strip optional leading [HH:MM] timestamp tag.
	if len(s) >= 7 && s[0] == '[' && s[3] == ':' && s[6] == ']' &&
		isASCIIDigit(s[1]) && isASCIIDigit(s[2]) && isASCIIDigit(s[4]) && isASCIIDigit(s[5]) {
		s = strings.TrimSpace(s[7:])
	}
	fields := strings.Fields(strings.ToLower(s))
	return strings.Join(fields, " ")
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func containsNormalizedDuplicate(chunkContent, normProposed string) bool {
	if normalizeForDedupe(chunkContent) == normProposed {
		return true
	}
	for _, line := range strings.Split(strings.ReplaceAll(chunkContent, "\r\n", "\n"), "\n") {
		if normalizeForDedupe(line) == normProposed {
			return true
		}
	}
	return false
}

func hasStrongConflictOverlap(proposed, existing string) bool {
	termsA := retrieval.ExtractQueryTerms(proposed)
	termsB := retrieval.ExtractQueryTerms(existing)
	if len(termsA) == 0 || len(termsB) == 0 {
		return false
	}

	setB := make(map[string]struct{}, len(termsB))
	for _, t := range termsB {
		setB[t] = struct{}{}
	}

	inter := 0
	for _, t := range termsA {
		if _, ok := setB[t]; ok {
			inter++
		}
	}
	if inter == 0 {
		return false
	}
	union := len(termsA) + len(termsB) - inter
	if union == 0 {
		return false
	}
	jaccard := float64(inter) / float64(union)
	return jaccard >= conflictJaccardCutoff && (inter >= 2 || len(termsA) <= 2 || len(termsB) <= 2)
}
