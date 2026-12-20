package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os/user"
	"strings"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

// EnsureLocalUser guarantees that a local user identity row (is_local = 1) exists in `users`.
// On first startup it generates a stable `local_<ulid>` user_id seeded from the OS username.
func (d *DB) EnsureLocalUser(ctx context.Context) (*sdk.UserProfile, error) {
	if d == nil || d.writer == nil {
		return nil, errors.New("storage: db writer is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	row := d.writer.QueryRowContext(ctx, `
		SELECT user_id, auth_provider, external_subject, user_name, display_name,
		       email, department, avatar_url, is_local, last_login_at, created_at, updated_at
		FROM users
		WHERE is_local = 1
		ORDER BY updated_at DESC
		LIMIT 1
	`)
	existing, err := scanUserProfile(row)
	if err == nil {
		return &existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("storage: query local user: %w", err)
	}

	userName, displayName := detectDefaultOSUser()
	now := time.Now().UnixMilli()
	profile := sdk.UserProfile{
		UserID:       "local_" + strings.ToLower(NewID()),
		AuthProvider: "local",
		UserName:     userName,
		DisplayName:  displayName,
		IsLocal:      true,
		LastLoginAt:  now,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	if _, err := d.writer.ExecContext(ctx, `
		INSERT INTO users(
			user_id, auth_provider, external_subject, user_name, display_name,
			email, department, avatar_url, is_local, last_login_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?)
	`,
		profile.UserID,
		profile.AuthProvider,
		profile.ExternalSubject,
		profile.UserName,
		profile.DisplayName,
		profile.Email,
		profile.Department,
		profile.AvatarURL,
		profile.LastLoginAt,
		profile.CreatedAt,
		profile.UpdatedAt,
	); err != nil {
		return nil, fmt.Errorf("storage: insert default local user: %w", err)
	}
	return &profile, nil
}

// GetLocalUser returns the currently active local user profile (is_local = 1), seeding one if missing.
func (d *DB) GetLocalUser(ctx context.Context) (*sdk.UserProfile, error) {
	if d == nil || d.reader == nil {
		return nil, errors.New("storage: db reader is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	row := d.reader.QueryRowContext(ctx, `
		SELECT user_id, auth_provider, external_subject, user_name, display_name,
		       email, department, avatar_url, is_local, last_login_at, created_at, updated_at
		FROM users
		WHERE is_local = 1
		ORDER BY updated_at DESC
		LIMIT 1
	`)
	profile, err := scanUserProfile(row)
	if errors.Is(err, sql.ErrNoRows) {
		return d.EnsureLocalUser(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get local user: %w", err)
	}
	return &profile, nil
}

// GetUser retrieves any user profile (local or cached remote colleague) by user_id.
func (d *DB) GetUser(ctx context.Context, userID string) (*sdk.UserProfile, error) {
	if d == nil || d.reader == nil {
		return nil, errors.New("storage: db reader is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, fmt.Errorf("%w: empty user_id", sdk.ErrNotFound)
	}
	row := d.reader.QueryRowContext(ctx, `
		SELECT user_id, auth_provider, external_subject, user_name, display_name,
		       email, department, avatar_url, is_local, last_login_at, created_at, updated_at
		FROM users
		WHERE user_id = ?
	`, userID)
	profile, err := scanUserProfile(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: user %s", sdk.ErrNotFound, userID)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get user %s: %w", userID, err)
	}
	return &profile, nil
}

// UpsertLocalUser updates or switches the active local user identity (e.g. profile edit or SSO login).
func (d *DB) UpsertLocalUser(ctx context.Context, profile sdk.UserProfile) (*sdk.UserProfile, error) {
	if d == nil || d.writer == nil {
		return nil, errors.New("storage: db writer is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	current, _ := d.EnsureLocalUser(ctx)
	profile.UserID = strings.TrimSpace(profile.UserID)
	if profile.UserID == "" {
		if current != nil {
			profile.UserID = current.UserID
		} else {
			profile.UserID = "local_" + strings.ToLower(NewID())
		}
	}
	profile.AuthProvider = normalizeAuthProvider(profile.AuthProvider)
	profile.UserName = strings.TrimSpace(profile.UserName)
	profile.DisplayName = strings.TrimSpace(profile.DisplayName)
	if profile.UserName == "" && current != nil {
		profile.UserName = current.UserName
	}
	if profile.UserName == "" {
		profile.UserName = "owl-user"
	}
	if profile.DisplayName == "" {
		profile.DisplayName = profile.UserName
	}
	profile.Email = strings.TrimSpace(profile.Email)
	profile.Department = strings.TrimSpace(profile.Department)
	profile.AvatarURL = strings.TrimSpace(profile.AvatarURL)
	profile.ExternalSubject = strings.TrimSpace(profile.ExternalSubject)

	now := time.Now().UnixMilli()
	if profile.CreatedAt == 0 {
		profile.CreatedAt = now
	}
	profile.UpdatedAt = now
	if profile.LastLoginAt == 0 {
		profile.LastLoginAt = now
	}

	tx, err := d.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("storage: begin upsert local user tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `UPDATE users SET is_local = 0 WHERE is_local = 1 AND user_id != ?`, profile.UserID); err != nil {
		return nil, fmt.Errorf("storage: clear previous local user flag: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO users(
			user_id, auth_provider, external_subject, user_name, display_name,
			email, department, avatar_url, is_local, last_login_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			auth_provider = excluded.auth_provider,
			external_subject = excluded.external_subject,
			user_name = excluded.user_name,
			display_name = excluded.display_name,
			email = excluded.email,
			department = excluded.department,
			avatar_url = excluded.avatar_url,
			is_local = 1,
			last_login_at = excluded.last_login_at,
			updated_at = excluded.updated_at
	`,
		profile.UserID,
		profile.AuthProvider,
		profile.ExternalSubject,
		profile.UserName,
		profile.DisplayName,
		profile.Email,
		profile.Department,
		profile.AvatarURL,
		profile.LastLoginAt,
		profile.CreatedAt,
		profile.UpdatedAt,
	); err != nil {
		return nil, fmt.Errorf("storage: upsert local user %s: %w", profile.UserID, err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("storage: commit local user: %w", err)
	}
	return d.GetUser(ctx, profile.UserID)
}

// UpsertRemoteUser caches a remote colleague's user card in `users` without disturbing `is_local = 1`.
func (d *DB) UpsertRemoteUser(ctx context.Context, profile sdk.UserProfile) (*sdk.UserProfile, error) {
	if d == nil || d.writer == nil {
		return nil, errors.New("storage: db writer is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	profile.UserID = strings.TrimSpace(profile.UserID)
	if profile.UserID == "" {
		return nil, errors.New("storage: remote user_id must not be empty")
	}
	profile.AuthProvider = normalizeAuthProvider(profile.AuthProvider)
	profile.UserName = strings.TrimSpace(profile.UserName)
	profile.DisplayName = strings.TrimSpace(profile.DisplayName)
	if profile.UserName == "" {
		profile.UserName = profile.UserID
	}
	if profile.DisplayName == "" {
		profile.DisplayName = profile.UserName
	}
	now := time.Now().UnixMilli()
	if profile.CreatedAt == 0 {
		profile.CreatedAt = now
	}
	profile.UpdatedAt = now

	_, err := d.writer.ExecContext(ctx, `
		INSERT INTO users(
			user_id, auth_provider, external_subject, user_name, display_name,
			email, department, avatar_url, is_local, last_login_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			auth_provider = CASE WHEN users.is_local = 1 THEN users.auth_provider ELSE excluded.auth_provider END,
			user_name = CASE WHEN users.is_local = 1 THEN users.user_name ELSE excluded.user_name END,
			display_name = CASE WHEN users.is_local = 1 THEN users.display_name ELSE excluded.display_name END,
			email = CASE WHEN users.is_local = 1 THEN users.email ELSE excluded.email END,
			department = CASE WHEN users.is_local = 1 THEN users.department ELSE excluded.department END,
			avatar_url = CASE WHEN users.is_local = 1 THEN users.avatar_url ELSE excluded.avatar_url END,
			updated_at = excluded.updated_at
	`,
		profile.UserID,
		profile.AuthProvider,
		strings.TrimSpace(profile.ExternalSubject),
		profile.UserName,
		profile.DisplayName,
		strings.TrimSpace(profile.Email),
		strings.TrimSpace(profile.Department),
		strings.TrimSpace(profile.AvatarURL),
		profile.CreatedAt,
		profile.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("storage: upsert remote user %s: %w", profile.UserID, err)
	}
	return d.GetUser(ctx, profile.UserID)
}

func normalizeAuthProvider(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "oidc", "ldap", "custom":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "local"
	}
}

func detectDefaultOSUser() (userName, displayName string) {
	if u, err := user.Current(); err == nil && u != nil {
		un := strings.TrimSpace(u.Username)
		if idx := strings.LastIndex(un, `\`); idx >= 0 {
			un = un[idx+1:]
		}
		dn := strings.TrimSpace(u.Name)
		if un != "" {
			userName = un
		}
		if dn != "" {
			displayName = dn
		}
	}
	if userName == "" {
		userName = "owl-user"
	}
	if displayName == "" {
		displayName = userName
	}
	return userName, displayName
}

func scanUserProfile(s runtimeScanner) (sdk.UserProfile, error) {
	var (
		p       sdk.UserProfile
		isLocal int
	)
	if err := s.Scan(
		&p.UserID,
		&p.AuthProvider,
		&p.ExternalSubject,
		&p.UserName,
		&p.DisplayName,
		&p.Email,
		&p.Department,
		&p.AvatarURL,
		&isLocal,
		&p.LastLoginAt,
		&p.CreatedAt,
		&p.UpdatedAt,
	); err != nil {
		return sdk.UserProfile{}, err
	}
	p.IsLocal = isLocal != 0
	return p, nil
}
