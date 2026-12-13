package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

func TestNewIDTimeSortableAndUnique(t *testing.T) {
	id1 := NewID()
	time.Sleep(2 * time.Millisecond)
	id2 := NewID()
	if id1 == id2 {
		t.Fatalf("expected unique IDs, got identical %q", id1)
	}
	if id1 >= id2 {
		t.Fatalf("expected time-sortable UUIDv7 (%q < %q)", id1, id2)
	}
}

func TestDBOpenMigrateAndHealth(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "owl.db")

	db, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	health := db.HealthCheck(ctx)
	if !health.Healthy {
		t.Fatalf("expected healthy DB, got error: %s", health.Error)
	}
	if health.JournalMode != "wal" {
		t.Fatalf("expected WAL journal mode, got %q", health.JournalMode)
	}
	if health.SchemaVersion < 2 {
		t.Fatalf("expected schema version >= 2, got %d", health.SchemaVersion)
	}

	// Verify re-opening is idempotent.
	if err := db.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	db2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("second Open failed: %v", err)
	}
	defer func() { _ = db2.Close() }()

	expectedTables := []string{
		"schema_migrations", "workspaces", "workspace_paths", "sessions",
		"channel_bindings", "session_events", "approvals", "session_l2_grants",
		"memory_chunks", "memory_chunks_fts", "audit_logs", "plugin_kv",
		"app_settings", "background_jobs", "memory_candidates",
	}
	for _, tbl := range expectedTables {
		var name string
		err := db2.Reader().QueryRowContext(ctx,
			`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl,
		).Scan(&name)
		if err != nil {
			t.Fatalf("expected table %q to exist: %v", tbl, err)
		}
	}
}

func TestDBForeignKeysAndFTS5Triggers(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "owl.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	now := time.Now().UnixMilli()
	wsID := NewID()
	_, err = db.Writer().ExecContext(ctx,
		`INSERT INTO workspaces(id, name, description, memory_enabled, memory_storage_mode, created_at, updated_at)
		 VALUES (?, 'Owl', 'Core repo', 1, 'app_data', ?, ?)`, wsID, now, now)
	if err != nil {
		t.Fatalf("insert workspace: %v", err)
	}
	_, err = db.Writer().ExecContext(ctx,
		`INSERT INTO workspace_paths(id, workspace_id, path, readonly, created_at)
		 VALUES (?, ?, '/tmp/owl', 0, ?)`, NewID(), wsID, now)
	if err != nil {
		t.Fatalf("insert workspace_path: %v", err)
	}

	// Deleting workspace must cascade to workspace_paths.
	if _, err := db.Writer().ExecContext(ctx, `DELETE FROM workspaces WHERE id = ?`, wsID); err != nil {
		t.Fatalf("delete workspace: %v", err)
	}
	var cnt int
	if err := db.Reader().QueryRowContext(ctx, `SELECT COUNT(1) FROM workspace_paths WHERE workspace_id = ?`, wsID).Scan(&cnt); err != nil {
		t.Fatalf("count workspace_paths: %v", err)
	}
	if cnt != 0 {
		t.Fatalf("expected ON DELETE CASCADE to remove workspace_paths, got %d", cnt)
	}

	// FTS5 INSERT / UPDATE / DELETE trigger verification.
	chunkID := NewID()
	_, err = db.Writer().ExecContext(ctx, `
		INSERT INTO memory_chunks(id, scope, tier, content, tokenized_text, created_at, updated_at)
		VALUES (?, 'global', 'L2_daily', '飞书审批卡片设计', '飞书 书审 审批 批卡 卡片', ?, ?)
	`, chunkID, now, now)
	if err != nil {
		t.Fatalf("insert memory_chunk: %v", err)
	}

	var matchedID string
	err = db.Reader().QueryRowContext(ctx,
		`SELECT chunk_id FROM memory_chunks_fts WHERE memory_chunks_fts MATCH '审批' ORDER BY bm25(memory_chunks_fts) LIMIT 1`,
	).Scan(&matchedID)
	if err != nil || matchedID != chunkID {
		t.Fatalf("expected FTS5 match %q, got %q (err=%v)", chunkID, matchedID, err)
	}

	// Update tokenized_text and verify old token no longer matches while new token does.
	_, err = db.Writer().ExecContext(ctx,
		`UPDATE memory_chunks SET tokenized_text = '企业 白标 配置' WHERE id = ?`, chunkID)
	if err != nil {
		t.Fatalf("update memory_chunk: %v", err)
	}
	if err := db.Reader().QueryRowContext(ctx,
		`SELECT COUNT(1) FROM memory_chunks_fts WHERE memory_chunks_fts MATCH '审批'`,
	).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("expected old FTS5 token removed, cnt=%d err=%v", cnt, err)
	}
	if err := db.Reader().QueryRowContext(ctx,
		`SELECT COUNT(1) FROM memory_chunks_fts WHERE memory_chunks_fts MATCH '白标'`,
	).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("expected updated FTS5 token matched, cnt=%d err=%v", cnt, err)
	}

	// Delete and verify FTS5 cleanup.
	if _, err := db.Writer().ExecContext(ctx, `DELETE FROM memory_chunks WHERE id = ?`, chunkID); err != nil {
		t.Fatalf("delete memory_chunk: %v", err)
	}
	if err := db.Reader().QueryRowContext(ctx,
		`SELECT COUNT(1) FROM memory_chunks_fts WHERE memory_chunks_fts MATCH '白标'`,
	).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("expected FTS5 entry deleted, cnt=%d err=%v", cnt, err)
	}
}

func TestDBConcurrentReadWriteAndAuditSink(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "owl.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	sink := NewLocalAuditSink(db)
	var wg sync.WaitGroup
	errCh := make(chan error, 40)

	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if err := sink.Record(ctx, sdk.AuditEvent{
				Source:         "agent",
				Action:         "llm.chat",
				Decision:       "allow",
				PayloadSummary: json.RawMessage(fmt.Sprintf(`{"n":%d}`, idx)),
			}); err != nil {
				errCh <- err
			}
		}(i)

		wg.Add(1)
		go func() {
			defer wg.Done()
			var count int
			if err := db.Reader().QueryRowContext(ctx, `SELECT COUNT(1) FROM audit_logs`).Scan(&count); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent db error: %v", err)
	}

	var total int
	if err := db.Reader().QueryRowContext(ctx, `SELECT COUNT(1) FROM audit_logs`).Scan(&total); err != nil {
		t.Fatalf("count audit_logs: %v", err)
	}
	if total != 20 {
		t.Fatalf("expected 20 audit_logs, got %d", total)
	}

	// Settings roundtrip.
	type sample struct{ Enabled bool }
	if err := db.SetSetting(ctx, "feature.test", sample{Enabled: true}); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	var got sample
	ok, err := db.GetSetting(ctx, "feature.test", &got)
	if err != nil || !ok || !got.Enabled {
		t.Fatalf("GetSetting mismatch: ok=%v got=%+v err=%v", ok, got, err)
	}
}

func TestSecretStoreAndMasking(t *testing.T) {
	if svc := KeyringServiceName("Corp Owl 2.0!"); svc != "com.owl.corp-owl-2-0" {
		t.Fatalf("unexpected keyring service name: %q", svc)
	}
	if masked := MaskSecret("sk-1234567890abcdef"); masked != "sk-****cdef" {
		t.Fatalf("unexpected masked secret: %q", masked)
	}
	if masked := MaskSecret("short"); masked != "****" {
		t.Fatalf("unexpected short mask: %q", masked)
	}

	store := NewMemorySecretStore()
	key := ProviderAPIKeyName("openai-default")
	if _, err := store.Get(key); !errors.Is(err, sdk.ErrSecretNotFound) {
		t.Fatalf("expected ErrSecretNotFound, got %v", err)
	}
	if err := store.Set(key, "sk-secret-value"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	val, err := store.Get(key)
	if err != nil || val != "sk-secret-value" {
		t.Fatalf("Get: val=%q err=%v", val, err)
	}
	if err := store.Delete(key); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.Get(key); !errors.Is(err, sdk.ErrSecretNotFound) {
		t.Fatalf("expected ErrSecretNotFound after Delete, got %v", err)
	}
}
