package retrieval

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultSearchTopK      = 10
	candidateFetchLimit    = 50
	rrfConstant            = 60.0
	dailyDecayHalfLifeDays = 14.0
	searchModeBM25         = "bm25"
	searchModeHybridRRF    = "hybrid_rrf"
	chunkTierL2Daily       = "L2_daily"
)

var _ sdk.Retriever = (*SQLiteRetriever)(nil)

type cachedVec struct {
	id             string
	scope          string
	tier           string
	workspaceID    string
	filePath       string
	archived       bool
	createdAt      int64
	embeddingModel string
	vec            []float32
}

// SQLiteRetriever implements sdk.Retriever over SQLite memory_chunks + FTS5
// with an in-memory vector cache for hybrid BM25 + Cosine RRF retrieval.
type SQLiteRetriever struct {
	db  *storage.DB
	now func() time.Time

	mu             sync.RWMutex
	vecs           map[string]cachedVec
	embedder       EmbedFunc
	embeddingModel string
	embedderGen    uint64
}

// NewSQLiteRetriever constructs a SQLite-backed retriever.
func NewSQLiteRetriever(db *storage.DB) *SQLiteRetriever {
	return &SQLiteRetriever{
		db:   db,
		now:  time.Now,
		vecs: make(map[string]cachedVec),
	}
}

// SetClock overrides the wall clock used for time-decay calculations (primarily for tests).
func (r *SQLiteRetriever) SetClock(fn func() time.Time) {
	if fn == nil {
		r.now = time.Now
		return
	}
	r.now = fn
}

// WarmVectorCache preloads all persisted embeddings from memory_chunks into RAM.
func (r *SQLiteRetriever) WarmVectorCache(ctx context.Context) error {
	rows, err := r.db.Reader().QueryContext(ctx, `
		SELECT id, scope, tier, workspace_id, file_path, archived, created_at, embedding_model, embedding_blob
		FROM memory_chunks
		WHERE embedding_blob IS NOT NULL AND embedding_dim > 0
	`)
	if err != nil {
		return fmt.Errorf("warm vector cache query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make(map[string]cachedVec)
	for rows.Next() {
		var (
			cv       cachedVec
			wsID     sql.NullString
			archived int
			blob     []byte
		)
		if err := rows.Scan(
			&cv.id, &cv.scope, &cv.tier, &wsID, &cv.filePath, &archived, &cv.createdAt, &cv.embeddingModel, &blob,
		); err != nil {
			return fmt.Errorf("warm vector cache scan: %w", err)
		}
		vec := DecodeVector(blob)
		if len(vec) == 0 {
			continue
		}
		cv.workspaceID = wsID.String
		cv.archived = archived != 0
		cv.vec = vec
		loaded[cv.id] = cv
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("warm vector cache rows: %w", err)
	}

	r.mu.Lock()
	r.vecs = loaded
	r.mu.Unlock()
	return nil
}

// EvictWorkspace removes cached vectors belonging to a deleted workspace from RAM.
func (r *SQLiteRetriever) EvictWorkspace(workspaceID string) {
	if r == nil {
		return
	}
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return
	}
	r.mu.Lock()
	for id, cv := range r.vecs {
		if cv.workspaceID == workspaceID {
			delete(r.vecs, id)
		}
	}
	r.mu.Unlock()
}

// Index tokenizes and upserts a MemoryChunk into SQLite and updates the in-memory vector cache.
// When an embedder is configured and chunk.Embedding is empty, Index automatically embeds
// chunk.Content on a best-effort basis (embedding failures never abort BM25 persistence).
func (r *SQLiteRetriever) Index(ctx context.Context, chunk sdk.MemoryChunk) error {
	if chunk.Scope != "global" && chunk.Scope != "workspace" {
		return fmt.Errorf("invalid memory chunk scope %q", chunk.Scope)
	}
	if chunk.Tier == "" {
		chunk.Tier = chunkTierL2Daily
	}
	if chunk.Tier != "L1_core" && chunk.Tier != chunkTierL2Daily && chunk.Tier != "knowledge" {
		return fmt.Errorf("invalid memory chunk tier %q", chunk.Tier)
	}
	if chunk.ID == "" {
		chunk.ID = storage.NewID()
	}

	nowMs := r.now().UnixMilli()
	switch {
	case chunk.CreatedAt == 0 && chunk.UpdatedAt == 0:
		chunk.CreatedAt = nowMs
		chunk.UpdatedAt = nowMs
	case chunk.CreatedAt == 0:
		chunk.CreatedAt = chunk.UpdatedAt
	case chunk.UpdatedAt == 0:
		chunk.UpdatedAt = chunk.CreatedAt
	}

	// Best-effort automatic embedding when no vector was supplied by the caller.
	if len(chunk.Embedding) == 0 && strings.TrimSpace(chunk.Content) != "" {
		if embedder, gen := r.getEmbedder(); embedder != nil {
			if vecs, modelID, err := embedder(ctx, []string{chunk.Content}); err == nil && len(vecs) == 1 && len(vecs[0]) > 0 {
				chunk.Embedding = vecs[0]
				if trimmedModel := strings.TrimSpace(modelID); trimmedModel != "" {
					chunk.EmbeddingModel = trimmedModel
					r.setActiveEmbeddingModel(gen, trimmedModel)
				}
			}
		}
	}

	tokenized := TokenizeForFTS(chunk.Content)
	embBlob := EncodeVector(chunk.Embedding)
	embDim := len(chunk.Embedding)

	var wsArg any
	if chunk.WorkspaceID != "" {
		wsArg = chunk.WorkspaceID
	}
	var blobArg any
	if len(embBlob) > 0 {
		blobArg = embBlob
	}

	_, err := r.db.Writer().ExecContext(ctx, `
		INSERT INTO memory_chunks (
			id, scope, tier, workspace_id, file_path, file_mtime, archived,
			content, tokenized_text, embedding_blob, embedding_dim, embedding_model,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			scope = excluded.scope,
			tier = excluded.tier,
			workspace_id = excluded.workspace_id,
			file_path = excluded.file_path,
			file_mtime = excluded.file_mtime,
			archived = excluded.archived,
			content = excluded.content,
			tokenized_text = excluded.tokenized_text,
			embedding_blob = excluded.embedding_blob,
			embedding_dim = excluded.embedding_dim,
			embedding_model = excluded.embedding_model,
			updated_at = excluded.updated_at
	`,
		chunk.ID, chunk.Scope, chunk.Tier, wsArg, chunk.FilePath, chunk.FileMtime,
		boolToInt(chunk.Archived), chunk.Content, tokenized, blobArg, embDim,
		chunk.EmbeddingModel, chunk.CreatedAt, chunk.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert memory chunk %q: %w", chunk.ID, err)
	}

	r.mu.Lock()
	if len(chunk.Embedding) > 0 {
		vecCopy := make([]float32, len(chunk.Embedding))
		copy(vecCopy, chunk.Embedding)
		r.vecs[chunk.ID] = cachedVec{
			id:             chunk.ID,
			scope:          chunk.Scope,
			tier:           chunk.Tier,
			workspaceID:    chunk.WorkspaceID,
			filePath:       chunk.FilePath,
			archived:       chunk.Archived,
			createdAt:      chunk.CreatedAt,
			embeddingModel: chunk.EmbeddingModel,
			vec:            vecCopy,
		}
	} else {
		delete(r.vecs, chunk.ID)
	}
	r.mu.Unlock()

	return nil
}

// DeleteByFile removes all indexed chunks belonging to filePath from SQLite (FTS5 triggers clean up)
// and evicts their entries from the in-memory vector cache.
func (r *SQLiteRetriever) DeleteByFile(ctx context.Context, filePath string) error {
	if strings.TrimSpace(filePath) == "" {
		return fmt.Errorf("filePath must not be empty")
	}
	if _, err := r.db.Writer().ExecContext(ctx, `DELETE FROM memory_chunks WHERE file_path = ?`, filePath); err != nil {
		return fmt.Errorf("delete chunks by file %q: %w", filePath, err)
	}

	r.mu.Lock()
	for id, cv := range r.vecs {
		if cv.filePath == filePath {
			delete(r.vecs, id)
		}
	}
	r.mu.Unlock()
	return nil
}

// MarkFileArchived updates the archived flag for all chunks belonging to filePath.
func (r *SQLiteRetriever) MarkFileArchived(ctx context.Context, filePath string, archived bool) error {
	if strings.TrimSpace(filePath) == "" {
		return fmt.Errorf("filePath must not be empty")
	}
	_, err := r.db.Writer().ExecContext(ctx,
		`UPDATE memory_chunks SET archived = ?, updated_at = ? WHERE file_path = ?`,
		boolToInt(archived), r.now().UnixMilli(), filePath,
	)
	if err != nil {
		return fmt.Errorf("mark file archived %q: %w", filePath, err)
	}

	r.mu.Lock()
	for id, cv := range r.vecs {
		if cv.filePath == filePath {
			cv.archived = archived
			r.vecs[id] = cv
		}
	}
	r.mu.Unlock()
	return nil
}

// RelocateFile updates the stored file_path for all chunks belonging to oldPath (e.g., after archival move).
func (r *SQLiteRetriever) RelocateFile(ctx context.Context, oldPath, newPath string) error {
	if strings.TrimSpace(oldPath) == "" || strings.TrimSpace(newPath) == "" {
		return fmt.Errorf("oldPath and newPath must not be empty")
	}
	_, err := r.db.Writer().ExecContext(ctx,
		`UPDATE memory_chunks SET file_path = ?, updated_at = ? WHERE file_path = ?`,
		newPath, r.now().UnixMilli(), oldPath,
	)
	if err != nil {
		return fmt.Errorf("relocate chunks from %q to %q: %w", oldPath, newPath, err)
	}

	r.mu.Lock()
	for id, cv := range r.vecs {
		if cv.filePath == oldPath {
			cv.filePath = newPath
			r.vecs[id] = cv
		}
	}
	r.mu.Unlock()
	return nil
}

// GetChunk fetches a single memory chunk by ID.
func (r *SQLiteRetriever) GetChunk(ctx context.Context, id string) (*sdk.MemoryChunk, error) {
	var (
		c        sdk.MemoryChunk
		wsID     sql.NullString
		archived int
		blob     []byte
	)
	err := r.db.Reader().QueryRowContext(ctx, `
		SELECT id, scope, tier, workspace_id, file_path, file_mtime, archived,
		       content, embedding_blob, embedding_model, created_at, updated_at
		FROM memory_chunks
		WHERE id = ?
	`, id).Scan(
		&c.ID, &c.Scope, &c.Tier, &wsID, &c.FilePath, &c.FileMtime, &archived,
		&c.Content, &blob, &c.EmbeddingModel, &c.CreatedAt, &c.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, sdk.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get memory chunk %q: %w", id, err)
	}
	c.WorkspaceID = wsID.String
	c.Archived = archived != 0
	c.Embedding = DecodeVector(blob)
	return &c, nil
}

// Search performs retrieval (sdk.Retriever implementation). When an embedder is configured
// and cached vectors are available, Search automatically embeds q.Query and upgrades to
// Hybrid BM25 + Cosine RRF retrieval, gracefully falling back to pure BM25 on error or
// when no embedder/vectors are available.
func (r *SQLiteRetriever) Search(ctx context.Context, q sdk.SearchQuery) ([]sdk.SearchHit, error) {
	if strings.TrimSpace(q.Query) != "" {
		if embedder, gen := r.getEmbedder(); embedder != nil && r.hasCachedVectors() {
			if vecs, modelID, err := embedder(ctx, []string{q.Query}); err == nil && len(vecs) == 1 && len(vecs[0]) > 0 {
				if trimmedModel := strings.TrimSpace(modelID); trimmedModel != "" {
					r.setActiveEmbeddingModel(gen, trimmedModel)
				}
				return r.SearchWithEmbedding(ctx, q, vecs[0])
			}
		}
	}
	return r.SearchWithEmbedding(ctx, q, nil)
}

type bm25Candidate struct {
	chunk   sdk.MemoryChunk
	rawBM25 float64
}

type vecCandidate struct {
	id  string
	sim float64
}

// SearchWithEmbedding performs BM25 retrieval or, when queryVec is provided and matching
// vectors exist in the cache, Hybrid BM25 + Cosine RRF retrieval with L2_daily time decay.
func (r *SQLiteRetriever) SearchWithEmbedding(ctx context.Context, q sdk.SearchQuery, queryVec []float32) ([]sdk.SearchHit, error) {
	topK := q.TopK
	if topK <= 0 {
		topK = defaultSearchTopK
	}
	fetchLimit := candidateFetchLimit
	if topK > fetchLimit {
		fetchLimit = topK
	}

	bm25Hits, err := r.searchBM25(ctx, q, fetchLimit)
	if err != nil {
		return nil, err
	}

	var vecHits []vecCandidate
	if len(queryVec) > 0 {
		vecHits = r.searchVectors(q, queryVec, fetchLimit)
	}

	now := r.now()

	// Default pure BM25 mode when no query embedding is provided or no matching cached vectors exist.
	if len(queryVec) == 0 || len(vecHits) == 0 {
		hits := make([]sdk.SearchHit, 0, len(bm25Hits))
		for _, cand := range bm25Hits {
			baseScore := -cand.rawBM25
			if baseScore <= 0 {
				baseScore = 1e-6
			}
			decay := timeDecay(cand.chunk.Tier, chunkTimestamp(cand.chunk), now)
			hits = append(hits, sdk.SearchHit{
				Chunk: cand.chunk,
				Score: baseScore * decay,
				Mode:  searchModeBM25,
			})
		}
		sortSearchHits(hits)
		if len(hits) > topK {
			hits = hits[:topK]
		}
		return hits, nil
	}

	// Hybrid RRF mode: combine BM25 Top-50 and Cosine Top-50 using Reciprocal Rank Fusion
	// multiplied by L2_daily half-life time decay.
	bm25Rank := make(map[string]int, len(bm25Hits))
	chunkByID := make(map[string]sdk.MemoryChunk, len(bm25Hits)+len(vecHits))
	for idx, cand := range bm25Hits {
		bm25Rank[cand.chunk.ID] = idx + 1
		chunkByID[cand.chunk.ID] = cand.chunk
	}

	vecRank := make(map[string]int, len(vecHits))
	missingIDs := make([]string, 0, len(vecHits))
	for idx, vc := range vecHits {
		vecRank[vc.id] = idx + 1
		if _, exists := chunkByID[vc.id]; !exists {
			missingIDs = append(missingIDs, vc.id)
		}
	}

	if len(missingIDs) > 0 {
		loaded, err := r.loadChunksByIDs(ctx, missingIDs)
		if err != nil {
			return nil, err
		}
		for id, ch := range loaded {
			chunkByID[id] = ch
		}
	}

	hits := make([]sdk.SearchHit, 0, len(chunkByID))
	for id, ch := range chunkByID {
		rrf := 0.0
		if rank, ok := bm25Rank[id]; ok {
			rrf += 1.0 / (rrfConstant + float64(rank))
		}
		if rank, ok := vecRank[id]; ok {
			rrf += 1.0 / (rrfConstant + float64(rank))
		}
		if rrf <= 0 {
			continue
		}
		decay := timeDecay(ch.Tier, chunkTimestamp(ch), now)
		hits = append(hits, sdk.SearchHit{
			Chunk: ch,
			Score: rrf * decay,
			Mode:  searchModeHybridRRF,
		})
	}

	sortSearchHits(hits)
	if len(hits) > topK {
		hits = hits[:topK]
	}
	return hits, nil
}

func (r *SQLiteRetriever) searchBM25(ctx context.Context, q sdk.SearchQuery, limit int) ([]bm25Candidate, error) {
	ftsExpr := BuildFTSQuery(q.Query)
	if ftsExpr == "" {
		return nil, nil
	}

	whereClause, args, possible := buildFilterSQL(q)
	if !possible {
		return nil, nil
	}

	queryArgs := make([]any, 0, len(args)+2)
	queryArgs = append(queryArgs, ftsExpr)
	queryArgs = append(queryArgs, args...)
	queryArgs = append(queryArgs, limit)

	sqlStr := `
		SELECT
			mc.id, mc.scope, mc.tier, mc.workspace_id, mc.file_path, mc.file_mtime,
			mc.archived, mc.content, mc.embedding_model, mc.created_at, mc.updated_at,
			bm25(memory_chunks_fts) AS rank_score
		FROM memory_chunks_fts
		JOIN memory_chunks mc ON mc.id = memory_chunks_fts.chunk_id
		WHERE memory_chunks_fts MATCH ?`
	if whereClause != "" {
		sqlStr += " AND " + whereClause
	}
	sqlStr += " ORDER BY rank_score ASC LIMIT ?"

	rows, err := r.db.Reader().QueryContext(ctx, sqlStr, queryArgs...)
	if err != nil {
		return nil, fmt.Errorf("bm25 search query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var results []bm25Candidate
	for rows.Next() {
		var (
			c        sdk.MemoryChunk
			wsID     sql.NullString
			archived int
			rawBM25  float64
		)
		if err := rows.Scan(
			&c.ID, &c.Scope, &c.Tier, &wsID, &c.FilePath, &c.FileMtime,
			&archived, &c.Content, &c.EmbeddingModel, &c.CreatedAt, &c.UpdatedAt,
			&rawBM25,
		); err != nil {
			return nil, fmt.Errorf("bm25 search scan: %w", err)
		}
		c.WorkspaceID = wsID.String
		c.Archived = archived != 0
		results = append(results, bm25Candidate{
			chunk:   c,
			rawBM25: rawBM25,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("bm25 search rows: %w", err)
	}
	return results, nil
}

func (r *SQLiteRetriever) searchVectors(q sdk.SearchQuery, queryVec []float32, limit int) []vecCandidate {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if len(r.vecs) == 0 {
		return nil
	}

	candidates := make([]vecCandidate, 0, len(r.vecs))
	for _, cv := range r.vecs {
		if len(cv.vec) != len(queryVec) {
			continue
		}
		if !matchesFilter(cv, q) {
			continue
		}
		sim := CosineSimilarity(queryVec, cv.vec)
		if sim <= 0 {
			continue
		}
		candidates = append(candidates, vecCandidate{
			id:  cv.id,
			sim: sim,
		})
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].sim != candidates[j].sim {
			return candidates[i].sim > candidates[j].sim
		}
		return candidates[i].id < candidates[j].id
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	return candidates
}

func (r *SQLiteRetriever) loadChunksByIDs(ctx context.Context, ids []string) (map[string]sdk.MemoryChunk, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	placeholders := strings.Repeat("?,", len(ids)-1) + "?"
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}

	rows, err := r.db.Reader().QueryContext(ctx, `
		SELECT id, scope, tier, workspace_id, file_path, file_mtime, archived,
		       content, embedding_model, created_at, updated_at
		FROM memory_chunks
		WHERE id IN (`+placeholders+`)
	`, args...)
	if err != nil {
		return nil, fmt.Errorf("load chunks by ids: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]sdk.MemoryChunk, len(ids))
	for rows.Next() {
		var (
			c        sdk.MemoryChunk
			wsID     sql.NullString
			archived int
		)
		if err := rows.Scan(
			&c.ID, &c.Scope, &c.Tier, &wsID, &c.FilePath, &c.FileMtime, &archived,
			&c.Content, &c.EmbeddingModel, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan chunk by id: %w", err)
		}
		c.WorkspaceID = wsID.String
		c.Archived = archived != 0
		out[c.ID] = c
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows chunk by id: %w", err)
	}
	return out, nil
}

// buildFilterSQL constructs parameterized WHERE predicates enforcing strict scope,
// workspace isolation, tier filtering, and archived exclusion.
func buildFilterSQL(q sdk.SearchQuery) (string, []any, bool) {
	wantGlobal, wantWorkspace := resolveRequestedScopes(q.Scopes)
	if !wantGlobal && !wantWorkspace {
		return "", nil, false
	}

	var clauses []string
	var args []any

	switch {
	case wantGlobal && wantWorkspace:
		if q.WorkspaceID != "" {
			clauses = append(clauses, `(mc.scope = 'global' OR (mc.scope = 'workspace' AND mc.workspace_id = ?))`)
			args = append(args, q.WorkspaceID)
		} else {
			// Never leak workspace chunks when no WorkspaceID is provided.
			clauses = append(clauses, `mc.scope = 'global'`)
		}
	case wantGlobal:
		clauses = append(clauses, `mc.scope = 'global'`)
	case wantWorkspace:
		if q.WorkspaceID == "" {
			return "", nil, false
		}
		clauses = append(clauses, `(mc.scope = 'workspace' AND mc.workspace_id = ?)`)
		args = append(args, q.WorkspaceID)
	}

	if !q.IncludeArchived {
		clauses = append(clauses, `mc.archived = 0`)
	}

	if len(q.Tiers) > 0 {
		placeholders := strings.Repeat("?,", len(q.Tiers)-1) + "?"
		clauses = append(clauses, `mc.tier IN (`+placeholders+`)`)
		for _, t := range q.Tiers {
			args = append(args, t)
		}
	}

	return strings.Join(clauses, " AND "), args, true
}

func matchesFilter(cv cachedVec, q sdk.SearchQuery) bool {
	if !q.IncludeArchived && cv.archived {
		return false
	}

	wantGlobal, wantWorkspace := resolveRequestedScopes(q.Scopes)
	switch cv.scope {
	case "global":
		if !wantGlobal {
			return false
		}
	case "workspace":
		if !wantWorkspace || q.WorkspaceID == "" || cv.workspaceID != q.WorkspaceID {
			return false
		}
	default:
		return false
	}

	if len(q.Tiers) > 0 {
		matched := false
		for _, t := range q.Tiers {
			if cv.tier == t {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func resolveRequestedScopes(scopes []string) (wantGlobal bool, wantWorkspace bool) {
	if len(scopes) == 0 {
		return true, true
	}
	for _, s := range scopes {
		switch s {
		case "global":
			wantGlobal = true
		case "workspace":
			wantWorkspace = true
		}
	}
	return wantGlobal, wantWorkspace
}

func chunkTimestamp(c sdk.MemoryChunk) int64 {
	if c.CreatedAt > 0 {
		return c.CreatedAt
	}
	return c.UpdatedAt
}

// timeDecay applies a 14-day half-life decay exclusively to L2_daily memory chunks.
func timeDecay(tier string, tsMs int64, now time.Time) float64 {
	if tier != chunkTierL2Daily || tsMs <= 0 {
		return 1.0
	}
	ageDays := now.Sub(time.UnixMilli(tsMs)).Hours() / 24.0
	if ageDays < 0 {
		ageDays = 0
	}
	return 1.0 / (1.0 + ageDays/dailyDecayHalfLifeDays)
}

func sortSearchHits(hits []sdk.SearchHit) {
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		if hits[i].Chunk.UpdatedAt != hits[j].Chunk.UpdatedAt {
			return hits[i].Chunk.UpdatedAt > hits[j].Chunk.UpdatedAt
		}
		return hits[i].Chunk.ID < hits[j].Chunk.ID
	})
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
