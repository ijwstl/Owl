package retrieval

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

// deterministicSemanticEmbed maps topic-synonym phrases onto orthogonal semantic axes
// so tests can deterministically exercise non-overlapping synonym recall without external APIs.
func deterministicSemanticEmbed(modelID string, texts []string) ([][]float32, string, error) {
	vecs := make([][]float32, len(texts))
	for i, t := range texts {
		lower := strings.ToLower(t)
		var v []float32
		switch {
		// Axis 0: automotive / vehicle synonyms (zero lexical overlap between "automobile engine" and "car motor")
		case strings.Contains(lower, "automobile") || strings.Contains(lower, "vehicle") ||
			strings.Contains(lower, "car") || strings.Contains(lower, "motor"):
			v = []float32{1.0, 0.0, 0.0, 0.0}
		// Axis 1: Kubernetes / container orchestration synonyms
		case strings.Contains(lower, "kubernetes") || strings.Contains(lower, "k8s") ||
			strings.Contains(lower, "container") || strings.Contains(lower, "pod"):
			v = []float32{0.0, 1.0, 0.0, 0.0}
		// Axis 2: SQLite / embedded database synonyms
		case strings.Contains(lower, "sqlite") || strings.Contains(lower, "wal") ||
			strings.Contains(lower, "database") || strings.Contains(lower, "storage"):
			v = []float32{0.0, 0.0, 1.0, 0.0}
		default:
			v = []float32{0.0, 0.0, 0.0, 1.0}
		}
		vecs[i] = v
	}
	return vecs, modelID, nil
}

func TestAutoHybridUpgradeBackfillSynonymRecallAndStats(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	r := NewSQLiteRetriever(db)
	fixedNow := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	r.SetClock(func() time.Time { return fixedNow })

	// 1. Index chunks WITHOUT an embedder: pure BM25 default.
	docs := []sdk.MemoryChunk{
		{
			ID:        "auto-doc",
			Scope:     "global",
			Tier:      "L1_core",
			FilePath:  "/mem/auto.md",
			Content:   "Automobile engine oil change and spark plug maintenance checklist",
			CreatedAt: fixedNow.UnixMilli(),
		},
		{
			ID:        "k8s-doc",
			Scope:     "global",
			Tier:      "L1_core",
			FilePath:  "/mem/k8s.md",
			Content:   "Kubernetes pod autoscaling policy for production clusters",
			CreatedAt: fixedNow.UnixMilli(),
		},
		{
			ID:        "db-doc",
			Scope:     "global",
			Tier:      "L1_core",
			FilePath:  "/mem/db.md",
			Content:   "SQLite WAL mode improves concurrent read throughput",
			CreatedAt: fixedNow.UnixMilli(),
		},
		{
			ID:          "ws-secret",
			Scope:       "workspace",
			WorkspaceID: "ws-private",
			Tier:        "L1_core",
			FilePath:    "/mem/ws-private.md",
			Content:     "Private automobile vehicle test track credentials",
			CreatedAt:   fixedNow.UnixMilli(),
		},
	}
	for _, d := range docs {
		if err := r.Index(ctx, d); err != nil {
			t.Fatalf("Index(%s) failed: %v", d.ID, err)
		}
	}

	// Verify Stats reports pure BM25 mode and 0 embedded chunks before embedder is set.
	st, err := r.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats before embedder failed: %v", err)
	}
	if st.Mode != "bm25" || st.TotalChunks != 4 || st.EmbeddedChunks != 0 || st.CachedVectors != 0 || st.EmbeddingModel != "" {
		t.Fatalf("unexpected initial stats: %+v", st)
	}

	// Pure BM25 finds lexical matches ("SQLite WAL") in bm25 mode.
	bm25Hits, err := r.Search(ctx, sdk.SearchQuery{Query: "SQLite WAL", Scopes: []string{"global"}})
	if err != nil {
		t.Fatalf("BM25 Search failed: %v", err)
	}
	if len(bm25Hits) != 1 || bm25Hits[0].Chunk.ID != "db-doc" || bm25Hits[0].Mode != "bm25" {
		t.Fatalf("unexpected BM25 hits: %+v", bm25Hits)
	}

	// Pure BM25 CANNOT recall non-overlapping synonym query ("car motor repair").
	noHits, err := r.Search(ctx, sdk.SearchQuery{Query: "car motor repair", Scopes: []string{"global"}})
	if err != nil {
		t.Fatalf("BM25 synonym search failed: %v", err)
	}
	if len(noHits) != 0 {
		t.Fatalf("expected 0 BM25 hits for non-overlapping synonym query, got %+v", noHits)
	}

	// 2. Attach embedder and run BackfillEmbeddings with batchSize=2.
	var batchSizes []int
	var embedCalls atomic.Int32
	r.SetEmbedder(func(_ context.Context, texts []string) ([][]float32, string, error) {
		embedCalls.Add(1)
		batchSizes = append(batchSizes, len(texts))
		return deterministicSemanticEmbed("text-embedding-3-small", texts)
	})

	updated, err := r.BackfillEmbeddings(ctx, 2)
	if err != nil {
		t.Fatalf("BackfillEmbeddings failed: %v", err)
	}
	if updated != 4 {
		t.Fatalf("expected 4 backfilled chunks, got %d", updated)
	}
	if len(batchSizes) != 2 || batchSizes[0] != 2 || batchSizes[1] != 2 {
		t.Fatalf("expected two batches of size 2, got %v", batchSizes)
	}

	// Verify Stats upgraded to hybrid_rrf with full coverage.
	st, err = r.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats after backfill failed: %v", err)
	}
	if st.Mode != "hybrid_rrf" || st.EmbeddingModel != "text-embedding-3-small" ||
		st.TotalChunks != 4 || st.EmbeddedChunks != 4 || st.CachedVectors != 4 {
		t.Fatalf("unexpected stats after backfill: %+v", st)
	}

	// 3. Re-running BackfillEmbeddings when already up-to-date is a 0-call no-op.
	callsBefore := embedCalls.Load()
	updatedAgain, err := r.BackfillEmbeddings(ctx, 2)
	if err != nil {
		t.Fatalf("second BackfillEmbeddings failed: %v", err)
	}
	if updatedAgain != 0 || embedCalls.Load() != callsBefore {
		t.Fatalf("expected 0 updates and 0 embed calls on up-to-date backfill, got updated=%d deltaCalls=%d",
			updatedAgain, embedCalls.Load()-callsBefore)
	}

	// 4. Search automatically upgrades to hybrid_rrf and recalls non-overlapping synonym query!
	// Also verifies global-only scope never leaks ws-private workspace chunk.
	synHits, err := r.Search(ctx, sdk.SearchQuery{
		Query:  "car motor repair",
		Scopes: []string{"global"},
		TopK:   5,
	})
	if err != nil {
		t.Fatalf("hybrid synonym Search failed: %v", err)
	}
	if len(synHits) != 1 || synHits[0].Chunk.ID != "auto-doc" || synHits[0].Mode != "hybrid_rrf" {
		t.Fatalf("expected auto-doc recalled via hybrid_rrf synonym search, got %+v", synHits)
	}

	// 5. Index automatically embeds newly added chunks on write.
	if err := r.Index(ctx, sdk.MemoryChunk{
		ID:        "new-auto-indexed",
		Scope:     "global",
		Tier:      "L2_daily",
		FilePath:  "/mem/daily.md",
		Content:   "Container orchestration notes for stateless deployments",
		CreatedAt: fixedNow.UnixMilli(),
	}); err != nil {
		t.Fatalf("Index with embedder failed: %v", err)
	}
	stored, err := r.GetChunk(ctx, "new-auto-indexed")
	if err != nil {
		t.Fatalf("GetChunk failed: %v", err)
	}
	if len(stored.Embedding) != 4 || stored.EmbeddingModel != "text-embedding-3-small" {
		t.Fatalf("expected Index to auto-embed new chunk, got dim=%d model=%q", len(stored.Embedding), stored.EmbeddingModel)
	}
	k8sHits, err := r.Search(ctx, sdk.SearchQuery{Query: "k8s pod scaling", Scopes: []string{"global"}, TopK: 5})
	if err != nil {
		t.Fatalf("hybrid k8s Search failed: %v", err)
	}
	if len(k8sHits) < 2 || k8sHits[0].Mode != "hybrid_rrf" {
		t.Fatalf("expected both k8s-doc and new-auto-indexed in hybrid results, got %+v", k8sHits)
	}
	// k8s-doc matches both BM25 ("pod") and semantic vector so RRF ranks it #1.
	if k8sHits[0].Chunk.ID != "k8s-doc" {
		t.Fatalf("expected k8s-doc to rank #1 via RRF, got %q", k8sHits[0].Chunk.ID)
	}

	// 6. Model upgrade: switching to a new embedding model re-embeds all chunks during BackfillEmbeddings.
	r.SetEmbedder(func(_ context.Context, texts []string) ([][]float32, string, error) {
		return deterministicSemanticEmbed("gemini-embedding-001", texts)
	})
	migrated, err := r.BackfillEmbeddings(ctx, 3)
	if err != nil {
		t.Fatalf("model migration BackfillEmbeddings failed: %v", err)
	}
	if migrated != 5 {
		t.Fatalf("expected all 5 chunks re-embedded on model change, got %d", migrated)
	}
	st, err = r.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats after migration failed: %v", err)
	}
	if st.EmbeddingModel != "gemini-embedding-001" || st.Mode != "hybrid_rrf" || st.CachedVectors != 5 {
		t.Fatalf("unexpected stats after model migration: %+v", st)
	}
	reloaded, err := r.GetChunk(ctx, "auto-doc")
	if err != nil || reloaded.EmbeddingModel != "gemini-embedding-001" {
		t.Fatalf("expected persisted embedding_model='gemini-embedding-001', got %+v err=%v", reloaded, err)
	}

	// 7. Clearing embedder via SetEmbedder(nil) cleanly reverts Mode to bm25.
	r.SetEmbedder(nil)
	st, err = r.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats after clearing embedder failed: %v", err)
	}
	if st.Mode != "bm25" || st.EmbeddedChunks != 5 || st.CachedVectors != 5 {
		t.Fatalf("expected Mode='bm25' after SetEmbedder(nil), got %+v", st)
	}
	afterClearHits, err := r.Search(ctx, sdk.SearchQuery{Query: "SQLite WAL", Scopes: []string{"global"}})
	if err != nil || len(afterClearHits) != 1 || afterClearHits[0].Mode != "bm25" {
		t.Fatalf("expected pure bm25 search after SetEmbedder(nil), got %+v err=%v", afterClearHits, err)
	}
}

func TestAutoHybridGracefulFallbackOnEmbedderFailure(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	r := NewSQLiteRetriever(db)

	var shouldFail atomic.Bool

	r.SetEmbedder(func(_ context.Context, texts []string) ([][]float32, string, error) {
		if shouldFail.Load() {
			return nil, "", errors.New("embedding service temporarily unavailable")
		}
		return deterministicSemanticEmbed("embed-v1", texts)
	})

	// Index one chunk successfully while embedder is healthy.
	if err := r.Index(ctx, sdk.MemoryChunk{
		ID:      "healthy-chunk",
		Scope:   "global",
		Tier:    "L1_core",
		Content: "SQLite WAL durability guidelines",
	}); err != nil {
		t.Fatalf("Index healthy-chunk failed: %v", err)
	}

	// Simulate embedder outage: Index must STILL persist BM25 chunk cleanly without error!
	shouldFail.Store(true)
	if err := r.Index(ctx, sdk.MemoryChunk{
		ID:      "outage-chunk",
		Scope:   "global",
		Tier:    "L2_daily",
		Content: "SQLite WAL recovery checklist during outage",
	}); err != nil {
		t.Fatalf("Index must succeed best-effort when embedder fails, got: %v", err)
	}

	stored, err := r.GetChunk(ctx, "outage-chunk")
	if err != nil {
		t.Fatalf("GetChunk(outage-chunk) failed: %v", err)
	}
	if len(stored.Embedding) != 0 {
		t.Fatalf("expected nil embedding on outage-chunk, got dim=%d", len(stored.Embedding))
	}

	// Search during embedder outage must gracefully fall back to BM25 and return both lexical hits!
	hits, err := r.Search(ctx, sdk.SearchQuery{
		Query:  "SQLite WAL",
		Scopes: []string{"global"},
		TopK:   5,
	})
	if err != nil {
		t.Fatalf("Search must fall back to BM25 when embedder fails, got error: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("expected 2 BM25 fallback hits, got %d: %+v", len(hits), hits)
	}
	for _, h := range hits {
		if h.Mode != "bm25" {
			t.Fatalf("expected fallback hit mode='bm25', got %q", h.Mode)
		}
	}

	// Once embedder recovers, BackfillEmbeddings catches up the outage chunk cleanly.
	shouldFail.Store(false)
	updated, err := r.BackfillEmbeddings(ctx, 10)
	if err != nil {
		t.Fatalf("BackfillEmbeddings after recovery failed: %v", err)
	}
	if updated != 1 {
		t.Fatalf("expected only the 1 unembedded outage chunk to be backfilled, got %d", updated)
	}

	st, err := r.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats after recovery failed: %v", err)
	}
	if st.Mode != "hybrid_rrf" || st.TotalChunks != 2 || st.EmbeddedChunks != 2 || st.CachedVectors != 2 {
		t.Fatalf("unexpected stats after recovery: %+v", st)
	}
}
