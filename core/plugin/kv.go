package plugin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/owl-agent/owl/core/storage"
)

// KVEntry is a single key-value entry stored in the isolated plugin_kv table.
type KVEntry struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	UpdatedAt int64           `json:"updated_at"`
}

// KVStore provides strictly namespace-isolated persistent JSON storage per plugin_id.
type KVStore struct {
	db *storage.DB
}

func NewKVStore(db *storage.DB) *KVStore {
	return &KVStore{db: db}
}

func (s *KVStore) Get(ctx context.Context, pluginID, key string) (json.RawMessage, bool, error) {
	if s.db == nil {
		return nil, false, errors.New("plugin kv: db not initialized")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, false, errors.New("plugin kv: key must not be empty")
	}
	var raw string
	err := s.db.Reader().QueryRowContext(ctx, `
		SELECT value_json FROM plugin_kv WHERE plugin_id = ? AND key = ?
	`, pluginID, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("plugin kv get: %w", err)
	}
	return json.RawMessage(raw), true, nil
}

func (s *KVStore) Set(ctx context.Context, pluginID, key string, value any) error {
	if s.db == nil {
		return errors.New("plugin kv: db not initialized")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("plugin kv: key must not be empty")
	}
	if len(key) > 256 {
		return errors.New("plugin kv: key exceeds 256 bytes")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("plugin kv marshal: %w", err)
	}
	if len(raw) > 256*1024 {
		return errors.New("plugin kv: value exceeds 256KB limit")
	}
	_, err = s.db.Writer().ExecContext(ctx, `
		INSERT INTO plugin_kv(plugin_id, key, value_json, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(plugin_id, key) DO UPDATE SET
			value_json = excluded.value_json,
			updated_at = excluded.updated_at
	`, pluginID, key, string(raw), time.Now().UnixMilli())
	return err
}

func (s *KVStore) Delete(ctx context.Context, pluginID, key string) error {
	if s.db == nil {
		return errors.New("plugin kv: db not initialized")
	}
	_, err := s.db.Writer().ExecContext(ctx, `
		DELETE FROM plugin_kv WHERE plugin_id = ? AND key = ?
	`, pluginID, strings.TrimSpace(key))
	return err
}

func (s *KVStore) List(ctx context.Context, pluginID string) ([]KVEntry, error) {
	if s.db == nil {
		return nil, errors.New("plugin kv: db not initialized")
	}
	rows, err := s.db.Reader().QueryContext(ctx, `
		SELECT key, value_json, updated_at
		FROM plugin_kv
		WHERE plugin_id = ?
		ORDER BY key ASC
	`, pluginID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]KVEntry, 0)
	for rows.Next() {
		var e KVEntry
		var raw string
		if err := rows.Scan(&e.Key, &raw, &e.UpdatedAt); err != nil {
			return nil, err
		}
		e.Value = json.RawMessage(raw)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *KVStore) PurgePlugin(ctx context.Context, pluginID string) error {
	if s.db == nil {
		return nil
	}
	_, err := s.db.Writer().ExecContext(ctx, `DELETE FROM plugin_kv WHERE plugin_id = ?`, pluginID)
	return err
}
