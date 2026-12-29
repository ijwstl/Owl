package lanroom

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

// RoomRecord mirrors a persisted row from `group_rooms`.
type RoomRecord struct {
	RoomID          string `json:"room_id"`
	Scope           string `json:"scope"` // "local" | "lan"
	Role            string `json:"role"`  // "host" | "peer"
	RoomName        string `json:"room_name"`
	WorkspaceID     string `json:"workspace_id"`
	WorkspaceName   string `json:"workspace_name,omitempty"`
	AnchorSessionID string `json:"anchor_session_id"`
	LocalUserID     string `json:"local_user_id"`
	HubURL          string `json:"hub_url"`
	JoinTokenRef    string `json:"-"`
	ActiveTopicID   string `json:"active_topic_id"`
	BoardRev        int64  `json:"board_rev"`
	AutoHopsPaused  bool   `json:"auto_hops_paused"`
	MaxAutoHops     int    `json:"max_auto_hops"`
	LatestSeq       int64  `json:"latest_seq"`
	Status          string `json:"status"` // "active" | "disconnected" | "ended"
	Connected       bool   `json:"connected"`
	InviteLink               string `json:"invite_link,omitempty"`
	SeatCount                int    `json:"seat_count,omitempty"`
	LocalSeatCount           int    `json:"local_seat_count,omitempty"`
	BusySeatCount            int    `json:"busy_seat_count,omitempty"`
	WaitingApprovalSeatCount int    `json:"waiting_approval_seat_count,omitempty"`
	CreatedAt                int64  `json:"created_at"`
	UpdatedAt                int64  `json:"updated_at"`
}

// SeatRecord mirrors a persisted row from `group_seats` (combining public SeatCard + local/controller fields).
type SeatRecord struct {
	RoomID               string `json:"room_id"`
	SeatID               string `json:"seat_id"`
	TrustMode            string `json:"trust_mode"` // "local" | "managed_fleet" | "colleague_peer"
	HostID               string `json:"host_id"`    // "local" | remote_hosts.id | ""
	UserID               string `json:"user_id"`
	UserName             string `json:"user_name"`
	DisplayName          string `json:"display_name"`
	AgentHandle          string `json:"agent_handle"`
	RoleHint             string `json:"role_hint,omitempty"`
	ProjectName          string `json:"project_name"`
	ProjectSummary       string `json:"project_summary,omitempty"`
	RuntimeLabel         string `json:"runtime_label,omitempty"`
	AccessMode           string `json:"access_mode"` // "readwrite" | "readonly"
	State                string `json:"state"`
	ExecSessionID        string `json:"exec_session_id,omitempty"`
	RemoteSessionID      string `json:"remote_session_id,omitempty"`
	LocalRuntimeID       string `json:"local_runtime_id,omitempty"`
	LocalModelOverride   string `json:"local_model_override,omitempty"`
	ApprovalPolicy       string `json:"approval_policy"`
	LastDeliveredSeq     int64  `json:"last_delivered_seq"`
	LastInjectedBoardRev int64  `json:"last_injected_board_rev"`
	LastSeenAt           int64  `json:"last_seen_at"`
	CreatedAt            int64  `json:"created_at"`
	ContextUsedTokens    int    `json:"context_used_tokens,omitempty"`
	ContextMaxTokens     int    `json:"context_max_tokens,omitempty"`
	CachedPromptTokens   int    `json:"cached_prompt_tokens,omitempty"`
}

// ToCard converts a persisted SeatRecord into a sanitized public SeatCard (never exposes local IDs/paths).
func (s SeatRecord) ToCard() SeatCard {
	return SanitizeSeatCard(SeatCard{
		SeatID: s.SeatID,
		User: UserCard{
			UserID:      s.UserID,
			UserName:    s.UserName,
			DisplayName: s.DisplayName,
		},
		AgentHandle:    s.AgentHandle,
		RoleHint:       s.RoleHint,
		ProjectName:    s.ProjectName,
		ProjectSummary: s.ProjectSummary,
		RuntimeLabel:   s.RuntimeLabel,
		AccessMode:     s.AccessMode,
		State:          s.State,
		LastSeenAt:     s.LastSeenAt,
	})
}

// SeatTopicSessionRecord persists a non-destructive per-seat, per-topic execution session snapshot.
type SeatTopicSessionRecord struct {
	RoomID               string `json:"room_id"`
	SeatID               string `json:"seat_id"`
	TopicID              string `json:"topic_id"`
	ExecSessionID        string `json:"exec_session_id"`
	RemoteSessionID      string `json:"remote_session_id,omitempty"`
	LastDeliveredSeq     int64  `json:"last_delivered_seq"`
	LastInjectedBoardRev int64  `json:"last_injected_board_rev"`
	CreatedAt            int64  `json:"created_at"`
	UpdatedAt            int64  `json:"updated_at"`
}

// PendingDraft holds an outbound Agent reply waiting for its owner's confirmation before posting.
type PendingDraft struct {
	ID            string   `json:"id"`
	RoomID        string   `json:"room_id"`
	SeatID        string   `json:"seat_id"`
	AgentHandle   string   `json:"agent_handle"`
	SessionID     string   `json:"session_id"`
	TopicID       string   `json:"topic_id"`
	TriggerSeq    int64    `json:"trigger_seq"`
	TriggerSender string   `json:"trigger_sender"`
	HopCount      int      `json:"hop_count"`
	Content       string   `json:"content"`
	Reason        string   `json:"reason"` // "ask_policy" | "cross_human_mutated"
	MutatedLocal  bool     `json:"mutated_local"`
	Mentions      []string `json:"mentions,omitempty"`
	CreatedAt     int64    `json:"created_at"`
}

// PendingTask holds an inbound @mention trigger waiting for local owner confirmation in `ask` mode.
type PendingTask struct {
	ID          string      `json:"id"`
	RoomID      string      `json:"room_id"`
	SeatID      string      `json:"seat_id"`
	AgentHandle string      `json:"agent_handle"`
	SessionID   string      `json:"session_id"`
	Message     RoomMessage `json:"message"`
	CreatedAt   int64       `json:"created_at"`
}

// RoomDetailView aggregates complete room state for the desktop/web UI.
type RoomDetailView struct {
	Room          RoomRecord     `json:"room"`
	Participants  []UserCard     `json:"participants"`
	Seats         []SeatRecord   `json:"seats"`
	Topics        []TopicRecord  `json:"topics"`
	BoardItems    []BoardItem    `json:"board_items"`
	Messages      []RoomMessage  `json:"messages"`
	PendingDrafts []PendingDraft `json:"pending_drafts"`
	PendingTasks  []PendingTask  `json:"pending_tasks"`
}

// HubPersistenceStore abstracts room state persistence for RoomHub so Host mode backs directly onto
// SQLite (surviving restarts & >1000 message catch-ups) while future owl-relay can stay lightweight.
type HubPersistenceStore interface {
	SaveMessage(ctx context.Context, msg RoomMessage) error
	ListMessagesAfter(ctx context.Context, roomID string, afterSeq int64) ([]RoomMessage, error)
	SaveBoardSnapshot(ctx context.Context, roomID string, boardRev int64, items []BoardItem) error
	SaveTopicSnapshot(ctx context.Context, roomID string, activeTopicID string, topics []TopicRecord) error
	UpdateRoomControlState(ctx context.Context, roomID string, autoHopsPaused bool, maxAutoHops int) error
}

// ---------------------------------------------------------------------------
// SQLite persistence helpers on Manager
// ---------------------------------------------------------------------------

func (m *Manager) insertRoom(ctx context.Context, rec RoomRecord) error {
	pausedInt := 0
	if rec.AutoHopsPaused {
		pausedInt = 1
	}
	_, err := m.db.Writer().ExecContext(ctx, `
		INSERT INTO group_rooms(
			room_id, scope, role, room_name, workspace_id, anchor_session_id,
			local_user_id, hub_url, join_token_ref, active_topic_id,
			board_rev, auto_hops_paused, max_auto_hops, latest_seq, status,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		rec.RoomID, rec.Scope, rec.Role, rec.RoomName, rec.WorkspaceID, rec.AnchorSessionID,
		rec.LocalUserID, rec.HubURL, rec.JoinTokenRef, rec.ActiveTopicID,
		rec.BoardRev, pausedInt, rec.MaxAutoHops, rec.LatestSeq, rec.Status,
		rec.CreatedAt, rec.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("lanroom: insert group_room: %w", err)
	}
	return nil
}

func (m *Manager) scanRoomRow(scanner interface{ Scan(dest ...any) error }) (*RoomRecord, error) {
	var (
		r         RoomRecord
		pausedInt int
	)
	err := scanner.Scan(
		&r.RoomID, &r.Scope, &r.Role, &r.RoomName, &r.WorkspaceID, &r.AnchorSessionID,
		&r.LocalUserID, &r.HubURL, &r.JoinTokenRef, &r.ActiveTopicID,
		&r.BoardRev, &pausedInt, &r.MaxAutoHops, &r.LatestSeq, &r.Status,
		&r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	r.AutoHopsPaused = pausedInt != 0
	return &r, nil
}

const roomSelectCols = `
	room_id, scope, role, room_name, workspace_id, anchor_session_id,
	local_user_id, hub_url, join_token_ref, active_topic_id,
	board_rev, auto_hops_paused, max_auto_hops, latest_seq, status,
	created_at, updated_at
`

func (m *Manager) GetRoom(ctx context.Context, roomID string) (*RoomRecord, error) {
	if m.db == nil {
		return nil, errors.New("lanroom: db not initialized")
	}
	row := m.db.Reader().QueryRowContext(ctx, `SELECT `+roomSelectCols+` FROM group_rooms WHERE room_id = ?`, strings.TrimSpace(roomID))
	rec, err := m.scanRoomRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: room %s", sdk.ErrNotFound, roomID)
	}
	if err != nil {
		return nil, err
	}
	m.hydrateRoomRecord(ctx, rec)
	return rec, nil
}

func (m *Manager) GetRoomBySessionID(ctx context.Context, sessionID string) (*RoomRecord, error) {
	if m.db == nil {
		return nil, errors.New("lanroom: db not initialized")
	}
	sid := strings.TrimSpace(sessionID)
	// Support lookup by anchor_session_id OR by any seat's exec_session_id (including historical topic sessions).
	row := m.db.Reader().QueryRowContext(ctx, `SELECT `+roomSelectCols+` FROM group_rooms WHERE anchor_session_id = ?`, sid)
	rec, err := m.scanRoomRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		var roomID string
		err2 := m.db.Reader().QueryRowContext(ctx, `
			SELECT room_id FROM group_seats WHERE exec_session_id = ?
			UNION
			SELECT room_id FROM group_seat_topic_sessions WHERE exec_session_id = ?
			LIMIT 1
		`, sid, sid).Scan(&roomID)
		if errors.Is(err2, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: room for session %s", sdk.ErrNotFound, sid)
		}
		if err2 != nil {
			return nil, err2
		}
		return m.GetRoom(ctx, roomID)
	}
	if err != nil {
		return nil, err
	}
	m.hydrateRoomRecord(ctx, rec)
	return rec, nil
}

func (m *Manager) ListRooms(ctx context.Context) ([]RoomRecord, error) {
	if m.db == nil {
		return []RoomRecord{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := m.db.Reader().QueryContext(ctx, `SELECT `+roomSelectCols+` FROM group_rooms ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}

	out := make([]RoomRecord, 0)
	for rows.Next() {
		rec, scanErr := m.scanRoomRow(rows)
		if scanErr != nil {
			_ = rows.Close()
			return nil, scanErr
		}
		out = append(out, *rec)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	// Close cursor BEFORE issuing any follow-up Reader() queries to prevent
	// SQLite reader connection pool starvation/deadlock under concurrency.
	_ = rows.Close()

	if len(out) == 0 {
		return out, nil
	}

	wsNames := make(map[string]string)
	if wsRows, wsErr := m.db.Reader().QueryContext(ctx, `SELECT id, name FROM workspaces`); wsErr == nil {
		for wsRows.Next() {
			var id, name string
			if wsRows.Scan(&id, &name) == nil {
				wsNames[id] = name
			}
		}
		_ = wsRows.Close()
	}

	type seatAgg struct {
		total   int
		local   int
		busy    int
		waiting int
	}
	seatCounts := make(map[string]seatAgg, len(out))
	if seatRows, seatErr := m.db.Reader().QueryContext(ctx, `
		SELECT
			room_id,
			COUNT(1),
			COALESCE(SUM(CASE WHEN trust_mode = 'local' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN state = 'thinking' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN state IN ('waiting_approval', 'draft_pending') THEN 1 ELSE 0 END), 0)
		FROM group_seats
		GROUP BY room_id
	`); seatErr == nil {
		for seatRows.Next() {
			var roomID string
			var agg seatAgg
			if seatRows.Scan(&roomID, &agg.total, &agg.local, &agg.busy, &agg.waiting) == nil {
				seatCounts[roomID] = agg
			}
		}
		_ = seatRows.Close()
	}

	hostName := ""
	for i := range out {
		if out[i].Role == RoleHost && out[i].Scope == ScopeLAN && out[i].Status == StatusActive && out[i].HubURL != "" {
			if u, uErr := m.db.GetLocalUser(ctx); uErr == nil && u != nil {
				hostName = u.DisplayName
			}
			break
		}
	}

	m.mu.RLock()
	for i := range out {
		r := &out[i]
		r.Connected = m.connectedByRoom[r.RoomID]
		if r.Scope == ScopeLocal && r.Status == StatusActive {
			r.Connected = true
		}
	}
	m.mu.RUnlock()

	for i := range out {
		r := &out[i]
		if r.WorkspaceID != "" {
			r.WorkspaceName = wsNames[r.WorkspaceID]
		}
		if agg, ok := seatCounts[r.RoomID]; ok {
			r.SeatCount = agg.total
			r.LocalSeatCount = agg.local
			r.BusySeatCount = agg.busy
			r.WaitingApprovalSeatCount = agg.waiting
		}
		if r.Role == RoleHost && r.Scope == ScopeLAN && r.Status == StatusActive && r.HubURL != "" {
			if tok, tokErr := m.loadJoinToken(r.JoinTokenRef); tokErr == nil && tok != "" {
				if inv, invErr := EncodeInviteLink(RoomInvite{
					RoomID:      r.RoomID,
					RoomName:    r.RoomName,
					HubURL:      r.HubURL,
					JoinToken:   tok,
					HostName:    hostName,
					MaxAutoHops: r.MaxAutoHops,
				}); invErr == nil {
					r.InviteLink = inv
				}
			}
		}
	}

	return out, nil
}

func (m *Manager) hydrateRoomRecord(ctx context.Context, r *RoomRecord) {
	if r == nil {
		return
	}
	if m.workspaces != nil && r.WorkspaceID != "" {
		if ws, err := m.workspaces.Get(ctx, r.WorkspaceID); err == nil && ws != nil {
			r.WorkspaceName = ws.Name
		}
	}
	m.mu.RLock()
	r.Connected = m.connectedByRoom[r.RoomID]
	if r.Scope == ScopeLocal && r.Status == StatusActive {
		r.Connected = true
	}
	m.mu.RUnlock()

	if m.db != nil {
		_ = m.db.Reader().QueryRowContext(ctx, `
			SELECT
				COUNT(1),
				COALESCE(SUM(CASE WHEN trust_mode = 'local' THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN state = 'thinking' THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN state IN ('waiting_approval', 'draft_pending') THEN 1 ELSE 0 END), 0)
			FROM group_seats WHERE room_id = ?
		`, r.RoomID).Scan(&r.SeatCount, &r.LocalSeatCount, &r.BusySeatCount, &r.WaitingApprovalSeatCount)
	}

	if r.Role == RoleHost && r.Scope == ScopeLAN && r.Status == StatusActive && r.HubURL != "" {
		if tok, err := m.loadJoinToken(r.JoinTokenRef); err == nil && tok != "" {
			hostName := ""
			if m.db != nil {
				if u, err := m.db.GetLocalUser(ctx); err == nil && u != nil {
					hostName = u.DisplayName
				}
			}
			if inv, err := EncodeInviteLink(RoomInvite{
				RoomID:      r.RoomID,
				RoomName:    r.RoomName,
				HubURL:      r.HubURL,
				JoinToken:   tok,
				HostName:    hostName,
				MaxAutoHops: r.MaxAutoHops,
			}); err == nil {
				r.InviteLink = inv
			}
		}
	}
}

func (m *Manager) updateRoomFields(ctx context.Context, roomID string, query string, args ...any) error {
	args = append(args, time.Now().UnixMilli(), roomID)
	_, err := m.db.Writer().ExecContext(ctx, query, args...)
	return err
}

// UpsertSeat persists a SeatRecord, automatically ensuring the referenced user row exists in `users`.
func (m *Manager) upsertSeat(ctx context.Context, s SeatRecord) error {
	if m.db == nil {
		return errors.New("lanroom: db not initialized")
	}
	if strings.TrimSpace(s.UserID) == "" {
		return errors.New("lanroom: seat user_id is required")
	}
	// Guarantee FK users(user_id) exists before writing group_seats under PRAGMA foreign_keys = ON.
	if _, err := m.db.UpsertRemoteUser(ctx, sdk.UserProfile{
		UserID:      s.UserID,
		UserName:    s.UserName,
		DisplayName: s.DisplayName,
	}); err != nil {
		return fmt.Errorf("lanroom: ensure seat user %s: %w", s.UserID, err)
	}

	now := time.Now().UnixMilli()
	if s.CreatedAt == 0 {
		s.CreatedAt = now
	}
	if s.LastSeenAt == 0 {
		s.LastSeenAt = now
	}
	s.AccessMode = NormalizeAccessMode(s.AccessMode)
	s.State = NormalizeSeatState(s.State)
	s.ApprovalPolicy = NormalizeApprovalPolicy(s.ApprovalPolicy)
	s.AgentHandle = NormalizeHandle(s.AgentHandle)

	_, err := m.db.Writer().ExecContext(ctx, `
		INSERT INTO group_seats(
			room_id, seat_id, trust_mode, host_id, user_id, user_name, display_name,
			agent_handle, role_hint, project_name, project_summary, runtime_label,
			access_mode, state, exec_session_id, remote_session_id,
			local_runtime_id, local_model_override, approval_policy,
			last_delivered_seq, last_injected_board_rev, last_seen_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(room_id, seat_id) DO UPDATE SET
			trust_mode = CASE WHEN group_seats.trust_mode IN ('local', 'managed_fleet') THEN group_seats.trust_mode ELSE excluded.trust_mode END,
			host_id = CASE WHEN group_seats.host_id != '' AND group_seats.host_id != 'local' AND excluded.host_id = '' THEN group_seats.host_id ELSE excluded.host_id END,
			user_name = excluded.user_name,
			display_name = excluded.display_name,
			agent_handle = excluded.agent_handle,
			role_hint = excluded.role_hint,
			project_name = CASE WHEN excluded.project_name != '' THEN excluded.project_name ELSE group_seats.project_name END,
			project_summary = CASE WHEN excluded.project_summary != '' THEN excluded.project_summary ELSE group_seats.project_summary END,
			runtime_label = CASE WHEN excluded.runtime_label != '' THEN excluded.runtime_label ELSE group_seats.runtime_label END,
			access_mode = excluded.access_mode,
			state = excluded.state,
			exec_session_id = CASE WHEN excluded.exec_session_id != '' THEN excluded.exec_session_id ELSE group_seats.exec_session_id END,
			remote_session_id = CASE WHEN excluded.remote_session_id != '' THEN excluded.remote_session_id ELSE group_seats.remote_session_id END,
			local_runtime_id = CASE WHEN excluded.local_runtime_id != '' THEN excluded.local_runtime_id ELSE group_seats.local_runtime_id END,
			local_model_override = CASE WHEN group_seats.trust_mode IN ('local', 'managed_fleet') AND excluded.trust_mode = 'colleague_peer' THEN group_seats.local_model_override ELSE excluded.local_model_override END,
			approval_policy = CASE WHEN group_seats.trust_mode IN ('local', 'managed_fleet') AND excluded.trust_mode = 'colleague_peer' THEN group_seats.approval_policy ELSE excluded.approval_policy END,
			last_delivered_seq = CASE WHEN excluded.last_delivered_seq > group_seats.last_delivered_seq THEN excluded.last_delivered_seq ELSE group_seats.last_delivered_seq END,
			last_injected_board_rev = CASE WHEN excluded.last_injected_board_rev > group_seats.last_injected_board_rev THEN excluded.last_injected_board_rev ELSE group_seats.last_injected_board_rev END,
			last_seen_at = excluded.last_seen_at
	`,
		s.RoomID, s.SeatID, s.TrustMode, s.HostID, s.UserID, s.UserName, s.DisplayName,
		s.AgentHandle, s.RoleHint, s.ProjectName, s.ProjectSummary, s.RuntimeLabel,
		s.AccessMode, s.State, s.ExecSessionID, s.RemoteSessionID,
		s.LocalRuntimeID, s.LocalModelOverride, s.ApprovalPolicy,
		s.LastDeliveredSeq, s.LastInjectedBoardRev, s.LastSeenAt, s.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("lanroom: upsert seat %s: %w", s.SeatID, err)
	}
	return nil
}

func (m *Manager) deleteSeat(ctx context.Context, roomID, seatID string) error {
	_, err := m.db.Writer().ExecContext(ctx, `DELETE FROM group_seats WHERE room_id = ? AND seat_id = ?`, roomID, seatID)
	return err
}

func (m *Manager) scanSeatRow(scanner interface{ Scan(dest ...any) error }) (SeatRecord, error) {
	var s SeatRecord
	err := scanner.Scan(
		&s.RoomID, &s.SeatID, &s.TrustMode, &s.HostID, &s.UserID, &s.UserName, &s.DisplayName,
		&s.AgentHandle, &s.RoleHint, &s.ProjectName, &s.ProjectSummary, &s.RuntimeLabel,
		&s.AccessMode, &s.State, &s.ExecSessionID, &s.RemoteSessionID,
		&s.LocalRuntimeID, &s.LocalModelOverride, &s.ApprovalPolicy,
		&s.LastDeliveredSeq, &s.LastInjectedBoardRev, &s.LastSeenAt, &s.CreatedAt,
	)
	return s, err
}

const seatSelectCols = `
	room_id, seat_id, trust_mode, host_id, user_id, user_name, display_name,
	agent_handle, role_hint, project_name, project_summary, runtime_label,
	access_mode, state, exec_session_id, remote_session_id,
	local_runtime_id, local_model_override, approval_policy,
	last_delivered_seq, last_injected_board_rev, last_seen_at, created_at
`

func (m *Manager) ListSeats(ctx context.Context, roomID string) ([]SeatRecord, error) {
	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT `+seatSelectCols+` FROM group_seats
		WHERE room_id = ?
		ORDER BY CASE trust_mode WHEN 'local' THEN 0 WHEN 'managed_fleet' THEN 1 ELSE 2 END, created_at ASC
	`, roomID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]SeatRecord, 0)
	for rows.Next() {
		s, err := m.scanSeatRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (m *Manager) GetSeat(ctx context.Context, roomID, seatID string) (*SeatRecord, error) {
	row := m.db.Reader().QueryRowContext(ctx, `SELECT `+seatSelectCols+` FROM group_seats WHERE room_id = ? AND seat_id = ?`, roomID, seatID)
	s, err := m.scanSeatRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: seat %s", sdk.ErrNotFound, seatID)
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (m *Manager) GetSeatByExecSessionID(ctx context.Context, sessionID string) (*SeatRecord, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	row := m.db.Reader().QueryRowContext(ctx, `SELECT `+seatSelectCols+` FROM group_seats WHERE exec_session_id = ? LIMIT 1`, sid)
	s, err := m.scanSeatRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		var roomID, seatID string
		err2 := m.db.Reader().QueryRowContext(ctx, `SELECT room_id, seat_id FROM group_seat_topic_sessions WHERE exec_session_id = ? LIMIT 1`, sid).Scan(&roomID, &seatID)
		if errors.Is(err2, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: seat for session %s", sdk.ErrNotFound, sid)
		}
		if err2 != nil {
			return nil, err2
		}
		return m.GetSeat(ctx, roomID, seatID)
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// ---------------------------------------------------------------------------
// Topic & Seat-Topic Session Snapshot persistence
// ---------------------------------------------------------------------------

func (m *Manager) upsertTopic(ctx context.Context, t TopicRecord) error {
	if t.CreatedAt == 0 {
		t.CreatedAt = time.Now().UnixMilli()
	}
	if t.Status == "" {
		t.Status = TopicStatusActive
	}
	_, err := m.db.Writer().ExecContext(ctx, `
		INSERT INTO group_topics(topic_id, room_id, topic_index, title, prev_topic_id, start_seq, status, created_by_name, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(topic_id) DO UPDATE SET
			title = excluded.title,
			prev_topic_id = excluded.prev_topic_id,
			start_seq = excluded.start_seq,
			status = excluded.status
	`, t.TopicID, t.RoomID, t.TopicIndex, t.Title, t.PrevTopicID, t.StartSeq, t.Status, t.CreatedByName, t.CreatedAt)
	return err
}

func (m *Manager) ListTopics(ctx context.Context, roomID string) ([]TopicRecord, error) {
	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT topic_id, room_id, topic_index, title, prev_topic_id, start_seq, status, created_by_name, created_at
		FROM group_topics WHERE room_id = ? ORDER BY topic_index ASC
	`, roomID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]TopicRecord, 0)
	for rows.Next() {
		var t TopicRecord
		if err := rows.Scan(&t.TopicID, &t.RoomID, &t.TopicIndex, &t.Title, &t.PrevTopicID, &t.StartSeq, &t.Status, &t.CreatedByName, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (m *Manager) SaveTopicSnapshot(ctx context.Context, roomID, activeTopicID string, topics []TopicRecord) error {
	for _, t := range topics {
		t.RoomID = roomID
		if err := m.upsertTopic(ctx, t); err != nil {
			return err
		}
	}
	return m.updateRoomFields(ctx, roomID, `UPDATE group_rooms SET active_topic_id = ?, updated_at = ? WHERE room_id = ?`, activeTopicID)
}

func (m *Manager) upsertSeatTopicSession(ctx context.Context, rec SeatTopicSessionRecord) error {
	now := time.Now().UnixMilli()
	if rec.CreatedAt == 0 {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now
	_, err := m.db.Writer().ExecContext(ctx, `
		INSERT INTO group_seat_topic_sessions(
			room_id, seat_id, topic_id, exec_session_id, remote_session_id,
			last_delivered_seq, last_injected_board_rev, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(room_id, seat_id, topic_id) DO UPDATE SET
			exec_session_id = CASE WHEN excluded.exec_session_id != '' THEN excluded.exec_session_id ELSE group_seat_topic_sessions.exec_session_id END,
			remote_session_id = CASE WHEN excluded.remote_session_id != '' THEN excluded.remote_session_id ELSE group_seat_topic_sessions.remote_session_id END,
			last_delivered_seq = excluded.last_delivered_seq,
			last_injected_board_rev = excluded.last_injected_board_rev,
			updated_at = excluded.updated_at
	`, rec.RoomID, rec.SeatID, rec.TopicID, rec.ExecSessionID, rec.RemoteSessionID,
		rec.LastDeliveredSeq, rec.LastInjectedBoardRev, rec.CreatedAt, rec.UpdatedAt)
	return err
}

func (m *Manager) getSeatTopicSession(ctx context.Context, roomID, seatID, topicID string) (*SeatTopicSessionRecord, error) {
	var rec SeatTopicSessionRecord
	err := m.db.Reader().QueryRowContext(ctx, `
		SELECT room_id, seat_id, topic_id, exec_session_id, remote_session_id,
		       last_delivered_seq, last_injected_board_rev, created_at, updated_at
		FROM group_seat_topic_sessions
		WHERE room_id = ? AND seat_id = ? AND topic_id = ?
	`, roomID, seatID, topicID).Scan(
		&rec.RoomID, &rec.SeatID, &rec.TopicID, &rec.ExecSessionID, &rec.RemoteSessionID,
		&rec.LastDeliveredSeq, &rec.LastInjectedBoardRev, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ---------------------------------------------------------------------------
// Pinned Board persistence
// ---------------------------------------------------------------------------

func (m *Manager) ListBoardItems(ctx context.Context, roomID string) ([]BoardItem, error) {
	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT item_id, room_id, category, title, content, done, source_seq, rev,
		       updated_by_user_id, updated_by_name, sort_order, created_at, updated_at
		FROM group_board_items
		WHERE room_id = ?
		ORDER BY CASE category WHEN 'architecture' THEN 0 WHEN 'contract' THEN 1 ELSE 2 END, sort_order ASC, created_at ASC
	`, roomID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]BoardItem, 0)
	for rows.Next() {
		var (
			it      BoardItem
			doneInt int
		)
		if err := rows.Scan(
			&it.ItemID, &it.RoomID, &it.Category, &it.Title, &it.Content, &doneInt,
			&it.SourceSeq, &it.Rev, &it.UpdatedByUserID, &it.UpdatedByName,
			&it.SortOrder, &it.CreatedAt, &it.UpdatedAt,
		); err != nil {
			return nil, err
		}
		it.Done = doneInt != 0
		out = append(out, it)
	}
	return out, rows.Err()
}

func (m *Manager) SaveBoardSnapshot(ctx context.Context, roomID string, boardRev int64, items []BoardItem) error {
	tx, err := m.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM group_board_items WHERE room_id = ?`, roomID); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	for i, it := range items {
		doneInt := 0
		if it.Done {
			doneInt = 1
		}
		createdAt := it.CreatedAt
		if createdAt == 0 {
			createdAt = now
		}
		updatedAt := it.UpdatedAt
		if updatedAt == 0 {
			updatedAt = now
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO group_board_items(
				item_id, room_id, category, title, content, done, source_seq, rev,
				updated_by_user_id, updated_by_name, sort_order, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			it.ItemID, roomID, NormalizeBoardCategory(it.Category), it.Title, it.Content, doneInt,
			it.SourceSeq, it.Rev, it.UpdatedByUserID, it.UpdatedByName, i, createdAt, updatedAt,
		); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE group_rooms SET board_rev = ?, updated_at = ? WHERE room_id = ?`, boardRev, now, roomID); err != nil {
		return err
	}
	return tx.Commit()
}

// ---------------------------------------------------------------------------
// Authoritative group_messages persistence
// ---------------------------------------------------------------------------

func (m *Manager) SaveMessage(ctx context.Context, msg RoomMessage) error {
	mentionsJSON, _ := json.Marshal(msg.Mentions)
	if len(msg.Mentions) == 0 {
		mentionsJSON = []byte("[]")
	}
	attJSON, _ := json.Marshal(msg.Attachments)
	if len(msg.Attachments) == 0 {
		attJSON = []byte("[]")
	}
	suppressInt := 0
	if msg.SuppressMentions {
		suppressInt = 1
	}
	msgKind := strings.TrimSpace(msg.MsgKind)
	if msgKind == "" {
		msgKind = MsgKindChat
	}
	createdAt := msg.Timestamp
	if createdAt == 0 {
		createdAt = time.Now().UnixMilli()
	}

	_, err := m.db.Writer().ExecContext(ctx, `
		INSERT OR IGNORE INTO group_messages(
			room_id, seq, client_msg_id, topic_id, msg_kind, sender_seat_id,
			sender_user_id, sender_user_name, sender_display_name, sender_agent_handle,
			sender_project_name, sender_kind, mentions_json, suppress_mentions,
			hop_count, content, attachments_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		msg.RoomID, msg.Seq, msg.ClientMsgID, msg.TopicID, msgKind, msg.SenderSeatID,
		msg.SenderUserID, msg.SenderUserName, msg.SenderDisplayName, msg.SenderAgentHandle,
		msg.SenderProjectName, msg.SenderKind, string(mentionsJSON), suppressInt,
		msg.HopCount, msg.Content, string(attJSON), createdAt,
	)
	if err != nil {
		return err
	}
	_, _ = m.db.Writer().ExecContext(ctx, `
		UPDATE group_rooms SET latest_seq = MAX(latest_seq, ?), updated_at = ? WHERE room_id = ?
	`, msg.Seq, time.Now().UnixMilli(), msg.RoomID)
	return nil
}

func (m *Manager) ListMessagesAfter(ctx context.Context, roomID string, afterSeq int64) ([]RoomMessage, error) {
	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT seq, room_id, client_msg_id, topic_id, msg_kind, sender_seat_id,
		       sender_user_id, sender_user_name, sender_display_name, sender_agent_handle,
		       sender_project_name, sender_kind, mentions_json, suppress_mentions,
		       hop_count, content, attachments_json, created_at
		FROM group_messages
		WHERE room_id = ? AND seq > ?
		ORDER BY seq ASC
	`, roomID, afterSeq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanRoomMessages(rows)
}

func (m *Manager) ListTopicMessagesAfter(ctx context.Context, roomID, topicID string, afterSeq int64, limit int) ([]RoomMessage, error) {
	q := `
		SELECT seq, room_id, client_msg_id, topic_id, msg_kind, sender_seat_id,
		       sender_user_id, sender_user_name, sender_display_name, sender_agent_handle,
		       sender_project_name, sender_kind, mentions_json, suppress_mentions,
		       hop_count, content, attachments_json, created_at
		FROM group_messages
		WHERE room_id = ? AND topic_id = ? AND seq > ?
		ORDER BY seq ASC
	`
	args := []any{roomID, topicID, afterSeq}
	if limit > 0 {
		// Fetch the newest `limit` messages while keeping ascending order.
		q = `SELECT * FROM (` + `
			SELECT seq, room_id, client_msg_id, topic_id, msg_kind, sender_seat_id,
			       sender_user_id, sender_user_name, sender_display_name, sender_agent_handle,
			       sender_project_name, sender_kind, mentions_json, suppress_mentions,
			       hop_count, content, attachments_json, created_at
			FROM group_messages
			WHERE room_id = ? AND topic_id = ? AND seq > ?
			ORDER BY seq DESC LIMIT ?
		) sub ORDER BY seq ASC`
		args = append(args, limit)
	}
	rows, err := m.db.Reader().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanRoomMessages(rows)
}

func (m *Manager) GetMessageBySeq(ctx context.Context, roomID string, seq int64) (*RoomMessage, error) {
	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT seq, room_id, client_msg_id, topic_id, msg_kind, sender_seat_id,
		       sender_user_id, sender_user_name, sender_display_name, sender_agent_handle,
		       sender_project_name, sender_kind, mentions_json, suppress_mentions,
		       hop_count, content, attachments_json, created_at
		FROM group_messages
		WHERE room_id = ? AND seq = ?
		LIMIT 1
	`, roomID, seq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	list, err := scanRoomMessages(rows)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("%w: message seq %d", sdk.ErrNotFound, seq)
	}
	return &list[0], nil
}

func scanRoomMessages(rows *sql.Rows) ([]RoomMessage, error) {
	out := make([]RoomMessage, 0)
	for rows.Next() {
		var (
			msg          RoomMessage
			mentionsJSON string
			attJSON      string
			suppressInt  int
		)
		if err := rows.Scan(
			&msg.Seq, &msg.RoomID, &msg.ClientMsgID, &msg.TopicID, &msg.MsgKind, &msg.SenderSeatID,
			&msg.SenderUserID, &msg.SenderUserName, &msg.SenderDisplayName, &msg.SenderAgentHandle,
			&msg.SenderProjectName, &msg.SenderKind, &mentionsJSON, &suppressInt,
			&msg.HopCount, &msg.Content, &attJSON, &msg.Timestamp,
		); err != nil {
			return nil, err
		}
		msg.SuppressMentions = suppressInt != 0
		if mentionsJSON != "" && mentionsJSON != "[]" {
			_ = json.Unmarshal([]byte(mentionsJSON), &msg.Mentions)
		}
		if attJSON != "" && attJSON != "[]" {
			_ = json.Unmarshal([]byte(attJSON), &msg.Attachments)
		}
		out = append(out, msg)
	}
	return out, rows.Err()
}

func (m *Manager) UpdateRoomControlState(ctx context.Context, roomID string, autoHopsPaused bool, maxAutoHops int) error {
	pausedInt := 0
	if autoHopsPaused {
		pausedInt = 1
	}
	return m.updateRoomFields(ctx, roomID, `
		UPDATE group_rooms SET auto_hops_paused = ?, max_auto_hops = ?, updated_at = ? WHERE room_id = ?
	`, pausedInt, maxAutoHops)
}

func (m *Manager) loadJoinToken(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || m.secrets == nil {
		return "", nil
	}
	tok, err := m.secrets.Get(ref)
	if errors.Is(err, sdk.ErrSecretNotFound) {
		return "", nil
	}
	return tok, err
}

func (m *Manager) storeJoinToken(ref, token string) error {
	if m.secrets == nil {
		return nil
	}
	return m.secrets.Set(ref, token)
}

func (m *Manager) ensureHubPersistenceAdapter() HubPersistenceStore {
	if m.db == nil {
		return nil
	}
	return m
}

// Verify compile-time interface satisfaction.
var _ HubPersistenceStore = (*Manager)(nil)

// Helper for generating deterministic IDs.
func newSeatID() string  { return "seat_" + strings.ToLower(storage.NewID()) }
func newTopicID() string { return "topic_" + strings.ToLower(storage.NewID()) }
func newBoardID() string { return "board_" + strings.ToLower(storage.NewID()) }
func newRoomID() string  { return "room_" + strings.ToLower(storage.NewID()) }
func newNodeID() string  { return "node_" + strings.ToLower(storage.NewID()) }
