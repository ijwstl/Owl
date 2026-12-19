package schedule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	ToolNameScheduleCreate = "schedule_create"
	ToolNameScheduleList   = "schedule_list"
	ToolNameScheduleUpdate = "schedule_update"
	ToolNameScheduleDelete = "schedule_delete"
)

var (
	_ sdk.Tool = (*CreateTool)(nil)
	_ sdk.Tool = (*ListTool)(nil)
	_ sdk.Tool = (*UpdateTool)(nil)
	_ sdk.Tool = (*DeleteTool)(nil)
)

// RegisterTools registers all 4 built-in scheduled task tools onto reg with
// global "Schedule Runtime" provenance metadata and returns a combined DisposeFunc.
func RegisterTools(reg *tools.Registry, mgr *Manager) sdk.DisposeFunc {
	if reg == nil {
		return func() error { return nil }
	}
	baseMeta := tools.RegisterMeta{
		Category:   "builtin",
		SourceID:   "core",
		SourceName: "Schedule Runtime",
		Scope:      "global",
	}

	l2Meta := baseMeta
	l2Meta.DefaultRisk = sdk.RiskL2Session

	l1Meta := baseMeta
	l1Meta.DefaultRisk = sdk.RiskL1Auto

	disposers := []sdk.DisposeFunc{
		reg.RegisterWithMeta(NewCreateTool(mgr), l2Meta),
		reg.RegisterWithMeta(NewListTool(mgr), l1Meta),
		reg.RegisterWithMeta(NewUpdateTool(mgr), l2Meta),
		reg.RegisterWithMeta(NewDeleteTool(mgr), l2Meta),
	}
	return func() error {
		var firstErr error
		for _, fn := range disposers {
			if err := fn(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	}
}

// ---------------------------------------------------------------------------
// 1. schedule_create
// ---------------------------------------------------------------------------

// CreateTool implements the built-in `schedule_create` sdk.Tool (L2 Session, allowed in Chat & Task).
type CreateTool struct {
	mgr *Manager
}

// NewCreateTool constructs a schedule_create tool backed by Manager.
func NewCreateTool(mgr *Manager) *CreateTool {
	return &CreateTool{mgr: mgr}
}

func (t *CreateTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        ToolNameScheduleCreate,
		Description: "Create a scheduled task (cron, interval, or one-shot) that automatically dispatches a prompt to Owl on schedule. Requires user session approval (L2).",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "name": {
      "type": "string",
      "description": "Short display name for the scheduled task."
    },
    "description": {
      "type": "string",
      "description": "Optional human-readable description of what the task does."
    },
    "kind": {
      "type": "string",
      "enum": ["cron", "interval", "once"],
      "description": "Schedule trigger kind: 'cron' (5-field expression or @hourly/@daily/@weekly/@monthly), 'interval' (interval_sec >= 60), or 'once' (run_at timestamp)."
    },
    "cron_expr": {
      "type": "string",
      "description": "5-field cron expression ('min hour dom month dow') or alias (@hourly, @daily, @weekly, @monthly) when kind is 'cron'."
    },
    "interval_sec": {
      "type": "integer",
      "description": "Repeat interval in seconds (minimum 60) when kind is 'interval'."
    },
    "run_at": {
      "type": "integer",
      "description": "Future Unix timestamp in milliseconds when kind is 'once'."
    },
    "run_at_iso": {
      "type": "string",
      "description": "Optional RFC3339/ISO-8601 future timestamp (e.g. '2026-12-14T09:00:00+08:00') when kind is 'once' and run_at is omitted."
    },
    "timezone": {
      "type": "string",
      "description": "Optional IANA timezone (e.g. 'Asia/Shanghai', 'UTC'). Defaults to local timezone."
    },
    "prompt": {
      "type": "string",
      "description": "Instruction prompt sent to the agent each time the scheduled task fires."
    },
    "target_mode": {
      "type": "string",
      "enum": ["chat", "task"],
      "description": "Target session mode. If omitted in a workspace task session, defaults to 'task' with the current workspace."
    },
    "workspace_id": {
      "type": "string",
      "description": "Workspace ID bound when target_mode is 'task'."
    },
    "session_policy": {
      "type": "string",
      "enum": ["dedicated", "new_session", "existing"],
      "description": "Session reuse policy: 'dedicated' (reuse one persistent session for this task, default), 'new_session' (fresh session per run), or 'existing' (post into session_id)."
    },
    "session_id": {
      "type": "string",
      "description": "Existing session ID when session_policy is 'existing' (defaults to current session if omitted)."
    },
    "approval_policy": {
      "type": "string",
      "enum": ["allow_all", "smart_deny", "ask"],
      "description": "Independent tool approval policy for scheduled runs: 'allow_all' (default, unattended auto-allow L1/L2/L3 except global hard guardrails), 'smart_deny' (auto-allow safe/L2 tools, deny high-risk tools without blocking), or 'ask' (pause and wait for manual approval)."
    },
    "model_override": {
      "type": "string",
      "description": "Optional per-task model override ('<provider_id>/<model_id>')."
    },
    "enabled": {
      "type": "boolean",
      "description": "Whether the task starts enabled (default true)."
    }
  },
  "required": ["name", "prompt"]
}`),
	}
}

func (t *CreateTool) AllowedInChat() bool { return true }

type scheduleCreateArgs struct {
	Name          string          `json:"name"`
	Description   string          `json:"description,omitempty"`
	Kind          string          `json:"kind,omitempty"`
	CronExpr      string          `json:"cron_expr,omitempty"`
	IntervalSec   int             `json:"interval_sec,omitempty"`
	RunAt         int64           `json:"run_at,omitempty"`
	RunAtISO      string          `json:"run_at_iso,omitempty"`
	Timezone      string          `json:"timezone,omitempty"`
	Prompt        string          `json:"prompt"`
	TargetMode    sdk.SessionMode `json:"target_mode,omitempty"`
	WorkspaceID   string          `json:"workspace_id,omitempty"`
	SessionPolicy  string          `json:"session_policy,omitempty"`
	SessionID      string          `json:"session_id,omitempty"`
	ApprovalPolicy string          `json:"approval_policy,omitempty"`
	ModelOverride  string          `json:"model_override,omitempty"`
	Enabled       *bool           `json:"enabled,omitempty"`
}

func buildCreateTaskInput(execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (CreateTaskInput, error) {
	if len(bytes.TrimSpace(rawArgs)) == 0 {
		return CreateTaskInput{}, errors.New("schedule_create: arguments must not be empty")
	}
	var req scheduleCreateArgs
	if err := json.Unmarshal(rawArgs, &req); err != nil {
		return CreateTaskInput{}, fmt.Errorf("schedule_create: invalid arguments: %w", err)
	}

	runAt := req.RunAt
	if runAt == 0 && strings.TrimSpace(req.RunAtISO) != "" {
		parsed, err := parseISO8601Millis(req.RunAtISO)
		if err != nil {
			return CreateTaskInput{}, fmt.Errorf("schedule_create: invalid run_at_iso: %w", err)
		}
		runAt = parsed
	}

	targetMode := req.TargetMode
	workspaceID := strings.TrimSpace(req.WorkspaceID)
	if targetMode == "" {
		if workspaceID != "" {
			targetMode = sdk.SessionModeTask
		} else if execCtx.Mode == sdk.SessionModeTask && execCtx.Workspace != nil && strings.TrimSpace(execCtx.Workspace.ID) != "" {
			targetMode = sdk.SessionModeTask
			workspaceID = strings.TrimSpace(execCtx.Workspace.ID)
		} else {
			targetMode = sdk.SessionModeChat
		}
	} else if targetMode == sdk.SessionModeTask && workspaceID == "" && execCtx.Workspace != nil {
		workspaceID = strings.TrimSpace(execCtx.Workspace.ID)
	}

	policy := strings.TrimSpace(req.SessionPolicy)
	sessionID := strings.TrimSpace(req.SessionID)
	if policy == PolicyExisting && sessionID == "" {
		sessionID = strings.TrimSpace(execCtx.SessionID)
	}

	return CreateTaskInput{
		Name:            strings.TrimSpace(req.Name),
		Description:     strings.TrimSpace(req.Description),
		Kind:            strings.TrimSpace(req.Kind),
		CronExpr:        strings.TrimSpace(req.CronExpr),
		IntervalSec:     req.IntervalSec,
		RunAt:           runAt,
		Timezone:        strings.TrimSpace(req.Timezone),
		Prompt:          strings.TrimSpace(req.Prompt),
		TargetMode:      targetMode,
		WorkspaceID:     workspaceID,
		SessionPolicy:   policy,
		SessionID:       sessionID,
		ApprovalPolicy:  strings.TrimSpace(req.ApprovalPolicy),
		ModelOverride:   strings.TrimSpace(req.ModelOverride),
		CreatedBy:       CreatedByAgent,
		SourceSessionID: strings.TrimSpace(execCtx.SessionID),
		Enabled:         req.Enabled,
	}, nil
}

func (t *CreateTool) EvaluateRisk(_ context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	in, err := buildCreateTaskInput(execCtx, rawArgs)
	if err != nil {
		return "", nil, err
	}

	// Pre-validate task fields so malformed arguments fail before requesting user approval.
	kind := in.Kind
	if kind == "" {
		switch {
		case in.CronExpr != "":
			kind = KindCron
		case in.IntervalSec > 0:
			kind = KindInterval
		case in.RunAt > 0:
			kind = KindOnce
		default:
			kind = KindCron
		}
	}
	policy := in.SessionPolicy
	if policy == "" {
		policy = PolicyDedicated
	}
	preview := Task{
		Name:           in.Name,
		Kind:           kind,
		CronExpr:       in.CronExpr,
		IntervalSec:    in.IntervalSec,
		RunAt:          in.RunAt,
		Timezone:       in.Timezone,
		Prompt:         in.Prompt,
		TargetMode:     in.TargetMode,
		WorkspaceID:    in.WorkspaceID,
		SessionPolicy:  policy,
		SessionID:      in.SessionID,
		ApprovalPolicy: normalizeTaskApprovalPolicy(in.ApprovalPolicy),
		CreatedBy:      CreatedByAgent,
	}
	now := time.Now()
	if t.mgr != nil {
		now = t.mgr.now()
	}
	if _, err := validateAndNormalizeTask(&preview, now, true); err != nil {
		return "", nil, err
	}

	summary, _ := json.Marshal(map[string]any{
		"action":          "create",
		"name":            preview.Name,
		"kind":            preview.Kind,
		"cron_expr":       preview.CronExpr,
		"interval_sec":    preview.IntervalSec,
		"run_at":          preview.RunAt,
		"timezone":        preview.Timezone,
		"target_mode":     preview.TargetMode,
		"workspace_id":    preview.WorkspaceID,
		"session_policy":  preview.SessionPolicy,
		"approval_policy": preview.ApprovalPolicy,
		"prompt":          truncateRunes(preview.Prompt, 200),
	})
	return sdk.RiskL2Session, summary, nil
}

func (t *CreateTool) Execute(ctx context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	if t.mgr == nil {
		return toolErrorResult(ToolNameScheduleCreate, "schedule manager is not configured"), nil
	}
	in, err := buildCreateTaskInput(execCtx, rawArgs)
	if err != nil {
		return toolErrorResult(ToolNameScheduleCreate, err.Error()), nil
	}

	task, err := t.mgr.Create(ctx, in)
	if err != nil {
		return toolErrorResult(ToolNameScheduleCreate, err.Error()), nil
	}

	return marshalToolJSON(ToolNameScheduleCreate, map[string]any{
		"status": "created",
		"task":   task,
	})
}

// ---------------------------------------------------------------------------
// 2. schedule_list
// ---------------------------------------------------------------------------

// ListTool implements the built-in `schedule_list` sdk.Tool (L1 Auto, allowed in Chat & Task).
type ListTool struct {
	mgr *Manager
}

// NewListTool constructs a schedule_list tool backed by Manager.
func NewListTool(mgr *Manager) *ListTool {
	return &ListTool{mgr: mgr}
}

func (t *ListTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        ToolNameScheduleList,
		Description: "List configured scheduled tasks with their schedule definitions, enabled state, next run time, and last execution status.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "enabled_only": {
      "type": "boolean",
      "description": "When true, return only currently enabled scheduled tasks."
    }
  }
}`),
	}
}

func (t *ListTool) AllowedInChat() bool { return true }

func (t *ListTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, _ json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	return sdk.RiskL1Auto, nil, nil
}

type scheduleListArgs struct {
	EnabledOnly bool `json:"enabled_only,omitempty"`
}

func (t *ListTool) Execute(ctx context.Context, _ sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	if t.mgr == nil {
		return toolErrorResult(ToolNameScheduleList, "schedule manager is not configured"), nil
	}

	var req scheduleListArgs
	if len(bytes.TrimSpace(rawArgs)) > 0 {
		if err := json.Unmarshal(rawArgs, &req); err != nil {
			return toolErrorResult(ToolNameScheduleList, fmt.Sprintf("invalid arguments: %v", err)), nil
		}
	}

	tasks, err := t.mgr.List(ctx)
	if err != nil {
		return toolErrorResult(ToolNameScheduleList, err.Error()), nil
	}

	if req.EnabledOnly {
		filtered := make([]Task, 0, len(tasks))
		for _, item := range tasks {
			if item.Enabled {
				filtered = append(filtered, item)
			}
		}
		tasks = filtered
	}

	return marshalToolJSON(ToolNameScheduleList, map[string]any{
		"status": "ok",
		"count":  len(tasks),
		"tasks":  tasks,
	})
}

// ---------------------------------------------------------------------------
// 3. schedule_update
// ---------------------------------------------------------------------------

// UpdateTool implements the built-in `schedule_update` sdk.Tool (L2 Session, allowed in Chat & Task).
type UpdateTool struct {
	mgr *Manager
}

// NewUpdateTool constructs a schedule_update tool backed by Manager.
func NewUpdateTool(mgr *Manager) *UpdateTool {
	return &UpdateTool{mgr: mgr}
}

func (t *UpdateTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        ToolNameScheduleUpdate,
		Description: "Update an existing scheduled task's name, schedule, prompt, target session configuration, or enabled status. Requires user session approval (L2).",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "id": {
      "type": "string",
      "description": "ID of the scheduled task to update."
    },
    "name": {
      "type": "string",
      "description": "Updated display name."
    },
    "description": {
      "type": "string",
      "description": "Updated description."
    },
    "kind": {
      "type": "string",
      "enum": ["cron", "interval", "once"],
      "description": "Updated schedule kind."
    },
    "cron_expr": {
      "type": "string",
      "description": "Updated 5-field cron expression or alias."
    },
    "interval_sec": {
      "type": "integer",
      "description": "Updated interval in seconds (minimum 60)."
    },
    "run_at": {
      "type": "integer",
      "description": "Updated Unix timestamp in milliseconds for one-shot tasks."
    },
    "run_at_iso": {
      "type": "string",
      "description": "Optional RFC3339/ISO-8601 timestamp for one-shot tasks (used when run_at is omitted)."
    },
    "timezone": {
      "type": "string",
      "description": "Updated IANA timezone."
    },
    "prompt": {
      "type": "string",
      "description": "Updated task prompt."
    },
    "target_mode": {
      "type": "string",
      "enum": ["chat", "task"],
      "description": "Updated target session mode."
    },
    "workspace_id": {
      "type": "string",
      "description": "Updated workspace ID."
    },
    "session_policy": {
      "type": "string",
      "enum": ["dedicated", "new_session", "existing"],
      "description": "Updated session policy."
    },
    "session_id": {
      "type": "string",
      "description": "Updated existing session ID."
    },
    "approval_policy": {
      "type": "string",
      "enum": ["allow_all", "smart_deny", "ask"],
      "description": "Updated independent tool approval policy ('allow_all', 'smart_deny', or 'ask')."
    },
    "model_override": {
      "type": "string",
      "description": "Updated model override."
    },
    "enabled": {
      "type": "boolean",
      "description": "Enable or disable the scheduled task."
    }
  },
  "required": ["id"]
}`),
	}
}

func (t *UpdateTool) AllowedInChat() bool { return true }

type scheduleUpdateArgs struct {
	ID            string           `json:"id"`
	Name          *string          `json:"name,omitempty"`
	Description   *string          `json:"description,omitempty"`
	Kind          *string          `json:"kind,omitempty"`
	CronExpr      *string          `json:"cron_expr,omitempty"`
	IntervalSec   *int             `json:"interval_sec,omitempty"`
	RunAt         *int64           `json:"run_at,omitempty"`
	RunAtISO      *string          `json:"run_at_iso,omitempty"`
	Timezone      *string          `json:"timezone,omitempty"`
	Prompt        *string          `json:"prompt,omitempty"`
	TargetMode    *sdk.SessionMode `json:"target_mode,omitempty"`
	WorkspaceID   *string          `json:"workspace_id,omitempty"`
	SessionPolicy  *string          `json:"session_policy,omitempty"`
	SessionID      *string          `json:"session_id,omitempty"`
	ApprovalPolicy *string          `json:"approval_policy,omitempty"`
	ModelOverride  *string          `json:"model_override,omitempty"`
	Enabled       *bool            `json:"enabled,omitempty"`
}

func parseUpdateArgs(rawArgs json.RawMessage) (string, UpdateTaskInput, error) {
	if len(bytes.TrimSpace(rawArgs)) == 0 {
		return "", UpdateTaskInput{}, errors.New("schedule_update: arguments must not be empty")
	}
	var req scheduleUpdateArgs
	if err := json.Unmarshal(rawArgs, &req); err != nil {
		return "", UpdateTaskInput{}, fmt.Errorf("schedule_update: invalid arguments: %w", err)
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return "", UpdateTaskInput{}, errors.New("schedule_update: id must not be empty")
	}

	runAt := req.RunAt
	if runAt == nil && req.RunAtISO != nil && strings.TrimSpace(*req.RunAtISO) != "" {
		parsed, err := parseISO8601Millis(*req.RunAtISO)
		if err != nil {
			return "", UpdateTaskInput{}, fmt.Errorf("schedule_update: invalid run_at_iso: %w", err)
		}
		runAt = &parsed
	}

	return id, UpdateTaskInput{
		Name:          req.Name,
		Description:   req.Description,
		Kind:          req.Kind,
		CronExpr:      req.CronExpr,
		IntervalSec:   req.IntervalSec,
		RunAt:         runAt,
		Timezone:      req.Timezone,
		Prompt:        req.Prompt,
		TargetMode:    req.TargetMode,
		WorkspaceID:   req.WorkspaceID,
		SessionPolicy:  req.SessionPolicy,
		SessionID:      req.SessionID,
		ApprovalPolicy: req.ApprovalPolicy,
		ModelOverride:  req.ModelOverride,
		Enabled:       req.Enabled,
	}, nil
}

func (t *UpdateTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	id, in, err := parseUpdateArgs(rawArgs)
	if err != nil {
		return "", nil, err
	}
	summaryMap := map[string]any{
		"action": "update",
		"id":     id,
	}
	if in.Name != nil {
		summaryMap["name"] = *in.Name
	}
	if in.Kind != nil {
		summaryMap["kind"] = *in.Kind
	}
	if in.CronExpr != nil {
		summaryMap["cron_expr"] = *in.CronExpr
	}
	if in.IntervalSec != nil {
		summaryMap["interval_sec"] = *in.IntervalSec
	}
	if in.RunAt != nil {
		summaryMap["run_at"] = *in.RunAt
	}
	if in.Enabled != nil {
		summaryMap["enabled"] = *in.Enabled
	}
	if in.ApprovalPolicy != nil {
		summaryMap["approval_policy"] = *in.ApprovalPolicy
	}
	if in.Prompt != nil {
		summaryMap["prompt"] = truncateRunes(*in.Prompt, 200)
	}
	summary, _ := json.Marshal(summaryMap)
	return sdk.RiskL2Session, summary, nil
}

func (t *UpdateTool) Execute(ctx context.Context, _ sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	if t.mgr == nil {
		return toolErrorResult(ToolNameScheduleUpdate, "schedule manager is not configured"), nil
	}
	id, in, err := parseUpdateArgs(rawArgs)
	if err != nil {
		return toolErrorResult(ToolNameScheduleUpdate, err.Error()), nil
	}

	task, err := t.mgr.Update(ctx, id, in)
	if err != nil {
		return toolErrorResult(ToolNameScheduleUpdate, err.Error()), nil
	}

	return marshalToolJSON(ToolNameScheduleUpdate, map[string]any{
		"status": "updated",
		"task":   task,
	})
}

// ---------------------------------------------------------------------------
// 4. schedule_delete
// ---------------------------------------------------------------------------

// DeleteTool implements the built-in `schedule_delete` sdk.Tool (L2 Session, allowed in Chat & Task).
type DeleteTool struct {
	mgr *Manager
}

// NewDeleteTool constructs a schedule_delete tool backed by Manager.
func NewDeleteTool(mgr *Manager) *DeleteTool {
	return &DeleteTool{mgr: mgr}
}

func (t *DeleteTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        ToolNameScheduleDelete,
		Description: "Permanently delete a scheduled task and its run history. Requires user session approval (L2).",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "id": {
      "type": "string",
      "description": "ID of the scheduled task to delete."
    }
  },
  "required": ["id"]
}`),
	}
}

func (t *DeleteTool) AllowedInChat() bool { return true }

type scheduleDeleteArgs struct {
	ID string `json:"id"`
}

func parseDeleteArgs(rawArgs json.RawMessage) (string, error) {
	if len(bytes.TrimSpace(rawArgs)) == 0 {
		return "", errors.New("schedule_delete: arguments must not be empty")
	}
	var req scheduleDeleteArgs
	if err := json.Unmarshal(rawArgs, &req); err != nil {
		return "", fmt.Errorf("schedule_delete: invalid arguments: %w", err)
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return "", errors.New("schedule_delete: id must not be empty")
	}
	return id, nil
}

func (t *DeleteTool) EvaluateRisk(ctx context.Context, _ sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	id, err := parseDeleteArgs(rawArgs)
	if err != nil {
		return "", nil, err
	}
	summaryMap := map[string]any{
		"action": "delete",
		"id":     id,
	}
	if t.mgr != nil {
		if task, getErr := t.mgr.Get(ctx, id); getErr == nil && task != nil {
			summaryMap["name"] = task.Name
		}
	}
	summary, _ := json.Marshal(summaryMap)
	return sdk.RiskL2Session, summary, nil
}

func (t *DeleteTool) Execute(ctx context.Context, _ sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	if t.mgr == nil {
		return toolErrorResult(ToolNameScheduleDelete, "schedule manager is not configured"), nil
	}
	id, err := parseDeleteArgs(rawArgs)
	if err != nil {
		return toolErrorResult(ToolNameScheduleDelete, err.Error()), nil
	}

	if err := t.mgr.Delete(ctx, id); err != nil {
		return toolErrorResult(ToolNameScheduleDelete, err.Error()), nil
	}

	return marshalToolJSON(ToolNameScheduleDelete, map[string]any{
		"status":  "deleted",
		"task_id": id,
	})
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func parseISO8601Millis(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts.UnixMilli(), nil
		}
	}
	return 0, fmt.Errorf("unsupported timestamp format %q (expected RFC3339)", s)
}

func toolErrorResult(name, msg string) sdk.ToolResult {
	return sdk.ToolResult{
		ToolName: name,
		Content:  msg,
		IsError:  true,
	}
}

func marshalToolJSON(name string, payload any) (sdk.ToolResult, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return toolErrorResult(name, fmt.Sprintf("marshal tool response: %v", err)), nil
	}
	return sdk.ToolResult{
		ToolName: name,
		Content:  string(raw),
	}, nil
}
