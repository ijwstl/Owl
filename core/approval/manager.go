package approval

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// ChannelDesktop is the local desktop channel identifier that does not require
	// external IM operator verification.
	ChannelDesktop = "channel:desktop"

	// SourceTypeAgent marks approvals triggered by the primary session agent loop.
	SourceTypeAgent = "agent"
	// SourceTypeSubagent marks approvals bubbled from a child subagent session.
	SourceTypeSubagent = "subagent"
	// SourceTypePlugin marks approvals requested by a runtime plugin or mini-app.
	SourceTypePlugin = "plugin"
)

// ApprovalRecord represents a full persisted row in the SQLite approvals table.
type ApprovalRecord struct {
	ID              string             `json:"id"`
	SessionID       string             `json:"session_id"`
	OriginSessionID string             `json:"origin_session_id,omitempty"`
	RunID           string             `json:"run_id"`
	ToolCallID      string             `json:"tool_call_id"`
	SourceType      string             `json:"source_type"`
	SourceID        string             `json:"source_id"`
	ToolName        string             `json:"tool_name"`
	RiskLevel       sdk.RiskLevel      `json:"risk_level"`
	Summary         json.RawMessage    `json:"summary"`
	Args            json.RawMessage    `json:"args"`
	Status          sdk.ApprovalStatus `json:"status"`
	AllowSession    bool               `json:"allow_session"`
	OperatorChannel string             `json:"operator_channel,omitempty"`
	OperatorID      string             `json:"operator_id,omitempty"`
	RejectReason    string             `json:"reject_reason,omitempty"`
	CreatedAt       int64              `json:"created_at"`
	ResolvedAt      *int64             `json:"resolved_at,omitempty"`
}

// ToRequest converts an ApprovalRecord into the SDK broadcast DTO for UI and IM channels.
func (r ApprovalRecord) ToRequest() sdk.ApprovalRequest {
	return sdk.ApprovalRequest{
		ID:              r.ID,
		SessionID:       r.SessionID,
		OriginSessionID: r.OriginSessionID,
		RunID:           r.RunID,
		ToolCallID:      r.ToolCallID,
		SourceType:      r.SourceType,
		SourceID:        r.SourceID,
		ToolName:        r.ToolName,
		RiskLevel:       r.RiskLevel,
		Summary:         cloneRawJSON(r.Summary),
		Args:            cloneRawJSON(r.Args),
		Status:          r.Status,
		CreatedAt:       r.CreatedAt,
	}
}

// CreateApprovalInput carries parameters for persisting a new pending approval ticket.
type CreateApprovalInput struct {
	SessionID       string          `json:"session_id"`
	OriginSessionID string          `json:"origin_session_id,omitempty"`
	RunID           string          `json:"run_id"`
	ToolCallID      string          `json:"tool_call_id"`
	SourceType      string          `json:"source_type"`
	SourceID        string          `json:"source_id"`
	ToolName        string          `json:"tool_name"`
	RiskLevel       sdk.RiskLevel   `json:"risk_level"`
	Summary         json.RawMessage `json:"summary"`
	Args            json.RawMessage `json:"args"`
}

// ResolveInput carries an approval decision submitted from the desktop UI or a synced IM channel.
type ResolveInput struct {
	ApprovalID      string `json:"approval_id"`
	Approved        bool   `json:"approved"`
	AllowSession    bool   `json:"allow_session"`
	OperatorChannel string `json:"operator_channel"`
	OperatorID      string `json:"operator_id"`
	RejectReason    string `json:"reject_reason,omitempty"`
}

// OperatorVerifier validates that operatorID on channelID matches the locally bound owner
// before allowing cross-channel approval resolutions.
type OperatorVerifier func(ctx context.Context, channelID, operatorID string) (bool, error)

// Manager implements Owl's persistent HITL approval engine backed by SQLite, live
// configuration snapshots, audit logging, and an optional custom ApprovalPolicy.
type Manager struct {
	db           *storage.DB
	cfgMgr       *config.Manager
	auditSink    sdk.AuditSink
	customPolicy sdk.ApprovalPolicy
}

// NewManager creates a persistent approval Manager.
// cfgMgr, auditSink, and customPolicy are optional and may be nil.
func NewManager(db *storage.DB, cfgMgr *config.Manager, auditSink sdk.AuditSink, customPolicy sdk.ApprovalPolicy) *Manager {
	return &Manager{
		db:           db,
		cfgMgr:       cfgMgr,
		auditSink:    auditSink,
		customPolicy: customPolicy,
	}
}

// HasL2Grant reports whether toolName already has an active L2 session-level grant
// ("do not ask again in this session") for sessionID.
func (m *Manager) HasL2Grant(ctx context.Context, sessionID, toolName string) (bool, error) {
	if m.db == nil {
		return false, errors.New("approval: database is nil")
	}
	sessionID = strings.TrimSpace(sessionID)
	toolName = strings.TrimSpace(toolName)
	if sessionID == "" || toolName == "" {
		return false, nil
	}

	var exists int
	err := m.db.Reader().QueryRowContext(ctx, `
		SELECT 1 FROM session_l2_grants
		WHERE session_id = ? AND tool_name = ?
		LIMIT 1
	`, sessionID, toolName).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("approval: query L2 grant (%s, %s): %w", sessionID, toolName, err)
	}
	return true, nil
}

// GrantL2Session persists an idempotent L2 session-level grant for (sessionID, toolName).
func (m *Manager) GrantL2Session(ctx context.Context, sessionID, toolName string) error {
	if m.db == nil {
		return errors.New("approval: database is nil")
	}
	sessionID = strings.TrimSpace(sessionID)
	toolName = strings.TrimSpace(toolName)
	if sessionID == "" {
		return errors.New("approval: session_id must not be empty")
	}
	if toolName == "" {
		return errors.New("approval: tool_name must not be empty")
	}

	now := time.Now().UnixMilli()
	_, err := m.db.Writer().ExecContext(ctx, `
		INSERT INTO session_l2_grants(session_id, tool_name, granted_at)
		VALUES (?, ?, ?)
		ON CONFLICT(session_id, tool_name) DO UPDATE SET granted_at = excluded.granted_at
	`, sessionID, toolName, now)
	if err != nil {
		return fmt.Errorf("approval: grant L2 session (%s, %s): %w", sessionID, toolName, err)
	}
	return nil
}

// EvaluateToolCall evaluates risk and policy decision for a pending tool invocation.
//
// Order of evaluation:
//  1. tool.EvaluateRisk to obtain base RiskLevel and structured preview summary (propagating
//     hard-stop errors such as sdk.ErrProtectedMemoryFile immediately).
//  2. Live ApprovalConfig.ShellExec == "deny" enforcement for shell_exec.
//  3. Optional custom sdk.ApprovalPolicy override.
//  4. Default three-tier HITL policy (L1 allow, L2 allow if session-granted else ask, L3 ask).
func (m *Manager) EvaluateToolCall(ctx context.Context, execCtx sdk.ToolExecContext, tool sdk.Tool, args json.RawMessage) (sdk.RiskLevel, sdk.Decision, json.RawMessage, error) {
	if tool == nil {
		return "", "", nil, errors.New("approval: tool must not be nil")
	}

	risk, summary, err := tool.EvaluateRisk(ctx, execCtx, args)
	if err != nil {
		return "", "", summary, err
	}

	toolName := strings.TrimSpace(tool.Schema().Name)
	if toolName == "shell_exec" && m.cfgMgr != nil {
		if cfg := m.cfgMgr.Current(); cfg != nil && strings.EqualFold(strings.TrimSpace(cfg.Approval.ShellExec), "deny") {
			return sdk.RiskL3Always, sdk.DecisionDeny, summary, nil
		}
	}

	// Hard kernel-level read-only seat guard (cannot be bypassed by allow_all or L2 grants).
	if execCtx.ReadOnlySeat {
		switch toolName {
		case "fs_write", "fs_edit", "fs_delete", "memory_propose", "skill_save":
			return sdk.RiskL3Always, sdk.DecisionDeny, summary, nil
		case "spawn_subagent":
			var subArgs struct {
				Role string `json:"role"`
			}
			if json.Unmarshal(args, &subArgs) != nil || !strings.EqualFold(strings.TrimSpace(subArgs.Role), "research") {
				return sdk.RiskL3Always, sdk.DecisionDeny, summary, nil
			}
		case "shell_exec":
			if !isSafeReadOnlyShell(summary) {
				return sdk.RiskL3Always, sdk.DecisionDeny, summary, nil
			}
			return sdk.RiskL1Auto, sdk.DecisionAllow, summary, nil
		default:
			if risk != sdk.RiskL1Auto {
				return risk, sdk.DecisionDeny, summary, nil
			}
		}
	}

	if m.customPolicy != nil {
		call := sdk.ToolCall{
			Name:      toolName,
			Arguments: cloneRawJSON(args),
		}
		overrideRisk, overrideDecision, err := m.customPolicy.Evaluate(ctx, call, execCtx.Workspace)
		if err != nil {
			return "", "", summary, err
		}
		if overrideRisk != "" {
			risk = overrideRisk
		}
		if overrideDecision != "" {
			if !isValidDecision(overrideDecision) {
				return "", "", summary, fmt.Errorf("approval: invalid policy decision %q for tool %q", overrideDecision, toolName)
			}
			return risk, overrideDecision, summary, nil
		}
	}

	policy := execCtx.ApprovalPolicy
	if policy == "" {
		policy = sdk.SessionApprovalDefault
	}

	switch risk {
	case sdk.RiskL1Auto:
		return sdk.RiskL1Auto, sdk.DecisionAllow, summary, nil
	case sdk.RiskL2Session:
		if policy == sdk.SessionApprovalAllowAll || policy == sdk.SessionApprovalSmart {
			return sdk.RiskL2Session, sdk.DecisionAllow, summary, nil
		}
		if execCtx.SessionID != "" && m.db != nil {
			granted, err := m.HasL2Grant(ctx, execCtx.SessionID, toolName)
			if err != nil {
				return "", "", summary, err
			}
			if granted {
				return sdk.RiskL2Session, sdk.DecisionAllow, summary, nil
			}
		}
		return sdk.RiskL2Session, sdk.DecisionAsk, summary, nil
	case sdk.RiskL3Always:
		if policy == sdk.SessionApprovalAllowAll {
			return sdk.RiskL3Always, sdk.DecisionAllow, summary, nil
		}
		if policy == sdk.SessionApprovalSmart && toolName == "shell_exec" && isSafeReadOnlyShell(summary) {
			return sdk.RiskL3Always, sdk.DecisionAllow, summary, nil
		}
		return sdk.RiskL3Always, sdk.DecisionAsk, summary, nil
	default:
		return "", "", summary, fmt.Errorf("approval: invalid risk level %q for tool %q", risk, toolName)
	}
}

// IsSafeReadOnlyShell checks whether a shell_exec summary contains only benign read-only
// inspection commands (no redirects, subshells, deletion, privilege escalation, or writes).
func IsSafeReadOnlyShell(summary json.RawMessage) bool {
	return isSafeReadOnlyShell(summary)
}

// isSafeReadOnlyShell checks whether a shell_exec summary contains only benign read-only
// inspection commands (no redirects, subshells, deletion, privilege escalation, or writes)
// so Smart mode can execute safe diagnostics without interrupting the user.
func isSafeReadOnlyShell(summary json.RawMessage) bool {
	var parsed struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(summary, &parsed); err != nil {
		return false
	}
	cmd := strings.TrimSpace(parsed.Command)
	if cmd == "" {
		return false
	}
	// Reject redirection, command substitution, backgrounding, newlines, or mutating flags/tricks.
	for _, forbidden := range []string{">", "<", "`", "$(", "\n", "\r", "-exec", "-delete", "sudo ", "rm ", "mv ", "cp ", "chmod ", "chown ", "dd ", "mkfs", "kill ", "pkill ", "reboot", "shutdown", "curl ", "wget ", "tee ", "sed -i", "git push", "git reset", "git checkout", "git clean", "git commit", "npm install", "brew "} {
		if strings.Contains(cmd, forbidden) {
			return false
		}
	}
	safePrefixes := []string{
		"ls", "pwd", "cat ", "head ", "tail ", "wc ", "find ", "rg ", "grep ",
		"uname", "date", "whoami", "which ", "env", "printenv", "echo ",
		"git status", "git log", "git diff", "git branch", "git show", "git rev-parse",
		"go test", "go vet", "go list", "go version", "go env",
		"node -v", "npm -v", "python3 --version", "du ", "df ", "stat ", "file ",
	}
	// Split simple chained commands on ";" or "&&" or "|" and verify every segment starts with a safe read-only command.
	segments := strings.FieldsFunc(cmd, func(r rune) bool {
		return r == ';' || r == '|'
	})
	for _, rawSeg := range segments {
		for _, sub := range strings.Split(rawSeg, "&&") {
			seg := strings.TrimSpace(sub)
			if seg == "" {
				continue
			}
			matched := false
			for _, prefix := range safePrefixes {
				if seg == strings.TrimSpace(prefix) || strings.HasPrefix(seg, prefix) {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		}
	}
	return true
}

// CreatePending inserts a new pending approval row into SQLite and records an
// approval.request event in AuditSink.
func (m *Manager) CreatePending(ctx context.Context, in CreateApprovalInput) (*ApprovalRecord, error) {
	if m.db == nil {
		return nil, errors.New("approval: database is nil")
	}

	sessionID := strings.TrimSpace(in.SessionID)
	if sessionID == "" {
		return nil, errors.New("approval: session_id must not be empty")
	}
	originSessionID := strings.TrimSpace(in.OriginSessionID)
	if originSessionID == "" {
		originSessionID = sessionID
	}

	toolName := strings.TrimSpace(in.ToolName)
	if toolName == "" {
		return nil, errors.New("approval: tool_name must not be empty")
	}

	sourceType := strings.TrimSpace(in.SourceType)
	if sourceType == "" {
		sourceType = SourceTypeAgent
	}
	if !isValidSourceType(sourceType) {
		return nil, fmt.Errorf("approval: invalid source_type %q", sourceType)
	}

	sourceID := strings.TrimSpace(in.SourceID)
	if sourceID == "" {
		sourceID = "core"
	}

	if !isValidRiskLevel(in.RiskLevel) {
		return nil, fmt.Errorf("approval: invalid risk_level %q", in.RiskLevel)
	}

	now := time.Now().UnixMilli()
	rec := &ApprovalRecord{
		ID:              storage.NewID(),
		SessionID:       sessionID,
		OriginSessionID: originSessionID,
		RunID:           in.RunID,
		ToolCallID:      in.ToolCallID,
		SourceType:      sourceType,
		SourceID:        sourceID,
		ToolName:        toolName,
		RiskLevel:       in.RiskLevel,
		Summary:         normalizeJSON(in.Summary),
		Args:            normalizeJSON(in.Args),
		Status:          sdk.ApprovalPending,
		AllowSession:    false,
		CreatedAt:       now,
	}

	_, err := m.db.Writer().ExecContext(ctx, `
		INSERT INTO approvals(
			id, session_id, origin_session_id, run_id, tool_call_id,
			source_type, source_id, tool_name, risk_level,
			summary_json, args_json, status,
			allow_session, operator_channel, operator_id, reject_reason,
			created_at, resolved_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, '', '', '', ?, NULL)
	`,
		rec.ID, rec.SessionID, rec.OriginSessionID, rec.RunID, rec.ToolCallID,
		rec.SourceType, rec.SourceID, rec.ToolName, string(rec.RiskLevel),
		string(rec.Summary), string(rec.Args), string(rec.Status),
		rec.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("approval: insert pending approval: %w", err)
	}

	if err := m.recordAudit(ctx, sdk.AuditEvent{
		Actor:     "local",
		Source:    auditSource(rec.SourceType, rec.SourceID),
		SessionID: rec.SessionID,
		Action:    "approval.request",
		Decision:  "pending",
		PayloadSummary: mustMarshalJSON(map[string]any{
			"approval_id":       rec.ID,
			"session_id":        rec.SessionID,
			"origin_session_id": rec.OriginSessionID,
			"run_id":            rec.RunID,
			"tool_call_id":      rec.ToolCallID,
			"source_type":       rec.SourceType,
			"source_id":         rec.SourceID,
			"tool_name":         rec.ToolName,
			"risk_level":        rec.RiskLevel,
		}),
	}); err != nil {
		return rec, fmt.Errorf("approval: record request audit: %w", err)
	}

	return rec, nil
}

// Get loads a single ApprovalRecord by ID, returning sdk.ErrNotFound if it does not exist.
func (m *Manager) Get(ctx context.Context, id string) (*ApprovalRecord, error) {
	if m.db == nil {
		return nil, errors.New("approval: database is nil")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("%w: empty approval id", sdk.ErrNotFound)
	}

	row := m.db.Reader().QueryRowContext(ctx, `
		SELECT id, session_id, origin_session_id, run_id, tool_call_id,
		       source_type, source_id, tool_name, risk_level,
		       summary_json, args_json, status,
		       allow_session, operator_channel, operator_id, reject_reason,
		       created_at, resolved_at
		FROM approvals
		WHERE id = ?
	`, id)

	rec, err := scanApprovalRecord(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: approval %s", sdk.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("approval: query %s: %w", id, err)
	}
	return &rec, nil
}

// ListPending returns pending approvals ordered by created_at ASC.
// If sessionID is empty, all pending approvals are returned; otherwise rows matching
// session_id = sessionID OR origin_session_id = sessionID are returned.
func (m *Manager) ListPending(ctx context.Context, sessionID string) ([]ApprovalRecord, error) {
	if m.db == nil {
		return nil, errors.New("approval: database is nil")
	}

	sessionID = strings.TrimSpace(sessionID)
	var (
		rows *sql.Rows
		err  error
	)
	if sessionID == "" {
		rows, err = m.db.Reader().QueryContext(ctx, `
			SELECT id, session_id, origin_session_id, run_id, tool_call_id,
			       source_type, source_id, tool_name, risk_level,
			       summary_json, args_json, status,
			       allow_session, operator_channel, operator_id, reject_reason,
			       created_at, resolved_at
			FROM approvals
			WHERE status = 'pending'
			ORDER BY created_at ASC, id ASC
		`)
	} else {
		rows, err = m.db.Reader().QueryContext(ctx, `
			SELECT id, session_id, origin_session_id, run_id, tool_call_id,
			       source_type, source_id, tool_name, risk_level,
			       summary_json, args_json, status,
			       allow_session, operator_channel, operator_id, reject_reason,
			       created_at, resolved_at
			FROM approvals
			WHERE status = 'pending' AND (session_id = ? OR origin_session_id = ?)
			ORDER BY created_at ASC, id ASC
		`, sessionID, sessionID)
	}
	if err != nil {
		return nil, fmt.Errorf("approval: list pending: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := []ApprovalRecord{}
	for rows.Next() {
		rec, err := scanApprovalRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("approval: scan pending row: %w", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("approval: iterate pending rows: %w", err)
	}
	return out, nil
}

// Resolve atomically transitions a pending approval ticket to approved or rejected.
//
// For non-desktop channels (OperatorChannel != "" && OperatorChannel != "channel:desktop"),
// verify MUST be provided and return (true, nil); otherwise an approval.resolve deny event
// is recorded in AuditSink and sdk.ErrUnauthorizedOperator is returned.
//
// Concurrent resolutions race on SQLite's conditional UPDATE WHERE status = 'pending';
// losing callers receive sdk.ErrApprovalAlreadyResolved.
func (m *Manager) Resolve(ctx context.Context, in ResolveInput, verify OperatorVerifier) (*ApprovalRecord, error) {
	if m.db == nil {
		return nil, errors.New("approval: database is nil")
	}

	rec, err := m.Get(ctx, in.ApprovalID)
	if err != nil {
		return nil, err
	}

	operatorChannel := strings.TrimSpace(in.OperatorChannel)
	operatorID := strings.TrimSpace(in.OperatorID)

	if operatorChannel != "" && operatorChannel != ChannelDesktop {
		var (
			allowed   bool
			verifyErr error
		)
		if verify != nil {
			allowed, verifyErr = verify(ctx, operatorChannel, operatorID)
		}
		if verify == nil || verifyErr != nil || !allowed {
			reason := "unauthorized_operator"
			if verify == nil {
				reason = "missing_operator_verifier"
			} else if verifyErr != nil {
				reason = "operator_verification_error"
			}
			_ = m.recordAudit(ctx, sdk.AuditEvent{
				Actor:     firstNonEmpty(operatorID, "unknown"),
				Source:    auditSource(rec.SourceType, rec.SourceID),
				SessionID: rec.SessionID,
				Action:    "approval.resolve",
				Decision:  "deny",
				PayloadSummary: mustMarshalJSON(map[string]any{
					"approval_id":       rec.ID,
					"session_id":        rec.SessionID,
					"origin_session_id": rec.OriginSessionID,
					"tool_name":         rec.ToolName,
					"risk_level":        rec.RiskLevel,
					"operator_channel":  operatorChannel,
					"operator_id":       operatorID,
					"reason":            reason,
				}),
			})
			if verifyErr != nil {
				return nil, fmt.Errorf("%w: verify %q on %s: %w", sdk.ErrUnauthorizedOperator, operatorID, operatorChannel, verifyErr)
			}
			return nil, fmt.Errorf("%w: operator %q on %s", sdk.ErrUnauthorizedOperator, operatorID, operatorChannel)
		}
	}

	nextStatus := sdk.ApprovalRejected
	if in.Approved {
		nextStatus = sdk.ApprovalApproved
	}
	allowSession := in.Approved && rec.RiskLevel == sdk.RiskL2Session && in.AllowSession
	rejectReason := ""
	if !in.Approved {
		rejectReason = in.RejectReason
	}
	resolvedAt := time.Now().UnixMilli()

	tx, err := m.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("approval: begin resolve tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		UPDATE approvals
		SET status = ?,
		    allow_session = ?,
		    operator_channel = ?,
		    operator_id = ?,
		    reject_reason = ?,
		    resolved_at = ?
		WHERE id = ? AND status = 'pending'
	`, string(nextStatus), boolToInt(allowSession), operatorChannel, operatorID, rejectReason, resolvedAt, rec.ID)
	if err != nil {
		return nil, fmt.Errorf("approval: update %s: %w", rec.ID, err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("approval: check rows affected for %s: %w", rec.ID, err)
	}
	if affected == 0 {
		return nil, fmt.Errorf("%w: approval %s", sdk.ErrApprovalAlreadyResolved, rec.ID)
	}

	if allowSession {
		if err := grantL2SessionTx(ctx, tx, rec.SessionID, rec.ToolName, resolvedAt); err != nil {
			return nil, err
		}
		if rec.OriginSessionID != "" && rec.OriginSessionID != rec.SessionID {
			exists, err := sessionExistsTx(ctx, tx, rec.OriginSessionID)
			if err != nil {
				return nil, err
			}
			if exists {
				if err := grantL2SessionTx(ctx, tx, rec.OriginSessionID, rec.ToolName, resolvedAt); err != nil {
					return nil, err
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("approval: commit resolve tx: %w", err)
	}

	rec.Status = nextStatus
	rec.AllowSession = allowSession
	rec.OperatorChannel = operatorChannel
	rec.OperatorID = operatorID
	rec.RejectReason = rejectReason
	rec.ResolvedAt = &resolvedAt

	auditDecision := "deny"
	if in.Approved {
		auditDecision = "allow"
	}
	if err := m.recordAudit(ctx, sdk.AuditEvent{
		Actor:     firstNonEmpty(operatorID, "local"),
		Source:    auditSource(rec.SourceType, rec.SourceID),
		SessionID: rec.SessionID,
		Action:    "approval.resolve",
		Decision:  auditDecision,
		PayloadSummary: mustMarshalJSON(map[string]any{
			"approval_id":       rec.ID,
			"session_id":        rec.SessionID,
			"origin_session_id": rec.OriginSessionID,
			"run_id":            rec.RunID,
			"tool_call_id":      rec.ToolCallID,
			"tool_name":         rec.ToolName,
			"risk_level":        rec.RiskLevel,
			"status":            rec.Status,
			"allow_session":     rec.AllowSession,
			"operator_channel":  rec.OperatorChannel,
			"operator_id":       rec.OperatorID,
			"reject_reason":     rec.RejectReason,
		}),
	}); err != nil {
		return rec, fmt.Errorf("approval: record resolve audit: %w", err)
	}

	return rec, nil
}

// CancelPendingForSession atomically marks all pending approvals associated with
// sessionID (matching session_id = ? OR origin_session_id = ?) as cancelled and returns
// the cancelled records ordered by created_at ASC.
func (m *Manager) CancelPendingForSession(ctx context.Context, sessionID string) ([]ApprovalRecord, error) {
	if m.db == nil {
		return nil, errors.New("approval: database is nil")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, errors.New("approval: session_id must not be empty")
	}

	tx, err := m.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("approval: begin cancel tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		SELECT id, session_id, origin_session_id, run_id, tool_call_id,
		       source_type, source_id, tool_name, risk_level,
		       summary_json, args_json, status,
		       allow_session, operator_channel, operator_id, reject_reason,
		       created_at, resolved_at
		FROM approvals
		WHERE status = 'pending' AND (session_id = ? OR origin_session_id = ?)
		ORDER BY created_at ASC, id ASC
	`, sessionID, sessionID)
	if err != nil {
		return nil, fmt.Errorf("approval: query pending for cancel: %w", err)
	}

	cancelled := []ApprovalRecord{}
	for rows.Next() {
		rec, err := scanApprovalRecord(rows)
		if err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("approval: scan pending for cancel: %w", err)
		}
		cancelled = append(cancelled, rec)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("approval: iterate pending for cancel: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("approval: close pending rows for cancel: %w", err)
	}

	if len(cancelled) == 0 {
		return cancelled, nil
	}

	now := time.Now().UnixMilli()
	if _, err := tx.ExecContext(ctx, `
		UPDATE approvals
		SET status = 'cancelled', resolved_at = ?
		WHERE status = 'pending' AND (session_id = ? OR origin_session_id = ?)
	`, now, sessionID, sessionID); err != nil {
		return nil, fmt.Errorf("approval: cancel pending for session %s: %w", sessionID, err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("approval: commit cancel tx: %w", err)
	}

	for i := range cancelled {
		ts := now
		cancelled[i].Status = sdk.ApprovalCancelled
		cancelled[i].ResolvedAt = &ts
		_ = m.recordAudit(ctx, sdk.AuditEvent{
			Actor:     "local",
			Source:    auditSource(cancelled[i].SourceType, cancelled[i].SourceID),
			SessionID: cancelled[i].SessionID,
			Action:    "approval.cancel",
			Decision:  "cancelled",
			PayloadSummary: mustMarshalJSON(map[string]any{
				"approval_id":       cancelled[i].ID,
				"session_id":        cancelled[i].SessionID,
				"origin_session_id": cancelled[i].OriginSessionID,
				"tool_name":         cancelled[i].ToolName,
				"risk_level":        cancelled[i].RiskLevel,
				"cancelled_by":      sessionID,
			}),
		})
	}

	return cancelled, nil
}

func (m *Manager) recordAudit(ctx context.Context, evt sdk.AuditEvent) error {
	if m.auditSink == nil {
		return nil
	}
	if evt.ID == "" {
		evt.ID = storage.NewID()
	}
	if evt.Actor == "" {
		evt.Actor = "local"
	}
	if evt.CreatedAt == 0 {
		evt.CreatedAt = time.Now().UnixMilli()
	}
	return m.auditSink.Record(ctx, evt)
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanApprovalRecord(s rowScanner) (ApprovalRecord, error) {
	var (
		rec          ApprovalRecord
		riskLevel    string
		summaryRaw   string
		argsRaw      string
		status       string
		allowSession int
		resolvedAt   sql.NullInt64
	)
	err := s.Scan(
		&rec.ID,
		&rec.SessionID,
		&rec.OriginSessionID,
		&rec.RunID,
		&rec.ToolCallID,
		&rec.SourceType,
		&rec.SourceID,
		&rec.ToolName,
		&riskLevel,
		&summaryRaw,
		&argsRaw,
		&status,
		&allowSession,
		&rec.OperatorChannel,
		&rec.OperatorID,
		&rec.RejectReason,
		&rec.CreatedAt,
		&resolvedAt,
	)
	if err != nil {
		return ApprovalRecord{}, err
	}
	rec.RiskLevel = sdk.RiskLevel(riskLevel)
	rec.Summary = json.RawMessage(summaryRaw)
	rec.Args = json.RawMessage(argsRaw)
	rec.Status = sdk.ApprovalStatus(status)
	rec.AllowSession = allowSession != 0
	if resolvedAt.Valid {
		ts := resolvedAt.Int64
		rec.ResolvedAt = &ts
	}
	return rec, nil
}

func grantL2SessionTx(ctx context.Context, tx *sql.Tx, sessionID, toolName string, grantedAt int64) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO session_l2_grants(session_id, tool_name, granted_at)
		VALUES (?, ?, ?)
		ON CONFLICT(session_id, tool_name) DO UPDATE SET granted_at = excluded.granted_at
	`, sessionID, toolName, grantedAt)
	if err != nil {
		return fmt.Errorf("approval: grant L2 session (%s, %s): %w", sessionID, toolName, err)
	}
	return nil
}

func sessionExistsTx(ctx context.Context, tx *sql.Tx, sessionID string) (bool, error) {
	var exists int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM sessions WHERE id = ? LIMIT 1`, sessionID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("approval: check session %s: %w", sessionID, err)
	}
	return true, nil
}

func auditSource(sourceType, sourceID string) string {
	switch sourceType {
	case SourceTypePlugin:
		if sourceID == "" {
			return SourceTypePlugin
		}
		if strings.HasPrefix(sourceID, "plugin:") {
			return sourceID
		}
		return "plugin:" + sourceID
	case SourceTypeSubagent:
		if sourceID == "" || sourceID == "core" {
			return SourceTypeSubagent
		}
		if strings.HasPrefix(sourceID, "subagent:") {
			return sourceID
		}
		return "subagent:" + sourceID
	default:
		return SourceTypeAgent
	}
}

func isValidSourceType(v string) bool {
	return v == SourceTypeAgent || v == SourceTypeSubagent || v == SourceTypePlugin
}

func isValidRiskLevel(v sdk.RiskLevel) bool {
	return v == sdk.RiskL1Auto || v == sdk.RiskL2Session || v == sdk.RiskL3Always
}

func isValidDecision(v sdk.Decision) bool {
	return v == sdk.DecisionAllow || v == sdk.DecisionAsk || v == sdk.DecisionDeny
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func normalizeJSON(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage("{}")
	}
	out := make([]byte, len(trimmed))
	copy(out, trimmed)
	return json.RawMessage(out)
}

func cloneRawJSON(raw json.RawMessage) json.RawMessage {
	if raw == nil {
		return nil
	}
	out := make([]byte, len(raw))
	copy(out, raw)
	return json.RawMessage(out)
}

func mustMarshalJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("{}")
	}
	return json.RawMessage(raw)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
