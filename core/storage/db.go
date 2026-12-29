package storage

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// DB manages pure-Go SQLite storage with a dedicated writer connection and
// concurrent reader pool under WAL mode.
type DB struct {
	path   string
	writer *sql.DB
	reader *sql.DB
}

// HealthReport summarizes SQLite database health for diagnostics exports.
type HealthReport struct {
	Path          string `json:"path"`
	JournalMode   string `json:"journal_mode"`
	SchemaVersion int    `json:"schema_version"`
	SizeBytes     int64  `json:"size_bytes"`
	Healthy       bool   `json:"healthy"`
	Error         string `json:"error,omitempty"`
}

// DefaultDataDir returns the OS-standard persistent data directory for Owl.
func DefaultDataDir(appName string) (string, error) {
	if envDir := strings.TrimSpace(os.Getenv("OWL_DATA_DIR")); envDir != "" {
		return envDir, nil
	}
	if appName == "" {
		appName = "Owl"
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", appName), nil
	case "windows":
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, appName), nil
		}
		return filepath.Join(home, "AppData", "Roaming", appName), nil
	default: // Linux / BSD
		if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
			return filepath.Join(xdg, strings.ToLower(appName)), nil
		}
		return filepath.Join(home, ".local", "share", strings.ToLower(appName)), nil
	}
}

// Open initializes the SQLite database at dbPath, configures WAL + PRAGMAs,
// and applies all embedded migrations idempotently.
func Open(ctx context.Context, dbPath string) (*DB, error) {
	if dbPath == "" {
		return nil, fmt.Errorf("dbPath must not be empty")
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("create db directory: %w", err)
	}

	dsn := buildDSN(dbPath, false)
	writer, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite writer: %w", err)
	}
	// Single writer connection prevents SQLITE_BUSY under concurrent Go goroutines.
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)
	writer.SetConnMaxLifetime(0)

	if err := applyPragmas(ctx, writer); err != nil {
		_ = writer.Close()
		return nil, err
	}

	d := &DB{
		path:   dbPath,
		writer: writer,
	}

	if err := d.migrate(ctx); err != nil {
		_ = writer.Close()
		return nil, err
	}
	if err := d.EnsureBuiltinRuntimes(ctx); err != nil {
		_ = writer.Close()
		return nil, err
	}
	if _, err := d.EnsureLocalUser(ctx); err != nil {
		_ = writer.Close()
		return nil, err
	}

	readDSN := buildDSN(dbPath, true)
	reader, err := sql.Open("sqlite", readDSN)
	if err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("open sqlite reader: %w", err)
	}
	readerConns := runtime.NumCPU()
	if readerConns < 8 {
		readerConns = 8
	}
	if readerConns > 16 {
		readerConns = 16
	}
	// WAL concurrent reader pool. Callers MUST still scan and close *sql.Rows
	// before issuing any follow-up Reader() queries to avoid pool starvation.
	reader.SetMaxOpenConns(readerConns)
	reader.SetMaxIdleConns(readerConns)
	reader.SetConnMaxLifetime(0)

	d.reader = reader
	return d, nil
}

func buildDSN(dbPath string, readOnly bool) string {
	params := []string{
		"_pragma=journal_mode(WAL)",
		"_pragma=synchronous(NORMAL)",
		"_pragma=foreign_keys(ON)",
		"_pragma=busy_timeout(5000)",
		"_pragma=temp_store(MEMORY)",
	}
	if readOnly {
		params = append(params, "mode=ro")
	}
	escapedPath := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(filepath.ToSlash(dbPath))
	return fmt.Sprintf("file:%s?%s", escapedPath, strings.Join(params, "&"))
}

func applyPragmas(ctx context.Context, db *sql.DB) error {
	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA synchronous = NORMAL;",
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA temp_store = MEMORY;",
	}
	for _, p := range pragmas {
		if _, err := db.ExecContext(ctx, p); err != nil {
			return fmt.Errorf("apply pragma %q: %w", p, err)
		}
	}
	return nil
}

func (d *DB) migrate(ctx context.Context) error {
	if _, err := d.writer.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			applied_at INTEGER NOT NULL
		);`); err != nil {
		return fmt.Errorf("ensure schema_migrations: %w", err)
	}

	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("read embedded migrations: %w", err)
	}

	type migration struct {
		version int
		name    string
	}
	var list []migration
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		prefix := strings.SplitN(e.Name(), "_", 2)[0]
		v, err := strconv.Atoi(prefix)
		if err != nil {
			return fmt.Errorf("invalid migration filename %q: %w", e.Name(), err)
		}
		list = append(list, migration{version: v, name: e.Name()})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].version < list[j].version })

	for _, m := range list {
		var exists int
		err := d.writer.QueryRowContext(ctx, `SELECT COUNT(1) FROM schema_migrations WHERE version = ?`, m.version).Scan(&exists)
		if err != nil {
			return fmt.Errorf("check migration %d: %w", m.version, err)
		}
		if exists > 0 {
			continue
		}

		rawSQL, err := migrationsFS.ReadFile(filepath.ToSlash(filepath.Join("migrations", m.name)))
		if err != nil {
			return fmt.Errorf("read migration %s: %w", m.name, err)
		}

		tx, err := d.writer.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin migration %d tx: %w", m.version, err)
		}
		if _, err := tx.ExecContext(ctx, string(rawSQL)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("exec migration %s: %w", m.name, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)`,
			m.version, time.Now().UnixMilli(),
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %d: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %d: %w", m.version, err)
		}
	}
	return nil
}

// Writer returns the serialized write database handle.
func (d *DB) Writer() *sql.DB { return d.writer }

// Reader returns the concurrent read-only database handle.
func (d *DB) Reader() *sql.DB { return d.reader }

// Path returns the filesystem path of the SQLite database file.
func (d *DB) Path() string { return d.path }

// Close gracefully closes both reader and writer pools.
func (d *DB) Close() error {
	var firstErr error
	if d.reader != nil {
		if err := d.reader.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if d.writer != nil {
		if err := d.writer.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// HealthCheck inspects WAL mode, schema version, and file size.
func (d *DB) HealthCheck(ctx context.Context) HealthReport {
	rep := HealthReport{Path: d.path}
	if err := d.reader.QueryRowContext(ctx, `PRAGMA journal_mode;`).Scan(&rep.JournalMode); err != nil {
		rep.Error = err.Error()
		return rep
	}
	if err := d.reader.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&rep.SchemaVersion); err != nil {
		rep.Error = err.Error()
		return rep
	}
	if info, err := os.Stat(d.path); err == nil {
		rep.SizeBytes = info.Size()
	}
	rep.Healthy = true
	return rep
}

// SetSetting stores a JSON-encoded non-sensitive preference in app_settings.
func (d *DB) SetSetting(ctx context.Context, key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("marshal setting %q: %w", key, err)
	}
	_, err = d.writer.ExecContext(ctx, `
		INSERT INTO app_settings(key, value_json, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at
	`, key, string(raw), time.Now().UnixMilli())
	return err
}

// GetSetting retrieves a JSON-encoded preference from app_settings.
func (d *DB) GetSetting(ctx context.Context, key string, dst any) (bool, error) {
	var raw string
	err := d.reader.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key = ?`, key).Scan(&raw)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		return false, fmt.Errorf("unmarshal setting %q: %w", key, err)
	}
	return true, nil
}

// LocalAuditSink implements sdk.AuditSink backed by the local SQLite audit_logs table.
type LocalAuditSink struct {
	db *DB
}

// NewLocalAuditSink creates a SQLite-backed AuditSink.
func NewLocalAuditSink(db *DB) *LocalAuditSink {
	return &LocalAuditSink{db: db}
}

// Record persists an AuditEvent into audit_logs.
func (s *LocalAuditSink) Record(ctx context.Context, event sdk.AuditEvent) error {
	if event.ID == "" {
		event.ID = NewID()
	}
	if event.Actor == "" {
		event.Actor = "local"
	}
	if event.CreatedAt == 0 {
		event.CreatedAt = time.Now().UnixMilli()
	}
	summary := string(event.PayloadSummary)
	if summary == "" {
		summary = "{}"
	}
	_, err := s.db.writer.ExecContext(ctx, `
		INSERT INTO audit_logs(id, actor, source, session_id, action, decision, payload_summary, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, event.ID, event.Actor, event.Source, event.SessionID, event.Action, event.Decision, summary, event.CreatedAt)
	return err
}
