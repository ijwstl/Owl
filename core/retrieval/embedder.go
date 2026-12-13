package retrieval

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

const defaultBackfillBatchSize = 32

// EmbedFunc computes dense vector embeddings for a batch of input texts and returns
// the resulting vectors along with the active embedding model identifier.
type EmbedFunc func(ctx context.Context, texts []string) (vectors [][]float32, modelID string, err error)

// RetrievalStats reports the current retrieval mode, active embedding model,
// persisted vector coverage, and in-memory vector cache size.
type RetrievalStats struct {
	Mode           string `json:"mode"`
	EmbeddingModel string `json:"embedding_model"`
	TotalChunks    int    `json:"total_chunks"`
	EmbeddedChunks int    `json:"embedded_chunks"`
	CachedVectors  int    `json:"cached_vectors"`
}

// SetEmbedder attaches an automatic embedding generator to the retriever.
// Passing nil disables automatic embedding and reverts Search to pure BM25 mode.
func (r *SQLiteRetriever) SetEmbedder(fn EmbedFunc) {
	r.mu.Lock()
	r.embedderGen++
	r.embedder = fn
	r.embeddingModel = ""
	r.mu.Unlock()
}

func (r *SQLiteRetriever) getEmbedder() (EmbedFunc, uint64) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.embedder, r.embedderGen
}

func (r *SQLiteRetriever) getActiveEmbeddingModel() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.embeddingModel
}

func (r *SQLiteRetriever) setActiveEmbeddingModel(gen uint64, modelID string) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return
	}
	r.mu.Lock()
	if r.embedderGen == gen && r.embedder != nil {
		r.embeddingModel = modelID
	}
	r.mu.Unlock()
}

func (r *SQLiteRetriever) hasCachedVectors() bool {
	r.mu.RLock()
	n := len(r.vecs)
	r.mu.RUnlock()
	return n > 0
}

// Stats returns the current retrieval mode ("bm25" or "hybrid_rrf"), active/persisted
// embedding model, total chunk count, embedded chunk count, and cached vector count.
func (r *SQLiteRetriever) Stats(ctx context.Context) (RetrievalStats, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var totalChunks, embeddedChunks int
	if err := r.db.Reader().QueryRowContext(ctx, `
		SELECT
			COUNT(1),
			COALESCE(SUM(CASE WHEN embedding_blob IS NOT NULL AND embedding_dim > 0 THEN 1 ELSE 0 END), 0)
		FROM memory_chunks
	`).Scan(&totalChunks, &embeddedChunks); err != nil {
		return RetrievalStats{}, fmt.Errorf("retrieval stats count query: %w", err)
	}

	r.mu.RLock()
	hasEmbedder := r.embedder != nil
	cachedVectors := len(r.vecs)
	modelID := r.embeddingModel
	r.mu.RUnlock()

	if modelID == "" && embeddedChunks > 0 {
		var persistedModel string
		err := r.db.Reader().QueryRowContext(ctx, `
			SELECT embedding_model
			FROM memory_chunks
			WHERE embedding_blob IS NOT NULL AND embedding_dim > 0 AND embedding_model != ''
			ORDER BY updated_at DESC
			LIMIT 1
		`).Scan(&persistedModel)
		if err == nil {
			modelID = strings.TrimSpace(persistedModel)
		} else if err != sql.ErrNoRows {
			return RetrievalStats{}, fmt.Errorf("retrieval stats model query: %w", err)
		}
	}

	mode := searchModeBM25
	if hasEmbedder && cachedVectors > 0 {
		mode = searchModeHybridRRF
	}

	return RetrievalStats{
		Mode:           mode,
		EmbeddingModel: modelID,
		TotalChunks:    totalChunks,
		EmbeddedChunks: embeddedChunks,
		CachedVectors:  cachedVectors,
	}, nil
}

type backfillRow struct {
	id             string
	scope          string
	tier           string
	workspaceID    string
	filePath       string
	archived       bool
	createdAt      int64
	content        string
	embeddingModel string
}

// BackfillEmbeddings scans memory_chunks missing an embedding or embedded with a different
// model than the active embedder, embeds them in batches of batchSize, and updates both
// SQLite and the in-memory vector cache. Returns the number of chunks updated.
func (r *SQLiteRetriever) BackfillEmbeddings(ctx context.Context, batchSize int) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if batchSize <= 0 {
		batchSize = defaultBackfillBatchSize
	}

	embedder, gen := r.getEmbedder()
	if embedder == nil {
		return 0, nil
	}

	activeModel := r.getActiveEmbeddingModel()
	totalUpdated := 0

	// Phase 1: If activeModel is not yet known, embed any missing-vector chunks first
	// so we learn activeModel without an extra probe call.
	if activeModel == "" {
		missingRows, err := r.queryBackfillRows(ctx, `
			SELECT id, scope, tier, workspace_id, file_path, archived, created_at, content, embedding_model
			FROM memory_chunks
			WHERE embedding_blob IS NULL OR embedding_dim = 0
			ORDER BY created_at ASC, id ASC
		`)
		if err != nil {
			return 0, err
		}

		if len(missingRows) > 0 {
			updated, detectedModel, err := r.processBackfillRows(ctx, embedder, gen, missingRows, batchSize, "")
			totalUpdated += updated
			if err != nil {
				return totalUpdated, err
			}
			activeModel = detectedModel
		} else {
			// No chunks lack embeddings; probe one existing embedded chunk to discover whether
			// the active embedder's model differs from persisted rows.
			probeRows, err := r.queryBackfillRows(ctx, `
				SELECT id, scope, tier, workspace_id, file_path, archived, created_at, content, embedding_model
				FROM memory_chunks
				WHERE embedding_blob IS NOT NULL AND embedding_dim > 0
				ORDER BY created_at ASC, id ASC
				LIMIT 1
			`)
			if err != nil {
				return 0, err
			}
			if len(probeRows) == 0 {
				return 0, nil
			}
			probe := probeRows[0]
			vecs, modelID, err := embedder(ctx, []string{probe.content})
			if err != nil {
				return 0, fmt.Errorf("backfill probe embed: %w", err)
			}
			if len(vecs) != 1 || len(vecs[0]) == 0 {
				return 0, fmt.Errorf("backfill probe returned empty embedding")
			}
			activeModel = strings.TrimSpace(modelID)
			if activeModel != "" {
				r.setActiveEmbeddingModel(gen, activeModel)
				if probe.embeddingModel != activeModel {
					if err := r.persistBackfillBatch(ctx, []backfillRow{probe}, vecs, activeModel); err != nil {
						return totalUpdated, err
					}
					totalUpdated++
				}
			}
		}
	}

	// Phase 2: Backfill any remaining chunks missing vectors or using a stale embedding_model.
	if activeModel != "" {
		staleRows, err := r.queryBackfillRows(ctx, `
			SELECT id, scope, tier, workspace_id, file_path, archived, created_at, content, embedding_model
			FROM memory_chunks
			WHERE embedding_blob IS NULL OR embedding_dim = 0 OR embedding_model != ?
			ORDER BY created_at ASC, id ASC
		`, activeModel)
		if err != nil {
			return totalUpdated, err
		}
		if len(staleRows) > 0 {
			updated, _, err := r.processBackfillRows(ctx, embedder, gen, staleRows, batchSize, activeModel)
			totalUpdated += updated
			if err != nil {
				return totalUpdated, err
			}
		}
	}

	return totalUpdated, nil
}

func (r *SQLiteRetriever) queryBackfillRows(ctx context.Context, query string, args ...any) ([]backfillRow, error) {
	rows, err := r.db.Reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query backfill rows: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []backfillRow
	for rows.Next() {
		var (
			row      backfillRow
			wsID     sql.NullString
			archived int
		)
		if err := rows.Scan(
			&row.id, &row.scope, &row.tier, &wsID, &row.filePath,
			&archived, &row.createdAt, &row.content, &row.embeddingModel,
		); err != nil {
			return nil, fmt.Errorf("scan backfill row: %w", err)
		}
		row.workspaceID = wsID.String
		row.archived = archived != 0
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate backfill rows: %w", err)
	}
	return out, nil
}

func (r *SQLiteRetriever) processBackfillRows(
	ctx context.Context,
	embedder EmbedFunc,
	gen uint64,
	rows []backfillRow,
	batchSize int,
	knownModel string,
) (int, string, error) {
	updated := 0
	detectedModel := knownModel

	for start := 0; start < len(rows); start += batchSize {
		if err := ctx.Err(); err != nil {
			return updated, detectedModel, err
		}

		end := start + batchSize
		if end > len(rows) {
			end = len(rows)
		}
		batch := rows[start:end]

		texts := make([]string, len(batch))
		for i, row := range batch {
			texts[i] = row.content
		}

		vecs, modelID, err := embedder(ctx, texts)
		if err != nil {
			return updated, detectedModel, fmt.Errorf("embed backfill batch: %w", err)
		}
		if len(vecs) != len(batch) {
			return updated, detectedModel, fmt.Errorf("backfill embedding count mismatch: got %d, want %d", len(vecs), len(batch))
		}

		trimmedModel := strings.TrimSpace(modelID)
		if trimmedModel != "" {
			detectedModel = trimmedModel
			r.setActiveEmbeddingModel(gen, trimmedModel)
		}
		effectiveModel := trimmedModel
		if effectiveModel == "" {
			effectiveModel = detectedModel
		}

		if err := r.persistBackfillBatch(ctx, batch, vecs, effectiveModel); err != nil {
			return updated, detectedModel, err
		}
		updated += len(batch)
	}

	return updated, detectedModel, nil
}

func (r *SQLiteRetriever) persistBackfillBatch(
	ctx context.Context,
	batch []backfillRow,
	vecs [][]float32,
	modelID string,
) error {
	tx, err := r.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin backfill tx: %w", err)
	}

	nowMs := r.now().UnixMilli()
	stmt, err := tx.PrepareContext(ctx, `
		UPDATE memory_chunks
		SET embedding_blob = ?, embedding_dim = ?, embedding_model = ?, updated_at = ?
		WHERE id = ?
	`)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("prepare backfill update: %w", err)
	}

	cacheUpdates := make([]cachedVec, 0, len(batch))
	for i, row := range batch {
		vec := vecs[i]
		if len(vec) == 0 {
			_ = stmt.Close()
			_ = tx.Rollback()
			return fmt.Errorf("backfill returned empty vector for chunk %q", row.id)
		}
		blob := EncodeVector(vec)
		if _, err := stmt.ExecContext(ctx, blob, len(vec), modelID, nowMs, row.id); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return fmt.Errorf("update embedding for chunk %q: %w", row.id, err)
		}
		vecCopy := make([]float32, len(vec))
		copy(vecCopy, vec)
		cacheUpdates = append(cacheUpdates, cachedVec{
			id:             row.id,
			scope:          row.scope,
			tier:           row.tier,
			workspaceID:    row.workspaceID,
			filePath:       row.filePath,
			archived:       row.archived,
			createdAt:      row.createdAt,
			embeddingModel: modelID,
			vec:            vecCopy,
		})
	}

	if err := stmt.Close(); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("close backfill statement: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit backfill tx: %w", err)
	}

	r.mu.Lock()
	for _, cv := range cacheUpdates {
		r.vecs[cv.id] = cv
	}
	r.mu.Unlock()
	return nil
}
