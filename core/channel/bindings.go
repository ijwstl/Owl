package channel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

// Binding maps an external channel chat (e.g., a Desktop window tab or Feishu chat)
// to an active Owl session and optional locally verified IM owner user ID.
type Binding struct {
	ChannelID          string `json:"channel_id"`
	ExternalChatID     string `json:"external_chat_id"`
	SessionID          string `json:"session_id"`
	OwnerChannelUserID string `json:"owner_channel_user_id,omitempty"`
	CreatedAt          int64  `json:"created_at"`
	UpdatedAt          int64  `json:"updated_at"`
}

// BindingStore provides SQLite-backed persistence for channel_bindings.
type BindingStore struct {
	db *storage.DB
}

// NewBindingStore creates a BindingStore backed by storage.DB.
func NewBindingStore(db *storage.DB) *BindingStore {
	return &BindingStore{db: db}
}

// Upsert inserts a new channel binding or updates an existing (channel_id, external_chat_id)
// binding's session_id and updated_at. When b.OwnerChannelUserID is empty on conflict, the
// previously stored owner_channel_user_id is preserved.
func (s *BindingStore) Upsert(ctx context.Context, b Binding) error {
	if s == nil || s.db == nil {
		return errors.New("channel: binding store database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	channelID := strings.TrimSpace(b.ChannelID)
	externalChatID := strings.TrimSpace(b.ExternalChatID)
	sessionID := strings.TrimSpace(b.SessionID)
	ownerUserID := strings.TrimSpace(b.OwnerChannelUserID)

	if channelID == "" {
		return errors.New("channel: channel_id must not be empty")
	}
	if externalChatID == "" {
		return errors.New("channel: external_chat_id must not be empty")
	}
	if sessionID == "" {
		return errors.New("channel: session_id must not be empty")
	}

	now := time.Now().UnixMilli()
	createdAt := b.CreatedAt
	if createdAt <= 0 {
		createdAt = now
	}

	_, err := s.db.Writer().ExecContext(ctx, `
		INSERT INTO channel_bindings(
			channel_id, external_chat_id, session_id, owner_channel_user_id, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(channel_id, external_chat_id) DO UPDATE SET
			session_id = excluded.session_id,
			owner_channel_user_id = CASE
				WHEN excluded.owner_channel_user_id != '' THEN excluded.owner_channel_user_id
				ELSE channel_bindings.owner_channel_user_id
			END,
			updated_at = excluded.updated_at
	`, channelID, externalChatID, sessionID, ownerUserID, createdAt, now)
	if err != nil {
		return fmt.Errorf("channel: upsert binding (%s, %s): %w", channelID, externalChatID, err)
	}
	return nil
}

// Get retrieves the binding for (channelID, externalChatID), returning sdk.ErrNotFound if missing.
func (s *BindingStore) Get(ctx context.Context, channelID, externalChatID string) (*Binding, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("channel: binding store database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	channelID = strings.TrimSpace(channelID)
	externalChatID = strings.TrimSpace(externalChatID)
	if channelID == "" || externalChatID == "" {
		return nil, fmt.Errorf("%w: empty channel binding key", sdk.ErrNotFound)
	}

	row := s.db.Reader().QueryRowContext(ctx, `
		SELECT channel_id, external_chat_id, session_id, owner_channel_user_id, created_at, updated_at
		FROM channel_bindings
		WHERE channel_id = ? AND external_chat_id = ?
	`, channelID, externalChatID)

	b, err := scanBinding(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: binding (%s, %s)", sdk.ErrNotFound, channelID, externalChatID)
	}
	if err != nil {
		return nil, fmt.Errorf("channel: get binding (%s, %s): %w", channelID, externalChatID, err)
	}
	return &b, nil
}

// ListForSession returns all channel bindings currently attached to sessionID,
// ordered deterministically by created_at ASC, channel_id ASC, external_chat_id ASC.
func (s *BindingStore) ListForSession(ctx context.Context, sessionID string) ([]Binding, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("channel: binding store database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return []Binding{}, nil
	}

	rows, err := s.db.Reader().QueryContext(ctx, `
		SELECT channel_id, external_chat_id, session_id, owner_channel_user_id, created_at, updated_at
		FROM channel_bindings
		WHERE session_id = ?
		ORDER BY created_at ASC, channel_id ASC, external_chat_id ASC
	`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("channel: list bindings for session %s: %w", sessionID, err)
	}
	defer func() { _ = rows.Close() }()

	out := []Binding{}
	for rows.Next() {
		b, scanErr := scanBinding(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("channel: scan binding: %w", scanErr)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("channel: iterate bindings for session %s: %w", sessionID, err)
	}
	return out, nil
}

// ListByChannel returns all bindings registered for channelID (or all bindings when channelID is empty).
func (s *BindingStore) ListByChannel(ctx context.Context, channelID string) ([]Binding, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("channel: binding store database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	channelID = strings.TrimSpace(channelID)
	var (
		rows *sql.Rows
		err  error
	)
	if channelID == "" {
		rows, err = s.db.Reader().QueryContext(ctx, `
			SELECT channel_id, external_chat_id, session_id, owner_channel_user_id, created_at, updated_at
			FROM channel_bindings
			ORDER BY updated_at DESC, channel_id ASC, external_chat_id ASC
		`)
	} else {
		rows, err = s.db.Reader().QueryContext(ctx, `
			SELECT channel_id, external_chat_id, session_id, owner_channel_user_id, created_at, updated_at
			FROM channel_bindings
			WHERE channel_id = ?
			ORDER BY updated_at DESC, external_chat_id ASC
		`, channelID)
	}
	if err != nil {
		return nil, fmt.Errorf("channel: list bindings for channel %s: %w", channelID, err)
	}
	defer func() { _ = rows.Close() }()

	out := []Binding{}
	for rows.Next() {
		b, scanErr := scanBinding(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("channel: scan binding: %w", scanErr)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("channel: iterate bindings for channel %s: %w", channelID, err)
	}
	return out, nil
}

// SetOwner updates owner_channel_user_id for an existing (channelID, externalChatID) binding.
// Returns sdk.ErrNotFound if the binding does not exist.
func (s *BindingStore) SetOwner(ctx context.Context, channelID, externalChatID, ownerUserID string) error {
	if s == nil || s.db == nil {
		return errors.New("channel: binding store database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	channelID = strings.TrimSpace(channelID)
	externalChatID = strings.TrimSpace(externalChatID)
	ownerUserID = strings.TrimSpace(ownerUserID)
	if channelID == "" || externalChatID == "" {
		return fmt.Errorf("%w: empty channel binding key", sdk.ErrNotFound)
	}

	now := time.Now().UnixMilli()
	res, err := s.db.Writer().ExecContext(ctx, `
		UPDATE channel_bindings
		SET owner_channel_user_id = ?, updated_at = ?
		WHERE channel_id = ? AND external_chat_id = ?
	`, ownerUserID, now, channelID, externalChatID)
	if err != nil {
		return fmt.Errorf("channel: set owner for (%s, %s): %w", channelID, externalChatID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("channel: set owner rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: binding (%s, %s)", sdk.ErrNotFound, channelID, externalChatID)
	}
	return nil
}

// Delete removes the binding for (channelID, externalChatID), returning sdk.ErrNotFound if missing.
func (s *BindingStore) Delete(ctx context.Context, channelID, externalChatID string) error {
	if s == nil || s.db == nil {
		return errors.New("channel: binding store database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	channelID = strings.TrimSpace(channelID)
	externalChatID = strings.TrimSpace(externalChatID)
	if channelID == "" || externalChatID == "" {
		return fmt.Errorf("%w: empty channel binding key", sdk.ErrNotFound)
	}

	res, err := s.db.Writer().ExecContext(ctx, `
		DELETE FROM channel_bindings
		WHERE channel_id = ? AND external_chat_id = ?
	`, channelID, externalChatID)
	if err != nil {
		return fmt.Errorf("channel: delete binding (%s, %s): %w", channelID, externalChatID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("channel: delete binding rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: binding (%s, %s)", sdk.ErrNotFound, channelID, externalChatID)
	}
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanBinding(s rowScanner) (Binding, error) {
	var b Binding
	err := s.Scan(
		&b.ChannelID,
		&b.ExternalChatID,
		&b.SessionID,
		&b.OwnerChannelUserID,
		&b.CreatedAt,
		&b.UpdatedAt,
	)
	if err != nil {
		return Binding{}, err
	}
	return b, nil
}
