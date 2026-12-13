package memory

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/retrieval"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

type testEnv struct {
	dataDir   string
	db        *storage.DB
	retriever *retrieval.SQLiteRetriever
	cfgMgr    *config.Manager
	mgr       *Manager
	composer  *PromptComposer
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()

	db, err := storage.Open(ctx, filepath.Join(tmp, "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	cfgMgr := config.NewManager(config.Options{
		LocalPath: filepath.Join(tmp, "config.json"),
	})
	if _, err := cfgMgr.Load(ctx); err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	ret := retrieval.NewSQLiteRetriever(db)
	mgr := NewManager(tmp, db, ret, cfgMgr)
	comp := NewPromptComposer(mgr, cfgMgr)

	return &testEnv{
		dataDir:   tmp,
		db:        db,
		retriever: ret,
		cfgMgr:    cfgMgr,
		mgr:       mgr,
		composer:  comp,
	}
}

func TestFourLevelMemorySwitchesAndIncognito(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	wsEnabled := &sdk.Workspace{ID: "ws-on", Name: "Enabled", MemoryEnabled: true}
	wsDisabled := &sdk.Workspace{ID: "ws-off", Name: "Disabled", MemoryEnabled: false}

	// Baseline: all switches enabled.
	if !env.mgr.IsGlobalMemoryActive(false) {
		t.Fatalf("expected global memory active by default")
	}
	if !env.mgr.IsWorkspaceMemoryActive(wsEnabled, false) {
		t.Fatalf("expected workspace memory active for ws-on")
	}
	if env.mgr.IsWorkspaceMemoryActive(wsDisabled, false) {
		t.Fatalf("expected workspace memory inactive when ws.MemoryEnabled=false")
	}

	// Incognito overrides everything.
	if env.mgr.IsGlobalMemoryActive(true) || env.mgr.IsWorkspaceMemoryActive(wsEnabled, true) {
		t.Fatalf("incognito mode must disable both global and workspace memory")
	}

	// Switch 2: GlobalMemoryEnabled = false (workspace still active).
	if _, err := env.cfgMgr.Update(ctx, map[string]any{
		"runtime": map[string]any{"global_memory_enabled": false},
	}); err != nil {
		t.Fatalf("update global_memory_enabled: %v", err)
	}
	if env.mgr.IsGlobalMemoryActive(false) {
		t.Fatalf("expected global memory inactive after toggle")
	}
	if !env.mgr.IsWorkspaceMemoryActive(wsEnabled, false) {
		t.Fatalf("expected workspace memory to remain active")
	}

	// Switch 3: WorkspaceMemoryEnabled = false (re-enable global).
	if _, err := env.cfgMgr.Update(ctx, map[string]any{
		"runtime": map[string]any{
			"global_memory_enabled":    true,
			"workspace_memory_enabled": false,
		},
	}); err != nil {
		t.Fatalf("update workspace_memory_enabled: %v", err)
	}
	if !env.mgr.IsGlobalMemoryActive(false) {
		t.Fatalf("expected global memory active again")
	}
	if env.mgr.IsWorkspaceMemoryActive(wsEnabled, false) {
		t.Fatalf("expected workspace memory inactive when workspace_memory_enabled=false")
	}

	// Switch 1: Master MemoryEnabled = false disables everything.
	if _, err := env.cfgMgr.Update(ctx, map[string]any{
		"runtime": map[string]any{
			"memory_enabled":           false,
			"global_memory_enabled":    true,
			"workspace_memory_enabled": true,
		},
	}); err != nil {
		t.Fatalf("update memory_enabled: %v", err)
	}
	if env.mgr.IsGlobalMemoryActive(false) || env.mgr.IsWorkspaceMemoryActive(wsEnabled, false) {
		t.Fatalf("master memory_enabled=false must disable all scopes")
	}
}

func TestStorageModesAppDataVsWorkspaceDotOwlIsolation(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	repoA := filepath.Join(t.TempDir(), "repo-a")
	repoB := filepath.Join(t.TempDir(), "repo-b")
	if err := os.MkdirAll(repoA, 0o755); err != nil {
		t.Fatalf("mkdir repoA: %v", err)
	}
	if err := os.MkdirAll(repoB, 0o755); err != nil {
		t.Fatalf("mkdir repoB: %v", err)
	}

	wsAppData := &sdk.Workspace{
		ID:                "ws-appdata",
		Name:              "RepoA",
		MemoryEnabled:     true,
		MemoryStorageMode: sdk.MemoryStorageAppData,
		Paths:             []sdk.WorkspacePath{{Path: repoA}},
	}
	wsDotOwl := &sdk.Workspace{
		ID:                "ws-dotowl",
		Name:              "RepoB",
		MemoryEnabled:     true,
		MemoryStorageMode: sdk.MemoryStorageWorkspaceDotOwl,
		Paths:             []sdk.WorkspacePath{{Path: repoB}},
	}

	if err := env.mgr.SaveCoreMemory(ctx, ScopeWorkspace, wsAppData, "- RepoA uses app_data memory storage for alpha backend"); err != nil {
		t.Fatalf("SaveCoreMemory wsAppData: %v", err)
	}
	if err := env.mgr.SaveCoreMemory(ctx, ScopeWorkspace, wsDotOwl, "- RepoB uses workspace_dot_owl memory storage for beta frontend"); err != nil {
		t.Fatalf("SaveCoreMemory wsDotOwl: %v", err)
	}

	// Verify physical file locations.
	expectedAppDataPath := filepath.Join(env.dataDir, "memory", "workspaces", "ws-appdata", "MEMORY.md")
	if _, err := os.Stat(expectedAppDataPath); err != nil {
		t.Fatalf("expected app_data MEMORY.md at %q: %v", expectedAppDataPath, err)
	}
	if _, err := os.Stat(filepath.Join(repoA, ".owl", "MEMORY.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("app_data mode must NOT create .owl/MEMORY.md inside repoA")
	}

	expectedDotOwlPath := filepath.Join(repoB, ".owl", "MEMORY.md")
	if _, err := os.Stat(expectedDotOwlPath); err != nil {
		t.Fatalf("expected workspace_dot_owl MEMORY.md at %q: %v", expectedDotOwlPath, err)
	}

	// Verify retrieval isolation between wsAppData and wsDotOwl.
	hitsA, err := env.retriever.Search(ctx, sdk.SearchQuery{
		Query:       "memory storage",
		Scopes:      []string{ScopeWorkspace},
		WorkspaceID: wsAppData.ID,
	})
	if err != nil {
		t.Fatalf("search wsAppData: %v", err)
	}
	if len(hitsA) != 1 || !strings.Contains(hitsA[0].Chunk.Content, "alpha backend") {
		t.Fatalf("unexpected wsAppData hits: %+v", hitsA)
	}

	hitsB, err := env.retriever.Search(ctx, sdk.SearchQuery{
		Query:       "memory storage",
		Scopes:      []string{ScopeWorkspace},
		WorkspaceID: wsDotOwl.ID,
	})
	if err != nil {
		t.Fatalf("search wsDotOwl: %v", err)
	}
	if len(hitsB) != 1 || !strings.Contains(hitsB[0].Chunk.Content, "beta frontend") {
		t.Fatalf("unexpected wsDotOwl hits: %+v", hitsB)
	}
}

func TestStagingInboxProposeDedupeConflictAcceptRejectAndBudget(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	// Seed global MEMORY.md.
	if err := env.mgr.SaveCoreMemory(ctx, ScopeGlobal, nil, "- Backend service prefers PostgreSQL database"); err != nil {
		t.Fatalf("SaveCoreMemory: %v", err)
	}

	// 1. Exact duplicate (different spacing/case/bullet) must be skipped.
	dupCand, staged, err := env.mgr.ProposeCandidate(ctx, sdk.MemoryCandidate{
		Scope:           ScopeGlobal,
		TargetTier:      TierL1Core,
		ProposedContent: "  backend   service prefers postgresql database ",
	}, nil)
	if err != nil {
		t.Fatalf("ProposeCandidate duplicate: %v", err)
	}
	if dupCand != nil || staged {
		t.Fatalf("expected exact duplicate to be skipped, got cand=%+v staged=%v", dupCand, staged)
	}

	// 2. Conflicting preference must be staged with ConflictChunkID populated.
	conflictCand, staged, err := env.mgr.ProposeCandidate(ctx, sdk.MemoryCandidate{
		Scope:           ScopeGlobal,
		TargetTier:      TierL1Core,
		SourceSessionID: "sess-1",
		ProposedContent: "Backend service prefers SQLite database",
	}, nil)
	if err != nil {
		t.Fatalf("ProposeCandidate conflict: %v", err)
	}
	if !staged || conflictCand == nil || conflictCand.Status != CandidateStatusPending {
		t.Fatalf("expected staged pending candidate, got cand=%+v staged=%v", conflictCand, staged)
	}
	if conflictCand.ConflictChunkID == "" {
		t.Fatalf("expected ConflictChunkID to be populated for overlapping memory")
	}

	// 3. Re-proposing an already-pending candidate must be deduplicated.
	dupPending, staged, err := env.mgr.ProposeCandidate(ctx, sdk.MemoryCandidate{
		Scope:           ScopeGlobal,
		TargetTier:      TierL1Core,
		ProposedContent: "Backend service prefers SQLite database",
	}, nil)
	if err != nil {
		t.Fatalf("ProposeCandidate duplicate pending: %v", err)
	}
	if dupPending != nil || staged {
		t.Fatalf("expected duplicate pending candidate to be skipped")
	}

	// 4. Reject flow.
	rejectCand, staged, err := env.mgr.ProposeCandidate(ctx, sdk.MemoryCandidate{
		Scope:           ScopeGlobal,
		TargetTier:      TierL1Core,
		ProposedContent: "Temporary noisy chat note to reject",
	}, nil)
	if err != nil || !staged {
		t.Fatalf("ProposeCandidate reject target: staged=%v err=%v", staged, err)
	}
	if err := env.mgr.RejectCandidate(ctx, rejectCand.ID); err != nil {
		t.Fatalf("RejectCandidate: %v", err)
	}
	if err := env.mgr.RejectCandidate(ctx, rejectCand.ID); !errors.Is(err, ErrCandidateAlreadyResolved) {
		t.Fatalf("expected ErrCandidateAlreadyResolved on double reject, got %v", err)
	}

	pendingList, err := env.mgr.ListCandidates(ctx, CandidateStatusPending)
	if err != nil {
		t.Fatalf("ListCandidates pending: %v", err)
	}
	if len(pendingList) != 1 || pendingList[0].ID != conflictCand.ID {
		t.Fatalf("unexpected pending candidates: %+v", pendingList)
	}

	// 5. Hard token budget enforcement on AcceptCandidate.
	if _, err := env.cfgMgr.Update(ctx, map[string]any{
		"runtime": map[string]any{"memory_core_token_budget": 18},
	}); err != nil {
		t.Fatalf("update tight token budget: %v", err)
	}
	err = env.mgr.AcceptCandidate(ctx, conflictCand.ID, "", nil)
	if !errors.Is(err, ErrMemoryBudgetExceeded) {
		t.Fatalf("expected ErrMemoryBudgetExceeded, got %v", err)
	}
	// Verify MEMORY.md was NOT mutated and candidate remains pending.
	rawMem, err := env.mgr.ReadCoreMemory(ScopeGlobal, nil)
	if err != nil {
		t.Fatalf("ReadCoreMemory: %v", err)
	}
	if strings.Contains(rawMem, "SQLite") {
		t.Fatalf("MEMORY.md must remain untouched when budget exceeded: %q", rawMem)
	}

	// 6. Raise budget and accept with edited content -> writes file, re-indexes, marks accepted.
	if _, err := env.cfgMgr.Update(ctx, map[string]any{
		"runtime": map[string]any{"memory_core_token_budget": 2000},
	}); err != nil {
		t.Fatalf("restore token budget: %v", err)
	}
	if err := env.mgr.AcceptCandidate(ctx, conflictCand.ID, "Backend migrated to pure-Go SQLite database", nil); err != nil {
		t.Fatalf("AcceptCandidate: %v", err)
	}
	updatedMem, err := env.mgr.ReadCoreMemory(ScopeGlobal, nil)
	if err != nil {
		t.Fatalf("ReadCoreMemory after accept: %v", err)
	}
	if !strings.Contains(updatedMem, "pure-Go SQLite database") {
		t.Fatalf("expected accepted edited content in MEMORY.md, got %q", updatedMem)
	}
	// Auto-reindexed search must find the newly accepted entry immediately.
	hits, err := env.retriever.Search(ctx, sdk.SearchQuery{
		Query:  "pure-Go SQLite",
		Scopes: []string{ScopeGlobal},
		Tiers:  []string{TierL1Core},
	})
	if err != nil || len(hits) == 0 {
		t.Fatalf("expected auto-reindexed hit for accepted memory, hits=%+v err=%v", hits, err)
	}

	// 7. L2_daily with MemoryRequireApproval=false appends directly to today's daily note.
	if _, err := env.cfgMgr.Update(ctx, map[string]any{
		"runtime": map[string]any{"memory_require_approval": false},
	}); err != nil {
		t.Fatalf("disable memory_require_approval: %v", err)
	}
	fixedNow := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	env.mgr.SetClock(func() time.Time { return fixedNow })

	dailyRes, staged, err := env.mgr.ProposeCandidate(ctx, sdk.MemoryCandidate{
		Scope:           ScopeGlobal,
		TargetTier:      TierL2Daily,
		ProposedContent: "Investigated FTS5 Chinese bigram ranking behavior",
	}, nil)
	if err != nil {
		t.Fatalf("ProposeCandidate direct L2_daily: %v", err)
	}
	if staged || dailyRes == nil || dailyRes.Status != CandidateStatusAccepted {
		t.Fatalf("expected direct daily save (staged=false, accepted), got res=%+v staged=%v", dailyRes, staged)
	}
	noteContent, err := env.mgr.ReadDailyNote(ScopeGlobal, nil, fixedNow)
	if err != nil {
		t.Fatalf("ReadDailyNote: %v", err)
	}
	if !strings.Contains(noteContent, "FTS5 Chinese bigram") {
		t.Fatalf("expected daily note to contain entry, got %q", noteContent)
	}
}

func TestArchiveExpiredDailyNotes(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	env.mgr.SetClock(func() time.Time { return now })
	env.retriever.SetClock(func() time.Time { return now })

	expiredDate := now.AddDate(0, 0, -45) // > 30 days
	recentDate := now.AddDate(0, 0, -3)   // <= 30 days

	if err := env.mgr.AppendDailyNote(ctx, ScopeGlobal, nil, expiredDate, "远古架构会议纪要 alpha-token"); err != nil {
		t.Fatalf("AppendDailyNote expired: %v", err)
	}
	if err := env.mgr.AppendDailyNote(ctx, ScopeGlobal, nil, recentDate, "近期架构会议纪要 alpha-token"); err != nil {
		t.Fatalf("AppendDailyNote recent: %v", err)
	}

	archivedPaths, err := env.mgr.ArchiveExpiredDailyNotes(ctx, ScopeGlobal, nil, now)
	if err != nil {
		t.Fatalf("ArchiveExpiredDailyNotes: %v", err)
	}
	if len(archivedPaths) != 1 {
		t.Fatalf("expected 1 archived file, got %v", archivedPaths)
	}
	if !strings.Contains(archivedPaths[0], filepath.Join("daily", "archive", expiredDate.Format(dailyDateLayout)+".md")) {
		t.Fatalf("unexpected archived path: %q", archivedPaths[0])
	}
	if _, err := os.Stat(archivedPaths[0]); err != nil {
		t.Fatalf("archived file missing on disk: %v", err)
	}

	// Default search excludes archived chunks.
	activeHits, err := env.retriever.Search(ctx, sdk.SearchQuery{
		Query:  "架构会议纪要",
		Scopes: []string{ScopeGlobal},
	})
	if err != nil {
		t.Fatalf("Search active: %v", err)
	}
	if len(activeHits) != 1 || !strings.Contains(activeHits[0].Chunk.Content, "近期架构会议纪要") {
		t.Fatalf("expected only recent daily note in active search, got %+v", activeHits)
	}

	// IncludeArchived surfaces both notes.
	allHits, err := env.retriever.Search(ctx, sdk.SearchQuery{
		Query:           "架构会议纪要",
		Scopes:          []string{ScopeGlobal},
		IncludeArchived: true,
	})
	if err != nil {
		t.Fatalf("Search IncludeArchived: %v", err)
	}
	if len(allHits) != 2 {
		t.Fatalf("expected 2 hits with IncludeArchived=true, got %d", len(allHits))
	}
}

func TestPromptComposerHotReloadLayersTruncationAndIsolation(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	// Setup global L0 AGENTS.md and L1 MEMORY.md.
	if err := env.mgr.SaveGlobalAgents("Always reply concisely in Chinese."); err != nil {
		t.Fatalf("SaveGlobalAgents: %v", err)
	}
	if err := env.mgr.SaveCoreMemory(ctx, ScopeGlobal, nil, "- Global pref: prefer table-driven Go tests"); err != nil {
		t.Fatalf("SaveCoreMemory global: %v", err)
	}
	if _, err := env.cfgMgr.Update(ctx, map[string]any{
		"runtime": map[string]any{"custom_system_prompt": "Follow RFC style error messages."},
	}); err != nil {
		t.Fatalf("update custom_system_prompt: %v", err)
	}

	// Setup multi-root workspace:
	// root1 has AGENTS.md (>16KB to test truncation) + CLAUDE.md (must be ignored because AGENTS.md exists) + .owl/rules/01.md
	// root2 has only CLAUDE.md (fallback must be loaded)
	root1 := filepath.Join(t.TempDir(), "root1")
	root2 := filepath.Join(t.TempDir(), "root2")
	if err := os.MkdirAll(filepath.Join(root1, ".owl", "rules"), 0o755); err != nil {
		t.Fatalf("mkdir root1 rules: %v", err)
	}
	if err := os.MkdirAll(root2, 0o755); err != nil {
		t.Fatalf("mkdir root2: %v", err)
	}

	largeAgents := "ROOT1_AGENTS_START\n" + strings.Repeat("A", MaxProjectInstructionBytes+500)
	if err := os.WriteFile(filepath.Join(root1, "AGENTS.md"), []byte(largeAgents), 0o644); err != nil {
		t.Fatalf("write root1 AGENTS.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root1, "CLAUDE.md"), []byte("ROOT1_CLAUDE_SHOULD_NOT_LOAD"), 0o644); err != nil {
		t.Fatalf("write root1 CLAUDE.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root1, ".owl", "rules", "01-security.md"), []byte("RULE_NO_SECRETS_IN_LOGS"), 0o644); err != nil {
		t.Fatalf("write rule: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root2, "CLAUDE.md"), []byte("ROOT2_CLAUDE_FALLBACK_ACTIVE"), 0o644); err != nil {
		t.Fatalf("write root2 CLAUDE.md: %v", err)
	}

	ws := &sdk.Workspace{
		ID:                "ws-compose",
		Name:              "ComposeWS",
		MemoryEnabled:     true,
		MemoryStorageMode: sdk.MemoryStorageAppData,
		Paths: []sdk.WorkspacePath{
			{Path: root1},
			{Path: root1}, // duplicate root must be deduplicated
			{Path: root2},
		},
	}
	if err := env.mgr.SaveCoreMemory(ctx, ScopeWorkspace, ws, "- Workspace pref: Owl uses pure-Go modernc sqlite"); err != nil {
		t.Fatalf("SaveCoreMemory workspace: %v", err)
	}

	// 1. Task mode compose: P0 + P1 + P2 (deduped + truncated + fallback + rules) + P3 + P4.
	composed, err := env.composer.Compose(ctx, ComposeInput{
		Mode:           sdk.SessionModeTask,
		Workspace:      ws,
		Incognito:      false,
		SkillSummaries: []string{"- pdf-reader: Extract text from local PDF files"},
	})
	if err != nil {
		t.Fatalf("Compose task: %v", err)
	}
	if !strings.Contains(composed.FullPrompt, "Always reply concisely in Chinese.") {
		t.Fatalf("missing P1 global AGENTS.md")
	}
	if !strings.Contains(composed.FullPrompt, "Follow RFC style error messages.") {
		t.Fatalf("missing P1 CustomSystemPrompt")
	}
	if !strings.Contains(composed.FullPrompt, "ROOT1_AGENTS_START") {
		t.Fatalf("missing P2 root1 AGENTS.md")
	}
	if strings.Contains(composed.FullPrompt, "ROOT1_CLAUDE_SHOULD_NOT_LOAD") {
		t.Fatalf("root1 CLAUDE.md must not load when AGENTS.md exists")
	}
	if !strings.Contains(composed.FullPrompt, "RULE_NO_SECRETS_IN_LOGS") {
		t.Fatalf("missing P2 .owl/rules/01-security.md")
	}
	if !strings.Contains(composed.FullPrompt, "ROOT2_CLAUDE_FALLBACK_ACTIVE") {
		t.Fatalf("missing P2 root2 CLAUDE.md fallback")
	}
	if !strings.Contains(composed.FullPrompt, "table-driven Go tests") || !strings.Contains(composed.FullPrompt, "modernc sqlite") {
		t.Fatalf("missing P3 global or workspace core memory")
	}
	if !strings.Contains(composed.FullPrompt, "pdf-reader") {
		t.Fatalf("missing P4 skill summaries")
	}

	// Verify root1 AGENTS.md was deduplicated (appears once) and marked Truncated=true.
	p2Root1Count := 0
	for _, s := range composed.Sections {
		if s.Layer == "P2" && strings.HasSuffix(s.Source, filepath.Join("root1", "AGENTS.md")) {
			p2Root1Count++
			if !s.Truncated {
				t.Fatalf("expected root1 AGENTS.md (>16KB) to be marked Truncated=true")
			}
			if !strings.Contains(s.Content, "Truncated:") {
				t.Fatalf("expected explicit truncation notice in content")
			}
		}
	}
	if p2Root1Count != 1 {
		t.Fatalf("expected root1 AGENTS.md exactly once after dedupe, got %d", p2Root1Count)
	}

	// 2. Chat mode must exclude P2 workspace instructions AND workspace MEMORY.md.
	chatPrompt, err := env.composer.Compose(ctx, ComposeInput{
		Mode:      sdk.SessionModeChat,
		Workspace: ws,
	})
	if err != nil {
		t.Fatalf("Compose chat: %v", err)
	}
	if strings.Contains(chatPrompt.FullPrompt, "ROOT1_AGENTS_START") ||
		strings.Contains(chatPrompt.FullPrompt, "ROOT2_CLAUDE_FALLBACK_ACTIVE") ||
		strings.Contains(chatPrompt.FullPrompt, "modernc sqlite") {
		t.Fatalf("Chat mode must not leak P2 workspace instructions or workspace MEMORY.md")
	}
	if !strings.Contains(chatPrompt.FullPrompt, "table-driven Go tests") {
		t.Fatalf("Chat mode should still include global MEMORY.md when enabled")
	}

	// 3. Incognito mode must omit ALL P3 memory while preserving P0/P1/P2.
	incogPrompt, err := env.composer.Compose(ctx, ComposeInput{
		Mode:      sdk.SessionModeTask,
		Workspace: ws,
		Incognito: true,
	})
	if err != nil {
		t.Fatalf("Compose incognito: %v", err)
	}
	for _, s := range incogPrompt.Sections {
		if s.Layer == "P3" {
			t.Fatalf("incognito mode must inject zero P3 memory sections, got %+v", s)
		}
	}
	if !strings.Contains(incogPrompt.FullPrompt, "Always reply concisely in Chinese.") {
		t.Fatalf("incognito mode should retain P1 AGENTS.md")
	}

	// 4. Real-time hot reload: edit AGENTS.md & toggle GlobalMemoryEnabled=false without recreating composer.
	if err := env.mgr.SaveGlobalAgents("HOT_RELOADED_GLOBAL_RULE_V2"); err != nil {
		t.Fatalf("hot edit global AGENTS.md: %v", err)
	}
	if _, err := env.cfgMgr.Update(ctx, map[string]any{
		"runtime": map[string]any{"global_memory_enabled": false},
	}); err != nil {
		t.Fatalf("disable global_memory_enabled: %v", err)
	}
	hotPrompt, err := env.composer.Compose(ctx, ComposeInput{
		Mode:      sdk.SessionModeTask,
		Workspace: ws,
	})
	if err != nil {
		t.Fatalf("Compose after hot reload: %v", err)
	}
	if !strings.Contains(hotPrompt.FullPrompt, "HOT_RELOADED_GLOBAL_RULE_V2") {
		t.Fatalf("expected hot-reloaded AGENTS.md immediately")
	}
	if strings.Contains(hotPrompt.FullPrompt, "table-driven Go tests") {
		t.Fatalf("expected global MEMORY.md excluded immediately after live toggle")
	}
	if !strings.Contains(hotPrompt.FullPrompt, "modernc sqlite") {
		t.Fatalf("expected workspace MEMORY.md still active")
	}

	// 5. P3 strict token budget cap.
	if _, err := env.cfgMgr.Update(ctx, map[string]any{
		"runtime": map[string]any{
			"global_memory_enabled":    true,
			"memory_core_token_budget": 35,
		},
	}); err != nil {
		t.Fatalf("set tight P3 budget: %v", err)
	}
	if err := env.mgr.SaveCoreMemory(ctx, ScopeGlobal, nil, strings.Repeat("Global long memory detail sentence. ", 20)); err != nil {
		t.Fatalf("SaveCoreMemory long global: %v", err)
	}
	cappedPrompt, err := env.composer.Compose(ctx, ComposeInput{
		Mode:      sdk.SessionModeTask,
		Workspace: ws,
	})
	if err != nil {
		t.Fatalf("Compose capped P3: %v", err)
	}
	p3Tokens := 0
	p3Truncated := false
	for _, s := range cappedPrompt.Sections {
		if s.Layer == "P3" {
			p3Tokens += s.Tokens
			if s.Truncated {
				p3Truncated = true
			}
		}
	}
	if p3Tokens > 35 {
		t.Fatalf("P3 tokens (%d) exceeded strict MemoryCoreTokenBudget (35)", p3Tokens)
	}
	if !p3Truncated {
		t.Fatalf("expected P3 section to be marked Truncated=true under tight budget")
	}
}

func TestMemoryToolsSearchAndPropose(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	searchTool := NewSearchTool(env.mgr)
	proposeTool := NewProposeTool(env.mgr)

	// Verify Tool metadata & risk classification.
	for _, tool := range []sdk.Tool{searchTool, proposeTool} {
		if !tool.AllowedInChat() {
			t.Fatalf("%s must be AllowedInChat", tool.Schema().Name)
		}
		risk, _, err := tool.EvaluateRisk(ctx, sdk.ToolExecContext{}, nil)
		if err != nil || risk != sdk.RiskL1Auto {
			t.Fatalf("%s expected RiskL1Auto, got %q err=%v", tool.Schema().Name, risk, err)
		}
	}

	wsA := &sdk.Workspace{ID: "ws-A", Name: "Alpha", MemoryEnabled: true}
	wsB := &sdk.Workspace{ID: "ws-B", Name: "Beta", MemoryEnabled: true}

	if err := env.mgr.SaveCoreMemory(ctx, ScopeGlobal, nil, "- Global convention: use golangci-lint for code style"); err != nil {
		t.Fatalf("save global: %v", err)
	}
	if err := env.mgr.SaveCoreMemory(ctx, ScopeWorkspace, wsA, "- Alpha convention: code style enforces 100 char limit"); err != nil {
		t.Fatalf("save wsA: %v", err)
	}
	if err := env.mgr.SaveCoreMemory(ctx, ScopeWorkspace, wsB, "- Beta secret: code style uses custom formatter"); err != nil {
		t.Fatalf("save wsB: %v", err)
	}

	// 1. memory_search in Task mode returns global + wsA, never wsB.
	res, err := searchTool.Execute(ctx, sdk.ToolExecContext{
		SessionID: "s1",
		Mode:      sdk.SessionModeTask,
		Workspace: wsA,
	}, json.RawMessage(`{"query":"code style"}`))
	if err != nil || res.IsError {
		t.Fatalf("memory_search Task failed: res=%+v err=%v", res, err)
	}
	if !strings.Contains(res.Content, "golangci-lint") || !strings.Contains(res.Content, "Alpha convention") {
		t.Fatalf("expected global + wsA hits, got %s", res.Content)
	}
	if strings.Contains(res.Content, "Beta secret") {
		t.Fatalf("wsB memory leaked into wsA search: %s", res.Content)
	}

	// 2. memory_search in Incognito returns 0 results & disabled status.
	incogRes, err := searchTool.Execute(ctx, sdk.ToolExecContext{
		SessionID: "s1",
		Mode:      sdk.SessionModeTask,
		Workspace: wsA,
		Incognito: true,
	}, json.RawMessage(`{"query":"code style"}`))
	if err != nil || incogRes.IsError {
		t.Fatalf("memory_search incognito failed: %+v %v", incogRes, err)
	}
	if strings.Contains(incogRes.Content, "golangci-lint") || !strings.Contains(incogRes.Content, `"count":0`) {
		t.Fatalf("expected disabled/0 results in incognito, got %s", incogRes.Content)
	}

	// 3. memory_propose in Incognito skips writing completely.
	incogProp, err := proposeTool.Execute(ctx, sdk.ToolExecContext{
		SessionID: "s1",
		Mode:      sdk.SessionModeChat,
		Incognito: true,
	}, json.RawMessage(`{"content":"Should not be saved in incognito","scope":"global"}`))
	if err != nil || incogProp.IsError {
		t.Fatalf("memory_propose incognito failed: %+v %v", incogProp, err)
	}
	if !strings.Contains(incogProp.Content, `"status":"skipped"`) {
		t.Fatalf("expected skipped status in incognito, got %s", incogProp.Content)
	}

	// 4. memory_propose in Chat mode for global scope stages a pending candidate.
	propRes, err := proposeTool.Execute(ctx, sdk.ToolExecContext{
		SessionID: "s-chat",
		Mode:      sdk.SessionModeChat,
	}, json.RawMessage(`{"content":"Prefer concise bullet summaries","scope":"global","target_tier":"L1_core"}`))
	if err != nil || propRes.IsError {
		t.Fatalf("memory_propose global failed: %+v %v", propRes, err)
	}
	if !strings.Contains(propRes.Content, `"status":"pending_approval"`) {
		t.Fatalf("expected pending_approval status, got %s", propRes.Content)
	}

	// 5. memory_propose in Chat mode for workspace scope returns tool error.
	badWsProp, err := proposeTool.Execute(ctx, sdk.ToolExecContext{
		SessionID: "s-chat",
		Mode:      sdk.SessionModeChat,
	}, json.RawMessage(`{"content":"Project specific note","scope":"workspace"}`))
	if err != nil || !badWsProp.IsError {
		t.Fatalf("expected IsError=true when proposing workspace memory in Chat mode, got %+v err=%v", badWsProp, err)
	}

	// 6. Live switch disabling WorkspaceMemoryEnabled blocks workspace tool search & propose.
	if _, err := env.cfgMgr.Update(ctx, map[string]any{
		"runtime": map[string]any{"workspace_memory_enabled": false},
	}); err != nil {
		t.Fatalf("disable workspace_memory_enabled: %v", err)
	}
	wsOffSearch, err := searchTool.Execute(ctx, sdk.ToolExecContext{
		SessionID: "s2",
		Mode:      sdk.SessionModeTask,
		Workspace: wsA,
	}, json.RawMessage(`{"query":"code style","scope":"workspace"}`))
	if err != nil || wsOffSearch.IsError || !strings.Contains(wsOffSearch.Content, `"status":"disabled"`) {
		t.Fatalf("expected disabled status when workspace memory switch is off, got %+v err=%v", wsOffSearch, err)
	}
	wsOffProp, err := proposeTool.Execute(ctx, sdk.ToolExecContext{
		SessionID: "s2",
		Mode:      sdk.SessionModeTask,
		Workspace: wsA,
	}, json.RawMessage(`{"content":"Disabled workspace note","scope":"workspace"}`))
	if err != nil || wsOffProp.IsError || !strings.Contains(wsOffProp.Content, `"status":"skipped"`) {
		t.Fatalf("expected skipped status when workspace memory switch is off, got %+v err=%v", wsOffProp, err)
	}
}

func TestPromptComposerDynamicModeAndTools(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	// Direct Chat mode: must explicitly state NO workspace bound, disallow worker subagents,
	// and list only active chat tools.
	chatRes, err := env.composer.Compose(ctx, ComposeInput{
		Mode: sdk.SessionModeChat,
		ActiveTools: []sdk.ToolMetadata{
			{Name: "memory_search", Category: "builtin", Description: "Search long-term memory."},
			{Name: "spawn_subagent", Category: "subagent", Description: "Spawn isolated subagents."},
		},
	})
	if err != nil {
		t.Fatalf("Compose chat: %v", err)
	}
	if !strings.Contains(chatRes.FullPrompt, "Direct Chat (NO local project workspace bound)") {
		t.Fatalf("expected Direct Chat mode notice in system prompt, got:\n%s", chatRes.FullPrompt)
	}
	if !strings.Contains(chatRes.FullPrompt, `NEVER request role="worker"`) {
		t.Fatalf("expected explicit prohibition of worker subagents in chat mode")
	}
	if !strings.Contains(chatRes.FullPrompt, "- spawn_subagent (subagent):") || !strings.Contains(chatRes.FullPrompt, "- memory_search (builtin):") {
		t.Fatalf("expected dynamic active tools catalog in prompt")
	}

	// Project Task mode: must inject workspace name, mounted paths with RW/RO, approval policy, and active tools.
	ws := &sdk.Workspace{
		ID:          "ws-owl",
		Name:        "Owl",
		Description: "Desktop AI Agent",
		Paths: []sdk.WorkspacePath{
			{Path: "/tmp/owl-repo", Readonly: false},
			{Path: "/tmp/owl-docs", Readonly: true},
		},
	}
	taskRes, err := env.composer.Compose(ctx, ComposeInput{
		Mode:           sdk.SessionModeTask,
		Workspace:      ws,
		ApprovalPolicy: sdk.SessionApprovalSmart,
		ActiveTools: []sdk.ToolMetadata{
			{Name: "fs_read", Category: "builtin", Description: "Read local files."},
			{Name: "shell_exec", Category: "builtin", Description: "Run shell commands."},
			{Name: "mcp__github__list_prs", Category: "mcp", SourceName: "GitHub", Description: "List pull requests."},
		},
	})
	if err != nil {
		t.Fatalf("Compose task: %v", err)
	}
	for _, want := range []string{
		"Session Mode: Project Task",
		"Bound Workspace: Owl — Desktop AI Agent",
		"/tmp/owl-repo [read-write]",
		"/tmp/owl-docs [read-only]",
		`Both "research" (read-only) and "worker" (workspace tools)`,
		"Execution Approval Policy: smart",
		"- mcp__github__list_prs (mcp:GitHub): List pull requests.",
	} {
		if !strings.Contains(taskRes.FullPrompt, want) {
			t.Fatalf("expected task prompt to contain %q, got:\n%s", want, taskRes.FullPrompt)
		}
	}
}
