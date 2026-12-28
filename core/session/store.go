package session

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/owl-agent/owl/core/runtime/native"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// DefaultChannelDesktop is the default source channel for local desktop interactions.
	DefaultChannelDesktop = "channel:desktop"

	// DefaultSessionTitle is applied when creating a session without an explicit title.
	DefaultSessionTitle = "新对话"

	maxParentWalkDepth = 64
)

var (
	// ErrSessionBusy indicates an operation (such as UpgradeToTask) cannot run while a session
	// is currently executing or suspended waiting for approval.
	ErrSessionBusy = errors.New("session: session is busy")

	// ErrMaxToolTurns indicates the ReAct loop hit RuntimeConfig.MaxToolTurns without producing
	// a final text response.
	ErrMaxToolTurns = native.ErrMaxToolTurns
)

// CreateSessionInput configures a newly created session (root or child subagent).
type CreateSessionInput struct {
	Mode            sdk.SessionMode           `json:"mode,omitempty"`
	WorkspaceID     string                    `json:"workspace_id,omitempty"`
	ParentSessionID string                    `json:"parent_session_id,omitempty"`
	ParentRunID     string                    `json:"parent_run_id,omitempty"`
	SubagentRole    string                    `json:"subagent_role,omitempty"`
	Incognito       bool                      `json:"incognito,omitempty"`
	Title           string                    `json:"title,omitempty"`
	ModelOverride   string                    `json:"model_override,omitempty"`
	ThinkingEffort  string                    `json:"thinking_effort,omitempty"`
	ApprovalPolicy  sdk.SessionApprovalPolicy `json:"approval_policy,omitempty"`
	RuntimeID       string                    `json:"runtime_id,omitempty"`
	SessionKind     string                    `json:"session_kind,omitempty"` // "standard" | "lan_group"
}

// ListSessionsFilter controls session listing queries.
type ListSessionsFilter struct {
	WorkspaceID      string `json:"workspace_id,omitempty"`
	IncludeSubagents bool   `json:"include_subagents,omitempty"`
	Limit            int    `json:"limit,omitempty"`
}

// LANMessageMeta attaches structured LAN group chat provenance onto session events.
type LANMessageMeta struct {
	RoomID            string   `json:"room_id,omitempty"`
	RoomSeq           int64    `json:"room_seq,omitempty"`
	ClientMsgID       string   `json:"client_msg_id,omitempty"`
	SenderUserID      string   `json:"sender_user_id,omitempty"`
	SenderUserName    string   `json:"sender_user_name,omitempty"`
	SenderDisplayName string   `json:"sender_display_name,omitempty"`
	SenderPeerID      string   `json:"sender_peer_id,omitempty"`
	SenderAgentHandle string   `json:"sender_agent_handle,omitempty"`
	SenderProjectName string   `json:"sender_project_name,omitempty"`
	SenderKind        string   `json:"sender_kind,omitempty"` // "human" | "agent"
	Mentions          []string `json:"mentions,omitempty"`
	HopCount          int      `json:"hop_count,omitempty"`
	LocalSelf         bool     `json:"local_self,omitempty"`
	BroadcastEcho     bool     `json:"broadcast_echo,omitempty"`
}

// UserMessagePayload is stored in session_events for sdk.EventUserMessage.
type UserMessagePayload struct {
	Content string          `json:"content"`
	LANMeta *LANMessageMeta `json:"lan_meta,omitempty"`
}

// AssistantMessagePayload is stored in session_events for sdk.EventAssistantMessage.
type AssistantMessagePayload struct {
	Content            string         `json:"content,omitempty"`
	Reasoning          string         `json:"reasoning,omitempty"`
	ToolCalls          []sdk.ToolCall `json:"tool_calls,omitempty"`
	FinishReason       string         `json:"finish_reason,omitempty"`
	Model              string         `json:"model,omitempty"`
	ProviderID         string         `json:"provider_id,omitempty"`
	PromptTokens       int            `json:"prompt_tokens,omitempty"`
	CachedPromptTokens int            `json:"cached_prompt_tokens,omitempty"`
	OutputTokens       int            `json:"output_tokens,omitempty"`
	DurationMs         int64           `json:"duration_ms,omitempty"`
	FirstTokenMs       int64           `json:"first_token_ms,omitempty"`
	TokensPerSec       float64         `json:"tokens_per_sec,omitempty"`
	ContextUsedTokens  int             `json:"context_used_tokens,omitempty"`
	ContextMaxTokens   int             `json:"context_max_tokens,omitempty"`
	RuntimeID          string          `json:"runtime_id,omitempty"`
	Observed           bool            `json:"observed,omitempty"`
	LANMeta            *LANMessageMeta `json:"lan_meta,omitempty"`
}

// ToolCallPayload is stored in session_events for sdk.EventToolCall.
type ToolCallPayload struct {
	ToolCallID string          `json:"tool_call_id"`
	ToolName   string          `json:"tool_name"`
	Arguments  json.RawMessage `json:"arguments"`
	Observed   bool            `json:"observed,omitempty"`
	RuntimeID  string          `json:"runtime_id,omitempty"`
	ToolKind   string          `json:"tool_kind,omitempty"`
}

// ToolResultPayload is stored in session_events for sdk.EventToolResult.
type ToolResultPayload struct {
	ToolCallID string `json:"tool_call_id"`
	ToolName   string `json:"tool_name"`
	Content    string `json:"content"`
	IsError    bool   `json:"is_error,omitempty"`
	JobID      string `json:"job_id,omitempty"`
	Observed   bool   `json:"observed,omitempty"`
	RuntimeID  string `json:"runtime_id,omitempty"`
}

// ApprovalEventPayload is stored in session_events for sdk.EventApprovalRequested
// and sdk.EventApprovalResolved.
type ApprovalEventPayload struct {
	ApprovalID      string             `json:"approval_id"`
	SessionID       string             `json:"session_id"`
	OriginSessionID string             `json:"origin_session_id,omitempty"`
	ToolCallID      string             `json:"tool_call_id"`
	ToolName        string             `json:"tool_name"`
	RiskLevel       sdk.RiskLevel      `json:"risk_level"`
	Status          sdk.ApprovalStatus `json:"status"`
	Summary         json.RawMessage    `json:"summary,omitempty"`
	AllowSession    bool               `json:"allow_session,omitempty"`
	OperatorChannel string             `json:"operator_channel,omitempty"`
	OperatorID      string             `json:"operator_id,omitempty"`
	RejectReason    string             `json:"reject_reason,omitempty"`
}

// JobCallbackPayload is stored in session_events for sdk.EventJobCallback.
type JobCallbackPayload struct {
	JobID         string `json:"job_id"`
	JobType       string `json:"job_type"`
	Status        string `json:"status"`
	Description   string `json:"description"`
	ExitCode      *int   `json:"exit_code,omitempty"`
	DurationMs    int64  `json:"duration_ms"`
	ResultSummary string `json:"result_summary,omitempty"`
	LogPath       string `json:"log_path,omitempty"`
	NotifyMode    string `json:"notify_mode"`
}

// ModeUpgradedPayload is stored in session_events for sdk.EventModeUpgraded.
type ModeUpgradedPayload struct {
	FromMode      sdk.SessionMode `json:"from_mode"`
	ToMode        sdk.SessionMode `json:"to_mode"`
	WorkspaceID   string          `json:"workspace_id"`
	WorkspaceName string          `json:"workspace_name"`
	Paths         []string        `json:"paths"`
}

// SystemNoticePayload is stored in session_events for sdk.EventSystemNotice.
type SystemNoticePayload struct {
	Level     string                 `json:"level,omitempty"` // "info" | "warn" | "error"
	Message   string                 `json:"message"`
	RuntimeID string                 `json:"runtime_id,omitempty"`
	Plan      []sdk.RuntimePlanEntry `json:"plan,omitempty"`
}

// Store provides SQLite-backed CRUD for sessions, append-only session_events,
// branch traversal, mode upgrades, and event projection.
type Store struct {
	db    *storage.DB
	wsMgr *workspace.Manager
	bus   *EventBus
}

// NewStore creates a session Store backed by storage.DB, workspace.Manager, and EventBus.
// wsMgr and bus may be nil when not needed (e.g. lightweight chat-only tests).
func NewStore(db *storage.DB, wsMgr *workspace.Manager, bus *EventBus) *Store {
	return &Store{
		db:    db,
		wsMgr: wsMgr,
		bus:   bus,
	}
}

// CreateSession validates mode and workspace bindings, sets defaults, and persists a new session row.
func (s *Store) CreateSession(ctx context.Context, in CreateSessionInput) (*sdk.Session, error) {
	if s.db == nil {
		return nil, errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	wsID := strings.TrimSpace(in.WorkspaceID)
	parentID := strings.TrimSpace(in.ParentSessionID)
	mode := in.Mode
	if mode == "" {
		if wsID != "" {
			mode = sdk.SessionModeTask
		} else {
			mode = sdk.SessionModeChat
		}
	}

	switch mode {
	case sdk.SessionModeChat:
		if wsID != "" {
			return nil, errors.New("session: chat mode cannot bind a workspace_id")
		}
	case sdk.SessionModeTask:
		if wsID == "" {
			return nil, errors.New("session: task mode requires a non-empty workspace_id")
		}
		if err := s.verifyWorkspaceExists(ctx, wsID); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("session: invalid session mode %q", mode)
	}

	if parentID != "" {
		if _, err := s.GetSession(ctx, parentID); err != nil {
			return nil, fmt.Errorf("session: parent session %s: %w", parentID, err)
		}
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = DefaultSessionTitle
	}

	approvalPolicy := normalizeApprovalPolicy(in.ApprovalPolicy)
	runtimeID := normalizeRuntimeID(in.RuntimeID)
	sessionKind := normalizeSessionKind(in.SessionKind)
	now := time.Now().UnixMilli()
	sess := &sdk.Session{
		ID:              storage.NewID(),
		Mode:            mode,
		WorkspaceID:     wsID,
		ParentSessionID: parentID,
		ParentRunID:     strings.TrimSpace(in.ParentRunID),
		SubagentRole:    strings.TrimSpace(in.SubagentRole),
		Incognito:       in.Incognito,
		Title:           title,
		Status:          sdk.SessionStatusIdle,
		ModelOverride:   strings.TrimSpace(in.ModelOverride),
		ThinkingEffort:  strings.TrimSpace(in.ThinkingEffort),
		ApprovalPolicy:  approvalPolicy,
		RuntimeID:       runtimeID,
		SessionKind:     sessionKind,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	_, err := s.db.Writer().ExecContext(ctx, `
		INSERT INTO sessions(
			id, mode, workspace_id, parent_session_id, parent_run_id,
			subagent_role, incognito, head_event_id, title, status,
			model_override, thinking_effort, approval_policy, runtime_id, external_session_id, session_kind, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, '', ?, ?, ?)
	`,
		sess.ID,
		string(sess.Mode),
		nullableString(sess.WorkspaceID),
		nullableString(sess.ParentSessionID),
		sess.ParentRunID,
		sess.SubagentRole,
		boolToInt(sess.Incognito),
		sess.Title,
		string(sess.Status),
		sess.ModelOverride,
		sess.ThinkingEffort,
		string(sess.ApprovalPolicy),
		sess.RuntimeID,
		sess.SessionKind,
		sess.CreatedAt,
		sess.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("session: insert session: %w", err)
	}
	if s.bus != nil && sess.ParentSessionID == "" {
		s.bus.Publish(BusEvent{
			Type:      BusEventSessionUpdated,
			SessionID: sess.ID,
			Payload:   *sess,
		})
	}
	return sess, nil
}

// ForkSession creates a brand-new independent root session cloned from sourceSessionID's
// active branch events up to and including upToEventID (or all events if upToEventID is empty).
func (s *Store) ForkSession(ctx context.Context, sourceSessionID, upToEventID, newTitle string) (*sdk.Session, error) {
	if s.db == nil {
		return nil, errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sourceSessionID = strings.TrimSpace(sourceSessionID)
	upToEventID = strings.TrimSpace(upToEventID)
	if sourceSessionID == "" {
		return nil, fmt.Errorf("%w: empty source session id", sdk.ErrNotFound)
	}

	source, err := s.GetSession(ctx, sourceSessionID)
	if err != nil {
		return nil, err
	}

	events, err := s.ListActiveBranchEvents(ctx, sourceSessionID)
	if err != nil {
		return nil, err
	}

	sliced := events
	if upToEventID != "" {
		cutIdx := -1
		for i, ev := range events {
			if ev.ID == upToEventID {
				cutIdx = i
				break
			}
		}
		if cutIdx < 0 {
			return nil, fmt.Errorf("%w: event %s not found in session %s", sdk.ErrNotFound, upToEventID, sourceSessionID)
		}
		sliced = events[:cutIdx+1]
	}

	title := strings.TrimSpace(newTitle)
	if title == "" {
		baseTitle := strings.TrimSpace(source.Title)
		if baseTitle == "" {
			baseTitle = "New Conversation"
		}
		title = baseTitle + " (Fork)"
	}

	policy := source.ApprovalPolicy
	if policy == "" {
		policy = sdk.SessionApprovalDefault
	}

	now := time.Now().UnixMilli()
	forked := &sdk.Session{
		ID:             storage.NewID(),
		Mode:           source.Mode,
		WorkspaceID:    source.WorkspaceID,
		Incognito:      source.Incognito,
		Title:          title,
		Status:         sdk.SessionStatusIdle,
		ModelOverride:  source.ModelOverride,
		ThinkingEffort: source.ThinkingEffort,
		ApprovalPolicy: policy,
		RuntimeID:      normalizeRuntimeID(source.RuntimeID),
		SessionKind:    "standard",
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	tx, err := s.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("session: begin fork tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO sessions(
			id, mode, workspace_id, parent_session_id, parent_run_id,
			subagent_role, incognito, head_event_id, title, status,
			model_override, thinking_effort, approval_policy, runtime_id, external_session_id, session_kind, created_at, updated_at
		) VALUES (?, ?, ?, NULL, '', '', ?, NULL, ?, ?, ?, ?, ?, ?, '', 'standard', ?, ?)
	`,
		forked.ID,
		string(forked.Mode),
		nullableString(forked.WorkspaceID),
		boolToInt(forked.Incognito),
		forked.Title,
		string(forked.Status),
		forked.ModelOverride,
		forked.ThinkingEffort,
		string(forked.ApprovalPolicy),
		forked.RuntimeID,
		forked.CreatedAt,
		forked.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("session: insert forked session: %w", err)
	}

	var prevNewID string
	for i, ev := range sliced {
		newEvID := storage.NewID()
		seq := int64(i + 1)
		payloadStr := string(ev.Payload)
		if strings.TrimSpace(payloadStr) == "" {
			payloadStr = "{}"
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO session_events(
				id, session_id, seq, parent_event_id, run_id,
				event_type, source_channel, payload_json, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			newEvID,
			forked.ID,
			seq,
			nullableString(prevNewID),
			ev.RunID,
			string(ev.EventType),
			ev.SourceChannel,
			payloadStr,
			ev.CreatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("session: clone event %d for fork: %w", i, err)
		}
		prevNewID = newEvID
	}

	if prevNewID != "" {
		if _, err := tx.ExecContext(ctx, `
			UPDATE sessions SET head_event_id = ?, updated_at = ? WHERE id = ?
		`, prevNewID, now, forked.ID); err != nil {
			return nil, fmt.Errorf("session: update forked head_event_id: %w", err)
		}
		forked.HeadEventID = prevNewID
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("session: commit fork tx: %w", err)
	}
	return forked, nil
}

// RewindResult captures the result of withdrawing a user_message event and rewinding the session.
type RewindResult struct {
	Session         *sdk.Session `json:"session"`
	RestoredContent string       `json:"restored_content"`
	DeletedCount    int          `json:"deleted_count"`
	DeletedRunIDs   []string     `json:"deleted_run_ids,omitempty"`
}

// RewindToBeforeEvent transactionally deletes the specified user_message event and every subsequent
// event on the session, restoring sessions.head_event_id to the immediately preceding event (or NULL
// when rewinding the first message) and returning the recalled message content.
func (s *Store) RewindToBeforeEvent(ctx context.Context, sessionID, userEventID string) (*RewindResult, error) {
	if s.db == nil {
		return nil, errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID = strings.TrimSpace(sessionID)
	userEventID = strings.TrimSpace(userEventID)
	if sessionID == "" {
		return nil, fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	if userEventID == "" {
		return nil, fmt.Errorf("%w: empty event id", sdk.ErrNotFound)
	}

	tx, err := s.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("session: begin rewind tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var (
		targetSeq       int64
		targetType      string
		targetPayload   string
		targetCreatedAt int64
	)
	err = tx.QueryRowContext(ctx, `
		SELECT seq, event_type, payload_json, created_at
		FROM session_events
		WHERE id = ? AND session_id = ?
	`, userEventID, sessionID).Scan(&targetSeq, &targetType, &targetPayload, &targetCreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: event %s not found in session %s", sdk.ErrNotFound, userEventID, sessionID)
	}
	if err != nil {
		return nil, fmt.Errorf("session: query target event %s: %w", userEventID, err)
	}
	if sdk.EventType(targetType) != sdk.EventUserMessage {
		return nil, fmt.Errorf("session: only user_message events can be recalled (got %s)", targetType)
	}

	var userPayload UserMessagePayload
	if err := json.Unmarshal([]byte(targetPayload), &userPayload); err != nil {
		return nil, fmt.Errorf("session: decode user_message payload: %w", err)
	}

	// Collect distinct run_ids being rolled back for caller cleanup/logging.
	runRows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT run_id
		FROM session_events
		WHERE session_id = ? AND seq >= ? AND run_id != ''
	`, sessionID, targetSeq)
	if err != nil {
		return nil, fmt.Errorf("session: collect rewind run_ids: %w", err)
	}
	var deletedRunIDs []string
	for runRows.Next() {
		var rid string
		if scanErr := runRows.Scan(&rid); scanErr == nil && rid != "" {
			deletedRunIDs = append(deletedRunIDs, rid)
		}
	}
	_ = runRows.Close()

	// Locate the event immediately preceding the recalled user_message.
	var prevEventID sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT id
		FROM session_events
		WHERE session_id = ? AND seq < ?
		ORDER BY seq DESC
		LIMIT 1
	`, sessionID, targetSeq).Scan(&prevEventID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("session: find previous head_event_id: %w", err)
	}

	now := time.Now().UnixMilli()
	if _, err := tx.ExecContext(ctx, `
		UPDATE sessions
		SET head_event_id = ?, external_session_id = '', status = ?, updated_at = ?
		WHERE id = ?
	`, nullableString(prevEventID.String), string(sdk.SessionStatusIdle), now, sessionID); err != nil {
		return nil, fmt.Errorf("session: update head_event_id on rewind: %w", err)
	}

	delRes, err := tx.ExecContext(ctx, `
		DELETE FROM session_events
		WHERE session_id = ? AND seq >= ?
	`, sessionID, targetSeq)
	if err != nil {
		return nil, fmt.Errorf("session: delete rewound events: %w", err)
	}
	deletedCount, _ := delRes.RowsAffected()

	// Clean up approval tickets belonging to the withdrawn turns so no stale pending approval lingers.
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM approvals
		WHERE (session_id = ? OR origin_session_id = ?) AND created_at >= ?
	`, sessionID, sessionID, targetCreatedAt); err != nil {
		return nil, fmt.Errorf("session: cleanup rewound approvals: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("session: commit rewind tx: %w", err)
	}

	sess, err := s.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return &RewindResult{
		Session:         sess,
		RestoredContent: userPayload.Content,
		DeletedCount:    int(deletedCount),
		DeletedRunIDs:   deletedRunIDs,
	}, nil
}

// GetSession retrieves a session by ID, returning sdk.ErrNotFound if it does not exist.
func (s *Store) GetSession(ctx context.Context, id string) (*sdk.Session, error) {
	if s.db == nil {
		return nil, errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}

	row := s.db.Reader().QueryRowContext(ctx, `
		SELECT id, mode, workspace_id, parent_session_id, parent_run_id,
		       subagent_role, incognito, head_event_id, title, status,
		       model_override, thinking_effort, approval_policy, runtime_id, external_session_id, session_kind, pinned, pinned_at, created_at, updated_at
		FROM sessions
		WHERE id = ?
	`, id)

	sess, err := scanSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: session %s", sdk.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("session: query %s: %w", id, err)
	}
	return &sess, nil
}

// ListSessions returns sessions ordered by updated_at DESC (with deterministic tie-breakers).
func (s *Store) ListSessions(ctx context.Context, filter ListSessionsFilter) ([]sdk.Session, error) {
	if s.db == nil {
		return nil, errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var (
		clauses []string
		args    []any
	)
	if wsID := strings.TrimSpace(filter.WorkspaceID); wsID != "" {
		clauses = append(clauses, "workspace_id = ?")
		args = append(args, wsID)
	}
	if !filter.IncludeSubagents {
		clauses = append(clauses, "(parent_session_id IS NULL OR parent_session_id = '')")
	}

	var q strings.Builder
	q.WriteString(`
		SELECT id, mode, workspace_id, parent_session_id, parent_run_id,
		       subagent_role, incognito, head_event_id, title, status,
		       model_override, thinking_effort, approval_policy, runtime_id, external_session_id, session_kind, pinned, pinned_at, created_at, updated_at
		FROM sessions
	`)
	if len(clauses) > 0 {
		q.WriteString(" WHERE ")
		q.WriteString(strings.Join(clauses, " AND "))
	}
	q.WriteString(" ORDER BY pinned DESC, pinned_at DESC, updated_at DESC, created_at DESC, id DESC")
	if filter.Limit > 0 {
		q.WriteString(" LIMIT ?")
		args = append(args, filter.Limit)
	}

	rows, err := s.db.Reader().QueryContext(ctx, q.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("session: list sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := []sdk.Session{}
	for rows.Next() {
		sess, scanErr := scanSession(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("session: scan session: %w", scanErr)
		}
		out = append(out, sess)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("session: iterate sessions: %w", err)
	}
	return out, nil
}

// ListChildSessions returns direct child subagent sessions ordered by created_at ASC.
func (s *Store) ListChildSessions(ctx context.Context, parentSessionID string) ([]sdk.Session, error) {
	if s.db == nil {
		return nil, errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	parentSessionID = strings.TrimSpace(parentSessionID)
	if parentSessionID == "" {
		return []sdk.Session{}, nil
	}

	rows, err := s.db.Reader().QueryContext(ctx, `
		SELECT id, mode, workspace_id, parent_session_id, parent_run_id,
		       subagent_role, incognito, head_event_id, title, status,
		       model_override, thinking_effort, approval_policy, runtime_id, external_session_id, session_kind, pinned, pinned_at, created_at, updated_at
		FROM sessions
		WHERE parent_session_id = ?
		ORDER BY created_at ASC, id ASC
	`, parentSessionID)
	if err != nil {
		return nil, fmt.Errorf("session: list children for %s: %w", parentSessionID, err)
	}
	defer func() { _ = rows.Close() }()

	out := []sdk.Session{}
	for rows.Next() {
		sess, scanErr := scanSession(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("session: scan child session: %w", scanErr)
		}
		out = append(out, sess)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("session: iterate child sessions: %w", err)
	}
	return out, nil
}

// ResolveRootSessionID walks parent_session_id upward (with a cycle guard) to find the root
// session ID for approval bubbling. For a root session, it returns sessionID itself.
func (s *Store) ResolveRootSessionID(ctx context.Context, sessionID string) (string, error) {
	rootID, _, err := s.walkAncestry(ctx, sessionID)
	return rootID, err
}

// SessionDepth returns the nesting depth of sessionID (0 for root, 1 for direct child, etc.).
func (s *Store) SessionDepth(ctx context.Context, sessionID string) (int, error) {
	_, depth, err := s.walkAncestry(ctx, sessionID)
	return depth, err
}

func (s *Store) walkAncestry(ctx context.Context, sessionID string) (string, int, error) {
	if s.db == nil {
		return "", 0, errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cur := strings.TrimSpace(sessionID)
	if cur == "" {
		return "", 0, fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}

	visited := make(map[string]struct{}, 4)
	depth := 0

	for i := 0; i < maxParentWalkDepth; i++ {
		if _, seen := visited[cur]; seen {
			return "", 0, fmt.Errorf("session: cycle detected in parent_session_id chain at %s", cur)
		}
		visited[cur] = struct{}{}

		var parent sql.NullString
		err := s.db.Reader().QueryRowContext(ctx, `
			SELECT parent_session_id FROM sessions WHERE id = ?
		`, cur).Scan(&parent)
		if errors.Is(err, sql.ErrNoRows) {
			if i == 0 {
				return "", 0, fmt.Errorf("%w: session %s", sdk.ErrNotFound, cur)
			}
			// Parent row missing (should not happen with FK CASCADE), treat last valid node as root.
			return cur, depth, nil
		}
		if err != nil {
			return "", 0, fmt.Errorf("session: query parent for %s: %w", cur, err)
		}

		next := strings.TrimSpace(parent.String)
		if !parent.Valid || next == "" {
			return cur, depth, nil
		}
		cur = next
		depth++
	}

	return "", 0, fmt.Errorf("session: parent_session_id chain exceeded maximum depth (%d)", maxParentWalkDepth)
}

// UpdateTitle updates the display title of a session.
func (s *Store) UpdateTitle(ctx context.Context, id, title string) error {
	if s.db == nil {
		return errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	title = strings.TrimSpace(title)
	if id == "" {
		return fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	if title == "" {
		return errors.New("session: title must not be empty")
	}

	now := time.Now().UnixMilli()
	res, err := s.db.Writer().ExecContext(ctx, `
		UPDATE sessions SET title = ?, updated_at = ? WHERE id = ?
	`, title, now, id)
	if err != nil {
		return fmt.Errorf("session: update title for %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("session: update title rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: session %s", sdk.ErrNotFound, id)
	}
	s.publishSessionUpdated(ctx, id, now)
	return nil
}

func (s *Store) publishSessionUpdated(ctx context.Context, id string, ts int64) {
	if s.bus == nil {
		return
	}
	if sess, err := s.GetSession(ctx, id); err == nil && sess != nil {
		s.bus.Publish(BusEvent{
			Type:      BusEventSessionUpdated,
			SessionID: id,
			Payload:   sess,
			Timestamp: ts,
		})
	}
}

// UpdateStatus persists a new session status and publishes BusEventStatusChanged.
func (s *Store) UpdateStatus(ctx context.Context, id string, status sdk.SessionStatus) error {
	return s.updateStatusWithError(ctx, id, status, "")
}

func (s *Store) updateStatusWithError(ctx context.Context, id string, status sdk.SessionStatus, errMsg string) error {
	if s.db == nil {
		return errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	if !isValidSessionStatus(status) {
		return fmt.Errorf("session: invalid session status %q", status)
	}

	now := time.Now().UnixMilli()
	res, err := s.db.Writer().ExecContext(ctx, `
		UPDATE sessions SET status = ?, updated_at = ? WHERE id = ?
	`, string(status), now, id)
	if err != nil {
		return fmt.Errorf("session: update status for %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("session: update status rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: session %s", sdk.ErrNotFound, id)
	}

	if s.bus != nil {
		s.bus.Publish(BusEvent{
			Type:      BusEventStatusChanged,
			SessionID: id,
			Payload: StatusChangedPayload{
				SessionID: id,
				Status:    status,
				Error:     errMsg,
			},
			Timestamp: now,
		})
	}
	return nil
}

// SetIncognito toggles incognito mode (which disables reading/writing long-term memory).
func (s *Store) SetIncognito(ctx context.Context, id string, incognito bool) error {
	if s.db == nil {
		return errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}

	now := time.Now().UnixMilli()
	res, err := s.db.Writer().ExecContext(ctx, `
		UPDATE sessions SET incognito = ?, updated_at = ? WHERE id = ?
	`, boolToInt(incognito), now, id)
	if err != nil {
		return fmt.Errorf("session: set incognito for %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("session: set incognito rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: session %s", sdk.ErrNotFound, id)
	}
	s.publishSessionUpdated(ctx, id, now)
	return nil
}

// SetModelOverride updates the per-session model override (e.g. "<provider_id>/<model_id>" or "" to inherit default).
func (s *Store) SetModelOverride(ctx context.Context, id, modelOverride string) error {
	if s.db == nil {
		return errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	modelOverride = strings.TrimSpace(modelOverride)

	now := time.Now().UnixMilli()
	res, err := s.db.Writer().ExecContext(ctx, `
		UPDATE sessions SET model_override = ?, updated_at = ? WHERE id = ?
	`, modelOverride, now, id)
	if err != nil {
		return fmt.Errorf("session: set model override for %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("session: set model override rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: session %s", sdk.ErrNotFound, id)
	}
	s.publishSessionUpdated(ctx, id, now)
	return nil
}

// SetThinkingEffort updates the per-session thinking effort override (e.g. "low", "high", "xhigh", or "" to inherit model default).
func (s *Store) SetThinkingEffort(ctx context.Context, id, thinkingEffort string) error {
	if s.db == nil {
		return errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	thinkingEffort = strings.TrimSpace(thinkingEffort)

	now := time.Now().UnixMilli()
	res, err := s.db.Writer().ExecContext(ctx, `
		UPDATE sessions SET thinking_effort = ?, updated_at = ? WHERE id = ?
	`, thinkingEffort, now, id)
	if err != nil {
		return fmt.Errorf("session: set thinking effort for %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("session: set thinking effort rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: session %s", sdk.ErrNotFound, id)
	}
	s.publishSessionUpdated(ctx, id, now)
	return nil
}

// SetModelAndThinkingEffort atomically updates both model_override and thinking_effort for a session.
func (s *Store) SetModelAndThinkingEffort(ctx context.Context, id, modelOverride, thinkingEffort string) error {
	if s.db == nil {
		return errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	modelOverride = strings.TrimSpace(modelOverride)
	thinkingEffort = strings.TrimSpace(thinkingEffort)

	now := time.Now().UnixMilli()
	res, err := s.db.Writer().ExecContext(ctx, `
		UPDATE sessions SET model_override = ?, thinking_effort = ?, updated_at = ? WHERE id = ?
	`, modelOverride, thinkingEffort, now, id)
	if err != nil {
		return fmt.Errorf("session: set model and thinking effort for %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("session: set model and thinking effort rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: session %s", sdk.ErrNotFound, id)
	}
	s.publishSessionUpdated(ctx, id, now)
	return nil
}

// SetApprovalPolicy updates the per-session execution approval policy (default | smart | allow_all).
func (s *Store) SetApprovalPolicy(ctx context.Context, id string, policy sdk.SessionApprovalPolicy) error {
	if s.db == nil {
		return errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	if !isValidApprovalPolicy(policy) {
		return fmt.Errorf("session: invalid approval_policy %q", policy)
	}

	now := time.Now().UnixMilli()
	res, err := s.db.Writer().ExecContext(ctx, `
		UPDATE sessions SET approval_policy = ?, updated_at = ? WHERE id = ?
	`, string(policy), now, id)
	if err != nil {
		return fmt.Errorf("session: set approval_policy for %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("session: set approval_policy rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: session %s", sdk.ErrNotFound, id)
	}
	s.publishSessionUpdated(ctx, id, now)
	return nil
}

// SetRuntimeID switches the agent runtime bound to a session and resets any stale external_session_id.
func (s *Store) SetRuntimeID(ctx context.Context, id, runtimeID string) error {
	if s.db == nil {
		return errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	runtimeID = normalizeRuntimeID(runtimeID)
	now := time.Now().UnixMilli()
	res, err := s.db.Writer().ExecContext(ctx, `
		UPDATE sessions
		SET runtime_id = ?,
		    external_session_id = CASE WHEN runtime_id = ? THEN external_session_id ELSE '' END,
		    model_override = CASE WHEN runtime_id = ? THEN model_override ELSE '' END,
		    thinking_effort = CASE WHEN runtime_id = ? THEN thinking_effort ELSE '' END,
		    updated_at = ?
		WHERE id = ?
	`, runtimeID, runtimeID, runtimeID, runtimeID, now, id)
	if err != nil {
		return fmt.Errorf("session: set runtime_id for %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("session: set runtime_id rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: session %s", sdk.ErrNotFound, id)
	}
	s.publishSessionUpdated(ctx, id, now)
	return nil
}

// SetExternalSessionID persists the external ACP sessionId mapped to an Owl session.
func (s *Store) SetExternalSessionID(ctx context.Context, id, externalSessionID string) error {
	if s.db == nil {
		return errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	externalSessionID = strings.TrimSpace(externalSessionID)
	now := time.Now().UnixMilli()
	res, err := s.db.Writer().ExecContext(ctx, `
		UPDATE sessions SET external_session_id = ?, updated_at = ? WHERE id = ?
	`, externalSessionID, now, id)
	if err != nil {
		return fmt.Errorf("session: set external_session_id for %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("session: set external_session_id rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: session %s", sdk.ErrNotFound, id)
	}
	s.publishSessionUpdated(ctx, id, now)
	return nil
}

// SetPinned toggles whether a session is pinned to the top of its sidebar list.
func (s *Store) SetPinned(ctx context.Context, id string, pinned bool) error {
	if s.db == nil {
		return errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}

	now := time.Now().UnixMilli()
	var pinnedAt int64
	if pinned {
		pinnedAt = now
	}
	res, err := s.db.Writer().ExecContext(ctx, `
		UPDATE sessions SET pinned = ?, pinned_at = ? WHERE id = ?
	`, boolToInt(pinned), pinnedAt, id)
	if err != nil {
		return fmt.Errorf("session: set pinned for %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("session: set pinned rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: session %s", sdk.ErrNotFound, id)
	}
	s.publishSessionUpdated(ctx, id, now)
	return nil
}

// SessionSearchHit represents a session matched by title or full-text conversation content.
type SessionSearchHit struct {
	Session   sdk.Session `json:"session"`
	MatchType string      `json:"match_type"` // "title" | "content"
	Snippet   string      `json:"snippet,omitempty"`
	EventID   string      `json:"event_id,omitempty"`
	MatchedAt int64       `json:"matched_at"`
}

// SearchSessions performs case-insensitive search across both root session titles AND
// persisted user/assistant message contents, returning contextual excerpts.
func (s *Store) SearchSessions(ctx context.Context, query string, limit int) ([]SessionSearchHit, error) {
	if s.db == nil {
		return nil, errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return []SessionSearchHit{}, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}

	lowerQ := strings.ToLower(q)
	likeArg := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(lowerQ) + "%"

	// 1. Load all root sessions (fast index scan) so we have full session metadata & title matches.
	allSessions, err := s.ListSessions(ctx, ListSessionsFilter{IncludeSubagents: false})
	if err != nil {
		return nil, err
	}
	sessionMap := make(map[string]sdk.Session, len(allSessions))
	hitsByID := make(map[string]SessionSearchHit)
	order := make([]string, 0, limit)

	for _, sess := range allSessions {
		sessionMap[sess.ID] = sess
		if strings.Contains(strings.ToLower(sess.Title), lowerQ) || strings.Contains(strings.ToLower(sess.ID), lowerQ) {
			hitsByID[sess.ID] = SessionSearchHit{
				Session:   sess,
				MatchType: "title",
				MatchedAt: sess.UpdatedAt,
			}
			order = append(order, sess.ID)
		}
	}

	// 2. Search persisted user_message & assistant_message payloads across root sessions.
	rows, err := s.db.Reader().QueryContext(ctx, `
		SELECT e.id, e.session_id, e.event_type, e.payload_json, e.created_at
		FROM session_events e
		INNER JOIN sessions s ON s.id = e.session_id
		WHERE (s.parent_session_id IS NULL OR s.parent_session_id = '')
		  AND e.event_type IN ('user_message', 'assistant_message')
		  AND LOWER(e.payload_json) LIKE ? ESCAPE '\'
		ORDER BY e.created_at DESC, e.seq DESC
		LIMIT ?
	`, likeArg, limit*8)
	if err != nil {
		return nil, fmt.Errorf("session: search session events: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			eventID   string
			sid       string
			eventType string
			raw       string
			createdAt int64
		)
		if scanErr := rows.Scan(&eventID, &sid, &eventType, &raw, &createdAt); scanErr != nil {
			return nil, fmt.Errorf("session: scan search hit: %w", scanErr)
		}
		sess, ok := sessionMap[sid]
		if !ok {
			continue
		}
		text := extractSearchableMessageText(sdk.EventType(eventType), raw)
		if text == "" {
			continue
		}
		snippet, matched := extractMatchSnippet(text, lowerQ, 110)
		if !matched {
			continue
		}
		if existing, exists := hitsByID[sid]; exists {
			if existing.Snippet == "" {
				existing.Snippet = snippet
				existing.EventID = eventID
				if createdAt > existing.MatchedAt {
					existing.MatchedAt = createdAt
				}
				hitsByID[sid] = existing
			}
			continue
		}
		hitsByID[sid] = SessionSearchHit{
			Session:   sess,
			MatchType: "content",
			Snippet:   snippet,
			EventID:   eventID,
			MatchedAt: createdAt,
		}
		order = append(order, sid)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("session: iterate search hits: %w", err)
	}

	out := make([]SessionSearchHit, 0, len(order))
	for _, sid := range order {
		if h, ok := hitsByID[sid]; ok {
			out = append(out, h)
		}
	}
	// Deterministic sort: pinned first, then title matches / latest matched_at desc.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && compareSearchHit(out[j], out[j-1]); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func compareSearchHit(a, b SessionSearchHit) bool {
	if a.Session.Pinned != b.Session.Pinned {
		return a.Session.Pinned
	}
	if a.MatchedAt != b.MatchedAt {
		return a.MatchedAt > b.MatchedAt
	}
	return a.Session.UpdatedAt > b.Session.UpdatedAt
}

func extractSearchableMessageText(eventType sdk.EventType, raw string) string {
	switch eventType {
	case sdk.EventUserMessage:
		var p UserMessagePayload
		if err := json.Unmarshal([]byte(raw), &p); err == nil {
			return strings.TrimSpace(p.Content)
		}
	case sdk.EventAssistantMessage:
		var p AssistantMessagePayload
		if err := json.Unmarshal([]byte(raw), &p); err == nil {
			if strings.TrimSpace(p.Content) != "" {
				return strings.TrimSpace(p.Content)
			}
			return strings.TrimSpace(p.Reasoning)
		}
	}
	return ""
}

func extractMatchSnippet(text, lowerQuery string, maxRunes int) (string, bool) {
	cleaned := strings.Join(strings.Fields(text), " ")
	lowerClean := strings.ToLower(cleaned)
	byteIdx := strings.Index(lowerClean, lowerQuery)
	if byteIdx < 0 {
		return "", false
	}
	// Map byte offset to rune offset cleanly for multi-byte CJK/Unicode text.
	runes := []rune(cleaned)
	matchRuneStart := len([]rune(lowerClean[:byteIdx]))
	if matchRuneStart > len(runes) {
		matchRuneStart = len(runes)
	}
	matchRuneLen := len([]rune(lowerQuery))
	if maxRunes <= 0 {
		maxRunes = 110
	}
	if len(runes) <= maxRunes {
		return cleaned, true
	}
	contextBefore := (maxRunes - matchRuneLen) / 3
	if contextBefore < 12 {
		contextBefore = 12
	}
	start := matchRuneStart - contextBefore
	if start < 0 {
		start = 0
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
		start = end - maxRunes
		if start < 0 {
			start = 0
		}
	}
	var b strings.Builder
	if start > 0 {
		b.WriteString("…")
	}
	b.WriteString(string(runes[start:end]))
	if end < len(runes) {
		b.WriteString("…")
	}
	return b.String(), true
}

// DeleteSession deletes a session and cascades removal of its events, approvals, child sessions, and jobs.
func (s *Store) DeleteSession(ctx context.Context, id string) error {
	if s.db == nil {
		return errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}

	res, err := s.db.Writer().ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("session: delete %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("session: delete rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: session %s", sdk.ErrNotFound, id)
	}
	return nil
}

// HasOtherSessionWithExternalID reports whether another session bound to runtimeID already
// owns externalSessionID. This prevents deterministic/constant-ID ACP adapters from writing
// colliding external_session_id values onto forked or newly created sessions.
func (s *Store) HasOtherSessionWithExternalID(ctx context.Context, excludeSessionID, runtimeID, externalSessionID string) (bool, error) {
	if s.db == nil {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	extID := strings.TrimSpace(externalSessionID)
	if extID == "" {
		return false, nil
	}
	rtID := normalizeRuntimeID(runtimeID)
	excludeID := strings.TrimSpace(excludeSessionID)

	var exists int
	err := s.db.Reader().QueryRowContext(ctx, `
		SELECT 1
		FROM sessions
		WHERE runtime_id = ? AND external_session_id = ? AND id != ?
		LIMIT 1
	`, rtID, extID, excludeID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("session: check external_session_id collision: %w", err)
	}
	return true, nil
}

// IsTailConversationalEvent reports whether upToEventID represents the conversational tail of
// sessionID's active branch (either empty or with no subsequent user/assistant messages).
// Native external ACP session/fork is only safe when forking at the conversational tail so mid-chat
// forks never leak later messages from the external agent's full transcript.
func (s *Store) IsTailConversationalEvent(ctx context.Context, sessionID, upToEventID string) (bool, error) {
	upToEventID = strings.TrimSpace(upToEventID)
	if upToEventID == "" {
		return true, nil
	}
	events, err := s.ListActiveBranchEvents(ctx, sessionID)
	if err != nil {
		return false, err
	}
	found := false
	for _, ev := range events {
		if !found {
			if ev.ID == upToEventID {
				found = true
			}
			continue
		}
		if ev.EventType == sdk.EventUserMessage || ev.EventType == sdk.EventAssistantMessage {
			return false, nil
		}
	}
	return found, nil
}

// UpgradeToTask upgrades a session in-place to Task mode bound to workspaceID.
// The session must not be running or waiting_approval. Atomically updates sessions.mode and
// sessions.workspace_id, appends sdk.EventModeUpgraded, and broadcasts BusEventEventAppended.
func (s *Store) UpgradeToTask(ctx context.Context, sessionID, workspaceID string) (*sdk.Session, error) {
	if s.db == nil {
		return nil, errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID = strings.TrimSpace(sessionID)
	workspaceID = strings.TrimSpace(workspaceID)
	if sessionID == "" {
		return nil, fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	if workspaceID == "" {
		return nil, errors.New("session: workspace_id must not be empty")
	}

	// Verify workspace exists via Reader before opening a writer transaction.
	ws, err := s.loadWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, err
	}

	paths := make([]string, 0, len(ws.Paths))
	for _, wp := range ws.Paths {
		paths = append(paths, wp.Path)
	}

	tx, err := s.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("session: begin upgrade tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var (
		curMode   string
		curStatus string
		headID    sql.NullString
	)
	err = tx.QueryRowContext(ctx, `
		SELECT mode, status, head_event_id FROM sessions WHERE id = ?
	`, sessionID).Scan(&curMode, &curStatus, &headID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: session %s", sdk.ErrNotFound, sessionID)
	}
	if err != nil {
		return nil, fmt.Errorf("session: query session %s for upgrade: %w", sessionID, err)
	}

	st := sdk.SessionStatus(curStatus)
	if st == sdk.SessionStatusRunning || st == sdk.SessionStatusWaitingApproval {
		return nil, fmt.Errorf("%w: cannot upgrade session %s while status is %s", ErrSessionBusy, sessionID, st)
	}

	var nextSeq int64
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(MAX(seq), 0) + 1 FROM session_events WHERE session_id = ?
	`, sessionID).Scan(&nextSeq); err != nil {
		return nil, fmt.Errorf("session: compute next seq for upgrade: %w", err)
	}

	payload := ModeUpgradedPayload{
		FromMode:      sdk.SessionMode(curMode),
		ToMode:        sdk.SessionModeTask,
		WorkspaceID:   ws.ID,
		WorkspaceName: ws.Name,
		Paths:         paths,
	}
	payloadRaw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("session: marshal mode_upgraded payload: %w", err)
	}

	now := time.Now().UnixMilli()
	evt := &sdk.SessionEvent{
		ID:            storage.NewID(),
		SessionID:     sessionID,
		Seq:           nextSeq,
		ParentEventID: headID.String,
		RunID:         "",
		EventType:     sdk.EventModeUpgraded,
		SourceChannel: DefaultChannelDesktop,
		Payload:       json.RawMessage(payloadRaw),
		CreatedAt:     now,
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO session_events(
			id, session_id, seq, parent_event_id, run_id,
			event_type, source_channel, payload_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		evt.ID,
		evt.SessionID,
		evt.Seq,
		nullableString(evt.ParentEventID),
		evt.RunID,
		string(evt.EventType),
		evt.SourceChannel,
		string(evt.Payload),
		evt.CreatedAt,
	); err != nil {
		return nil, fmt.Errorf("session: insert mode_upgraded event: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE sessions
		SET mode = ?, workspace_id = ?, head_event_id = ?, updated_at = ?
		WHERE id = ?
	`, string(sdk.SessionModeTask), ws.ID, evt.ID, now, sessionID); err != nil {
		return nil, fmt.Errorf("session: update session mode for %s: %w", sessionID, err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("session: commit upgrade tx: %w", err)
	}

	if s.bus != nil {
		s.bus.Publish(BusEvent{
			Type:      BusEventEventAppended,
			SessionID: sessionID,
			Payload:   evt,
			Timestamp: now,
		})
	}

	return s.GetSession(ctx, sessionID)
}

// AppendEvent atomically appends an immutable event to session_events with strictly increasing
// seq and parent_event_id linked to the previous head_event_id, updates sessions.head_event_id
// and updated_at, commits, and publishes BusEventEventAppended.
func (s *Store) AppendEvent(
	ctx context.Context,
	sessionID, runID, sourceChannel string,
	eventType sdk.EventType,
	payload any,
) (*sdk.SessionEvent, error) {
	if s.db == nil {
		return nil, errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	if !isValidEventType(eventType) {
		return nil, fmt.Errorf("session: invalid event_type %q", eventType)
	}
	sourceChannel = strings.TrimSpace(sourceChannel)
	if sourceChannel == "" {
		sourceChannel = DefaultChannelDesktop
	}

	payloadRaw, err := marshalEventPayload(payload)
	if err != nil {
		return nil, fmt.Errorf("session: marshal payload for %s: %w", eventType, err)
	}

	tx, err := s.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("session: begin append event tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var headID sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT head_event_id FROM sessions WHERE id = ?
	`, sessionID).Scan(&headID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: session %s", sdk.ErrNotFound, sessionID)
	}
	if err != nil {
		return nil, fmt.Errorf("session: query head_event_id for %s: %w", sessionID, err)
	}

	var nextSeq int64
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(MAX(seq), 0) + 1 FROM session_events WHERE session_id = ?
	`, sessionID).Scan(&nextSeq); err != nil {
		return nil, fmt.Errorf("session: compute next seq for %s: %w", sessionID, err)
	}

	now := time.Now().UnixMilli()
	evt := &sdk.SessionEvent{
		ID:            storage.NewID(),
		SessionID:     sessionID,
		Seq:           nextSeq,
		ParentEventID: headID.String,
		RunID:         strings.TrimSpace(runID),
		EventType:     eventType,
		SourceChannel: sourceChannel,
		Payload:       payloadRaw,
		CreatedAt:     now,
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO session_events(
			id, session_id, seq, parent_event_id, run_id,
			event_type, source_channel, payload_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		evt.ID,
		evt.SessionID,
		evt.Seq,
		nullableString(evt.ParentEventID),
		evt.RunID,
		string(evt.EventType),
		evt.SourceChannel,
		string(evt.Payload),
		evt.CreatedAt,
	); err != nil {
		return nil, fmt.Errorf("session: insert event (%s, seq=%d): %w", sessionID, nextSeq, err)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE sessions SET head_event_id = ?, updated_at = ? WHERE id = ?
	`, evt.ID, now, sessionID); err != nil {
		return nil, fmt.Errorf("session: update head_event_id for %s: %w", sessionID, err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("session: commit append event tx: %w", err)
	}

	if s.bus != nil {
		s.bus.Publish(BusEvent{
			Type:      BusEventEventAppended,
			SessionID: sessionID,
			Payload:   evt,
			Timestamp: now,
		})
	}

	return evt, nil
}

// UpdateEventPayload replaces payload_json for an existing event in place (used e.g. when streaming ACP
// tool_call_update fills in real title/rawInput after an initial placeholder tool_call) and publishes
// the updated event on the EventBus so live desktop clients upsert it seamlessly.
func (s *Store) UpdateEventPayload(ctx context.Context, sessionID, eventID string, payload any) (*sdk.SessionEvent, error) {
	if s.db == nil {
		return nil, errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID = strings.TrimSpace(sessionID)
	eventID = strings.TrimSpace(eventID)
	if sessionID == "" || eventID == "" {
		return nil, fmt.Errorf("%w: empty session or event id", sdk.ErrNotFound)
	}
	payloadRaw, err := marshalEventPayload(payload)
	if err != nil {
		return nil, fmt.Errorf("session: marshal updated payload for %s: %w", eventID, err)
	}
	res, err := s.db.Writer().ExecContext(ctx, `
		UPDATE session_events
		SET payload_json = ?
		WHERE id = ? AND session_id = ?
	`, string(payloadRaw), eventID, sessionID)
	if err != nil {
		return nil, fmt.Errorf("session: update event payload %s: %w", eventID, err)
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		return nil, fmt.Errorf("%w: event %s", sdk.ErrNotFound, eventID)
	}

	var (
		evt      sdk.SessionEvent
		parentID sql.NullString
		evType   string
		pStr     string
	)
	if err := s.db.Reader().QueryRowContext(ctx, `
		SELECT id, session_id, seq, parent_event_id, run_id, event_type, source_channel, payload_json, created_at
		FROM session_events
		WHERE id = ? AND session_id = ?
	`, eventID, sessionID).Scan(
		&evt.ID,
		&evt.SessionID,
		&evt.Seq,
		&parentID,
		&evt.RunID,
		&evType,
		&evt.SourceChannel,
		&pStr,
		&evt.CreatedAt,
	); err != nil {
		return nil, fmt.Errorf("session: reload updated event %s: %w", eventID, err)
	}
	evt.ParentEventID = parentID.String
	evt.EventType = sdk.EventType(evType)
	evt.Payload = json.RawMessage(pStr)

	if s.bus != nil {
		s.bus.Publish(BusEvent{
			Type:      BusEventEventAppended,
			SessionID: sessionID,
			Payload:   &evt,
			Timestamp: time.Now().UnixMilli(),
		})
	}
	return &evt, nil
}

// ListEvents returns all events persisted for sessionID ordered by seq ASC.
func (s *Store) ListEvents(ctx context.Context, sessionID string) ([]sdk.SessionEvent, error) {
	if s.db == nil {
		return nil, errors.New("session: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return []sdk.SessionEvent{}, nil
	}

	rows, err := s.db.Reader().QueryContext(ctx, `
		SELECT id, session_id, seq, parent_event_id, run_id,
		       event_type, source_channel, payload_json, created_at
		FROM session_events
		WHERE session_id = ?
		ORDER BY seq ASC
	`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("session: list events for %s: %w", sessionID, err)
	}
	defer func() { _ = rows.Close() }()

	out := []sdk.SessionEvent{}
	for rows.Next() {
		ev, scanErr := scanSessionEvent(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("session: scan event: %w", scanErr)
		}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("session: iterate events: %w", err)
	}
	return out, nil
}

// ListActiveBranchEvents walks parent_event_id backward from sessions.head_event_id to the
// root event (with cycle protection) and reverses the chain into chronological order.
// Sibling/abandoned fork branches are naturally excluded.
func (s *Store) ListActiveBranchEvents(ctx context.Context, sessionID string) ([]sdk.SessionEvent, error) {
	sess, err := s.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess.HeadEventID == "" {
		return []sdk.SessionEvent{}, nil
	}

	allEvents, err := s.ListEvents(ctx, sess.ID)
	if err != nil {
		return nil, err
	}
	if len(allEvents) == 0 {
		return []sdk.SessionEvent{}, nil
	}

	byID := make(map[string]sdk.SessionEvent, len(allEvents))
	for _, ev := range allEvents {
		byID[ev.ID] = ev
	}

	reversed := make([]sdk.SessionEvent, 0, len(allEvents))
	visited := make(map[string]struct{}, len(allEvents))
	cur := sess.HeadEventID

	for cur != "" {
		if _, seen := visited[cur]; seen {
			return nil, fmt.Errorf("session: cycle detected in session_events parent chain at %s", cur)
		}
		visited[cur] = struct{}{}

		ev, ok := byID[cur]
		if !ok {
			break
		}
		reversed = append(reversed, ev)
		cur = ev.ParentEventID
	}

	// Reverse into chronological order (root -> head).
	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}
	return reversed, nil
}

// ProjectChatMessages projects an active-branch slice of immutable SessionEvents into:
//  1. messages: clean LLM conversation history ([]sdk.ChatMessage) strictly preserving the
//     assistant(tool_calls) -> tool_result(each tool_call_id) invariant required by OpenAI,
//     DeepSeek, Anthropic, and Gemini APIs (even if user messages or job callbacks arrive
//     mid-tool-batch, or if a previous run was cancelled/interrupted before all tool results).
//  2. pendingCalls: any tool_calls from the latest assistant_message that do not yet have a
//     matching tool_result event by tool_call_id (preserving original declaration order for
//     restart-safe multi-tool batch resume).
func ProjectChatMessages(events []sdk.SessionEvent) (messages []sdk.ChatMessage, pendingCalls []sdk.ToolCall) {
	messages = make([]sdk.ChatMessage, 0, len(events))

	// Honor the latest context_compacted checkpoint if present: inject a clean user+assistant
	// summary preamble (compatible with OpenAI/Anthropic/Gemini alternation) and replay only
	// events from KeepFromSeq onwards.
	var keepFromSeq int64
	for i := len(events) - 1; i >= 0; i-- {
		if cp, ok := parseContextCompactedEvent(events[i]); ok {
			keepFromSeq = cp.KeepFromSeq
			messages = append(messages,
				sdk.ChatMessage{
					Role:    "user",
					Content: "[Previous Conversation Summary — Compacted Context]\n\n" + strings.TrimSpace(cp.Summary),
				},
				sdk.ChatMessage{
					Role:    "assistant",
					Content: "Understood. I have the compacted conversation context above and will continue from here.",
				},
			)
			break
		}
	}
	if keepFromSeq > 0 {
		filtered := make([]sdk.SessionEvent, 0, len(events))
		for _, ev := range events {
			if _, isCompact := parseContextCompactedEvent(ev); isCompact {
				continue
			}
			if ev.Seq >= keepFromSeq {
				filtered = append(filtered, ev)
			}
		}
		events = filtered
	}

	var (
		openCalls    []sdk.ToolCall
		openPending  = make(map[string]struct{})
		deferredMsgs []sdk.ChatMessage
	)

	flushDeferred := func() {
		if len(deferredMsgs) > 0 {
			messages = append(messages, deferredMsgs...)
			deferredMsgs = deferredMsgs[:0]
		}
	}

	closeOpenToolBatch := func(synthesizeMissing bool) {
		if synthesizeMissing && len(openPending) > 0 {
			for _, tc := range openCalls {
				if tc.ID == "" {
					continue
				}
				if _, stillPending := openPending[tc.ID]; stillPending {
					messages = append(messages, sdk.ChatMessage{
						Role:       "tool",
						ToolCallID: tc.ID,
						ToolName:   tc.Name,
						Content:    "Tool execution was interrupted or cancelled before completing.",
					})
					delete(openPending, tc.ID)
				}
			}
		}
		openCalls = nil
		clear(openPending)
		flushDeferred()
	}

	lastAssistantIdx := -1
	var lastAssistantCalls []sdk.ToolCall

	for i, ev := range events {
		switch ev.EventType {
		case sdk.EventUserMessage:
			var p UserMessagePayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				continue
			}
			msg := sdk.ChatMessage{
				Role:    "user",
				Content: p.Content,
			}
			if len(openPending) > 0 {
				deferredMsgs = append(deferredMsgs, msg)
			} else {
				messages = append(messages, msg)
			}

		case sdk.EventAssistantMessage:
			var p AssistantMessagePayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				continue
			}
			// Skip broadcast echoes of our own already-recorded native/ACP assistant turns so LLM history is not duplicated.
			if p.LANMeta != nil && p.LANMeta.BroadcastEcho {
				continue
			}
			// Always close any unfinished previous assistant tool_calls batch before emitting
			// the next assistant message so provider APIs never see dangling tool_calls.
			closeOpenToolBatch(true)

			calls := cloneToolCalls(p.ToolCalls)
			if len(calls) > 0 {
				openCalls = calls
				for _, tc := range calls {
					if tc.ID != "" {
						openPending[tc.ID] = struct{}{}
					}
				}
			}
			messages = append(messages, sdk.ChatMessage{
				Role:      "assistant",
				Content:   p.Content,
				Reasoning: p.Reasoning,
				ToolCalls: calls,
			})
			lastAssistantIdx = i
			lastAssistantCalls = calls

		case sdk.EventToolResult:
			var p ToolResultPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				continue
			}
			// Only emit tool_result messages matching an active pending tool_call_id from the
			// currently open assistant_message (prevents stray/duplicate role="tool" 400 errors).
			if p.ToolCallID == "" {
				continue
			}
			if _, expected := openPending[p.ToolCallID]; !expected {
				continue
			}
			messages = append(messages, sdk.ChatMessage{
				Role:       "tool",
				ToolCallID: p.ToolCallID,
				ToolName:   p.ToolName,
				Content:    p.Content,
			})
			delete(openPending, p.ToolCallID)
			if len(openPending) == 0 {
				openCalls = nil
				flushDeferred()
			}

		case sdk.EventJobCallback:
			var p JobCallbackPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				continue
			}
			msg := sdk.ChatMessage{
				Role:    "user",
				Content: formatJobCallbackForModel(p),
			}
			if len(openPending) > 0 {
				deferredMsgs = append(deferredMsgs, msg)
			} else {
				messages = append(messages, msg)
			}
		}
	}

	// Compute unanswered tool_calls for the latest assistant_message (used for approval resume).
	if lastAssistantIdx >= 0 && len(lastAssistantCalls) > 0 {
		answered := make(map[string]struct{}, len(lastAssistantCalls))
		for i := lastAssistantIdx + 1; i < len(events); i++ {
			if events[i].EventType != sdk.EventToolResult {
				continue
			}
			var p ToolResultPayload
			if err := json.Unmarshal(events[i].Payload, &p); err == nil && p.ToolCallID != "" {
				answered[p.ToolCallID] = struct{}{}
			}
		}
		for _, tc := range lastAssistantCalls {
			if _, ok := answered[tc.ID]; !ok {
				pendingCalls = append(pendingCalls, cloneToolCall(tc))
			}
		}
	}

	// If deferred user messages or job callbacks arrived after an incomplete/cancelled tool batch,
	// synthesize missing tool results before appending the deferred messages so the projected
	// history always remains 100% valid for strict OpenAI/DeepSeek/Anthropic/Gemini APIs.
	if len(deferredMsgs) > 0 {
		closeOpenToolBatch(true)
	}

	return messages, pendingCalls
}

// SanitizeMessagesForLLM guarantees that every assistant message with tool_calls in msgs
// is immediately followed by tool messages answering every tool_call_id before any
// non-tool message or end-of-history.
func SanitizeMessagesForLLM(msgs []sdk.ChatMessage) []sdk.ChatMessage {
	if len(msgs) == 0 {
		return msgs
	}
	out := make([]sdk.ChatMessage, 0, len(msgs))
	var (
		openCalls   []sdk.ToolCall
		openPending = make(map[string]struct{})
	)
	closeMissing := func() {
		if len(openPending) == 0 {
			openCalls = nil
			return
		}
		for _, tc := range openCalls {
			if tc.ID == "" {
				continue
			}
			if _, missing := openPending[tc.ID]; missing {
				out = append(out, sdk.ChatMessage{
					Role:       "tool",
					ToolCallID: tc.ID,
					ToolName:   tc.Name,
					Content:    "Tool execution was interrupted or cancelled before completing.",
				})
				delete(openPending, tc.ID)
			}
		}
		openCalls = nil
		clear(openPending)
	}

	for _, m := range msgs {
		switch m.Role {
		case "tool":
			if m.ToolCallID == "" {
				continue
			}
			if _, expected := openPending[m.ToolCallID]; !expected {
				continue
			}
			out = append(out, m)
			delete(openPending, m.ToolCallID)
			if len(openPending) == 0 {
				openCalls = nil
			}
		case "assistant":
			closeMissing()
			out = append(out, m)
			if len(m.ToolCalls) > 0 {
				openCalls = m.ToolCalls
				for _, tc := range m.ToolCalls {
					if tc.ID != "" {
						openPending[tc.ID] = struct{}{}
					}
				}
			}
		default:
			closeMissing()
			out = append(out, m)
		}
	}
	closeMissing()
	return out
}

func formatJobCallbackForModel(p JobCallbackPayload) string {
	var b strings.Builder
	b.WriteString("[Background Job Callback]\n")
	fmt.Fprintf(&b, "Job ID: %s\n", p.JobID)
	if p.JobType != "" {
		fmt.Fprintf(&b, "Type: %s\n", p.JobType)
	}
	fmt.Fprintf(&b, "Status: %s\n", p.Status)
	if p.Description != "" {
		fmt.Fprintf(&b, "Description: %s\n", p.Description)
	}
	if p.ExitCode != nil {
		fmt.Fprintf(&b, "Exit Code: %d\n", *p.ExitCode)
	}
	if p.DurationMs > 0 {
		fmt.Fprintf(&b, "Duration: %dms\n", p.DurationMs)
	}
	if p.LogPath != "" {
		fmt.Fprintf(&b, "Log Path: %s\n", p.LogPath)
	}
	if strings.TrimSpace(p.ResultSummary) != "" {
		b.WriteString("Summary:\n")
		b.WriteString(p.ResultSummary)
	}
	return strings.TrimRight(b.String(), "\n")
}

func (s *Store) verifyWorkspaceExists(ctx context.Context, workspaceID string) error {
	_, err := s.loadWorkspace(ctx, workspaceID)
	return err
}

func (s *Store) loadWorkspace(ctx context.Context, workspaceID string) (*sdk.Workspace, error) {
	if s.wsMgr != nil {
		return s.wsMgr.Get(ctx, workspaceID)
	}
	var (
		ws          sdk.Workspace
		memEnabled  int
		storageMode string
	)
	err := s.db.Reader().QueryRowContext(ctx, `
		SELECT id, name, description, memory_enabled, memory_storage_mode, created_at, updated_at
		FROM workspaces WHERE id = ?
	`, workspaceID).Scan(&ws.ID, &ws.Name, &ws.Description, &memEnabled, &storageMode, &ws.CreatedAt, &ws.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: workspace %s", sdk.ErrNotFound, workspaceID)
	}
	if err != nil {
		return nil, fmt.Errorf("session: query workspace %s: %w", workspaceID, err)
	}
	ws.MemoryEnabled = memEnabled != 0
	ws.MemoryStorageMode = sdk.MemoryStorageMode(storageMode)
	return &ws, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSession(s rowScanner) (sdk.Session, error) {
	var (
		sess              sdk.Session
		mode              string
		wsID              sql.NullString
		parentID          sql.NullString
		incognito         int
		headID            sql.NullString
		status            string
		modelOverride     sql.NullString
		thinkingEffort    sql.NullString
		approvalPolicy    sql.NullString
		runtimeID         sql.NullString
		externalSessionID sql.NullString
		sessionKind       sql.NullString
		pinned            int
		pinnedAt          int64
	)
	err := s.Scan(
		&sess.ID,
		&mode,
		&wsID,
		&parentID,
		&sess.ParentRunID,
		&sess.SubagentRole,
		&incognito,
		&headID,
		&sess.Title,
		&status,
		&modelOverride,
		&thinkingEffort,
		&approvalPolicy,
		&runtimeID,
		&externalSessionID,
		&sessionKind,
		&pinned,
		&pinnedAt,
		&sess.CreatedAt,
		&sess.UpdatedAt,
	)
	if err != nil {
		return sdk.Session{}, err
	}
	sess.Mode = sdk.SessionMode(mode)
	sess.WorkspaceID = wsID.String
	sess.ParentSessionID = parentID.String
	sess.Incognito = incognito != 0
	sess.HeadEventID = headID.String
	sess.Status = sdk.SessionStatus(status)
	sess.ModelOverride = modelOverride.String
	sess.ThinkingEffort = thinkingEffort.String
	sess.ApprovalPolicy = normalizeApprovalPolicy(sdk.SessionApprovalPolicy(approvalPolicy.String))
	sess.RuntimeID = normalizeRuntimeID(runtimeID.String)
	sess.ExternalSessionID = externalSessionID.String
	sess.SessionKind = normalizeSessionKind(sessionKind.String)
	sess.Pinned = pinned != 0
	sess.PinnedAt = pinnedAt
	return sess, nil
}

func normalizeRuntimeID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return sdk.DefaultRuntimeID
	}
	return id
}

func normalizeSessionKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "lan_group":
		return "lan_group"
	default:
		return "standard"
	}
}

func isValidApprovalPolicy(p sdk.SessionApprovalPolicy) bool {
	switch p {
	case sdk.SessionApprovalDefault, sdk.SessionApprovalSmart, sdk.SessionApprovalAllowAll:
		return true
	default:
		return false
	}
}

func normalizeApprovalPolicy(p sdk.SessionApprovalPolicy) sdk.SessionApprovalPolicy {
	if isValidApprovalPolicy(p) {
		return p
	}
	return sdk.SessionApprovalDefault
}

func scanSessionEvent(s rowScanner) (sdk.SessionEvent, error) {
	var (
		ev        sdk.SessionEvent
		parentID  sql.NullString
		eventType string
		payload   string
	)
	err := s.Scan(
		&ev.ID,
		&ev.SessionID,
		&ev.Seq,
		&parentID,
		&ev.RunID,
		&eventType,
		&ev.SourceChannel,
		&payload,
		&ev.CreatedAt,
	)
	if err != nil {
		return sdk.SessionEvent{}, err
	}
	ev.ParentEventID = parentID.String
	ev.EventType = sdk.EventType(eventType)
	ev.Payload = json.RawMessage(payload)
	return ev, nil
}

func marshalEventPayload(payload any) (json.RawMessage, error) {
	if payload == nil {
		return json.RawMessage("{}"), nil
	}
	switch v := payload.(type) {
	case json.RawMessage:
		return normalizeRawJSON(v), nil
	case []byte:
		return normalizeRawJSON(json.RawMessage(v)), nil
	default:
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		return json.RawMessage(raw), nil
	}
}

func normalizeRawJSON(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage("{}")
	}
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, trimmed); err == nil {
		return json.RawMessage(compacted.Bytes())
	}
	encoded, _ := json.Marshal(string(trimmed))
	return json.RawMessage(encoded)
}

func cloneRawJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	cp := make(json.RawMessage, len(raw))
	copy(cp, raw)
	return cp
}

func cloneToolCall(tc sdk.ToolCall) sdk.ToolCall {
	return sdk.ToolCall{
		ID:        tc.ID,
		Name:      tc.Name,
		Arguments: normalizeRawJSON(tc.Arguments),
	}
}

func cloneToolCalls(calls []sdk.ToolCall) []sdk.ToolCall {
	if len(calls) == 0 {
		return nil
	}
	out := make([]sdk.ToolCall, len(calls))
	for i, tc := range calls {
		out[i] = cloneToolCall(tc)
	}
	return out
}

func isValidSessionStatus(st sdk.SessionStatus) bool {
	switch st {
	case sdk.SessionStatusIdle,
		sdk.SessionStatusRunning,
		sdk.SessionStatusWaitingApproval,
		sdk.SessionStatusError:
		return true
	default:
		return false
	}
}

func isValidEventType(et sdk.EventType) bool {
	switch et {
	case sdk.EventUserMessage,
		sdk.EventAssistantMessage,
		sdk.EventToolCall,
		sdk.EventToolResult,
		sdk.EventApprovalRequested,
		sdk.EventApprovalResolved,
		sdk.EventJobCallback,
		sdk.EventSubagentSpawned,
		sdk.EventSubagentCompleted,
		sdk.EventModeUpgraded,
		sdk.EventContextCompacted,
		sdk.EventSystemNotice:
		return true
	default:
		return false
	}
}

func nullableString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{Valid: false}
	}
	return sql.NullString{String: s, Valid: true}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
