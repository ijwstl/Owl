package retrieval

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

func openTestDB(t *testing.T) *storage.DB {
	t.Helper()
	db, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestTokenizeForFTSAndBuildFTSQuery(t *testing.T) {
	got := TokenizeForFTS("飞书审批")
	want := "飞书 书审 审批 飞 书 审 批"
	if got != want {
		t.Fatalf("TokenizeForFTS(飞书审批) = %q, want %q", got, want)
	}

	mixed := TokenizeForFTS("使用SQLite的FTS5引擎 v2.1")
	wantMixed := "使用 使 用 sqlite 的 fts5 引擎 引 擎 v2 1"
	if mixed != wantMixed {
		t.Fatalf("TokenizeForFTS(mixed) = %q, want %q", mixed, wantMixed)
	}

	// Query builder uses bigrams for multi-char Han runs and single char for length-1 Han runs.
	if q := BuildFTSQuery("飞书审批"); q != `"飞书" OR "书审" OR "审批"` {
		t.Fatalf("BuildFTSQuery(飞书审批) = %q", q)
	}
	if q := BuildFTSQuery("中"); q != `"中"` {
		t.Fatalf("BuildFTSQuery(中) = %q", q)
	}

	// Punctuation and FTS5 reserved operators must be safely neutralized.
	special := BuildFTSQuery(`foo-bar: (test) "quoted" NOT AND OR NEAR*`)
	wantSpecial := `"foo" OR "bar" OR "test" OR "quoted" OR "not" OR "and" OR "or" OR "near"`
	if special != wantSpecial {
		t.Fatalf("BuildFTSQuery(special) = %q, want %q", special, wantSpecial)
	}

	if empty := BuildFTSQuery(`---***::: "" ()`); empty != "" {
		t.Fatalf("expected empty FTS query for punctuation-only input, got %q", empty)
	}
}

func TestVectorEncodingAndCosineSimilarity(t *testing.T) {
	orig := []float32{0.5, -1.25, 3.75, 0.0}
	blob := EncodeVector(orig)
	if len(blob) != len(orig)*4 {
		t.Fatalf("expected %d bytes, got %d", len(orig)*4, len(blob))
	}
	decoded := DecodeVector(blob)
	if len(decoded) != len(orig) {
		t.Fatalf("decoded len mismatch: got %d, want %d", len(decoded), len(orig))
	}
	for i := range orig {
		if decoded[i] != orig[i] {
			t.Fatalf("decoded[%d] = %v, want %v", i, decoded[i], orig[i])
		}
	}

	if DecodeVector([]byte{1, 2, 3}) != nil {
		t.Fatalf("expected nil for misaligned byte slice")
	}
	if EncodeVector(nil) != nil {
		t.Fatalf("expected nil for empty vector")
	}

	if sim := CosineSimilarity([]float32{1, 0}, []float32{1, 0}); math.Abs(sim-1.0) > 1e-6 {
		t.Fatalf("expected cosine=1.0, got %v", sim)
	}
	if sim := CosineSimilarity([]float32{1, 0}, []float32{0, 1}); math.Abs(sim) > 1e-6 {
		t.Fatalf("expected cosine=0.0, got %v", sim)
	}
	if sim := CosineSimilarity([]float32{1, 0}, []float32{-1, 0}); math.Abs(sim+1.0) > 1e-6 {
		t.Fatalf("expected cosine=-1.0, got %v", sim)
	}
	if sim := CosineSimilarity([]float32{0, 0}, []float32{1, 0}); sim != 0 {
		t.Fatalf("expected cosine=0 for zero vector, got %v", sim)
	}
	if sim := CosineSimilarity([]float32{1, 2}, []float32{1}); sim != 0 {
		t.Fatalf("expected cosine=0 for mismatched dimensions, got %v", sim)
	}
}

func TestSQLiteRetrieverBM25ChineseEnglishAndSpecialChars(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	r := NewSQLiteRetriever(db)

	chunks := []sdk.MemoryChunk{
		{
			ID:      "c1",
			Scope:   "global",
			Tier:    "L1_core",
			Content: "飞书审批卡片支持跨端原子防重校验",
		},
		{
			ID:      "c2",
			Scope:   "global",
			Tier:    "L2_daily",
			Content: "Pure Go SQLite FTS5 retrieval engine with unicode61 tokenizer",
		},
		{
			ID:      "c3",
			Scope:   "global",
			Tier:    "L2_daily",
			Content: `Handling foo-bar: (test) "quoted" punctuation safely in Owl`,
		},
	}
	for _, ch := range chunks {
		if err := r.Index(ctx, ch); err != nil {
			t.Fatalf("Index(%s) failed: %v", ch.ID, err)
		}
	}

	// Chinese substring match via bigrams.
	hits, err := r.Search(ctx, sdk.SearchQuery{Query: "审批卡片", Scopes: []string{"global"}})
	if err != nil {
		t.Fatalf("Search Chinese failed: %v", err)
	}
	if len(hits) != 1 || hits[0].Chunk.ID != "c1" || hits[0].Mode != "bm25" {
		t.Fatalf("unexpected Chinese search hits: %+v", hits)
	}

	// Single Chinese character match via unigram expansion.
	hits, err = r.Search(ctx, sdk.SearchQuery{Query: "飞", Scopes: []string{"global"}})
	if err != nil {
		t.Fatalf("Search single CJK char failed: %v", err)
	}
	if len(hits) != 1 || hits[0].Chunk.ID != "c1" {
		t.Fatalf("expected c1 for single-char query, got %+v", hits)
	}

	// English case-insensitive BM25 search.
	hits, err = r.Search(ctx, sdk.SearchQuery{Query: "SQLITE fts5", Scopes: []string{"global"}})
	if err != nil {
		t.Fatalf("Search English failed: %v", err)
	}
	if len(hits) != 1 || hits[0].Chunk.ID != "c2" {
		t.Fatalf("expected c2 for English query, got %+v", hits)
	}

	// Special-character query must NEVER cause SQLite FTS5 syntax error.
	hits, err = r.Search(ctx, sdk.SearchQuery{Query: `foo-bar: (test) "quoted"`, Scopes: []string{"global"}})
	if err != nil {
		t.Fatalf("Search special chars failed: %v", err)
	}
	if len(hits) == 0 || hits[0].Chunk.ID != "c3" {
		t.Fatalf("expected c3 for special-char query, got %+v", hits)
	}

	// Punctuation-only query returns empty without error.
	hits, err = r.Search(ctx, sdk.SearchQuery{Query: `---***:::""`, Scopes: []string{"global"}})
	if err != nil {
		t.Fatalf("Search punctuation-only failed: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("expected 0 hits for punctuation-only query, got %d", len(hits))
	}
}

func TestSQLiteRetrieverScopeWorkspaceIsolationAndArchived(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	r := NewSQLiteRetriever(db)

	entries := []sdk.MemoryChunk{
		{ID: "g1", Scope: "global", Tier: "L1_core", FilePath: "/mem/global/MEMORY.md", Content: "deployment pipeline uses golang"},
		{ID: "a1", Scope: "workspace", WorkspaceID: "ws-A", Tier: "L1_core", FilePath: "/mem/ws-A/MEMORY.md", Content: "deployment pipeline for alpha service"},
		{ID: "b1", Scope: "workspace", WorkspaceID: "ws-B", Tier: "L1_core", FilePath: "/mem/ws-B/MEMORY.md", Content: "deployment pipeline for beta secret service"},
		{ID: "old1", Scope: "global", Tier: "L2_daily", FilePath: "/mem/global/daily/2025-01-01.md", Content: "deployment pipeline legacy note"},
	}
	for _, e := range entries {
		if err := r.Index(ctx, e); err != nil {
			t.Fatalf("Index(%s): %v", e.ID, err)
		}
	}

	// Mark old1 as archived.
	if err := r.MarkFileArchived(ctx, "/mem/global/daily/2025-01-01.md", true); err != nil {
		t.Fatalf("MarkFileArchived: %v", err)
	}

	// Global + Workspace A query must return g1 and a1, NEVER b1 or archived old1.
	hits, err := r.Search(ctx, sdk.SearchQuery{
		Query:       "deployment pipeline",
		Scopes:      []string{"global", "workspace"},
		WorkspaceID: "ws-A",
	})
	if err != nil {
		t.Fatalf("Search ws-A: %v", err)
	}
	ids := map[string]bool{}
	for _, h := range hits {
		ids[h.Chunk.ID] = true
	}
	if !ids["g1"] || !ids["a1"] || ids["b1"] || ids["old1"] {
		t.Fatalf("unexpected isolation result for ws-A: %+v", ids)
	}

	// Chat-style search (empty WorkspaceID) must ONLY return global active chunks.
	hits, err = r.Search(ctx, sdk.SearchQuery{Query: "deployment pipeline"})
	if err != nil {
		t.Fatalf("Search empty WorkspaceID: %v", err)
	}
	if len(hits) != 1 || hits[0].Chunk.ID != "g1" {
		t.Fatalf("expected only g1 when WorkspaceID is empty, got %+v", hits)
	}

	// Workspace-only search for ws-B must only return b1.
	hits, err = r.Search(ctx, sdk.SearchQuery{
		Query:       "deployment pipeline",
		Scopes:      []string{"workspace"},
		WorkspaceID: "ws-B",
	})
	if err != nil {
		t.Fatalf("Search ws-B only: %v", err)
	}
	if len(hits) != 1 || hits[0].Chunk.ID != "b1" {
		t.Fatalf("expected only b1 for ws-B scope, got %+v", hits)
	}

	// IncludeArchived: true must surface old1.
	hits, err = r.Search(ctx, sdk.SearchQuery{
		Query:           "deployment pipeline",
		Scopes:          []string{"global"},
		IncludeArchived: true,
	})
	if err != nil {
		t.Fatalf("Search include archived: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("expected 2 global chunks with IncludeArchived=true, got %d", len(hits))
	}

	// DeleteByFile removes file chunks from FTS5 index cleanly.
	if err := r.DeleteByFile(ctx, "/mem/ws-A/MEMORY.md"); err != nil {
		t.Fatalf("DeleteByFile: %v", err)
	}
	hits, err = r.Search(ctx, sdk.SearchQuery{
		Query:       "alpha service",
		Scopes:      []string{"workspace"},
		WorkspaceID: "ws-A",
	})
	if err != nil {
		t.Fatalf("Search after delete: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("expected 0 hits after DeleteByFile, got %d", len(hits))
	}
}

func TestSQLiteRetrieverL2TimeDecay(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	r := NewSQLiteRetriever(db)

	fixedNow := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	r.SetClock(func() time.Time { return fixedNow })

	// Two identical L2_daily chunks, 28 days apart (decay(0)=1.0, decay(28)=1/3).
	recentTs := fixedNow.UnixMilli()
	oldTs := fixedNow.AddDate(0, 0, -28).UnixMilli()

	if err := r.Index(ctx, sdk.MemoryChunk{
		ID:        "daily-old",
		Scope:     "global",
		Tier:      "L2_daily",
		Content:   "数据库迁移演练记录与回滚检查清单",
		CreatedAt: oldTs,
		UpdatedAt: oldTs,
	}); err != nil {
		t.Fatalf("index daily-old: %v", err)
	}
	if err := r.Index(ctx, sdk.MemoryChunk{
		ID:        "daily-new",
		Scope:     "global",
		Tier:      "L2_daily",
		Content:   "数据库迁移演练记录与回滚检查清单",
		CreatedAt: recentTs,
		UpdatedAt: recentTs,
	}); err != nil {
		t.Fatalf("index daily-new: %v", err)
	}

	hits, err := r.Search(ctx, sdk.SearchQuery{
		Query:  "数据库迁移",
		Scopes: []string{"global"},
		Tiers:  []string{"L2_daily"},
	})
	if err != nil {
		t.Fatalf("Search L2_daily: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("expected 2 hits, got %d", len(hits))
	}
	if hits[0].Chunk.ID != "daily-new" || hits[1].Chunk.ID != "daily-old" {
		t.Fatalf("expected daily-new to outrank daily-old, got %s then %s", hits[0].Chunk.ID, hits[1].Chunk.ID)
	}
	ratio := hits[0].Score / hits[1].Score
	if math.Abs(ratio-3.0) > 0.05 {
		t.Fatalf("expected ~3.0x score ratio for 28-day half-life decay, got %.3f (new=%v old=%v)", ratio, hits[0].Score, hits[1].Score)
	}

	// Verify L1_core chunks are NOT decayed by age.
	if err := r.Index(ctx, sdk.MemoryChunk{
		ID:        "core-old",
		Scope:     "global",
		Tier:      "L1_core",
		Content:   "核心架构规范始终使用纯Go编译",
		CreatedAt: oldTs,
		UpdatedAt: oldTs,
	}); err != nil {
		t.Fatalf("index core-old: %v", err)
	}
	if err := r.Index(ctx, sdk.MemoryChunk{
		ID:        "core-new",
		Scope:     "global",
		Tier:      "L1_core",
		Content:   "核心架构规范始终使用纯Go编译",
		CreatedAt: recentTs,
		UpdatedAt: recentTs,
	}); err != nil {
		t.Fatalf("index core-new: %v", err)
	}
	coreHits, err := r.Search(ctx, sdk.SearchQuery{
		Query:  "核心架构规范",
		Scopes: []string{"global"},
		Tiers:  []string{"L1_core"},
	})
	if err != nil {
		t.Fatalf("Search L1_core: %v", err)
	}
	if len(coreHits) != 2 {
		t.Fatalf("expected 2 core hits, got %d", len(coreHits))
	}
	if math.Abs(coreHits[0].Score-coreHits[1].Score) > 1e-6 {
		t.Fatalf("expected L1_core scores to have zero age decay, got %v vs %v", coreHits[0].Score, coreHits[1].Score)
	}
}

func TestSQLiteRetrieverHybridRRFFusionAndWarmCache(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	r1 := NewSQLiteRetriever(db)

	fixedNow := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	r1.SetClock(func() time.Time { return fixedNow })

	// Chunk A: matches both keyword AND semantic vector -> RRF boosts it to #1.
	// Chunk B: matches keyword only (orthogonal vector).
	// Chunk C: matches vector only (no keyword overlap).
	chunks := []sdk.MemoryChunk{
		{
			ID:             "both",
			Scope:          "global",
			Tier:           "L1_core",
			FilePath:       "/mem/a.md",
			Content:        "golang sqlite concurrency with wal mode",
			Embedding:      []float32{0.95, 0.05, 0.0},
			EmbeddingModel: "test-embed-v1",
			CreatedAt:      fixedNow.UnixMilli(),
		},
		{
			ID:             "bm25-only",
			Scope:          "global",
			Tier:           "L1_core",
			FilePath:       "/mem/b.md",
			Content:        "golang sqlite wal wal wal concurrency guide",
			Embedding:      []float32{0.0, 0.0, 1.0},
			EmbeddingModel: "test-embed-v1",
			CreatedAt:      fixedNow.UnixMilli(),
		},
		{
			ID:             "vec-only",
			Scope:          "global",
			Tier:           "L1_core",
			FilePath:       "/mem/c.md",
			Content:        "embedded database transaction isolation strategies",
			Embedding:      []float32{1.0, 0.0, 0.0},
			EmbeddingModel: "test-embed-v1",
			CreatedAt:      fixedNow.UnixMilli(),
		},
	}
	for _, ch := range chunks {
		if err := r1.Index(ctx, ch); err != nil {
			t.Fatalf("Index(%s): %v", ch.ID, err)
		}
	}

	// Simulate app restart with a brand-new retriever instance and WarmVectorCache.
	r2 := NewSQLiteRetriever(db)
	r2.SetClock(func() time.Time { return fixedNow })
	if err := r2.WarmVectorCache(ctx); err != nil {
		t.Fatalf("WarmVectorCache: %v", err)
	}

	queryVec := []float32{1.0, 0.0, 0.0}
	hits, err := r2.SearchWithEmbedding(ctx, sdk.SearchQuery{
		Query:  "golang sqlite wal",
		Scopes: []string{"global"},
		TopK:   5,
	}, queryVec)
	if err != nil {
		t.Fatalf("SearchWithEmbedding: %v", err)
	}
	if len(hits) != 3 {
		t.Fatalf("expected 3 hybrid hits, got %d: %+v", len(hits), hits)
	}
	for _, h := range hits {
		if h.Mode != "hybrid_rrf" {
			t.Fatalf("expected mode=hybrid_rrf, got %q", h.Mode)
		}
	}
	if hits[0].Chunk.ID != "both" {
		t.Fatalf("expected chunk 'both' (present in BM25 + vector) to rank #1 via RRF, got %q (hits=%+v)", hits[0].Chunk.ID, hits)
	}
	foundVecOnly := false
	for _, h := range hits {
		if h.Chunk.ID == "vec-only" {
			foundVecOnly = true
		}
	}
	if !foundVecOnly {
		t.Fatalf("expected semantic-only chunk 'vec-only' to be recalled in hybrid mode")
	}

	// Verify DeleteByFile also evicts cached vectors.
	if err := r2.DeleteByFile(ctx, "/mem/c.md"); err != nil {
		t.Fatalf("DeleteByFile: %v", err)
	}
	hitsAfterDelete, err := r2.SearchWithEmbedding(ctx, sdk.SearchQuery{
		Query:  "golang sqlite wal",
		Scopes: []string{"global"},
		TopK:   5,
	}, queryVec)
	if err != nil {
		t.Fatalf("SearchWithEmbedding after delete: %v", err)
	}
	for _, h := range hitsAfterDelete {
		if h.Chunk.ID == "vec-only" {
			t.Fatalf("deleted chunk 'vec-only' must not appear in vector cache results")
		}
	}
}
